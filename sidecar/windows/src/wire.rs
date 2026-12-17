use serde::{Deserialize, Serialize};
use serde_json::Value;
use std::io::{self, Read, Write};

pub const MAX_FRAME_BYTES: u32 = 32 * 1024 * 1024;

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq)]
pub struct WireHeader {
    pub kind: String,
    #[serde(default)]
    pub id: u64,
    #[serde(default)]
    pub method: String,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub params: Option<Value>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub result: Option<Value>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub error: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub frame_lengths: Option<Vec<usize>>,
}

#[derive(Debug, Clone, PartialEq)]
pub struct WireFrame {
    pub header: WireHeader,
    pub payload: Vec<u8>,
    pub frames: Vec<Vec<u8>>,
}

#[derive(Debug)]
pub enum WireError {
    InvalidFrameLength(u32),
    InvalidHeaderLength { header_len: u32, total_len: u32 },
    FrameLengthMismatch { expected: usize, actual: usize },
    UnexpectedEof,
    Json(serde_json::Error),
    Io(io::Error),
}

impl std::fmt::Display for WireError {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        match self {
            WireError::InvalidFrameLength(n) => write!(f, "invalid frame length: {n}"),
            WireError::InvalidHeaderLength {
                header_len,
                total_len,
            } => write!(f, "invalid header length {header_len} for total {total_len}"),
            WireError::FrameLengthMismatch { expected, actual } => {
                write!(f, "frame_lengths sum {expected} != payload {actual}")
            }
            WireError::UnexpectedEof => write!(f, "unexpected EOF"),
            WireError::Json(e) => write!(f, "json error: {e}"),
            WireError::Io(e) => write!(f, "io error: {e}"),
        }
    }
}

impl std::error::Error for WireError {}

impl From<serde_json::Error> for WireError {
    fn from(e: serde_json::Error) -> Self {
        WireError::Json(e)
    }
}

impl From<io::Error> for WireError {
    fn from(e: io::Error) -> Self {
        WireError::Io(e)
    }
}

pub fn encode_frame(mut header: WireHeader, frames: &[Vec<u8>]) -> Result<Vec<u8>, WireError> {
    let mut payload = Vec::new();
    if !frames.is_empty() {
        let total_payload: usize = frames.iter().map(Vec::len).sum();
        payload.reserve(total_payload);
        let mut lengths = Vec::with_capacity(frames.len());
        for frame in frames {
            lengths.push(frame.len());
            payload.extend_from_slice(frame);
        }
        header.frame_lengths = Some(lengths);
    }

    let header_bytes = serde_json::to_vec(&header)?;
    let header_len = u32::try_from(header_bytes.len())
        .map_err(|_| WireError::InvalidFrameLength(u32::MAX))?;
    let payload_len =
        u32::try_from(payload.len()).map_err(|_| WireError::InvalidFrameLength(u32::MAX))?;
    let total_len = 4u32
        .checked_add(header_len)
        .and_then(|v| v.checked_add(payload_len))
        .ok_or(WireError::InvalidFrameLength(u32::MAX))?;
    if total_len > MAX_FRAME_BYTES {
        return Err(WireError::InvalidFrameLength(total_len));
    }

    let mut out = Vec::with_capacity(4 + total_len as usize);
    out.extend_from_slice(&total_len.to_be_bytes());
    out.extend_from_slice(&header_len.to_be_bytes());
    out.extend_from_slice(&header_bytes);
    out.extend_from_slice(&payload);
    Ok(out)
}

pub fn read_frame<R: Read>(reader: &mut R) -> Result<Option<WireFrame>, WireError> {
    let mut len_buf = [0u8; 4];
    match read_exact_or_clean_eof(reader, &mut len_buf)? {
        false => return Ok(None),
        true => {}
    }

    let total_len = u32::from_be_bytes(len_buf);
    if !(4..=MAX_FRAME_BYTES).contains(&total_len) {
        return Err(WireError::InvalidFrameLength(total_len));
    }

    let mut body = vec![0u8; total_len as usize];
    reader.read_exact(&mut body).map_err(|e| {
        if e.kind() == io::ErrorKind::UnexpectedEof {
            WireError::UnexpectedEof
        } else {
            WireError::Io(e)
        }
    })?;

    decode_body(&body, total_len).map(Some)
}

pub fn write_all<W: Write>(writer: &mut W, data: &[u8]) -> Result<(), WireError> {
    writer.write_all(data)?;
    writer.flush()?;
    Ok(())
}

fn read_exact_or_clean_eof<R: Read>(reader: &mut R, buf: &mut [u8]) -> Result<bool, WireError> {
    let mut offset = 0;
    while offset < buf.len() {
        match reader.read(&mut buf[offset..]) {
            Ok(0) => {
                if offset == 0 {
                    return Ok(false);
                }
                return Err(WireError::UnexpectedEof);
            }
            Ok(n) => offset += n,
            Err(e) if e.kind() == io::ErrorKind::Interrupted => continue,
            Err(e) => return Err(WireError::Io(e)),
        }
    }
    Ok(true)
}

fn decode_body(body: &[u8], total_len: u32) -> Result<WireFrame, WireError> {
    let header_len = u32::from_be_bytes([body[0], body[1], body[2], body[3]]);
    if header_len > total_len - 4 {
        return Err(WireError::InvalidHeaderLength {
            header_len,
            total_len,
        });
    }
    let header_end = 4 + header_len as usize;
    let header: WireHeader = serde_json::from_slice(&body[4..header_end])?;
    let payload = body[header_end..].to_vec();

    let mut frames = Vec::new();
    if let Some(lengths) = &header.frame_lengths {
        let mut expected: usize = 0;
        for &len in lengths {
            expected = expected
                .checked_add(len)
                .ok_or(WireError::FrameLengthMismatch {
                    expected: usize::MAX,
                    actual: payload.len(),
                })?;
        }
        if expected != payload.len() {
            return Err(WireError::FrameLengthMismatch {
                expected,
                actual: payload.len(),
            });
        }
        frames.reserve(lengths.len());
        let mut cursor = 0;
        for &len in lengths {
            frames.push(payload[cursor..cursor + len].to_vec());
            cursor += len;
        }
    } else if !payload.is_empty() {
        frames.push(payload.clone());
    }

    Ok(WireFrame {
        header,
        payload,
        frames,
    })
}

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq)]
pub struct OkResult {
    pub ok: bool,
}

fn default_width() -> i32 {
    1280
}

fn default_height() -> i32 {
    800
}

fn default_true() -> bool {
    true
}

fn default_capture_mode() -> String {
    "latest".to_string()
}

fn default_human_idle_ms() -> i32 {
    250
}

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq)]
pub struct InitDisplayParams {
    #[serde(default = "default_width")]
    pub width: i32,
    #[serde(default = "default_height")]
    pub height: i32,
}

impl Default for InitDisplayParams {
    fn default() -> Self {
        Self {
            width: 1280,
            height: 800,
        }
    }
}

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq)]
pub struct InitDisplayResult {
    pub display_id: u32,
    pub width: i32,
    pub height: i32,
    #[serde(rename = "virtual")]
    pub is_virtual: bool,
    pub ax_trusted: bool,
    pub screen_capture_granted: bool,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize, PartialEq)]
pub struct RequestPermissionParams {
    #[serde(default)]
    pub kind: String,
}

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq)]
pub struct PermissionStatusResult {
    pub screen_capture_granted: bool,
    pub ax_trusted: bool,
}

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq)]
pub struct ListWindowsParams {
    #[serde(default = "default_true")]
    pub include_thumbnails: bool,
}

impl Default for ListWindowsParams {
    fn default() -> Self {
        Self {
            include_thumbnails: true,
        }
    }
}

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq)]
pub struct WindowEntry {
    pub window_id: u32,
    pub pid: i32,
    pub app_name: String,
    pub title: String,
    pub on_virtual: bool,
    pub on_virtual_display: bool,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub thumbnail_b64: Option<String>,
}

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq)]
pub struct ListWindowsResult {
    pub windows: Vec<WindowEntry>,
}

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq)]
pub struct MoveWindowParams {
    pub window_id: u32,
    pub to_virtual: bool,
}

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq)]
pub struct LaunchAppParams {
    pub app: String,
}

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq)]
pub struct LaunchAppResult {
    pub ok: bool,
    pub launched: String,
}

#[derive(Debug, Clone, Copy, Serialize, Deserialize, PartialEq)]
pub struct ZoomBox {
    pub x1: f64,
    pub y1: f64,
    pub x2: f64,
    pub y2: f64,
}

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq)]
pub struct CaptureParams {
    #[serde(default = "default_capture_mode")]
    pub mode: String,
    #[serde(rename = "box", alias = "zoom_box", default)]
    pub zoom_box: Option<ZoomBox>,
}

impl Default for CaptureParams {
    fn default() -> Self {
        Self {
            mode: "latest".to_string(),
            zoom_box: None,
        }
    }
}

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq)]
pub struct CaptureResult {
    pub seq: u64,
    pub width: i32,
    pub height: i32,
    pub status: String,
    pub diff_ratio: f64,
    pub timestamps_ms: Vec<i64>,
}

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq)]
pub struct GetElementAtParams {
    pub x: f64,
    pub y: f64,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize, PartialEq)]
pub struct GetElementAtResult {
    pub found: bool,
    pub role: String,
    pub title: String,
    pub description: String,
    pub pid: i32,
    pub supports_press: bool,
    pub supports_set_value: bool,
}

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq, Eq)]
pub struct AXSnapshotItem {
    pub key: String,
    pub line: String,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize, PartialEq, Eq)]
pub struct CaptureAXSnapshotResult {
    pub items: Vec<AXSnapshotItem>,
    #[serde(default, skip_serializing_if = "std::ops::Not::not")]
    pub more_below: bool,
    #[serde(default, skip_serializing_if = "std::ops::Not::not")]
    pub more_right: bool,
}

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq)]
pub struct ChunkAction {
    pub a: String,
    #[serde(default)]
    pub x: Option<f64>,
    #[serde(default)]
    pub y: Option<f64>,
    #[serde(default)]
    pub x2: Option<f64>,
    #[serde(default)]
    pub y2: Option<f64>,
    #[serde(default)]
    pub dy: Option<f64>,
    #[serde(default)]
    pub dx: Option<f64>,
    #[serde(default)]
    pub t: Option<String>,
    #[serde(default)]
    pub k: Option<String>,
    #[serde(default)]
    pub ms: Option<i32>,
    #[serde(default)]
    pub risk: Option<Value>,
}

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq)]
pub struct ExecuteChunkParams {
    #[serde(default)]
    pub chunk_id: u64,
    #[serde(default)]
    pub actions: Vec<ChunkAction>,
    #[serde(default)]
    pub abort_diff_threshold: f64,
    #[serde(default = "default_human_idle_ms")]
    pub human_idle_ms: i32,
    #[serde(default)]
    pub approved: bool,
    #[serde(default)]
    pub skip_settle: bool,
}

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq)]
pub struct ExecuteChunkResult {
    pub chunk_id: u64,
    pub executed_count: usize,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub aborted_reason: Option<String>,
    pub layer_used: String,
    pub seq: u64,
    pub width: i32,
    pub height: i32,
    pub status: String,
    pub diff_ratio: f64,
    pub timestamps_ms: Vec<i64>,
    pub frame: CaptureResult,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize, PartialEq)]
pub struct CancelChunkParams {
    #[serde(default)]
    pub chunk_id: u64,
}

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq)]
pub struct InjectInputParams {
    pub kind: String,
    #[serde(default)]
    pub x: Option<f64>,
    #[serde(default)]
    pub y: Option<f64>,
    #[serde(default)]
    pub x2: Option<f64>,
    #[serde(default)]
    pub y2: Option<f64>,
    #[serde(default)]
    pub button: Option<String>,
    #[serde(default)]
    pub click_count: Option<i32>,
    #[serde(default)]
    pub dy: Option<f64>,
    #[serde(default)]
    pub dx: Option<f64>,
    #[serde(default)]
    pub key: Option<String>,
    #[serde(default)]
    pub text: Option<String>,
}

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq)]
pub struct PreviewFrameEvent {
    pub width: i32,
    pub height: i32,
    pub seq: u64,
}

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq)]
pub struct WatchFrameEvent {
    pub seq: u64,
    pub width: i32,
    pub height: i32,
    pub status: String,
    pub diff_ratio: f64,
}

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq)]
pub struct AgentCursorEvent {
    pub kind: String,
    pub x: f64,
    pub y: f64,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub x2: Option<f64>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub y2: Option<f64>,
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::io::Cursor;

    #[test]
    fn roundtrip_wire_frame_with_multiple_binary_payloads() {
        let header = WireHeader {
            kind: "resp".to_string(),
            id: 7,
            method: "execute_chunk".to_string(),
            params: None,
            result: Some(serde_json::json!({"ok": true})),
            error: None,
            frame_lengths: None,
        };
        let frames = vec![vec![0xff, 0xd8, 0x01], vec![0xff, 0xd8, 0x02, 0x03]];
        let encoded = encode_frame(header, &frames).expect("encode_frame");

        let mut cursor = Cursor::new(encoded);
        let decoded = read_frame(&mut cursor)
            .expect("read_frame")
            .expect("expected frame");
        assert_eq!(decoded.header.id, 7);
        assert_eq!(decoded.header.frame_lengths, Some(vec![3, 4]));
        assert_eq!(decoded.frames, frames);
        assert!(read_frame(&mut cursor).expect("eof").is_none());
    }

    #[test]
    fn capture_params_accepts_both_box_and_zoom_box() {
        let from_box: CaptureParams =
            serde_json::from_str(r#"{"mode":"zoom","box":{"x1":10,"y1":20,"x2":100,"y2":200}}"#)
                .expect("decode box");
        let from_zoom: CaptureParams = serde_json::from_str(
            r#"{"mode":"zoom","zoom_box":{"x1":10,"y1":20,"x2":100,"y2":200}}"#,
        )
        .expect("decode zoom_box");
        assert_eq!(from_box, from_zoom);
        assert!(from_box.zoom_box.is_some());
    }

    #[test]
    fn execute_chunk_result_contains_nested_frame_for_go_host() {
        let frame = CaptureResult {
            seq: 42,
            width: 1280,
            height: 800,
            status: "STATIC".to_string(),
            diff_ratio: 0.12,
            timestamps_ms: vec![123456],
        };
        let res = ExecuteChunkResult {
            chunk_id: 9,
            executed_count: 1,
            aborted_reason: None,
            layer_used: "CG".to_string(),
            seq: frame.seq,
            width: frame.width,
            height: frame.height,
            status: frame.status.clone(),
            diff_ratio: frame.diff_ratio,
            timestamps_ms: frame.timestamps_ms.clone(),
            frame,
        };
        let v = serde_json::to_value(&res).expect("serialize");
        assert_eq!(v["frame"]["seq"], 42);
        assert_eq!(v["frame"]["status"], "STATIC");
        assert_eq!(v["seq"], 42);
    }

    #[test]
    fn window_entry_serializes_both_virtual_keys() {
        let entry = WindowEntry {
            window_id: 100,
            pid: 42,
            app_name: "chrome.exe".to_string(),
            title: "Docs".to_string(),
            on_virtual: true,
            on_virtual_display: true,
            thumbnail_b64: None,
        };
        let v = serde_json::to_value(&entry).expect("serialize");
        assert_eq!(v["on_virtual"], true);
        assert_eq!(v["on_virtual_display"], true);
        assert!(v.get("thumbnail_b64").is_none());
    }

    #[test]
    fn launch_app_params_and_result_roundtrip_json() {
        let params: LaunchAppParams =
            serde_json::from_str(r#"{"app":"Notepad"}"#).expect("decode LaunchAppParams");
        assert_eq!(
            params,
            LaunchAppParams {
                app: "Notepad".to_string()
            }
        );
        let params_json = serde_json::to_value(&params).expect("serialize LaunchAppParams");
        assert_eq!(params_json["app"], "Notepad");

        let result = LaunchAppResult {
            ok: true,
            launched: "Notepad".to_string(),
        };
        let encoded = serde_json::to_string(&result).expect("serialize LaunchAppResult");
        let decoded: LaunchAppResult =
            serde_json::from_str(&encoded).expect("decode LaunchAppResult");
        assert_eq!(decoded, result);
    }

    #[test]
    fn capture_ax_snapshot_result_roundtrip_json() {
        let snap = CaptureAXSnapshotResult {
            items: vec![AXSnapshotItem {
                key: "button|Save|10".to_string(),
                line: "button \"Save\" (640,120)".to_string(),
            }],
            more_below: true,
            more_right: false,
        };
        let v = serde_json::to_value(&snap).expect("serialize CaptureAXSnapshotResult");
        assert_eq!(v["items"][0]["key"], "button|Save|10");
        assert_eq!(v["more_below"], true);
        assert!(v.get("more_right").is_none());

        let decoded: CaptureAXSnapshotResult =
            serde_json::from_value(v).expect("decode CaptureAXSnapshotResult");
        assert_eq!(decoded, snap);
    }

    #[test]
    fn agent_cursor_event_roundtrip_json() {
        let click = AgentCursorEvent {
            kind: "click".to_string(),
            x: 173.0,
            y: 1026.0,
            x2: None,
            y2: None,
        };
        let v = serde_json::to_value(&click).expect("serialize click");
        assert_eq!(v["kind"], "click");
        assert!(v.get("x2").is_none());
        assert!(v.get("y2").is_none());
        let decoded: AgentCursorEvent = serde_json::from_value(v).expect("decode click");
        assert_eq!(decoded, click);

        let drag = AgentCursorEvent {
            kind: "drag".to_string(),
            x: 499.0,
            y: 1026.0,
            x2: Some(614.0),
            y2: Some(1026.0),
        };
        let drag_v = serde_json::to_value(&drag).expect("serialize drag");
        let drag_decoded: AgentCursorEvent = serde_json::from_value(drag_v).expect("decode drag");
        assert_eq!(drag_decoded, drag);
    }

    #[test]
    fn rejects_oversized_frame_header() {
        let mut bad = Vec::new();
        bad.extend_from_slice(&(MAX_FRAME_BYTES + 1).to_be_bytes());
        let mut cursor = Cursor::new(bad);
        assert!(matches!(
            read_frame(&mut cursor),
            Err(WireError::InvalidFrameLength(_))
        ));
    }
}
