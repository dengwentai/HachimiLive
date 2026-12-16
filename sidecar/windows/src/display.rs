use std::ffi::OsString;
use std::fs::OpenOptions;
use std::io::Write;
use std::os::windows::ffi::OsStringExt;
use std::thread;
use std::time::Duration;
use windows::core::PCWSTR;
use windows::Win32::Devices::Display::{SetDisplayConfig, SDC_APPLY, SDC_TOPOLOGY_EXTEND};
use windows::Win32::Foundation::{BOOL, LPARAM, POINTL, RECT};
use windows::Win32::Graphics::Gdi::{
    ChangeDisplaySettingsExW, EnumDisplayDevicesW, EnumDisplayMonitors, EnumDisplaySettingsW,
    GetMonitorInfoW, CDS_NORESET, CDS_TYPE, CDS_UPDATEREGISTRY, DEVMODEW, DISPLAY_DEVICEW,
    DISP_CHANGE_SUCCESSFUL, DM_BITSPERPEL, DM_DISPLAYFREQUENCY, DM_PELSHEIGHT, DM_PELSWIDTH,
    DM_POSITION, ENUM_CURRENT_SETTINGS, ENUM_DISPLAY_SETTINGS_MODE, HDC, HMONITOR, MONITORINFO,
    MONITORINFOEXW,
};
use windows::Win32::UI::HiDpi::{
    SetProcessDpiAwarenessContext, DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2,
};
use windows::Win32::UI::WindowsAndMessaging::{
    GetSystemMetrics, MONITORINFOF_PRIMARY, SM_CXVIRTUALSCREEN, SM_CYVIRTUALSCREEN,
    SM_XVIRTUALSCREEN, SM_YVIRTUALSCREEN,
};

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum TargetKind {
    VirtualIdd,
    SecondaryPhysical,
    PrimaryFallback,
}

#[derive(Debug, Clone)]
pub struct DisplayTarget {
    pub display_id: u32,
    pub hmonitor_raw: isize,
    pub device_name: String,
    pub adapter_string: String,
    pub bounds: RectI32,
    pub work_area: RectI32,
    pub primary_bounds: RectI32,
    pub primary_work_area: RectI32,
    pub logical_width: i32,
    pub logical_height: i32,
    pub kind: TargetKind,
    pub vdd_attached_by_hachimi: bool,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct RectI32 {
    pub left: i32,
    pub top: i32,
    pub right: i32,
    pub bottom: i32,
}

impl RectI32 {
    pub fn from_win(r: RECT) -> Self {
        Self {
            left: r.left,
            top: r.top,
            right: r.right,
            bottom: r.bottom,
        }
    }

    pub fn width(&self) -> i32 {
        (self.right - self.left).max(0)
    }

    pub fn height(&self) -> i32 {
        (self.bottom - self.top).max(0)
    }

    pub fn contains_point(&self, x: i32, y: i32) -> bool {
        x >= self.left && x < self.right && y >= self.top && y < self.bottom
    }

    pub fn intersects(&self, other: RectI32) -> bool {
        self.left < other.right
            && self.right > other.left
            && self.top < other.bottom
            && self.bottom > other.top
    }

    pub fn clamp_point(&self, x: i32, y: i32) -> (i32, i32) {
        let max_x = (self.right - 1).max(self.left);
        let max_y = (self.bottom - 1).max(self.top);
        (x.clamp(self.left, max_x), y.clamp(self.top, max_y))
    }
}

pub fn compute_diagonal_parking_origin<'a, I>(physical_bounds: I) -> (i32, i32)
where
    I: IntoIterator<Item = &'a RectI32>,
{
    let mut iter = physical_bounds.into_iter();
    let Some(first) = iter.next() else {
        return (0, 0);
    };
    let mut max_right = first.right;
    let mut max_bottom = first.bottom;
    for r in iter {
        max_right = max_right.max(r.right);
        max_bottom = max_bottom.max(r.bottom);
    }
    (max_right, max_bottom)
}

pub fn shares_edge_with_any<'a, I>(virtual_bounds: RectI32, physical_bounds: I) -> bool
where
    I: IntoIterator<Item = &'a RectI32>,
{
    for r in physical_bounds {
        if virtual_bounds.intersects(*r) {
            return true;
        }
        let touch_x = virtual_bounds.left == r.right || virtual_bounds.right == r.left;
        let overlap_y = virtual_bounds.top.max(r.top) < virtual_bounds.bottom.min(r.bottom);
        if touch_x && overlap_y {
            return true;
        }
        let touch_y = virtual_bounds.top == r.bottom || virtual_bounds.bottom == r.top;
        let overlap_x = virtual_bounds.left.max(r.left) < virtual_bounds.right.min(r.right);
        if touch_y && overlap_x {
            return true;
        }
    }
    false
}

impl DisplayTarget {
    pub fn is_virtual(&self) -> bool {
        matches!(self.kind, TargetKind::VirtualIdd | TargetKind::SecondaryPhysical)
    }

    pub fn hmonitor(&self) -> HMONITOR {
        HMONITOR(self.hmonitor_raw as *mut std::ffi::c_void)
    }

    pub fn local_to_screen(&self, x: f64, y: f64) -> (i32, i32) {
        let lw = self.logical_width.max(1);
        let lh = self.logical_height.max(1);
        let pw = self.bounds.width().max(1);
        let ph = self.bounds.height().max(1);

        let cx = x.clamp(0.0, (lw - 1) as f64);
        let cy = y.clamp(0.0, (lh - 1) as f64);

        let px = if lw == pw {
            cx.round() as i32
        } else {
            (cx * (pw - 1) as f64 / (lw - 1).max(1) as f64).round() as i32
        };
        let py = if lh == ph {
            cy.round() as i32
        } else {
            (cy * (ph - 1) as f64 / (lh - 1).max(1) as f64).round() as i32
        };
        (self.bounds.left + px, self.bounds.top + py)
    }

    pub fn screen_to_local(&self, sx: f64, sy: f64) -> (i32, i32) {
        let lw = self.logical_width.max(1);
        let lh = self.logical_height.max(1);
        let pw = self.bounds.width().max(1);
        let ph = self.bounds.height().max(1);

        let rx = sx - self.bounds.left as f64;
        let ry = sy - self.bounds.top as f64;

        let lx = if lw == pw {
            rx
        } else {
            rx * (lw - 1).max(1) as f64 / (pw - 1).max(1) as f64
        };
        let ly = if lh == ph {
            ry
        } else {
            ry * (lh - 1).max(1) as f64 / (ph - 1).max(1) as f64
        };
        (
            lx.round().clamp(0.0, (lw - 1) as f64) as i32,
            ly.round().clamp(0.0, (lh - 1) as f64) as i32,
        )
    }

    pub fn screen_to_sendinput_abs(screen_x: i32, screen_y: i32) -> (i32, i32) {
        let (vx, vy, vw, vh) = virtual_desktop_bounds();
        normalize_virtual_desktop_coords(screen_x, screen_y, vx, vy, vw, vh)
    }
}

pub fn enable_per_monitor_dpi_v2() {
    unsafe {
        let _ = SetProcessDpiAwarenessContext(DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2);
    }
}

pub fn virtual_desktop_bounds() -> (i32, i32, i32, i32) {
    unsafe {
        let vx = GetSystemMetrics(SM_XVIRTUALSCREEN);
        let vy = GetSystemMetrics(SM_YVIRTUALSCREEN);
        let vw = GetSystemMetrics(SM_CXVIRTUALSCREEN).max(1);
        let vh = GetSystemMetrics(SM_CYVIRTUALSCREEN).max(1);
        (vx, vy, vw, vh)
    }
}

pub fn normalize_virtual_desktop_coords(
    screen_x: i32,
    screen_y: i32,
    vx: i32,
    vy: i32,
    vw: i32,
    vh: i32,
) -> (i32, i32) {
    let denom_w = (vw - 1).max(1) as f64;
    let denom_h = (vh - 1).max(1) as f64;
    let nx = (((screen_x - vx) as f64 * 65535.0) / denom_w)
        .round()
        .clamp(0.0, 65535.0) as i32;
    let ny = (((screen_y - vy) as f64 * 65535.0) / denom_h)
        .round()
        .clamp(0.0, 65535.0) as i32;
    (nx, ny)
}

#[derive(Debug, Clone)]
struct MonitorCandidate {
    hmonitor_raw: isize,
    device_name: String,
    adapter_string: String,
    bounds: RectI32,
    work_area: RectI32,
    is_primary: bool,
    is_virtual_driver: bool,
}

pub fn compute_logical_size(phys_w: i32, phys_h: i32, req_w: i32, req_h: i32) -> (i32, i32) {
    let pw = phys_w.max(1);
    let ph = phys_h.max(1);
    let cap_w = req_w.clamp(640, 1920);
    let cap_h = req_h.clamp(480, 1200);
    if pw <= cap_w && ph <= cap_h {
        return (pw, ph);
    }
    let scale = (cap_w as f64 / pw as f64).min(cap_h as f64 / ph as f64);
    let lw = ((pw as f64 * scale).round() as i32).max(320);
    let lh = ((ph as f64 * scale).round() as i32).max(240);
    (lw, lh)
}

const VDD_PIPE_PATH: &str = r"\\.\pipe\MTTVirtualDisplayPipe";

pub fn try_vdd_pipe_command(cmd: &str) -> bool {
    let Ok(mut pipe) = OpenOptions::new().write(true).open(VDD_PIPE_PATH) else {
        return false;
    };
    pipe.write_all(cmd.as_bytes()).is_ok() && pipe.flush().is_ok()
}

pub fn detach_vdd_if_managed(target: &DisplayTarget) {
    if target.vdd_attached_by_hachimi {
        let _ = try_vdd_pipe_command("SETDISPLAYCOUNT 0\n");
    }
}

pub fn has_virtual_display_adapter() -> bool {
    unsafe {
        let mut idx = 0u32;
        loop {
            let mut adapter = DISPLAY_DEVICEW {
                cb: std::mem::size_of::<DISPLAY_DEVICEW>() as u32,
                ..Default::default()
            };
            if !EnumDisplayDevicesW(PCWSTR::null(), idx, &mut adapter, 0).as_bool() {
                break;
            }
            let adapter_str = utf16_z_to_string(&adapter.DeviceString);
            if is_virtual_adapter_name(&adapter_str) {
                return true;
            }
            idx += 1;
        }
    }
    false
}

pub fn ensure_extend_topology() -> bool {
    unsafe {
        let status = SetDisplayConfig(None, None, SDC_TOPOLOGY_EXTEND | SDC_APPLY);
        eprintln!("[hachimi-display-win] SetDisplayConfig(EXTEND) status={status}");
        status == 0
    }
}

pub fn discover_target_display(req_w: i32, req_h: i32) -> Result<DisplayTarget, String> {
    let mut candidates = enumerate_monitors();
    if candidates.is_empty() {
        return Err("no active Windows monitors found".to_string());
    }

    let mut vdd_attached_by_hachimi = false;
    let has_virtual_or_secondary = candidates.iter().any(|m| m.is_virtual_driver || !m.is_primary);
    if !has_virtual_or_secondary {
        let pipe_ok = try_vdd_pipe_command("SETDISPLAYCOUNT 1\n");
        let adapter_present = has_virtual_display_adapter();
        if pipe_ok || adapter_present {
            let _ = ensure_extend_topology();
            for _ in 0..20 {
                thread::sleep(Duration::from_millis(100));
                let refreshed = enumerate_monitors();
                if refreshed.iter().any(|m| m.is_virtual_driver || !m.is_primary) {
                    candidates = refreshed;
                    vdd_attached_by_hachimi = pipe_ok && !adapter_present;
                    break;
                }
            }
        }
    }

    for m in &candidates {
        eprintln!(
            "[hachimi-display-win] monitor {} ({}) {}x{}@({},{}) primary={} vdd={}",
            m.device_name,
            m.adapter_string,
            m.bounds.width(),
            m.bounds.height(),
            m.bounds.left,
            m.bounds.top,
            m.is_primary,
            m.is_virtual_driver
        );
    }

    let primary_mon = candidates
        .iter()
        .find(|m| m.is_primary)
        .unwrap_or(&candidates[0]);
    let mut primary_bounds = primary_mon.bounds;
    let mut primary_work_area = primary_mon.work_area;

    let (mut chosen, kind) = if let Some(v) = candidates
        .iter()
        .find(|m| m.is_virtual_driver && !m.is_primary)
    {
        (v.clone(), TargetKind::VirtualIdd)
    } else if let Some(s) = candidates.iter().find(|m| !m.is_primary) {
        (s.clone(), TargetKind::SecondaryPhysical)
    } else if let Some(v) = candidates.iter().find(|m| m.is_virtual_driver) {
        (v.clone(), TargetKind::VirtualIdd)
    } else {
        (
            candidates
                .iter()
                .find(|m| m.is_primary)
                .unwrap_or(&candidates[0])
                .clone(),
            TargetKind::PrimaryFallback,
        )
    };

    if kind == TargetKind::VirtualIdd {
        let physical_rects: Vec<RectI32> = candidates
            .iter()
            .filter(|m| !m.device_name.eq_ignore_ascii_case(&chosen.device_name))
            .map(|m| m.bounds)
            .collect();
        let needs_resize = chosen.bounds.width() != req_w || chosen.bounds.height() != req_h;
        let needs_reposition =
            !physical_rects.is_empty() && shares_edge_with_any(chosen.bounds, &physical_rects);
        let park_origin = (!physical_rects.is_empty())
            .then(|| compute_diagonal_parking_origin(&physical_rects));

        if (needs_resize || needs_reposition)
            && configure_virtual_display_geometry(&chosen.device_name, req_w, req_h, park_origin)
        {
            thread::sleep(Duration::from_millis(150));
            let refreshed = enumerate_monitors();
            if let Some(p) = refreshed.iter().find(|m| m.is_primary) {
                primary_bounds = p.bounds;
                primary_work_area = p.work_area;
            }
            if let Some(updated) = refreshed
                .into_iter()
                .find(|m| m.device_name.eq_ignore_ascii_case(&chosen.device_name))
            {
                chosen = updated;
            }
        }
    }

    let display_id = stable_display_id(&chosen.device_name, chosen.hmonitor_raw);
    let (logical_width, logical_height) =
        compute_logical_size(chosen.bounds.width(), chosen.bounds.height(), req_w, req_h);
    Ok(DisplayTarget {
        display_id,
        hmonitor_raw: chosen.hmonitor_raw,
        device_name: chosen.device_name,
        adapter_string: chosen.adapter_string,
        bounds: chosen.bounds,
        work_area: chosen.work_area,
        primary_bounds,
        primary_work_area,
        logical_width,
        logical_height,
        kind,
        vdd_attached_by_hachimi,
    })
}

fn configure_virtual_display_geometry(
    device_name: &str,
    req_w: i32,
    req_h: i32,
    park_origin: Option<(i32, i32)>,
) -> bool {
    if req_w < 320 || req_h < 240 {
        return false;
    }
    let mut wide: Vec<u16> = device_name.encode_utf16().collect();
    wide.push(0);

    let mut exact_match: Option<DEVMODEW> = None;
    let mut best_larger: Option<DEVMODEW> = None;

    unsafe {
        let mut idx = 0u32;
        loop {
            let mut mode = DEVMODEW {
                dmSize: std::mem::size_of::<DEVMODEW>() as u16,
                ..Default::default()
            };
            if !EnumDisplaySettingsW(
                PCWSTR(wide.as_ptr()),
                ENUM_DISPLAY_SETTINGS_MODE(idx),
                &mut mode,
            )
            .as_bool()
            {
                break;
            }
            idx += 1;
            if mode.dmBitsPerPel < 24 {
                continue;
            }
            let mw = mode.dmPelsWidth as i32;
            let mh = mode.dmPelsHeight as i32;
            let hz = mode.dmDisplayFrequency;

            if mw == req_w && mh == req_h {
                let replace = match exact_match {
                    None => true,
                    Some(prev) => prefer_refresh_hz(hz, prev.dmDisplayFrequency),
                };
                if replace {
                    exact_match = Some(mode);
                }
            } else if mw >= req_w && mh >= req_h {
                let area = (mw as i64) * (mh as i64);
                let replace = match best_larger {
                    None => true,
                    Some(prev) => {
                        let prev_area = (prev.dmPelsWidth as i64) * (prev.dmPelsHeight as i64);
                        area < prev_area
                            || (area == prev_area && prefer_refresh_hz(hz, prev.dmDisplayFrequency))
                    }
                };
                if replace {
                    best_larger = Some(mode);
                }
            }
        }

        let mut current = DEVMODEW {
            dmSize: std::mem::size_of::<DEVMODEW>() as u16,
            ..Default::default()
        };
        let fallback_current = EnumDisplaySettingsW(
            PCWSTR(wide.as_ptr()),
            ENUM_CURRENT_SETTINGS,
            &mut current,
        )
        .as_bool()
        .then_some(current);

        let Some(base_mode) = exact_match.or(best_larger).or(fallback_current) else {
            eprintln!(
                "[hachimi-display-win] no display mode >= {}x{} enumerated on {}",
                req_w, req_h, device_name
            );
            return false;
        };

        if let Some((px, py)) = park_origin {
            let mut positioned = base_mode;
            positioned.Anonymous1.Anonymous2.dmPosition = POINTL { x: px, y: py };
            positioned.dmFields =
                DM_PELSWIDTH | DM_PELSHEIGHT | DM_BITSPERPEL | DM_DISPLAYFREQUENCY | DM_POSITION;
            let staged = ChangeDisplaySettingsExW(
                PCWSTR(wide.as_ptr()),
                Some(&positioned),
                None,
                CDS_UPDATEREGISTRY | CDS_NORESET,
                None,
            );
            if staged == DISP_CHANGE_SUCCESSFUL {
                let applied =
                    ChangeDisplaySettingsExW(PCWSTR::null(), None, None, CDS_TYPE(0), None);
                eprintln!(
                    "[hachimi-display-win] ChangeDisplaySettingsExW({} -> {}x{}@({},{}) {}Hz) status={}",
                    device_name,
                    positioned.dmPelsWidth,
                    positioned.dmPelsHeight,
                    px,
                    py,
                    positioned.dmDisplayFrequency,
                    applied.0
                );
                if applied == DISP_CHANGE_SUCCESSFUL {
                    return true;
                }
            }
        }

        let mut chosen = base_mode;
        chosen.dmFields = DM_PELSWIDTH | DM_PELSHEIGHT | DM_BITSPERPEL | DM_DISPLAYFREQUENCY;
        let status = ChangeDisplaySettingsExW(
            PCWSTR(wide.as_ptr()),
            Some(&chosen),
            None,
            CDS_UPDATEREGISTRY,
            None,
        );
        eprintln!(
            "[hachimi-display-win] ChangeDisplaySettingsExW({} -> {}x{}@{}Hz) status={}",
            device_name, chosen.dmPelsWidth, chosen.dmPelsHeight, chosen.dmDisplayFrequency, status.0
        );
        status == DISP_CHANGE_SUCCESSFUL
    }
}

fn prefer_refresh_hz(candidate: u32, current: u32) -> bool {
    if candidate == 60 {
        return current != 60;
    }
    if current == 60 {
        return false;
    }
    candidate > current
}

fn stable_display_id(device_name: &str, hmonitor_raw: isize) -> u32 {
    let mut hash: u32 = 2166136261;
    for b in device_name.as_bytes() {
        hash ^= *b as u32;
        hash = hash.wrapping_mul(16777619);
    }
    if hash == 0 {
        (hmonitor_raw as u32).max(1)
    } else {
        hash
    }
}

fn is_virtual_adapter_name(adapter: &str) -> bool {
    let lower = adapter.to_ascii_lowercase();
    lower.contains("virtual display")
        || lower.contains("idd")
        || lower.contains("parsec")
        || lower.contains("sudovda")
        || lower.contains("mtt")
        || lower.contains("usb mobile monitor")
}

fn enumerate_monitors() -> Vec<MonitorCandidate> {
    unsafe extern "system" fn enum_cb(
        hmon: HMONITOR,
        _hdc: HDC,
        _rect: *mut RECT,
        data: LPARAM,
    ) -> BOOL {
        let out = &mut *(data.0 as *mut Vec<MonitorCandidate>);
        let mut info = MONITORINFOEXW {
            monitorInfo: MONITORINFO {
                cbSize: std::mem::size_of::<MONITORINFOEXW>() as u32,
                ..Default::default()
            },
            ..Default::default()
        };
        if GetMonitorInfoW(hmon, &mut info.monitorInfo as *mut MONITORINFO).as_bool() {
            let device_name = utf16_z_to_string(&info.szDevice);
            let adapter_string = query_adapter_string(&device_name);
            let is_primary = (info.monitorInfo.dwFlags & MONITORINFOF_PRIMARY) != 0;
            let is_virtual_driver = is_virtual_adapter_name(&adapter_string);
            out.push(MonitorCandidate {
                hmonitor_raw: hmon.0 as isize,
                device_name,
                adapter_string,
                bounds: RectI32::from_win(info.monitorInfo.rcMonitor),
                work_area: RectI32::from_win(info.monitorInfo.rcWork),
                is_primary,
                is_virtual_driver,
            });
        }
        BOOL(1)
    }

    let mut list: Vec<MonitorCandidate> = Vec::new();
    unsafe {
        let _ = EnumDisplayMonitors(
            HDC::default(),
            None,
            Some(enum_cb),
            LPARAM((&mut list as *mut Vec<MonitorCandidate>) as isize),
        );
    }
    list
}

fn query_adapter_string(device_name: &str) -> String {
    let mut parts: Vec<String> = Vec::new();
    unsafe {
        let mut idx = 0u32;
        loop {
            let mut adapter = DISPLAY_DEVICEW {
                cb: std::mem::size_of::<DISPLAY_DEVICEW>() as u32,
                ..Default::default()
            };
            if !EnumDisplayDevicesW(PCWSTR::null(), idx, &mut adapter, 0).as_bool() {
                break;
            }
            if utf16_z_to_string(&adapter.DeviceName).eq_ignore_ascii_case(device_name) {
                let s = utf16_z_to_string(&adapter.DeviceString);
                if !s.is_empty() {
                    parts.push(s);
                }
                break;
            }
            idx += 1;
        }

        let mut wide: Vec<u16> = device_name.encode_utf16().collect();
        wide.push(0);
        let mut dd = DISPLAY_DEVICEW {
            cb: std::mem::size_of::<DISPLAY_DEVICEW>() as u32,
            ..Default::default()
        };
        if EnumDisplayDevicesW(PCWSTR(wide.as_ptr()), 0, &mut dd, 0).as_bool() {
            let mon_str = utf16_z_to_string(&dd.DeviceString);
            if !mon_str.is_empty() && !parts.iter().any(|p| p.eq_ignore_ascii_case(&mon_str)) {
                parts.push(mon_str);
            }
        }
    }
    parts.join(" / ")
}

pub fn utf16_z_to_string(buf: &[u16]) -> String {
    let len = buf.iter().position(|&c| c == 0).unwrap_or(buf.len());
    OsString::from_wide(&buf[..len])
        .to_string_lossy()
        .into_owned()
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn normalizes_negative_secondary_monitor_coords() {
        let (nx, ny) = normalize_virtual_desktop_coords(-1280, 0, -1280, 0, 3200, 1080);
        assert_eq!((nx, ny), (0, 0));

        let (nx2, ny2) = normalize_virtual_desktop_coords(1919, 1079, -1280, 0, 3200, 1080);
        assert_eq!((nx2, ny2), (65535, 65535));
    }

    #[test]
    fn scales_hidpi_monitors_preserving_aspect_ratio() {
        assert_eq!(compute_logical_size(3072, 1920, 1280, 800), (1280, 800));
        assert_eq!(compute_logical_size(1920, 1080, 1280, 800), (1280, 720));
        assert_eq!(compute_logical_size(1280, 800, 1280, 800), (1280, 800));

        let target = DisplayTarget {
            display_id: 1,
            hmonitor_raw: 0,
            device_name: "DISPLAY1".to_string(),
            adapter_string: String::new(),
            bounds: RectI32 {
                left: 0,
                top: 0,
                right: 3072,
                bottom: 1920,
            },
            work_area: RectI32 {
                left: 0,
                top: 0,
                right: 3072,
                bottom: 1872,
            },
            primary_bounds: RectI32 {
                left: 0,
                top: 0,
                right: 3072,
                bottom: 1920,
            },
            primary_work_area: RectI32 {
                left: 0,
                top: 0,
                right: 3072,
                bottom: 1872,
            },
            logical_width: 1280,
            logical_height: 800,
            kind: TargetKind::PrimaryFallback,
            vdd_attached_by_hachimi: false,
        };
        assert_eq!(target.local_to_screen(0.0, 0.0), (0, 0));
        assert_eq!(target.local_to_screen(1279.0, 799.0), (3071, 1919));
        assert_eq!(target.screen_to_local(0.0, 0.0), (0, 0));
        assert_eq!(target.screen_to_local(3071.0, 1919.0), (1279, 799));
        assert_eq!(target.screen_to_local(1535.5, 959.5), (640, 400));
        assert!(target.bounds.intersects(RectI32 {
            left: -10,
            top: 100,
            right: 20,
            bottom: 200,
        }));
        assert!(!target.bounds.intersects(RectI32 {
            left: 3072,
            top: 0,
            right: 4000,
            bottom: 800,
        }));
    }

    #[test]
    fn detects_virtual_adapter_strings() {
        assert!(is_virtual_adapter_name("Virtual Display Driver (HDR)"));
        assert!(is_virtual_adapter_name("Parsec Virtual Display Adapter"));
        assert!(is_virtual_adapter_name("SudoVDA Adapter"));
        assert!(!is_virtual_adapter_name("NVIDIA GeForce RTX 4090"));
    }

    #[test]
    fn diagonal_parking_origin_eliminates_shared_edges() {
        let primary = RectI32 {
            left: 0,
            top: 0,
            right: 2560,
            bottom: 1440,
        };
        let side_by_side = RectI32 {
            left: 2560,
            top: 0,
            right: 3840,
            bottom: 800,
        };
        assert!(shares_edge_with_any(side_by_side, &[primary]));

        let (px, py) = compute_diagonal_parking_origin(&[primary]);
        assert_eq!((px, py), (2560, 1440));
        let parked = RectI32 {
            left: px,
            top: py,
            right: px + 1280,
            bottom: py + 800,
        };
        assert!(!shares_edge_with_any(parked, &[primary]));
        assert_eq!(primary.clamp_point(2565, 620), (2559, 620));
    }
}
