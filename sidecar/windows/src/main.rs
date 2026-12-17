mod ax;
mod capture;
mod classifier;
mod display;
mod executor;
mod windows;
mod wire;

use capture::{
    crop_and_zoom_2x, encode_agent_frame_jpeg, encode_bgra_jpeg, FrameStream, AGENT_JPEG_QUALITY,
};
use classifier::FrameStatus;
use display::{
    detach_vdd_if_managed, discover_target_display, enable_per_monitor_dpi_v2, DisplayTarget,
    TargetKind,
};
use executor::HybridExecutor;
use serde::Serialize;
use std::io;
use std::sync::atomic::{AtomicBool, AtomicU64, Ordering};
use std::sync::{mpsc, Arc, Mutex};
use std::thread;
use std::time::Duration;
use wire::{
    encode_frame, read_frame, write_all, CancelChunkParams, CaptureParams, CaptureResult,
    ExecuteChunkParams, GetElementAtParams, InitDisplayParams, InitDisplayResult,
    InjectInputParams, LaunchAppParams, LaunchAppResult, ListWindowsParams, ListWindowsResult,
    MoveWindowParams, OkResult, PermissionStatusResult, PreviewFrameEvent,
    RequestPermissionParams, WatchFrameEvent, WireHeader,
};

static SHUTDOWN_REQUESTED: AtomicBool = AtomicBool::new(false);

struct SidecarServer {
    stdout_lock: Mutex<io::Stdout>,
    display: Mutex<Option<DisplayTarget>>,
    frame_stream: Arc<FrameStream>,
    executor: Arc<HybridExecutor>,
    startup_guard_gen: AtomicU64,
    user_placed_on_virtual: AtomicBool,
}

impl SidecarServer {
    fn new() -> Arc<Self> {
        let frame_stream = Arc::new(FrameStream::new());
        let executor = Arc::new(HybridExecutor::new(Arc::clone(&frame_stream)));
        let server = Arc::new(Self {
            stdout_lock: Mutex::new(io::stdout()),
            display: Mutex::new(None),
            frame_stream: Arc::clone(&frame_stream),
            executor,
            startup_guard_gen: AtomicU64::new(0),
            user_placed_on_virtual: AtomicBool::new(false),
        });

        let weak_preview = Arc::downgrade(&server);
        frame_stream.set_preview_callback(Arc::new(move |jpeg, width, height, seq| {
            if let Some(srv) = weak_preview.upgrade() {
                srv.emit_event(
                    "preview_frame",
                    &PreviewFrameEvent { width, height, seq },
                    &[jpeg],
                );
            }
        }));

        let weak_watch = Arc::downgrade(&server);
        frame_stream.set_watch_callback(Arc::new(move |jpeg, width, height, seq, diff_ratio| {
            if let Some(srv) = weak_watch.upgrade() {
                srv.emit_event(
                    "watch_event",
                    &WatchFrameEvent {
                        seq,
                        width,
                        height,
                        status: FrameStatus::Static.as_str().to_string(),
                        diff_ratio,
                    },
                    &[jpeg],
                );
            }
        }));

        let weak_cursor = Arc::downgrade(&server);
        server.executor.set_agent_cursor_callback(Arc::new(move |ev| {
            if let Some(srv) = weak_cursor.upgrade() {
                srv.emit_event("agent_cursor", &ev, &[]);
            }
        }));

        server
    }

    fn current_display(&self) -> Result<DisplayTarget, String> {
        self.display
            .lock()
            .ok()
            .and_then(|g| g.clone())
            .ok_or_else(|| "display not initialized; call init_display first".to_string())
    }

    fn send_response<T: Serialize>(&self, id: u64, method: &str, result: &T, frames: &[Vec<u8>]) {
        match serde_json::to_value(result) {
            Ok(val) => {
                let header = WireHeader {
                    kind: "resp".to_string(),
                    id,
                    method: method.to_string(),
                    params: None,
                    result: Some(val),
                    error: None,
                    frame_lengths: None,
                };
                self.write_wire_frame(header, frames);
            }
            Err(e) => eprintln!("[hachimi-display-win] serialize {method} result: {e}"),
        }
    }

    fn send_error(&self, id: u64, method: &str, message: impl Into<String>) {
        let header = WireHeader {
            kind: "resp".to_string(),
            id,
            method: method.to_string(),
            params: None,
            result: None,
            error: Some(message.into()),
            frame_lengths: None,
        };
        self.write_wire_frame(header, &[]);
    }

    fn emit_event<T: Serialize>(&self, method: &str, payload: &T, frames: &[Vec<u8>]) {
        match serde_json::to_value(payload) {
            Ok(val) => {
                let header = WireHeader {
                    kind: "event".to_string(),
                    id: 0,
                    method: method.to_string(),
                    params: Some(val.clone()),
                    result: Some(val),
                    error: None,
                    frame_lengths: None,
                };
                self.write_wire_frame(header, frames);
            }
            Err(e) => eprintln!("[hachimi-display-win] serialize event {method}: {e}"),
        }
    }

    fn write_wire_frame(&self, header: WireHeader, frames: &[Vec<u8>]) {
        let encoded = match encode_frame(header, frames) {
            Ok(bytes) => bytes,
            Err(e) => {
                eprintln!("[hachimi-display-win] encode frame error: {e}");
                return;
            }
        };
        if let Ok(mut out) = self.stdout_lock.lock() {
            if let Err(e) = write_all(&mut *out, &encoded) {
                eprintln!("[hachimi-display-win] stdout write error: {e}");
                SHUTDOWN_REQUESTED.store(true, Ordering::SeqCst);
            }
        }
    }

    fn handle_rpc(self: &Arc<Self>, req: WireHeader) {
        let id = req.id;
        let method = req.method.clone();
        match method.as_str() {
            "init_display" => {
                let params: InitDisplayParams = req
                    .params
                    .and_then(|v| serde_json::from_value(v).ok())
                    .unwrap_or_default();
                match discover_target_display(params.width, params.height) {
                    Ok(target) => {
                        eprintln!(
                            "[hachimi-display-win] init_display requested={}x{} physical={}x{} logical={}x{} virtual={}",
                            params.width,
                            params.height,
                            target.bounds.width(),
                            target.bounds.height(),
                            target.logical_width,
                            target.logical_height,
                            target.is_virtual()
                        );
                        let res = InitDisplayResult {
                            display_id: target.display_id,
                            width: target.logical_width,
                            height: target.logical_height,
                            is_virtual: target.is_virtual(),
                            ax_trusted: true,
                            screen_capture_granted: true,
                        };
                        if target.kind == TargetKind::VirtualIdd {
                            let moved = windows::evacuate_virtual_display(&target);
                            if moved > 0 {
                                eprintln!(
                                    "[hachimi-display-win] evacuated {moved} window(s) from virtual display on startup"
                                );
                            }
                        }
                        if let Ok(mut g) = self.display.lock() {
                            *g = Some(target.clone());
                        }
                        self.executor.configure_virtual_fence(&target);
                        self.user_placed_on_virtual.store(false, Ordering::SeqCst);
                        let guard_gen = self.startup_guard_gen.fetch_add(1, Ordering::SeqCst) + 1;
                        self.frame_stream.start(target.clone());
                        if target.kind == TargetKind::VirtualIdd {
                            let srv = Arc::clone(self);
                            thread::spawn(move || {
                                for delay_ms in [300u64, 600u64, 900u64] {
                                    thread::sleep(Duration::from_millis(delay_ms));
                                    if SHUTDOWN_REQUESTED.load(Ordering::Relaxed)
                                        || srv.startup_guard_gen.load(Ordering::SeqCst) != guard_gen
                                        || srv.user_placed_on_virtual.load(Ordering::SeqCst)
                                    {
                                        return;
                                    }
                                    let moved = windows::evacuate_virtual_display(&target);
                                    if moved > 0 {
                                        eprintln!(
                                            "[hachimi-display-win] startup guard evacuated {moved} restored window(s) from virtual display"
                                        );
                                        srv.frame_stream.emit_preview_snapshot();
                                    }
                                }
                            });
                        }
                        self.send_response(id, &method, &res, &[]);
                    }
                    Err(e) => self.send_error(id, &method, e),
                }
            }

            "request_permission" => {
                let _params: RequestPermissionParams = req
                    .params
                    .and_then(|v| serde_json::from_value(v).ok())
                    .unwrap_or_default();
                let res = PermissionStatusResult {
                    screen_capture_granted: true,
                    ax_trusted: true,
                };
                self.send_response(id, &method, &res, &[]);
            }

            "list_windows" => {
                let params: ListWindowsParams = req
                    .params
                    .and_then(|v| serde_json::from_value(v).ok())
                    .unwrap_or_default();
                let target = self.display.lock().ok().and_then(|g| g.clone());
                let wins = windows::list_windows(target.as_ref(), params.include_thumbnails);
                self.send_response(id, &method, &ListWindowsResult { windows: wins }, &[]);
            }

            "move_window" => {
                let Some(raw) = req.params else {
                    self.send_error(id, &method, "missing params");
                    return;
                };
                let params: MoveWindowParams = match serde_json::from_value(raw) {
                    Ok(p) => p,
                    Err(e) => {
                        self.send_error(id, &method, format!("invalid move_window params: {e}"));
                        return;
                    }
                };
                let target = match self.current_display() {
                    Ok(t) => t,
                    Err(e) => {
                        self.send_error(id, &method, e);
                        return;
                    }
                };
                if params.to_virtual {
                    self.user_placed_on_virtual.store(true, Ordering::SeqCst);
                }
                match windows::move_window(params.window_id, params.to_virtual, &target) {
                    Ok(()) => {
                        self.send_response(id, &method, &OkResult { ok: true }, &[]);
                        let fs = Arc::clone(&self.frame_stream);
                        thread::spawn(move || {
                            thread::sleep(Duration::from_millis(100));
                            fs.emit_preview_snapshot();
                        });
                    }
                    Err(e) => self.send_error(id, &method, e),
                }
            }

            "launch_app" => {
                let Some(raw) = req.params else {
                    self.send_error(id, &method, "missing params");
                    return;
                };
                let params: LaunchAppParams = match serde_json::from_value(raw) {
                    Ok(p) => p,
                    Err(e) => {
                        self.send_error(id, &method, format!("invalid launch_app params: {e}"));
                        return;
                    }
                };
                self.user_placed_on_virtual.store(true, Ordering::SeqCst);
                match windows::launch_app(&params.app) {
                    Ok(launched) => {
                        self.send_response(
                            id,
                            &method,
                            &LaunchAppResult { ok: true, launched },
                            &[],
                        );
                    }
                    Err(e) => self.send_error(id, &method, e),
                }
            }

            "capture" => {
                let params: CaptureParams = req
                    .params
                    .and_then(|v| serde_json::from_value(v).ok())
                    .unwrap_or_default();
                let frame = match self.frame_stream.capture_latest_or_screenshot() {
                    Ok(f) => f,
                    Err(e) => {
                        self.send_error(id, &method, e);
                        return;
                    }
                };

                if params.mode == "zoom" {
                    if let Some(box_rect) = params.zoom_box {
                        match crop_and_zoom_2x(&frame.payload, box_rect)
                            .and_then(|(bgra, zw, zh)| {
                                encode_bgra_jpeg(&bgra, zw, zh, AGENT_JPEG_QUALITY)
                                    .map(|j| (j, zw as i32, zh as i32))
                            }) {
                            Ok((jpeg, zw, zh)) => {
                                let res = CaptureResult {
                                    seq: frame.seq,
                                    width: zw,
                                    height: zh,
                                    status: FrameStatus::ZoomCrop.as_str().to_string(),
                                    diff_ratio: 0.0,
                                    timestamps_ms: vec![frame.timestamp_ms],
                                };
                                self.send_response(id, &method, &res, &[jpeg]);
                            }
                            Err(e) => self.send_error(id, &method, e),
                        }
                        return;
                    }
                }

                match encode_agent_frame_jpeg(&frame.payload) {
                    Ok(jpeg) => {
                        self.executor.record_observed_frame(frame.clone());
                        let res = CaptureResult {
                            seq: frame.seq,
                            width: frame.width,
                            height: frame.height,
                            status: "STATIC".to_string(),
                            diff_ratio: 0.0,
                            timestamps_ms: vec![frame.timestamp_ms],
                        };
                        self.send_response(id, &method, &res, &[jpeg]);
                    }
                    Err(e) => self.send_error(id, &method, e),
                }
            }

            "get_element_at" => {
                let Some(raw) = req.params else {
                    self.send_error(id, &method, "missing params");
                    return;
                };
                let params: GetElementAtParams = match serde_json::from_value(raw) {
                    Ok(p) => p,
                    Err(e) => {
                        self.send_error(id, &method, format!("invalid get_element_at params: {e}"));
                        return;
                    }
                };
                let target = match self.current_display() {
                    Ok(t) => t,
                    Err(e) => {
                        self.send_error(id, &method, e);
                        return;
                    }
                };
                let res = self.executor.get_element_at(params.x, params.y, &target);
                self.send_response(id, &method, &res, &[]);
            }

            "capture_ax_snapshot" => {
                let target = match self.current_display() {
                    Ok(t) => t,
                    Err(e) => {
                        self.send_error(id, &method, e);
                        return;
                    }
                };
                let res = self.executor.capture_ax_snapshot(&target);
                self.send_response(id, &method, &res, &[]);
            }

            "execute_chunk" => {
                let Some(raw) = req.params else {
                    self.send_error(id, &method, "missing params");
                    return;
                };
                let params: ExecuteChunkParams = match serde_json::from_value(raw) {
                    Ok(p) => p,
                    Err(e) => {
                        self.send_error(id, &method, format!("invalid execute_chunk params: {e}"));
                        return;
                    }
                };
                let target = match self.current_display() {
                    Ok(t) => t,
                    Err(e) => {
                        self.send_error(id, &method, e);
                        return;
                    }
                };
                match self.executor.execute_chunk(params, &target) {
                    Ok((res, frames)) => self.send_response(id, &method, &res, &frames),
                    Err(e) => self.send_error(id, &method, e),
                }
            }

            "inject_input" => {
                let Some(raw) = req.params else {
                    self.send_error(id, &method, "missing params");
                    return;
                };
                let params: InjectInputParams = match serde_json::from_value(raw) {
                    Ok(p) => p,
                    Err(e) => {
                        self.send_error(id, &method, format!("invalid inject_input params: {e}"));
                        return;
                    }
                };
                let target = match self.current_display() {
                    Ok(t) => t,
                    Err(e) => {
                        self.send_error(id, &method, e);
                        return;
                    }
                };
                let ok = self.executor.inject_input(params, &target);
                if ok {
                    self.send_response(id, &method, &OkResult { ok: true }, &[]);
                } else {
                    self.send_error(id, &method, "inject_input unsupported or failed");
                }
            }

            _ => self.send_error(id, &method, format!("unknown method: {method}")),
        }
    }

    fn shutdown(&self) {
        self.executor.shutdown();
        self.frame_stream.stop();
        if let Ok(g) = self.display.lock() {
            if let Some(target) = g.as_ref() {
                if target.kind == TargetKind::VirtualIdd {
                    let _ = windows::evacuate_virtual_display(target);
                }
                detach_vdd_if_managed(target);
            }
        }
    }
}

unsafe extern "system" fn ctrl_handler(_ctrl_type: u32) -> ::windows::Win32::Foundation::BOOL {
    SHUTDOWN_REQUESTED.store(true, Ordering::SeqCst);
    ::windows::Win32::Foundation::BOOL(0)
}

fn main() {
    enable_per_monitor_dpi_v2();
    unsafe {
        let _ = ::windows::Win32::System::Console::SetConsoleCtrlHandler(Some(ctrl_handler), true);
    }

    let server = SidecarServer::new();
    let (mut_tx, mut_rx) = mpsc::channel::<WireHeader>();
    let mut_server = Arc::clone(&server);
    let mut_thread = thread::Builder::new()
        .name("hachimi.mutation".to_string())
        .spawn(move || {
            while let Ok(req) = mut_rx.recv() {
                if SHUTDOWN_REQUESTED.load(Ordering::Relaxed) {
                    break;
                }
                mut_server.handle_rpc(req);
            }
        })
        .expect("spawn mutation thread");

    let mut stdin = io::stdin().lock();
    while !SHUTDOWN_REQUESTED.load(Ordering::Relaxed) {
        match read_frame(&mut stdin) {
            Ok(Some(frame)) => {
                let req = frame.header;
                if req.kind != "req" {
                    continue;
                }
                match req.method.as_str() {
                    "ping" => {
                        server.send_response(req.id, &req.method, &OkResult { ok: true }, &[]);
                    }
                    "cancel_chunk" => {
                        let chunk_id = req
                            .params
                            .and_then(|v| serde_json::from_value::<CancelChunkParams>(v).ok())
                            .map(|p| p.chunk_id)
                            .unwrap_or(0);
                        server.executor.cancel_chunk(chunk_id);
                        server.send_response(req.id, &req.method, &OkResult { ok: true }, &[]);
                    }
                    "execute_chunk" | "inject_input" | "move_window" => {
                        let _ = mut_tx.send(req);
                    }
                    _ => {
                        let srv = Arc::clone(&server);
                        thread::spawn(move || srv.handle_rpc(req));
                    }
                }
            }
            Ok(None) => break,
            Err(e) => {
                eprintln!("[hachimi-display-win] stdin read error: {e}");
                break;
            }
        }
    }

    SHUTDOWN_REQUESTED.store(true, Ordering::SeqCst);
    drop(mut_tx);
    let _ = mut_thread.join();
    server.shutdown();
}
