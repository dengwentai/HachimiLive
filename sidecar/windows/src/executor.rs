use crate::ax::capture_uia_snapshot;
use crate::capture::{encode_agent_frame_jpeg, now_ms, CapturedFrame, FrameStream};
use crate::classifier::{
    classify, diff_ratio, is_actively_moving, is_wait_settled, should_settle_early, RingFrame,
};
use crate::display::{DisplayTarget, RectI32, TargetKind};
use crate::wire::{
    AgentCursorEvent, CaptureAXSnapshotResult, CaptureResult, ChunkAction, ExecuteChunkParams,
    ExecuteChunkResult, GetElementAtResult, InjectInputParams,
};
use std::collections::VecDeque;
use std::ffi::c_void;
use std::sync::atomic::{AtomicBool, AtomicI32, AtomicI64, AtomicU32, Ordering};
use std::sync::{mpsc, Arc, Mutex};
use std::thread::{self, JoinHandle};
use std::time::Duration;
use windows::core::Interface;
use windows::Win32::Foundation::{HANDLE, HGLOBAL, HWND, LPARAM, LRESULT, POINT, WPARAM};
use windows::Win32::Graphics::Gdi::ScreenToClient;
use windows::Win32::System::Com::{
    CoCreateInstance, CoInitializeEx, CoUninitialize, CLSCTX_INPROC_SERVER, COINIT_MULTITHREADED,
};
use windows::Win32::System::DataExchange::{
    CloseClipboard, CountClipboardFormats, EmptyClipboard, GetClipboardData,
    GetClipboardSequenceNumber, OpenClipboard, SetClipboardData,
};
use windows::Win32::System::Memory::{GlobalAlloc, GlobalLock, GlobalUnlock, GMEM_MOVEABLE};
use windows::Win32::System::StationsAndDesktops::{
    CloseDesktop, OpenInputDesktop, DESKTOP_ACCESS_FLAGS, DESKTOP_CONTROL_FLAGS,
};
use windows::Win32::System::Threading::{AttachThreadInput, GetCurrentThreadId};
use windows::Win32::UI::Accessibility::{
    CUIAutomation, IUIAutomation, IUIAutomationInvokePattern, IUIAutomationTogglePattern,
    UIA_ButtonControlTypeId, UIA_CheckBoxControlTypeId, UIA_InvokePatternId,
    UIA_MenuItemControlTypeId, UIA_RadioButtonControlTypeId, UIA_TabItemControlTypeId,
    UIA_TogglePatternId, UIA_ValuePatternId,
};
use windows::Win32::UI::Input::KeyboardAndMouse::{
    MapVirtualKeyW, SendInput, INPUT, INPUT_0, INPUT_KEYBOARD, INPUT_MOUSE, KEYBDINPUT,
    KEYBD_EVENT_FLAGS, KEYEVENTF_EXTENDEDKEY, KEYEVENTF_KEYUP, KEYEVENTF_UNICODE, MAPVK_VK_TO_VSC,
    MOUSEEVENTF_ABSOLUTE, MOUSEEVENTF_HWHEEL, MOUSEEVENTF_LEFTDOWN, MOUSEEVENTF_LEFTUP,
    MOUSEEVENTF_MIDDLEDOWN, MOUSEEVENTF_MIDDLEUP, MOUSEEVENTF_MOVE, MOUSEEVENTF_RIGHTDOWN,
    MOUSEEVENTF_RIGHTUP, MOUSEEVENTF_VIRTUALDESK, MOUSEEVENTF_WHEEL, MOUSEINPUT, VIRTUAL_KEY, VK_BACK, VK_CONTROL,
    VK_DELETE, VK_DIVIDE, VK_DOWN, VK_END, VK_ESCAPE, VK_F1, VK_F10, VK_F11, VK_F12, VK_F2, VK_F3,
    VK_F4, VK_F5, VK_F6, VK_F7, VK_F8, VK_F9, VK_HOME, VK_INSERT, VK_LEFT, VK_LWIN, VK_MENU,
    VK_NEXT, VK_OEM_1, VK_OEM_2, VK_OEM_3, VK_OEM_4, VK_OEM_5, VK_OEM_6, VK_OEM_7, VK_OEM_COMMA,
    VK_OEM_MINUS, VK_OEM_PERIOD, VK_OEM_PLUS, VK_PRIOR, VK_RCONTROL, VK_RETURN, VK_RIGHT, VK_RMENU,
    VK_RWIN, VK_SHIFT, VK_SPACE, VK_TAB, VK_UP,
};
use windows::Win32::UI::WindowsAndMessaging::{
    AllowSetForegroundWindow, BringWindowToTop, CallNextHookEx, DispatchMessageW, GetAncestor,
    GetCursorPos, GetForegroundWindow, GetGUIThreadInfo, GetMessageW, GetWindowThreadProcessId,
    PostMessageW, PostThreadMessageW, SetCursorPos, SetForegroundWindow, SetWindowsHookExW,
    TranslateMessage, UnhookWindowsHookEx, WindowFromPoint, ASFW_ANY, GA_ROOT, GUITHREADINFO,
    GUI_INMENUMODE, GUI_POPUPMENUMODE, KBDLLHOOKSTRUCT, MSG, MSLLHOOKSTRUCT, WH_KEYBOARD_LL,
    WH_MOUSE_LL, WM_MOUSEMOVE, WM_QUIT,
};

pub const HACHIMI_EVENT_TAG: usize = 0x48414348;
const CF_UNICODETEXT: u32 = 13;
const LLMHF_INJECTED: u32 = 0x0000_0001;
const LLKHF_INJECTED: u32 = 0x0000_0010;
const MAX_CANCELLED_IDS: usize = 64;
const DESKTOP_READOBJECTS_MASK: u32 = 0x0001;

static LAST_HUMAN_EVENT_MS: AtomicI64 = AtomicI64::new(0);
static HELD_MODIFIERS: AtomicU32 = AtomicU32::new(0);
static VIRTUAL_FENCE_ENABLED: AtomicBool = AtomicBool::new(false);
static VIRTUAL_FENCE_LEFT: AtomicI32 = AtomicI32::new(0);
static VIRTUAL_FENCE_TOP: AtomicI32 = AtomicI32::new(0);
static VIRTUAL_FENCE_RIGHT: AtomicI32 = AtomicI32::new(0);
static VIRTUAL_FENCE_BOTTOM: AtomicI32 = AtomicI32::new(0);
static PRIMARY_SAFE_LEFT: AtomicI32 = AtomicI32::new(0);
static PRIMARY_SAFE_TOP: AtomicI32 = AtomicI32::new(0);
static PRIMARY_SAFE_RIGHT: AtomicI32 = AtomicI32::new(0);
static PRIMARY_SAFE_BOTTOM: AtomicI32 = AtomicI32::new(0);
static LAST_SAFE_CURSOR_X: AtomicI32 = AtomicI32::new(0);
static LAST_SAFE_CURSOR_Y: AtomicI32 = AtomicI32::new(0);
static LAST_SAFE_CURSOR_VALID: AtomicBool = AtomicBool::new(false);

#[derive(Debug, Clone, Copy, PartialEq, Eq, PartialOrd, Ord)]
enum ExecLayer {
    Ax = 0,
    Cg = 2,
}

impl ExecLayer {
    fn wire_name(&self) -> &'static str {
        match self {
            ExecLayer::Ax => "AX",
            ExecLayer::Cg => "CG",
        }
    }
}

enum UiaReq {
    GetElementAt {
        x: i32,
        y: i32,
        reply: mpsc::Sender<GetElementAtResult>,
    },
    TryInvokeClick {
        x: i32,
        y: i32,
        reply: mpsc::Sender<bool>,
    },
    CaptureAXSnapshot {
        root_hwnds: Vec<isize>,
        target: DisplayTarget,
        reply: mpsc::Sender<CaptureAXSnapshotResult>,
    },
    IsPasswordFocused {
        reply: mpsc::Sender<bool>,
    },
    Shutdown,
}

struct ActionOutcome {
    layer: ExecLayer,
    keep_focus_open: bool,
    aborted_reason: Option<String>,
}

struct CancelState {
    active_chunk: Option<u64>,
    cancelled_flag: bool,
    pre_cancelled: VecDeque<u64>,
}

pub type AgentCursorCallback = Arc<dyn Fn(AgentCursorEvent) + Send + Sync>;

pub struct HybridExecutor {
    frame_stream: Arc<FrameStream>,
    cancel_state: Mutex<CancelState>,
    uia_tx: mpsc::Sender<UiaReq>,
    uia_thread: Mutex<Option<JoinHandle<()>>>,
    hook_tid: Arc<AtomicU32>,
    hook_running: Arc<AtomicBool>,
    hook_thread: Mutex<Option<JoinHandle<()>>>,
    drag_saved: Mutex<Option<(POINT, isize)>>,
    last_observed: Mutex<Option<RingFrame<CapturedFrame>>>,
    pending_restore_fg: Mutex<Option<isize>>,
    pending_stream_baseline: Mutex<Option<RingFrame<CapturedFrame>>>,
    agent_cursor_cb: Mutex<Option<AgentCursorCallback>>,
}

impl HybridExecutor {
    pub fn new(frame_stream: Arc<FrameStream>) -> Self {
        let (uia_tx, uia_rx) = mpsc::channel::<UiaReq>();
        let uia_thread = thread::Builder::new()
            .name("hachimi.uia".to_string())
            .spawn(move || uia_worker_loop(uia_rx))
            .expect("spawn uia thread");

        let hook_tid = Arc::new(AtomicU32::new(0));
        let hook_running = Arc::new(AtomicBool::new(true));
        let tid_clone = Arc::clone(&hook_tid);
        let run_clone = Arc::clone(&hook_running);
        let hook_thread = thread::Builder::new()
            .name("hachimi.input-hook".to_string())
            .spawn(move || input_hook_loop(tid_clone, run_clone))
            .expect("spawn input hook thread");

        Self {
            frame_stream,
            cancel_state: Mutex::new(CancelState {
                active_chunk: None,
                cancelled_flag: false,
                pre_cancelled: VecDeque::with_capacity(MAX_CANCELLED_IDS),
            }),
            uia_tx,
            uia_thread: Mutex::new(Some(uia_thread)),
            hook_tid,
            hook_running,
            hook_thread: Mutex::new(Some(hook_thread)),
            drag_saved: Mutex::new(None),
            last_observed: Mutex::new(None),
            pending_restore_fg: Mutex::new(None),
            pending_stream_baseline: Mutex::new(None),
            agent_cursor_cb: Mutex::new(None),
        }
    }

    pub fn set_agent_cursor_callback(&self, cb: AgentCursorCallback) {
        if let Ok(mut guard) = self.agent_cursor_cb.lock() {
            *guard = Some(cb);
        }
    }

    fn emit_agent_cursor(&self, ev: AgentCursorEvent) {
        let cb = self.agent_cursor_cb.lock().ok().and_then(|g| g.clone());
        if let Some(cb) = cb {
            cb(ev);
        }
    }

    pub fn record_observed_frame(&self, frame: RingFrame<CapturedFrame>) {
        if let Ok(mut guard) = self.last_observed.lock() {
            *guard = Some(frame);
        }
    }

    pub fn configure_virtual_fence(&self, target: &DisplayTarget) {
        PRIMARY_SAFE_LEFT.store(target.primary_bounds.left, Ordering::Relaxed);
        PRIMARY_SAFE_TOP.store(target.primary_bounds.top, Ordering::Relaxed);
        PRIMARY_SAFE_RIGHT.store(target.primary_bounds.right, Ordering::Relaxed);
        PRIMARY_SAFE_BOTTOM.store(target.primary_bounds.bottom, Ordering::Relaxed);

        let enable = target.kind == TargetKind::VirtualIdd
            && target.primary_bounds.width() > 0
            && target.primary_bounds.height() > 0
            && !target.bounds.intersects(target.primary_bounds);

        if enable {
            VIRTUAL_FENCE_LEFT.store(target.bounds.left, Ordering::Relaxed);
            VIRTUAL_FENCE_TOP.store(target.bounds.top, Ordering::Relaxed);
            VIRTUAL_FENCE_RIGHT.store(target.bounds.right, Ordering::Relaxed);
            VIRTUAL_FENCE_BOTTOM.store(target.bounds.bottom, Ordering::Relaxed);
            VIRTUAL_FENCE_ENABLED.store(true, Ordering::Release);

            if let Some(pt) = get_cursor_pos() {
                if target.bounds.contains_point(pt.x, pt.y) {
                    let cx = target.primary_bounds.left + target.primary_bounds.width() / 2;
                    let cy = target.primary_bounds.top + target.primary_bounds.height() / 2;
                    LAST_SAFE_CURSOR_X.store(cx, Ordering::Relaxed);
                    LAST_SAFE_CURSOR_Y.store(cy, Ordering::Relaxed);
                    LAST_SAFE_CURSOR_VALID.store(true, Ordering::Release);
                    set_cursor_pos(POINT { x: cx, y: cy });
                } else {
                    LAST_SAFE_CURSOR_X.store(pt.x, Ordering::Relaxed);
                    LAST_SAFE_CURSOR_Y.store(pt.y, Ordering::Relaxed);
                    LAST_SAFE_CURSOR_VALID.store(true, Ordering::Release);
                }
            }
        } else {
            VIRTUAL_FENCE_ENABLED.store(false, Ordering::Release);
        }
    }

    pub fn shutdown(&self) {
        release_held_modifiers();
        let _ = self.uia_tx.send(UiaReq::Shutdown);
        if let Ok(mut guard) = self.uia_thread.lock() {
            if let Some(h) = guard.take() {
                let _ = h.join();
            }
        }
        self.hook_running.store(false, Ordering::SeqCst);
        let tid = self.hook_tid.load(Ordering::SeqCst);
        if tid != 0 {
            unsafe {
                let _ = PostThreadMessageW(tid, WM_QUIT, WPARAM(0), LPARAM(0));
            }
        }
        if let Ok(mut guard) = self.hook_thread.lock() {
            if let Some(h) = guard.take() {
                let _ = h.join();
            }
        }
    }

    pub fn cancel_chunk(&self, chunk_id: u64) {
        let Ok(mut st) = self.cancel_state.lock() else {
            return;
        };
        if chunk_id == 0 {
            if st.active_chunk.is_some() {
                st.cancelled_flag = true;
            }
            drop(st);
            release_held_modifiers();
            return;
        }
        if st.active_chunk == Some(chunk_id) {
            st.cancelled_flag = true;
            drop(st);
            release_held_modifiers();
            return;
        }
        if !st.pre_cancelled.contains(&chunk_id) {
            if st.pre_cancelled.len() >= MAX_CANCELLED_IDS {
                st.pre_cancelled.pop_front();
            }
            st.pre_cancelled.push_back(chunk_id);
        }
    }

    fn begin_chunk(&self, chunk_id: u64) -> bool {
        let Ok(mut st) = self.cancel_state.lock() else {
            return false;
        };
        if let Some(pos) = st.pre_cancelled.iter().position(|&id| id == chunk_id) {
            st.pre_cancelled.remove(pos);
            st.active_chunk = None;
            st.cancelled_flag = false;
            return true;
        }
        st.active_chunk = Some(chunk_id);
        st.cancelled_flag = false;
        false
    }

    fn is_cancelled(&self) -> bool {
        self.cancel_state
            .lock()
            .map(|st| st.cancelled_flag)
            .unwrap_or(false)
    }

    fn end_chunk(&self) {
        if let Ok(mut st) = self.cancel_state.lock() {
            st.active_chunk = None;
            st.cancelled_flag = false;
        }
        release_held_modifiers();
    }

    pub fn get_element_at(&self, x: f64, y: f64, target: &DisplayTarget) -> GetElementAtResult {
        let (sx, sy) = target.local_to_screen(x, y);
        let (tx, rx) = mpsc::channel();
        if self
            .uia_tx
            .send(UiaReq::GetElementAt {
                x: sx,
                y: sy,
                reply: tx,
            })
            .is_err()
        {
            return GetElementAtResult::default();
        }
        rx.recv_timeout(Duration::from_millis(260))
            .unwrap_or_default()
    }

    fn try_uia_click(&self, sx: i32, sy: i32) -> bool {
        let (tx, rx) = mpsc::channel();
        if self
            .uia_tx
            .send(UiaReq::TryInvokeClick {
                x: sx,
                y: sy,
                reply: tx,
            })
            .is_err()
        {
            return false;
        }
        rx.recv_timeout(Duration::from_millis(180)).unwrap_or(false)
    }

    pub fn capture_ax_snapshot(&self, target: &DisplayTarget) -> CaptureAXSnapshotResult {
        let root_hwnds = crate::windows::snapshot_target_hwnds(target);
        if root_hwnds.is_empty() {
            return CaptureAXSnapshotResult::default();
        }
        let (tx, rx) = mpsc::channel();
        if self
            .uia_tx
            .send(UiaReq::CaptureAXSnapshot {
                root_hwnds,
                target: target.clone(),
                reply: tx,
            })
            .is_err()
        {
            return CaptureAXSnapshotResult::default();
        }
        rx.recv_timeout(Duration::from_millis(260))
            .unwrap_or_default()
    }

    fn is_secure_input_active(&self) -> bool {
        if is_secure_desktop_active() {
            return true;
        }
        let (tx, rx) = mpsc::channel();
        if self
            .uia_tx
            .send(UiaReq::IsPasswordFocused { reply: tx })
            .is_err()
        {
            return false;
        }
        rx.recv_timeout(Duration::from_millis(80)).unwrap_or(false)
    }

    pub fn execute_chunk(
        &self,
        params: ExecuteChunkParams,
        target: &DisplayTarget,
    ) -> Result<(ExecuteChunkResult, Vec<Vec<u8>>), String> {
        let pre_cancelled = self.begin_chunk(params.chunk_id);
        let baseline = self.frame_stream.capture_latest_or_screenshot()?;

        if pre_cancelled {
            if let Ok(mut guard) = self.pending_restore_fg.lock() {
                *guard = None;
            }
            if let Ok(mut guard) = self.pending_stream_baseline.lock() {
                *guard = None;
            }
            let jpeg = encode_agent_frame_jpeg(&baseline.payload)?;
            let frame = CaptureResult {
                seq: baseline.seq,
                width: baseline.width,
                height: baseline.height,
                status: "NO_CHANGE".to_string(),
                diff_ratio: 0.0,
                timestamps_ms: vec![baseline.timestamp_ms],
            };
            let res = ExecuteChunkResult {
                chunk_id: params.chunk_id,
                executed_count: 0,
                aborted_reason: Some("cancelled".to_string()),
                layer_used: ExecLayer::Ax.wire_name().to_string(),
                seq: frame.seq,
                width: frame.width,
                height: frame.height,
                status: frame.status.clone(),
                diff_ratio: frame.diff_ratio,
                timestamps_ms: frame.timestamps_ms.clone(),
                frame,
            };
            return Ok((res, vec![jpeg]));
        }

        let chunk_start_ms = now_ms();
        let saved_cursor = get_cursor_pos();
        let current_fg = get_foreground_hwnd();
        let saved_fg = if params.skip_settle {
            if let Ok(mut guard) = self.pending_restore_fg.lock() {
                if guard.is_none() {
                    *guard = Some(current_fg);
                }
                guard.unwrap_or(current_fg)
            } else {
                current_fg
            }
        } else if let Ok(mut guard) = self.pending_restore_fg.lock() {
            guard.take().unwrap_or(current_fg)
        } else {
            current_fg
        };

        let mut highest_layer = ExecLayer::Ax;
        let mut used_fg = false;
        let mut last_was_hover = false;
        let mut keep_focus_for_popup = false;
        let mut executed_count = 0usize;
        let mut aborted_reason: Option<String> = None;

        let is_standalone_wait = params.actions.len() == 1
            && params.actions[0].a.trim().eq_ignore_ascii_case("wait");

        let effective_baseline = if is_standalone_wait {
            if let Ok(mut guard) = self.pending_stream_baseline.lock() {
                *guard = None;
            }
            self.last_observed
                .lock()
                .ok()
                .and_then(|g| g.clone())
                .unwrap_or_else(|| baseline.clone())
        } else if params.skip_settle {
            if let Ok(mut guard) = self.pending_stream_baseline.lock() {
                if guard.is_none() {
                    *guard = Some(baseline.clone());
                }
                guard.clone().unwrap_or_else(|| baseline.clone())
            } else {
                baseline.clone()
            }
        } else if let Ok(mut guard) = self.pending_stream_baseline.lock() {
            guard.take().unwrap_or_else(|| baseline.clone())
        } else {
            baseline.clone()
        };

        if is_standalone_wait {
            let max_ms = params.actions[0].ms.unwrap_or(1000).clamp(100, 3000) as i64;
            let wait_start_ms = now_ms();
            let wait_deadline = wait_start_ms + max_ms;
            loop {
                if self.is_cancelled() {
                    aborted_reason = Some("cancelled".to_string());
                    break;
                }
                self.frame_stream.record_heartbeat_if_idle();
                let now = now_ms();
                let mut wait_window = self
                    .frame_stream
                    .frames_since(effective_baseline.timestamp_ms);
                if wait_window.is_empty() {
                    if let Some(latest) = self.frame_stream.latest() {
                        wait_window.push(latest);
                    }
                }
                if is_wait_settled(&effective_baseline, &wait_window, now, 280) {
                    break;
                }
                if now >= wait_deadline {
                    break;
                }
                let rem = (wait_deadline - now).clamp(1, 30) as u64;
                thread::sleep(Duration::from_millis(rem));
            }
            executed_count = 1;
        } else {
            for (idx, act) in params.actions.iter().enumerate() {
                if self.is_cancelled() {
                    aborted_reason = Some("cancelled".to_string());
                    break;
                }

                let verb = act.a.trim().to_ascii_lowercase();
                if idx > 0
                    && params.abort_diff_threshold > 0.0
                    && !matches!(verb.as_str(), "type" | "key" | "wait")
                {
                    if let Some(latest) = self.frame_stream.latest() {
                        if diff_ratio(&effective_baseline.grid, &latest.grid)
                            > params.abort_diff_threshold
                        {
                            aborted_reason = Some("diff_threshold_exceeded".to_string());
                            break;
                        }
                    }
                }

                let has_subsequent_kb = params.skip_settle
                    || params.actions[idx + 1..]
                        .iter()
                        .any(|a| matches!(a.a.trim().to_ascii_lowercase().as_str(), "type" | "key"));

                let is_last = idx + 1 == params.actions.len();
                let outcome = self.run_single_action(
                    act,
                    &verb,
                    target,
                    params.human_idle_ms,
                    has_subsequent_kb,
                    is_last && !params.skip_settle,
                )?;

                if let Some(reason) = outcome.aborted_reason {
                    aborted_reason = Some(reason);
                    break;
                }
                if outcome.layer > highest_layer {
                    highest_layer = outcome.layer;
                }
                if outcome.layer == ExecLayer::Cg {
                    used_fg = true;
                }
                last_was_hover = verb == "hover";
                keep_focus_for_popup = outcome.keep_focus_open;
                executed_count += 1;

                if !is_last && !self.is_cancelled() {
                    thread::sleep(Duration::from_millis(100));
                }
            }
        }

        if params.skip_settle && !is_standalone_wait {
            let latest = self
                .frame_stream
                .latest()
                .unwrap_or_else(|| baseline.clone());
            let d = diff_ratio(&effective_baseline.grid, &latest.grid);
            if aborted_reason.is_none()
                && params.abort_diff_threshold > 0.0
                && d > params.abort_diff_threshold
            {
                aborted_reason = Some("diff_threshold_exceeded".to_string());
            }
            self.end_chunk();
            let frame = CaptureResult {
                seq: latest.seq,
                width: latest.width,
                height: latest.height,
                status: "STATIC".to_string(),
                diff_ratio: d,
                timestamps_ms: vec![latest.timestamp_ms],
            };
            let res = ExecuteChunkResult {
                chunk_id: params.chunk_id,
                executed_count,
                aborted_reason,
                layer_used: highest_layer.wire_name().to_string(),
                seq: frame.seq,
                width: frame.width,
                height: frame.height,
                status: frame.status.clone(),
                diff_ratio: frame.diff_ratio,
                timestamps_ms: frame.timestamps_ms.clone(),
                frame,
            };
            return Ok((res, Vec::new()));
        }

        let defer_restore_for_hover = used_fg && last_was_hover;
        let had_pending_restore = !params.skip_settle && saved_fg != current_fg;
        if (used_fg || had_pending_restore) && !defer_restore_for_hover && !keep_focus_for_popup {
            let human_touched = LAST_HUMAN_EVENT_MS.load(Ordering::Relaxed) >= chunk_start_ms;
            if !human_touched {
                restore_foreground_hwnd(saved_fg);
            }
        }

        let mut window;
        if is_standalone_wait {
            self.frame_stream.record_heartbeat_if_idle();
            window = self
                .frame_stream
                .frames_since(effective_baseline.timestamp_ms);
            if window.is_empty() {
                if let Ok(latest) = self.frame_stream.capture_latest_or_screenshot() {
                    window.push(latest);
                }
            }
        } else {
            let settle_start_ms = now_ms();
            let base_deadline = settle_start_ms + 130;
            let mut settled_early = false;
            while now_ms() < base_deadline && !self.is_cancelled() {
                self.frame_stream.record_heartbeat_if_idle();
                window = self.frame_stream.frames_since(settle_start_ms);
                if should_settle_early(&baseline, &window) {
                    settled_early = true;
                    break;
                }
                thread::sleep(Duration::from_millis(15));
            }
            self.frame_stream.record_heartbeat_if_idle();
            window = self.frame_stream.frames_since(settle_start_ms);

            if !settled_early
                && !self.is_cancelled()
                && is_actively_moving(&baseline, &window, now_ms(), 120)
            {
                let dynamic_deadline = settle_start_ms + 450;
                while now_ms() < dynamic_deadline && !self.is_cancelled() {
                    thread::sleep(Duration::from_millis(30));
                    self.frame_stream.record_heartbeat_if_idle();
                    let now = now_ms();
                    window = self.frame_stream.frames_since(settle_start_ms);
                    if is_wait_settled(&baseline, &window, now, 180) {
                        break;
                    }
                }
            }

            if window.is_empty() {
                if let Ok(latest) = self.frame_stream.capture_latest_or_screenshot() {
                    window.push(latest);
                }
            }
        }

        if defer_restore_for_hover {
            let human_touched = LAST_HUMAN_EVENT_MS.load(Ordering::Relaxed) >= chunk_start_ms;
            if !human_touched {
                if let Some(pt) = saved_cursor {
                    set_cursor_pos(pt);
                }
                restore_foreground_hwnd(saved_fg);
            }
        }

        self.end_chunk();

        let cls = classify(&effective_baseline, &window);
        if let Some(last_ref) = cls.selected.last() {
            self.record_observed_frame(last_ref.clone());
        } else {
            self.record_observed_frame(effective_baseline.clone());
        }
        let mut jpegs = Vec::with_capacity(cls.selected.len());
        let mut timestamps = Vec::with_capacity(cls.selected.len());
        let mut last_seq = baseline.seq;
        let mut last_w = baseline.width;
        let mut last_h = baseline.height;

        for f in &cls.selected {
            let jpeg = encode_agent_frame_jpeg(&f.payload)?;
            jpegs.push(jpeg);
            timestamps.push(f.timestamp_ms);
            last_seq = f.seq;
            last_w = f.width;
            last_h = f.height;
        }

        let status_str = cls.status.as_str().to_string();
        let frame = CaptureResult {
            seq: last_seq,
            width: last_w,
            height: last_h,
            status: status_str.clone(),
            diff_ratio: cls.diff_ratio,
            timestamps_ms: timestamps.clone(),
        };
        let res = ExecuteChunkResult {
            chunk_id: params.chunk_id,
            executed_count,
            aborted_reason,
            layer_used: highest_layer.wire_name().to_string(),
            seq: last_seq,
            width: last_w,
            height: last_h,
            status: status_str,
            diff_ratio: cls.diff_ratio,
            timestamps_ms: timestamps,
            frame,
        };
        Ok((res, jpegs))
    }

    fn run_single_action(
        &self,
        act: &ChunkAction,
        verb: &str,
        target: &DisplayTarget,
        human_idle_ms: i32,
        has_subsequent_kb: bool,
        is_last: bool,
    ) -> Result<ActionOutcome, String> {
        let ok_layer = |layer: ExecLayer, keep_focus_open: bool| {
            Ok(ActionOutcome {
                layer,
                keep_focus_open,
                aborted_reason: None,
            })
        };
        match verb {
            "wait" => {
                let ms = act.ms.unwrap_or(1000).clamp(100, 5000) as u64;
                let mut remaining = ms;
                while remaining > 0 && !self.is_cancelled() {
                    let step = remaining.min(100);
                    thread::sleep(Duration::from_millis(step));
                    remaining -= step;
                }
                ok_layer(ExecLayer::Ax, false)
            }
            "click" => {
                let lx = act.x.unwrap_or(0.0);
                let ly = act.y.unwrap_or(0.0);
                let (sx, sy) = target.local_to_screen(lx, ly);
                if !has_subsequent_kb && self.try_uia_click(sx, sy) {
                    self.emit_agent_cursor(AgentCursorEvent {
                        kind: "click".to_string(),
                        x: lx,
                        y: ly,
                        x2: None,
                        y2: None,
                    });
                    return ok_layer(ExecLayer::Ax, false);
                }
                let is_popup = is_popup_target_at(sx, sy);
                self.wait_for_human_idle(human_idle_ms);
                with_saved_cursor(|| {
                    if !is_popup {
                        activate_window_at(sx, sy);
                    }
                    self.emit_agent_cursor(AgentCursorEvent {
                        kind: "click".to_string(),
                        x: lx,
                        y: ly,
                        x2: None,
                        y2: None,
                    });
                    send_mouse_click(sx, sy, MouseBtn::Left, 1);
                });
                ok_layer(ExecLayer::Cg, is_popup)
            }
            "dbl" | "double_click" => {
                let lx = act.x.unwrap_or(0.0);
                let ly = act.y.unwrap_or(0.0);
                let (sx, sy) = target.local_to_screen(lx, ly);
                let is_popup = is_popup_target_at(sx, sy);
                self.wait_for_human_idle(human_idle_ms);
                with_saved_cursor(|| {
                    if !is_popup {
                        activate_window_at(sx, sy);
                    }
                    self.emit_agent_cursor(AgentCursorEvent {
                        kind: "click".to_string(),
                        x: lx,
                        y: ly,
                        x2: None,
                        y2: None,
                    });
                    send_mouse_click(sx, sy, MouseBtn::Left, 2);
                });
                ok_layer(ExecLayer::Cg, is_popup)
            }
            "rclick" | "right_click" => {
                let lx = act.x.unwrap_or(0.0);
                let ly = act.y.unwrap_or(0.0);
                let (sx, sy) = target.local_to_screen(lx, ly);
                let is_popup = is_popup_target_at(sx, sy);
                self.wait_for_human_idle(human_idle_ms);
                with_saved_cursor(|| {
                    if !is_popup {
                        activate_window_at(sx, sy);
                    }
                    self.emit_agent_cursor(AgentCursorEvent {
                        kind: "click".to_string(),
                        x: lx,
                        y: ly,
                        x2: None,
                        y2: None,
                    });
                    send_mouse_click(sx, sy, MouseBtn::Right, 1);
                });
                // Right-click opens a context menu; restoring focus to Trice would dismiss it.
                ok_layer(ExecLayer::Cg, true)
            }
            "hover" => {
                let lx = act.x.unwrap_or(0.0);
                let ly = act.y.unwrap_or(0.0);
                let (sx, sy) = target.local_to_screen(lx, ly);
                self.wait_for_human_idle(human_idle_ms);
                let _ = is_last;
                with_saved_cursor(|| {
                    self.emit_agent_cursor(AgentCursorEvent {
                        kind: "hover".to_string(),
                        x: lx,
                        y: ly,
                        x2: None,
                        y2: None,
                    });
                    send_mouse_move(sx, sy);
                    thread::sleep(Duration::from_millis(24));
                });
                ok_layer(ExecLayer::Cg, false)
            }
            "drag" => {
                let lx1 = act.x.unwrap_or(0.0);
                let ly1 = act.y.unwrap_or(0.0);
                let lx2 = act.x2.unwrap_or(0.0);
                let ly2 = act.y2.unwrap_or(0.0);
                let (sx1, sy1) = target.local_to_screen(lx1, ly1);
                let (sx2, sy2) = target.local_to_screen(lx2, ly2);
                self.wait_for_human_idle(human_idle_ms);
                with_saved_cursor(|| {
                    activate_window_at(sx1, sy1);
                    self.emit_agent_cursor(AgentCursorEvent {
                        kind: "drag".to_string(),
                        x: lx1,
                        y: ly1,
                        x2: Some(lx2),
                        y2: Some(ly2),
                    });
                    send_mouse_drag(sx1, sy1, sx2, sy2);
                });
                ok_layer(ExecLayer::Cg, false)
            }
            "scroll" => {
                let def_x = target.logical_width as f64 / 2.0;
                let def_y = target.logical_height as f64 / 2.0;
                let lx = act.x.unwrap_or(def_x);
                let ly = act.y.unwrap_or(def_y);
                let (sx, sy) = target.local_to_screen(lx, ly);
                let dx = act.dx.unwrap_or(0.0).clamp(-10_000.0, 10_000.0);
                let default_dy = if act.dx.is_some() && dx != 0.0 { 0.0 } else { 120.0 };
                let dy = act.dy.unwrap_or(default_dy).clamp(-10_000.0, 10_000.0);
                let is_popup = is_popup_target_at(sx, sy);
                self.wait_for_human_idle(human_idle_ms);
                with_saved_cursor(|| {
                    if !is_popup {
                        activate_window_at(sx, sy);
                    }
                    self.emit_agent_cursor(AgentCursorEvent {
                        kind: "scroll".to_string(),
                        x: lx,
                        y: ly,
                        x2: None,
                        y2: None,
                    });
                    send_mouse_scroll(sx, sy, dy, dx);
                });
                ok_layer(ExecLayer::Cg, is_popup)
            }
            "type" => {
                let text = act.t.as_deref().unwrap_or("");
                self.wait_for_human_idle(human_idle_ms);
                activate_display_window_if_needed(target);
                if self.is_secure_input_active() {
                    return Ok(ActionOutcome {
                        layer: ExecLayer::Ax,
                        keep_focus_open: false,
                        aborted_reason: Some("secure_input_active".to_string()),
                    });
                }
                type_text(text, || self.is_cancelled());
                ok_layer(ExecLayer::Cg, false)
            }
            "key" => {
                let combo = act.k.as_deref().unwrap_or("");
                self.wait_for_human_idle(human_idle_ms);
                activate_display_window_if_needed(target);
                if self.is_secure_input_active() {
                    return Ok(ActionOutcome {
                        layer: ExecLayer::Ax,
                        keep_focus_open: false,
                        aborted_reason: Some("secure_input_active".to_string()),
                    });
                }
                send_key_combo(combo);
                ok_layer(ExecLayer::Cg, false)
            }
            other => Err(format!("unsupported action verb: {other}")),
        }
    }

    pub fn inject_input(&self, params: InjectInputParams, target: &DisplayTarget) -> bool {
        let kind = params.kind.trim().to_ascii_lowercase();
        match kind.as_str() {
            // M1 returns false so frontend falls back cleanly to standard DOM inject_input.
            "enter_portal" => false,
            "exit_portal" => true,
            "mouse_move" => {
                // Background hover only: never warp the user's physical cursor out of Trice.
                let (sx, sy) =
                    target.local_to_screen(params.x.unwrap_or(0.0), params.y.unwrap_or(0.0));
                post_background_mouse_move(sx, sy);
                true
            }
            "click" => {
                let (sx, sy) =
                    target.local_to_screen(params.x.unwrap_or(0.0), params.y.unwrap_or(0.0));
                let btn = parse_button(params.button.as_deref());
                let count = params.click_count.unwrap_or(1).clamp(1, 3) as usize;
                with_saved_cursor(|| {
                    activate_window_at(sx, sy);
                    send_mouse_click(sx, sy, btn, count);
                });
                true
            }
            "mouse_down" => {
                let (sx, sy) =
                    target.local_to_screen(params.x.unwrap_or(0.0), params.y.unwrap_or(0.0));
                let btn = parse_button(params.button.as_deref());
                if let (Some(pt), fg) = (get_cursor_pos(), get_foreground_hwnd()) {
                    if let Ok(mut g) = self.drag_saved.lock() {
                        *g = Some((pt, fg));
                    }
                }
                activate_window_at(sx, sy);
                send_mouse_down(sx, sy, btn);
                true
            }
            "mouse_drag" => {
                let (sx, sy) =
                    target.local_to_screen(params.x.unwrap_or(0.0), params.y.unwrap_or(0.0));
                send_mouse_move(sx, sy);
                true
            }
            "mouse_up" => {
                let (sx, sy) =
                    target.local_to_screen(params.x.unwrap_or(0.0), params.y.unwrap_or(0.0));
                let btn = parse_button(params.button.as_deref());
                send_mouse_up(sx, sy, btn);
                thread::sleep(Duration::from_millis(12));
                if let Ok(mut g) = self.drag_saved.lock() {
                    if let Some((pt, fg)) = g.take() {
                        set_cursor_pos(sanitize_restored_cursor(pt));
                        restore_foreground_hwnd(fg);
                    }
                }
                true
            }
            "drag" => {
                let (sx1, sy1) =
                    target.local_to_screen(params.x.unwrap_or(0.0), params.y.unwrap_or(0.0));
                let (sx2, sy2) =
                    target.local_to_screen(params.x2.unwrap_or(0.0), params.y2.unwrap_or(0.0));
                with_saved_cursor(|| {
                    activate_window_at(sx1, sy1);
                    send_mouse_drag(sx1, sy1, sx2, sy2);
                });
                true
            }
            "scroll" => {
                let def_x = target.logical_width as f64 / 2.0;
                let def_y = target.logical_height as f64 / 2.0;
                let (sx, sy) =
                    target.local_to_screen(params.x.unwrap_or(def_x), params.y.unwrap_or(def_y));
                let dx = params.dx.unwrap_or(0.0).clamp(-10_000.0, 10_000.0);
                let default_dy = if params.dx.is_some() && dx != 0.0 { 0.0 } else { 120.0 };
                let dy = params.dy.unwrap_or(default_dy).clamp(-10_000.0, 10_000.0);
                with_saved_cursor(|| {
                    activate_window_at(sx, sy);
                    send_mouse_scroll(sx, sy, dy, dx);
                });
                true
            }
            "key_down" => {
                if let Some(key) = params.key.as_deref() {
                    activate_display_window_if_needed(target);
                    send_key_combo(key);
                }
                true
            }
            "text" => {
                if let Some(text) = params.text.as_deref() {
                    activate_display_window_if_needed(target);
                    type_text(text, || false);
                }
                true
            }
            _ => false,
        }
    }

    fn wait_for_human_idle(&self, human_idle_ms: i32) {
        let required = human_idle_ms.clamp(0, 120) as i64;
        if required <= 0 {
            return;
        }
        let max_wait = (required * 4).max(1500);
        let start = now_ms();
        while !self.is_cancelled() && (now_ms() - start) < max_wait {
            let last = LAST_HUMAN_EVENT_MS.load(Ordering::Relaxed);
            if last == 0 || (now_ms() - last) >= required {
                return;
            }
            thread::sleep(Duration::from_millis(15));
        }
    }
}

impl Drop for HybridExecutor {
    fn drop(&mut self) {
        self.shutdown();
    }
}

fn uia_worker_loop(rx: mpsc::Receiver<UiaReq>) {
    unsafe {
        let _ = CoInitializeEx(None, COINIT_MULTITHREADED);
    }
    let uia: Option<IUIAutomation> =
        unsafe { CoCreateInstance(&CUIAutomation, None, CLSCTX_INPROC_SERVER).ok() };

    while let Ok(req) = rx.recv() {
        match req {
            UiaReq::Shutdown => break,
            UiaReq::GetElementAt { x, y, reply } => {
                let res = uia
                    .as_ref()
                    .map(|u| query_uia_element(u, x, y))
                    .unwrap_or_default();
                let _ = reply.send(res);
            }
            UiaReq::TryInvokeClick { x, y, reply } => {
                let ok = uia
                    .as_ref()
                    .map(|u| invoke_uia_click(u, x, y))
                    .unwrap_or(false);
                let _ = reply.send(ok);
            }
            UiaReq::CaptureAXSnapshot {
                root_hwnds,
                target,
                reply,
            } => {
                let res = uia
                    .as_ref()
                    .map(|u| capture_uia_snapshot(u, &root_hwnds, &target))
                    .unwrap_or_default();
                let _ = reply.send(res);
            }
            UiaReq::IsPasswordFocused { reply } => {
                let is_pw = uia
                    .as_ref()
                    .map(|u| unsafe {
                        u.GetFocusedElement()
                            .ok()
                            .and_then(|el| el.CurrentIsPassword().ok())
                            .map(|b| b.as_bool())
                            .unwrap_or(false)
                    })
                    .unwrap_or(false);
                let _ = reply.send(is_pw);
            }
        }
    }

    drop(uia);
    unsafe {
        CoUninitialize();
    }
}

fn query_uia_element(uia: &IUIAutomation, sx: i32, sy: i32) -> GetElementAtResult {
    unsafe {
        let Ok(el) = uia.ElementFromPoint(POINT { x: sx, y: sy }) else {
            return GetElementAtResult::default();
        };
        let control_type = el.CurrentControlType().map(|c| c.0).unwrap_or(0);
        let role = control_type_name(control_type).to_string();
        let title = el.CurrentName().map(|s| s.to_string()).unwrap_or_default();
        let description = el
            .CurrentHelpText()
            .map(|s| s.to_string())
            .unwrap_or_default();
        let pid = el.CurrentProcessId().unwrap_or(0);
        let supports_press = el.GetCurrentPattern(UIA_InvokePatternId).is_ok()
            || el.GetCurrentPattern(UIA_TogglePatternId).is_ok();
        let supports_set_value = el.GetCurrentPattern(UIA_ValuePatternId).is_ok();
        GetElementAtResult {
            found: true,
            role,
            title,
            description,
            pid,
            supports_press,
            supports_set_value,
        }
    }
}

fn invoke_uia_click(uia: &IUIAutomation, sx: i32, sy: i32) -> bool {
    unsafe {
        let Ok(el) = uia.ElementFromPoint(POINT { x: sx, y: sy }) else {
            return false;
        };
        let Ok(ct) = el.CurrentControlType() else {
            return false;
        };
        let safe_role = ct == UIA_ButtonControlTypeId
            || ct == UIA_CheckBoxControlTypeId
            || ct == UIA_RadioButtonControlTypeId
            || ct == UIA_MenuItemControlTypeId
            || ct == UIA_TabItemControlTypeId;
        if !safe_role {
            return false;
        }
        if let Ok(pat) = el.GetCurrentPattern(UIA_InvokePatternId) {
            if let Ok(inv) = pat.cast::<IUIAutomationInvokePattern>() {
                return inv.Invoke().is_ok();
            }
        }
        if let Ok(pat) = el.GetCurrentPattern(UIA_TogglePatternId) {
            if let Ok(tog) = pat.cast::<IUIAutomationTogglePattern>() {
                return tog.Toggle().is_ok();
            }
        }
        false
    }
}

fn control_type_name(id: i32) -> &'static str {
    match id {
        50000 => "Button",
        50001 => "Calendar",
        50002 => "CheckBox",
        50003 => "ComboBox",
        50004 => "Edit",
        50005 => "Hyperlink",
        50006 => "Image",
        50007 => "ListItem",
        50008 => "List",
        50009 => "Menu",
        50010 => "MenuBar",
        50011 => "MenuItem",
        50013 => "RadioButton",
        50014 => "ScrollBar",
        50015 => "Slider",
        50018 => "Tab",
        50019 => "TabItem",
        50020 => "Text",
        50021 => "ToolBar",
        50022 => "ToolTip",
        50023 => "Tree",
        50024 => "TreeItem",
        50025 => "Custom",
        50026 => "Group",
        50030 => "Document",
        50032 => "Window",
        50033 => "Pane",
        _ => "Control",
    }
}

pub fn resolve_fenced_human_cursor(
    pt_x: i32,
    pt_y: i32,
    virtual_rect: RectI32,
    primary_rect: RectI32,
    last_safe: Option<(i32, i32)>,
) -> Option<(i32, i32)> {
    if !virtual_rect.contains_point(pt_x, pt_y) {
        return None;
    }
    if let Some((lx, ly)) = last_safe {
        if !virtual_rect.contains_point(lx, ly) && !primary_rect.contains_point(lx, ly) {
            return Some((lx, ly));
        }
    }
    if primary_rect.width() > 0 && primary_rect.height() > 0 {
        return Some(primary_rect.clamp_point(pt_x, pt_y));
    }
    last_safe.filter(|&(lx, ly)| !virtual_rect.contains_point(lx, ly))
}

pub fn resolve_restored_cursor_point(
    saved: (i32, i32),
    fence_enabled: bool,
    virtual_rect: RectI32,
    primary_rect: RectI32,
    last_safe: Option<(i32, i32)>,
) -> (i32, i32) {
    if !fence_enabled || !virtual_rect.contains_point(saved.0, saved.1) {
        return saved;
    }
    if let Some((lx, ly)) = last_safe {
        if !virtual_rect.contains_point(lx, ly) {
            return (lx, ly);
        }
    }
    if primary_rect.width() > 0 && primary_rect.height() > 0 {
        return (
            primary_rect.left + primary_rect.width() / 2,
            primary_rect.top + primary_rect.height() / 2,
        );
    }
    saved
}

fn load_fence_snapshot() -> (bool, RectI32, RectI32, Option<(i32, i32)>) {
    let enabled = VIRTUAL_FENCE_ENABLED.load(Ordering::Acquire);
    let virtual_rect = RectI32 {
        left: VIRTUAL_FENCE_LEFT.load(Ordering::Relaxed),
        top: VIRTUAL_FENCE_TOP.load(Ordering::Relaxed),
        right: VIRTUAL_FENCE_RIGHT.load(Ordering::Relaxed),
        bottom: VIRTUAL_FENCE_BOTTOM.load(Ordering::Relaxed),
    };
    let primary_rect = RectI32 {
        left: PRIMARY_SAFE_LEFT.load(Ordering::Relaxed),
        top: PRIMARY_SAFE_TOP.load(Ordering::Relaxed),
        right: PRIMARY_SAFE_RIGHT.load(Ordering::Relaxed),
        bottom: PRIMARY_SAFE_BOTTOM.load(Ordering::Relaxed),
    };
    let last_safe = LAST_SAFE_CURSOR_VALID
        .load(Ordering::Acquire)
        .then(|| {
            (
                LAST_SAFE_CURSOR_X.load(Ordering::Relaxed),
                LAST_SAFE_CURSOR_Y.load(Ordering::Relaxed),
            )
        });
    (enabled, virtual_rect, primary_rect, last_safe)
}

fn sanitize_restored_cursor(pt: POINT) -> POINT {
    let (enabled, virtual_rect, primary_rect, last_safe) = load_fence_snapshot();
    let (rx, ry) =
        resolve_restored_cursor_point((pt.x, pt.y), enabled, virtual_rect, primary_rect, last_safe);
    POINT { x: rx, y: ry }
}

unsafe extern "system" fn mouse_hook_proc(code: i32, wparam: WPARAM, lparam: LPARAM) -> LRESULT {
    if code >= 0 && lparam.0 != 0 {
        let info = &*(lparam.0 as *const MSLLHOOKSTRUCT);
        if info.dwExtraInfo != HACHIMI_EVENT_TAG && (info.flags & LLMHF_INJECTED) == 0 {
            LAST_HUMAN_EVENT_MS.store(now_ms(), Ordering::Relaxed);
            let (enabled, virtual_rect, primary_rect, last_safe) = load_fence_snapshot();
            if enabled {
                if let Some((cx, cy)) = resolve_fenced_human_cursor(
                    info.pt.x,
                    info.pt.y,
                    virtual_rect,
                    primary_rect,
                    last_safe,
                ) {
                    LAST_SAFE_CURSOR_X.store(cx, Ordering::Relaxed);
                    LAST_SAFE_CURSOR_Y.store(cy, Ordering::Relaxed);
                    LAST_SAFE_CURSOR_VALID.store(true, Ordering::Release);
                    set_cursor_pos(POINT { x: cx, y: cy });
                    if wparam.0 as u32 == WM_MOUSEMOVE {
                        return LRESULT(1);
                    }
                } else {
                    LAST_SAFE_CURSOR_X.store(info.pt.x, Ordering::Relaxed);
                    LAST_SAFE_CURSOR_Y.store(info.pt.y, Ordering::Relaxed);
                    LAST_SAFE_CURSOR_VALID.store(true, Ordering::Release);
                }
            }
        }
    }
    CallNextHookEx(None, code, wparam, lparam)
}

unsafe extern "system" fn keyboard_hook_proc(code: i32, wparam: WPARAM, lparam: LPARAM) -> LRESULT {
    if code >= 0 && lparam.0 != 0 {
        let info = &*(lparam.0 as *const KBDLLHOOKSTRUCT);
        if info.dwExtraInfo != HACHIMI_EVENT_TAG && (info.flags.0 & LLKHF_INJECTED) == 0 {
            LAST_HUMAN_EVENT_MS.store(now_ms(), Ordering::Relaxed);
        }
    }
    CallNextHookEx(None, code, wparam, lparam)
}

fn input_hook_loop(hook_tid: Arc<AtomicU32>, running: Arc<AtomicBool>) {
    unsafe {
        hook_tid.store(GetCurrentThreadId(), Ordering::SeqCst);
        let mouse_hook = SetWindowsHookExW(WH_MOUSE_LL, Some(mouse_hook_proc), None, 0).ok();
        let kb_hook = SetWindowsHookExW(WH_KEYBOARD_LL, Some(keyboard_hook_proc), None, 0).ok();

        let mut msg = MSG::default();
        while running.load(Ordering::Relaxed) && GetMessageW(&mut msg, None, 0, 0).as_bool() {
            let _ = TranslateMessage(&msg);
            DispatchMessageW(&msg);
        }

        if let Some(h) = mouse_hook {
            let _ = UnhookWindowsHookEx(h);
        }
        if let Some(h) = kb_hook {
            let _ = UnhookWindowsHookEx(h);
        }
    }
}

#[derive(Clone, Copy)]
enum MouseBtn {
    Left,
    Right,
    Middle,
}

fn parse_button(btn: Option<&str>) -> MouseBtn {
    match btn.map(|s| s.trim().to_ascii_lowercase()).as_deref() {
        Some("right") => MouseBtn::Right,
        Some("middle") => MouseBtn::Middle,
        _ => MouseBtn::Left,
    }
}

fn post_background_mouse_move(sx: i32, sy: i32) {
    unsafe {
        let hwnd = WindowFromPoint(POINT { x: sx, y: sy });
        if hwnd.0.is_null() {
            return;
        }
        let mut pt = POINT { x: sx, y: sy };
        if ScreenToClient(hwnd, &mut pt).as_bool() {
            let lparam = ((pt.y as u32 & 0xffff) << 16) | (pt.x as u32 & 0xffff);
            let _ = PostMessageW(hwnd, WM_MOUSEMOVE, WPARAM(0), LPARAM(lparam as isize));
        }
    }
}

fn get_cursor_pos() -> Option<POINT> {
    let mut pt = POINT::default();
    unsafe {
        if GetCursorPos(&mut pt).is_ok() {
            Some(pt)
        } else {
            None
        }
    }
}

fn set_cursor_pos(pt: POINT) {
    unsafe {
        let _ = SetCursorPos(pt.x, pt.y);
    }
}

fn get_foreground_hwnd() -> isize {
    unsafe { GetForegroundWindow().0 as isize }
}

fn restore_foreground_hwnd(hwnd_raw: isize) {
    if hwnd_raw == 0 {
        return;
    }
    focus_hwnd(HWND(hwnd_raw as *mut c_void));
}

fn is_secure_desktop_active() -> bool {
    unsafe {
        match OpenInputDesktop(
            DESKTOP_CONTROL_FLAGS(0),
            false,
            DESKTOP_ACCESS_FLAGS(DESKTOP_READOBJECTS_MASK),
        ) {
            Ok(hdesk) => {
                let _ = CloseDesktop(hdesk);
                false
            }
            Err(_) => true,
        }
    }
}

fn is_popup_target_at(sx: i32, sy: i32) -> bool {
    unsafe {
        let hwnd = WindowFromPoint(POINT { x: sx, y: sy });
        if hwnd.0.is_null() {
            return false;
        }
        if crate::windows::is_popup_window_hwnd(hwnd) {
            return true;
        }
        let root = GetAncestor(hwnd, GA_ROOT);
        if !root.0.is_null() && crate::windows::is_popup_window_hwnd(root) {
            return true;
        }
        let target = if root.0.is_null() { hwnd } else { root };
        let tid = GetWindowThreadProcessId(target, None);
        if tid != 0 {
            let mut info = GUITHREADINFO {
                cbSize: std::mem::size_of::<GUITHREADINFO>() as u32,
                ..Default::default()
            };
            if GetGUIThreadInfo(tid, &mut info).is_ok() {
                if (info.flags.0 & (GUI_INMENUMODE.0 | GUI_POPUPMENUMODE.0)) != 0 {
                    return true;
                }
            }
        }
        false
    }
}

fn activate_window_at(sx: i32, sy: i32) {
    unsafe {
        let hwnd = WindowFromPoint(POINT { x: sx, y: sy });
        if hwnd.0.is_null() {
            return;
        }
        let root = GetAncestor(hwnd, GA_ROOT);
        let target = if root.0.is_null() { hwnd } else { root };
        if GetForegroundWindow() != target {
            focus_hwnd(target);
            thread::sleep(Duration::from_millis(12));
        }
    }
}

fn activate_display_window_if_needed(target: &DisplayTarget) {
    let cx = target.bounds.left + target.bounds.width() / 2;
    let cy = target.bounds.top + target.bounds.height() / 2;
    unsafe {
        let fg = GetForegroundWindow();
        if !fg.0.is_null() {
            let mut r = windows::Win32::Foundation::RECT::default();
            if windows::Win32::UI::WindowsAndMessaging::GetWindowRect(fg, &mut r).is_ok() {
                let mx = (r.left + r.right) / 2;
                let my = (r.top + r.bottom) / 2;
                if target.bounds.contains_point(mx, my) {
                    return;
                }
            }
        }
    }
    activate_window_at(cx, cy);
}

fn focus_hwnd(target: HWND) {
    unsafe {
        if target.0.is_null() {
            return;
        }
        let _ = AllowSetForegroundWindow(ASFW_ANY);
        let _ = BringWindowToTop(target);
        if SetForegroundWindow(target).as_bool() {
            return;
        }
        let fg = GetForegroundWindow();
        let cur_tid = GetCurrentThreadId();
        let fg_tid = if !fg.0.is_null() {
            GetWindowThreadProcessId(fg, None)
        } else {
            0
        };
        let tgt_tid = GetWindowThreadProcessId(target, None);
        if fg_tid != 0 && fg_tid != cur_tid {
            let _ = AttachThreadInput(cur_tid, fg_tid, true);
        }
        if tgt_tid != 0 && tgt_tid != cur_tid && tgt_tid != fg_tid {
            let _ = AttachThreadInput(cur_tid, tgt_tid, true);
        }
        let _ = SetForegroundWindow(target);
        if tgt_tid != 0 && tgt_tid != cur_tid && tgt_tid != fg_tid {
            let _ = AttachThreadInput(cur_tid, tgt_tid, false);
        }
        if fg_tid != 0 && fg_tid != cur_tid {
            let _ = AttachThreadInput(cur_tid, fg_tid, false);
        }
    }
}

fn with_saved_cursor<F: FnOnce()>(f: F) {
    let saved = get_cursor_pos();
    f();
    thread::sleep(Duration::from_millis(18));
    if let Some(pt) = saved {
        set_cursor_pos(sanitize_restored_cursor(pt));
    }
}

fn make_mouse_input(dx: i32, dy: i32, flags: windows::Win32::UI::Input::KeyboardAndMouse::MOUSE_EVENT_FLAGS, mouse_data: u32) -> INPUT {
    INPUT {
        r#type: INPUT_MOUSE,
        Anonymous: INPUT_0 {
            mi: MOUSEINPUT {
                dx,
                dy,
                mouseData: mouse_data,
                dwFlags: flags,
                time: 0,
                dwExtraInfo: HACHIMI_EVENT_TAG,
            },
        },
    }
}

fn make_key_input(vk: VIRTUAL_KEY, scan: u16, flags: KEYBD_EVENT_FLAGS) -> INPUT {
    INPUT {
        r#type: INPUT_KEYBOARD,
        Anonymous: INPUT_0 {
            ki: KEYBDINPUT {
                wVk: vk,
                wScan: scan,
                dwFlags: flags,
                time: 0,
                dwExtraInfo: HACHIMI_EVENT_TAG,
            },
        },
    }
}

fn dispatch_inputs(inputs: &[INPUT]) {
    if inputs.is_empty() {
        return;
    }
    unsafe {
        let _ = SendInput(inputs, std::mem::size_of::<INPUT>() as i32);
    }
}

fn send_mouse_move(sx: i32, sy: i32) {
    let (nx, ny) = DisplayTarget::screen_to_sendinput_abs(sx, sy);
    let inp = make_mouse_input(
        nx,
        ny,
        MOUSEEVENTF_MOVE | MOUSEEVENTF_ABSOLUTE | MOUSEEVENTF_VIRTUALDESK,
        0,
    );
    dispatch_inputs(&[inp]);
}

fn send_mouse_down(sx: i32, sy: i32, btn: MouseBtn) {
    let (nx, ny) = DisplayTarget::screen_to_sendinput_abs(sx, sy);
    let down_flag = match btn {
        MouseBtn::Left => MOUSEEVENTF_LEFTDOWN,
        MouseBtn::Right => MOUSEEVENTF_RIGHTDOWN,
        MouseBtn::Middle => MOUSEEVENTF_MIDDLEDOWN,
    };
    let inputs = [
        make_mouse_input(
            nx,
            ny,
            MOUSEEVENTF_MOVE | MOUSEEVENTF_ABSOLUTE | MOUSEEVENTF_VIRTUALDESK,
            0,
        ),
        make_mouse_input(nx, ny, down_flag | MOUSEEVENTF_ABSOLUTE | MOUSEEVENTF_VIRTUALDESK, 0),
    ];
    dispatch_inputs(&inputs);
}

fn send_mouse_up(sx: i32, sy: i32, btn: MouseBtn) {
    let (nx, ny) = DisplayTarget::screen_to_sendinput_abs(sx, sy);
    let up_flag = match btn {
        MouseBtn::Left => MOUSEEVENTF_LEFTUP,
        MouseBtn::Right => MOUSEEVENTF_RIGHTUP,
        MouseBtn::Middle => MOUSEEVENTF_MIDDLEUP,
    };
    let inputs = [
        make_mouse_input(
            nx,
            ny,
            MOUSEEVENTF_MOVE | MOUSEEVENTF_ABSOLUTE | MOUSEEVENTF_VIRTUALDESK,
            0,
        ),
        make_mouse_input(nx, ny, up_flag | MOUSEEVENTF_ABSOLUTE | MOUSEEVENTF_VIRTUALDESK, 0),
    ];
    dispatch_inputs(&inputs);
}

fn send_mouse_click(sx: i32, sy: i32, btn: MouseBtn, count: usize) {
    for i in 0..count {
        send_mouse_down(sx, sy, btn);
        thread::sleep(Duration::from_millis(8));
        send_mouse_up(sx, sy, btn);
        if i + 1 < count {
            thread::sleep(Duration::from_millis(35));
        }
    }
}

fn send_mouse_drag(sx1: i32, sy1: i32, sx2: i32, sy2: i32) {
    send_mouse_down(sx1, sy1, MouseBtn::Left);
    thread::sleep(Duration::from_millis(20));
    let steps = 10;
    for i in 1..=steps {
        let t = i as f64 / steps as f64;
        let ix = (sx1 as f64 + (sx2 - sx1) as f64 * t).round() as i32;
        let iy = (sy1 as f64 + (sy2 - sy1) as f64 * t).round() as i32;
        send_mouse_move(ix, iy);
        thread::sleep(Duration::from_millis(8));
    }
    send_mouse_up(sx2, sy2, MouseBtn::Left);
}

fn scroll_mouse_inputs(dy: f64, dx: f64) -> Vec<INPUT> {
    let mut inputs = Vec::with_capacity(2);
    if dy != 0.0 {
        // DSL positive dy means scroll down; Win32 MOUSEEVENTF_WHEEL uses negative delta for scroll down.
        let raw = -(dy * 1.2).round() as i32;
        let delta = if raw == 0 {
            if dy > 0.0 { -120 } else { 120 }
        } else {
            raw
        };
        inputs.push(make_mouse_input(0, 0, MOUSEEVENTF_WHEEL, delta as u32));
    }
    if dx != 0.0 {
        // DSL positive dx means scroll right; Win32 MOUSEEVENTF_HWHEEL uses positive delta for scroll right.
        let raw = (dx * 1.2).round() as i32;
        let delta = if raw == 0 {
            if dx > 0.0 { 120 } else { -120 }
        } else {
            raw
        };
        inputs.push(make_mouse_input(0, 0, MOUSEEVENTF_HWHEEL, delta as u32));
    }
    inputs
}

fn send_mouse_scroll(sx: i32, sy: i32, dy: f64, dx: f64) {
    let inputs = scroll_mouse_inputs(dy, dx);
    if inputs.is_empty() {
        return;
    }
    send_mouse_move(sx, sy);
    thread::sleep(Duration::from_millis(6));
    dispatch_inputs(&inputs);
}

fn type_text<F: Fn() -> bool>(text: &str, is_cancelled: F) {
    if text.is_empty() {
        return;
    }
    let has_newline = text.contains('\n') || text.contains('\r');
    if !has_newline && text.chars().count() <= 64 {
        for code_unit in text.encode_utf16() {
            if is_cancelled() {
                return;
            }
            let down = make_key_input(VIRTUAL_KEY(0), code_unit, KEYEVENTF_UNICODE);
            let up = make_key_input(
                VIRTUAL_KEY(0),
                code_unit,
                KEYEVENTF_UNICODE | KEYEVENTF_KEYUP,
            );
            dispatch_inputs(&[down, up]);
            thread::sleep(Duration::from_millis(2));
        }
        return;
    }

    paste_via_clipboard(text);
}

enum ClipboardSnapshot {
    Empty,
    Text(String),
    Other,
}

fn open_clipboard_with_retry() -> bool {
    for attempt in 0..5 {
        if unsafe { OpenClipboard(None) }.is_ok() {
            return true;
        }
        if attempt < 4 {
            thread::sleep(Duration::from_millis(10));
        }
    }
    false
}

fn paste_via_clipboard(text: &str) {
    let saved = snapshot_clipboard();
    if !write_clipboard_text(text) {
        return;
    }
    let seq_after_set = unsafe { GetClipboardSequenceNumber() };
    send_key_combo("Ctrl+v");
    thread::sleep(Duration::from_millis(65));
    let current_seq = unsafe { GetClipboardSequenceNumber() };
    if current_seq == seq_after_set {
        match saved {
            ClipboardSnapshot::Text(prev) => {
                let _ = write_clipboard_text(&prev);
            }
            ClipboardSnapshot::Empty => {
                clear_clipboard();
            }
            ClipboardSnapshot::Other => {}
        }
    }
}

fn snapshot_clipboard() -> ClipboardSnapshot {
    unsafe {
        if !open_clipboard_with_retry() {
            return ClipboardSnapshot::Other;
        }
        let result = (|| -> ClipboardSnapshot {
            if let Ok(handle) = GetClipboardData(CF_UNICODETEXT) {
                let ptr = GlobalLock(HGLOBAL(handle.0)) as *const u16;
                if !ptr.is_null() {
                    let mut len = 0usize;
                    while *ptr.add(len) != 0 {
                        len += 1;
                    }
                    let slice = std::slice::from_raw_parts(ptr, len);
                    let text = String::from_utf16_lossy(slice);
                    let _ = GlobalUnlock(HGLOBAL(handle.0));
                    return ClipboardSnapshot::Text(text);
                }
            }
            if CountClipboardFormats() == 0 {
                ClipboardSnapshot::Empty
            } else {
                ClipboardSnapshot::Other
            }
        })();
        let _ = CloseClipboard();
        result
    }
}

fn clear_clipboard() {
    unsafe {
        if !open_clipboard_with_retry() {
            return;
        }
        let _ = EmptyClipboard();
        let _ = CloseClipboard();
    }
}

fn write_clipboard_text(text: &str) -> bool {
    let mut wide: Vec<u16> = text.encode_utf16().collect();
    wide.push(0);
    let bytes = wide.len() * std::mem::size_of::<u16>();

    unsafe {
        if !open_clipboard_with_retry() {
            return false;
        }
        let ok = (|| -> bool {
            if EmptyClipboard().is_err() {
                return false;
            }
            let Ok(hmem) = GlobalAlloc(GMEM_MOVEABLE, bytes) else {
                return false;
            };
            let ptr = GlobalLock(hmem) as *mut u16;
            if ptr.is_null() {
                return false;
            }
            std::ptr::copy_nonoverlapping(wide.as_ptr(), ptr, wide.len());
            let _ = GlobalUnlock(hmem);
            SetClipboardData(CF_UNICODETEXT, HANDLE(hmem.0)).is_ok()
        })();
        let _ = CloseClipboard();
        ok
    }
}

pub fn parse_key_combo(combo: &str) -> (Vec<VIRTUAL_KEY>, Option<VIRTUAL_KEY>) {
    let trimmed = combo.trim();
    if trimmed.is_empty() {
        return (Vec::new(), None);
    }
    if trimmed == "+" {
        return (vec![VK_SHIFT], Some(VK_OEM_PLUS));
    }

    let mut parts: Vec<String> = Vec::new();
    let mut rest = trimmed;
    let mut trailing_plus = false;
    if let Some(prefix) = rest.strip_suffix("++") {
        rest = prefix;
        trailing_plus = true;
    }
    for part in rest.split('+') {
        let p = part.trim();
        if !p.is_empty() {
            parts.push(p.to_ascii_lowercase());
        }
    }
    if trailing_plus {
        parts.push("plus".to_string());
    }

    let mut has_cmd = false;
    let mut modifiers: Vec<VIRTUAL_KEY> = Vec::new();
    let mut key_token: Option<String> = None;

    for part in parts {
        match part.as_str() {
            "cmd" | "command" | "meta" | "super" => {
                has_cmd = true;
            }
            "win" | "windows" => {
                if !modifiers.contains(&VK_LWIN) {
                    modifiers.push(VK_LWIN);
                }
            }
            "ctrl" | "control" => {
                if !modifiers.contains(&VK_CONTROL) {
                    modifiers.push(VK_CONTROL);
                }
            }
            "alt" | "opt" | "option" => {
                if !modifiers.contains(&VK_MENU) {
                    modifiers.push(VK_MENU);
                }
            }
            "shift" => {
                if !modifiers.contains(&VK_SHIFT) {
                    modifiers.push(VK_SHIFT);
                }
            }
            _ => key_token = Some(part),
        }
    }

    // Translate common macOS-style editing/navigation Cmd shortcuts to Ctrl on Windows.
    if has_cmd {
        let map_to_ctrl = matches!(
            key_token.as_deref(),
            Some("a" | "c" | "v" | "x" | "z" | "y" | "f" | "l" | "t" | "w" | "r" | "s" | "p")
        );
        let target_mod = if map_to_ctrl { VK_CONTROL } else { VK_LWIN };
        if !modifiers.contains(&target_mod) {
            modifiers.push(target_mod);
        }
    }

    let key_vk = key_token.as_deref().and_then(|tok| {
        if tok == "plus" {
            if !modifiers.contains(&VK_SHIFT) {
                modifiers.push(VK_SHIFT);
            }
            return Some(VK_OEM_PLUS);
        }
        named_key_to_vk(tok)
    });

    (modifiers, key_vk)
}

fn named_key_to_vk(tok: &str) -> Option<VIRTUAL_KEY> {
    if tok.len() == 1 {
        let ch = tok.as_bytes()[0];
        if ch.is_ascii_lowercase() {
            return Some(VIRTUAL_KEY((ch - b'a' + 0x41) as u16));
        }
        if ch.is_ascii_digit() {
            return Some(VIRTUAL_KEY(ch as u16));
        }
    }
    match tok {
        "return" | "enter" => Some(VK_RETURN),
        "tab" => Some(VK_TAB),
        "space" => Some(VK_SPACE),
        "backspace" | "bs" => Some(VK_BACK),
        "delete" | "del" | "forwarddelete" => Some(VK_DELETE),
        "escape" | "esc" => Some(VK_ESCAPE),
        "home" => Some(VK_HOME),
        "end" => Some(VK_END),
        "pageup" | "pgup" => Some(VK_PRIOR),
        "pagedown" | "pgdn" => Some(VK_NEXT),
        "left" => Some(VK_LEFT),
        "right" => Some(VK_RIGHT),
        "up" => Some(VK_UP),
        "down" => Some(VK_DOWN),
        "f1" => Some(VK_F1),
        "f2" => Some(VK_F2),
        "f3" => Some(VK_F3),
        "f4" => Some(VK_F4),
        "f5" => Some(VK_F5),
        "f6" => Some(VK_F6),
        "f7" => Some(VK_F7),
        "f8" => Some(VK_F8),
        "f9" => Some(VK_F9),
        "f10" => Some(VK_F10),
        "f11" => Some(VK_F11),
        "f12" => Some(VK_F12),
        "-" => Some(VK_OEM_MINUS),
        "=" => Some(VK_OEM_PLUS),
        "[" => Some(VK_OEM_4),
        "]" => Some(VK_OEM_6),
        ";" => Some(VK_OEM_1),
        "'" => Some(VK_OEM_7),
        "\\" => Some(VK_OEM_5),
        "," => Some(VK_OEM_COMMA),
        "." => Some(VK_OEM_PERIOD),
        "/" => Some(VK_OEM_2),
        "`" => Some(VK_OEM_3),
        _ => None,
    }
}

fn is_extended_vk(vk: VIRTUAL_KEY) -> bool {
    matches!(
        vk,
        VK_LEFT
            | VK_RIGHT
            | VK_UP
            | VK_DOWN
            | VK_HOME
            | VK_END
            | VK_PRIOR
            | VK_NEXT
            | VK_INSERT
            | VK_DELETE
            | VK_LWIN
            | VK_RWIN
            | VK_RCONTROL
            | VK_RMENU
            | VK_DIVIDE
    )
}

fn make_vk_input(vk: VIRTUAL_KEY, key_up: bool) -> INPUT {
    // Chromium/Blink derives DOM KeyboardEvent.code from hardware wScan + KEYEVENTF_EXTENDEDKEY.
    let scan = unsafe { MapVirtualKeyW(vk.0 as u32, MAPVK_VK_TO_VSC) as u16 };
    let mut flags = KEYBD_EVENT_FLAGS(0);
    if is_extended_vk(vk) {
        flags |= KEYEVENTF_EXTENDEDKEY;
    }
    if key_up {
        flags |= KEYEVENTF_KEYUP;
    }
    make_key_input(vk, scan, flags)
}

const TRACKED_MODIFIERS: &[(VIRTUAL_KEY, u32)] = &[
    (VK_CONTROL, 1 << 0),
    (VK_RCONTROL, 1 << 1),
    (VK_SHIFT, 1 << 2),
    (VK_MENU, 1 << 3),
    (VK_RMENU, 1 << 4),
    (VK_LWIN, 1 << 5),
    (VK_RWIN, 1 << 6),
];

fn modifier_bit(vk: VIRTUAL_KEY) -> u32 {
    TRACKED_MODIFIERS
        .iter()
        .find(|(k, _)| *k == vk)
        .map(|(_, bit)| *bit)
        .unwrap_or(0)
}

fn held_modifier_release_inputs(mask: u32) -> Vec<INPUT> {
    if mask == 0 {
        return Vec::new();
    }
    let mut out = Vec::new();
    for &(vk, bit) in TRACKED_MODIFIERS {
        if (mask & bit) != 0 {
            out.push(make_vk_input(vk, true));
        }
    }
    out
}

fn release_held_modifiers() {
    let mask = HELD_MODIFIERS.swap(0, Ordering::SeqCst);
    let inputs = held_modifier_release_inputs(mask);
    if !inputs.is_empty() {
        dispatch_inputs(&inputs);
    }
}

fn send_key_combo(combo: &str) {
    let (mods, key_vk) = parse_key_combo(combo);
    if mods.is_empty() && key_vk.is_none() {
        return;
    }

    let mut mod_mask = 0u32;
    let mut down_inputs = Vec::with_capacity(mods.len() + 1);
    for &m in &mods {
        mod_mask |= modifier_bit(m);
        down_inputs.push(make_vk_input(m, false));
    }
    if let Some(k) = key_vk {
        down_inputs.push(make_vk_input(k, false));
    }
    if mod_mask != 0 {
        HELD_MODIFIERS.fetch_or(mod_mask, Ordering::SeqCst);
    }
    dispatch_inputs(&down_inputs);
    thread::sleep(Duration::from_millis(12));

    let mut up_inputs = Vec::with_capacity(mods.len() + 1);
    if let Some(k) = key_vk {
        up_inputs.push(make_vk_input(k, true));
    }
    for &m in mods.iter().rev() {
        up_inputs.push(make_vk_input(m, true));
    }
    dispatch_inputs(&up_inputs);
    if mod_mask != 0 {
        HELD_MODIFIERS.fetch_and(!mod_mask, Ordering::SeqCst);
    }
    thread::sleep(Duration::from_millis(6));
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn maps_cmd_editing_combos_to_ctrl_on_windows() {
        let (mods, key) = parse_key_combo("Cmd+a");
        assert_eq!(mods, vec![VK_CONTROL]);
        assert_eq!(key, Some(VIRTUAL_KEY(0x41)));

        let (mods2, key2) = parse_key_combo("Ctrl+Shift+t");
        assert_eq!(mods2, vec![VK_CONTROL, VK_SHIFT]);
        assert_eq!(key2, Some(VIRTUAL_KEY(b'T' as u16)));

        let (mods3, key3) = parse_key_combo("Delete");
        assert!(mods3.is_empty());
        assert_eq!(key3, Some(VK_DELETE));

        let (mods4, key4) = parse_key_combo("Backspace");
        assert!(mods4.is_empty());
        assert_eq!(key4, Some(VK_BACK));
    }

    #[test]
    fn key_inputs_populate_scan_code_and_extended_flag() {
        for vk in [VK_LEFT, VK_RIGHT, VK_UP, VK_DOWN, VK_HOME, VK_END, VK_PRIOR, VK_NEXT, VK_DELETE] {
            let down = make_vk_input(vk, false);
            let up = make_vk_input(vk, true);
            unsafe {
                assert_ne!(down.Anonymous.ki.wScan, 0, "expected non-zero scan code for {:?}", vk);
                assert!(
                    (down.Anonymous.ki.dwFlags.0 & KEYEVENTF_EXTENDEDKEY.0) != 0,
                    "expected KEYEVENTF_EXTENDEDKEY on keydown for {:?}",
                    vk
                );
                assert!(
                    (up.Anonymous.ki.dwFlags.0 & KEYEVENTF_EXTENDEDKEY.0) != 0
                        && (up.Anonymous.ki.dwFlags.0 & KEYEVENTF_KEYUP.0) != 0,
                    "expected KEYEVENTF_EXTENDEDKEY|KEYEVENTF_KEYUP on keyup for {:?}",
                    vk
                );
            }
        }

        for vk in [VK_ESCAPE, VK_RETURN, VK_F12, VIRTUAL_KEY(b'T' as u16)] {
            let down = make_vk_input(vk, false);
            unsafe {
                assert_ne!(down.Anonymous.ki.wScan, 0, "expected non-zero scan code for {:?}", vk);
                assert_eq!(
                    down.Anonymous.ki.dwFlags.0 & KEYEVENTF_EXTENDEDKEY.0,
                    0,
                    "unexpected KEYEVENTF_EXTENDEDKEY for {:?}",
                    vk
                );
            }
        }
    }

    #[test]
    fn scroll_inputs_encode_vertical_and_horizontal_wheel_signs() {
        let h_right = scroll_mouse_inputs(0.0, 500.0);
        assert_eq!(h_right.len(), 1);
        unsafe {
            assert_eq!(h_right[0].Anonymous.mi.dwFlags, MOUSEEVENTF_HWHEEL);
            assert_eq!(h_right[0].Anonymous.mi.mouseData as i32, 600);
        }

        let h_left = scroll_mouse_inputs(0.0, -300.0);
        assert_eq!(h_left.len(), 1);
        unsafe {
            assert_eq!(h_left[0].Anonymous.mi.dwFlags, MOUSEEVENTF_HWHEEL);
            assert_eq!(h_left[0].Anonymous.mi.mouseData as i32, -360);
        }

        let both = scroll_mouse_inputs(200.0, 400.0);
        assert_eq!(both.len(), 2);
        unsafe {
            assert_eq!(both[0].Anonymous.mi.dwFlags, MOUSEEVENTF_WHEEL);
            assert_eq!(both[0].Anonymous.mi.mouseData as i32, -240);
            assert_eq!(both[1].Anonymous.mi.dwFlags, MOUSEEVENTF_HWHEEL);
            assert_eq!(both[1].Anonymous.mi.mouseData as i32, 480);
        }
    }

    #[test]
    fn held_modifier_release_emits_tagged_keyups_only_for_active_bits() {
        assert!(held_modifier_release_inputs(0).is_empty());
        let mask = modifier_bit(VK_CONTROL) | modifier_bit(VK_SHIFT) | modifier_bit(VK_LWIN);
        let inputs = held_modifier_release_inputs(mask);
        assert_eq!(inputs.len(), 3);
        unsafe {
            assert_eq!(inputs[0].Anonymous.ki.wVk, VK_CONTROL);
            assert_eq!(inputs[1].Anonymous.ki.wVk, VK_SHIFT);
            assert_eq!(inputs[2].Anonymous.ki.wVk, VK_LWIN);
            for inp in &inputs {
                assert_ne!(inp.Anonymous.ki.dwFlags.0 & KEYEVENTF_KEYUP.0, 0);
                assert_eq!(inp.Anonymous.ki.dwExtraInfo, HACHIMI_EVENT_TAG);
            }
            assert_ne!(inputs[2].Anonymous.ki.dwFlags.0 & KEYEVENTF_EXTENDEDKEY.0, 0);
        }
    }

    #[test]
    fn virtual_fence_clamps_human_cursor_to_primary_edge_and_rescues_stranded_restore() {
        let primary = RectI32 {
            left: 0,
            top: 0,
            right: 2560,
            bottom: 1440,
        };
        let virtual_mon = RectI32 {
            left: 2560,
            top: 0,
            right: 3840,
            bottom: 800,
        };

        assert_eq!(
            resolve_fenced_human_cursor(1200, 600, virtual_mon, primary, Some((1190, 595))),
            None
        );
        assert_eq!(
            resolve_fenced_human_cursor(2568, 412, virtual_mon, primary, Some((2559, 405))),
            Some((2559, 412))
        );
        assert_eq!(
            resolve_fenced_human_cursor(2568, 412, virtual_mon, primary, Some((-400, 300))),
            Some((-400, 300))
        );

        assert_eq!(
            resolve_restored_cursor_point((900, 500), true, virtual_mon, primary, Some((800, 400))),
            (900, 500)
        );
        assert_eq!(
            resolve_restored_cursor_point(
                (3000, 350),
                true,
                virtual_mon,
                primary,
                Some((2140, 720))
            ),
            (2140, 720)
        );
        assert_eq!(
            resolve_restored_cursor_point((3000, 350), true, virtual_mon, primary, None),
            (1280, 720)
        );
    }
}
