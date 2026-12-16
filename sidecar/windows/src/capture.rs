use crate::classifier::{
    diff_ratio, downsample_bgra, FrameRing, RingFrame, ACTIVE_THRESHOLD, GRID_CELLS,
    RING_MAX_AGE_MS, RING_MAX_CAPACITY,
};
use crate::display::DisplayTarget;
use crate::wire::ZoomBox;
use jpeg_encoder::{ColorType, Encoder, SamplingFactor};
use std::sync::atomic::{AtomicBool, AtomicU64, Ordering};
use std::sync::{Arc, Mutex};
use std::thread::{self, JoinHandle};
use std::time::{Duration, SystemTime, UNIX_EPOCH};
use windows::core::Interface;
use windows::Win32::Graphics::Direct3D::D3D_DRIVER_TYPE_UNKNOWN;
use windows::Win32::Graphics::Direct3D11::{
    D3D11CreateDevice, ID3D11Device, ID3D11DeviceContext, ID3D11Texture2D, D3D11_CPU_ACCESS_READ,
    D3D11_CREATE_DEVICE_BGRA_SUPPORT, D3D11_MAPPED_SUBRESOURCE, D3D11_MAP_READ,
    D3D11_SDK_VERSION, D3D11_TEXTURE2D_DESC, D3D11_USAGE_STAGING,
};
use windows::Win32::Graphics::Dxgi::Common::DXGI_FORMAT_B8G8R8A8_UNORM;
use windows::Win32::Graphics::Dxgi::{
    CreateDXGIFactory1, IDXGIFactory1, IDXGIOutput1, IDXGIOutputDuplication,
    DXGI_ERROR_ACCESS_LOST, DXGI_ERROR_WAIT_TIMEOUT, DXGI_OUTDUPL_FRAME_INFO,
};
use windows::Win32::Graphics::Gdi::{
    BitBlt, CreateCompatibleDC, CreateDIBSection, DeleteDC, DeleteObject, GetDC, ReleaseDC,
    SelectObject, BITMAPINFO, BITMAPINFOHEADER, BI_RGB, DIB_RGB_COLORS, HBITMAP, HGDIOBJ,
    SRCCOPY,
};

pub const PREVIEW_JPEG_QUALITY: u8 = 92;
pub const AGENT_JPEG_QUALITY: u8 = 70;
pub const PREVIEW_MIN_INTERVAL_MS: i64 = 25;
pub const WATCH_MIN_INTERVAL_MS: i64 = 1_000;
pub const MAX_PREVIEW_WIDTH: usize = 2560;
pub const MAX_PREVIEW_HEIGHT: usize = 1600;
pub const MAX_AGENT_WIDTH: usize = 1280;
pub const MAX_AGENT_HEIGHT: usize = 720;
pub const MAX_ZOOM_WIDTH: usize = 2560;
pub const MAX_ZOOM_HEIGHT: usize = 1600;

#[derive(Clone)]
pub struct CapturedFrame {
    pub width: usize,
    pub height: usize,
    pub bgra: Arc<Vec<u8>>,
}

pub type PreviewCallback = Arc<dyn Fn(Vec<u8>, i32, i32, u64) + Send + Sync>;
pub type WatchCallback = Arc<dyn Fn(Vec<u8>, i32, i32, u64, f64) + Send + Sync>;

pub struct FrameStream {
    ring: Arc<Mutex<FrameRing<CapturedFrame>>>,
    latest_preview: Arc<Mutex<Option<CapturedFrame>>>,
    seq: Arc<AtomicU64>,
    running: Arc<AtomicBool>,
    worker: Mutex<Option<JoinHandle<()>>>,
    target: Mutex<Option<DisplayTarget>>,
    preview_cb: Mutex<Option<PreviewCallback>>,
    watch_cb: Mutex<Option<WatchCallback>>,
}

impl FrameStream {
    pub fn new() -> Self {
        Self {
            ring: Arc::new(Mutex::new(FrameRing::new(RING_MAX_CAPACITY, RING_MAX_AGE_MS))),
            latest_preview: Arc::new(Mutex::new(None)),
            seq: Arc::new(AtomicU64::new(0)),
            running: Arc::new(AtomicBool::new(false)),
            worker: Mutex::new(None),
            target: Mutex::new(None),
            preview_cb: Mutex::new(None),
            watch_cb: Mutex::new(None),
        }
    }

    pub fn set_preview_callback(&self, cb: PreviewCallback) {
        if let Ok(mut guard) = self.preview_cb.lock() {
            *guard = Some(cb);
        }
    }

    pub fn set_watch_callback(&self, cb: WatchCallback) {
        if let Ok(mut guard) = self.watch_cb.lock() {
            *guard = Some(cb);
        }
    }

    pub fn start(&self, target: DisplayTarget) {
        self.stop();

        if let Ok(mut t) = self.target.lock() {
            *t = Some(target.clone());
        }
        self.running.store(true, Ordering::SeqCst);

        let ring = Arc::clone(&self.ring);
        let latest_preview = Arc::clone(&self.latest_preview);
        let seq = Arc::clone(&self.seq);
        let running = Arc::clone(&self.running);
        let preview_cb = self.preview_cb.lock().ok().and_then(|g| g.clone());
        let watch_cb = self.watch_cb.lock().ok().and_then(|g| g.clone());

        let handle = thread::Builder::new()
            .name("hachimi.capture".to_string())
            .spawn(move || {
                capture_loop(target, ring, latest_preview, seq, running, preview_cb, watch_cb);
            })
            .expect("spawn capture thread");

        if let Ok(mut w) = self.worker.lock() {
            *w = Some(handle);
        }
    }

    pub fn stop(&self) {
        self.running.store(false, Ordering::SeqCst);
        if let Ok(mut w) = self.worker.lock() {
            if let Some(handle) = w.take() {
                let _ = handle.join();
            }
        }
    }

    pub fn latest(&self) -> Option<RingFrame<CapturedFrame>> {
        self.ring.lock().ok().and_then(|r| r.latest())
    }

    pub fn frames_since(&self, since_ms: i64) -> Vec<RingFrame<CapturedFrame>> {
        self.ring
            .lock()
            .ok()
            .map(|r| r.frames_since(since_ms))
            .unwrap_or_default()
    }

    pub fn record_heartbeat_if_idle(&self) {
        let now = now_ms();
        let Ok(mut ring) = self.ring.lock() else {
            return;
        };
        let Some(latest) = ring.latest() else {
            return;
        };
        if now - latest.timestamp_ms >= 30 {
            let next_seq = self.seq.fetch_add(1, Ordering::Relaxed) + 1;
            ring.push(RingFrame {
                seq: next_seq,
                timestamp_ms: now,
                width: latest.width,
                height: latest.height,
                grid: latest.grid,
                payload: latest.payload,
            });
        }
    }

    pub fn emit_preview_snapshot(&self) {
        let Some(latest_rf) = self.latest() else {
            return;
        };
        let preview_frame = self
            .latest_preview
            .lock()
            .ok()
            .and_then(|g| g.clone())
            .unwrap_or_else(|| latest_rf.payload.clone());
        let cb = self.preview_cb.lock().ok().and_then(|g| g.clone());
        if let Some(cb) = cb {
            if let Ok(jpeg) = encode_bgra_preview_jpeg(
                &preview_frame.bgra,
                preview_frame.width,
                preview_frame.height,
            ) {
                cb(
                    jpeg,
                    preview_frame.width as i32,
                    preview_frame.height as i32,
                    latest_rf.seq,
                );
            }
        }
    }

    pub fn capture_latest_or_screenshot(&self) -> Result<RingFrame<CapturedFrame>, String> {
        for _ in 0..15 {
            if let Some(frame) = self.latest() {
                return Ok(frame);
            }
            thread::sleep(Duration::from_millis(25));
        }

        let target = self
            .target
            .lock()
            .ok()
            .and_then(|g| g.clone())
            .ok_or_else(|| "display not initialized".to_string())?;

        let raw = capture_gdi(&target)?;
        if let Ok(mut guard) = self.latest_preview.lock() {
            *guard = Some(cap_preview_frame(&raw));
        }
        let captured = scale_if_needed(
            raw,
            target.logical_width as usize,
            target.logical_height as usize,
        );
        let frame = push_captured(&self.ring, &self.seq, captured);
        Ok(frame)
    }
}

impl Drop for FrameStream {
    fn drop(&mut self) {
        self.stop();
    }
}

fn capture_loop(
    target: DisplayTarget,
    ring: Arc<Mutex<FrameRing<CapturedFrame>>>,
    latest_preview: Arc<Mutex<Option<CapturedFrame>>>,
    seq: Arc<AtomicU64>,
    running: Arc<AtomicBool>,
    preview_cb: Option<PreviewCallback>,
    watch_cb: Option<WatchCallback>,
) {
    let mut dxgi = match DxgiCapturer::new(&target) {
        Ok(cap) => {
            eprintln!(
                "[hachimi-display-win] DXGI Desktop Duplication active on {} ({}, {}x{})",
                target.device_name,
                target.adapter_string,
                target.bounds.width(),
                target.bounds.height()
            );
            Some(cap)
        }
        Err(err) => {
            eprintln!(
                "[hachimi-display-win] DXGI unavailable on {} ({}): {err}; using GDI BitBlt fallback",
                target.device_name, target.adapter_string
            );
            None
        }
    };

    let lw = target.logical_width as usize;
    let lh = target.logical_height as usize;

    let mut last_preview_ms: i64 = 0;
    let mut last_watch_ms: i64 = 0;
    let mut last_watch_grid: Option<[u8; GRID_CELLS]> = None;
    let mut last_dxgi_retry_ms: i64 = now_ms();

    if let Ok(initial) = capture_gdi(&target) {
        let preview_src = cap_preview_frame(&initial);
        if let Ok(mut guard) = latest_preview.lock() {
            *guard = Some(preview_src.clone());
        }
        let rf = push_captured(&ring, &seq, scale_if_needed(initial, lw, lh));
        maybe_emit_preview(&preview_cb, &preview_src, rf.seq, &mut last_preview_ms);
        maybe_emit_watch(&watch_cb, &rf, &mut last_watch_ms, &mut last_watch_grid);
    }

    while running.load(Ordering::Relaxed) {
        if let Some(cap) = dxgi.as_mut() {
            match cap.acquire_frame(33) {
                Ok(Some(captured)) => {
                    let preview_src = cap_preview_frame(&captured);
                    if let Ok(mut guard) = latest_preview.lock() {
                        *guard = Some(preview_src.clone());
                    }
                    let rf = push_captured(&ring, &seq, scale_if_needed(captured, lw, lh));
                    maybe_emit_preview(&preview_cb, &preview_src, rf.seq, &mut last_preview_ms);
                    maybe_emit_watch(&watch_cb, &rf, &mut last_watch_ms, &mut last_watch_grid);
                }
                Ok(None) => {
                    push_heartbeat_if_needed(&ring, &seq);
                }
                Err(DxgiErr::AccessLost) => {
                    eprintln!("[hachimi-display-win] DXGI access lost, reinitializing");
                    dxgi = None;
                    last_dxgi_retry_ms = now_ms();
                    thread::sleep(Duration::from_millis(80));
                }
                Err(DxgiErr::Fatal(msg)) => {
                    eprintln!("[hachimi-display-win] DXGI error ({msg}), falling back to GDI");
                    dxgi = None;
                    last_dxgi_retry_ms = now_ms();
                }
            }
        } else {
            let now = now_ms();
            if now - last_dxgi_retry_ms >= 2_000 {
                last_dxgi_retry_ms = now;
                if let Ok(rebuilt) = DxgiCapturer::new(&target) {
                    eprintln!("[hachimi-display-win] DXGI Desktop Duplication recovered");
                    dxgi = Some(rebuilt);
                    continue;
                }
            }

            if let Ok(raw) = capture_gdi(&target) {
                let preview_src = cap_preview_frame(&raw);
                let captured = scale_if_needed(raw, lw, lh);
                let grid = downsample_bgra(
                    &captured.bgra,
                    captured.width,
                    captured.height,
                    captured.width * 4,
                );
                let changed = ring
                    .lock()
                    .ok()
                    .and_then(|r| r.latest())
                    .map(|prev| prev.grid != grid)
                    .unwrap_or(true);
                let rf = push_captured_with_grid(&ring, &seq, captured, grid);
                if changed {
                    if let Ok(mut guard) = latest_preview.lock() {
                        *guard = Some(preview_src.clone());
                    }
                    maybe_emit_preview(&preview_cb, &preview_src, rf.seq, &mut last_preview_ms);
                    maybe_emit_watch(&watch_cb, &rf, &mut last_watch_ms, &mut last_watch_grid);
                }
            }
            thread::sleep(Duration::from_millis(33));
        }
    }
}

fn push_captured(
    ring: &Arc<Mutex<FrameRing<CapturedFrame>>>,
    seq: &Arc<AtomicU64>,
    captured: CapturedFrame,
) -> RingFrame<CapturedFrame> {
    let grid = downsample_bgra(
        &captured.bgra,
        captured.width,
        captured.height,
        captured.width * 4,
    );
    push_captured_with_grid(ring, seq, captured, grid)
}

fn push_captured_with_grid(
    ring: &Arc<Mutex<FrameRing<CapturedFrame>>>,
    seq: &Arc<AtomicU64>,
    captured: CapturedFrame,
    grid: [u8; GRID_CELLS],
) -> RingFrame<CapturedFrame> {
    let next_seq = seq.fetch_add(1, Ordering::Relaxed) + 1;
    let rf = RingFrame {
        seq: next_seq,
        timestamp_ms: now_ms(),
        width: captured.width as i32,
        height: captured.height as i32,
        grid,
        payload: captured,
    };
    if let Ok(mut guard) = ring.lock() {
        guard.push(rf.clone());
    }
    rf
}

fn push_heartbeat_if_needed(ring: &Arc<Mutex<FrameRing<CapturedFrame>>>, seq: &Arc<AtomicU64>) {
    let now = now_ms();
    let Ok(mut guard) = ring.lock() else {
        return;
    };
    let Some(latest) = guard.latest() else {
        return;
    };
    if now - latest.timestamp_ms >= 30 {
        let next_seq = seq.fetch_add(1, Ordering::Relaxed) + 1;
        guard.push(RingFrame {
            seq: next_seq,
            timestamp_ms: now,
            width: latest.width,
            height: latest.height,
            grid: latest.grid,
            payload: latest.payload,
        });
    }
}

fn maybe_emit_preview(
    cb: &Option<PreviewCallback>,
    preview_src: &CapturedFrame,
    seq: u64,
    last_preview_ms: &mut i64,
) {
    let Some(cb) = cb else {
        return;
    };
    let now = now_ms();
    if now - *last_preview_ms < PREVIEW_MIN_INTERVAL_MS {
        return;
    }
    if let Ok(jpeg) = encode_bgra_preview_jpeg(
        &preview_src.bgra,
        preview_src.width,
        preview_src.height,
    ) {
        *last_preview_ms = now;
        cb(jpeg, preview_src.width as i32, preview_src.height as i32, seq);
    }
}

fn maybe_emit_watch(
    cb: &Option<WatchCallback>,
    rf: &RingFrame<CapturedFrame>,
    last_watch_ms: &mut i64,
    last_watch_grid: &mut Option<[u8; GRID_CELLS]>,
) {
    let Some(cb) = cb else {
        return;
    };
    let now = now_ms();
    if *last_watch_ms > 0 && now - *last_watch_ms < WATCH_MIN_INTERVAL_MS {
        return;
    }
    let ratio = match last_watch_grid {
        Some(prev) => diff_ratio(prev, &rf.grid),
        None => 1.0,
    };
    if last_watch_grid.is_some() && ratio < ACTIVE_THRESHOLD {
        return;
    }
    if let Ok(jpeg) = encode_agent_frame_jpeg(&rf.payload) {
        *last_watch_ms = now;
        *last_watch_grid = Some(rf.grid);
        cb(jpeg, rf.width, rf.height, rf.seq, ratio);
    }
}

fn cap_preview_frame(frame: &CapturedFrame) -> CapturedFrame {
    if frame.width <= MAX_PREVIEW_WIDTH && frame.height <= MAX_PREVIEW_HEIGHT {
        return frame.clone();
    }
    let scale = (MAX_PREVIEW_WIDTH as f64 / frame.width.max(1) as f64)
        .min(MAX_PREVIEW_HEIGHT as f64 / frame.height.max(1) as f64);
    let dst_w = ((frame.width as f64 * scale).round() as usize).max(1);
    let dst_h = ((frame.height as f64 * scale).round() as usize).max(1);
    scale_if_needed(frame.clone(), dst_w, dst_h)
}

enum DxgiErr {
    AccessLost,
    Fatal(String),
}

struct DxgiCapturer {
    device: ID3D11Device,
    context: ID3D11DeviceContext,
    duplication: IDXGIOutputDuplication,
    staging: Option<(ID3D11Texture2D, u32, u32)>,
}

impl DxgiCapturer {
    fn new(target: &DisplayTarget) -> Result<Self, String> {
        unsafe {
            let factory: IDXGIFactory1 =
                CreateDXGIFactory1().map_err(|e| format!("CreateDXGIFactory1: {e}"))?;
            let target_hmon = target.hmonitor();

            let mut adapter_idx = 0u32;
            while let Ok(adapter) = factory.EnumAdapters1(adapter_idx) {
                let mut out_idx = 0u32;
                while let Ok(output) = adapter.EnumOutputs(out_idx) {
                    if let Ok(desc) = output.GetDesc() {
                        if desc.Monitor == target_hmon {
                            let mut device: Option<ID3D11Device> = None;
                            let mut context: Option<ID3D11DeviceContext> = None;
                            D3D11CreateDevice(
                                &adapter,
                                D3D_DRIVER_TYPE_UNKNOWN,
                                None,
                                D3D11_CREATE_DEVICE_BGRA_SUPPORT,
                                None,
                                D3D11_SDK_VERSION,
                                Some(&mut device),
                                None,
                                Some(&mut context),
                            )
                            .map_err(|e| format!("D3D11CreateDevice: {e}"))?;

                            let device = device.ok_or("D3D11 device missing")?;
                            let context = context.ok_or("D3D11 context missing")?;
                            let output1: IDXGIOutput1 =
                                output.cast().map_err(|e| format!("IDXGIOutput1: {e}"))?;
                            let duplication = output1
                                .DuplicateOutput(&device)
                                .map_err(|e| format!("DuplicateOutput: {e}"))?;

                            return Ok(Self {
                                device,
                                context,
                                duplication,
                                staging: None,
                            });
                        }
                    }
                    out_idx += 1;
                }
                adapter_idx += 1;
            }
            Err("target HMONITOR not found in DXGI outputs".to_string())
        }
    }

    fn acquire_frame(&mut self, timeout_ms: u32) -> Result<Option<CapturedFrame>, DxgiErr> {
        unsafe {
            let mut info = DXGI_OUTDUPL_FRAME_INFO::default();
            let mut resource = None;
            match self
                .duplication
                .AcquireNextFrame(timeout_ms, &mut info, &mut resource)
            {
                Ok(()) => {}
                Err(e) if e.code() == DXGI_ERROR_WAIT_TIMEOUT => return Ok(None),
                Err(e) if e.code() == DXGI_ERROR_ACCESS_LOST => return Err(DxgiErr::AccessLost),
                Err(e) => return Err(DxgiErr::Fatal(e.to_string())),
            }

            let copy_res = (|| -> Result<CapturedFrame, DxgiErr> {
                let res = resource.ok_or_else(|| DxgiErr::Fatal("null desktop resource".into()))?;
                let tex: ID3D11Texture2D = res
                    .cast()
                    .map_err(|e| DxgiErr::Fatal(format!("cast texture: {e}")))?;

                let mut desc = D3D11_TEXTURE2D_DESC::default();
                tex.GetDesc(&mut desc);

                let needs_new = match &self.staging {
                    Some((_, w, h)) => *w != desc.Width || *h != desc.Height,
                    None => true,
                };
                if needs_new {
                    let mut staging_desc = desc;
                    staging_desc.Usage = D3D11_USAGE_STAGING;
                    staging_desc.BindFlags = 0;
                    staging_desc.CPUAccessFlags = D3D11_CPU_ACCESS_READ.0 as u32;
                    staging_desc.MiscFlags = 0;
                    staging_desc.Format = DXGI_FORMAT_B8G8R8A8_UNORM;
                    let mut st: Option<ID3D11Texture2D> = None;
                    self.device
                        .CreateTexture2D(&staging_desc, None, Some(&mut st))
                        .map_err(|e| DxgiErr::Fatal(format!("CreateTexture2D: {e}")))?;
                    let st = st.ok_or_else(|| DxgiErr::Fatal("null staging texture".into()))?;
                    self.staging = Some((st, desc.Width, desc.Height));
                }

                let (staging_tex, w, h) = self.staging.as_ref().unwrap();
                let width = *w as usize;
                let height = *h as usize;

                self.context.CopyResource(staging_tex, &tex);

                let mut mapped = D3D11_MAPPED_SUBRESOURCE::default();
                self.context
                    .Map(staging_tex, 0, D3D11_MAP_READ, 0, Some(&mut mapped))
                    .map_err(|e| DxgiErr::Fatal(format!("Map: {e}")))?;

                let row_bytes = width * 4;
                let pitch = mapped.RowPitch as usize;
                let mut bgra = vec![0u8; height * row_bytes];
                let src_base = mapped.pData as *const u8;
                for y in 0..height {
                    let src = std::slice::from_raw_parts(src_base.add(y * pitch), row_bytes);
                    bgra[y * row_bytes..(y + 1) * row_bytes].copy_from_slice(src);
                }
                self.context.Unmap(staging_tex, 0);

                Ok(CapturedFrame {
                    width,
                    height,
                    bgra: Arc::new(bgra),
                })
            })();

            let _ = self.duplication.ReleaseFrame();
            copy_res.map(Some)
        }
    }
}

pub fn capture_gdi(target: &DisplayTarget) -> Result<CapturedFrame, String> {
    let w = target.bounds.width();
    let h = target.bounds.height();
    if w <= 0 || h <= 0 {
        return Err("invalid monitor bounds".to_string());
    }

    unsafe {
        let screen_dc = GetDC(None);
        if screen_dc.is_invalid() {
            return Err("GetDC failed".to_string());
        }
        let mem_dc = CreateCompatibleDC(screen_dc);
        if mem_dc.is_invalid() {
            ReleaseDC(None, screen_dc);
            return Err("CreateCompatibleDC failed".to_string());
        }

        let bmi = BITMAPINFO {
            bmiHeader: BITMAPINFOHEADER {
                biSize: std::mem::size_of::<BITMAPINFOHEADER>() as u32,
                biWidth: w,
                biHeight: -h,
                biPlanes: 1,
                biBitCount: 32,
                biCompression: BI_RGB.0,
                ..Default::default()
            },
            ..Default::default()
        };

        let mut bits: *mut std::ffi::c_void = std::ptr::null_mut();
        let dib: HBITMAP = match CreateDIBSection(mem_dc, &bmi, DIB_RGB_COLORS, &mut bits, None, 0)
        {
            Ok(bmp) => bmp,
            Err(e) => {
                let _ = DeleteDC(mem_dc);
                ReleaseDC(None, screen_dc);
                return Err(format!("CreateDIBSection: {e}"));
            }
        };

        let old = SelectObject(mem_dc, HGDIOBJ(dib.0));
        let blt = BitBlt(
            mem_dc,
            0,
            0,
            w,
            h,
            screen_dc,
            target.bounds.left,
            target.bounds.top,
            SRCCOPY,
        );

        let result = if blt.is_ok() && !bits.is_null() {
            let byte_len = (w as usize) * (h as usize) * 4;
            let src = std::slice::from_raw_parts(bits as *const u8, byte_len);
            Ok(CapturedFrame {
                width: w as usize,
                height: h as usize,
                bgra: Arc::new(src.to_vec()),
            })
        } else {
            Err(format!("BitBlt failed: {:?}", blt.err()))
        };

        SelectObject(mem_dc, old);
        let _ = DeleteObject(HGDIOBJ(dib.0));
        let _ = DeleteDC(mem_dc);
        ReleaseDC(None, screen_dc);
        result
    }
}

fn scale_if_needed(frame: CapturedFrame, dst_w: usize, dst_h: usize) -> CapturedFrame {
    if dst_w == 0 || dst_h == 0 || (frame.width == dst_w && frame.height == dst_h) {
        return frame;
    }
    let src_w = frame.width;
    let src_h = frame.height;
    let scale_x = src_w as f64 / dst_w as f64;
    let scale_y = src_h as f64 / dst_h as f64;
    let mut out = vec![0u8; dst_w * dst_h * 4];
    for dy in 0..dst_h {
        let fy = ((dy as f64 + 0.5) * scale_y - 0.5).clamp(0.0, (src_h - 1) as f64);
        let y0 = fy as usize;
        let y1 = (y0 + 1).min(src_h - 1);
        let wy = ((fy - y0 as f64) * 256.0) as u32;
        let iwy = 256 - wy;
        let row0 = y0 * src_w;
        let row1 = y1 * src_w;
        let dst_row = dy * dst_w;

        for dx in 0..dst_w {
            let fx = ((dx as f64 + 0.5) * scale_x - 0.5).clamp(0.0, (src_w - 1) as f64);
            let x0 = fx as usize;
            let x1 = (x0 + 1).min(src_w - 1);
            let wx = ((fx - x0 as f64) * 256.0) as u32;
            let iwx = 256 - wx;

            let p00 = (row0 + x0) * 4;
            let p10 = (row0 + x1) * 4;
            let p01 = (row1 + x0) * 4;
            let p11 = (row1 + x1) * 4;
            let d = (dst_row + dx) * 4;

            for c in 0..3 {
                let top = frame.bgra[p00 + c] as u32 * iwx + frame.bgra[p10 + c] as u32 * wx;
                let bot = frame.bgra[p01 + c] as u32 * iwx + frame.bgra[p11 + c] as u32 * wx;
                out[d + c] = ((top * iwy + bot * wy + 32768) >> 16) as u8;
            }
            out[d + 3] = 255;
        }
    }
    CapturedFrame {
        width: dst_w,
        height: dst_h,
        bgra: Arc::new(out),
    }
}

pub fn encode_bgra_preview_jpeg(
    bgra: &[u8],
    width: usize,
    height: usize,
) -> Result<Vec<u8>, String> {
    if width == 0 || height == 0 || bgra.len() < width * height * 4 {
        return Err("invalid BGRA buffer dimensions".to_string());
    }
    let mut out = Vec::with_capacity((width * height) / 4);
    let mut encoder = Encoder::new(&mut out, PREVIEW_JPEG_QUALITY);
    encoder.set_sampling_factor(SamplingFactor::R_4_4_4);
    encoder
        .encode(bgra, width as u16, height as u16, ColorType::Bgra)
        .map_err(|e| format!("preview jpeg encode: {e}"))?;
    Ok(out)
}

pub fn encode_bgra_jpeg(
    bgra: &[u8],
    width: usize,
    height: usize,
    quality: u8,
) -> Result<Vec<u8>, String> {
    if width == 0 || height == 0 || bgra.len() < width * height * 4 {
        return Err("invalid BGRA buffer dimensions".to_string());
    }
    let mut out = Vec::with_capacity((width * height) / 6);
    let encoder = Encoder::new(&mut out, quality);
    encoder
        .encode(bgra, width as u16, height as u16, ColorType::Bgra)
        .map_err(|e| format!("jpeg encode: {e}"))?;
    Ok(out)
}

pub fn encode_agent_frame_jpeg(frame: &CapturedFrame) -> Result<Vec<u8>, String> {
    if frame.width <= MAX_AGENT_WIDTH && frame.height <= MAX_AGENT_HEIGHT {
        return encode_bgra_jpeg(&frame.bgra, frame.width, frame.height, AGENT_JPEG_QUALITY);
    }
    let scale = (MAX_AGENT_WIDTH as f64 / frame.width.max(1) as f64)
        .min(MAX_AGENT_HEIGHT as f64 / frame.height.max(1) as f64);
    let dst_w = ((frame.width as f64 * scale).round() as usize).clamp(1, MAX_AGENT_WIDTH);
    let dst_h = ((frame.height as f64 * scale).round() as usize).clamp(1, MAX_AGENT_HEIGHT);
    let scaled = scale_if_needed(frame.clone(), dst_w, dst_h);
    encode_bgra_jpeg(&scaled.bgra, scaled.width, scaled.height, AGENT_JPEG_QUALITY)
}

pub fn crop_and_zoom_2x(
    frame: &CapturedFrame,
    box_rect: ZoomBox,
) -> Result<(Vec<u8>, usize, usize), String> {
    let w = frame.width as f64;
    let h = frame.height as f64;
    if frame.width == 0 || frame.height == 0 {
        return Err("empty frame".to_string());
    }

    let x1 = box_rect.x1.min(box_rect.x2).clamp(0.0, w).floor() as usize;
    let y1 = box_rect.y1.min(box_rect.y2).clamp(0.0, h).floor() as usize;
    let x2 = box_rect.x1.max(box_rect.x2).clamp(0.0, w).ceil() as usize;
    let y2 = box_rect.y1.max(box_rect.y2).clamp(0.0, h).ceil() as usize;

    let src_x = x1.min(frame.width - 1);
    let src_y = y1.min(frame.height - 1);
    let crop_w = x2.saturating_sub(src_x).max(1).min(frame.width - src_x);
    let crop_h = y2.saturating_sub(src_y).max(1).min(frame.height - src_y);

    let mut dst_w = crop_w * 2;
    let mut dst_h = crop_h * 2;
    if dst_w > MAX_ZOOM_WIDTH || dst_h > MAX_ZOOM_HEIGHT {
        let scale = (MAX_ZOOM_WIDTH as f64 / dst_w as f64)
            .min(MAX_ZOOM_HEIGHT as f64 / dst_h as f64);
        dst_w = ((dst_w as f64 * scale).round() as usize).max(1);
        dst_h = ((dst_h as f64 * scale).round() as usize).max(1);
    }

    let mut out = vec![0u8; dst_w * dst_h * 4];
    for dy in 0..dst_h {
        let fy = (dy as f64 + 0.5) * (crop_h as f64 / dst_h as f64) - 0.5;
        let sy0 = fy.floor().clamp(0.0, (crop_h - 1) as f64) as usize;
        let sy1 = (sy0 + 1).min(crop_h - 1);
        let wy = (fy - sy0 as f64).clamp(0.0, 1.0);

        for dx in 0..dst_w {
            let fx = (dx as f64 + 0.5) * (crop_w as f64 / dst_w as f64) - 0.5;
            let sx0 = fx.floor().clamp(0.0, (crop_w - 1) as f64) as usize;
            let sx1 = (sx0 + 1).min(crop_w - 1);
            let wx = (fx - sx0 as f64).clamp(0.0, 1.0);

            let p00 = ((src_y + sy0) * frame.width + (src_x + sx0)) * 4;
            let p10 = ((src_y + sy0) * frame.width + (src_x + sx1)) * 4;
            let p01 = ((src_y + sy1) * frame.width + (src_x + sx0)) * 4;
            let p11 = ((src_y + sy1) * frame.width + (src_x + sx1)) * 4;
            let dst = (dy * dst_w + dx) * 4;

            for c in 0..3 {
                let top = frame.bgra[p00 + c] as f64 * (1.0 - wx)
                    + frame.bgra[p10 + c] as f64 * wx;
                let bot = frame.bgra[p01 + c] as f64 * (1.0 - wx)
                    + frame.bgra[p11 + c] as f64 * wx;
                out[dst + c] = (top * (1.0 - wy) + bot * wy).round().clamp(0.0, 255.0) as u8;
            }
            out[dst + 3] = 255;
        }
    }

    Ok((out, dst_w, dst_h))
}

pub fn now_ms() -> i64 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_millis() as i64)
        .unwrap_or(0)
}

#[cfg(test)]
mod tests {
    use super::*;

    fn jpeg_dimensions(data: &[u8]) -> Option<(u16, u16)> {
        if data.len() < 4 || data[0] != 0xff || data[1] != 0xd8 {
            return None;
        }
        let mut i = 2;
        while i + 1 < data.len() {
            while i < data.len() && data[i] != 0xff {
                i += 1;
            }
            while i < data.len() && data[i] == 0xff {
                i += 1;
            }
            if i >= data.len() {
                break;
            }
            let marker = data[i];
            i += 1;
            if marker == 0xd9 || marker == 0xda {
                break;
            }
            if matches!(marker, 0x01 | 0xd0..=0xd8) {
                continue;
            }
            if i + 2 > data.len() {
                break;
            }
            let len = u16::from_be_bytes([data[i], data[i + 1]]) as usize;
            if matches!(marker, 0xc0..=0xc2) && i + 7 <= data.len() {
                let height = u16::from_be_bytes([data[i + 3], data[i + 4]]);
                let width = u16::from_be_bytes([data[i + 5], data[i + 6]]);
                return Some((width, height));
            }
            if len < 2 || i + len > data.len() {
                break;
            }
            i += len;
        }
        None
    }

    #[test]
    fn encodes_jpeg_and_zooms_2x() {
        let w = 64usize;
        let h = 40usize;
        let bgra = vec![128u8; w * h * 4];
        let jpeg = encode_bgra_jpeg(&bgra, w, h, AGENT_JPEG_QUALITY).expect("encode jpeg");
        assert!(jpeg.len() > 2 && jpeg[0] == 0xff && jpeg[1] == 0xd8);

        let frame = CapturedFrame {
            width: w,
            height: h,
            bgra: Arc::new(bgra),
        };
        let (zoomed, zw, zh) = crop_and_zoom_2x(
            &frame,
            ZoomBox {
                x1: 10.0,
                y1: 5.0,
                x2: 30.0,
                y2: 25.0,
            },
        )
        .expect("zoom");
        assert_eq!((zw, zh), (40, 40));
        assert_eq!(zoomed.len(), 40 * 40 * 4);

        let preview = encode_bgra_preview_jpeg(&frame.bgra, w, h).expect("encode 4:4:4 preview");
        assert!(preview.len() >= jpeg.len());
        let scaled = scale_if_needed(frame, 32, 20);
        assert_eq!((scaled.width, scaled.height), (32, 20));
        assert_eq!(scaled.bgra[0], 128);
    }

    #[test]
    fn watch_frame_caps_agent_jpeg_to_720p() {
        let w = 1920usize;
        let h = 1080usize;
        let mut bgra = vec![0u8; w * h * 4];
        for y in 0..h {
            for x in 0..w {
                let idx = (y * w + x) * 4;
                bgra[idx] = (x % 256) as u8;
                bgra[idx + 1] = (y % 256) as u8;
                bgra[idx + 2] = ((x + y) % 256) as u8;
                bgra[idx + 3] = 255;
            }
        }
        let grid = downsample_bgra(&bgra, w, h, w * 4);
        let rf = RingFrame {
            seq: 1,
            timestamp_ms: now_ms(),
            width: w as i32,
            height: h as i32,
            grid,
            payload: CapturedFrame {
                width: w,
                height: h,
                bgra: Arc::new(bgra),
            },
        };

        let captured = Arc::new(Mutex::new(None::<Vec<u8>>));
        let sink = Arc::clone(&captured);
        let cb: Option<WatchCallback> = Some(Arc::new(move |jpeg, _w, _h, _seq, _ratio| {
            *sink.lock().unwrap() = Some(jpeg);
        }));
        let mut last_watch_ms = 0i64;
        let mut last_watch_grid = None;
        maybe_emit_watch(&cb, &rf, &mut last_watch_ms, &mut last_watch_grid);

        let jpeg = captured
            .lock()
            .unwrap()
            .take()
            .expect("watch callback emitted frame");
        assert!(jpeg.len() > 2 && jpeg[0] == 0xff && jpeg[1] == 0xd8);
        let (width, height) = jpeg_dimensions(&jpeg).expect("parse JPEG SOF dimensions");
        assert_eq!((width, height), (1280, 720));
    }
}
