use std::collections::VecDeque;

pub const GRID_W: usize = 64;
pub const GRID_H: usize = 40;
pub const GRID_CELLS: usize = GRID_W * GRID_H;

pub const PIXEL_DELTA_THRESHOLD: u8 = 12;
pub const STABLE_THRESHOLD: f64 = 0.0005;
pub const ACTIVE_THRESHOLD: f64 = 0.0015;
pub const TRANSIENT_THRESHOLD: f64 = 0.005;
pub const STABLE_FRAME_COUNT: usize = 3;
pub const EARLY_SETTLE_STABLE_FRAMES: usize = 2;
pub const DYNAMIC_LOOKBACK_MS: i64 = 400;

pub const RING_MAX_CAPACITY: usize = 60;
pub const RING_MAX_AGE_MS: i64 = 2_000;

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum FrameStatus {
    Static,
    Dynamic,
    Transient,
    NoChange,
    ZoomCrop,
}

impl FrameStatus {
    pub fn as_str(&self) -> &'static str {
        match self {
            FrameStatus::Static => "STATIC",
            FrameStatus::Dynamic => "DYNAMIC",
            FrameStatus::Transient => "TRANSIENT",
            FrameStatus::NoChange => "NO_CHANGE",
            FrameStatus::ZoomCrop => "ZOOM_CROP",
        }
    }
}

#[derive(Debug, Clone)]
pub struct RingFrame<T> {
    pub seq: u64,
    pub timestamp_ms: i64,
    pub width: i32,
    pub height: i32,
    pub grid: [u8; GRID_CELLS],
    pub payload: T,
}

#[derive(Debug)]
pub struct FrameRing<T> {
    max_capacity: usize,
    max_age_ms: i64,
    frames: VecDeque<RingFrame<T>>,
}

impl<T: Clone> FrameRing<T> {
    pub fn new(max_capacity: usize, max_age_ms: i64) -> Self {
        Self {
            max_capacity: max_capacity.max(1),
            max_age_ms: max_age_ms.max(1),
            frames: VecDeque::with_capacity(max_capacity.max(1)),
        }
    }

    pub fn push(&mut self, frame: RingFrame<T>) {
        let cutoff = frame.timestamp_ms - self.max_age_ms;
        self.frames.push_back(frame);
        while self.frames.len() > self.max_capacity {
            self.frames.pop_front();
        }
        while self.frames.len() > 1 {
            if let Some(front) = self.frames.front() {
                if front.timestamp_ms < cutoff {
                    self.frames.pop_front();
                    continue;
                }
            }
            break;
        }
    }

    pub fn latest(&self) -> Option<RingFrame<T>> {
        self.frames.back().cloned()
    }

    pub fn frames_since(&self, since_ms: i64) -> Vec<RingFrame<T>> {
        self.frames
            .iter()
            .filter(|f| f.timestamp_ms >= since_ms)
            .cloned()
            .collect()
    }

    #[cfg(test)]
    pub fn len(&self) -> usize {
        self.frames.len()
    }
}

pub fn downsample_bgra(bgra: &[u8], width: usize, height: usize, stride: usize) -> [u8; GRID_CELLS] {
    let mut grid = [0u8; GRID_CELLS];
    if width == 0 || height == 0 || stride < width * 4 || bgra.len() < height * stride {
        return grid;
    }

    for gy in 0..GRID_H {
        let sy = ((gy * 2 + 1) * height) / (2 * GRID_H);
        let sy = sy.min(height - 1);
        let row_off = sy * stride;
        for gx in 0..GRID_W {
            let sx = ((gx * 2 + 1) * width) / (2 * GRID_W);
            let sx = sx.min(width - 1);
            let off = row_off + sx * 4;
            let b = bgra[off] as u32;
            let g = bgra[off + 1] as u32;
            let r = bgra[off + 2] as u32;
            grid[gy * GRID_W + gx] = ((299 * r + 587 * g + 114 * b) / 1000) as u8;
        }
    }
    grid
}

pub fn diff_ratio(a: &[u8; GRID_CELLS], b: &[u8; GRID_CELLS]) -> f64 {
    diff_ratio_masked(a, b, None)
}

pub fn diff_ratio_masked(
    a: &[u8; GRID_CELLS],
    b: &[u8; GRID_CELLS],
    ignore_mask: Option<&[bool; GRID_CELLS]>,
) -> f64 {
    let mut changed = 0usize;
    let mut total = 0usize;
    for i in 0..GRID_CELLS {
        if let Some(mask) = ignore_mask {
            if mask[i] {
                continue;
            }
        }
        total += 1;
        if a[i].abs_diff(b[i]) >= PIXEL_DELTA_THRESHOLD {
            changed += 1;
        }
    }
    if total == 0 {
        return 0.0;
    }
    changed as f64 / total as f64
}

pub fn detect_periodic_noise_mask<T>(frames: &[RingFrame<T>]) -> [bool; GRID_CELLS] {
    let mut mask = [false; GRID_CELLS];
    if frames.len() < 4 {
        return mask;
    }

    let mut toggle_counts = [0u16; GRID_CELLS];
    let mut candidate_cells = [false; GRID_CELLS];

    for i in 1..frames.len() {
        let prev = &frames[i - 1].grid;
        let curr = &frames[i].grid;
        let ratio = diff_ratio(prev, curr);
        if ratio <= 0.0 || ratio >= ACTIVE_THRESHOLD {
            continue;
        }
        for c in 0..GRID_CELLS {
            if prev[c].abs_diff(curr[c]) >= PIXEL_DELTA_THRESHOLD {
                toggle_counts[c] = toggle_counts[c].saturating_add(1);
                candidate_cells[c] = true;
            }
        }
    }

    let mut masked_count = 0usize;
    for c in 0..GRID_CELLS {
        if !candidate_cells[c] {
            continue;
        }
        let mut reverted = toggle_counts[c] >= 2;
        if !reverted {
            let limit = frames.len().min(12);
            let start_val = frames[0].grid[c];
            let mut diverged = false;
            for f in &frames[1..limit] {
                if !diverged {
                    if f.grid[c].abs_diff(start_val) >= PIXEL_DELTA_THRESHOLD {
                        diverged = true;
                    }
                } else if f.grid[c].abs_diff(start_val) < PIXEL_DELTA_THRESHOLD {
                    reverted = true;
                    break;
                }
            }
        }
        if reverted {
            mask[c] = true;
            masked_count += 1;
        }
    }

    if (masked_count as f64 / GRID_CELLS as f64) >= ACTIVE_THRESHOLD {
        return [false; GRID_CELLS];
    }
    mask
}

pub fn should_settle_early<T>(baseline: &RingFrame<T>, window: &[RingFrame<T>]) -> bool {
    if window.len() < EARLY_SETTLE_STABLE_FRAMES + 1 {
        return false;
    }
    let mask = detect_periodic_noise_mask(window);
    let any_change = window
        .iter()
        .any(|f| diff_ratio_masked(&baseline.grid, &f.grid, Some(&mask)) >= ACTIVE_THRESHOLD);
    if !any_change {
        return false;
    }
    let n = window.len();
    for i in (n - EARLY_SETTLE_STABLE_FRAMES)..n {
        if diff_ratio_masked(&window[i - 1].grid, &window[i].grid, Some(&mask)) >= STABLE_THRESHOLD
        {
            return false;
        }
    }
    true
}

pub fn is_wait_settled<T>(
    baseline: &RingFrame<T>,
    window: &[RingFrame<T>],
    now_ms: i64,
    settle_hold_ms: i64,
) -> bool {
    if window.is_empty() {
        return false;
    }
    let mask = detect_periodic_noise_mask(window);
    let mut saw_change = false;
    let mut last_change_ms = baseline.timestamp_ms;
    let mut prev_grid = &baseline.grid;

    for frame in window {
        let from_base = diff_ratio_masked(&baseline.grid, &frame.grid, Some(&mask));
        let from_prev = diff_ratio_masked(prev_grid, &frame.grid, Some(&mask));
        if from_base >= ACTIVE_THRESHOLD {
            if !saw_change || from_prev >= STABLE_THRESHOLD {
                saw_change = true;
                last_change_ms = frame.timestamp_ms;
            }
        } else if saw_change && from_prev >= STABLE_THRESHOLD {
            last_change_ms = frame.timestamp_ms;
        }
        prev_grid = &frame.grid;
    }
    saw_change && (now_ms - last_change_ms) >= settle_hold_ms
}

pub fn is_actively_moving<T>(
    baseline: &RingFrame<T>,
    window: &[RingFrame<T>],
    now_ms: i64,
    recency_ms: i64,
) -> bool {
    if window.len() < 2 {
        return false;
    }
    let mask = detect_periodic_noise_mask(window);
    let mut saw_onset = false;
    let mut change_count = 0usize;
    let mut last_change_ms = baseline.timestamp_ms;
    let mut prev_grid = &baseline.grid;

    for frame in window {
        let from_base = diff_ratio_masked(&baseline.grid, &frame.grid, Some(&mask));
        let from_prev = diff_ratio_masked(prev_grid, &frame.grid, Some(&mask));
        if from_base >= ACTIVE_THRESHOLD {
            saw_onset = true;
        }
        if from_prev >= STABLE_THRESHOLD {
            change_count += 1;
            last_change_ms = frame.timestamp_ms;
        }
        prev_grid = &frame.grid;
    }
    saw_onset && change_count >= 2 && (now_ms - last_change_ms) <= recency_ms
}

#[derive(Debug, Clone)]
pub struct Classification<T> {
    pub status: FrameStatus,
    pub diff_ratio: f64,
    pub selected: Vec<RingFrame<T>>,
}

pub fn classify<T: Clone>(
    baseline: &RingFrame<T>,
    window: &[RingFrame<T>],
) -> Classification<T> {
    if window.is_empty() {
        return Classification {
            status: FrameStatus::NoChange,
            diff_ratio: 0.0,
            selected: vec![baseline.clone()],
        };
    }

    let mask = detect_periodic_noise_mask(window);
    let latest = &window[window.len() - 1];
    let final_diff = diff_ratio_masked(&baseline.grid, &latest.grid, Some(&mask));

    let mut max_base_diff = 0.0f64;
    let mut onset_idx: Option<usize> = None;
    for (idx, f) in window.iter().enumerate() {
        let d = diff_ratio_masked(&baseline.grid, &f.grid, Some(&mask));
        if d > max_base_diff {
            max_base_diff = d;
        }
        if onset_idx.is_none() && d >= ACTIVE_THRESHOLD {
            onset_idx = Some(idx);
        }
    }

    let mut step_diffs = Vec::with_capacity(window.len().saturating_sub(1));
    let mut max_step_diff = 0.0f64;
    for i in 1..window.len() {
        let d = diff_ratio_masked(&window[i - 1].grid, &window[i].grid, Some(&mask));
        if d > max_step_diff {
            max_step_diff = d;
        }
        step_diffs.push(d);
    }

    if max_base_diff < ACTIVE_THRESHOLD && max_step_diff < ACTIVE_THRESHOLD {
        return Classification {
            status: FrameStatus::NoChange,
            diff_ratio: final_diff,
            selected: vec![latest.clone()],
        };
    }

    let tail_all_active = step_diffs.len() >= STABLE_FRAME_COUNT
        && step_diffs[step_diffs.len() - STABLE_FRAME_COUNT..]
            .iter()
            .all(|&d| d > ACTIVE_THRESHOLD);
    let tail_settled = step_diffs.len() >= STABLE_FRAME_COUNT
        && step_diffs[step_diffs.len() - STABLE_FRAME_COUNT..]
            .iter()
            .all(|&d| d < STABLE_THRESHOLD);
    let last_step_active = step_diffs.last().copied().unwrap_or(0.0) > ACTIVE_THRESHOLD;

    if tail_all_active || (!tail_settled && last_step_active) {
        let target_ts = latest.timestamp_ms - DYNAMIC_LOOKBACK_MS;
        let mut best = &window[0];
        let mut best_dist = (best.timestamp_ms - target_ts).abs();
        for f in &window[..window.len().saturating_sub(1)] {
            let dist = (f.timestamp_ms - target_ts).abs();
            if dist < best_dist {
                best_dist = dist;
                best = f;
            }
        }
        let selected = if best.seq == latest.seq {
            vec![latest.clone()]
        } else {
            vec![best.clone(), latest.clone()]
        };
        return Classification {
            status: FrameStatus::Dynamic,
            diff_ratio: final_diff.max(max_step_diff),
            selected,
        };
    }

    if window.len() >= 3 {
        let start = onset_idx.unwrap_or(0);
        let mut best_peak: Option<(f64, usize)> = None;
        for i in start..(window.len() - 1) {
            let from_base = diff_ratio_masked(&baseline.grid, &window[i].grid, Some(&mask));
            let from_latest = diff_ratio_masked(&window[i].grid, &latest.grid, Some(&mask));
            if from_base > TRANSIENT_THRESHOLD
                && from_latest > TRANSIENT_THRESHOLD
                && final_diff < from_base * 0.5
            {
                let score = from_base.min(from_latest);
                if best_peak.map_or(true, |(s, _)| score > s) {
                    best_peak = Some((score, i));
                }
            }
        }
        if let Some((score, peak_idx)) = best_peak {
            return Classification {
                status: FrameStatus::Transient,
                diff_ratio: final_diff.max(score),
                selected: vec![window[peak_idx].clone(), latest.clone()],
            };
        }
    }

    if final_diff < ACTIVE_THRESHOLD {
        return Classification {
            status: FrameStatus::NoChange,
            diff_ratio: final_diff,
            selected: vec![latest.clone()],
        };
    }

    Classification {
        status: FrameStatus::Static,
        diff_ratio: final_diff,
        selected: vec![latest.clone()],
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn solid_frame(seq: u64, ts: i64, luma: u8) -> RingFrame<u64> {
        RingFrame {
            seq,
            timestamp_ms: ts,
            width: 1280,
            height: 800,
            grid: [luma; GRID_CELLS],
            payload: seq,
        }
    }

    #[test]
    fn detects_no_change_even_with_blinking_caret() {
        let base = solid_frame(1, 1000, 200);
        let mut window = Vec::new();
        for i in 0..6 {
            let mut f = solid_frame(i + 2, 1000 + (i as i64 + 1) * 30, 200);
            if i % 2 == 1 {
                f.grid[100] = 20;
            }
            window.push(f);
        }
        let res = classify(&base, &window);
        assert_eq!(res.status, FrameStatus::NoChange);
        assert_eq!(res.selected.len(), 1);
    }

    #[test]
    fn focus_flicker_reverting_to_baseline_classifies_as_no_change() {
        let base = solid_frame(1, 1000, 200);
        let mut flicker = solid_frame(2, 1030, 200);
        for i in 0..6 {
            flicker.grid[i] = 100;
        }
        let window = vec![
            flicker,
            solid_frame(3, 1060, 200),
            solid_frame(4, 1090, 200),
            solid_frame(5, 1120, 200),
        ];
        let res = classify(&base, &window);
        assert_eq!(res.status, FrameStatus::NoChange);
        assert_eq!(res.diff_ratio, 0.0);
        assert_eq!(res.selected.len(), 1);
    }

    #[test]
    fn detects_static_after_settle() {
        let base = solid_frame(1, 1000, 100);
        let window = vec![
            solid_frame(2, 1030, 180),
            solid_frame(3, 1060, 180),
            solid_frame(4, 1090, 180),
            solid_frame(5, 1120, 180),
        ];
        assert!(should_settle_early(&base, &window));
        let res = classify(&base, &window);
        assert_eq!(res.status, FrameStatus::Static);
        assert_eq!(res.selected.len(), 1);
        assert_eq!(res.selected[0].seq, 5);
    }

    #[test]
    fn settles_early_after_two_stable_frames() {
        let base = solid_frame(1, 1000, 100);
        let one_stable = vec![
            solid_frame(2, 1030, 180),
            solid_frame(3, 1060, 180),
        ];
        assert!(!should_settle_early(&base, &one_stable));

        let two_stable = vec![
            solid_frame(2, 1030, 180),
            solid_frame(3, 1060, 180),
            solid_frame(4, 1090, 180),
        ];
        assert!(should_settle_early(&base, &two_stable));
    }

    #[test]
    fn detects_transient_flash_and_keeps_peak_plus_latest() {
        let base = solid_frame(1, 1000, 100);
        let window = vec![
            solid_frame(2, 1040, 220),
            solid_frame(3, 1080, 100),
            solid_frame(4, 1120, 100),
            solid_frame(5, 1160, 100),
        ];
        let res = classify(&base, &window);
        assert_eq!(res.status, FrameStatus::Transient);
        assert_eq!(res.selected.len(), 2);
        assert_eq!(res.selected[0].seq, 2);
        assert_eq!(res.selected[1].seq, 5);
    }

    #[test]
    fn detects_dynamic_motion_and_returns_two_frames() {
        let base = solid_frame(1, 1000, 20);
        let window = vec![
            solid_frame(2, 1050, 60),
            solid_frame(3, 1150, 110),
            solid_frame(4, 1300, 160),
            solid_frame(5, 1450, 210),
        ];
        let res = classify(&base, &window);
        assert_eq!(res.status, FrameStatus::Dynamic);
        assert_eq!(res.selected.len(), 2);
        assert_eq!(res.selected[0].seq, 2);
        assert_eq!(res.selected[1].seq, 5);
    }

    #[test]
    fn ring_enforces_age_and_capacity() {
        let mut ring = FrameRing::new(5, 2000);
        for i in 0..10 {
            ring.push(solid_frame(i + 1, (i as i64) * 500, 128));
        }
        assert!(ring.len() <= 5);
        assert_eq!(ring.latest().unwrap().seq, 10);
    }

    #[test]
    fn downsample_bgra_computes_luma() {
        let w = 64;
        let h = 40;
        let mut bgra = vec![0u8; w * h * 4];
        for px in bgra.chunks_exact_mut(4) {
            px[0] = 0; // B
            px[1] = 255; // G
            px[2] = 0; // R
            px[3] = 255; // A
        }
        let grid = downsample_bgra(&bgra, w, h, w * 4);
        assert!(grid.iter().all(|&v| v == 149));
    }

    #[test]
    fn shared_classifier_replay_fixtures_match() {
        #[derive(serde::Deserialize)]
        struct Patch {
            start: usize,
            len: usize,
            value: u8,
        }
        #[derive(serde::Deserialize)]
        struct FrameSpec {
            timestamp_ms: i64,
            fill: u8,
            #[serde(default)]
            patches: Vec<Patch>,
        }
        #[derive(serde::Deserialize)]
        struct Case {
            name: String,
            baseline_fill: u8,
            frames: Vec<FrameSpec>,
            expected_status: String,
            expected_frame_count: usize,
        }
        #[derive(serde::Deserialize)]
        struct Suite {
            cases: Vec<Case>,
        }

        let path = std::path::Path::new(env!("CARGO_MANIFEST_DIR"))
            .join("..")
            .join("..")
            .join("bench")
            .join("replay")
            .join("classifier_cases.json");
        let raw = std::fs::read_to_string(&path).expect("read shared classifier_cases.json");
        let suite: Suite = serde_json::from_str(&raw).expect("parse classifier_cases.json");
        assert!(!suite.cases.is_empty());

        for tc in suite.cases {
            let base = solid_frame(0, 900, tc.baseline_fill);
            let mut window = Vec::with_capacity(tc.frames.len());
            for (idx, fs) in tc.frames.iter().enumerate() {
                let mut f = solid_frame((idx + 1) as u64, fs.timestamp_ms, fs.fill);
                for p in &fs.patches {
                    let end = (p.start + p.len).min(GRID_CELLS);
                    for cell in &mut f.grid[p.start..end] {
                        *cell = p.value;
                    }
                }
                window.push(f);
            }
            let res = classify(&base, &window);
            assert_eq!(
                res.status.as_str(),
                tc.expected_status,
                "replay case {} status mismatch",
                tc.name
            );
            assert_eq!(
                res.selected.len(),
                tc.expected_frame_count,
                "replay case {} frame count mismatch",
                tc.name
            );
        }
    }
}
