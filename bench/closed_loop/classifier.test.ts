import { describe, expect, test } from "bun:test";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { GRID_CELLS, RingFrame, classify } from "./classifier.ts";

interface Patch { start: number; len: number; value: number }
interface FrameSpec { timestamp_ms: number; fill: number; patches?: Patch[] }
interface Case {
  name: string;
  baseline_fill: number;
  frames: FrameSpec[];
  expected_status: string;
  expected_frame_count: number;
}

function makeFrame(seq: number, ts: number, fill: number, patches?: Patch[]): RingFrame<number> {
  const grid = new Uint8Array(GRID_CELLS).fill(fill);
  for (const p of patches ?? []) {
    const end = Math.min(GRID_CELLS, p.start + p.len);
    for (let i = p.start; i < end; i++) grid[i] = p.value;
  }
  return { seq, timestampMs: ts, width: 1280, height: 800, grid, payload: seq };
}

describe("shared classifier replay fixtures", () => {
  const fixturePath = join(import.meta.dir, "..", "replay", "classifier_cases.json");
  const suite = JSON.parse(readFileSync(fixturePath, "utf-8")) as { cases: Case[] };

  for (const tc of suite.cases) {
    test(tc.name, () => {
      const base = makeFrame(0, 900, tc.baseline_fill);
      const window = tc.frames.map((f, i) => makeFrame(i + 1, f.timestamp_ms, f.fill, f.patches));
      const res = classify(base, window);
      expect(res.status).toBe(tc.expected_status);
      expect(res.selected.length).toBe(tc.expected_frame_count);
    });
  }

  test("monotonic two-step transition is STATIC not TRANSIENT", () => {
    const base = makeFrame(0, 900, 100);
    const window = [
      makeFrame(1, 1000, 160),
      makeFrame(2, 1033, 220),
      makeFrame(3, 1066, 220),
      makeFrame(4, 1100, 220),
    ];
    const res = classify(base, window);
    expect(res.status).toBe("STATIC");
    expect(res.selected.length).toBe(1);
  });
});
