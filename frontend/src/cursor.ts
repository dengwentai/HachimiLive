export const DRAG_TRAIL_TTL_MS = 1450;
export const CURSOR_IDLE_HOLD_MS = 4500;
export const CURSOR_FADE_OUT_MS = 480;

const REF_WIDTH_PX = 1920;
const DEFAULT_REF_HEIGHT_PX = 1080;
const SAME_SPOT_REF_PX = 1;
const TINY_MOVE_REF_PX = 8;
const TINY_MOVE_DURATION_MS = 35;
const NORMAL_SPEED_REF_PX_PER_SEC = 5500;
const NORMAL_MIN_DURATION_MS = 45;
const NORMAL_MAX_DURATION_MS = 95;
const DRAG_SPEED_REF_PX_PER_SEC = 4000;
const DRAG_MIN_DURATION_MS = 100;
const DRAG_MAX_DURATION_MS = 160;
const MIN_DRAG_SEGMENT_DIST = 0.004;
const MAX_MOTION_SEGMENTS = 10;
const WAYPOINT_HOLD_MS = 0;

export interface CursorWaypoint {
  nx: number;
  ny: number;
  pulse: boolean;
  risk: boolean;
  isDragMove: boolean;
  isDragStart: boolean;
  holdBeforeMs: number;
}

export interface MotionSegment {
  fromNx: number;
  fromNy: number;
  toNx: number;
  toNy: number;
  currentNx: number;
  currentNy: number;
  drag: true;
  done: boolean;
  arrivedAt: number;
  ttlMs: number;
}

export interface CursorScheduleEvent {
  type?: string;
  turn?: number;
  action_line?: string;
  high_risk_action?: string;
  has_cursor?: boolean;
  cursor_x?: number;
  cursor_y?: number;
}

export interface CursorScheduleOptions {
  isRisk?: boolean;
  now: number;
  logicalWidth: number;
  logicalHeight: number;
}

export interface CursorStepOptions {
  humanControl: boolean;
  computerUseActive: boolean;
  logicalWidth: number;
  logicalHeight: number;
}

export interface CursorRingTrigger {
  nx: number;
  ny: number;
  variant: "gemini" | "risk";
}

export interface AgentCursorState {
  visible: boolean;
  hasPositioned: boolean;
  nx: number;
  ny: number;
  fromNx: number;
  fromNy: number;
  toNx: number;
  toNy: number;
  inFlight: boolean;
  flightStartAt: number;
  flightDurationMs: number;
  pulseOnArrive: boolean;
  isDragging: boolean;
  risk: boolean;
  pressedAt: number;
  bornAt: number;
  lastActiveAt: number;
  activeSegment: MotionSegment | null;
}

export function normalizeCoord(
  x: number,
  y: number,
  logicalWidth: number,
  logicalHeight: number
): { nx: number; ny: number } {
  return {
    nx: Math.min(Math.max(x / Math.max(logicalWidth, 1), 0), 1),
    ny: Math.min(Math.max(y / Math.max(logicalHeight, 1), 0), 1),
  };
}

export function smoothConstantSpeed(t: number, ramp = 0.12): number {
  const u = Math.min(1, Math.max(0, t));
  const r = Math.min(0.5, Math.max(0, ramp));
  if (r === 0) return u;
  const v = 1 / (1 - r);
  if (u < r) {
    return (v / (2 * r)) * u * u;
  }
  if (u <= 1 - r) {
    return (v * r) / 2 + v * (u - r);
  }
  const rem = 1 - u;
  return 1 - (v / (2 * r)) * rem * rem;
}

export function computeConstantSpeedDurationMs(
  fromNx: number,
  fromNy: number,
  toNx: number,
  toNy: number,
  logicalWidth: number,
  logicalHeight: number,
  isDragMove: boolean
): number {
  const refH =
    logicalHeight > 0 && logicalWidth > 0
      ? REF_WIDTH_PX * (logicalHeight / logicalWidth)
      : DEFAULT_REF_HEIGHT_PX;
  const distRefPx = Math.hypot((toNx - fromNx) * REF_WIDTH_PX, (toNy - fromNy) * refH);
  if (!isDragMove && distRefPx < SAME_SPOT_REF_PX) {
    return 0;
  }
  if (distRefPx < TINY_MOVE_REF_PX) {
    return TINY_MOVE_DURATION_MS;
  }
  if (isDragMove) {
    const ms = (distRefPx / DRAG_SPEED_REF_PX_PER_SEC) * 1000;
    return Math.round(Math.min(DRAG_MAX_DURATION_MS, Math.max(DRAG_MIN_DURATION_MS, ms)));
  }
  const ms = (distRefPx / NORMAL_SPEED_REF_PX_PER_SEC) * 1000;
  return Math.round(Math.min(NORMAL_MAX_DURATION_MS, Math.max(NORMAL_MIN_DURATION_MS, ms)));
}

export function extractWaypointsFromActionLine(
  rawLine: string,
  logicalWidth: number,
  logicalHeight: number,
  defaultRisk = false
): CursorWaypoint[] {
  let body = rawLine.trim();
  if (!body) return [];
  const batchMatch = body.match(/^batch\(\d+\):\s*(.+)$/);
  if (batchMatch) {
    body = batchMatch[1];
  }

  const out: CursorWaypoint[] = [];
  const segments = body
    .split(/\s*;\s*/)
    .map((s) => s.trim())
    .filter(Boolean);

  const nextHoldMs = (): number => {
    const prev = out[out.length - 1];
    return prev && !prev.isDragStart ? WAYPOINT_HOLD_MS : 0;
  };

  for (const seg of segments) {
    const parts = seg.split(/\s+/);
    const verb = parts[0];
    switch (verb) {
      case "click":
      case "click!":
      case "dbl":
      case "rclick": {
        if (parts.length >= 3) {
          const x = Number.parseFloat(parts[1]);
          const y = Number.parseFloat(parts[2]);
          if (Number.isFinite(x) && Number.isFinite(y)) {
            const { nx, ny } = normalizeCoord(x, y, logicalWidth, logicalHeight);
            out.push({
              nx,
              ny,
              pulse: true,
              risk: defaultRisk || verb === "click!",
              isDragMove: false,
              isDragStart: false,
              holdBeforeMs: nextHoldMs(),
            });
          }
        }
        break;
      }
      case "hover":
      case "point_at": {
        if (parts.length >= 3) {
          const x = Number.parseFloat(parts[1]);
          const y = Number.parseFloat(parts[2]);
          if (Number.isFinite(x) && Number.isFinite(y)) {
            const { nx, ny } = normalizeCoord(x, y, logicalWidth, logicalHeight);
            out.push({
              nx,
              ny,
              pulse: false,
              risk: defaultRisk,
              isDragMove: false,
              isDragStart: false,
              holdBeforeMs: nextHoldMs(),
            });
          }
        }
        break;
      }
      case "scroll":
      case "hscroll": {
        if (parts.length >= 3) {
          const x = Number.parseFloat(parts[1]);
          const y = Number.parseFloat(parts[2]);
          if (Number.isFinite(x) && Number.isFinite(y)) {
            const { nx, ny } = normalizeCoord(x, y, logicalWidth, logicalHeight);
            out.push({
              nx,
              ny,
              pulse: false,
              risk: false,
              isDragMove: false,
              isDragStart: false,
              holdBeforeMs: nextHoldMs(),
            });
          }
        }
        break;
      }
      case "drag": {
        if (parts.length >= 5) {
          const x1 = Number.parseFloat(parts[1]);
          const y1 = Number.parseFloat(parts[2]);
          const x2 = Number.parseFloat(parts[3]);
          const y2 = Number.parseFloat(parts[4]);
          if (
            Number.isFinite(x1) &&
            Number.isFinite(y1) &&
            Number.isFinite(x2) &&
            Number.isFinite(y2)
          ) {
            const p1 = normalizeCoord(x1, y1, logicalWidth, logicalHeight);
            const p2 = normalizeCoord(x2, y2, logicalWidth, logicalHeight);
            out.push({
              nx: p1.nx,
              ny: p1.ny,
              pulse: false,
              risk: defaultRisk,
              isDragMove: false,
              isDragStart: true,
              holdBeforeMs: nextHoldMs(),
            });
            out.push({
              nx: p2.nx,
              ny: p2.ny,
              pulse: true,
              risk: defaultRisk,
              isDragMove: true,
              isDragStart: false,
              holdBeforeMs: WAYPOINT_HOLD_MS,
            });
          }
        }
        break;
      }
      default:
        break;
    }
  }
  return out;
}

export class AgentCursorController {
  readonly state: AgentCursorState = {
    visible: false,
    hasPositioned: false,
    nx: 0.5,
    ny: 0.5,
    fromNx: 0.5,
    fromNy: 0.5,
    toNx: 0.5,
    toNy: 0.5,
    inFlight: false,
    flightStartAt: 0,
    flightDurationMs: NORMAL_MIN_DURATION_MS,
    pulseOnArrive: false,
    isDragging: false,
    risk: false,
    pressedAt: -1000,
    bornAt: 0,
    lastActiveAt: 0,
    activeSegment: null,
  };

  readonly segments: MotionSegment[] = [];
  private readonly queue: CursorWaypoint[] = [];
  private readonly pendingRings: CursorRingTrigger[] = [];
  private lastScheduledKey = "";
  private lastScheduledWasRisk = false;

  get queueLength(): number {
    return this.queue.length;
  }

  resetDedup(): void {
    this.lastScheduledKey = "";
    this.lastScheduledWasRisk = false;
  }

  clearRisk(cancelPending = false): void {
    this.state.risk = false;
    for (const wp of this.queue) {
      wp.risk = false;
    }
    if (cancelPending) {
      this.lastScheduledKey = "";
      this.lastScheduledWasRisk = false;
      this.queue.length = 0;
      if (this.state.inFlight && !this.state.isDragging) {
        this.state.inFlight = false;
        this.state.pulseOnArrive = false;
        this.state.activeSegment = null;
      }
    }
  }

  stop(): void {
    this.queue.length = 0;
    this.pendingRings.length = 0;
    this.state.inFlight = false;
    this.state.isDragging = false;
    this.state.pulseOnArrive = false;
    this.state.activeSegment = null;
    this.state.risk = false;
  }

  scheduleLiveAction(ev: CursorScheduleEvent, opts: CursorScheduleOptions): void {
    this.lastScheduledKey = "";
    this.lastScheduledWasRisk = false;
    this.state.risk = false;

    const rawLine = (ev.action_line || "").trim();
    if (rawLine) {
      const waypoints = extractWaypointsFromActionLine(
        rawLine,
        opts.logicalWidth,
        opts.logicalHeight,
        false
      );
      if (waypoints.length > 0) {
        this.replaceBacklogWith(waypoints, opts.now);
        return;
      }
    }

    if (ev.has_cursor && ev.cursor_x !== undefined && ev.cursor_y !== undefined) {
      const { nx, ny } = normalizeCoord(
        ev.cursor_x,
        ev.cursor_y,
        opts.logicalWidth,
        opts.logicalHeight
      );
      this.replaceBacklogWith(
        [
          {
            nx,
            ny,
            pulse: true,
            risk: false,
            isDragMove: false,
            isDragStart: false,
            holdBeforeMs: 0,
          },
        ],
        opts.now
      );
    }
  }

  schedule(ev: CursorScheduleEvent, opts: CursorScheduleOptions): void {
    const isRisk = Boolean(opts.isRisk);
    const rawLine = (ev.action_line || ev.high_risk_action || "").trim();
    const turn = ev.turn || 0;

    if (rawLine) {
      const dedupKey = `${turn}:${rawLine}`;
      if (dedupKey === this.lastScheduledKey) {
        if (this.lastScheduledWasRisk && !isRisk) {
          this.approveCurrentRisk(opts.now);
        }
        return;
      }
      this.lastScheduledKey = dedupKey;
      this.lastScheduledWasRisk = isRisk;

      const waypoints = extractWaypointsFromActionLine(
        rawLine,
        opts.logicalWidth,
        opts.logicalHeight,
        isRisk
      );
      if (waypoints.length > 0) {
        this.replaceBacklogWith(waypoints, opts.now);
        return;
      }
      if (
        rawLine.startsWith("zoom ") ||
        rawLine.startsWith("wait") ||
        rawLine.startsWith("open ") ||
        rawLine.startsWith("key ") ||
        rawLine.startsWith("type ")
      ) {
        return;
      }
    }

    if (ev.has_cursor && ev.cursor_x !== undefined && ev.cursor_y !== undefined) {
      const fallbackKey = `${turn}:pt:${ev.cursor_x},${ev.cursor_y}`;
      if (fallbackKey === this.lastScheduledKey) {
        if (this.lastScheduledWasRisk && !isRisk) {
          this.approveCurrentRisk(opts.now);
        }
        return;
      }
      this.lastScheduledKey = fallbackKey;
      this.lastScheduledWasRisk = isRisk;

      const { nx, ny } = normalizeCoord(
        ev.cursor_x,
        ev.cursor_y,
        opts.logicalWidth,
        opts.logicalHeight
      );
      this.replaceBacklogWith(
        [
          {
            nx,
            ny,
            pulse: (ev.type || "").toLowerCase() !== "point_at",
            risk: isRisk,
            isDragMove: false,
            isDragStart: false,
            holdBeforeMs: 0,
          },
        ],
        opts.now
      );
    }
  }

  step(now: number, opts: CursorStepOptions): CursorRingTrigger[] {
    if (opts.humanControl) {
      this.state.inFlight = false;
      this.state.isDragging = false;
      this.state.pulseOnArrive = false;
      this.state.activeSegment = null;
      this.queue.length = 0;
      this.segments.length = 0;
      this.pendingRings.length = 0;
      return [];
    }

    const rings: CursorRingTrigger[] =
      this.pendingRings.length > 0 ? this.pendingRings.splice(0) : [];

    if (opts.computerUseActive && this.state.visible) {
      this.state.lastActiveAt = now;
    }

    if (!this.state.inFlight && this.queue.length > 0) {
      this.beginNextFlight(now, opts.logicalWidth, opts.logicalHeight, rings);
    }

    if (this.state.inFlight && now >= this.state.flightStartAt) {
      const rawT = Math.min(
        1,
        Math.max(0, (now - this.state.flightStartAt) / Math.max(1, this.state.flightDurationMs))
      );
      const eased = smoothConstantSpeed(rawT);

      const nx = this.state.fromNx + (this.state.toNx - this.state.fromNx) * eased;
      const ny = this.state.fromNy + (this.state.toNy - this.state.fromNy) * eased;

      this.state.nx = nx;
      this.state.ny = ny;
      this.state.lastActiveAt = now;

      if (this.state.activeSegment) {
        this.state.activeSegment.currentNx = nx;
        this.state.activeSegment.currentNy = ny;
      }

      if (rawT >= 1) {
        this.state.inFlight = false;
        this.state.nx = this.state.toNx;
        this.state.ny = this.state.toNy;
        if (this.state.activeSegment) {
          this.state.activeSegment.currentNx = this.state.toNx;
          this.state.activeSegment.currentNy = this.state.toNy;
          this.state.activeSegment.done = true;
          this.state.activeSegment.arrivedAt = now;
          this.state.activeSegment = null;
        }
        if (this.state.pulseOnArrive) {
          this.state.pressedAt = now;
          rings.push({
            nx: this.state.nx,
            ny: this.state.ny,
            variant: this.state.risk ? "risk" : "gemini",
          });
        }
        this.state.isDragging = false;
        if (this.queue.length > 0) {
          this.beginNextFlight(now, opts.logicalWidth, opts.logicalHeight, rings);
        }
      }
    }

    for (let i = this.segments.length - 1; i >= 0; i--) {
      const seg = this.segments[i];
      if (seg.done && now - seg.arrivedAt >= seg.ttlMs) {
        this.segments.splice(i, 1);
      }
    }

    if (
      this.state.visible &&
      !opts.computerUseActive &&
      !this.state.inFlight &&
      this.queue.length === 0 &&
      now - this.state.lastActiveAt >= CURSOR_IDLE_HOLD_MS + CURSOR_FADE_OUT_MS
    ) {
      this.state.visible = false;
      this.state.hasPositioned = false;
    }

    return rings;
  }

  private wake(now: number): void {
    if (!this.state.visible) {
      this.state.visible = true;
      this.state.bornAt = now;
    }
    this.state.lastActiveAt = now;
  }

  private approveCurrentRisk(now: number): void {
    this.lastScheduledWasRisk = false;
    this.state.risk = false;
    for (const wp of this.queue) {
      wp.risk = false;
    }
    if (this.state.hasPositioned && !this.state.inFlight && this.queue.length === 0) {
      this.state.pressedAt = now;
      this.state.lastActiveAt = now;
      this.pendingRings.push({
        nx: this.state.nx,
        ny: this.state.ny,
        variant: "gemini",
      });
    }
  }

  private replaceBacklogWith(waypoints: CursorWaypoint[], now: number): void {
    this.wake(now);
    this.queue.length = 0;

    if (this.state.inFlight && !this.state.isDragging) {
      if (now > this.state.flightStartAt) {
        const rawT = Math.min(
          1,
          Math.max(0, (now - this.state.flightStartAt) / Math.max(1, this.state.flightDurationMs))
        );
        const eased = smoothConstantSpeed(rawT);
        this.state.nx = this.state.fromNx + (this.state.toNx - this.state.fromNx) * eased;
        this.state.ny = this.state.fromNy + (this.state.toNy - this.state.fromNy) * eased;
      }
      this.state.inFlight = false;
      this.state.pulseOnArrive = false;
      this.state.activeSegment = null;
    }

    for (const wp of waypoints) {
      this.queue.push(wp);
    }
  }

  private beginNextFlight(
    now: number,
    logicalWidth: number,
    logicalHeight: number,
    rings: CursorRingTrigger[]
  ): void {
    const next = this.queue.shift();
    if (!next) return;

    if (!this.state.hasPositioned) {
      this.state.hasPositioned = true;
      this.state.visible = true;
      this.state.bornAt = now;
      this.state.nx = next.nx;
      this.state.ny = next.ny;
      this.state.fromNx = next.nx;
      this.state.fromNy = next.ny;
      this.state.toNx = next.nx;
      this.state.toNy = next.ny;
      this.state.risk = next.risk;
      this.state.lastActiveAt = now;
      this.state.isDragging = false;
      this.state.inFlight = false;
      this.state.activeSegment = null;
      if (next.pulse) {
        this.state.pressedAt = now;
        rings.push({
          nx: next.nx,
          ny: next.ny,
          variant: next.risk ? "risk" : "gemini",
        });
      } else if (next.isDragStart) {
        this.state.pressedAt = now;
      }
      if (this.queue.length > 0) {
        this.beginNextFlight(now, logicalWidth, logicalHeight, rings);
      }
      return;
    }

    const sx = this.state.nx;
    const sy = this.state.ny;
    const dist = Math.hypot(next.nx - sx, next.ny - sy);
    const durationMs = computeConstantSpeedDurationMs(
      sx,
      sy,
      next.nx,
      next.ny,
      logicalWidth,
      logicalHeight,
      next.isDragMove
    );

    if (durationMs === 0 && next.holdBeforeMs === 0 && !next.isDragMove) {
      this.state.nx = next.nx;
      this.state.ny = next.ny;
      this.state.fromNx = next.nx;
      this.state.fromNy = next.ny;
      this.state.toNx = next.nx;
      this.state.toNy = next.ny;
      this.state.risk = next.risk;
      this.state.lastActiveAt = now;
      this.state.isDragging = false;
      this.state.inFlight = false;
      this.state.activeSegment = null;
      if (next.pulse) {
        this.state.pressedAt = now;
        rings.push({
          nx: next.nx,
          ny: next.ny,
          variant: next.risk ? "risk" : "gemini",
        });
      } else if (next.isDragStart) {
        this.state.pressedAt = now;
      }
      if (this.queue.length > 0) {
        this.beginNextFlight(now, logicalWidth, logicalHeight, rings);
      }
      return;
    }

    this.state.fromNx = sx;
    this.state.fromNy = sy;
    this.state.toNx = next.nx;
    this.state.toNy = next.ny;
    this.state.risk = next.risk;
    this.state.pulseOnArrive = next.pulse;
    this.state.isDragging = next.isDragMove;
    this.state.lastActiveAt = now;
    this.state.flightDurationMs = durationMs;
    this.state.flightStartAt = now + next.holdBeforeMs;
    this.state.inFlight = true;

    if (next.isDragMove) {
      this.state.pressedAt = now;
    }

    if (next.isDragMove && dist >= MIN_DRAG_SEGMENT_DIST) {
      const seg: MotionSegment = {
        fromNx: sx,
        fromNy: sy,
        toNx: next.nx,
        toNy: next.ny,
        currentNx: sx,
        currentNy: sy,
        drag: true,
        done: false,
        arrivedAt: 0,
        ttlMs: DRAG_TRAIL_TTL_MS,
      };
      this.segments.push(seg);
      if (this.segments.length > MAX_MOTION_SEGMENTS) {
        this.segments.splice(0, this.segments.length - MAX_MOTION_SEGMENTS);
      }
      this.state.activeSegment = seg;
    } else {
      this.state.activeSegment = null;
    }
  }
}
