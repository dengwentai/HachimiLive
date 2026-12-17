import { describe, expect, test } from "bun:test";
import {
  AgentCursorController,
  DRAG_TRAIL_TTL_MS,
  computeConstantSpeedDurationMs,
  extractWaypointsFromActionLine,
  smoothConstantSpeed,
} from "./cursor";

const DISPLAY_W = 1920;
const DISPLAY_H = 1080;

function stepOpts(overrides: Partial<{ humanControl: boolean; computerUseActive: boolean }> = {}) {
  return {
    humanControl: overrides.humanControl ?? false,
    computerUseActive: overrides.computerUseActive ?? true,
    logicalWidth: DISPLAY_W,
    logicalHeight: DISPLAY_H,
  };
}

describe("smoothConstantSpeed", () => {
  test("hits exact boundaries, clamps out-of-range inputs, and is monotonically increasing", () => {
    expect(smoothConstantSpeed(-0.25)).toBe(0);
    expect(smoothConstantSpeed(0)).toBe(0);
    expect(smoothConstantSpeed(0.5)).toBeCloseTo(0.5, 10);
    expect(smoothConstantSpeed(1)).toBe(1);
    expect(smoothConstantSpeed(1.5)).toBe(1);

    let prev = -1;
    for (let i = 0; i <= 200; i++) {
      const t = i / 200;
      const v = smoothConstantSpeed(t);
      expect(v).toBeGreaterThanOrEqual(prev);
      expect(v).toBeGreaterThanOrEqual(0);
      expect(v).toBeLessThanOrEqual(1);
      prev = v;
    }
  });

  test("maintains strictly constant velocity across [0.15, 0.85] and smooth symmetric ramps", () => {
    const dt = 0.01;
    const expectedSlope = 1 / (1 - 0.12);

    for (let step = 15; step < 85; step++) {
      const t = step / 100;
      const slope = (smoothConstantSpeed(t + dt) - smoothConstantSpeed(t)) / dt;
      expect(slope).toBeCloseTo(expectedSlope, 8);
    }

    const rampInSlope = (smoothConstantSpeed(0.06) - smoothConstantSpeed(0.05)) / dt;
    const rampOutSlope = (smoothConstantSpeed(0.95) - smoothConstantSpeed(0.94)) / dt;
    expect(rampInSlope).toBeLessThan(expectedSlope);
    expect(rampOutSlope).toBeCloseTo(rampInSlope, 8);
    expect(smoothConstantSpeed(0.2) + smoothConstantSpeed(0.8)).toBeCloseTo(1, 10);
  });
});

describe("computeConstantSpeedDurationMs", () => {
  test("produces identical duration for equal horizontal and vertical ref-px distances", () => {
    const horizNormal = computeConstantSpeedDurationMs(0, 0, 400 / 1920, 0, 1920, 1080, false);
    const vertNormal = computeConstantSpeedDurationMs(0, 0, 0, 400 / 1080, 1920, 1080, false);
    expect(horizNormal).toBe(vertNormal);
    expect(horizNormal).toBe(Math.round((400 / 5500) * 1000));

    const horiz16x10 = computeConstantSpeedDurationMs(0, 0, 400 / 1920, 0, 2560, 1600, false);
    const vert16x10 = computeConstantSpeedDurationMs(0, 0, 0, 400 / 1200, 2560, 1600, false);
    expect(horiz16x10).toBe(vert16x10);
  });

  test("moves drags slower than normal glides and respects same-spot/tiny/min/max clamps", () => {
    const normal = computeConstantSpeedDurationMs(0.1, 0.2, 0.1 + 400 / 1920, 0.2, 1920, 1080, false);
    const drag = computeConstantSpeedDurationMs(0.1, 0.2, 0.1 + 400 / 1920, 0.2, 1920, 1080, true);
    expect(drag).toBeGreaterThan(normal);
    expect(drag).toBe(Math.round((400 / 4000) * 1000));

    expect(computeConstantSpeedDurationMs(0.5, 0.5, 0.5, 0.5, 1920, 1080, false)).toBe(0);
    expect(computeConstantSpeedDurationMs(0.5, 0.5, 0.5 + 3 / 1920, 0.5, 1920, 1080, false)).toBe(35);
    expect(computeConstantSpeedDurationMs(0.5, 0.5, 0.5 + 50 / 1920, 0.5, 1920, 1080, false)).toBe(45);
    expect(computeConstantSpeedDurationMs(0.5, 0.5, 0.5 + 50 / 1920, 0.5, 1920, 1080, true)).toBe(100);
    expect(computeConstantSpeedDurationMs(0, 0, 1, 1, 1920, 1080, false)).toBe(95);
    expect(computeConstantSpeedDurationMs(0, 0, 1, 1, 1920, 1080, true)).toBe(160);
  });
});

describe("extractWaypointsFromActionLine", () => {
  test("extracts drag and batch waypoints without artificial breathing holds", () => {
    const dragWps = extractWaypointsFromActionLine("drag 200 200 700 400", DISPLAY_W, DISPLAY_H, false);
    expect(dragWps).toHaveLength(2);
    expect(dragWps[0]).toMatchObject({ isDragStart: true, isDragMove: false, pulse: false, holdBeforeMs: 0 });
    expect(dragWps[1]).toMatchObject({ isDragStart: false, isDragMove: true, pulse: true, holdBeforeMs: 0 });

    const batchWps = extractWaypointsFromActionLine(
      "batch(2): click 100 100; click 500 500",
      DISPLAY_W,
      DISPLAY_H,
      false
    );
    expect(batchWps).toHaveLength(2);
    expect(batchWps[0].holdBeforeMs).toBe(0);
    expect(batchWps[1].holdBeforeMs).toBe(0);
  });
});

describe("AgentCursorController trail segments", () => {
  test("produces zero MotionSegments for click, hover, scroll, and point_at moves", () => {
    const ctrl = new AgentCursorController();
    const actions = [
      "click 100 100",
      "click 800 300",
      "hover 1400 700",
      "scroll 400 900 -120",
      "point_at 1200 200 Target",
    ];

    let now = 0;
    for (let i = 0; i < actions.length; i++) {
      ctrl.schedule(
        { type: actions[i].startsWith("point_at") ? "point_at" : "executing", turn: i + 1, action_line: actions[i] },
        { now, logicalWidth: DISPLAY_W, logicalHeight: DISPLAY_H }
      );
      ctrl.step(now, stepOpts());
      expect(ctrl.segments).toHaveLength(0);

      now += 300;
      ctrl.step(now, stepOpts());
      expect(ctrl.segments).toHaveLength(0);

      now += 1000;
      ctrl.step(now, stepOpts());
      expect(ctrl.segments).toHaveLength(0);
    }
  });

  test("produces exactly one drag MotionSegment with drag=true for a drag action and expires it after TTL", () => {
    const ctrl = new AgentCursorController();

    ctrl.schedule(
      { type: "executing", turn: 1, action_line: "click 100 100" },
      { now: 0, logicalWidth: DISPLAY_W, logicalHeight: DISPLAY_H }
    );
    const firstRings = ctrl.step(0, stepOpts());
    expect(firstRings).toHaveLength(1);
    expect(ctrl.segments).toHaveLength(0);

    ctrl.schedule(
      { type: "executing", turn: 2, action_line: "drag 300 200 900 200" },
      { now: 100, logicalWidth: DISPLAY_W, logicalHeight: DISPLAY_H }
    );
    ctrl.step(100, stepOpts());
    expect(ctrl.state.inFlight).toBe(true);
    expect(ctrl.state.isDragging).toBe(false);
    expect(ctrl.segments).toHaveLength(0);

    ctrl.step(160, stepOpts());
    expect(ctrl.state.isDragging).toBe(true);
    expect(ctrl.segments).toHaveLength(1);
    expect(ctrl.segments[0].drag).toBe(true);
    expect(ctrl.segments[0].done).toBe(false);

    ctrl.step(235, stepOpts());
    expect(ctrl.segments[0].currentNx).toBeGreaterThan(ctrl.segments[0].fromNx);
    expect(ctrl.segments[0].currentNx).toBeLessThan(ctrl.segments[0].toNx);

    const endRings = ctrl.step(350, stepOpts());
    expect(endRings).toHaveLength(1);
    expect(endRings[0].variant).toBe("gemini");
    expect(ctrl.segments).toHaveLength(1);
    expect(ctrl.segments[0].done).toBe(true);
    expect(ctrl.segments[0].arrivedAt).toBe(350);

    ctrl.step(350 + DRAG_TRAIL_TTL_MS, stepOpts());
    expect(ctrl.segments).toHaveLength(0);
  });
});

describe("AgentCursorController logical scheduling", () => {
  test("clears risk and pulses once without re-flying when high_risk is approved and executing arrives", () => {
    const ctrl = new AgentCursorController();

    ctrl.schedule(
      { type: "executing", turn: 1, action_line: "click 100 100" },
      { now: 0, logicalWidth: DISPLAY_W, logicalHeight: DISPLAY_H }
    );
    ctrl.step(0, stepOpts());

    ctrl.schedule(
      { type: "high_risk", turn: 2, action_line: "click! 600 400", high_risk_action: "click! 600 400" },
      { isRisk: true, now: 100, logicalWidth: DISPLAY_W, logicalHeight: DISPLAY_H }
    );
    ctrl.step(100, stepOpts());
    expect(ctrl.state.inFlight).toBe(true);
    expect(ctrl.state.risk).toBe(true);

    const riskRings = ctrl.step(1500, stepOpts());
    expect(riskRings).toHaveLength(1);
    expect(riskRings[0].variant).toBe("risk");
    expect(ctrl.state.inFlight).toBe(false);
    expect(ctrl.state.nx).toBeCloseTo(600 / DISPLAY_W, 8);
    expect(ctrl.state.ny).toBeCloseTo(400 / DISPLAY_H, 8);

    ctrl.clearRisk(false);
    ctrl.schedule(
      { type: "executing", turn: 2, action_line: "click! 600 400" },
      { isRisk: false, now: 2000, logicalWidth: DISPLAY_W, logicalHeight: DISPLAY_H }
    );
    expect(ctrl.state.risk).toBe(false);
    expect(ctrl.state.inFlight).toBe(false);
    expect(ctrl.queueLength).toBe(0);

    const approvedRings = ctrl.step(2016, stepOpts());
    expect(approvedRings).toHaveLength(1);
    expect(approvedRings[0]).toEqual({
      nx: 600 / DISPLAY_W,
      ny: 400 / DISPLAY_H,
      variant: "gemini",
    });
    expect(ctrl.state.inFlight).toBe(false);
    expect(ctrl.state.nx).toBeCloseTo(600 / DISPLAY_W, 8);
    expect(ctrl.state.ny).toBeCloseTo(400 / DISPLAY_H, 8);

    ctrl.schedule(
      { type: "acting", turn: 2, action_line: "click! 600 400" },
      { isRisk: false, now: 2050, logicalWidth: DISPLAY_W, logicalHeight: DISPLAY_H }
    );
    expect(ctrl.step(2066, stepOpts())).toHaveLength(0);
  });

  test("retargets smoothly from live interpolated position without replaying stale queued waypoints", () => {
    const ctrl = new AgentCursorController();

    ctrl.schedule(
      { type: "executing", turn: 1, action_line: "click 100 100" },
      { now: 0, logicalWidth: DISPLAY_W, logicalHeight: DISPLAY_H }
    );
    ctrl.step(0, stepOpts());

    ctrl.schedule(
      { type: "executing", turn: 2, action_line: "batch(2): click 1000 100; click 1000 900" },
      { now: 100, logicalWidth: DISPLAY_W, logicalHeight: DISPLAY_H }
    );
    ctrl.step(100, stepOpts());
    expect(ctrl.state.inFlight).toBe(true);
    expect(ctrl.queueLength).toBe(1);

    ctrl.step(147.5, stepOpts());
    const liveNx = ctrl.state.nx;
    const liveNy = ctrl.state.ny;
    expect(liveNx).toBeCloseTo(550 / DISPLAY_W, 6);
    expect(liveNy).toBeCloseTo(100 / DISPLAY_H, 6);

    ctrl.schedule(
      { type: "executing", turn: 3, action_line: "click 200 800" },
      { now: 147.5, logicalWidth: DISPLAY_W, logicalHeight: DISPLAY_H }
    );
    expect(ctrl.queueLength).toBe(1);
    expect(ctrl.state.nx).toBeCloseTo(liveNx, 8);
    expect(ctrl.state.ny).toBeCloseTo(liveNy, 8);

    ctrl.step(147.5, stepOpts());
    expect(ctrl.state.inFlight).toBe(true);
    expect(ctrl.state.fromNx).toBeCloseTo(liveNx, 8);
    expect(ctrl.state.fromNy).toBeCloseTo(liveNy, 8);
    expect(ctrl.state.toNx).toBeCloseTo(200 / DISPLAY_W, 8);
    expect(ctrl.state.toNy).toBeCloseTo(800 / DISPLAY_H, 8);

    const arrivalRings = ctrl.step(300, stepOpts());
    expect(arrivalRings).toHaveLength(1);
    expect(arrivalRings[0].nx).toBeCloseTo(200 / DISPLAY_W, 8);
    expect(arrivalRings[0].ny).toBeCloseTo(800 / DISPLAY_H, 8);
    expect(ctrl.state.inFlight).toBe(false);
    expect(ctrl.queueLength).toBe(0);
    expect(ctrl.segments).toHaveLength(0);
  });

  test("lets an active drag finish cleanly before gliding to a newly scheduled turn", () => {
    const ctrl = new AgentCursorController();

    ctrl.schedule(
      { type: "executing", turn: 1, action_line: "drag 200 200 800 200" },
      { now: 0, logicalWidth: DISPLAY_W, logicalHeight: DISPLAY_H }
    );
    ctrl.step(0, stepOpts());
    expect(ctrl.state.isDragging).toBe(true);
    expect(ctrl.segments).toHaveLength(1);

    ctrl.step(75, stepOpts());
    expect(ctrl.state.inFlight).toBe(true);
    expect(ctrl.state.isDragging).toBe(true);

    ctrl.schedule(
      { type: "executing", turn: 2, action_line: "click 400 700" },
      { now: 75, logicalWidth: DISPLAY_W, logicalHeight: DISPLAY_H }
    );
    expect(ctrl.state.isDragging).toBe(true);
    expect(ctrl.state.inFlight).toBe(true);
    expect(ctrl.queueLength).toBe(1);

    const dragFinishRings = ctrl.step(160, stepOpts());
    expect(dragFinishRings).toHaveLength(1);
    expect(dragFinishRings[0].nx).toBeCloseTo(800 / DISPLAY_W, 8);
    expect(ctrl.segments[0].done).toBe(true);
    expect(ctrl.state.inFlight).toBe(true);
    expect(ctrl.state.isDragging).toBe(false);
    expect(ctrl.state.toNx).toBeCloseTo(400 / DISPLAY_W, 8);
    expect(ctrl.state.toNy).toBeCloseTo(700 / DISPLAY_H, 8);

    const clickRings = ctrl.step(300, stepOpts());
    expect(clickRings).toHaveLength(1);
    expect(clickRings[0].nx).toBeCloseTo(400 / DISPLAY_W, 8);
    expect(clickRings[0].ny).toBeCloseTo(700 / DISPLAY_H, 8);
    expect(ctrl.state.inFlight).toBe(false);
  });

  test("scheduleLiveAction pulses on repeated same-spot clicks and completes 100ms-paced batch steps cleanly", () => {
    const ctrl = new AgentCursorController();

    ctrl.scheduleLiveAction(
      { type: "agent_cursor", action_line: "click 173 1026", cursor_x: 173, cursor_y: 1026, has_cursor: true },
      { now: 0, logicalWidth: DISPLAY_W, logicalHeight: DISPLAY_H }
    );
    const first = ctrl.step(0, stepOpts());
    expect(first).toHaveLength(1);

    ctrl.scheduleLiveAction(
      { type: "agent_cursor", action_line: "click 173 1026", cursor_x: 173, cursor_y: 1026, has_cursor: true },
      { now: 120, logicalWidth: DISPLAY_W, logicalHeight: DISPLAY_H }
    );
    const repeat = ctrl.step(120, stepOpts());
    expect(repeat).toHaveLength(1);
    expect(ctrl.state.inFlight).toBe(false);

    const targets = [
      [630, 635],
      [1200, 300],
      [60, 1021],
    ];
    let now = 240;
    for (const [x, y] of targets) {
      ctrl.scheduleLiveAction(
        { type: "agent_cursor", action_line: `click ${x} ${y}`, cursor_x: x, cursor_y: y, has_cursor: true },
        { now, logicalWidth: DISPLAY_W, logicalHeight: DISPLAY_H }
      );
      ctrl.step(now, stepOpts());
      const landed = ctrl.step(now + 100, stepOpts());
      expect(landed).toHaveLength(1);
      expect(landed[0].nx).toBeCloseTo(x / DISPLAY_W, 8);
      expect(landed[0].ny).toBeCloseTo(y / DISPLAY_H, 8);
      expect(ctrl.state.inFlight).toBe(false);
      now += 110;
    }
  });
});
