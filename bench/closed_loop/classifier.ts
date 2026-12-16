export const GRID_W = 64;
export const GRID_H = 40;
export const GRID_CELLS = GRID_W * GRID_H;

export const PIXEL_DELTA_THRESHOLD = 12;
export const STABLE_THRESHOLD = 0.0005;
export const ACTIVE_THRESHOLD = 0.0015;
export const TRANSIENT_THRESHOLD = 0.005;
export const STABLE_FRAME_COUNT = 3;
export const DYNAMIC_LOOKBACK_MS = 400;

export const RING_MAX_CAPACITY = 60;
export const RING_MAX_AGE_MS = 2000;

export type FrameStatus = "STATIC" | "DYNAMIC" | "TRANSIENT" | "NO_CHANGE" | "ZOOM_CROP";

export interface RingFrame<T> {
  seq: number;
  timestampMs: number;
  width: number;
  height: number;
  grid: Uint8Array;
  payload: T;
}

export class FrameRing<T> {
  private frames: RingFrame<T>[] = [];
  constructor(
    private readonly maxCapacity = RING_MAX_CAPACITY,
    private readonly maxAgeMs = RING_MAX_AGE_MS
  ) {}

  push(frame: RingFrame<T>): void {
    const cutoff = frame.timestampMs - this.maxAgeMs;
    this.frames.push(frame);
    while (this.frames.length > this.maxCapacity) {
      this.frames.shift();
    }
    while (this.frames.length > 1 && this.frames[0].timestampMs < cutoff) {
      this.frames.shift();
    }
  }

  latest(): RingFrame<T> | undefined {
    return this.frames.length > 0 ? this.frames[this.frames.length - 1] : undefined;
  }

  since(tsMs: number): RingFrame<T>[] {
    return this.frames.filter((f) => f.timestampMs >= tsMs);
  }

  clear(): void {
    this.frames = [];
  }
}

export function diffRatio(a: Uint8Array, b: Uint8Array, mask?: Uint8Array): number {
  let changed = 0;
  for (let i = 0; i < GRID_CELLS; i++) {
    if (mask && mask[i]) continue;
    const d = a[i] >= b[i] ? a[i] - b[i] : b[i] - a[i];
    if (d >= PIXEL_DELTA_THRESHOLD) changed++;
  }
  return changed / GRID_CELLS;
}

export function detectPeriodicNoiseMask<T>(window: RingFrame<T>[]): Uint8Array {
  const mask = new Uint8Array(GRID_CELLS);
  if (window.length < 3) return mask;
  let maskedCount = 0;
  for (let cell = 0; cell < GRID_CELLS; cell++) {
    let dirChanges = 0;
    let prevSign = 0;
    let firstVal = window[0].grid[cell];
    let minVal = firstVal;
    let maxVal = firstVal;
    for (let i = 1; i < window.length; i++) {
      const cur = window[i].grid[cell];
      const prev = window[i - 1].grid[cell];
      if (cur < minVal) minVal = cur;
      if (cur > maxVal) maxVal = cur;
      const diff = cur - prev;
      if (Math.abs(diff) >= PIXEL_DELTA_THRESHOLD) {
        const sign = diff > 0 ? 1 : -1;
        if (prevSign !== 0 && sign !== prevSign) dirChanges++;
        prevSign = sign;
      }
    }
    const lastVal = window[window.length - 1].grid[cell];
    const reverted = Math.abs(lastVal - firstVal) < PIXEL_DELTA_THRESHOLD;
    if (dirChanges >= 1 && reverted && maxVal - minVal >= PIXEL_DELTA_THRESHOLD) {
      mask[cell] = 1;
      maskedCount++;
    }
  }
  if (maskedCount / GRID_CELLS >= ACTIVE_THRESHOLD) {
    mask.fill(0);
  }
  return mask;
}

export function shouldSettleEarly<T>(baseline: RingFrame<T>, window: RingFrame<T>[]): boolean {
  if (window.length < STABLE_FRAME_COUNT + 1) return false;
  const mask = detectPeriodicNoiseMask(window);
  const anyChange = window.some((f) => diffRatio(baseline.grid, f.grid, mask) >= ACTIVE_THRESHOLD);
  if (!anyChange) return false;
  const n = window.length;
  for (let i = n - STABLE_FRAME_COUNT; i < n; i++) {
    if (diffRatio(window[i - 1].grid, window[i].grid, mask) >= STABLE_THRESHOLD) {
      return false;
    }
  }
  return true;
}

export interface Classification<T> {
  status: FrameStatus;
  diffRatio: number;
  selected: RingFrame<T>[];
}

export function classify<T>(baseline: RingFrame<T>, window: RingFrame<T>[]): Classification<T> {
  if (window.length === 0) {
    return { status: "NO_CHANGE", diffRatio: 0, selected: [baseline] };
  }
  const mask = detectPeriodicNoiseMask(window);
  const latest = window[window.length - 1];
  const finalDiff = diffRatio(baseline.grid, latest.grid, mask);

  let maxBaseDiff = 0;
  let onsetIdx = -1;
  for (let i = 0; i < window.length; i++) {
    const d = diffRatio(baseline.grid, window[i].grid, mask);
    if (d > maxBaseDiff) maxBaseDiff = d;
    if (onsetIdx < 0 && d >= ACTIVE_THRESHOLD) onsetIdx = i;
  }

  const stepDiffs: number[] = [];
  let maxStepDiff = 0;
  for (let i = 1; i < window.length; i++) {
    const d = diffRatio(window[i - 1].grid, window[i].grid, mask);
    if (d > maxStepDiff) maxStepDiff = d;
    stepDiffs.push(d);
  }

  if (maxBaseDiff < ACTIVE_THRESHOLD && maxStepDiff < ACTIVE_THRESHOLD) {
    return { status: "NO_CHANGE", diffRatio: finalDiff, selected: [latest] };
  }

  const tail = stepDiffs.slice(-STABLE_FRAME_COUNT);
  const tailAllActive = tail.length >= STABLE_FRAME_COUNT && tail.every((d) => d > ACTIVE_THRESHOLD);
  const tailSettled = tail.length >= STABLE_FRAME_COUNT && tail.every((d) => d < STABLE_THRESHOLD);
  const lastStepActive = stepDiffs.length > 0 && stepDiffs[stepDiffs.length - 1] > ACTIVE_THRESHOLD;

  if (tailAllActive || (!tailSettled && lastStepActive)) {
    const targetTs = latest.timestampMs - DYNAMIC_LOOKBACK_MS;
    let best = window[0];
    let bestDist = Math.abs(best.timestampMs - targetTs);
    for (let i = 0; i < window.length - 1; i++) {
      const dist = Math.abs(window[i].timestampMs - targetTs);
      if (dist < bestDist) {
        bestDist = dist;
        best = window[i];
      }
    }
    const selected = best.seq === latest.seq ? [latest] : [best, latest];
    return { status: "DYNAMIC", diffRatio: Math.max(finalDiff, maxStepDiff), selected };
  }

  if (window.length >= 3) {
    const start = onsetIdx >= 0 ? onsetIdx : 0;
    let bestScore = -1;
    let bestPeak = -1;
    for (let i = start; i < window.length - 1; i++) {
      const fromBase = diffRatio(baseline.grid, window[i].grid, mask);
      const fromLatest = diffRatio(window[i].grid, latest.grid, mask);
      // Require true spike-and-revert so monotonic A->B->C transitions don't false-trigger TRANSIENT
      if (fromBase > TRANSIENT_THRESHOLD && fromLatest > TRANSIENT_THRESHOLD && finalDiff < fromBase * 0.5) {
        const score = Math.min(fromBase, fromLatest);
        if (score > bestScore) {
          bestScore = score;
          bestPeak = i;
        }
      }
    }
    if (bestPeak >= 0) {
      return { status: "TRANSIENT", diffRatio: Math.max(finalDiff, bestScore), selected: [window[bestPeak], latest] };
    }
  }

  return { status: "STATIC", diffRatio: finalDiff, selected: [latest] };
}
