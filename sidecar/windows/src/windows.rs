use crate::capture::encode_bgra_jpeg;
use crate::display::{utf16_z_to_string, DisplayTarget, RectI32, TargetKind};
use crate::wire::WindowEntry;
use base64::{engine::general_purpose::STANDARD as BASE64, Engine as _};
use std::ffi::{c_void, OsStr};
use std::fs;
use std::os::windows::process::CommandExt;
use std::path::{Path, PathBuf};
use std::process::{Command, Stdio};
use windows::core::PWSTR;
use windows::Win32::Foundation::{CloseHandle, BOOL, HANDLE, HWND, LPARAM, RECT};
use windows::Win32::Graphics::Dwm::{DwmGetWindowAttribute, DWMWA_CLOAKED};
use windows::Win32::Graphics::Gdi::{
    CreateCompatibleDC, CreateDIBSection, DeleteDC, DeleteObject, GetDC, ReleaseDC, SelectObject,
    BITMAPINFO, BITMAPINFOHEADER, BI_RGB, DIB_RGB_COLORS, HBITMAP, HGDIOBJ,
};
use windows::Win32::Security::{
    GetSidSubAuthority, GetSidSubAuthorityCount, GetTokenInformation, TokenIntegrityLevel,
    TOKEN_MANDATORY_LABEL, TOKEN_QUERY,
};
use windows::Win32::Storage::Xps::{PrintWindow, PRINT_WINDOW_FLAGS};
use windows::Win32::System::Threading::{
    GetCurrentProcess, GetCurrentProcessId, OpenProcess, OpenProcessToken,
    QueryFullProcessImageNameW, PROCESS_NAME_WIN32, PROCESS_QUERY_LIMITED_INFORMATION,
};
use windows::Win32::UI::WindowsAndMessaging::{
    EnumWindows, GetClassNameW, GetWindowLongW, GetWindowRect, GetWindowTextLengthW,
    GetWindowTextW, GetWindowThreadProcessId, IsIconic, IsWindow, IsWindowVisible, IsZoomed,
    SetWindowPos, ShowWindow, GWL_EXSTYLE, GWL_STYLE, HWND_TOP, SWP_NOACTIVATE, SWP_NOZORDER,
    SW_RESTORE, WS_CAPTION, WS_EX_TOOLWINDOW, WS_EX_TOPMOST, WS_POPUP,
};

const CREATE_NO_WINDOW: u32 = 0x0800_0000;
const START_MENU_MAX_DEPTH: usize = 3;

const APP_ALIAS_GROUPS: &[&[&str]] = &[
    &["feishu", "lark", "飞书"],
    &["wechat", "微信"],
    &["chrome", "google chrome"],
    &["edge", "microsoft edge", "msedge"],
    &["notepad", "记事本"],
    &["terminal", "windows terminal", "wt"],
    &["explorer", "file explorer", "文件资源管理器"],
    &["vscode", "vs code", "visual studio code", "code"],
    &["calc", "calculator", "计算器"],
];

const MAX_THUMBNAILS: usize = 16;
const THUMB_MAX_W: usize = 280;
const THUMB_MAX_H: usize = 175;
const THUMB_MIN_W: usize = 64;
const THUMB_MIN_H: usize = 40;
const THUMB_JPEG_QUALITY: u8 = 55;
const PW_RENDERFULLCONTENT: u32 = 2;

const EXCLUDED_APPS: &[&str] = &[
    "searchhost",
    "searchapp",
    "startmenuexperiencehost",
    "shellexperiencehost",
    "textinputhost",
    "lockapp",
    "systemsettings",
    "applicationframehost",
];

const EXCLUDED_CLASSES: &[&str] = &[
    "shell_traywnd",
    "shell_secondarytraywnd",
    "progman",
    "workerw",
    "dv2controlhost",
    "windows.ui.core.corewindow",
];

pub fn should_include_app(app_name: &str, class_name: &str, pid: u32, self_pid: u32) -> bool {
    if pid == 0 || pid == self_pid {
        return false;
    }
    let norm_app = app_name
        .trim()
        .to_ascii_lowercase()
        .trim_end_matches(".exe")
        .to_string();
    if norm_app == "hachimi"
        || norm_app == "hachimilive"
        || norm_app.starts_with("hachimi-")
        || norm_app.starts_with("hachimi ")
        || norm_app.starts_with("hachimilive-")
        || norm_app.starts_with("hachimilive ")
    {
        return false;
    }
    if EXCLUDED_APPS.contains(&norm_app.as_str()) {
        return false;
    }
    let norm_cls = class_name.trim().to_ascii_lowercase();
    if EXCLUDED_CLASSES.contains(&norm_cls.as_str()) {
        return false;
    }
    true
}

pub fn list_windows(target: Option<&DisplayTarget>, include_thumbnails: bool) -> Vec<WindowEntry> {
    struct RawWin {
        hwnd_raw: isize,
        pid: u32,
        app_name: String,
        title: String,
        bounds: RectI32,
    }

    struct EnumCtx {
        self_pid: u32,
        items: Vec<RawWin>,
    }

    unsafe extern "system" fn enum_cb(hwnd: HWND, lparam: LPARAM) -> BOOL {
        let ctx = &mut *(lparam.0 as *mut EnumCtx);

        if !IsWindowVisible(hwnd).as_bool() {
            return BOOL(1);
        }

        let ex_style = GetWindowLongW(hwnd, GWL_EXSTYLE) as u32;
        if (ex_style & WS_EX_TOOLWINDOW.0) != 0 {
            return BOOL(1);
        }

        let mut cloaked: u32 = 0;
        let _ = DwmGetWindowAttribute(
            hwnd,
            DWMWA_CLOAKED,
            &mut cloaked as *mut u32 as *mut c_void,
            std::mem::size_of::<u32>() as u32,
        );
        if cloaked != 0 {
            return BOOL(1);
        }

        let title_len = GetWindowTextLengthW(hwnd);
        if title_len <= 0 {
            return BOOL(1);
        }

        let mut rect = RECT::default();
        if GetWindowRect(hwnd, &mut rect).is_err() {
            return BOOL(1);
        }
        let bounds = RectI32::from_win(rect);
        if !IsIconic(hwnd).as_bool() && (bounds.width() < 50 || bounds.height() < 50) {
            return BOOL(1);
        }

        let mut pid: u32 = 0;
        GetWindowThreadProcessId(hwnd, Some(&mut pid));

        let mut class_buf = [0u16; 128];
        let class_len = GetClassNameW(hwnd, &mut class_buf);
        let class_name = utf16_z_to_string(&class_buf[..class_len.max(0) as usize]);

        let app_name = query_process_name(pid);
        if !should_include_app(&app_name, &class_name, pid, ctx.self_pid) {
            return BOOL(1);
        }

        let mut title_buf = vec![0u16; (title_len as usize) + 2];
        let copied = GetWindowTextW(hwnd, &mut title_buf);
        let title = utf16_z_to_string(&title_buf[..copied.max(0) as usize]);
        if title.trim().is_empty() {
            return BOOL(1);
        }

        ctx.items.push(RawWin {
            hwnd_raw: hwnd.0 as isize,
            pid,
            app_name,
            title,
            bounds,
        });
        BOOL(1)
    }

    let mut ctx = EnumCtx {
        self_pid: unsafe { GetCurrentProcessId() },
        items: Vec::new(),
    };
    unsafe {
        let _ = EnumWindows(
            Some(enum_cb),
            LPARAM((&mut ctx as *mut EnumCtx) as isize),
        );
    }

    let is_virtual_active = target.map(|t| t.is_virtual()).unwrap_or(false);
    let virtual_bounds = target.map(|t| t.bounds);

    let mut out = Vec::with_capacity(ctx.items.len());
    for (idx, w) in ctx.items.into_iter().enumerate() {
        let center_x = w.bounds.left + w.bounds.width() / 2;
        let center_y = w.bounds.top + w.bounds.height() / 2;
        let on_virtual = is_virtual_active
            && virtual_bounds
                .map(|vb| vb.contains_point(center_x, center_y))
                .unwrap_or(false);

        let thumbnail_b64 = if include_thumbnails && idx < MAX_THUMBNAILS {
            capture_window_thumbnail_b64(HWND(w.hwnd_raw as *mut c_void))
        } else {
            None
        };

        out.push(WindowEntry {
            window_id: w.hwnd_raw as usize as u32,
            pid: w.pid as i32,
            app_name: w.app_name,
            title: w.title,
            on_virtual,
            on_virtual_display: on_virtual,
            thumbnail_b64,
        });
    }
    out
}

pub fn move_window(window_id: u32, to_virtual: bool, target: &DisplayTarget) -> Result<(), String> {
    if !target.is_virtual() {
        return Err(
            "Virtual display is not active. Install Virtual Display Driver or connect a secondary monitor to move windows."
                .to_string(),
        );
    }

    let hwnd = HWND(window_id as usize as *mut c_void);
    unsafe {
        if !IsWindow(hwnd).as_bool() {
            return Err("Target window is closed or not visible.".to_string());
        }

        let mut pid: u32 = 0;
        GetWindowThreadProcessId(hwnd, Some(&mut pid));
        if is_process_elevated_above_self(pid) {
            return Err(
                "Target window runs with elevated (Administrator) privileges. Run HachimiLive as Administrator to control it."
                    .to_string(),
            );
        }

        let was_minimized = IsIconic(hwnd).as_bool();
        let was_maximized = IsZoomed(hwnd).as_bool();
        if was_minimized || was_maximized {
            let _ = ShowWindow(hwnd, SW_RESTORE);
        }

        let mut cur_rect = RECT::default();
        let _ = GetWindowRect(hwnd, &mut cur_rect);
        let cur = RectI32::from_win(cur_rect);

        let dest = if to_virtual {
            target.work_area
        } else {
            target.primary_work_area
        };

        let (dst_x, dst_y, dst_w, dst_h) = if to_virtual {
            if was_maximized {
                (dest.left, dest.top, dest.width().max(320), dest.height().max(240))
            } else {
                let w = cur.width().clamp(320, dest.width().max(320));
                let h = cur.height().clamp(240, dest.height().max(240));
                (dest.left, dest.top, w, h)
            }
        } else {
            let max_w = (dest.width() - 48).max(320);
            let max_h = (dest.height() - 48).max(240);
            let w = if was_maximized {
                max_w
            } else {
                cur.width().clamp(320, max_w)
            };
            let h = if was_maximized {
                max_h
            } else {
                cur.height().clamp(240, max_h)
            };
            let x = dest.left + (dest.width() - w) / 2;
            let y = dest.top + (dest.height() - h) / 2;
            (x, y, w, h)
        };

        let (insert_after, flags) = if to_virtual {
            (HWND_TOP, SWP_NOACTIVATE)
        } else {
            (HWND::default(), SWP_NOZORDER | SWP_NOACTIVATE)
        };
        SetWindowPos(hwnd, insert_after, dst_x, dst_y, dst_w, dst_h, flags)
            .map_err(|e| format!("SetWindowPos failed: {e}"))?;
        // Second pass corrects DPI-change resizing when crossing monitors with different scale factors.
        let _ = SetWindowPos(hwnd, insert_after, dst_x, dst_y, dst_w, dst_h, flags);
    }

    Ok(())
}

pub fn evacuate_virtual_display(target: &DisplayTarget) -> usize {
    if target.kind != TargetKind::VirtualIdd {
        return 0;
    }
    let mut moved = 0usize;
    for win in list_windows(Some(target), false) {
        if !win.on_virtual {
            continue;
        }
        if move_window(win.window_id, false, target).is_ok() {
            moved += 1;
        }
    }
    moved
}

pub fn is_popup_window_meta(class_name: &str, style: u32, ex_style: u32) -> bool {
    let cls = class_name.trim().to_ascii_lowercase();
    if cls == "#32768"
        || cls == "combolbox"
        || cls == "tooltips_class32"
        || cls.contains("popup")
        || cls.contains("dropdown")
    {
        return true;
    }
    let is_borderless_popup = (style & WS_POPUP.0) != 0 && (style & WS_CAPTION.0) == 0;
    let is_floating = (ex_style & WS_EX_TOPMOST.0) != 0 || (ex_style & WS_EX_TOOLWINDOW.0) != 0;
    is_borderless_popup && is_floating
}

pub fn is_popup_window_hwnd(hwnd: HWND) -> bool {
    if hwnd.0.is_null() {
        return false;
    }
    unsafe {
        let mut class_buf = [0u16; 128];
        let class_len = GetClassNameW(hwnd, &mut class_buf);
        let class_name = utf16_z_to_string(&class_buf[..class_len.max(0) as usize]);
        let style = GetWindowLongW(hwnd, GWL_STYLE) as u32;
        let ex_style = GetWindowLongW(hwnd, GWL_EXSTYLE) as u32;
        is_popup_window_meta(&class_name, style, ex_style)
    }
}

pub fn snapshot_target_hwnds(target: &DisplayTarget) -> Vec<isize> {
    struct Ctx {
        self_pid: u32,
        bounds: RectI32,
        popup_hwnd: Option<isize>,
        main_hwnd: Option<isize>,
    }

    unsafe extern "system" fn enum_cb(hwnd: HWND, lparam: LPARAM) -> BOOL {
        let ctx = &mut *(lparam.0 as *mut Ctx);
        if ctx.popup_hwnd.is_some() && ctx.main_hwnd.is_some() {
            return BOOL(0);
        }
        if !IsWindowVisible(hwnd).as_bool() || IsIconic(hwnd).as_bool() {
            return BOOL(1);
        }

        let mut cloaked: u32 = 0;
        let _ = DwmGetWindowAttribute(
            hwnd,
            DWMWA_CLOAKED,
            &mut cloaked as *mut u32 as *mut c_void,
            std::mem::size_of::<u32>() as u32,
        );
        if cloaked != 0 {
            return BOOL(1);
        }

        let mut rect = RECT::default();
        if GetWindowRect(hwnd, &mut rect).is_err() {
            return BOOL(1);
        }
        let bounds = RectI32::from_win(rect);
        if bounds.width() < 24 || bounds.height() < 20 || !bounds.intersects(ctx.bounds) {
            return BOOL(1);
        }

        let mut pid: u32 = 0;
        GetWindowThreadProcessId(hwnd, Some(&mut pid));
        let mut class_buf = [0u16; 128];
        let class_len = GetClassNameW(hwnd, &mut class_buf);
        let class_name = utf16_z_to_string(&class_buf[..class_len.max(0) as usize]);
        let app_name = query_process_name(pid);
        if !should_include_app(&app_name, &class_name, pid, ctx.self_pid) {
            return BOOL(1);
        }

        let style = GetWindowLongW(hwnd, GWL_STYLE) as u32;
        let ex_style = GetWindowLongW(hwnd, GWL_EXSTYLE) as u32;

        if ctx.popup_hwnd.is_none() && is_popup_window_meta(&class_name, style, ex_style) {
            ctx.popup_hwnd = Some(hwnd.0 as isize);
            return BOOL(1);
        }

        if ctx.main_hwnd.is_none() {
            if (ex_style & WS_EX_TOOLWINDOW.0) != 0 {
                return BOOL(1);
            }
            if bounds.width() < 50 || bounds.height() < 50 {
                return BOOL(1);
            }
            let cx = bounds.left + bounds.width() / 2;
            let cy = bounds.top + bounds.height() / 2;
            if ctx.bounds.contains_point(cx, cy) {
                ctx.main_hwnd = Some(hwnd.0 as isize);
                if ctx.popup_hwnd.is_some() {
                    return BOOL(0);
                }
            }
        }
        BOOL(1)
    }

    let mut ctx = Ctx {
        self_pid: unsafe { GetCurrentProcessId() },
        bounds: target.bounds,
        popup_hwnd: None,
        main_hwnd: None,
    };
    unsafe {
        let _ = EnumWindows(
            Some(enum_cb),
            LPARAM((&mut ctx as *mut Ctx) as isize),
        );
    }

    let mut out = Vec::with_capacity(2);
    if let Some(p) = ctx.popup_hwnd {
        out.push(p);
    }
    if let Some(m) = ctx.main_hwnd {
        if !out.contains(&m) {
            out.push(m);
        }
    }
    out
}

pub fn launch_app(app_name: &str) -> Result<String, String> {
    let trimmed = app_name.trim();
    if trimmed.is_empty() {
        return Err("app name cannot be empty".to_string());
    }

    let queries = build_app_queries(trimmed);
    let roots = start_menu_roots();
    if let Some((stem, lnk_path)) = find_best_lnk_in_roots(&roots, &queries) {
        spawn_via_cmd_start(lnk_path.as_os_str())?;
        return Ok(stem);
    }

    if let Some(exe) = resolve_fallback_executable(trimmed) {
        spawn_via_cmd_start(OsStr::new(&exe))?;
        return Ok(exe);
    }

    Err(format!("app not found: {trimmed}"))
}

fn spawn_via_cmd_start(target: &OsStr) -> Result<(), String> {
    Command::new("cmd")
        .args(["/C", "start", ""])
        .arg(target)
        .stdin(Stdio::null())
        .stdout(Stdio::null())
        .stderr(Stdio::null())
        .creation_flags(CREATE_NO_WINDOW)
        .spawn()
        .map(|_| ())
        .map_err(|e| format!("failed to launch app: {e}"))
}

fn build_app_queries(app_name: &str) -> Vec<String> {
    let lower = app_name.trim().to_lowercase();
    let stripped = lower
        .strip_suffix(".exe")
        .or_else(|| lower.strip_suffix(".lnk"))
        .unwrap_or(&lower)
        .to_string();

    let mut queries = Vec::new();
    push_unique(&mut queries, lower.clone());
    push_unique(&mut queries, stripped.clone());

    for group in APP_ALIAS_GROUPS {
        if group
            .iter()
            .any(|&alias| alias == lower.as_str() || alias == stripped.as_str())
        {
            for &alias in *group {
                push_unique(&mut queries, alias.to_string());
            }
        }
    }
    queries
}

fn push_unique(items: &mut Vec<String>, candidate: String) {
    if !candidate.is_empty() && !items.iter().any(|existing| existing == &candidate) {
        items.push(candidate);
    }
}

fn score_shortcut_stem(stem: &str, queries: &[String]) -> u32 {
    let stem_lower = stem.trim().to_lowercase();
    if stem_lower.is_empty() {
        return 0;
    }
    let mut best = 0u32;
    for query in queries {
        if query.is_empty() {
            continue;
        }
        let score = if stem_lower == *query {
            100
        } else if stem_lower.starts_with(query.as_str()) {
            70
        } else if stem_lower.contains(query.as_str()) {
            40
        } else {
            0
        };
        if score > best {
            best = score;
        }
    }
    best
}

fn start_menu_roots() -> Vec<PathBuf> {
    let mut roots = Vec::new();
    for env_key in ["ProgramData", "APPDATA"] {
        if let Some(base) = std::env::var_os(env_key) {
            let dir = PathBuf::from(base)
                .join("Microsoft")
                .join("Windows")
                .join("Start Menu")
                .join("Programs");
            if dir.is_dir() {
                roots.push(dir);
            }
        }
    }
    roots
}

fn find_best_lnk_in_roots(roots: &[PathBuf], queries: &[String]) -> Option<(String, PathBuf)> {
    let mut best: Option<(u32, usize, String, PathBuf)> = None;
    for root in roots {
        search_lnk_in_dir(root, 0, queries, &mut best);
    }
    best.map(|(_, _, stem, path)| (stem, path))
}

fn search_lnk_in_dir(
    dir: &Path,
    depth: usize,
    queries: &[String],
    best: &mut Option<(u32, usize, String, PathBuf)>,
) {
    let Ok(entries) = fs::read_dir(dir) else {
        return;
    };
    for entry in entries.flatten() {
        let path = entry.path();
        let Ok(file_type) = entry.file_type() else {
            continue;
        };
        if file_type.is_dir() {
            if depth < START_MENU_MAX_DEPTH {
                search_lnk_in_dir(&path, depth + 1, queries, best);
            }
            continue;
        }
        if !file_type.is_file() {
            continue;
        }
        let is_lnk = path
            .extension()
            .and_then(|e| e.to_str())
            .map(|e| e.eq_ignore_ascii_case("lnk"))
            .unwrap_or(false);
        if !is_lnk {
            continue;
        }
        let Some(stem) = path.file_stem().and_then(|s| s.to_str()) else {
            continue;
        };
        let score = score_shortcut_stem(stem, queries);
        if score == 0 {
            continue;
        }
        let stem_len = stem.chars().count();
        let is_better = match best {
            None => true,
            Some((best_score, best_len, best_stem, _)) => {
                score > *best_score
                    || (score == *best_score
                        && (stem_len < *best_len
                            || (stem_len == *best_len && stem < best_stem.as_str())))
            }
        };
        if is_better {
            *best = Some((score, stem_len, stem.to_string(), path));
        }
    }
}

fn resolve_fallback_executable(app_name: &str) -> Option<String> {
    let trimmed = app_name.trim();
    if trimmed.is_empty() {
        return None;
    }
    let lower = trimmed.to_lowercase();
    let base = lower.strip_suffix(".exe").unwrap_or(&lower);
    let known = match base {
        "notepad" | "记事本" => Some("notepad"),
        "calc" | "calculator" | "计算器" => Some("calc"),
        "cmd" | "command prompt" => Some("cmd"),
        "powershell" | "windows powershell" => Some("powershell"),
        "wt" | "terminal" | "windows terminal" => Some("wt"),
        "explorer" | "file explorer" | "文件资源管理器" => Some("explorer"),
        "chrome" | "google chrome" => Some("chrome"),
        "edge" | "msedge" | "microsoft edge" => Some("msedge"),
        "code" | "vscode" | "vs code" | "visual studio code" => Some("code"),
        "feishu" | "飞书" => Some("feishu"),
        "lark" => Some("lark"),
        "wechat" | "微信" => Some("wechat"),
        _ => None,
    };
    if let Some(exe) = known {
        return Some(exe.to_string());
    }
    if is_safe_executable_token(trimmed) {
        return Some(trimmed.to_string());
    }
    None
}

fn is_safe_executable_token(token: &str) -> bool {
    !token.is_empty()
        && token != "."
        && token != ".."
        && !token.starts_with('-')
        && token
            .bytes()
            .all(|b| b.is_ascii_alphanumeric() || matches!(b, b'.' | b'_' | b'-'))
}

pub fn query_process_name(pid: u32) -> String {
    if pid == 0 {
        return String::new();
    }
    unsafe {
        let Ok(handle) = OpenProcess(PROCESS_QUERY_LIMITED_INFORMATION, false, pid) else {
            return String::new();
        };
        let mut buf = [0u16; 512];
        let mut len = buf.len() as u32;
        let ok = QueryFullProcessImageNameW(
            handle,
            PROCESS_NAME_WIN32,
            PWSTR(buf.as_mut_ptr()),
            &mut len,
        )
        .is_ok();
        let _ = CloseHandle(handle);
        if !ok || len == 0 {
            return String::new();
        }
        let full = utf16_z_to_string(&buf[..len as usize]);
        Path::new(&full)
            .file_stem()
            .and_then(|s| s.to_str())
            .unwrap_or(&full)
            .to_string()
    }
}

pub fn is_process_elevated_above_self(target_pid: u32) -> bool {
    if target_pid == 0 {
        return false;
    }
    let self_level = unsafe { process_integrity_level(GetCurrentProcess()) };
    unsafe {
        let Ok(proc_handle) = OpenProcess(PROCESS_QUERY_LIMITED_INFORMATION, false, target_pid)
        else {
            // Access denied when opening query-limited handle typically indicates higher integrity / PPL.
            return true;
        };
        let target_level = process_integrity_level(proc_handle);
        let _ = CloseHandle(proc_handle);
        match (self_level, target_level) {
            (Some(s), Some(t)) => t > s,
            _ => false,
        }
    }
}

unsafe fn process_integrity_level(proc_handle: HANDLE) -> Option<u32> {
    let mut token = HANDLE::default();
    if OpenProcessToken(proc_handle, TOKEN_QUERY, &mut token).is_err() {
        return None;
    }
    let mut needed: u32 = 0;
    let _ = GetTokenInformation(token, TokenIntegrityLevel, None, 0, &mut needed);
    if needed == 0 {
        let _ = CloseHandle(token);
        return None;
    }
    let mut buf = vec![0u8; needed as usize];
    let ok = GetTokenInformation(
        token,
        TokenIntegrityLevel,
        Some(buf.as_mut_ptr() as *mut c_void),
        needed,
        &mut needed,
    )
    .is_ok();
    let _ = CloseHandle(token);
    if !ok {
        return None;
    }
    let label = &*(buf.as_ptr() as *const TOKEN_MANDATORY_LABEL);
    let sid = label.Label.Sid;
    let count_ptr = GetSidSubAuthorityCount(sid);
    if count_ptr.is_null() || *count_ptr == 0 {
        return None;
    }
    let sub_idx = (*count_ptr - 1) as u32;
    let auth_ptr = GetSidSubAuthority(sid, sub_idx);
    if auth_ptr.is_null() {
        return None;
    }
    Some(*auth_ptr)
}

fn capture_window_thumbnail_b64(hwnd: HWND) -> Option<String> {
    unsafe {
        if IsIconic(hwnd).as_bool() {
            return None;
        }
        let mut rect = RECT::default();
        if GetWindowRect(hwnd, &mut rect).is_err() {
            return None;
        }
        let w = (rect.right - rect.left).max(0) as usize;
        let h = (rect.bottom - rect.top).max(0) as usize;
        if w < 50 || h < 50 {
            return None;
        }

        let screen_dc = GetDC(None);
        if screen_dc.is_invalid() {
            return None;
        }
        let mem_dc = CreateCompatibleDC(screen_dc);
        if mem_dc.is_invalid() {
            ReleaseDC(None, screen_dc);
            return None;
        }

        let bmi = BITMAPINFO {
            bmiHeader: BITMAPINFOHEADER {
                biSize: std::mem::size_of::<BITMAPINFOHEADER>() as u32,
                biWidth: w as i32,
                biHeight: -(h as i32),
                biPlanes: 1,
                biBitCount: 32,
                biCompression: BI_RGB.0,
                ..Default::default()
            },
            ..Default::default()
        };

        let mut bits: *mut c_void = std::ptr::null_mut();
        let Ok(dib): Result<HBITMAP, _> =
            CreateDIBSection(mem_dc, &bmi, DIB_RGB_COLORS, &mut bits, None, 0)
        else {
            let _ = DeleteDC(mem_dc);
            ReleaseDC(None, screen_dc);
            return None;
        };

        let old = SelectObject(mem_dc, HGDIOBJ(dib.0));
        let printed = PrintWindow(hwnd, mem_dc, PRINT_WINDOW_FLAGS(PW_RENDERFULLCONTENT)).as_bool();

        let encoded = if printed && !bits.is_null() {
            let src = std::slice::from_raw_parts(bits as *const u8, w * h * 4);
            let (tw, th) = fit_thumbnail_size(w, h);
            let scaled = downscale_bgra_nearest(src, w, h, tw, th);
            encode_bgra_jpeg(&scaled, tw, th, THUMB_JPEG_QUALITY)
                .ok()
                .map(|j| BASE64.encode(j))
        } else {
            None
        };

        SelectObject(mem_dc, old);
        let _ = DeleteObject(HGDIOBJ(dib.0));
        let _ = DeleteDC(mem_dc);
        ReleaseDC(None, screen_dc);
        encoded
    }
}

fn fit_thumbnail_size(w: usize, h: usize) -> (usize, usize) {
    let scale = (THUMB_MAX_W as f64 / w as f64)
        .min(THUMB_MAX_H as f64 / h as f64)
        .min(1.0);
    let tw = ((w as f64 * scale).round() as usize).clamp(THUMB_MIN_W, THUMB_MAX_W);
    let th = ((h as f64 * scale).round() as usize).clamp(THUMB_MIN_H, THUMB_MAX_H);
    (tw, th)
}

fn downscale_bgra_nearest(
    src: &[u8],
    src_w: usize,
    src_h: usize,
    dst_w: usize,
    dst_h: usize,
) -> Vec<u8> {
    let mut out = vec![0u8; dst_w * dst_h * 4];
    for dy in 0..dst_h {
        let sy = (dy * src_h / dst_h).min(src_h - 1);
        for dx in 0..dst_w {
            let sx = (dx * src_w / dst_w).min(src_w - 1);
            let s = (sy * src_w + sx) * 4;
            let d = (dy * dst_w + dx) * 4;
            out[d..d + 4].copy_from_slice(&src[s..s + 4]);
        }
    }
    out
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn window_filter_excludes_self_hachimi_and_shell() {
        assert!(!should_include_app("chrome", "Chrome_WidgetWin_1", 100, 100));
        assert!(!should_include_app("hachimi", "Window", 200, 100));
        assert!(!should_include_app("HachimiLive.exe", "Window", 201, 100));
        assert!(!should_include_app("hachimi-display-win", "Window", 202, 100));
        assert!(!should_include_app("explorer", "Shell_TrayWnd", 203, 100));
        assert!(!should_include_app("SearchHost", "Windows.UI.Core.CoreWindow", 204, 100));

        assert!(should_include_app("chrome", "Chrome_WidgetWin_1", 300, 100));
        assert!(should_include_app("Code", "Chrome_WidgetWin_1", 301, 100));
    }

    #[test]
    fn launch_app_rejects_empty_name() {
        assert_eq!(launch_app(""), Err("app name cannot be empty".to_string()));
        assert_eq!(
            launch_app("   "),
            Err("app name cannot be empty".to_string())
        );
    }

    #[test]
    fn shortcut_scoring_ranks_exact_prefix_contains_and_aliases() {
        let chrome_queries = build_app_queries("Chrome");
        assert_eq!(score_shortcut_stem("Google Chrome", &chrome_queries), 100);
        assert_eq!(
            score_shortcut_stem("Google Chrome Beta", &chrome_queries),
            70
        );
        assert_eq!(
            score_shortcut_stem("Portable Chrome", &chrome_queries),
            40
        );
        assert_eq!(score_shortcut_stem("Firefox", &chrome_queries), 0);

        let feishu_queries = build_app_queries("feishu");
        assert_eq!(score_shortcut_stem("飞书", &feishu_queries), 100);
        assert_eq!(score_shortcut_stem("Lark", &feishu_queries), 100);

        let vscode_queries = build_app_queries("vscode");
        assert_eq!(
            score_shortcut_stem("Visual Studio Code", &vscode_queries),
            100
        );
    }

    #[test]
    fn fallback_executable_maps_known_and_validates_tokens() {
        assert_eq!(
            resolve_fallback_executable("Notepad"),
            Some("notepad".to_string())
        );
        assert_eq!(
            resolve_fallback_executable("记事本"),
            Some("notepad".to_string())
        );
        assert_eq!(
            resolve_fallback_executable("Microsoft Edge"),
            Some("msedge".to_string())
        );
        assert_eq!(
            resolve_fallback_executable("Visual Studio Code"),
            Some("code".to_string())
        );
        assert_eq!(
            resolve_fallback_executable("slack.exe"),
            Some("slack.exe".to_string())
        );
        assert_eq!(resolve_fallback_executable("notepad & calc"), None);
        assert_eq!(resolve_fallback_executable(".."), None);
        assert_eq!(resolve_fallback_executable("-flag"), None);
    }

    #[test]
    fn identifies_popup_and_menu_windows_vs_normal_windows() {
        assert!(is_popup_window_meta("#32768", 0, 0));
        assert!(is_popup_window_meta("ComboLBox", 0, 0));
        assert!(is_popup_window_meta(
            "Chrome_WidgetWin_1",
            WS_POPUP.0,
            WS_EX_TOPMOST.0
        ));
        assert!(!is_popup_window_meta(
            "Chrome_WidgetWin_1",
            WS_CAPTION.0,
            0
        ));
        assert!(!is_popup_window_meta(
            "Chrome_WidgetWin_1",
            WS_POPUP.0 | WS_CAPTION.0,
            WS_EX_TOPMOST.0
        ));
    }
}
