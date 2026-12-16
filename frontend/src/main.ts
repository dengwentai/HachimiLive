interface MyGoRuntime {
  call<T = unknown>(method: string, ...args: unknown[]): Promise<T>;
  on<T = unknown>(event: string, listener: (payload: T) => void): () => void;
}

declare global {
  interface Window {
    mygo?: MyGoRuntime;
  }
}

type LiveMode = "silent" | "voice";
type InputMode = "voice" | "text";

interface DisplaySnapshot {
  display_id: number;
  width: number;
  height: number;
  virtual: boolean;
  ax_trusted?: boolean;
  screen_capture_granted?: boolean;
}

interface PermissionSnapshot {
  screen_capture_granted: boolean;
  ax_trusted: boolean;
}

interface VddSnapshot {
  supported: boolean;
  installed: boolean;
  active: boolean;
  installing: boolean;
  last_error?: string;
}

interface StatusSnapshot {
  state?: string;
  platform?: string;
  human_control?: boolean;
  driver_ready?: boolean;
  display?: DisplaySnapshot;
  permissions?: PermissionSnapshot;
  ax_trusted?: boolean;
  screen_capture_granted?: boolean;
  model?: string;
  live_connected?: boolean;
  live_mode?: LiveMode;
  frame_epoch?: number;
  has_active_task?: boolean;
  active_task?: string;
  trace_dir?: string;
  vdd?: VddSnapshot;
  error?: string;
}

interface HumanInputEvent {
  kind: "click" | "drag" | "mouse_move" | "scroll" | "key_down" | "text";
  x?: number;
  y?: number;
  x2?: number;
  y2?: number;
  button?: "left" | "right" | "middle";
  click_count?: number;
  dy?: number;
  dx?: number;
  key?: string;
  text?: string;
}

interface OrchestratorEvent {
  type?: string;
  state?: string;
  model?: string;
  live_connected?: boolean;
  live_mode?: LiveMode;
  frame_epoch?: number;
  turn?: number;
  action_line?: string;
  note?: string;
  frame_status?: string;
  cursor_x?: number;
  cursor_y?: number;
  has_cursor?: boolean;
  high_risk_action?: string;
  high_risk_reason?: string;
  message?: string;
  transcript_role?: string;
  audio_pcm24k_b64?: string;
  latency_ms?: number;
  has_active_task?: boolean;
  active_task?: string;
}

interface ClickRing {
  nx: number;
  ny: number;
  bornAt: number;
  variant: "gemini" | "human" | "risk";
}

interface CursorWaypoint {
  nx: number;
  ny: number;
  pulse: boolean;
  risk: boolean;
  isDragMove: boolean;
  isDragStart: boolean;
  holdBeforeMs: number;
}

interface MotionSegment {
  fromNx: number;
  fromNy: number;
  toNx: number;
  toNy: number;
  currentNx: number;
  currentNy: number;
  drag: boolean;
  done: boolean;
  arrivedAt: number;
  ttlMs: number;
}

interface PointAtCallout {
  nx: number;
  ny: number;
  label: string;
  bornAt: number;
  ttlMs: number;
}

interface ViewportPressState {
  pointerId: number;
  startClientX: number;
  startClientY: number;
  startDisplay: { x: number; y: number };
  startNx: number;
  startNy: number;
  currNx: number;
  currNy: number;
  button: "left" | "right" | "middle";
  clickCount: number;
  moved: boolean;
}

interface HighRiskState {
  active: boolean;
  submitted: boolean;
  startedAt: number;
  durationMs: number;
  action: string;
  reason: string;
}

type ActiveCardState =
  | {
      kind: "message";
      tag: "YOU" | "AI" | "ASK" | "DONE" | "STOPPED" | "ERROR";
      variant: "neutral" | "done" | "ask" | "err";
      text: string;
      streamingRole?: "user" | "agent";
      updatedAt: number;
    }
  | {
      kind: "turn";
      turn: number;
      summary: string;
      thought: string;
      actions: string[];
      rawKeys: Set<string>;
      frameStatus: string;
      latencyMs: number;
      expanded: boolean;
    };

type WorkletMessage =
  | { type: "level"; rms: number }
  | { type: "chunk"; pcm: ArrayBuffer; rms: number };

const HIGH_RISK_DURATION_MS = 2500;
const RING_TTL_MS = 440;
const MOVE_TRAIL_TTL_MS = 680;
const DRAG_TRAIL_TTL_MS = 1450;
const CURSOR_IDLE_HOLD_MS = 4500;
const CURSOR_FADE_OUT_MS = 480;
const POINT_AT_TTL_MS = 3400;
const MOVE_THROTTLE_MS = 90;
const WHEEL_THROTTLE_MS = 80;
const DRAG_THRESHOLD_PX = 6;
const VAD_ONSET_RMS = 0.022;
const VAD_SUSTAIN_RMS = 0.014;
const VAD_SILENCE_MS = 900;
const VAD_SPEAKING_HOLD_MS = 260;
const MAX_INFLIGHT_AUDIO_CHUNKS = 8;
const VDD_DISMISS_KEY = "hachimi:vdd_dismissed";

const MIC_ICON_SVG = `<svg viewBox="0 0 16 16" fill="none"><rect x="5.5" y="2" width="5" height="7.5" rx="2.5" stroke="currentColor" stroke-width="1.5"/><path d="M3.5 7.5a4.5 4.5 0 0 0 9 0M8 12v2.2" stroke="currentColor" stroke-width="1.5" stroke-linecap="round"/></svg>`;
const KEYBOARD_ICON_SVG = `<svg viewBox="0 0 16 16" fill="none"><rect x="1.5" y="3.5" width="13" height="9" rx="1.8" stroke="currentColor" stroke-width="1.4"/><path d="M4.5 6.5h1M7.5 6.5h1M10.5 6.5h1M4.5 9.5h7" stroke="currentColor" stroke-width="1.4" stroke-linecap="round"/></svg>`;
const SPEAKER_OFF_SVG = `<svg viewBox="0 0 16 16" fill="none"><path d="M2.5 6.2h2.6L8.6 3.5v9L5.1 9.8H2.5z" stroke="currentColor" stroke-width="1.45" stroke-linejoin="round"/><path d="M11.2 6.2l3 3.6M14.2 6.2l-3 3.6" stroke="currentColor" stroke-width="1.45" stroke-linecap="round"/></svg>`;
const SPEAKER_ON_SVG = `<svg viewBox="0 0 16 16" fill="none"><path d="M2.5 6.2h2.6L8.6 3.5v9L5.1 9.8H2.5z" stroke="currentColor" stroke-width="1.45" stroke-linejoin="round"/><path d="M11 5.6a3.4 3.4 0 0 1 0 4.8M12.9 3.9a5.8 5.8 0 0 1 0 8.2" stroke="currentColor" stroke-width="1.45" stroke-linecap="round"/></svg>`;

const PCM16K_WORKLET_SOURCE = `
class HachimiPcm16kProcessor extends AudioWorkletProcessor {
  constructor() {
    super();
    this.inRate = Math.max(1, Math.round(sampleRate));
    this.outRate = 16000;
    this.acc = 0;
    this.accUnits = 0;
    this.frameBuffer = new ArrayBuffer(3200);
    this.frameView = new DataView(this.frameBuffer);
    this.frameSamples = 0;
    this.frameSumSq = 0;
    this.subSamples = 0;
    this.subSumSq = 0;
  }

  process(inputs) {
    const input = inputs[0];
    if (!input || input.length === 0) return true;
    const channel = input[0];
    if (!channel || channel.length === 0) return true;

    const inRate = this.inRate;
    const outRate = this.outRate;
    for (let i = 0; i < channel.length; i++) {
      const sample = channel[i];
      let remaining = outRate;

      while (this.accUnits + remaining >= inRate) {
        const need = inRate - this.accUnits;
        const out = (this.acc + sample * need) / inRate;
        const clamped = out < -1 ? -1 : out > 1 ? 1 : out;
        const s16 = clamped < 0
          ? Math.max(-32768, Math.round(clamped * 32768))
          : Math.min(32767, Math.round(clamped * 32767));

        this.frameView.setInt16(this.frameSamples * 2, s16, true);
        this.frameSamples += 1;

        const sq = clamped * clamped;
        this.frameSumSq += sq;
        this.subSamples += 1;
        this.subSumSq += sq;

        if (this.subSamples >= 400 && this.frameSamples < 1600) {
          const subRms = Math.sqrt(this.subSumSq / this.subSamples);
          this.subSamples = 0;
          this.subSumSq = 0;
          this.port.postMessage({ type: "level", rms: subRms });
        }

        if (this.frameSamples >= 1600) {
          const rms = Math.sqrt(this.frameSumSq / 1600);
          const payload = this.frameBuffer;
          this.port.postMessage({ type: "chunk", pcm: payload, rms }, [payload]);
          this.frameBuffer = new ArrayBuffer(3200);
          this.frameView = new DataView(this.frameBuffer);
          this.frameSamples = 0;
          this.frameSumSq = 0;
          this.subSamples = 0;
          this.subSumSq = 0;
        }

        remaining -= need;
        this.acc = 0;
        this.accUnits = 0;
      }

      this.acc += sample * remaining;
      this.accUnits += remaining;
    }

    return true;
  }
}
registerProcessor("hachimi-pcm16k-processor", HachimiPcm16kProcessor);
`;

const SPECIAL_KEY_MAP: Record<string, string> = {
  Enter: "Return",
  Backspace: "Backspace",
  Delete: "Delete",
  Tab: "Tab",
  Escape: "Escape",
  ArrowUp: "Up",
  ArrowDown: "Down",
  ArrowLeft: "Left",
  ArrowRight: "Right",
  Home: "Home",
  End: "End",
  PageUp: "PageUp",
  PageDown: "PageDown",
};

const MODIFIER_ONLY_KEYS = new Set(["Meta", "Control", "Alt", "Shift", "CapsLock", "Process"]);

const CODE_PUNCTUATION_MAP: Record<string, string> = {
  BracketLeft: "[",
  BracketRight: "]",
  Equal: "=",
  Minus: "-",
  Slash: "/",
  Backslash: "\\",
  Semicolon: ";",
  Quote: "'",
  Comma: ",",
  Period: ".",
  Backquote: "`",
};

const el = {
  viewportFrame: document.getElementById("viewport-frame") as HTMLElement,
  viewportCanvas: document.getElementById("viewport-canvas") as HTMLCanvasElement,
  overlayCanvas: document.getElementById("overlay-canvas") as HTMLCanvasElement,
  viewportPlaceholder: document.getElementById("viewport-placeholder") as HTMLElement,
  placeholderWaiting: document.getElementById("placeholder-waiting") as HTMLElement,
  placeholderLabel: document.getElementById("placeholder-label") as HTMLElement,
  permissionCard: document.getElementById("permission-card") as HTMLElement,
  permScreenStatus: document.getElementById("perm-screen-status") as HTMLElement,
  permAxStatus: document.getElementById("perm-ax-status") as HTMLElement,
  permScreenBtn: document.getElementById("perm-screen-btn") as HTMLButtonElement,
  permAxBtn: document.getElementById("perm-ax-btn") as HTMLButtonElement,
  permNote: document.getElementById("perm-note") as HTMLElement,
  permRetryBtn: document.getElementById("perm-retry-btn") as HTMLButtonElement,
  vddPill: document.getElementById("vdd-pill") as HTMLElement,
  vddText: document.getElementById("vdd-text") as HTMLElement,
  vddInstallBtn: document.getElementById("vdd-install-btn") as HTMLButtonElement,
  vddCloseBtn: document.getElementById("vdd-close-btn") as HTMLButtonElement,
  errorPill: document.getElementById("error-pill") as HTMLElement,
  errorText: document.getElementById("error-text") as HTMLElement,
  errorCloseBtn: document.getElementById("error-close-btn") as HTMLButtonElement,
  toastPill: document.getElementById("toast-pill") as HTMLElement,
  highRiskCard: document.getElementById("high-risk-card") as HTMLElement,
  highRiskCountdown: document.getElementById("high-risk-countdown") as HTMLElement,
  highRiskAction: document.getElementById("high-risk-action") as HTMLElement,
  highRiskReason: document.getElementById("high-risk-reason") as HTMLElement,
  highRiskReject: document.getElementById("high-risk-reject") as HTMLButtonElement,
  highRiskApprove: document.getElementById("high-risk-approve") as HTMLButtonElement,
  activeCard: document.getElementById("active-card") as HTMLElement,
  activeHead: document.getElementById("active-head") as HTMLElement,
  activeTag: document.getElementById("active-tag") as HTMLElement,
  activeText: document.getElementById("active-text") as HTMLElement,
  activeMeta: document.getElementById("active-meta") as HTMLElement,
  activeChevron: document.getElementById("active-chevron") as HTMLElement,
  activeResumeBtn: document.getElementById("active-resume-btn") as HTMLButtonElement,
  activeDismissBtn: document.getElementById("active-dismiss-btn") as HTMLButtonElement,
  activeDetails: document.getElementById("active-details") as HTMLElement,
  inputModeBtn: document.getElementById("input-mode-btn") as HTMLButtonElement,
  inputModeIcon: document.getElementById("input-mode-icon") as HTMLElement,
  inputModeLabel: document.getElementById("input-mode-label") as HTMLElement,
  voiceStrip: document.getElementById("voice-strip") as HTMLButtonElement,
  voiceDot: document.getElementById("voice-dot") as HTMLElement,
  voiceEq: document.getElementById("voice-eq") as HTMLElement,
  voiceStatus: document.getElementById("voice-status") as HTMLElement,
  textForm: document.getElementById("text-form") as HTMLFormElement,
  textInput: document.getElementById("text-input") as HTMLInputElement,
  textSendBtn: document.getElementById("text-send-btn") as HTMLButtonElement,
  takeoverBtn: document.getElementById("takeover-btn") as HTMLButtonElement,
  aiSpeechBtn: document.getElementById("ai-speech-btn") as HTMLButtonElement,
  stopBtn: document.getElementById("stop-btn") as HTMLButtonElement,
};

const eqBarEls = Array.from(el.voiceEq.querySelectorAll<HTMLElement>(".eq-bar"));

let inputMode: InputMode = "voice";
let liveMode: LiveMode = "silent";
let controlState = "idle";
let humanControl = false;
let hasActiveTask = false;
let driverReady = false;
let screenGranted = true;
let axTrusted = true;
let displayVirtual = false;
let hostPlatform = "";
let vddState: VddSnapshot | null = null;
let vddDismissed = loadVddDismissed();
let logicalWidth = 1920;
let logicalHeight = 1080;
let currentFrameEpoch = 0;

let streamLive = false;
let streamLastSeq = 0;
let streamGeneration = 0;
let streamAbort: AbortController | null = null;

let micActive = false;
let micTransitioning = false;
let micNeedsGesture = false;
let micSessionGen = 0;
let micStream: MediaStream | null = null;
let micAudioCtx: AudioContext | null = null;
let micSourceNode: MediaStreamAudioSourceNode | null = null;
let micWorkletNode: AudioWorkletNode | null = null;
let micMuteGainNode: GainNode | null = null;
let micWorkletUrl: string | null = null;
let inFlightAudioChunks = 0;
let liveVoiceCaption = "";

let vadSpeaking = false;
let vadTurnHasSpeech = false;
let vadOnsetFrames = 0;
let vadLastSpeechAt = 0;
let vadWatchdogTimer: number | undefined;

let playbackCtx: AudioContext | null = null;
let nextPlayTime = 0;
const scheduledSources = new Set<AudioBufferSourceNode>();

let activeItem: ActiveCardState | null = null;
const pendingUserMessages: string[] = [];

const rings: ClickRing[] = [];
const cursorQueue: CursorWaypoint[] = [];
const motionSegments: MotionSegment[] = [];
let pointAtCallout: PointAtCallout | null = null;
let toastTimer: number | undefined;
let lastScheduledTrajectoryKey = "";

const agentCursor = {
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
  flightDurationMs: 220,
  pulseOnArrive: false,
  isDragging: false,
  risk: false,
  pressedAt: -1000,
  bornAt: 0,
  lastActiveAt: 0,
  activeSegment: null as MotionSegment | null,
};

const highRisk: HighRiskState = {
  active: false,
  submitted: false,
  startedAt: 0,
  durationMs: HIGH_RISK_DURATION_MS,
  action: "",
  reason: "",
};

const inputQueue: HumanInputEvent[] = [];
let inputQueueRunning = false;
let viewportPress: ViewportPressState | null = null;
let pendingMoveTimer: number | undefined;
let pendingMovePos: { x: number; y: number } | null = null;
let lastMoveSentAt = 0;
let pendingWheelTimer: number | undefined;
let pendingWheelDy = 0;
let pendingWheelDx = 0;
let pendingWheelPos: { x: number; y: number } | null = null;
let lastWheelSentAt = 0;
let lastDownAt = 0;
let lastDownX = 0;
let lastDownY = 0;
let lastDownButton: "left" | "right" | "middle" = "left";
let clickStreak = 0;
let commandComposing = false;
let commandCompositionEndedAt = 0;

function loadVddDismissed(): boolean {
  try {
    return window.localStorage.getItem(VDD_DISMISS_KEY) === "1";
  } catch {
    return false;
  }
}

function saveVddDismissed(): void {
  vddDismissed = true;
  try {
    window.localStorage.setItem(VDD_DISMISS_KEY, "1");
  } catch {
  }
}

function rpc<T = unknown>(method: string, ...args: unknown[]): Promise<T> {
  if (!window.mygo) {
    return Promise.reject(new Error("Runtime bridge unavailable"));
  }
  return window.mygo.call<T>(`HachimiService.${method}`, ...args);
}

function formatError(err: unknown): string {
  if (err instanceof Error && err.message) return err.message;
  if (typeof err === "string") return err;
  if (err && typeof err === "object") {
    const rec = err as Record<string, unknown>;
    if (typeof rec.message === "string" && rec.message) return rec.message;
    if (typeof rec.error === "string" && rec.error) return rec.error;
  }
  return String(err);
}

function encodeBase64(buffer: ArrayBuffer): string {
  const bytes = new Uint8Array(buffer);
  let binary = "";
  for (let i = 0; i < bytes.length; i++) {
    binary += String.fromCharCode(bytes[i]);
  }
  return btoa(binary);
}

function truncateText(text: string, maxLen: number): string {
  if (text.length <= maxLen) return text;
  return `${text.slice(0, maxLen - 1)}…`;
}

function showError(message: string): void {
  const clean = message.trim();
  if (!clean) {
    el.errorPill.hidden = true;
    el.errorText.textContent = "";
    return;
  }
  el.errorText.textContent = clean;
  el.errorPill.hidden = false;
}

function showToast(message: string, isError = false): void {
  const clean = message.trim();
  if (!clean) return;
  el.toastPill.textContent = clean;
  el.toastPill.classList.toggle("toast-pill--err", isError);
  el.toastPill.hidden = false;
  if (toastTimer !== undefined) {
    window.clearTimeout(toastTimer);
  }
  toastTimer = window.setTimeout(() => {
    el.toastPill.hidden = true;
  }, isError ? 3200 : 1800);
}

function isRiskState(state: string): boolean {
  const s = state.toLowerCase();
  return s === "awaiting_approval" || s.includes("approval") || s.includes("risk");
}

function canInjectDirectInput(): boolean {
  if (!driverReady || highRisk.active) return false;
  if (humanControl) return true;
  if (hasActiveTask) return false;
  const s = controlState.toLowerCase();
  return s !== "acting" && s !== "thinking" && s !== "executing" && !isRiskState(s);
}

function renderTakeoverSurface(): void {
  el.viewportFrame.classList.toggle("viewport-frame--takeover", humanControl);
}

function setEqVisualLevel(level: number): void {
  const weights = [0.55, 0.95, 0.72, 1.0, 0.48];
  for (let i = 0; i < eqBarEls.length; i++) {
    const scale = micActive ? Math.max(0.2, Math.min(1, 0.2 + level * weights[i])) : 0.22;
    eqBarEls[i].style.setProperty("--eq-scale", scale.toFixed(3));
  }
}

function renderCommandBar(): void {
  const isVoiceInput = inputMode === "voice";
  el.inputModeIcon.innerHTML = isVoiceInput ? MIC_ICON_SVG : KEYBOARD_ICON_SVG;
  el.inputModeLabel.textContent = isVoiceInput ? "Voice" : "Text";
  el.voiceStrip.hidden = !isVoiceInput;
  el.textForm.hidden = isVoiceInput;

  el.voiceDot.className = "voice-dot";
  const s = controlState.toLowerCase();
  const aiBusy = hasActiveTask || s === "thinking" || s === "acting" || scheduledSources.size > 0;

  if (micActive && vadSpeaking) {
    el.voiceDot.classList.add("voice-dot--speaking");
  } else if (aiBusy) {
    el.voiceDot.classList.add("voice-dot--busy");
  } else if (micActive) {
    el.voiceDot.classList.add("voice-dot--live");
  }

  el.voiceEq.classList.toggle("voice-eq--muted", !micActive);
  if (!micActive) {
    setEqVisualLevel(0);
  }

  let statusText = "Muted · Click to talk";
  let statusActive = false;
  if (micTransitioning) {
    statusText = "Starting microphone…";
  } else if (liveVoiceCaption) {
    statusText = liveVoiceCaption;
    statusActive = true;
  } else if (micActive && vadSpeaking) {
    statusText = "Listening…";
    statusActive = true;
  } else if (micActive && hasActiveTask) {
    statusText = s === "acting" ? "Acting · Speak to steer…" : "Thinking · Speak to steer…";
    statusActive = true;
  } else if (micActive) {
    statusText = "Listening…";
  } else if (micNeedsGesture) {
    statusText = "Click to enable microphone";
  } else if (hasActiveTask) {
    statusText = s === "acting" ? "Acting…" : "Thinking…";
  }
  el.voiceStatus.textContent = statusText;
  el.voiceStatus.classList.toggle("voice-status--active", statusActive);

  el.textInput.placeholder = hasActiveTask ? "Steer or interrupt…" : "Type an instruction…";
  el.textSendBtn.hidden = el.textInput.value.trim().length === 0;

  const speechOn = liveMode === "voice";
  el.aiSpeechBtn.innerHTML = speechOn ? SPEAKER_ON_SVG : SPEAKER_OFF_SVG;
  el.aiSpeechBtn.classList.toggle("icon-circle-btn--active", speechOn);
  el.aiSpeechBtn.setAttribute("aria-pressed", String(speechOn));
  el.aiSpeechBtn.title = speechOn ? "AI voice reply: On" : "AI voice reply: Off";

  el.takeoverBtn.classList.toggle("icon-circle-btn--takeover", humanControl);
  el.takeoverBtn.setAttribute("aria-pressed", String(humanControl));
  el.takeoverBtn.title = humanControl
    ? hasActiveTask
      ? "Resume AI control (Alt+C)"
      : "Release control (Alt+C)"
    : "Take control (Alt+C)";

  el.stopBtn.hidden = !hasActiveTask;
  renderTakeoverSurface();
}

function renderActiveCard(): void {
  if (humanControl) {
    el.activeCard.hidden = false;
    el.activeHead.classList.remove("active-head--expandable");
    el.activeTag.className = "active-tag active-tag--takeover";
    el.activeTag.textContent = "MANUAL";
    el.activeText.textContent = hasActiveTask
      ? "You have control. Click, drag, or type on screen."
      : "Direct control active. Click, drag, or type on screen.";
    el.activeMeta.hidden = true;
    el.activeChevron.hidden = true;
    el.activeResumeBtn.hidden = false;
    el.activeResumeBtn.textContent = hasActiveTask ? "Resume AI" : "Done";
    el.activeDismissBtn.hidden = true;
    el.activeDetails.hidden = true;
    el.activeDetails.innerHTML = "";
    return;
  }

  el.activeResumeBtn.hidden = true;

  if (!activeItem) {
    el.activeCard.hidden = true;
    el.activeDetails.hidden = true;
    el.activeDetails.innerHTML = "";
    return;
  }

  el.activeCard.hidden = false;

  if (activeItem.kind === "message") {
    el.activeHead.classList.remove("active-head--expandable");
    el.activeTag.className = "active-tag";
    if (activeItem.variant === "done") el.activeTag.classList.add("active-tag--done");
    if (activeItem.variant === "ask") el.activeTag.classList.add("active-tag--ask");
    if (activeItem.variant === "err") el.activeTag.classList.add("active-tag--err");
    el.activeTag.textContent = activeItem.tag;
    el.activeText.textContent = activeItem.text;
    el.activeMeta.hidden = true;
    el.activeChevron.hidden = true;
    el.activeDismissBtn.hidden = hasActiveTask;
    el.activeDetails.hidden = true;
    el.activeDetails.innerHTML = "";
    return;
  }

  const hasDetailLines =
    Boolean(activeItem.thought) ||
    activeItem.actions.length > 1 ||
    Boolean(activeItem.frameStatus);

  el.activeHead.classList.toggle("active-head--expandable", hasDetailLines);
  el.activeTag.className = "active-tag";
  el.activeTag.textContent = `STEP ${String(activeItem.turn).padStart(2, "0")}`;
  el.activeText.textContent = activeItem.summary;

  const lat = formatLatencyBadge(activeItem.latencyMs);
  el.activeMeta.hidden = !lat;
  el.activeMeta.textContent = lat;

  el.activeChevron.hidden = !hasDetailLines;
  el.activeChevron.textContent = activeItem.expanded ? "▾" : "▸";
  el.activeDismissBtn.hidden = hasActiveTask;

  if (hasDetailLines && activeItem.expanded) {
    el.activeDetails.innerHTML = "";
    if (activeItem.thought) {
      const noteLine = document.createElement("div");
      noteLine.className = "active-detail-line active-detail-line--muted";
      noteLine.textContent = activeItem.thought;
      el.activeDetails.appendChild(noteLine);
    }
    for (const act of activeItem.actions) {
      const actLine = document.createElement("div");
      actLine.className = "active-detail-line";
      actLine.textContent = act;
      el.activeDetails.appendChild(actLine);
    }
    if (activeItem.frameStatus) {
      const statusLine = document.createElement("div");
      statusLine.className = "active-detail-line active-detail-line--muted";
      statusLine.textContent = `frame ${activeItem.frameStatus}`;
      el.activeDetails.appendChild(statusLine);
    }
    el.activeDetails.hidden = el.activeDetails.childElementCount === 0;
  } else {
    el.activeDetails.hidden = true;
    el.activeDetails.innerHTML = "";
  }
}

function renderPermissionsAndVdd(): void {
  const needsPerm = driverReady && (!screenGranted || !axTrusted);
  el.permissionCard.hidden = !needsPerm;
  el.placeholderWaiting.hidden = needsPerm;

  if (needsPerm) {
    el.permScreenStatus.textContent = screenGranted ? "Granted" : "Required";
    el.permScreenStatus.classList.toggle("perm-status--ok", screenGranted);
    el.permAxStatus.textContent = axTrusted ? "Granted" : "Required";
    el.permAxStatus.classList.toggle("perm-status--ok", axTrusted);
    el.permNote.textContent =
      hostPlatform === "darwin"
        ? "Enable both in System Settings, then restart HachimiLive."
        : "Grant permissions, then click Re-check.";
  } else {
    el.placeholderLabel.textContent = driverReady ? "Waiting for display frame…" : "Starting display…";
  }

  const vddSupported = vddState ? vddState.supported : hostPlatform === "windows";
  const vddActive = Boolean(vddState?.active || displayVirtual);
  const showVdd = vddSupported && driverReady && !vddActive && !vddDismissed;
  el.vddPill.hidden = !showVdd;

  if (showVdd) {
    if (vddState?.installing) {
      el.vddInstallBtn.disabled = true;
      el.vddInstallBtn.textContent = "Installing…";
    } else if (!el.vddInstallBtn.dataset.busy) {
      el.vddInstallBtn.disabled = false;
      el.vddInstallBtn.textContent = "Enable Virtual Display";
    }
    if (vddState?.last_error) {
      el.vddText.textContent = `Virtual display error: ${vddState.last_error}`;
    } else {
      el.vddText.textContent = "Primary monitor active. Enable virtual display to isolate desktop.";
    }
  }
}

function syncLogicalDimensions(width: number, height: number): void {
  if (width > 0 && height > 0) {
    logicalWidth = width;
    logicalHeight = height;
    if (!streamLive) {
      el.viewportFrame.style.setProperty("--display-aspect", String(logicalWidth / logicalHeight));
    }
  }
}

function applyStatusSnapshot(snap: StatusSnapshot): void {
  const disp = snap.display;
  if (disp && disp.width > 0 && disp.height > 0) {
    syncLogicalDimensions(disp.width, disp.height);
  }
  if (snap.platform) {
    hostPlatform = snap.platform.toLowerCase();
  } else if (snap.vdd?.supported) {
    hostPlatform = "windows";
  }

  vddState = snap.vdd ?? null;
  displayVirtual = Boolean(disp?.virtual || snap.vdd?.active);
  driverReady =
    typeof snap.driver_ready === "boolean"
      ? snap.driver_ready
      : Boolean(disp && disp.width > 0 && disp.height > 0);

  if (snap.permissions) {
    screenGranted = Boolean(snap.permissions.screen_capture_granted);
    axTrusted = Boolean(snap.permissions.ax_trusted);
  } else {
    screenGranted = Boolean(snap.screen_capture_granted ?? disp?.screen_capture_granted ?? driverReady);
    axTrusted = Boolean(snap.ax_trusted ?? disp?.ax_trusted ?? driverReady);
  }

  if (snap.live_mode === "silent" || snap.live_mode === "voice") {
    liveMode = snap.live_mode;
  }
  if (typeof snap.frame_epoch === "number" && snap.frame_epoch > 0) {
    currentFrameEpoch = snap.frame_epoch;
  }
  if (snap.state) {
    controlState = snap.state;
  }
  if (typeof snap.human_control === "boolean") {
    humanControl = snap.human_control;
  } else {
    humanControl = controlState.toLowerCase() === "human_active";
  }
  if (typeof snap.has_active_task === "boolean") {
    hasActiveTask = snap.has_active_task;
  }

  renderPermissionsAndVdd();
  renderCommandBar();
  renderActiveCard();

  if (snap.error) {
    showError(snap.error);
  }
}

async function fetchStatusSnapshot(): Promise<StatusSnapshot> {
  const snap = await rpc<StatusSnapshot>("GetStatus");
  applyStatusSnapshot(snap);
  return snap;
}

function ensurePlaybackContext(): AudioContext | null {
  if (!playbackCtx) {
    const Ctor =
      window.AudioContext ||
      (window as unknown as { webkitAudioContext?: typeof AudioContext }).webkitAudioContext;
    if (!Ctor) return null;
    try {
      playbackCtx = new Ctor({ sampleRate: 24000 });
    } catch {
      playbackCtx = new Ctor();
    }
  }
  if (playbackCtx.state === "suspended") {
    void playbackCtx.resume().catch(() => {});
  }
  return playbackCtx;
}

function flushAudioPlayback(): void {
  const hadSources = scheduledSources.size > 0;
  for (const src of scheduledSources) {
    try {
      src.onended = null;
      src.stop(0);
      src.disconnect();
    } catch {
    }
  }
  scheduledSources.clear();
  nextPlayTime = 0;
  if (hadSources) {
    renderCommandBar();
  }
}

function enqueueAudioOutChunk(b64: string): void {
  if (!b64 || liveMode === "silent") return;
  const ctx = ensurePlaybackContext();
  if (!ctx) return;

  let binary: string;
  try {
    binary = atob(b64);
  } catch {
    return;
  }

  const byteLen = binary.length & ~1;
  if (byteLen < 2) return;

  const bytes = new Uint8Array(byteLen);
  for (let i = 0; i < byteLen; i++) {
    bytes[i] = binary.charCodeAt(i);
  }

  const view = new DataView(bytes.buffer);
  const sampleCount = byteLen >> 1;
  const audioBuf = ctx.createBuffer(1, sampleCount, 24000);
  const channel = audioBuf.getChannelData(0);
  for (let i = 0; i < sampleCount; i++) {
    channel[i] = view.getInt16(i * 2, true) / 32768;
  }

  const wasEmpty = scheduledSources.size === 0;
  const src = ctx.createBufferSource();
  src.buffer = audioBuf;
  src.connect(ctx.destination);
  scheduledSources.add(src);

  src.onended = () => {
    scheduledSources.delete(src);
    if (scheduledSources.size === 0) {
      nextPlayTime = 0;
      renderCommandBar();
    }
  };

  const now = ctx.currentTime;
  const startAt = nextPlayTime > now ? nextPlayTime : now + 0.012;
  nextPlayTime = startAt + audioBuf.duration;
  src.start(startAt);

  if (wasEmpty) {
    renderCommandBar();
  }
}

function processMicRms(rms: number): void {
  if (!micActive) return;
  const now = performance.now();
  const visualLevel = Math.min(1, Math.pow(Math.max(0, rms - 0.004) / 0.13, 0.65));
  setEqVisualLevel(visualLevel);

  if (!vadTurnHasSpeech) {
    if (rms >= VAD_ONSET_RMS) {
      vadOnsetFrames += 1;
      if (vadOnsetFrames >= 2) {
        vadTurnHasSpeech = true;
        vadSpeaking = true;
        vadLastSpeechAt = now;
        flushAudioPlayback();
        renderCommandBar();
      }
    } else {
      vadOnsetFrames = 0;
    }
    return;
  }

  if (rms >= VAD_SUSTAIN_RMS) {
    vadLastSpeechAt = now;
    if (!vadSpeaking) {
      vadSpeaking = true;
      flushAudioPlayback();
      renderCommandBar();
    }
    return;
  }

  const silenceElapsed = now - vadLastSpeechAt;
  if (vadSpeaking && silenceElapsed >= VAD_SPEAKING_HOLD_MS) {
    vadSpeaking = false;
    renderCommandBar();
  }

  if (silenceElapsed >= VAD_SILENCE_MS) {
    vadTurnHasSpeech = false;
    vadSpeaking = false;
    vadOnsetFrames = 0;
    liveVoiceCaption = "";
    renderCommandBar();
    if (window.mygo) {
      void rpc("EndAudioTurn").catch(() => {});
    }
  }
}

function teardownMicHardware(): void {
  if (vadWatchdogTimer !== undefined) {
    window.clearInterval(vadWatchdogTimer);
    vadWatchdogTimer = undefined;
  }
  if (micWorkletNode) {
    micWorkletNode.port.onmessage = null;
    try {
      micWorkletNode.disconnect();
    } catch {
    }
    micWorkletNode = null;
  }
  if (micSourceNode) {
    try {
      micSourceNode.disconnect();
    } catch {
    }
    micSourceNode = null;
  }
  if (micMuteGainNode) {
    try {
      micMuteGainNode.disconnect();
    } catch {
    }
    micMuteGainNode = null;
  }
  if (micAudioCtx) {
    const ctx = micAudioCtx;
    micAudioCtx = null;
    void ctx.close().catch(() => {});
  }
  if (micWorkletUrl) {
    URL.revokeObjectURL(micWorkletUrl);
    micWorkletUrl = null;
  }
  if (micStream) {
    for (const track of micStream.getTracks()) {
      try {
        track.stop();
      } catch {
      }
    }
    micStream = null;
  }
}

async function stopMicStream(sendEndTurn = true): Promise<void> {
  const wasActive = micActive;
  micSessionGen += 1;
  micActive = false;
  vadSpeaking = false;
  vadTurnHasSpeech = false;
  vadOnsetFrames = 0;
  inFlightAudioChunks = 0;
  liveVoiceCaption = "";

  teardownMicHardware();
  renderCommandBar();

  if (wasActive && sendEndTurn && window.mygo) {
    await rpc("EndAudioTurn").catch(() => {});
  }
}

async function startMicStream(quietOnAutoStart = false): Promise<void> {
  if (micActive || micTransitioning) return;
  if (!navigator.mediaDevices || typeof navigator.mediaDevices.getUserMedia !== "function") {
    if (!quietOnAutoStart) {
      showToast("Microphone unavailable in this WebView", true);
    }
    return;
  }

  micTransitioning = true;
  renderCommandBar();
  const gen = ++micSessionGen;
  ensurePlaybackContext();

  let stream: MediaStream | null = null;
  try {
    stream = await navigator.mediaDevices.getUserMedia({
      audio: {
        channelCount: 1,
        echoCancellation: true,
        noiseSuppression: true,
        autoGainControl: true,
      },
    });
    if (gen !== micSessionGen) {
      for (const track of stream.getTracks()) track.stop();
      return;
    }

    if (window.mygo) {
      await rpc("StartVoiceStream");
      if (gen !== micSessionGen) {
        for (const track of stream.getTracks()) track.stop();
        return;
      }
    }

    const Ctor =
      window.AudioContext ||
      (window as unknown as { webkitAudioContext?: typeof AudioContext }).webkitAudioContext;
    if (!Ctor) {
      throw new Error("AudioContext unavailable");
    }

    const ctx = new Ctor();
    if (!ctx.audioWorklet) {
      void ctx.close().catch(() => {});
      throw new Error("AudioWorklet unavailable");
    }
    if (ctx.state === "suspended") {
      await ctx.resume();
    }

    const blob = new Blob([PCM16K_WORKLET_SOURCE], { type: "application/javascript" });
    const workletUrl = URL.createObjectURL(blob);
    micWorkletUrl = workletUrl;
    micAudioCtx = ctx;
    micStream = stream;

    await ctx.audioWorklet.addModule(workletUrl);
    if (gen !== micSessionGen) {
      teardownMicHardware();
      return;
    }

    const source = ctx.createMediaStreamSource(stream);
    const worklet = new AudioWorkletNode(ctx, "hachimi-pcm16k-processor", {
      numberOfInputs: 1,
      numberOfOutputs: 1,
      outputChannelCount: [1],
    });
    const muteGain = ctx.createGain();
    muteGain.gain.value = 0;

    worklet.port.onmessage = (ev: MessageEvent<WorkletMessage>) => {
      if (!micActive || gen !== micSessionGen) return;
      const data = ev.data;
      if (!data) return;

      processMicRms(data.rms);

      if (data.type === "chunk" && window.mygo) {
        if (inFlightAudioChunks >= MAX_INFLIGHT_AUDIO_CHUNKS) return;
        inFlightAudioChunks += 1;
        const b64 = encodeBase64(data.pcm);
        void rpc("PushAudioChunk", b64)
          .catch(() => {})
          .finally(() => {
            inFlightAudioChunks = Math.max(0, inFlightAudioChunks - 1);
          });
      }
    };

    source.connect(worklet);
    worklet.connect(muteGain);
    muteGain.connect(ctx.destination);

    const [firstTrack] = stream.getAudioTracks();
    if (firstTrack) {
      firstTrack.addEventListener("ended", () => {
        if (micActive && gen === micSessionGen) {
          void stopMicStream(true);
          showToast("Microphone disconnected", true);
        }
      });
    }

    micSourceNode = source;
    micWorkletNode = worklet;
    micMuteGainNode = muteGain;
    micActive = true;
    micNeedsGesture = false;
    vadSpeaking = false;
    vadTurnHasSpeech = false;
    vadOnsetFrames = 0;

    vadWatchdogTimer = window.setInterval(() => {
      if (!micActive || !vadTurnHasSpeech) return;
      if (performance.now() - vadLastSpeechAt >= VAD_SILENCE_MS) {
        vadTurnHasSpeech = false;
        vadSpeaking = false;
        vadOnsetFrames = 0;
        liveVoiceCaption = "";
        renderCommandBar();
        if (window.mygo) {
          void rpc("EndAudioTurn").catch(() => {});
        }
      }
    }, 150);

    renderCommandBar();
  } catch (err) {
    if (stream && stream !== micStream) {
      for (const track of stream.getTracks()) {
        try {
          track.stop();
        } catch {
        }
      }
    }
    teardownMicHardware();
    micActive = false;
    if (quietOnAutoStart) {
      micNeedsGesture = true;
    } else {
      const name = err instanceof DOMException ? err.name : "";
      if (name === "NotAllowedError" || name === "PermissionDeniedError") {
        showToast("Microphone permission denied", true);
      } else if (name === "NotFoundError" || name === "DevicesNotFoundError") {
        showToast("No microphone detected", true);
      } else {
        showToast(`Microphone error: ${formatError(err)}`, true);
      }
    }
  } finally {
    micTransitioning = false;
    renderCommandBar();
  }
}

async function toggleMicStream(): Promise<void> {
  if (micTransitioning) return;
  if (inputMode !== "voice") {
    inputMode = "voice";
    renderCommandBar();
  }
  if (micActive) {
    await stopMicStream(true);
  } else {
    await startMicStream(false);
  }
}

async function setInputMode(next: InputMode): Promise<void> {
  if (inputMode === next) return;
  inputMode = next;
  if (next === "text") {
    if (micActive) {
      await stopMicStream(true);
    }
    renderCommandBar();
    el.textInput.focus();
  } else {
    renderCommandBar();
    await startMicStream(false);
  }
}

async function toggleAiSpeechReply(): Promise<void> {
  const target: LiveMode = liveMode === "voice" ? "silent" : "voice";
  ensurePlaybackContext();
  el.aiSpeechBtn.disabled = true;
  const prev = liveMode;
  try {
    if (target === "silent") {
      flushAudioPlayback();
    }
    liveMode = target;
    renderCommandBar();
    if (window.mygo) {
      const res = await rpc<StatusSnapshot>("SetLiveMode", target);
      if (res && typeof res === "object" && "state" in res) {
        applyStatusSnapshot(res);
      }
    }
  } catch (err) {
    liveMode = prev;
    renderCommandBar();
    showError(`Mode switch failed: ${formatError(err)}`);
  } finally {
    el.aiSpeechBtn.disabled = false;
  }
}

function splitBatchActions(raw: string): { summary: string; details: string[] } {
  const line = raw.trim();
  const batchMatch = line.match(/^batch\((\d+)\):\s*(.+)$/);
  if (batchMatch) {
    const count = Number.parseInt(batchMatch[1], 10);
    const steps = batchMatch[2]
      .split(/\s*;\s*/)
      .map((s) => s.trim())
      .filter(Boolean)
      .map(formatSingleAction);
    const first = steps[0] || "Batch";
    const summary = count > 1 ? `${first} (+${count - 1} more)` : first;
    return { summary, details: steps };
  }

  const parts = line
    .split(/\s*;\s*/)
    .map((s) => s.trim())
    .filter(Boolean);
  if (parts.length > 1) {
    const formatted = parts.map(formatSingleAction);
    const typeIdx = parts.findIndex((p) => p.startsWith("type "));
    if (typeIdx !== -1) {
      return { summary: formatSingleAction(parts[typeIdx]), details: formatted };
    }
    return { summary: `${formatted[0]} (+${formatted.length - 1} more)`, details: formatted };
  }

  const single = formatSingleAction(line);
  return { summary: single, details: single ? [single] : [] };
}

function formatSingleAction(raw: string): string {
  const line = raw.trim();
  if (!line) return "";
  if (line === "done") return "Completed";
  if (line === "ask") return "Awaiting confirmation";
  if (line.startsWith("ask ")) return `Ask: ${line.slice(4).trim()}`;
  if (line.startsWith("type ")) return `Type "${truncateText(line.slice(5), 64)}"`;
  if (line.startsWith("key ")) return `Key ${line.slice(4).trim()}`;
  if (line.startsWith("open ")) return `Open "${truncateText(line.slice(5).trim(), 48)}"`;
  if (line.startsWith("point_at ")) {
    const tokens = line.split(/\s+/);
    const label = tokens.slice(3).join(" ").trim();
    return label ? `Point at "${label}" (${tokens[1]}, ${tokens[2]})` : `Point at ${tokens[1]}, ${tokens[2]}`;
  }

  const parts = line.split(/\s+/);
  switch (parts[0]) {
    case "click":
      return parts.length >= 3 ? `Click ${parts[1]}, ${parts[2]}` : line;
    case "click!":
      return parts.length >= 3 ? `Click ${parts[1]}, ${parts[2]} (high-risk)` : line;
    case "dbl":
      return parts.length >= 3 ? `Double-click ${parts[1]}, ${parts[2]}` : line;
    case "rclick":
      return parts.length >= 3 ? `Right-click ${parts[1]}, ${parts[2]}` : line;
    case "hover":
      return parts.length >= 3 ? `Hover ${parts[1]}, ${parts[2]}` : line;
    case "drag":
      return parts.length >= 5 ? `Drag ${parts[1]}, ${parts[2]} → ${parts[3]}, ${parts[4]}` : line;
    case "scroll": {
      if (parts.length < 4) return line;
      const dy = Number.parseInt(parts[3], 10);
      if (!Number.isFinite(dy)) return line;
      return dy >= 0 ? `Scroll down ${Math.abs(dy)}` : `Scroll up ${Math.abs(dy)}`;
    }
    case "hscroll": {
      if (parts.length < 4) return line;
      const dx = Number.parseInt(parts[3], 10);
      if (!Number.isFinite(dx)) return line;
      return dx >= 0 ? `Scroll right ${Math.abs(dx)}` : `Scroll left ${Math.abs(dx)}`;
    }
    case "zoom":
      return parts.length >= 5 ? `Zoom ${parts[1]}, ${parts[2]} – ${parts[3]}, ${parts[4]}` : "Zoom";
    case "wait": {
      const ms = parts.length >= 2 ? Number.parseInt(parts[1], 10) : 0;
      return ms > 0 ? `Wait ${(ms / 1000).toFixed(1)}s` : "Wait";
    }
    default:
      return line;
  }
}

function mergeVoiceChunk(prevRaw: string, nextRaw: string): string {
  const next = nextRaw.trim();
  const prev = prevRaw.trim();
  if (!prev) return next;
  if (!next) return prev;
  if (next.startsWith(prev) && next.length >= prev.length) return next;
  if (/^[.,!?;:%)\]}’']/.test(next) || /[(\[{“"'/-]$/.test(prev)) return prev + next;
  if (/[\u3040-\u9fff]$/.test(prev) && /^[\u3040-\u9fff]/.test(next)) return prev + next;
  return `${prev} ${next}`;
}

function setActiveMessage(
  tag: "YOU" | "AI" | "ASK" | "DONE" | "STOPPED" | "ERROR",
  variant: "neutral" | "done" | "ask" | "err",
  text: string,
  streamingRole?: "user" | "agent"
): void {
  const clean = text.trim();
  if (!clean) return;
  const now = performance.now();

  if (
    streamingRole &&
    activeItem &&
    activeItem.kind === "message" &&
    activeItem.streamingRole === streamingRole &&
    now - activeItem.updatedAt < 4500
  ) {
    activeItem.text = mergeVoiceChunk(activeItem.text, clean);
    activeItem.updatedAt = now;
    if (streamingRole === "user") {
      liveVoiceCaption = activeItem.text;
    }
    renderCommandBar();
    renderActiveCard();
    return;
  }

  activeItem = {
    kind: "message",
    tag,
    variant,
    text: clean,
    streamingRole,
    updatedAt: now,
  };
  if (streamingRole === "user") {
    liveVoiceCaption = clean;
  }
  renderCommandBar();
  renderActiveCard();
}

function closeStreamingActiveMessage(): void {
  if (activeItem && activeItem.kind === "message" && activeItem.streamingRole) {
    delete activeItem.streamingRole;
  }
}

function setOrUpdateActiveTurn(ev: OrchestratorEvent): void {
  const turnNum = ev.turn && ev.turn > 0 ? ev.turn : activeItem && activeItem.kind === "turn" ? activeItem.turn : 1;
  let current: Extract<ActiveCardState, { kind: "turn" }>;

  if (activeItem && activeItem.kind === "turn" && activeItem.turn === turnNum) {
    current = activeItem;
  } else {
    current = {
      kind: "turn",
      turn: turnNum,
      summary: "Working…",
      thought: "",
      actions: [],
      rawKeys: new Set<string>(),
      frameStatus: "",
      latencyMs: 0,
      expanded: false,
    };
    activeItem = current;
  }

  const note = (ev.note || "").trim();
  if (note && !current.thought) {
    current.thought = note;
  }

  const rawLine = (ev.action_line || "").trim();
  if (rawLine && rawLine !== "done" && !rawLine.startsWith("ask")) {
    if (!current.rawKeys.has(rawLine)) {
      current.rawKeys.add(rawLine);
      const parsed = splitBatchActions(rawLine);
      if (parsed.summary) {
        current.summary = parsed.summary;
      }
      for (const d of parsed.details) {
        if (!current.actions.includes(d)) {
          current.actions.push(d);
        }
      }
    }
  } else if (current.summary === "Working…" && current.thought) {
    current.summary = truncateText(current.thought, 72);
  }

  if (typeof ev.latency_ms === "number" && ev.latency_ms > 0) {
    current.latencyMs = Math.round(ev.latency_ms);
  }
  if (ev.frame_status) {
    current.frameStatus = ev.frame_status.toUpperCase();
  }

  renderCommandBar();
  renderActiveCard();
}

function formatLatencyBadge(ms: number): string {
  if (ms <= 0) return "";
  if (ms < 1000) return `${ms}ms`;
  return `${(ms / 1000).toFixed(1)}s`;
}

function normalizeCoord(x: number, y: number): { nx: number; ny: number } {
  return {
    nx: Math.min(Math.max(x / Math.max(logicalWidth, 1), 0), 1),
    ny: Math.min(Math.max(y / Math.max(logicalHeight, 1), 0), 1),
  };
}

function mapPointerToNormalized(clientX: number, clientY: number): { nx: number; ny: number } {
  const rect = el.viewportFrame.getBoundingClientRect();
  const w = Math.max(rect.width, 1);
  const h = Math.max(rect.height, 1);
  return {
    nx: Math.min(Math.max((clientX - rect.left) / w, 0), 1),
    ny: Math.min(Math.max((clientY - rect.top) / h, 0), 1),
  };
}

function mapPointerToDisplay(clientX: number, clientY: number): { x: number; y: number } {
  const { nx, ny } = mapPointerToNormalized(clientX, clientY);
  return {
    x: Math.round(nx * logicalWidth),
    y: Math.round(ny * logicalHeight),
  };
}

function pushClickRing(x: number, y: number, variant: "gemini" | "human" | "risk" = "gemini"): void {
  const { nx, ny } = normalizeCoord(x, y);
  pushClickRingNormalized(nx, ny, variant);
}

function pushClickRingNormalized(nx: number, ny: number, variant: "gemini" | "human" | "risk"): void {
  rings.push({ nx, ny, bornAt: performance.now(), variant });
}

function wakeAgentCursor(now = performance.now()): void {
  if (!agentCursor.visible) {
    agentCursor.visible = true;
    agentCursor.bornAt = now;
  }
  agentCursor.lastActiveAt = now;
}

function enqueueCursorWaypoint(wp: CursorWaypoint): void {
  const now = performance.now();
  wakeAgentCursor(now);
  cursorQueue.push(wp);
}

function extractWaypointsFromActionLine(rawLine: string, defaultRisk: boolean): CursorWaypoint[] {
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
            const { nx, ny } = normalizeCoord(x, y);
            out.push({
              nx,
              ny,
              pulse: true,
              risk: defaultRisk || verb === "click!",
              isDragMove: false,
              isDragStart: false,
              holdBeforeMs: 0,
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
            const { nx, ny } = normalizeCoord(x, y);
            out.push({
              nx,
              ny,
              pulse: false,
              risk: defaultRisk,
              isDragMove: false,
              isDragStart: false,
              holdBeforeMs: 0,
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
            const { nx, ny } = normalizeCoord(x, y);
            out.push({
              nx,
              ny,
              pulse: false,
              risk: false,
              isDragMove: false,
              isDragStart: false,
              holdBeforeMs: 0,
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
          if (Number.isFinite(x1) && Number.isFinite(y1) && Number.isFinite(x2) && Number.isFinite(y2)) {
            const p1 = normalizeCoord(x1, y1);
            const p2 = normalizeCoord(x2, y2);
            out.push({
              nx: p1.nx,
              ny: p1.ny,
              pulse: false,
              risk: defaultRisk,
              isDragMove: false,
              isDragStart: true,
              holdBeforeMs: 0,
            });
            out.push({
              nx: p2.nx,
              ny: p2.ny,
              pulse: true,
              risk: defaultRisk,
              isDragMove: true,
              isDragStart: false,
              holdBeforeMs: 65,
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

function scheduleCursorTrajectory(ev: OrchestratorEvent, isRisk = false): void {
  const rawLine = (ev.action_line || ev.high_risk_action || "").trim();
  const turn = ev.turn || 0;
  if (rawLine) {
    const dedupKey = `${turn}:${rawLine}:${isRisk ? 1 : 0}`;
    if (dedupKey === lastScheduledTrajectoryKey) return;
    lastScheduledTrajectoryKey = dedupKey;

    const waypoints = extractWaypointsFromActionLine(rawLine, isRisk);
    if (waypoints.length > 0) {
      for (const wp of waypoints) {
        enqueueCursorWaypoint(wp);
      }
      return;
    }
    if (rawLine.startsWith("zoom ") || rawLine.startsWith("wait") || rawLine.startsWith("open ") || rawLine.startsWith("key ") || rawLine.startsWith("type ")) {
      return;
    }
  }

  if (ev.has_cursor && ev.cursor_x !== undefined && ev.cursor_y !== undefined) {
    const fallbackKey = `${turn}:pt:${ev.cursor_x},${ev.cursor_y}:${isRisk ? 1 : 0}`;
    if (fallbackKey === lastScheduledTrajectoryKey) return;
    lastScheduledTrajectoryKey = fallbackKey;
    const { nx, ny } = normalizeCoord(ev.cursor_x, ev.cursor_y);
    enqueueCursorWaypoint({
      nx,
      ny,
      pulse: ev.type !== "point_at",
      risk: isRisk,
      isDragMove: false,
      isDragStart: false,
      holdBeforeMs: 0,
    });
  }
}

function beginNextCursorFlight(now: number): void {
  const next = cursorQueue.shift();
  if (!next) return;

  if (!agentCursor.hasPositioned) {
    agentCursor.hasPositioned = true;
    agentCursor.visible = true;
    agentCursor.bornAt = now;
    agentCursor.nx = next.nx;
    agentCursor.ny = next.ny;
    agentCursor.fromNx = next.nx;
    agentCursor.fromNy = next.ny;
    agentCursor.toNx = next.nx;
    agentCursor.toNy = next.ny;
    agentCursor.risk = next.risk;
    agentCursor.lastActiveAt = now;
    agentCursor.isDragging = false;
    agentCursor.inFlight = false;
    agentCursor.activeSegment = null;
    if (next.pulse) {
      agentCursor.pressedAt = now;
      pushClickRingNormalized(next.nx, next.ny, next.risk ? "risk" : "gemini");
    } else if (next.isDragStart) {
      agentCursor.pressedAt = now;
    }
    if (cursorQueue.length > 0) {
      beginNextCursorFlight(now);
    }
    return;
  }

  const sx = agentCursor.nx;
  const sy = agentCursor.ny;
  const dist = Math.hypot(next.nx - sx, next.ny - sy);

  agentCursor.fromNx = sx;
  agentCursor.fromNy = sy;
  agentCursor.toNx = next.nx;
  agentCursor.toNy = next.ny;
  agentCursor.risk = next.risk;
  agentCursor.pulseOnArrive = next.pulse;
  agentCursor.isDragging = next.isDragMove;
  agentCursor.lastActiveAt = now;

  const baseMs = next.isDragMove ? 290 : 165;
  agentCursor.flightDurationMs = dist < 0.004 ? 30 : Math.round(baseMs + Math.min(1, dist * 1.1) * (next.isDragMove ? 180 : 135));
  agentCursor.flightStartAt = now + next.holdBeforeMs;
  agentCursor.inFlight = true;

  if (next.isDragMove) {
    agentCursor.pressedAt = now;
  }

  if (dist >= 0.004) {
    const seg: MotionSegment = {
      fromNx: sx,
      fromNy: sy,
      toNx: next.nx,
      toNy: next.ny,
      currentNx: sx,
      currentNy: sy,
      drag: next.isDragMove,
      done: false,
      arrivedAt: 0,
      ttlMs: next.isDragMove ? DRAG_TRAIL_TTL_MS : MOVE_TRAIL_TTL_MS,
    };
    motionSegments.push(seg);
    if (motionSegments.length > 10) {
      motionSegments.splice(0, motionSegments.length - 10);
    }
    agentCursor.activeSegment = seg;
  } else {
    agentCursor.activeSegment = null;
  }
}

function stepAgentCursor(now: number): void {
  if (humanControl) {
    agentCursor.inFlight = false;
    agentCursor.isDragging = false;
    agentCursor.activeSegment = null;
    cursorQueue.length = 0;
    motionSegments.length = 0;
    return;
  }

  const s = controlState.toLowerCase();
  const computerUseActive =
    hasActiveTask || s === "thinking" || s === "acting" || s === "executing" || highRisk.active;

  if (computerUseActive && agentCursor.visible) {
    agentCursor.lastActiveAt = now;
  }

  if (!agentCursor.inFlight && cursorQueue.length > 0) {
    beginNextCursorFlight(now);
  }

  if (agentCursor.inFlight) {
    if (now < agentCursor.flightStartAt) {
      return;
    }
    const rawT = Math.min(1, Math.max(0, (now - agentCursor.flightStartAt) / Math.max(1, agentCursor.flightDurationMs)));
    const eased = 1 - Math.pow(1 - rawT, 3);

    const nx = agentCursor.fromNx + (agentCursor.toNx - agentCursor.fromNx) * eased;
    const ny = agentCursor.fromNy + (agentCursor.toNy - agentCursor.fromNy) * eased;

    agentCursor.nx = nx;
    agentCursor.ny = ny;
    agentCursor.lastActiveAt = now;

    if (agentCursor.activeSegment) {
      agentCursor.activeSegment.currentNx = nx;
      agentCursor.activeSegment.currentNy = ny;
    }

    if (rawT >= 1) {
      agentCursor.inFlight = false;
      agentCursor.nx = agentCursor.toNx;
      agentCursor.ny = agentCursor.toNy;
      if (agentCursor.activeSegment) {
        agentCursor.activeSegment.currentNx = agentCursor.toNx;
        agentCursor.activeSegment.currentNy = agentCursor.toNy;
        agentCursor.activeSegment.done = true;
        agentCursor.activeSegment.arrivedAt = now;
        agentCursor.activeSegment = null;
      }
      if (agentCursor.pulseOnArrive) {
        agentCursor.pressedAt = now;
        pushClickRingNormalized(agentCursor.nx, agentCursor.ny, agentCursor.risk ? "risk" : "gemini");
      }
      agentCursor.isDragging = false;
      if (cursorQueue.length > 0) {
        beginNextCursorFlight(now);
      }
    }
  }

  for (let i = motionSegments.length - 1; i >= 0; i--) {
    const seg = motionSegments[i];
    if (seg.done && now - seg.arrivedAt >= seg.ttlMs) {
      motionSegments.splice(i, 1);
    }
  }

  if (
    agentCursor.visible &&
    !computerUseActive &&
    !agentCursor.inFlight &&
    cursorQueue.length === 0 &&
    now - agentCursor.lastActiveAt >= CURSOR_IDLE_HOLD_MS + CURSOR_FADE_OUT_MS
  ) {
    agentCursor.visible = false;
    agentCursor.hasPositioned = false;
  }
}

function showPointAtCallout(x: number, y: number, label: string): void {
  const { nx, ny } = normalizeCoord(x, y);
  pointAtCallout = {
    nx,
    ny,
    label,
    bornAt: performance.now(),
    ttlMs: POINT_AT_TTL_MS,
  };
}

function lockHighRiskSubmission(): void {
  highRisk.submitted = true;
  el.highRiskApprove.disabled = true;
  el.highRiskReject.disabled = true;
}

function startHighRisk(ev: OrchestratorEvent): void {
  scheduleCursorTrajectory(ev, true);
  highRisk.active = true;
  highRisk.submitted = false;
  highRisk.startedAt = performance.now();
  highRisk.durationMs = HIGH_RISK_DURATION_MS;
  highRisk.action = formatSingleAction(ev.high_risk_action || ev.action_line || "") || "High-risk action";
  highRisk.reason = ev.high_risk_reason || ev.message || "Auto-approves in 2.5s. Press Esc to cancel.";

  el.highRiskAction.textContent = highRisk.action;
  el.highRiskReason.textContent = highRisk.reason;
  el.highRiskCountdown.textContent = "2.5s";
  el.highRiskApprove.disabled = false;
  el.highRiskReject.disabled = false;
  el.highRiskCard.hidden = false;
  renderCommandBar();
}

function clearHighRisk(): void {
  highRisk.active = false;
  highRisk.submitted = false;
  el.highRiskApprove.disabled = false;
  el.highRiskReject.disabled = false;
  el.highRiskCard.hidden = true;
  renderCommandBar();
}

function handleOrchestratorEvent(ev: OrchestratorEvent): void {
  if (!ev) return;
  const evType = (ev.type || "").toLowerCase();

  if (evType === "status_updated" || evType === "display_updated") {
    void fetchStatusSnapshot();
    return;
  }

  if (ev.live_mode === "silent" || ev.live_mode === "voice") {
    liveMode = ev.live_mode;
  }
  if (typeof ev.frame_epoch === "number" && ev.frame_epoch > 0 && ev.frame_epoch !== currentFrameEpoch) {
    currentFrameEpoch = ev.frame_epoch;
    if (!streamLive) {
      startStreamLoop(false);
    }
  }

  if (ev.audio_pcm24k_b64) {
    enqueueAudioOutChunk(ev.audio_pcm24k_b64);
  }
  if (evType === "audio_out") {
    if (ev.state) controlState = ev.state;
    if (typeof ev.has_active_task === "boolean") hasActiveTask = ev.has_active_task;
    renderCommandBar();
    return;
  }

  if (evType === "audio_interrupted") {
    flushAudioPlayback();
    closeStreamingActiveMessage();
    if (ev.state) controlState = ev.state;
    if (typeof ev.has_active_task === "boolean") hasActiveTask = ev.has_active_task;
    renderCommandBar();
    renderActiveCard();
    return;
  }

  if (ev.state) {
    controlState = ev.state;
    humanControl = controlState.toLowerCase() === "human_active";
  }
  const stateLower = controlState.toLowerCase();
  if (typeof ev.has_active_task === "boolean") {
    hasActiveTask = ev.has_active_task;
  }
  if (
    evType === "done" ||
    evType === "stopped" ||
    evType === "idle" ||
    stateLower === "done" ||
    stateLower === "stopped" ||
    stateLower === "idle"
  ) {
    hasActiveTask = false;
  }

  if (evType === "human_control") {
    humanControl = true;
    clearHighRisk();
    flushAudioPlayback();
    el.viewportFrame.focus({ preventScroll: true });
  }

  if (evType === "high_risk_approved" || evType === "high_risk_rejected") {
    clearHighRisk();
    agentCursor.risk = false;
  } else if (evType === "high_risk" || (isRiskState(controlState) && !highRisk.active && (ev.high_risk_action || ev.action_line))) {
    startHighRisk(ev);
  }

  if (
    evType === "action_parsed" ||
    evType === "executing" ||
    evType === "acting" ||
    evType === "point_at"
  ) {
    scheduleCursorTrajectory(ev, false);
  }

  switch (evType) {
    case "voice_user":
      if (ev.message) setActiveMessage("YOU", "neutral", ev.message, "user");
      break;

    case "voice_agent":
      if (ev.message) setActiveMessage("AI", "neutral", ev.message, "agent");
      break;

    case "transcript": {
      const isUser = (ev.transcript_role || "").toLowerCase() === "user";
      if (ev.message) {
        setActiveMessage(isUser ? "YOU" : "AI", "neutral", ev.message, isUser ? "user" : "agent");
      }
      break;
    }

    case "turn_complete":
      closeStreamingActiveMessage();
      liveVoiceCaption = "";
      break;

    case "instruction":
    case "steered": {
      lastScheduledTrajectoryKey = "";
      humanControl = false;
      const msg = (ev.message || "").trim();
      if (msg) {
        const idx = pendingUserMessages.indexOf(msg);
        if (idx !== -1) {
          pendingUserMessages.splice(idx, 1);
        } else {
          setActiveMessage("YOU", "neutral", msg);
        }
      }
      break;
    }

    case "point_at":
      if (ev.cursor_x !== undefined && ev.cursor_y !== undefined) {
        const label = (ev.message || ev.note || "").trim();
        showPointAtCallout(ev.cursor_x, ev.cursor_y, label);
      }
      setOrUpdateActiveTurn(ev);
      break;

    case "thought":
    case "action_parsed":
    case "executing":
    case "acting":
    case "zoom":
    case "chunk_done":
      setOrUpdateActiveTurn(ev);
      break;

    case "ask": {
      closeStreamingActiveMessage();
      const q = (ev.message || ev.note || "Confirmation required").trim();
      setActiveMessage("ASK", "ask", q);
      break;
    }

    case "done": {
      closeStreamingActiveMessage();
      pointAtCallout = null;
      const summary = (ev.message || "").trim();
      setActiveMessage("DONE", "done", summary && summary.toLowerCase() !== "done" ? summary : "Task completed.");
      break;
    }

    case "stopped":
      flushAudioPlayback();
      closeStreamingActiveMessage();
      cursorQueue.length = 0;
      agentCursor.inFlight = false;
      agentCursor.isDragging = false;
      pointAtCallout = null;
      setActiveMessage("STOPPED", "neutral", "Task stopped.");
      break;

    case "error": {
      closeStreamingActiveMessage();
      const errMsg = (ev.message || "Unexpected error").trim();
      setActiveMessage("ERROR", "err", errMsg);
      break;
    }

    default:
      break;
  }

  renderCommandBar();
  renderActiveCard();
}

function drawPreviewSource(source: CanvasImageSource, width: number, height: number): void {
  const ctx = el.viewportCanvas.getContext("2d", { alpha: false });
  if (!ctx || width <= 0 || height <= 0) return;

  el.viewportFrame.style.setProperty("--display-aspect", String(width / height));
  if (el.viewportCanvas.width !== width || el.viewportCanvas.height !== height) {
    el.viewportCanvas.width = width;
    el.viewportCanvas.height = height;
  }
  ctx.imageSmoothingEnabled = true;
  ctx.imageSmoothingQuality = "high";
  ctx.drawImage(source, 0, 0, width, height);
}

async function renderFrameBlob(blob: Blob): Promise<void> {
  if (typeof createImageBitmap === "function") {
    const bitmap = await createImageBitmap(blob);
    try {
      drawPreviewSource(bitmap, bitmap.width, bitmap.height);
    } finally {
      bitmap.close();
    }
    return;
  }

  const objectURL = URL.createObjectURL(blob);
  try {
    const img = await new Promise<HTMLImageElement>((resolve, reject) => {
      const image = new Image();
      image.onload = () => resolve(image);
      image.onerror = () => reject(new Error("Frame decode failed"));
      image.src = objectURL;
    });
    const w = img.naturalWidth || img.width;
    const h = img.naturalHeight || img.height;
    drawPreviewSource(img, w, h);
  } finally {
    URL.revokeObjectURL(objectURL);
  }
}

function markStreamLive(): void {
  streamLive = true;
  el.viewportCanvas.classList.add("viewport-canvas--live");
  el.viewportPlaceholder.classList.add("viewport-placeholder--hidden");
}

function markStreamOffline(): void {
  streamLive = false;
  el.viewportCanvas.classList.remove("viewport-canvas--live");
  el.viewportPlaceholder.classList.remove("viewport-placeholder--hidden");
}

function sleepAbortable(ms: number, signal: AbortSignal): Promise<void> {
  return new Promise((resolve) => {
    if (signal.aborted) {
      resolve();
      return;
    }
    const timer = window.setTimeout(() => {
      signal.removeEventListener("abort", onAbort);
      resolve();
    }, ms);
    const onAbort = (): void => {
      window.clearTimeout(timer);
      resolve();
    };
    signal.addEventListener("abort", onAbort, { once: true });
  });
}

function startStreamLoop(resetSeq = false): void {
  streamGeneration += 1;
  const gen = streamGeneration;
  streamAbort?.abort();
  const controller = new AbortController();
  streamAbort = controller;
  if (resetSeq) {
    streamLastSeq = 0;
  }

  const run = async (): Promise<void> => {
    let consecutiveErrors = 0;
    while (gen === streamGeneration && !controller.signal.aborted) {
      try {
        const res = await fetch(`/frame?after=${streamLastSeq}&wait_ms=2000`, {
          cache: "no-store",
          signal: controller.signal,
        });
        if (gen !== streamGeneration || controller.signal.aborted) return;
        if (res.status === 204) {
          consecutiveErrors = 0;
          continue;
        }
        if (!res.ok) {
          throw new Error(`HTTP ${res.status}`);
        }
        const parsed = Number.parseInt(res.headers.get("X-Frame-Seq") || "", 10);
        streamLastSeq = Number.isFinite(parsed) && parsed > 0 ? parsed : streamLastSeq + 1;
        const blob = await res.blob();
        if (gen !== streamGeneration || controller.signal.aborted) return;
        if (blob.size > 0) {
          await renderFrameBlob(blob);
          if (gen !== streamGeneration || controller.signal.aborted) return;
          markStreamLive();
        }
        consecutiveErrors = 0;
      } catch {
        if (gen !== streamGeneration || controller.signal.aborted) return;
        consecutiveErrors += 1;
        if (consecutiveErrors >= 5 && streamLive) {
          markStreamOffline();
        }
        await sleepAbortable(400, controller.signal);
      }
    }
  };

  void run();
}

function setupStream(): void {
  window.addEventListener("beforeunload", () => {
    streamGeneration += 1;
    streamAbort?.abort();
    streamAbort = null;
    flushAudioPlayback();
    void stopMicStream(false);
  });
  startStreamLoop(true);
}

function traceRoundedRect(
  ctx: CanvasRenderingContext2D,
  x: number,
  y: number,
  w: number,
  h: number,
  r: number
): void {
  const rad = Math.min(r, w / 2, h / 2);
  ctx.beginPath();
  ctx.moveTo(x + rad, y);
  ctx.arcTo(x + w, y, x + w, y + h, rad);
  ctx.arcTo(x + w, y + h, x, y + h, rad);
  ctx.arcTo(x, y + h, x, y, rad);
  ctx.arcTo(x, y, x + w, y, rad);
  ctx.closePath();
}

function traceGeminiFourStar(ctx: CanvasRenderingContext2D, cx: number, cy: number, r: number): void {
  const w = r * 0.24;
  ctx.beginPath();
  ctx.moveTo(cx, cy - r);
  ctx.quadraticCurveTo(cx + w, cy - w, cx + r, cy);
  ctx.quadraticCurveTo(cx + w, cy + w, cx, cy + r);
  ctx.quadraticCurveTo(cx - w, cy + w, cx - r, cy);
  ctx.quadraticCurveTo(cx - w, cy - w, cx, cy - r);
  ctx.closePath();
}

function drawGeminiPointerShape(ctx: CanvasRenderingContext2D, isRisk: boolean): void {
  ctx.beginPath();
  ctx.moveTo(0, 0);
  ctx.lineTo(0, 18.8);
  ctx.lineTo(4.9, 14.3);
  ctx.lineTo(8.3, 21.2);
  ctx.lineTo(11.0, 19.9);
  ctx.lineTo(7.6, 13.1);
  ctx.lineTo(13.8, 13.1);
  ctx.closePath();

  ctx.shadowColor = "rgba(11, 12, 16, 0.42)";
  ctx.shadowBlur = 6;
  ctx.shadowOffsetX = 0;
  ctx.shadowOffsetY = 2;

  const bodyGrad = ctx.createLinearGradient(0, 0, 14, 21);
  if (isRisk) {
    bodyGrad.addColorStop(0, "#F59E0B");
    bodyGrad.addColorStop(0.55, "#EF4444");
    bodyGrad.addColorStop(1, "#DC2626");
  } else {
    bodyGrad.addColorStop(0, "#4285F4");
    bodyGrad.addColorStop(0.54, "#9B72CB");
    bodyGrad.addColorStop(1, "#D96570");
  }
  ctx.fillStyle = bodyGrad;
  ctx.fill();

  ctx.shadowColor = "transparent";
  ctx.lineJoin = "round";
  ctx.lineCap = "round";
  ctx.lineWidth = 1.75;
  ctx.strokeStyle = "#FFFFFF";
  ctx.stroke();

  const sx = 16.2;
  const sy = 18.4;
  const sr = 4.3;

  traceGeminiFourStar(ctx, sx, sy, sr);
  const starGrad = ctx.createLinearGradient(sx - sr, sy - sr, sx + sr, sy + sr);
  if (isRisk) {
    starGrad.addColorStop(0, "#FDE68A");
    starGrad.addColorStop(1, "#EF4444");
  } else {
    starGrad.addColorStop(0, "#60A5FA");
    starGrad.addColorStop(0.52, "#C084FC");
    starGrad.addColorStop(1, "#F472B6");
  }
  ctx.fillStyle = starGrad;
  ctx.fill();
  ctx.lineWidth = 1.05;
  ctx.strokeStyle = "rgba(255, 255, 255, 0.94)";
  ctx.stroke();
}

function renderTakeoverCursorDataURL(scale: number): string {
  const pad = 4;
  const w = 32;
  const h = 32;
  const canvas = document.createElement("canvas");
  canvas.width = w * scale;
  canvas.height = h * scale;
  const ctx = canvas.getContext("2d");
  if (!ctx) return "";
  ctx.scale(scale, scale);
  ctx.translate(pad, pad);
  drawGeminiPointerShape(ctx, false);
  return canvas.toDataURL("image/png");
}

function buildTakeoverCursorCSS(): string {
  const png1x = renderTakeoverCursorDataURL(1);
  const png2x = renderTakeoverCursorDataURL(2);
  if (!png1x || !png2x) return "default";
  const imageSet = `-webkit-image-set(url("${png1x}") 1x, url("${png2x}") 2x) 4 4, default`;
  if (typeof CSS !== "undefined" && typeof CSS.supports === "function" && !CSS.supports("cursor", imageSet)) {
    return `url("${png1x}") 4 4, default`;
  }
  return imageSet;
}

function drawCursorTrajectory(
  ctx: CanvasRenderingContext2D,
  now: number,
  cssW: number,
  cssH: number
): void {
  if (humanControl || motionSegments.length === 0) return;

  ctx.save();
  ctx.lineCap = "round";
  ctx.lineJoin = "round";

  for (const seg of motionSegments) {
    let alpha = 1;
    if (seg.done) {
      const age = now - seg.arrivedAt;
      if (age >= seg.ttlMs) continue;
      const life = 1 - age / seg.ttlMs;
      alpha = life * life;
    }

    const x1 = seg.fromNx * cssW;
    const y1 = seg.fromNy * cssH;
    const x2 = seg.currentNx * cssW;
    const y2 = seg.currentNy * cssH;
    if (Math.hypot(x2 - x1, y2 - y1) < 1) continue;

    const lineAlpha = seg.drag ? alpha * 0.92 : alpha * 0.62;
    const lineWidth = seg.drag ? 2.8 : 1.9;

    ctx.beginPath();
    ctx.moveTo(x1, y1);
    ctx.lineTo(x2, y2);
    ctx.strokeStyle = `rgba(11, 12, 16, ${(lineAlpha * 0.36).toFixed(3)})`;
    ctx.lineWidth = lineWidth + 2;
    ctx.stroke();

    const grad = ctx.createLinearGradient(x1, y1, x2 + 0.5, y2 + 0.5);
    grad.addColorStop(0, `rgba(66, 133, 244, ${(lineAlpha * (seg.drag ? 0.95 : 0.3)).toFixed(3)})`);
    grad.addColorStop(0.54, `rgba(155, 114, 203, ${lineAlpha.toFixed(3)})`);
    grad.addColorStop(1, `rgba(217, 101, 112, ${lineAlpha.toFixed(3)})`);

    ctx.beginPath();
    ctx.moveTo(x1, y1);
    ctx.lineTo(x2, y2);
    ctx.strokeStyle = grad;
    ctx.lineWidth = lineWidth;
    ctx.stroke();

    if (seg.drag) {
      ctx.save();
      ctx.globalAlpha = alpha * 0.95;
      ctx.beginPath();
      ctx.arc(x1, y1, 4.2, 0, Math.PI * 2);
      ctx.fillStyle = "#4285F4";
      ctx.fill();
      ctx.lineWidth = 1.5;
      ctx.strokeStyle = "#FFFFFF";
      ctx.stroke();
      ctx.restore();
    }
  }

  ctx.restore();
}

function drawGeminiCuaCursor(
  ctx: CanvasRenderingContext2D,
  now: number,
  cssW: number,
  cssH: number
): void {
  if (humanControl || !agentCursor.visible || !agentCursor.hasPositioned) return;

  const s = controlState.toLowerCase();
  const activeTaskOrMove =
    hasActiveTask ||
    agentCursor.inFlight ||
    cursorQueue.length > 0 ||
    s === "thinking" ||
    s === "acting" ||
    s === "executing" ||
    highRisk.active;

  let opacity = 1;
  const fadeIn = Math.min(1, (now - agentCursor.bornAt) / 120);
  opacity *= fadeIn;

  if (!activeTaskOrMove) {
    const idleElapsed = now - agentCursor.lastActiveAt;
    if (idleElapsed > CURSOR_IDLE_HOLD_MS) {
      const fadeOut = 1 - (idleElapsed - CURSOR_IDLE_HOLD_MS) / CURSOR_FADE_OUT_MS;
      opacity *= Math.max(0, Math.min(1, fadeOut));
    } else {
      opacity *= 0.88;
    }
  }
  if (opacity <= 0.01) return;

  const x = agentCursor.nx * cssW;
  const y = agentCursor.ny * cssH;

  let scale = agentCursor.isDragging ? 0.90 : 1;
  const pressAge = now - agentCursor.pressedAt;
  if (pressAge >= 0 && pressAge < 200) {
    const p = pressAge / 200;
    scale *= 1 - 0.14 * Math.sin(p * Math.PI);
  }

  ctx.save();
  ctx.globalAlpha = opacity;
  ctx.translate(x, y);
  ctx.scale(scale, scale);
  drawGeminiPointerShape(ctx, agentCursor.risk);
  ctx.restore();
}

function setupCanvasOverlay(): void {
  const ctx = el.overlayCanvas.getContext("2d");
  if (!ctx) return;

  let cssW = 1;
  let cssH = 1;
  let hadDrawing = false;

  const resize = (): void => {
    const rect = el.viewportFrame.getBoundingClientRect();
    const dpr = Math.min(window.devicePixelRatio || 1, 2);
    cssW = Math.max(1, rect.width);
    cssH = Math.max(1, rect.height);
    const tw = Math.round(cssW * dpr);
    const th = Math.round(cssH * dpr);
    if (el.overlayCanvas.width !== tw || el.overlayCanvas.height !== th) {
      el.overlayCanvas.width = tw;
      el.overlayCanvas.height = th;
    }
    ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
  };

  resize();
  new ResizeObserver(resize).observe(el.viewportFrame);

  const render = (now: number): void => {
    if (highRisk.active && !highRisk.submitted) {
      const remaining = Math.max(0, highRisk.durationMs - (now - highRisk.startedAt));
      el.highRiskCountdown.textContent = `${(remaining / 1000).toFixed(1)}s`;
      if (remaining <= 0) {
        lockHighRiskSubmission();
        void rpc("ApproveHighRisk")
          .then(() => clearHighRisk())
          .catch((err) => {
            clearHighRisk();
            showError(`Approve failed: ${formatError(err)}`);
          });
      }
    }

    stepAgentCursor(now);

    const dragActive = canInjectDirectInput() && Boolean(viewportPress?.moved);
    const active =
      (!humanControl && agentCursor.visible && agentCursor.hasPositioned) ||
      (!humanControl && motionSegments.length > 0) ||
      rings.length > 0 ||
      pointAtCallout !== null ||
      dragActive;

    if (!active) {
      if (hadDrawing) {
        ctx.clearRect(0, 0, cssW, cssH);
        hadDrawing = false;
      }
      window.requestAnimationFrame(render);
      return;
    }

    ctx.clearRect(0, 0, cssW, cssH);
    hadDrawing = true;

    drawCursorTrajectory(ctx, now, cssW, cssH);

    for (let i = rings.length - 1; i >= 0; i--) {
      const r = rings[i];
      const age = now - r.bornAt;
      if (age >= RING_TTL_MS) {
        rings.splice(i, 1);
        continue;
      }
      const p = age / RING_TTL_MS;
      const eased = 1 - (1 - p) * (1 - p);
      const radius = 5 + eased * 18;
      const alpha = (1 - p) * 0.78;
      const cx = r.nx * cssW;
      const cy = r.ny * cssH;

      ctx.beginPath();
      ctx.arc(cx, cy, radius, 0, Math.PI * 2);
      if (r.variant === "risk") {
        ctx.strokeStyle = `rgba(239, 68, 68, ${alpha.toFixed(3)})`;
      } else if (r.variant === "human") {
        ctx.strokeStyle = `rgba(255, 255, 255, ${(alpha * 0.75).toFixed(3)})`;
      } else {
        const rg = ctx.createLinearGradient(cx - radius, cy - radius, cx + radius, cy + radius);
        rg.addColorStop(0, `rgba(66, 133, 244, ${alpha.toFixed(3)})`);
        rg.addColorStop(0.52, `rgba(155, 114, 203, ${alpha.toFixed(3)})`);
        rg.addColorStop(1, `rgba(217, 101, 112, ${alpha.toFixed(3)})`);
        ctx.strokeStyle = rg;
      }
      ctx.lineWidth = 1.8;
      ctx.stroke();
    }

    if (pointAtCallout) {
      const age = now - pointAtCallout.bornAt;
      if (age >= pointAtCallout.ttlMs) {
        pointAtCallout = null;
      } else {
        const fadeIn = Math.min(1, age / 140);
        const fadeOut = Math.min(1, (pointAtCallout.ttlMs - age) / 340);
        const alpha = Math.max(0, Math.min(fadeIn, fadeOut));
        const cx = pointAtCallout.nx * cssW;
        const cy = pointAtCallout.ny * cssH;

        ctx.save();
        ctx.globalAlpha = alpha;
        ctx.beginPath();
        ctx.arc(cx, cy, 15, 0, Math.PI * 2);
        ctx.strokeStyle = "rgba(255, 255, 255, 0.92)";
        ctx.lineWidth = 2;
        ctx.stroke();

        if (pointAtCallout.label) {
          ctx.font = `500 12px -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif`;
          const text = truncateText(pointAtCallout.label, 52);
          const tw = ctx.measureText(text).width;
          const bw = Math.ceil(tw + 20);
          const bh = 26;
          const bx = Math.min(Math.max(8, cx - bw / 2), Math.max(8, cssW - bw - 8));
          const by = cy - 24 - bh >= 8 ? cy - 24 - bh : Math.min(cssH - bh - 8, cy + 24);

          traceRoundedRect(ctx, bx, by, bw, bh, 7);
          ctx.fillStyle = "rgba(18, 19, 23, 0.94)";
          ctx.fill();
          ctx.strokeStyle = "rgba(255, 255, 255, 0.16)";
          ctx.lineWidth = 1;
          ctx.stroke();

          ctx.fillStyle = "#f3f4f6";
          ctx.textBaseline = "middle";
          ctx.fillText(text, bx + 10, by + bh / 2);
        }
        ctx.restore();
      }
    }

    if (dragActive && viewportPress) {
      ctx.save();
      ctx.beginPath();
      ctx.moveTo(viewportPress.startNx * cssW, viewportPress.startNy * cssH);
      ctx.lineTo(viewportPress.currNx * cssW, viewportPress.currNy * cssH);
      ctx.strokeStyle = "rgba(255, 255, 255, 0.45)";
      ctx.lineWidth = 1.25;
      ctx.setLineDash([4, 4]);
      ctx.stroke();
      ctx.restore();
    }

    drawGeminiCuaCursor(ctx, now, cssW, cssH);

    window.requestAnimationFrame(render);
  };

  window.requestAnimationFrame(render);
}

async function drainInputQueue(): Promise<void> {
  if (inputQueueRunning) return;
  inputQueueRunning = true;
  try {
    while (inputQueue.length > 0) {
      const next = inputQueue.shift()!;
      if (!canInjectDirectInput()) continue;
      if (next.kind === "scroll" && !next.dy && !next.dx) continue;
      try {
        await rpc("InjectInput", next);
      } catch {
      }
    }
  } finally {
    inputQueueRunning = false;
  }
}

function enqueueInjectInput(ev: HumanInputEvent): void {
  if (!canInjectDirectInput() || !window.mygo) return;

  if (ev.kind === "mouse_move") {
    if (inputQueue.some((i) => i.kind !== "mouse_move")) return;
    const last = inputQueue[inputQueue.length - 1];
    if (last && last.kind === "mouse_move") {
      inputQueue[inputQueue.length - 1] = ev;
    } else {
      inputQueue.push(ev);
    }
  } else if (ev.kind === "scroll") {
    const last = inputQueue[inputQueue.length - 1];
    if (last && last.kind === "scroll") {
      last.dy = (last.dy || 0) + (ev.dy || 0);
      last.dx = (last.dx || 0) + (ev.dx || 0);
      last.x = ev.x;
      last.y = ev.y;
    } else {
      inputQueue.push(ev);
    }
  } else if (ev.kind === "text") {
    const last = inputQueue[inputQueue.length - 1];
    if (last && last.kind === "text") {
      last.text = (last.text || "") + (ev.text || "");
    } else {
      inputQueue.push(ev);
    }
  } else {
    for (let i = inputQueue.length - 1; i >= 0; i--) {
      if (inputQueue[i].kind === "mouse_move") inputQueue.splice(i, 1);
    }
    inputQueue.push(ev);
  }

  void drainInputQueue();
}

function resolveComboBaseKey(e: KeyboardEvent): string | null {
  if (e.code === "Space") return "Space";
  if (SPECIAL_KEY_MAP[e.key]) return SPECIAL_KEY_MAP[e.key];
  if (e.key === " ") return "Space";
  if (/^F([1-9]|1[0-2])$/.test(e.key)) return e.key;
  if (e.metaKey || e.ctrlKey || e.altKey) {
    if (/^Key[A-Z]$/.test(e.code)) return e.code.slice(3).toLowerCase();
    if (/^Digit[0-9]$/.test(e.code)) return e.code.slice(5);
    if (CODE_PUNCTUATION_MAP[e.code]) return CODE_PUNCTUATION_MAP[e.code];
  }
  if (e.key.length === 1) return e.key.toLowerCase();
  return null;
}

function setupViewportInput(): void {
  const cancelPendingHover = (): void => {
    if (pendingMoveTimer !== undefined) {
      window.clearTimeout(pendingMoveTimer);
      pendingMoveTimer = undefined;
    }
    pendingMovePos = null;
  };

  const flushPendingMove = (): void => {
    pendingMoveTimer = undefined;
    if (!canInjectDirectInput() || viewportPress !== null || !pendingMovePos) {
      pendingMovePos = null;
      return;
    }
    const pos = pendingMovePos;
    pendingMovePos = null;
    lastMoveSentAt = performance.now();
    enqueueInjectInput({ kind: "mouse_move", x: pos.x, y: pos.y });
  };

  const flushPendingWheel = (): void => {
    pendingWheelTimer = undefined;
    if (!canInjectDirectInput() || !pendingWheelPos) {
      pendingWheelDy = 0;
      pendingWheelDx = 0;
      pendingWheelPos = null;
      return;
    }
    const dy = Math.round(pendingWheelDy);
    const dx = Math.round(pendingWheelDx);
    const pos = pendingWheelPos;
    pendingWheelDy = 0;
    pendingWheelDx = 0;
    pendingWheelPos = null;
    if (dy === 0 && dx === 0) return;
    lastWheelSentAt = performance.now();
    enqueueInjectInput({ kind: "scroll", x: pos.x, y: pos.y, dy, dx });
  };

  el.viewportFrame.addEventListener("contextmenu", (e) => {
    if (canInjectDirectInput()) {
      e.preventDefault();
    }
  });

  el.viewportFrame.addEventListener("pointerdown", (e) => {
    if (micNeedsGesture && inputMode === "voice" && !micActive) {
      void startMicStream(false);
    }
    if (!canInjectDirectInput()) return;
    if ((e.target as HTMLElement | null)?.closest("#permission-card")) return;
    if (e.button !== 0 && e.button !== 1 && e.button !== 2) return;

    e.preventDefault();
    el.viewportFrame.focus({ preventScroll: true });
    cancelPendingHover();

    const startDisplay = mapPointerToDisplay(e.clientX, e.clientY);
    const { nx: startNx, ny: startNy } = mapPointerToNormalized(e.clientX, e.clientY);
    const button: "left" | "right" | "middle" =
      e.button === 2 ? "right" : e.button === 1 ? "middle" : "left";

    const now = performance.now();
    if (
      button === lastDownButton &&
      now - lastDownAt <= 400 &&
      Math.hypot(e.clientX - lastDownX, e.clientY - lastDownY) <= 6
    ) {
      clickStreak = Math.min(clickStreak + 1, 3);
    } else {
      clickStreak = 1;
    }
    lastDownAt = now;
    lastDownX = e.clientX;
    lastDownY = e.clientY;
    lastDownButton = button;

    viewportPress = {
      pointerId: e.pointerId,
      startClientX: e.clientX,
      startClientY: e.clientY,
      startDisplay,
      startNx,
      startNy,
      currNx: startNx,
      currNy: startNy,
      button,
      clickCount: Math.max(e.detail || 0, clickStreak),
      moved: false,
    };
  });

  el.viewportFrame.addEventListener("pointermove", (e) => {
    if (!canInjectDirectInput()) return;

    if (viewportPress !== null) {
      if (viewportPress.pointerId !== e.pointerId) return;
      const { nx, ny } = mapPointerToNormalized(e.clientX, e.clientY);
      viewportPress.currNx = nx;
      viewportPress.currNy = ny;
      if (
        !viewportPress.moved &&
        Math.hypot(e.clientX - viewportPress.startClientX, e.clientY - viewportPress.startClientY) >
          DRAG_THRESHOLD_PX
      ) {
        viewportPress.moved = true;
      }
      return;
    }

    const pos = mapPointerToDisplay(e.clientX, e.clientY);
    const now = performance.now();
    const elapsed = now - lastMoveSentAt;
    if (elapsed >= MOVE_THROTTLE_MS) {
      cancelPendingHover();
      lastMoveSentAt = now;
      enqueueInjectInput({ kind: "mouse_move", x: pos.x, y: pos.y });
      return;
    }
    pendingMovePos = pos;
    if (pendingMoveTimer === undefined) {
      pendingMoveTimer = window.setTimeout(flushPendingMove, MOVE_THROTTLE_MS - elapsed);
    }
  });

  const finishPress = (e: PointerEvent): void => {
    if (!viewportPress || viewportPress.pointerId !== e.pointerId) return;
    const press = viewportPress;
    viewportPress = null;
    cancelPendingHover();
    if (!canInjectDirectInput()) return;

    const endDisplay = mapPointerToDisplay(e.clientX, e.clientY);
    if (!press.moved) {
      pushClickRing(press.startDisplay.x, press.startDisplay.y, "human");
      enqueueInjectInput({
        kind: "click",
        x: press.startDisplay.x,
        y: press.startDisplay.y,
        button: press.button,
        click_count: press.clickCount,
      });
    } else {
      pushClickRing(endDisplay.x, endDisplay.y, "human");
      enqueueInjectInput({
        kind: "drag",
        x: press.startDisplay.x,
        y: press.startDisplay.y,
        x2: endDisplay.x,
        y2: endDisplay.y,
        button: press.button,
      });
    }
  };

  el.viewportFrame.addEventListener("pointerup", finishPress);
  el.viewportFrame.addEventListener("pointercancel", () => {
    viewportPress = null;
  });
  el.viewportFrame.addEventListener("pointerleave", () => {
    if (viewportPress === null) cancelPendingHover();
  });

  el.viewportFrame.addEventListener(
    "wheel",
    (e) => {
      if (!canInjectDirectInput()) return;
      if ((e.target as HTMLElement | null)?.closest("#permission-card")) return;
      e.preventDefault();

      let rawDy = e.deltaY;
      let rawDx = e.deltaX;
      if (e.deltaMode === 1) {
        rawDy *= 20;
        rawDx *= 20;
      } else if (e.deltaMode === 2) {
        rawDy *= 400;
        rawDx *= 400;
      }

      pendingWheelDy += rawDy;
      pendingWheelDx += rawDx;
      pendingWheelPos = mapPointerToDisplay(e.clientX, e.clientY);

      const now = performance.now();
      const elapsed = now - lastWheelSentAt;
      if (elapsed >= WHEEL_THROTTLE_MS) {
        if (pendingWheelTimer !== undefined) {
          window.clearTimeout(pendingWheelTimer);
          pendingWheelTimer = undefined;
        }
        flushPendingWheel();
      } else if (pendingWheelTimer === undefined) {
        pendingWheelTimer = window.setTimeout(flushPendingWheel, WHEEL_THROTTLE_MS - elapsed);
      }
    },
    { passive: false }
  );

  el.viewportFrame.addEventListener("keydown", (e) => {
    if (!canInjectDirectInput() || e.isComposing) return;
    if (e.ctrlKey && !e.metaKey && !e.altKey && !e.shiftKey && (e.code === "Space" || e.key === " ")) {
      return;
    }
    if (e.altKey && !e.ctrlKey && !e.metaKey && !e.shiftKey && e.code === "KeyC") {
      return;
    }
    if (MODIFIER_ONLY_KEYS.has(e.key)) return;

    e.preventDefault();
    const hasCmdOrCtrl = e.metaKey || e.ctrlKey || e.altKey;
    if (!hasCmdOrCtrl && e.key.length === 1) {
      enqueueInjectInput({ kind: "text", text: e.key });
      return;
    }

    const base = resolveComboBaseKey(e);
    if (!base) return;
    const mods: string[] = [];
    if (e.metaKey) mods.push("Cmd");
    if (e.ctrlKey) mods.push("Ctrl");
    if (e.altKey) mods.push("Alt");
    if (e.shiftKey) mods.push("Shift");
    mods.push(base);
    enqueueInjectInput({ kind: "key_down", key: mods.join("+") });
  });
}

async function toggleHumanTakeover(): Promise<void> {
  el.takeoverBtn.disabled = true;
  el.activeResumeBtn.disabled = true;
  try {
    if (!humanControl) {
      flushAudioPlayback();
      clearHighRisk();
    }
    const snap = await rpc<StatusSnapshot>("ToggleHumanControl");
    applyStatusSnapshot(snap);
    if (humanControl) {
      el.viewportFrame.focus({ preventScroll: true });
    }
  } catch (err) {
    showError(`Takeover failed: ${formatError(err)}`);
  } finally {
    el.takeoverBtn.disabled = false;
    el.activeResumeBtn.disabled = false;
  }
}

function setupControls(): void {
  el.inputModeBtn.addEventListener("click", () => {
    void setInputMode(inputMode === "voice" ? "text" : "voice");
  });

  el.voiceStrip.addEventListener("click", () => {
    void toggleMicStream();
  });

  el.takeoverBtn.addEventListener("click", () => {
    void toggleHumanTakeover();
  });

  el.activeResumeBtn.addEventListener("click", (e) => {
    e.stopPropagation();
    if (humanControl) {
      void toggleHumanTakeover();
    }
  });

  el.aiSpeechBtn.addEventListener("click", () => {
    void toggleAiSpeechReply();
  });

  el.stopBtn.addEventListener("click", async () => {
    el.stopBtn.disabled = true;
    try {
      flushAudioPlayback();
      const snap = await rpc<StatusSnapshot>("StopTask");
      applyStatusSnapshot(snap);
    } catch (err) {
      showError(`Stop failed: ${formatError(err)}`);
    } finally {
      el.stopBtn.disabled = false;
    }
  });

  el.activeHead.addEventListener("click", (e) => {
    if ((e.target as HTMLElement | null)?.closest("#active-dismiss-btn")) return;
    if (!activeItem || activeItem.kind !== "turn") return;
    const hasDetailLines =
      Boolean(activeItem.thought) ||
      activeItem.actions.length > 1 ||
      Boolean(activeItem.frameStatus);
    if (!hasDetailLines) return;
    activeItem.expanded = !activeItem.expanded;
    renderActiveCard();
  });

  el.activeDismissBtn.addEventListener("click", (e) => {
    e.stopPropagation();
    activeItem = null;
    renderActiveCard();
  });

  el.textInput.addEventListener("input", () => {
    el.textSendBtn.hidden = el.textInput.value.trim().length === 0;
  });

  el.textInput.addEventListener("compositionstart", () => {
    commandComposing = true;
  });
  el.textInput.addEventListener("compositionend", () => {
    commandComposing = false;
    commandCompositionEndedAt = performance.now();
  });
  el.textInput.addEventListener("blur", () => {
    commandComposing = false;
  });
  el.textInput.addEventListener("keydown", (e) => {
    if (
      e.key === "Enter" &&
      (e.isComposing ||
        e.keyCode === 229 ||
        commandComposing ||
        performance.now() - commandCompositionEndedAt < 80)
    ) {
      e.preventDefault();
    }
  });

  el.textForm.addEventListener("submit", async (e) => {
    e.preventDefault();
    const text = el.textInput.value.trim();
    if (!text) return;
    ensurePlaybackContext();
    el.textInput.value = "";
    el.textSendBtn.hidden = true;
    pendingUserMessages.push(text);
    setActiveMessage("YOU", "neutral", text);
    try {
      await rpc("SubmitOrSteer", text);
    } catch (err) {
      const idx = pendingUserMessages.lastIndexOf(text);
      if (idx !== -1) pendingUserMessages.splice(idx, 1);
      if (el.textInput.value === "") {
        el.textInput.value = text;
        el.textSendBtn.hidden = false;
      }
      showError(`Send failed: ${formatError(err)}`);
    }
  });

  el.errorCloseBtn.addEventListener("click", () => {
    showError("");
  });

  el.vddCloseBtn.addEventListener("click", () => {
    saveVddDismissed();
    renderPermissionsAndVdd();
  });

  el.vddInstallBtn.addEventListener("click", async () => {
    if (el.vddInstallBtn.disabled) return;
    el.vddInstallBtn.disabled = true;
    el.vddInstallBtn.dataset.busy = "1";
    el.vddInstallBtn.textContent = "Installing…";
    try {
      const snap = await rpc<StatusSnapshot>("InstallVirtualDisplay");
      showError("");
      applyStatusSnapshot(snap);
      if (snap.display?.virtual || snap.vdd?.active) {
        showToast("Virtual display enabled");
      } else {
        showToast("Driver installed. Restart HachimiLive if virtual display is not yet active.", true);
      }
    } catch (err) {
      showError(formatError(err));
    } finally {
      delete el.vddInstallBtn.dataset.busy;
      renderPermissionsAndVdd();
    }
  });

  el.permScreenBtn.addEventListener("click", async () => {
    el.permScreenBtn.disabled = true;
    try {
      const snap = await rpc<StatusSnapshot>("OpenPermissionSettings", "screen");
      applyStatusSnapshot(snap);
    } catch (err) {
      showError(formatError(err));
    } finally {
      el.permScreenBtn.disabled = false;
    }
  });

  el.permAxBtn.addEventListener("click", async () => {
    el.permAxBtn.disabled = true;
    try {
      const snap = await rpc<StatusSnapshot>("OpenPermissionSettings", "accessibility");
      applyStatusSnapshot(snap);
    } catch (err) {
      showError(formatError(err));
    } finally {
      el.permAxBtn.disabled = false;
    }
  });

  el.permRetryBtn.addEventListener("click", async () => {
    el.permRetryBtn.disabled = true;
    const prev = el.permRetryBtn.textContent;
    el.permRetryBtn.textContent = "Checking…";
    try {
      const snap = await rpc<StatusSnapshot>("RetryDisplayInit");
      applyStatusSnapshot(snap);
      if (!snap.error) showError("");
      if (screenGranted && !streamLive) startStreamLoop(true);
    } catch (err) {
      showError(formatError(err));
    } finally {
      el.permRetryBtn.textContent = prev;
      el.permRetryBtn.disabled = false;
    }
  });

  el.highRiskApprove.addEventListener("click", async () => {
    if (!highRisk.active || highRisk.submitted) return;
    lockHighRiskSubmission();
    try {
      await rpc("ApproveHighRisk");
      clearHighRisk();
    } catch (err) {
      clearHighRisk();
      showError(`Approve failed: ${formatError(err)}`);
    }
  });

  el.highRiskReject.addEventListener("click", async () => {
    if (!highRisk.active || highRisk.submitted) return;
    lockHighRiskSubmission();
    try {
      await rpc("RejectHighRisk");
      clearHighRisk();
    } catch (err) {
      clearHighRisk();
      showError(`Cancel failed: ${formatError(err)}`);
    }
  });

  document.addEventListener("keydown", async (e) => {
    if (e.isComposing) return;

    if (
      e.ctrlKey &&
      !e.metaKey &&
      !e.altKey &&
      !e.shiftKey &&
      (e.code === "Space" || e.key === " ") &&
      !e.repeat
    ) {
      if (document.activeElement === el.textInput) return;
      e.preventDefault();
      void toggleMicStream();
      return;
    }

    if (e.altKey && !e.ctrlKey && !e.metaKey && !e.shiftKey && e.code === "KeyC" && !e.repeat) {
      e.preventDefault();
      void toggleHumanTakeover();
      return;
    }

    if (e.key === "Escape") {
      if (highRisk.active && !highRisk.submitted) {
        e.preventDefault();
        lockHighRiskSubmission();
        try {
          await rpc("RejectHighRisk");
          clearHighRisk();
        } catch (err) {
          clearHighRisk();
          showError(`Cancel failed: ${formatError(err)}`);
        }
        return;
      }
      if (humanControl && document.activeElement !== el.viewportFrame && document.activeElement !== el.textInput) {
        e.preventDefault();
        void toggleHumanTakeover();
        return;
      }
      if (activeItem && !hasActiveTask && document.activeElement !== el.textInput) {
        e.preventDefault();
        activeItem = null;
        renderActiveCard();
      }
    }
  });
}

async function boot(): Promise<void> {
  el.viewportFrame.style.setProperty("--takeover-cursor", buildTakeoverCursorCSS());
  renderCommandBar();
  renderActiveCard();
  setupStream();
  setupCanvasOverlay();
  setupViewportInput();
  setupControls();

  if (window.mygo) {
    window.mygo.on<OrchestratorEvent>("hachimi:event", handleOrchestratorEvent);
    try {
      await fetchStatusSnapshot();
    } catch (err) {
      showError(`Status error: ${formatError(err)}`);
    }
  }

  void startMicStream(true);
}

void boot();

export {};
