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

interface ModelOption {
  id: string;
  label: string;
}

interface StatusSnapshot {
  state?: string;
  control_state?: string;
  platform?: string;
  human_control?: boolean;
  driver_ready?: boolean;
  display?: DisplaySnapshot;
  permissions?: PermissionSnapshot;
  ax_trusted?: boolean;
  screen_capture_granted?: boolean;
  models?: ModelOption[];
  available_models?: ModelOption[];
  selected_model?: string;
  live_connected?: boolean;
  live_mode?: LiveMode;
  frame_epoch?: number;
  has_active_task?: boolean;
  active_task?: string;
  vdd?: VddSnapshot;
  error?: string;
}

interface RawWindowInfo {
  window_id?: number;
  WindowID?: number;
  windowId?: number;
  pid?: number;
  PID?: number;
  app_name?: string;
  AppName?: string;
  appName?: string;
  title?: string;
  Title?: string;
  on_virtual?: boolean;
  on_virtual_display?: boolean;
  OnVirtual?: boolean;
  onVirtual?: boolean;
  thumbnail_b64?: string;
  ThumbnailB64?: string;
  thumbnailB64?: string;
}

interface NormalizedWindow {
  id: number;
  pid: number;
  appName: string;
  title: string;
  onVirtual: boolean;
  thumbnailB64: string;
}

interface HumanInputEvent {
  kind:
    | "click"
    | "drag"
    | "mouse_down"
    | "mouse_up"
    | "mouse_move"
    | "scroll"
    | "key_down"
    | "text"
    | "enter_portal"
    | "exit_portal";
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
  prompt_tokens?: number;
  response_tokens?: number;
  video_frames?: number;
  audio_bytes_out?: number;
  has_active_task?: boolean;
  active_task?: string;
  portal_active?: boolean;
  portal_pressed?: boolean;
}

type ClickRingVariant = "agent" | "human" | "risk";

interface ClickRing {
  x: number;
  y: number;
  bornAt: number;
  variant: ClickRingVariant;
}

interface PointAtCallout {
  nx: number;
  ny: number;
  label: string;
  bornAt: number;
  ttlMs: number;
}

interface AgentWaypoint {
  nx: number;
  ny: number;
  risk: boolean;
  pulse: boolean;
  dragFromNx?: number;
  dragFromNy?: number;
  minAt: number;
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
  x: number;
  y: number;
  action: string;
  reason: string;
}

interface WindowDragState {
  win: NormalizedWindow;
  pointerId: number;
  startX: number;
  startY: number;
  active: boolean;
  cardEl: HTMLElement;
  ghostEl: HTMLElement | null;
  overViewport: boolean;
}

interface ActiveVoiceBubble {
  role: "user" | "agent";
  rawText: string;
  bodyEl: HTMLElement;
  updatedAt: number;
}

type WorkletMessage =
  | { type: "level"; rms: number }
  | { type: "chunk"; pcm: ArrayBuffer; rms: number };

const HIGH_RISK_DURATION_MS = 2500;
const MAX_TRANSCRIPT_BLOCKS = 140;
const RING_TTL_MS = 460;
const POINT_AT_TTL_MS = 3500;
const MOVE_THROTTLE_MS = 80;
const WHEEL_THROTTLE_MS = 80;
const DRAG_THRESHOLD_PX = 6;
const VAD_ONSET_RMS = 0.022;
const VAD_SUSTAIN_RMS = 0.014;
const VAD_SILENCE_MS = 900;
const VAD_SPEAKING_HOLD_MS = 260;
const MAX_INFLIGHT_AUDIO_CHUNKS = 8;

const IDLE_INPUT_PLACEHOLDER = "Enter an instruction, or press Ctrl+Space to talk…";
const LISTENING_INPUT_PLACEHOLDER = "Listening… speak freely or type to steer";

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
    if (!input || input.length === 0) {
      return true;
    }
    const channel = input[0];
    if (!channel || channel.length === 0) {
      return true;
    }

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

const MODIFIER_ONLY_KEYS = new Set([
  "Meta",
  "Control",
  "Alt",
  "Shift",
  "CapsLock",
  "Process",
]);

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
  statusDot: document.getElementById("status-dot") as HTMLElement,
  statusText: document.getElementById("status-text") as HTMLElement,
  livePill: document.getElementById("live-pill") as HTMLElement,
  livePillTag: document.getElementById("live-pill-tag") as HTMLElement,
  livePillSep: document.getElementById("live-pill-sep") as HTMLElement,
  livePhase: document.getElementById("live-phase") as HTMLElement,
  liveLatency: document.getElementById("live-latency") as HTMLElement,
  modeSilentBtn: document.getElementById("mode-silent-btn") as HTMLButtonElement,
  modeVoiceBtn: document.getElementById("mode-voice-btn") as HTMLButtonElement,
  modelSelect: document.getElementById("model-select") as HTMLSelectElement,
  windowShelfBtn: document.getElementById("window-shelf-btn") as HTMLButtonElement,
  windowShelf: document.getElementById("window-shelf") as HTMLElement,
  windowRefreshBtn: document.getElementById("window-refresh-btn") as HTMLButtonElement,
  windowShelfCloseBtn: document.getElementById("window-shelf-close-btn") as HTMLButtonElement,
  windowShelfList: document.getElementById("window-shelf-list") as HTMLElement,
  stopTaskBtn: document.getElementById("stop-task-btn") as HTMLButtonElement,
  takeoverBtn: document.getElementById("takeover-btn") as HTMLButtonElement,
  transcriptToggleBtn: document.getElementById("transcript-toggle-btn") as HTMLButtonElement,
  transcriptPanel: document.getElementById("transcript-panel") as HTMLElement,
  transcriptList: document.getElementById("transcript-list") as HTMLElement,
  transcriptClearBtn: document.getElementById("transcript-clear-btn") as HTMLButtonElement,
  errorBanner: document.getElementById("error-banner") as HTMLElement,
  errorBannerText: document.getElementById("error-banner-text") as HTMLElement,
  errorBannerClose: document.getElementById("error-banner-close") as HTMLButtonElement,
  vddBanner: document.getElementById("vdd-banner") as HTMLElement,
  vddBannerText: document.getElementById("vdd-banner-text") as HTMLElement,
  vddInstallBtn: document.getElementById("vdd-install-btn") as HTMLButtonElement,
  vddBannerClose: document.getElementById("vdd-banner-close") as HTMLButtonElement,
  viewportFrame: document.getElementById("viewport-frame") as HTMLElement,
  viewportCanvas: document.getElementById("viewport-canvas") as HTMLCanvasElement,
  overlayCanvas: document.getElementById("overlay-canvas") as HTMLCanvasElement,
  viewportPlaceholder: document.getElementById("viewport-placeholder") as HTMLElement,
  placeholderWaiting: document.getElementById("placeholder-waiting") as HTMLElement,
  permissionCard: document.getElementById("permission-card") as HTMLElement,
  permScreenStatus: document.getElementById("perm-screen-status") as HTMLElement,
  permAxStatus: document.getElementById("perm-ax-status") as HTMLElement,
  permScreenBtn: document.getElementById("perm-screen-btn") as HTMLButtonElement,
  permAxBtn: document.getElementById("perm-ax-btn") as HTMLButtonElement,
  permNote: document.getElementById("perm-note") as HTMLElement,
  permRetryBtn: document.getElementById("perm-retry-btn") as HTMLButtonElement,
  hudToast: document.getElementById("hud-toast") as HTMLElement,
  hudThought: document.getElementById("hud-thought") as HTMLElement,
  hudThoughtDot: document.getElementById("hud-thought-dot") as HTMLElement,
  hudThoughtText: document.getElementById("hud-thought-text") as HTMLElement,
  highRiskCard: document.getElementById("high-risk-card") as HTMLElement,
  highRiskCountdown: document.getElementById("high-risk-countdown") as HTMLElement,
  highRiskAction: document.getElementById("high-risk-action") as HTMLElement,
  highRiskReason: document.getElementById("high-risk-reason") as HTMLElement,
  highRiskReject: document.getElementById("high-risk-reject") as HTMLButtonElement,
  highRiskApprove: document.getElementById("high-risk-approve") as HTMLButtonElement,
  commandForm: document.getElementById("command-form") as HTMLFormElement,
  micBtn: document.getElementById("mic-btn") as HTMLButtonElement,
  commandInput: document.getElementById("command-input") as HTMLInputElement,
};

let controlState = "idle";
let humanControl = false;
let hasActiveTask = false;
let liveConnected = false;
let liveMode: LiveMode = "silent";
let latestLatencyMs = 0;
let currentFrameEpoch = 0;
let eventSeq = 0;

let portalActive = false;
let portalEnterInFlight = false;
let portalAttemptGen = 0;
let portalCooldownUntil = 0;

let displayWidth = 1280;
let displayHeight = 800;
let driverReady = false;
let hostPlatform = /windows/i.test(navigator.userAgent)
  ? "windows"
  : /macintosh|mac os x/i.test(navigator.userAgent)
    ? "darwin"
    : "";
let displayVirtual = false;
let vddState: VddSnapshot | null = null;
let vddBannerDismissed = false;
let screenGranted = false;
let axTrusted = false;
let transcriptCollapsed = false;
let initialShelfAutoChecked = false;
let hudToastTimer: number | undefined;
let hudCaptionClearTimer: number | undefined;

let streamLive = false;
let streamLastSeq = 0;
let streamAbort: AbortController | null = null;
let streamGeneration = 0;
let renderedModelKey = "";
let lastCursor = { x: 0.5, y: 0.5 };
let dragState: WindowDragState | null = null;
let refreshWindowsGen = 0;
let lastVirtualWindowCount = 0;
const movingWindowIds = new Set<number>();
let commandComposing = false;
let commandCompositionEndedAt = 0;

let viewportPress: ViewportPressState | null = null;
const inputQueue: HumanInputEvent[] = [];
let inputQueueRunning = false;
let lastDownAt = 0;
let lastDownX = 0;
let lastDownY = 0;
let lastDownButton: "left" | "right" | "middle" = "left";
let clickStreak = 1;
let lastMoveSentAt = 0;
let pendingMoveTimer: number | undefined;
let pendingMovePos: { x: number; y: number } | null = null;
let lastWheelSentAt = 0;
let pendingWheelTimer: number | undefined;
let pendingWheelDy = 0;
let pendingWheelDx = 0;
let pendingWheelPos: { x: number; y: number } | null = null;
let lastInputErrorAt = 0;

let currentTurnNumber = 0;
let currentTurnItemsEl: HTMLElement | null = null;
let activeVoiceBubble: ActiveVoiceBubble | null = null;
let lastRenderedNoteKey = "";
let lastRenderedActionKey = "";
const pendingUserMessages: string[] = [];

const rings: ClickRing[] = [];
let pointAtCallout: PointAtCallout | null = null;

const portalCursor = {
  visible: false,
  nx: 0.5,
  ny: 0.5,
  pressed: false,
};

const agentCursor = {
  visible: false,
  nx: 0.5,
  ny: 0.5,
  targetNx: 0.5,
  targetNy: 0.5,
  pressedUntil: 0,
  risk: false,
  dragFromNx: null as number | null,
  dragFromNy: null as number | null,
  dragTraceUntil: 0,
};

const agentWaypoints: AgentWaypoint[] = [];
let lastScheduledCursor = { nx: -1, ny: -1, at: 0, action: "" };

const highRisk: HighRiskState = {
  active: false,
  submitted: false,
  startedAt: 0,
  durationMs: HIGH_RISK_DURATION_MS,
  x: 0.5,
  y: 0.5,
  action: "",
  reason: "",
};

let micActive = false;
let micTransitioning = false;
let micSessionGen = 0;
let micStream: MediaStream | null = null;
let micAudioCtx: AudioContext | null = null;
let micSourceNode: MediaStreamAudioSourceNode | null = null;
let micWorkletNode: AudioWorkletNode | null = null;
let micMuteGainNode: GainNode | null = null;
let micWorkletUrl: string | null = null;
let inFlightAudioChunks = 0;

let vadSpeaking = false;
let vadTurnHasSpeech = false;
let vadOnsetFrames = 0;
let vadLastSpeechAt = 0;
let vadWatchdogTimer: number | undefined;

let playbackCtx: AudioContext | null = null;
let nextPlayTime = 0;
const scheduledSources = new Set<AudioBufferSourceNode>();

function rpc<T = unknown>(method: string, ...args: unknown[]): Promise<T> {
  if (!window.mygo) {
    return Promise.reject(new Error("MyGo runtime bridge unavailable"));
  }
  return window.mygo.call<T>(`HachimiService.${method}`, ...args);
}

function formatError(err: unknown): string {
  if (err instanceof Error && err.message) {
    return err.message;
  }
  if (typeof err === "string") {
    return err;
  }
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

function showError(message: string): void {
  const prevHidden = el.errorBanner.hidden;
  if (!message) {
    el.errorBanner.hidden = true;
  } else {
    el.errorBannerText.textContent = message;
    el.errorBanner.hidden = false;
  }
  if (el.errorBanner.hidden !== prevHidden) {
    exitPortalOnLayoutChange();
  }
}

function showToast(text: string, isError = false): void {
  el.hudToast.textContent = text;
  el.hudToast.classList.toggle("hud-toast--err", isError);
  el.hudToast.hidden = false;
  if (hudToastTimer !== undefined) {
    window.clearTimeout(hudToastTimer);
  }
  hudToastTimer = window.setTimeout(() => {
    el.hudToast.hidden = true;
  }, isError ? 3400 : 1900);
}

function isHumanState(state: string): boolean {
  return state.toLowerCase() === "human_active";
}

function isIdleState(state: string): boolean {
  const s = state.toLowerCase();
  return s === "" || s === "idle" || s === "done" || s === "stopped";
}

function isRiskState(state: string): boolean {
  const s = state.toLowerCase();
  return s === "awaiting_approval" || s.includes("approval") || s.includes("risk") || s.includes("confirm");
}

function isPausedState(state: string): boolean {
  return state.toLowerCase().includes("pause");
}

function isPlayingAgentAudio(): boolean {
  return scheduledSources.size > 0;
}

function resolveLivePhase(): string {
  const s = controlState.toLowerCase();
  if (isRiskState(s) || highRisk.active) return "Confirm";
  if (humanControl || s === "human_active") return "Takeover";
  if (vadSpeaking) return "Listening";
  if (s === "acting" || s === "executing") return "Acting";
  if (isPlayingAgentAudio()) return "Speaking";
  if (s === "thinking") return "Thinking";
  if (s === "connecting") return "Connecting";
  if (s === "paused") return "Paused";
  if (micActive) return "Listening";
  return "Watching";
}

function renderLiveTelemetry(): void {
  const isConnecting = !liveConnected && controlState.toLowerCase() === "connecting";
  el.livePill.classList.toggle("live-pill--connected", liveConnected);
  el.livePill.classList.toggle("live-pill--connecting", isConnecting);

  if (liveConnected) {
    el.livePillTag.textContent = "LIVE";
    el.livePillSep.hidden = false;
    el.livePhase.hidden = false;
    el.livePhase.textContent = resolveLivePhase();
    if (latestLatencyMs > 0) {
      el.liveLatency.hidden = false;
      el.liveLatency.textContent = `${latestLatencyMs}ms`;
    } else {
      el.liveLatency.hidden = true;
    }
  } else if (isConnecting) {
    el.livePillTag.textContent = "CONNECTING";
    el.livePillSep.hidden = true;
    el.livePhase.hidden = true;
    el.liveLatency.hidden = true;
  } else {
    el.livePillTag.textContent = micActive ? "LISTENING" : "STANDBY";
    el.livePillSep.hidden = true;
    el.livePhase.hidden = true;
    if (latestLatencyMs > 0) {
      el.liveLatency.hidden = false;
      el.liveLatency.textContent = `${latestLatencyMs}ms`;
    } else {
      el.liveLatency.hidden = true;
    }
  }
}

function renderLiveMode(): void {
  const isVoice = liveMode === "voice";
  el.modeSilentBtn.classList.toggle("mode-btn--active", !isVoice);
  el.modeSilentBtn.setAttribute("aria-pressed", String(!isVoice));
  el.modeVoiceBtn.classList.toggle("mode-btn--active", isVoice);
  el.modeVoiceBtn.setAttribute("aria-pressed", String(isVoice));
}

function renderHeaderStatus(): void {
  el.statusDot.className = "status-dot";
  if (!driverReady) {
    el.statusDot.classList.add("status-dot--err");
    el.statusText.textContent = "Not ready";
  } else if (!screenGranted) {
    el.statusDot.classList.add("status-dot--err");
    el.statusText.textContent = "Permission required";
  } else if (!axTrusted) {
    el.statusDot.classList.add("status-dot--warn");
    el.statusText.textContent = "Permission required";
  } else if (isRiskState(controlState) || highRisk.active) {
    el.statusDot.classList.add("status-dot--err");
    el.statusText.textContent = "Confirm action";
  } else if (humanControl) {
    el.statusDot.classList.add("status-dot--warn");
    el.statusText.textContent = "Human control";
  } else if (isPausedState(controlState)) {
    el.statusDot.classList.add("status-dot--warn");
    el.statusText.textContent = "Paused";
  } else if (!isIdleState(controlState) && controlState.toLowerCase() !== "watching") {
    el.statusDot.classList.add("status-dot--ok");
    el.statusText.textContent = `${displayWidth}×${displayHeight}`;
  } else {
    el.statusDot.classList.add("status-dot--ok");
    el.statusText.textContent = `${displayWidth}×${displayHeight}`;
  }
  renderLiveTelemetry();
}

function ensurePlaybackContext(): AudioContext | null {
  if (!playbackCtx) {
    const Ctor = window.AudioContext || (window as unknown as { webkitAudioContext?: typeof AudioContext }).webkitAudioContext;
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
    syncControlButtons();
    renderLiveTelemetry();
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
      syncControlButtons();
      renderLiveTelemetry();
    }
  };

  const now = ctx.currentTime;
  const startAt = nextPlayTime > now ? nextPlayTime : now + 0.012;
  nextPlayTime = startAt + audioBuf.duration;
  src.start(startAt);

  if (wasEmpty) {
    syncControlButtons();
    renderLiveTelemetry();
  }
}

function syncMicVisualState(): void {
  el.micBtn.setAttribute("aria-pressed", String(micActive));
  el.micBtn.classList.toggle("mic-btn--active", micActive && !vadSpeaking);
  el.micBtn.classList.toggle("mic-btn--speaking", micActive && vadSpeaking);
  el.commandForm.classList.toggle("command-dock--listening", micActive);
  el.commandInput.placeholder = micActive ? LISTENING_INPUT_PLACEHOLDER : IDLE_INPUT_PLACEHOLDER;
  if (!micActive) {
    el.micBtn.style.setProperty("--mic-level", "0");
  }
}

function processMicRms(rms: number): void {
  if (!micActive) return;
  const now = performance.now();
  const visualLevel = Math.min(1, Math.pow(Math.max(0, rms - 0.004) / 0.13, 0.65));
  el.micBtn.style.setProperty("--mic-level", visualLevel.toFixed(3));

  if (!vadTurnHasSpeech) {
    if (rms >= VAD_ONSET_RMS) {
      vadOnsetFrames += 1;
      if (vadOnsetFrames >= 2) {
        vadTurnHasSpeech = true;
        vadSpeaking = true;
        vadLastSpeechAt = now;
        flushAudioPlayback();
        syncMicVisualState();
        renderLiveTelemetry();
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
      syncMicVisualState();
      renderLiveTelemetry();
    }
    return;
  }

  const silenceElapsed = now - vadLastSpeechAt;
  if (vadSpeaking && silenceElapsed >= VAD_SPEAKING_HOLD_MS) {
    vadSpeaking = false;
    syncMicVisualState();
    renderLiveTelemetry();
  }

  if (silenceElapsed >= VAD_SILENCE_MS) {
    vadTurnHasSpeech = false;
    vadSpeaking = false;
    vadOnsetFrames = 0;
    syncMicVisualState();
    renderLiveTelemetry();
    void rpc("EndAudioTurn").catch(() => {});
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

  teardownMicHardware();
  syncMicVisualState();
  renderLiveTelemetry();

  if (wasActive && sendEndTurn && window.mygo) {
    await rpc("EndAudioTurn").catch(() => {});
  }
}

async function startMicStream(): Promise<void> {
  if (micActive || micTransitioning) return;
  if (!navigator.mediaDevices || typeof navigator.mediaDevices.getUserMedia !== "function") {
    showToast("Microphone input is not supported in this WebView", true);
    return;
  }

  micTransitioning = true;
  el.micBtn.disabled = true;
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
      if (liveMode !== "voice") {
        await rpc("SetLiveMode", "voice");
        if (gen !== micSessionGen) {
          for (const track of stream.getTracks()) track.stop();
          return;
        }
        liveMode = "voice";
        renderLiveMode();
      }
      await rpc("StartVoiceStream");
      if (gen !== micSessionGen) {
        for (const track of stream.getTracks()) track.stop();
        return;
      }
    } else {
      liveMode = "voice";
      renderLiveMode();
    }

    const Ctor = window.AudioContext || (window as unknown as { webkitAudioContext?: typeof AudioContext }).webkitAudioContext;
    if (!Ctor) {
      throw new Error("WebAudio AudioContext unavailable");
    }

    const ctx = new Ctor();
    if (!ctx.audioWorklet) {
      void ctx.close().catch(() => {});
      throw new Error("AudioWorklet unavailable in this WebView");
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
        if (inFlightAudioChunks >= MAX_INFLIGHT_AUDIO_CHUNKS) {
          return;
        }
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
    vadSpeaking = false;
    vadTurnHasSpeech = false;
    vadOnsetFrames = 0;

    vadWatchdogTimer = window.setInterval(() => {
      if (!micActive || !vadTurnHasSpeech) return;
      const elapsed = performance.now() - vadLastSpeechAt;
      if (elapsed >= VAD_SILENCE_MS) {
        vadTurnHasSpeech = false;
        vadSpeaking = false;
        vadOnsetFrames = 0;
        syncMicVisualState();
        renderLiveTelemetry();
        if (window.mygo) {
          void rpc("EndAudioTurn").catch(() => {});
        }
      }
    }, 150);

    syncMicVisualState();
    renderLiveTelemetry();
    showToast("Microphone live");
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
    syncMicVisualState();
    renderLiveTelemetry();

    const name = err instanceof DOMException ? err.name : "";
    if (name === "NotAllowedError" || name === "PermissionDeniedError") {
      showToast("Microphone permission denied", true);
    } else if (name === "NotFoundError" || name === "DevicesNotFoundError") {
      showToast("No microphone hardware detected", true);
    } else {
      showToast(`Microphone error: ${formatError(err)}`, true);
    }
  } finally {
    micTransitioning = false;
    el.micBtn.disabled = false;
  }
}

async function toggleMicStream(): Promise<void> {
  if (micTransitioning) return;
  if (micActive) {
    await stopMicStream(true);
    showToast("Microphone muted");
  } else {
    await startMicStream();
  }
}

async function switchLiveMode(target: LiveMode): Promise<void> {
  if (liveMode === target && !micActive) return;
  ensurePlaybackContext();
  el.modeSilentBtn.disabled = true;
  el.modeVoiceBtn.disabled = true;
  const prevMode = liveMode;
  try {
    if (target === "silent") {
      if (micActive) {
        await stopMicStream(true);
      }
      flushAudioPlayback();
    }
    liveMode = target;
    renderLiveMode();
    if (window.mygo) {
      const snapSeq = eventSeq;
      const res = await rpc("SetLiveMode", target);
      await syncStatusOrRefresh(res, snapSeq);
    }
    showToast(target === "voice" ? "Voice co-pilot mode" : "Silent fast-actuator mode");
  } catch (err) {
    liveMode = prevMode;
    renderLiveMode();
    showError(`Failed to set mode: ${formatError(err)}`);
  } finally {
    el.modeSilentBtn.disabled = false;
    el.modeVoiceBtn.disabled = false;
  }
}

function resetInputInjectionState(): void {
  if (pendingMoveTimer !== undefined) {
    window.clearTimeout(pendingMoveTimer);
    pendingMoveTimer = undefined;
  }
  pendingMovePos = null;
  if (pendingWheelTimer !== undefined) {
    window.clearTimeout(pendingWheelTimer);
    pendingWheelTimer = undefined;
  }
  pendingWheelDy = 0;
  pendingWheelDx = 0;
  pendingWheelPos = null;
  inputQueue.length = 0;
  if (viewportPress !== null) {
    try {
      if (el.viewportFrame.hasPointerCapture(viewportPress.pointerId)) {
        el.viewportFrame.releasePointerCapture(viewportPress.pointerId);
      }
    } catch {
    }
    viewportPress = null;
  }
}

function clearPortalState(withCooldown = false): void {
  portalAttemptGen += 1;
  portalActive = false;
  portalCursor.visible = false;
  portalCursor.pressed = false;
  el.viewportFrame.classList.remove("viewport-frame--portal");
  if (withCooldown) {
    portalCooldownUntil = performance.now() + 220;
  }
}

function exitPortalOnLayoutChange(): void {
  if (!portalActive && !portalEnterInFlight) return;
  if (portalActive) {
    void rpc("InjectInput", { kind: "exit_portal" }).catch(() => {});
  }
  clearPortalState(true);
}

function syncControlButtons(): void {
  el.stopTaskBtn.hidden = !hasActiveTask && !isPlayingAgentAudio();
  el.takeoverBtn.textContent = humanControl
    ? hasActiveTask
      ? "Resume AI"
      : "Exit Control"
    : "Take Control";
  el.takeoverBtn.classList.toggle("tool-btn--active", humanControl);
}

function applyControlState(
  nextState: string,
  explicitHuman?: boolean,
  explicitHasActiveTask?: boolean
): void {
  controlState = nextState || "idle";
  const prevHuman = humanControl;
  humanControl = typeof explicitHuman === "boolean" ? explicitHuman : isHumanState(controlState);
  if (typeof explicitHasActiveTask === "boolean") {
    hasActiveTask = explicitHasActiveTask;
  }

  syncControlButtons();
  el.viewportFrame.classList.toggle("viewport-frame--human", humanControl);
  el.viewportFrame.classList.toggle("viewport-frame--portal", humanControl && portalActive);
  el.viewportFrame.classList.toggle("viewport-frame--risk", highRisk.active || isRiskState(controlState));

  if (prevHuman && !humanControl) {
    clearPortalState();
    resetInputInjectionState();
    if (document.activeElement === el.viewportFrame) {
      el.viewportFrame.blur();
    }
  }

  if (!isRiskState(controlState) && highRisk.active) {
    clearHighRisk();
  }
  renderHeaderStatus();
}

function renderModelOptions(models: ModelOption[], selected: string): void {
  if (!models || models.length === 0) {
    if (renderedModelKey !== "__empty__") {
      renderedModelKey = "__empty__";
      el.modelSelect.innerHTML = "";
      const placeholder = document.createElement("option");
      placeholder.value = selected || "";
      placeholder.textContent = selected || "No models";
      el.modelSelect.appendChild(placeholder);
    }
    el.modelSelect.disabled = true;
    return;
  }
  el.modelSelect.disabled = false;
  const key = models.map((m) => `${m.id}=${m.label}`).join("|");
  if (key !== renderedModelKey) {
    renderedModelKey = key;
    el.modelSelect.innerHTML = "";
    for (const opt of models) {
      const option = document.createElement("option");
      option.value = opt.id;
      option.textContent = opt.label;
      el.modelSelect.appendChild(option);
    }
  }
  if (selected) {
    el.modelSelect.value = selected;
  }
}

function renderPermissionGuidance(): void {
  const needsPermission = driverReady && (!screenGranted || !axTrusted);
  el.permissionCard.hidden = !needsPermission;
  el.placeholderWaiting.hidden = needsPermission;
  if (!needsPermission) return;

  el.permScreenStatus.textContent = screenGranted ? "Granted" : "Not granted";
  el.permScreenStatus.className = screenGranted
    ? "perm-row-status perm-row-status--ok"
    : "perm-row-status perm-row-status--err";

  el.permAxStatus.textContent = axTrusted ? "Granted" : "Not granted";
  el.permAxStatus.className = axTrusted
    ? "perm-row-status perm-row-status--ok"
    : "perm-row-status perm-row-status--warn";

  el.permNote.textContent =
    hostPlatform === "darwin"
      ? "Enable both permissions in System Settings, then restart HachimiLive."
      : "Grant display and input permissions, then click Re-check.";
}

function renderVirtualDisplayGuidance(): void {
  const vddSupported = vddState ? vddState.supported : hostPlatform === "windows";
  const vddActive = Boolean(vddState?.active || displayVirtual);
  const show = vddSupported && driverReady && !vddActive && !vddBannerDismissed;

  const wasHidden = el.vddBanner.hidden;
  el.vddBanner.hidden = !show;

  if (show) {
    if (vddState?.installing) {
      el.vddInstallBtn.disabled = true;
      el.vddInstallBtn.textContent = "Installing…";
    } else if (!el.vddInstallBtn.dataset.busy) {
      el.vddInstallBtn.disabled = false;
      el.vddInstallBtn.textContent = "Enable Virtual Display";
    }

    if (vddState?.last_error) {
      el.vddBannerText.textContent = `Virtual display error: ${vddState.last_error}`;
    } else if (vddState?.installed && !vddState.active) {
      el.vddBannerText.textContent =
        "Virtual display driver installed. Click Enable Virtual Display to activate background monitor.";
    } else {
      el.vddBannerText.textContent =
        "Using primary monitor. Enable a background virtual display to keep your desktop free.";
    }
  }

  if (el.vddBanner.hidden !== wasHidden) {
    exitPortalOnLayoutChange();
  }
}

function isStatusSnapshotLike(val: unknown): val is StatusSnapshot {
  if (!val || typeof val !== "object") return false;
  const rec = val as Record<string, unknown>;
  return "state" in rec || "display" in rec || "control_state" in rec;
}

function applyStatusSnapshot(status: StatusSnapshot, applyLiveControl = true): void {
  const disp = status.display;
  if (disp && disp.width > 0 && disp.height > 0) {
    displayWidth = disp.width;
    displayHeight = disp.height;
    el.viewportFrame.style.setProperty("--display-aspect", String(displayWidth / displayHeight));
  }

  if (status.platform) {
    hostPlatform = status.platform.toLowerCase();
  } else if (status.vdd?.supported) {
    hostPlatform = "windows";
  }

  vddState = status.vdd ?? null;
  displayVirtual = Boolean(disp?.virtual || status.vdd?.active);
  driverReady =
    typeof status.driver_ready === "boolean"
      ? status.driver_ready
      : Boolean(disp && disp.width > 0 && disp.height > 0);

  if (status.permissions) {
    screenGranted = Boolean(status.permissions.screen_capture_granted);
    axTrusted = Boolean(status.permissions.ax_trusted);
  } else {
    screenGranted = Boolean(status.screen_capture_granted ?? disp?.screen_capture_granted ?? driverReady);
    axTrusted = Boolean(status.ax_trusted ?? disp?.ax_trusted ?? driverReady);
  }

  if (typeof status.live_connected === "boolean") {
    liveConnected = status.live_connected;
  }
  if (status.live_mode === "silent" || status.live_mode === "voice") {
    liveMode = status.live_mode;
    renderLiveMode();
  }
  if (typeof status.frame_epoch === "number" && status.frame_epoch > 0) {
    currentFrameEpoch = status.frame_epoch;
  }

  const models = status.models ?? status.available_models ?? [];
  renderModelOptions(models, status.selected_model || "");

  const resolvedState = status.state ?? status.control_state ?? "idle";
  if (applyLiveControl) {
    applyControlState(resolvedState, status.human_control, Boolean(status.has_active_task));
  } else {
    renderHeaderStatus();
  }
  renderPermissionGuidance();
  renderVirtualDisplayGuidance();

  if (status.error) {
    showError(status.error);
  }
}

async function fetchStatusSnapshot(): Promise<StatusSnapshot> {
  const snapSeq = eventSeq;
  const snap = await rpc<StatusSnapshot>("GetStatus");
  applyStatusSnapshot(snap, eventSeq === snapSeq);
  return snap;
}

async function syncStatusOrRefresh(res: unknown, snapSeq: number): Promise<StatusSnapshot> {
  if (isStatusSnapshotLike(res)) {
    applyStatusSnapshot(res, eventSeq === snapSeq);
    return res;
  }
  return fetchStatusSnapshot();
}

function drawHumanChevron(ctx: CanvasRenderingContext2D): void {
  ctx.beginPath();
  ctx.moveTo(0, 0);
  ctx.lineTo(1.5, 17.5);
  ctx.lineTo(6.8, 12.6);
  ctx.lineTo(14.8, 11.4);
  ctx.closePath();

  ctx.shadowColor = "rgba(15, 23, 42, 0.24)";
  ctx.shadowBlur = 2;
  ctx.shadowOffsetX = 0;
  ctx.shadowOffsetY = 1;
  ctx.fillStyle = "#ffffff";
  ctx.fill();

  ctx.shadowColor = "transparent";
  ctx.lineJoin = "round";
  ctx.lineCap = "round";
  ctx.lineWidth = 2;
  ctx.strokeStyle = "#2563eb";
  ctx.stroke();

  ctx.beginPath();
  ctx.arc(5.2, 8.6, 2, 0, Math.PI * 2);
  ctx.fillStyle = "#2563eb";
  ctx.fill();
}

function renderHumanCursorDataURL(scale: number): string {
  const size = 28 * scale;
  const canvas = document.createElement("canvas");
  canvas.width = size;
  canvas.height = size;
  const ctx = canvas.getContext("2d");
  if (!ctx) return "";

  ctx.scale(scale, scale);
  ctx.translate(3, 3);
  drawHumanChevron(ctx);

  return canvas.toDataURL("image/png");
}

function buildHumanCursorCSS(): string {
  const png1x = renderHumanCursorDataURL(1);
  const png2x = renderHumanCursorDataURL(2);
  if (!png1x || !png2x) return "crosshair";
  const imageSet = `-webkit-image-set(url("${png1x}") 1x, url("${png2x}") 2x) 3 3, crosshair`;
  if (typeof CSS !== "undefined" && typeof CSS.supports === "function" && !CSS.supports("cursor", imageSet)) {
    return `url("${png1x}") 3 3, crosshair`;
  }
  return imageSet;
}

function normalizeCoord(x: number, y: number): { nx: number; ny: number } {
  return {
    nx: Math.min(Math.max(x / Math.max(displayWidth, 1), 0), 1),
    ny: Math.min(Math.max(y / Math.max(displayHeight, 1), 0), 1),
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
    x: Math.round(nx * displayWidth),
    y: Math.round(ny * displayHeight),
  };
}

function isProtectedOverlayTarget(target: EventTarget | null): boolean {
  const node = target as HTMLElement | null;
  return Boolean(node?.closest("#permission-card, #high-risk-card"));
}

async function drainInputQueue(): Promise<void> {
  if (inputQueueRunning) return;
  inputQueueRunning = true;
  try {
    while (inputQueue.length > 0 && humanControl) {
      const next = inputQueue.shift()!;
      if (next.kind === "scroll" && !next.dy && !next.dx) continue;
      try {
        await rpc("InjectInput", next);
      } catch (err) {
        if (next.kind === "mouse_move" || next.kind === "scroll") continue;
        const now = performance.now();
        if (now - lastInputErrorAt > 3000) {
          lastInputErrorAt = now;
          showError(`Input failed: ${formatError(err)}`);
        }
      }
    }
  } finally {
    inputQueueRunning = false;
    if (inputQueue.length > 0 && humanControl) {
      void drainInputQueue();
    }
  }
}

function enqueueInjectInput(ev: HumanInputEvent): void {
  if (!humanControl) return;

  if (ev.kind === "mouse_move") {
    if (inputQueue.some((item) => item.kind !== "mouse_move")) {
      return;
    }
    const last = inputQueue[inputQueue.length - 1];
    if (last && last.kind === "mouse_move") {
      inputQueue[inputQueue.length - 1] = ev;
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
  } else if (ev.kind === "click" || ev.kind === "drag") {
    for (let i = inputQueue.length - 1; i >= 0; i--) {
      if (inputQueue[i].kind === "mouse_move") {
        inputQueue.splice(i, 1);
      }
    }
    inputQueue.push(ev);
  } else {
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

async function tryEnterPortal(clientX: number, clientY: number): Promise<void> {
  if (
    hostPlatform === "windows" ||
    !humanControl ||
    portalActive ||
    portalEnterInFlight ||
    dragState !== null ||
    viewportPress !== null ||
    performance.now() < portalCooldownUntil
  ) {
    return;
  }
  const rect = el.viewportFrame.getBoundingClientRect();
  if (rect.width <= 0 || rect.height <= 0) return;

  const pos = mapPointerToDisplay(clientX, clientY);
  const { nx, ny } = mapPointerToNormalized(clientX, clientY);
  const gen = ++portalAttemptGen;

  portalEnterInFlight = true;
  try {
    await rpc("InjectInput", {
      kind: "enter_portal",
      x: pos.x,
      y: pos.y,
      x2: Math.round(rect.width),
      y2: Math.round(rect.height),
    });
    if (!humanControl || gen !== portalAttemptGen) return;
    portalActive = true;
    el.viewportFrame.classList.add("viewport-frame--portal");
    resetInputInjectionState();
    if (!portalCursor.visible) {
      portalCursor.visible = true;
      portalCursor.nx = nx;
      portalCursor.ny = ny;
      portalCursor.pressed = false;
    }
  } catch {
    if (gen !== portalAttemptGen) return;
    portalActive = false;
    el.viewportFrame.classList.remove("viewport-frame--portal");
    portalCooldownUntil = performance.now() + 500;
  } finally {
    portalEnterInFlight = false;
  }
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
    if (!humanControl || portalActive || portalEnterInFlight || viewportPress !== null || !pendingMovePos) {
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
    if (!humanControl || portalActive || portalEnterInFlight || !pendingWheelPos) {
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

  window.addEventListener("resize", exitPortalOnLayoutChange);

  el.viewportFrame.addEventListener("pointerenter", (e) => {
    if (
      !humanControl ||
      dragState !== null ||
      isProtectedOverlayTarget(document.elementFromPoint(e.clientX, e.clientY))
    ) {
      return;
    }
    void tryEnterPortal(e.clientX, e.clientY);
  });

  el.viewportFrame.addEventListener("pointerdown", (e) => {
    if (
      !humanControl ||
      portalActive ||
      portalEnterInFlight ||
      dragState !== null ||
      isProtectedOverlayTarget(e.target)
    ) {
      return;
    }
    if (e.button !== 0 && e.button !== 1 && e.button !== 2) return;

    e.preventDefault();
    el.viewportFrame.focus({ preventScroll: true });
    cancelPendingHover();

    if (viewportPress !== null) {
      try {
        if (el.viewportFrame.hasPointerCapture(viewportPress.pointerId)) {
          el.viewportFrame.releasePointerCapture(viewportPress.pointerId);
        }
      } catch {
      }
      viewportPress = null;
    }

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

    const clickCount = Math.max(e.detail || 0, clickStreak);

    try {
      el.viewportFrame.setPointerCapture(e.pointerId);
    } catch {
    }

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
      clickCount,
      moved: false,
    };
  });

  el.viewportFrame.addEventListener("pointermove", (e) => {
    if (!humanControl || portalActive || dragState !== null) return;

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

    if (isProtectedOverlayTarget(e.target)) {
      cancelPendingHover();
      return;
    }

    void tryEnterPortal(e.clientX, e.clientY);
    if (portalEnterInFlight) {
      cancelPendingHover();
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

  el.viewportFrame.addEventListener("pointerup", (e) => {
    if (!viewportPress || viewportPress.pointerId !== e.pointerId) return;

    const press = viewportPress;
    viewportPress = null;
    cancelPendingHover();

    try {
      if (el.viewportFrame.hasPointerCapture(e.pointerId)) {
        el.viewportFrame.releasePointerCapture(e.pointerId);
      }
    } catch {
    }

    if (!humanControl || portalActive) return;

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
  });

  el.viewportFrame.addEventListener("pointercancel", (e) => {
    if (!viewportPress || viewportPress.pointerId !== e.pointerId) return;
    try {
      if (el.viewportFrame.hasPointerCapture(e.pointerId)) {
        el.viewportFrame.releasePointerCapture(e.pointerId);
      }
    } catch {
    }
    viewportPress = null;
  });

  el.viewportFrame.addEventListener("pointerleave", () => {
    if (viewportPress === null) {
      cancelPendingHover();
    }
  });

  el.viewportFrame.addEventListener(
    "wheel",
    (e) => {
      if (
        !humanControl ||
        portalActive ||
        portalEnterInFlight ||
        dragState !== null ||
        isProtectedOverlayTarget(e.target)
      ) {
        return;
      }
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

      const pos = mapPointerToDisplay(e.clientX, e.clientY);
      pendingWheelDy += rawDy;
      pendingWheelDx += rawDx;
      pendingWheelPos = pos;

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

  el.viewportFrame.addEventListener("contextmenu", (e) => {
    if (humanControl && !isProtectedOverlayTarget(e.target)) {
      e.preventDefault();
    }
  });

  el.viewportFrame.addEventListener("keydown", (e) => {
    if (
      !humanControl ||
      portalActive ||
      portalEnterInFlight ||
      document.activeElement !== el.viewportFrame ||
      e.isComposing
    ) {
      return;
    }
    if (MODIFIER_ONLY_KEYS.has(e.key)) return;

    if (e.metaKey || e.ctrlKey || e.altKey) {
      const base = resolveComboBaseKey(e);
      if (!base) return;
      const mods: string[] = [];
      if (e.metaKey) mods.push("Cmd");
      if (e.ctrlKey) mods.push("Ctrl");
      if (e.altKey) mods.push("Alt");
      if (e.shiftKey) mods.push("Shift");
      e.preventDefault();
      e.stopPropagation();
      enqueueInjectInput({ kind: "key_down", key: [...mods, base].join("+") });
      return;
    }

    if (e.key === "Dead") return;

    const special = SPECIAL_KEY_MAP[e.key] || (/^F([1-9]|1[0-2])$/.test(e.key) ? e.key : "");
    if (special) {
      const key = e.shiftKey ? `Shift+${special}` : special;
      e.preventDefault();
      e.stopPropagation();
      enqueueInjectInput({ kind: "key_down", key });
      return;
    }

    if (e.key.length === 1) {
      e.preventDefault();
      e.stopPropagation();
      enqueueInjectInput({ kind: "text", text: e.key });
    }
  });
}

function pushClickRingNormalized(nx: number, ny: number, variant: ClickRingVariant): void {
  lastCursor = { x: nx, y: ny };
  rings.push({ x: nx, y: ny, bornAt: performance.now(), variant });
}

function pushClickRing(x: number, y: number, variant: ClickRingVariant): void {
  const { nx, ny } = normalizeCoord(x, y);
  pushClickRingNormalized(nx, ny, variant);
}

function fadeOutPointAtEarly(): void {
  if (!pointAtCallout) return;
  const elapsed = performance.now() - pointAtCallout.bornAt;
  const remaining = pointAtCallout.ttlMs - elapsed;
  if (remaining > 200) {
    pointAtCallout.ttlMs = elapsed + 200;
  }
}

function showPointAtCallout(x: number, y: number, label: string): void {
  const { nx, ny } = normalizeCoord(x, y);
  pointAtCallout = {
    nx,
    ny,
    label: label.trim(),
    bornAt: performance.now(),
    ttlMs: POINT_AT_TTL_MS,
  };
}

function scheduleAgentCursor(ev: OrchestratorEvent): void {
  const hasCoords = ev.has_cursor || (ev.cursor_x !== undefined && ev.cursor_y !== undefined);
  if (!hasCoords || ev.cursor_x === undefined || ev.cursor_y === undefined) return;

  const now = performance.now();
  const evType = (ev.type || "").toLowerCase();
  const action = (ev.action_line || ev.high_risk_action || "").trim();
  const { nx, ny } = normalizeCoord(ev.cursor_x, ev.cursor_y);
  const isRisk = action.startsWith("click!") || evType === "high_risk";
  const isClickLike =
    evType !== "point_at" && (/^(click!?|dbl|rclick)\b/.test(action) || evType === "high_risk");
  const dragMatch = /^drag\s+(\d+)\s+(\d+)\s+(\d+)\s+(\d+)/.exec(action);

  const samePoint =
    Math.abs(nx - lastScheduledCursor.nx) < 0.0005 &&
    Math.abs(ny - lastScheduledCursor.ny) < 0.0005 &&
    now - lastScheduledCursor.at < 250;
  if (samePoint && (!dragMatch || action === lastScheduledCursor.action)) {
    agentCursor.visible = true;
    if (isRisk) {
      agentCursor.risk = true;
    }
    if (isClickLike) {
      agentCursor.pressedUntil = Math.max(agentCursor.pressedUntil, now + 220);
    }
    return;
  }
  lastScheduledCursor = { nx, ny, at: now, action };

  if (dragMatch) {
    const x1 = Number.parseInt(dragMatch[1], 10);
    const y1 = Number.parseInt(dragMatch[2], 10);
    const x2 = Number.parseInt(dragMatch[3], 10);
    const y2 = Number.parseInt(dragMatch[4], 10);
    const start = normalizeCoord(x1, y1);
    const end = normalizeCoord(x2, y2);
    if (!agentCursor.visible) {
      agentCursor.visible = true;
      agentCursor.nx = start.nx;
      agentCursor.ny = start.ny;
      agentCursor.targetNx = start.nx;
      agentCursor.targetNy = start.ny;
    }
    const baseAt =
      agentWaypoints.length > 0
        ? Math.max(now, agentWaypoints[agentWaypoints.length - 1].minAt + 160)
        : now;
    agentWaypoints.push({
      nx: start.nx,
      ny: start.ny,
      risk: isRisk,
      pulse: true,
      minAt: baseAt,
    });
    agentWaypoints.push({
      nx: end.nx,
      ny: end.ny,
      risk: isRisk,
      pulse: false,
      dragFromNx: start.nx,
      dragFromNy: start.ny,
      minAt: baseAt + 160,
    });
    return;
  }

  if (!agentCursor.visible) {
    agentCursor.visible = true;
    agentCursor.nx = nx;
    agentCursor.ny = ny;
    agentCursor.targetNx = nx;
    agentCursor.targetNy = ny;
    agentCursor.risk = isRisk;
    agentCursor.dragFromNx = null;
    agentCursor.dragFromNy = null;
    agentCursor.dragTraceUntil = 0;
    if (isClickLike) {
      agentCursor.pressedUntil = now + 220;
      pushClickRingNormalized(nx, ny, isRisk ? "risk" : "agent");
    } else {
      lastCursor = { x: nx, y: ny };
    }
    return;
  }

  const minAt =
    agentWaypoints.length > 0
      ? Math.max(now, agentWaypoints[agentWaypoints.length - 1].minAt + 160)
      : now;
  agentWaypoints.push({
    nx,
    ny,
    risk: isRisk,
    pulse: isClickLike,
    minAt,
  });
}

function lockHighRiskSubmission(): void {
  highRisk.submitted = true;
  el.highRiskApprove.disabled = true;
  el.highRiskReject.disabled = true;
}

function startHighRisk(ev: OrchestratorEvent): void {
  const now = performance.now();
  let nx = lastCursor.x;
  let ny = lastCursor.y;
  if ((ev.has_cursor || (ev.cursor_x !== undefined && ev.cursor_y !== undefined)) && ev.cursor_x !== undefined && ev.cursor_y !== undefined) {
    const mapped = normalizeCoord(ev.cursor_x, ev.cursor_y);
    nx = mapped.nx;
    ny = mapped.ny;
    scheduleAgentCursor(ev);
  }
  highRisk.active = true;
  highRisk.submitted = false;
  highRisk.startedAt = now;
  highRisk.durationMs = HIGH_RISK_DURATION_MS;
  highRisk.x = nx;
  highRisk.y = ny;
  highRisk.action = formatActionLine(ev.high_risk_action || ev.action_line || "") || "High-risk action";
  highRisk.reason = ev.high_risk_reason || ev.message || "Auto-approves in 2.5s. Press Esc to cancel.";

  el.highRiskAction.textContent = highRisk.action;
  el.highRiskReason.textContent = highRisk.reason;
  el.highRiskCountdown.textContent = "2.5s";
  el.highRiskApprove.disabled = false;
  el.highRiskReject.disabled = false;
  el.highRiskCard.hidden = false;
  el.viewportFrame.classList.add("viewport-frame--risk");
  renderHeaderStatus();
}

function clearHighRisk(): void {
  highRisk.active = false;
  highRisk.submitted = false;
  agentCursor.risk = false;
  el.highRiskApprove.disabled = false;
  el.highRiskReject.disabled = false;
  el.highRiskCard.hidden = true;
  el.viewportFrame.classList.remove("viewport-frame--risk");
  renderHeaderStatus();
}

function truncateText(text: string, maxLen: number): string {
  if (text.length <= maxLen) return text;
  return `${text.slice(0, maxLen - 1)}…`;
}

function formatActionLine(raw: string): string {
  const line = raw.trim();
  if (!line) return "";

  if (line === "done") return "Done";
  if (line === "ask") return "Ask";
  if (line.startsWith("ask ")) {
    const reason = line.slice(4).trim();
    return reason ? `Ask: ${reason}` : "Ask";
  }
  if (line.startsWith("type ")) {
    return `Type "${truncateText(line.slice(5), 72)}"`;
  }
  if (line.startsWith("key ")) {
    return `Key ${line.slice(4).trim()}`;
  }
  if (line.startsWith("open ")) {
    const target = line.slice(5).trim();
    return target ? `Open "${truncateText(target, 48)}"` : "Open";
  }

  const parts = line.split(/\s+/);
  const verb = parts[0];
  switch (verb) {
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
      return dy >= 0 ? `Scroll ↓ ${Math.abs(dy)}px` : `Scroll ↑ ${Math.abs(dy)}px`;
    }
    case "hscroll": {
      if (parts.length < 4) return line;
      const dx = Number.parseInt(parts[3], 10);
      if (!Number.isFinite(dx)) return line;
      return dx >= 0 ? `Scroll → ${Math.abs(dx)}px` : `Scroll ← ${Math.abs(dx)}px`;
    }
    case "zoom":
      return parts.length >= 5 ? `Zoom ${parts[1]}, ${parts[2]} – ${parts[3]}, ${parts[4]}` : line;
    case "wait": {
      if (parts.length < 2) return "Wait (auto)";
      const ms = Number.parseInt(parts[1], 10);
      if (!Number.isFinite(ms) || ms <= 0) return "Wait (auto)";
      return ms % 1000 === 0 ? `Wait (up to ${ms / 1000}s)` : `Wait (up to ${(ms / 1000).toFixed(1)}s)`;
    }
    default:
      return line;
  }
}

function prepareTranscriptAppend(): boolean {
  const empty = el.transcriptList.querySelector(".transcript-empty");
  if (empty) {
    empty.remove();
  }
  return el.transcriptList.scrollHeight - el.transcriptList.scrollTop - el.transcriptList.clientHeight < 48;
}

function finalizeTranscriptAppend(shouldStickBottom: boolean): void {
  while (el.transcriptList.children.length > MAX_TRANSCRIPT_BLOCKS) {
    const first = el.transcriptList.firstElementChild;
    if (first && currentTurnItemsEl && first.contains(currentTurnItemsEl)) {
      currentTurnItemsEl = null;
      currentTurnNumber = 0;
    }
    if (first && activeVoiceBubble && first.contains(activeVoiceBubble.bodyEl)) {
      activeVoiceBubble = null;
    }
    first?.remove();
  }
  if (shouldStickBottom) {
    el.transcriptList.scrollTop = el.transcriptList.scrollHeight;
  }
}

function closeActiveVoiceBubble(): void {
  activeVoiceBubble = null;
}

function mergeVoiceTranscriptChunk(prevRaw: string, nextRaw: string): string {
  const trimmedNext = nextRaw.trim();
  const trimmedPrev = prevRaw.trim();
  if (!trimmedPrev) return trimmedNext;
  if (!trimmedNext) return trimmedPrev;

  if (trimmedNext.startsWith(trimmedPrev) && trimmedNext.length >= trimmedPrev.length) {
    return trimmedNext;
  }
  if (/^[.,!?;:%)\]}’']/.test(trimmedNext) || /[(\[{“"'/-]$/.test(trimmedPrev)) {
    return trimmedPrev + trimmedNext;
  }
  if (/[\u3040-\u9fff]$/.test(trimmedPrev) && /^[\u3040-\u9fff]/.test(trimmedNext)) {
    return trimmedPrev + trimmedNext;
  }
  return `${trimmedPrev} ${trimmedNext}`;
}

function appendVoiceTranscript(role: "user" | "agent", rawMessage: string): void {
  if (!rawMessage || !rawMessage.trim()) return;
  const now = performance.now();
  const shouldStickBottom = prepareTranscriptAppend();

  if (
    activeVoiceBubble &&
    activeVoiceBubble.role === role &&
    el.transcriptList.lastElementChild?.contains(activeVoiceBubble.bodyEl) &&
    now - activeVoiceBubble.updatedAt < 4500
  ) {
    activeVoiceBubble.rawText = mergeVoiceTranscriptChunk(
      activeVoiceBubble.rawText,
      rawMessage
    );
    activeVoiceBubble.updatedAt = now;
    const display = activeVoiceBubble.rawText.trim();
    activeVoiceBubble.bodyEl.textContent = display;
    if (role === "agent") {
      setHudThought(display, true);
    }
    finalizeTranscriptAppend(shouldStickBottom);
    return;
  }

  currentTurnNumber = 0;
  currentTurnItemsEl = null;

  const block = document.createElement("div");
  block.className = role === "user" ? "transcript-user transcript-user--voice" : "transcript-agent-voice";

  const label = document.createElement("div");
  label.className = "transcript-voice-label";
  label.textContent = role === "user" ? "🎤 You" : "🔊 Hachimi";

  const body = document.createElement("div");
  body.className = "transcript-voice-text";
  const clean = rawMessage.trim();
  body.textContent = clean;

  block.appendChild(label);
  block.appendChild(body);
  el.transcriptList.appendChild(block);

  activeVoiceBubble = {
    role,
    rawText: rawMessage,
    bodyEl: body,
    updatedAt: now,
  };

  if (role === "agent") {
    setHudThought(clean, true);
  }

  finalizeTranscriptAppend(shouldStickBottom);
}

function appendUserTranscript(text: string, steered = false): void {
  const clean = text.trim();
  if (!clean) return;
  closeActiveVoiceBubble();
  const shouldStickBottom = prepareTranscriptAppend();

  currentTurnNumber = 0;
  currentTurnItemsEl = null;

  const block = document.createElement("div");
  block.className = "transcript-user";

  const label = document.createElement("div");
  label.className = "transcript-user-label";
  label.textContent = steered ? "You · Steered" : "You";

  const body = document.createElement("div");
  body.className = "transcript-user-text";
  body.textContent = clean;

  block.appendChild(label);
  block.appendChild(body);
  el.transcriptList.appendChild(block);

  finalizeTranscriptAppend(shouldStickBottom);
}

function ensureTurnItemsContainer(turn: number): HTMLElement {
  closeActiveVoiceBubble();
  if (turn > 0 && currentTurnNumber === turn && currentTurnItemsEl) {
    return currentTurnItemsEl;
  }
  if (turn <= 0 && currentTurnItemsEl) {
    return currentTurnItemsEl;
  }

  const group = document.createElement("div");
  group.className = "transcript-turn";

  if (turn > 0) {
    const label = document.createElement("div");
    label.className = "transcript-turn-label";
    label.textContent = `Turn ${turn}`;
    group.appendChild(label);
  }

  const items = document.createElement("div");
  items.className = "transcript-turn-items";
  group.appendChild(items);
  el.transcriptList.appendChild(group);

  currentTurnNumber = turn > 0 ? turn : currentTurnNumber;
  currentTurnItemsEl = items;
  return items;
}

let activeWaitItemEl: HTMLElement | null = null;
let activeWaitItemTurn = 0;

function appendTranscriptAction(text: string, turn: number, extraClass = ""): HTMLElement | null {
  const clean = text.trim();
  if (!clean) return null;
  const shouldStickBottom = prepareTranscriptAppend();
  const container = ensureTurnItemsContainer(turn);

  const item = document.createElement("div");
  item.className = extraClass ? `transcript-action ${extraClass}` : "transcript-action";
  item.textContent = clean;
  container.appendChild(item);

  finalizeTranscriptAppend(shouldStickBottom);
  return item;
}

function appendTranscriptNote(
  text: string,
  turn: number,
  variant: "muted" | "done" | "risk" | "err" | "thought" = "muted"
): void {
  const clean = text.trim();
  if (!clean) return;
  const shouldStickBottom = prepareTranscriptAppend();
  const container = ensureTurnItemsContainer(turn);

  const item = document.createElement("div");
  item.className = variant === "muted" ? "transcript-note" : `transcript-note transcript-note--${variant}`;
  item.textContent = clean;
  container.appendChild(item);

  finalizeTranscriptAppend(shouldStickBottom);
}

function setHudThought(text: string | null, isVoiceCaption = false): void {
  if (hudCaptionClearTimer !== undefined) {
    window.clearTimeout(hudCaptionClearTimer);
    hudCaptionClearTimer = undefined;
  }
  const clean = (text || "").trim();
  if (!clean) {
    el.hudThought.hidden = true;
    el.hudThoughtText.textContent = "";
    el.hudThoughtDot.classList.remove("hud-thought-dot--voice");
    return;
  }
  el.hudThoughtDot.classList.toggle("hud-thought-dot--voice", isVoiceCaption);
  el.hudThoughtText.textContent = clean;
  el.hudThought.hidden = false;

  if (isVoiceCaption) {
    hudCaptionClearTimer = window.setTimeout(() => {
      if (!isPlayingAgentAudio()) {
        el.hudThought.hidden = true;
        el.hudThoughtText.textContent = "";
      }
    }, 4200);
  }
}

function renderNoteIfFresh(note: string | undefined, turn: number): void {
  const clean = (note || "").trim();
  if (!clean) return;
  const key = `${turn}:${clean}`;
  if (key === lastRenderedNoteKey) return;
  lastRenderedNoteKey = key;
  setHudThought(clean, false);
  appendTranscriptNote(clean, turn, "thought");
}

function renderActionIfFresh(lineRaw: string | undefined, turn: number): void {
  const line = (lineRaw || "").trim();
  if (
    !line ||
    line === "done" ||
    line === "ask" ||
    line.startsWith("ask ") ||
    line.startsWith("zoom ") ||
    line === "point_at" ||
    line.startsWith("point_at ") ||
    line === "wait" ||
    line.startsWith("wait ")
  ) {
    return;
  }
  const key = `${turn}:${line}`;
  if (key === lastRenderedActionKey) return;
  lastRenderedActionKey = key;
  appendTranscriptAction(formatActionLine(line), turn);
}

function handleOrchestratorEvent(ev: OrchestratorEvent): void {
  if (!ev) return;

  const evType = (ev.type || "").toLowerCase();

  if (evType === "models_updated" || evType === "status_updated" || evType === "display_updated") {
    void fetchStatusSnapshot();
    return;
  }

  if (evType === "portal_cursor") {
    if (ev.portal_active && humanControl) {
      const wasPressed = portalCursor.pressed;
      const { nx, ny } = normalizeCoord(ev.cursor_x ?? 0, ev.cursor_y ?? 0);
      portalActive = true;
      el.viewportFrame.classList.add("viewport-frame--portal");
      portalCursor.visible = true;
      portalCursor.nx = nx;
      portalCursor.ny = ny;
      portalCursor.pressed = Boolean(ev.portal_pressed);
      if (!wasPressed && portalCursor.pressed) {
        pushClickRingNormalized(nx, ny, "human");
      }
    } else {
      clearPortalState(!ev.portal_active);
    }
    return;
  }

  eventSeq += 1;

  if (typeof ev.live_connected === "boolean") {
    liveConnected = ev.live_connected;
  }
  if (ev.live_mode === "silent" || ev.live_mode === "voice") {
    liveMode = ev.live_mode;
    renderLiveMode();
  }
  if (typeof ev.latency_ms === "number" && ev.latency_ms > 0) {
    latestLatencyMs = Math.round(ev.latency_ms);
  }
  if (ev.model && !el.modelSelect.disabled && el.modelSelect.value !== ev.model) {
    const exists = Array.from(el.modelSelect.options).some((opt) => opt.value === ev.model);
    if (exists) {
      el.modelSelect.value = ev.model;
    }
  }
  if (typeof ev.frame_epoch === "number" && ev.frame_epoch > 0 && ev.frame_epoch !== currentFrameEpoch) {
    currentFrameEpoch = ev.frame_epoch;
    if (!streamLive) {
      startStreamLoop(false);
    }
  }

  if (evType === "audio_out") {
    if (ev.audio_pcm24k_b64) {
      enqueueAudioOutChunk(ev.audio_pcm24k_b64);
    }
    if (ev.state) {
      applyControlState(ev.state, undefined, ev.has_active_task);
    } else {
      renderLiveTelemetry();
    }
    return;
  }

  if (ev.audio_pcm24k_b64) {
    enqueueAudioOutChunk(ev.audio_pcm24k_b64);
  }

  if (evType === "audio_interrupted") {
    flushAudioPlayback();
    closeActiveVoiceBubble();
    setHudThought(null);
    if (ev.state) {
      applyControlState(ev.state, undefined, ev.has_active_task);
    } else {
      renderLiveTelemetry();
    }
    return;
  }

  const stateLower = (ev.state || "").toLowerCase();
  if (typeof ev.has_active_task === "boolean") {
    hasActiveTask = ev.has_active_task;
    syncControlButtons();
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
    syncControlButtons();
  }

  const turn = ev.turn || 0;

  if (ev.state) {
    applyControlState(ev.state);
  } else {
    renderLiveTelemetry();
  }

  if (evType === "high_risk_approved" || evType === "high_risk_rejected" || evType.includes("canceled")) {
    clearHighRisk();
  } else if (evType === "high_risk" || (isRiskState(ev.state || "") && !highRisk.active && (ev.high_risk_action || ev.action_line))) {
    startHighRisk(ev);
  }

  if (evType !== "point_at" && ev.has_cursor && ev.cursor_x !== undefined && ev.cursor_y !== undefined) {
    scheduleAgentCursor(ev);
  }

  if (
    evType === "done" ||
    evType === "stopped" ||
    evType === "idle" ||
    evType === "human_active" ||
    evType === "paused" ||
    evType === "error" ||
    evType === "high_risk" ||
    stateLower === "done" ||
    stateLower === "stopped"
  ) {
    setHudThought(null);
  }

  switch (evType) {
    case "voice_user": {
      if (ev.message) {
        appendVoiceTranscript("user", ev.message);
      }
      break;
    }

    case "voice_agent": {
      if (ev.message) {
        appendVoiceTranscript("agent", ev.message);
      }
      break;
    }

    case "transcript": {
      const roleRaw = (ev.transcript_role || "").toLowerCase();
      if (ev.message) {
        appendVoiceTranscript(roleRaw === "user" ? "user" : "agent", ev.message);
      }
      break;
    }

    case "turn_complete": {
      closeActiveVoiceBubble();
      break;
    }

    case "point_at": {
      if (ev.cursor_x !== undefined && ev.cursor_y !== undefined) {
        const label = (ev.message || ev.note || "").trim();
        scheduleAgentCursor(ev);
        showPointAtCallout(ev.cursor_x, ev.cursor_y, label);
        const summary = label
          ? `📍 ${label}`
          : `📍 Pointed at ${ev.cursor_x}, ${ev.cursor_y}`;
        appendTranscriptAction(summary, turn, "transcript-action--point");
      }
      break;
    }

    case "thought": {
      const msg = (ev.message || ev.note || "").trim();
      if (msg) {
        lastRenderedNoteKey = `${turn}:${msg}`;
        setHudThought(msg, false);
        appendTranscriptNote(msg, turn, "thought");
      }
      break;
    }

    case "instruction":
    case "steered": {
      lastRenderedNoteKey = "";
      lastRenderedActionKey = "";
      const msg = (ev.message || "").trim();
      if (msg) {
        const idx = pendingUserMessages.indexOf(msg);
        if (idx !== -1) {
          pendingUserMessages.splice(idx, 1);
        } else {
          appendUserTranscript(msg, evType === "steered");
        }
      }
      break;
    }

    case "action_parsed": {
      fadeOutPointAtEarly();
      renderNoteIfFresh(ev.note, turn);
      renderActionIfFresh(ev.action_line, turn);
      break;
    }

    case "executing":
    case "acting": {
      fadeOutPointAtEarly();
      renderNoteIfFresh(ev.note, turn);
      const line = (ev.action_line || "").trim();
      if (line === "wait" || line.startsWith("wait ")) {
        activeWaitItemEl = appendTranscriptAction(formatActionLine(line), turn);
        activeWaitItemTurn = turn;
      } else {
        renderActionIfFresh(line, turn);
      }
      break;
    }

    case "zoom": {
      fadeOutPointAtEarly();
      renderNoteIfFresh(ev.note, turn);
      appendTranscriptAction(formatActionLine(ev.action_line || "zoom"), turn);
      break;
    }

    case "ask": {
      renderNoteIfFresh(ev.note, turn);
      const reason = (ev.message || "").trim();
      appendTranscriptAction(reason ? `Ask: ${reason}` : formatActionLine(ev.action_line || "ask"), turn);
      break;
    }

    case "done": {
      fadeOutPointAtEarly();
      closeActiveVoiceBubble();
      agentWaypoints.length = 0;
      activeWaitItemEl = null;
      activeWaitItemTurn = 0;
      const msg = (ev.message || "").trim();
      appendTranscriptNote(msg && msg.toLowerCase() !== "done" ? `Done — ${msg}` : "Done", turn, "done");
      break;
    }

    case "chunk_done": {
      const line = (ev.action_line || "").trim();
      if (line === "wait" || line.startsWith("wait ")) {
        const elapsedMs = typeof ev.latency_ms === "number" ? ev.latency_ms : 0;
        const label =
          elapsedMs > 0 && elapsedMs < 100
            ? "Waited <0.1s"
            : elapsedMs >= 100
              ? `Waited ${(elapsedMs / 1000).toFixed(1)}s`
              : "Waited";
        if (activeWaitItemEl && activeWaitItemTurn === turn) {
          activeWaitItemEl.textContent = label;
        } else {
          appendTranscriptAction(label, turn);
        }
        activeWaitItemEl = null;
        activeWaitItemTurn = 0;
      }
      if ((ev.frame_status || "").toUpperCase() === "NO_CHANGE") {
        appendTranscriptNote("No visual change", turn, "muted");
      }
      break;
    }

    case "high_risk": {
      const formatted = formatActionLine(ev.high_risk_action || ev.action_line || "");
      appendTranscriptNote(formatted ? `Confirm: ${formatted}` : "High-risk confirmation", turn, "risk");
      break;
    }

    case "high_risk_approved": {
      appendTranscriptNote("High-risk confirmed", turn, "muted");
      break;
    }

    case "high_risk_rejected": {
      appendTranscriptNote("High-risk cancelled", turn, "risk");
      break;
    }

    case "error": {
      closeActiveVoiceBubble();
      const msg = (ev.message || "Unexpected error").trim();
      appendTranscriptNote(`Error: ${msg}`, turn, "err");
      break;
    }

    case "paused": {
      const msg = (ev.message || "").trim();
      if (msg) {
        appendTranscriptNote(msg, turn, "muted");
      }
      break;
    }

    case "stopped": {
      flushAudioPlayback();
      fadeOutPointAtEarly();
      closeActiveVoiceBubble();
      agentWaypoints.length = 0;
      activeWaitItemEl = null;
      activeWaitItemTurn = 0;
      appendTranscriptNote("Stopped", turn, "muted");
      break;
    }

    default: {
      if (ev.note) {
        renderNoteIfFresh(ev.note, turn);
      }
      break;
    }
  }
}

function normalizeWindow(raw: RawWindowInfo): NormalizedWindow {
  return {
    id: raw.window_id ?? raw.WindowID ?? raw.windowId ?? 0,
    pid: raw.pid ?? raw.PID ?? 0,
    appName: raw.app_name ?? raw.AppName ?? raw.appName ?? "App",
    title: raw.title ?? raw.Title ?? "",
    onVirtual: Boolean(raw.on_virtual ?? raw.on_virtual_display ?? raw.OnVirtual ?? raw.onVirtual),
    thumbnailB64: (raw.thumbnail_b64 ?? raw.ThumbnailB64 ?? raw.thumbnailB64 ?? "").trim(),
  };
}

function createFallbackElement(appName: string): HTMLElement {
  const fallback = document.createElement("div");
  fallback.className = "window-card-fallback";

  const initial = document.createElement("span");
  initial.className = "window-card-initial";
  initial.textContent = appName.trim().charAt(0).toUpperCase() || "?";

  const label = document.createElement("span");
  label.className = "window-card-fallback-name";
  label.textContent = appName;

  fallback.appendChild(initial);
  fallback.appendChild(label);
  return fallback;
}

function createThumbElement(win: NormalizedWindow, showBadge: boolean): HTMLElement {
  const thumb = document.createElement("div");
  thumb.className = "window-card-thumb";

  if (win.thumbnailB64) {
    const img = document.createElement("img");
    img.className = "window-card-img";
    img.alt = "";
    img.draggable = false;
    img.src = `data:image/jpeg;base64,${win.thumbnailB64}`;
    img.addEventListener("error", () => {
      img.replaceWith(createFallbackElement(win.appName));
    });
    thumb.appendChild(img);
  } else {
    thumb.appendChild(createFallbackElement(win.appName));
  }

  if (showBadge && win.onVirtual) {
    const badge = document.createElement("span");
    badge.className = "window-badge";
    badge.textContent = "In Display";
    thumb.appendChild(badge);
  }

  return thumb;
}

function isPointInsideViewport(clientX: number, clientY: number): boolean {
  const rect = el.viewportFrame.getBoundingClientRect();
  return clientX >= rect.left && clientX <= rect.right && clientY >= rect.top && clientY <= rect.bottom;
}

async function moveWindow(win: NormalizedWindow, toVirtual: boolean): Promise<void> {
  if (movingWindowIds.has(win.id)) return;
  movingWindowIds.add(win.id);
  try {
    await rpc("MoveWindow", win.id, toVirtual);
    showToast(toVirtual ? `Moved ${win.appName} to display` : `Removed ${win.appName} from display`);
    if (toVirtual && !streamLive) {
      startStreamLoop(true);
    }
    await refreshWindows();
  } catch (err) {
    const msg = formatError(err);
    showError(msg);
    showToast(msg, true);
  } finally {
    movingWindowIds.delete(win.id);
  }
}

function startWindowDrag(e: PointerEvent, win: NormalizedWindow, cardEl: HTMLElement): void {
  if (e.button !== 0 || dragState !== null) return;
  if ((e.target as HTMLElement | null)?.closest("button")) return;

  e.preventDefault();

  try {
    cardEl.setPointerCapture(e.pointerId);
  } catch {
  }

  const state: WindowDragState = {
    win,
    pointerId: e.pointerId,
    startX: e.clientX,
    startY: e.clientY,
    active: false,
    cardEl,
    ghostEl: null,
    overViewport: false,
  };
  dragState = state;

  const updateGhostPos = (clientX: number, clientY: number): void => {
    if (!state.ghostEl) return;
    state.ghostEl.style.transform = `translate3d(${Math.round(clientX - 88)}px, ${Math.round(clientY - 56)}px, 0)`;
  };

  const onPointerMove = (ev: PointerEvent): void => {
    if (ev.pointerId !== state.pointerId) return;

    if (!state.active) {
      if (Math.hypot(ev.clientX - state.startX, ev.clientY - state.startY) <= DRAG_THRESHOLD_PX) {
        return;
      }
      state.active = true;
      state.cardEl.classList.add("window-card--dragging");

      const ghost = document.createElement("div");
      ghost.className = "drag-ghost";
      ghost.appendChild(createThumbElement(state.win, false));
      const appLabel = document.createElement("div");
      appLabel.className = "drag-ghost-app";
      appLabel.textContent = state.win.appName;
      ghost.appendChild(appLabel);
      document.body.appendChild(ghost);
      state.ghostEl = ghost;
    }

    updateGhostPos(ev.clientX, ev.clientY);
    const over = isPointInsideViewport(ev.clientX, ev.clientY);
    if (over !== state.overViewport) {
      state.overViewport = over;
      el.viewportFrame.classList.toggle("viewport-frame--drop-target", over);
    }
  };

  let finished = false;
  const cleanup = (ev: PointerEvent | null, committed: boolean): void => {
    if (finished) return;
    if (ev && ev.pointerId !== state.pointerId) return;
    finished = true;

    window.removeEventListener("pointermove", onPointerMove);
    window.removeEventListener("pointerup", onPointerUp);
    window.removeEventListener("pointercancel", onPointerCancel);
    window.removeEventListener("blur", onBlur);
    document.removeEventListener("keydown", onKeyDown, true);

    try {
      if (state.cardEl.hasPointerCapture(state.pointerId)) {
        state.cardEl.releasePointerCapture(state.pointerId);
      }
    } catch {
    }

    state.cardEl.classList.remove("window-card--dragging");
    state.ghostEl?.remove();
    state.ghostEl = null;
    el.viewportFrame.classList.remove("viewport-frame--drop-target");
    if (dragState === state) {
      dragState = null;
    }

    if (!committed || !ev) return;

    if (state.active) {
      if (isPointInsideViewport(ev.clientX, ev.clientY)) {
        void moveWindow(state.win, true);
      }
    } else {
      void moveWindow(state.win, true);
    }
  };

  const onPointerUp = (ev: PointerEvent): void => cleanup(ev, true);
  const onPointerCancel = (ev: PointerEvent): void => cleanup(ev, false);
  const onBlur = (): void => cleanup(null, false);
  const onKeyDown = (ev: KeyboardEvent): void => {
    if (ev.key === "Escape") {
      ev.preventDefault();
      ev.stopPropagation();
      cleanup(null, false);
    }
  };

  window.addEventListener("pointermove", onPointerMove);
  window.addEventListener("pointerup", onPointerUp);
  window.addEventListener("pointercancel", onPointerCancel);
  window.addEventListener("blur", onBlur);
  document.addEventListener("keydown", onKeyDown, true);
}

async function refreshWindows(): Promise<number> {
  const gen = ++refreshWindowsGen;
  try {
    const rawList = await rpc<RawWindowInfo[]>("ListWindows");
    if (gen !== refreshWindowsGen) return lastVirtualWindowCount;
    const list = (rawList || []).map(normalizeWindow).filter((w) => w.id > 0);
    const virtualCount = list.filter((w) => w.onVirtual).length;
    lastVirtualWindowCount = virtualCount;
    el.windowShelfBtn.textContent = virtualCount > 0 ? `Windows (${virtualCount})` : "Windows";

    el.windowShelfList.innerHTML = "";
    if (list.length === 0) {
      const empty = document.createElement("div");
      empty.className = "window-shelf-empty";
      empty.textContent = "No movable windows found";
      el.windowShelfList.appendChild(empty);
      return virtualCount;
    }

    list.sort((a, b) => Number(b.onVirtual) - Number(a.onVirtual) || a.appName.localeCompare(b.appName));

    for (const win of list) {
      const card = document.createElement("div");
      card.className = win.onVirtual ? "window-card window-card--virtual" : "window-card";

      card.appendChild(createThumbElement(win, true));

      const footer = document.createElement("div");
      footer.className = "window-card-footer";

      const meta = document.createElement("div");
      meta.className = "window-card-meta";

      const app = document.createElement("div");
      app.className = "window-card-app";
      app.textContent = win.appName;

      const title = document.createElement("div");
      title.className = "window-card-title";
      title.textContent = win.title || `Window #${win.id}`;

      meta.appendChild(app);
      meta.appendChild(title);
      footer.appendChild(meta);

      const actionBtn = document.createElement("button");
      actionBtn.type = "button";
      actionBtn.className = win.onVirtual ? "window-card-btn" : "window-card-btn window-card-btn--hover";
      actionBtn.textContent = win.onVirtual ? "Remove" : "Move";
      actionBtn.disabled = movingWindowIds.has(win.id);
      actionBtn.addEventListener("click", async (ev) => {
        ev.stopPropagation();
        if (movingWindowIds.has(win.id)) return;
        actionBtn.disabled = true;
        try {
          await moveWindow(win, !win.onVirtual);
        } finally {
          actionBtn.disabled = movingWindowIds.has(win.id);
        }
      });
      footer.appendChild(actionBtn);

      card.appendChild(footer);

      if (!win.onVirtual) {
        card.addEventListener("pointerdown", (ev) => startWindowDrag(ev, win, card));
      }

      el.windowShelfList.appendChild(card);
    }

    return virtualCount;
  } catch (err) {
    if (gen !== refreshWindowsGen) return lastVirtualWindowCount;
    el.windowShelfList.innerHTML = "";
    const empty = document.createElement("div");
    empty.className = "window-shelf-empty";
    empty.textContent = `Failed to list windows: ${formatError(err)}`;
    el.windowShelfList.appendChild(empty);
    return 0;
  }
}

function setWindowShelfOpen(open: boolean, skipRefresh = false): void {
  const changed = Boolean(el.windowShelf.hidden) !== !open;
  el.windowShelf.hidden = !open;
  el.windowShelfBtn.setAttribute("aria-expanded", String(open));
  if (changed) {
    exitPortalOnLayoutChange();
  }
  if (open && !skipRefresh) {
    void refreshWindows();
  }
}

function syncDisplayDimensions(width: number, height: number): void {
  if (width > 0 && height > 0 && (width !== displayWidth || height !== displayHeight)) {
    displayWidth = width;
    displayHeight = height;
    el.viewportFrame.style.setProperty("--display-aspect", String(displayWidth / displayHeight));
    renderHeaderStatus();
  }
}

async function renderFrameBlob(blob: Blob): Promise<void> {
  const ctx = el.viewportCanvas.getContext("2d");
  if (!ctx) return;

  if (typeof createImageBitmap === "function") {
    const bitmap = await createImageBitmap(blob);
    try {
      syncDisplayDimensions(bitmap.width, bitmap.height);
      if (el.viewportCanvas.width !== bitmap.width || el.viewportCanvas.height !== bitmap.height) {
        el.viewportCanvas.width = bitmap.width;
        el.viewportCanvas.height = bitmap.height;
      }
      ctx.drawImage(bitmap, 0, 0);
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
      image.onerror = () => reject(new Error("Failed to decode preview frame"));
      image.src = objectURL;
    });
    const w = img.naturalWidth || img.width;
    const h = img.naturalHeight || img.height;
    if (w > 0 && h > 0) {
      syncDisplayDimensions(w, h);
      if (el.viewportCanvas.width !== w || el.viewportCanvas.height !== h) {
        el.viewportCanvas.width = w;
        el.viewportCanvas.height = h;
      }
      ctx.drawImage(img, 0, 0);
    }
  } finally {
    URL.revokeObjectURL(objectURL);
  }
}

function markStreamLive(): void {
  streamLive = true;
  el.viewportCanvas.classList.add("stream-canvas--live");
  el.viewportPlaceholder.classList.add("viewport-placeholder--hidden");
}

function markStreamOffline(): void {
  streamLive = false;
  el.viewportCanvas.classList.remove("stream-canvas--live");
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
  if (streamAbort) {
    streamAbort.abort();
  }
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
        if (gen !== streamGeneration || controller.signal.aborted) {
          return;
        }
        if (res.status === 204) {
          consecutiveErrors = 0;
          continue;
        }
        if (!res.ok) {
          throw new Error(`HTTP ${res.status}`);
        }
        const seqHeader = res.headers.get("X-Frame-Seq");
        const parsed = Number.parseInt(seqHeader || "", 10);
        if (Number.isFinite(parsed) && parsed > 0) {
          streamLastSeq = parsed;
        } else {
          streamLastSeq += 1;
        }
        const blob = await res.blob();
        if (gen !== streamGeneration || controller.signal.aborted) {
          return;
        }
        if (blob.size > 0) {
          await renderFrameBlob(blob);
          if (gen !== streamGeneration || controller.signal.aborted) {
            return;
          }
          markStreamLive();
        }
        consecutiveErrors = 0;
      } catch {
        if (gen !== streamGeneration || controller.signal.aborted) {
          return;
        }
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
  width: number,
  height: number,
  radius: number
): void {
  const r = Math.min(radius, width / 2, height / 2);
  ctx.beginPath();
  ctx.moveTo(x + r, y);
  ctx.arcTo(x + width, y, x + width, y + height, r);
  ctx.arcTo(x + width, y + height, x, y + height, r);
  ctx.arcTo(x, y + height, x, y, r);
  ctx.arcTo(x, y, x + width, y, r);
  ctx.closePath();
}

function wrapCalloutText(ctx: CanvasRenderingContext2D, text: string, maxWidth: number): string[] {
  const words = text.split(/\s+/).filter(Boolean);
  if (words.length === 0) return [];
  const lines: string[] = [];
  let current = words[0];

  for (let i = 1; i < words.length; i++) {
    const candidate = `${current} ${words[i]}`;
    if (ctx.measureText(candidate).width <= maxWidth) {
      current = candidate;
    } else {
      lines.push(current);
      current = words[i];
      if (lines.length === 2) {
        current = truncateText(`${current} ${words.slice(i + 1).join(" ")}`.trim(), 38);
        break;
      }
    }
  }
  lines.push(current);
  return lines.slice(0, 3);
}

function drawPointAtCallout(
  ctx: CanvasRenderingContext2D,
  callout: PointAtCallout,
  now: number,
  cssWidth: number,
  cssHeight: number
): void {
  const age = now - callout.bornAt;
  if (age >= callout.ttlMs) {
    pointAtCallout = null;
    return;
  }

  const fadeIn = Math.min(1, age / 150);
  const fadeOut = Math.min(1, (callout.ttlMs - age) / 380);
  const alpha = Math.max(0, Math.min(fadeIn, fadeOut));
  if (alpha <= 0.01) return;

  const cx = callout.nx * cssWidth;
  const cy = callout.ny * cssHeight;

  const pulseCycle = (age % 1200) / 1200;
  const sonarRadius = 16 + (1 - (1 - pulseCycle) * (1 - pulseCycle)) * 24;
  const sonarAlpha = (1 - pulseCycle) * 0.52 * alpha;
  const coreRadius = 17 + Math.sin(age * 0.0065) * 1.6;

  ctx.save();

  const glow = ctx.createRadialGradient(cx, cy, 2, cx, cy, coreRadius + 8);
  glow.addColorStop(0, `rgba(16, 185, 129, ${(0.18 * alpha).toFixed(3)})`);
  glow.addColorStop(1, "rgba(16, 185, 129, 0)");
  ctx.beginPath();
  ctx.arc(cx, cy, coreRadius + 8, 0, Math.PI * 2);
  ctx.fillStyle = glow;
  ctx.fill();

  ctx.beginPath();
  ctx.arc(cx, cy, sonarRadius, 0, Math.PI * 2);
  ctx.strokeStyle = `rgba(16, 185, 129, ${sonarAlpha.toFixed(3)})`;
  ctx.lineWidth = 2;
  ctx.stroke();

  ctx.beginPath();
  ctx.arc(cx, cy, coreRadius, 0, Math.PI * 2);
  ctx.strokeStyle = `rgba(255, 255, 255, ${(0.88 * alpha).toFixed(3)})`;
  ctx.lineWidth = 4.2;
  ctx.stroke();

  ctx.beginPath();
  ctx.arc(cx, cy, coreRadius, 0, Math.PI * 2);
  ctx.strokeStyle = `rgba(5, 150, 105, ${(0.96 * alpha).toFixed(3)})`;
  ctx.lineWidth = 2.2;
  ctx.stroke();

  if (callout.label) {
    ctx.font = '500 12px -apple-system, BlinkMacSystemFont, "SF Pro Text", system-ui, sans-serif';
    const maxTextWidth = Math.max(100, Math.min(256, cssWidth - 52));
    const lines = wrapCalloutText(ctx, callout.label, maxTextWidth);
    if (lines.length > 0) {
      let measuredMax = 0;
      for (const line of lines) {
        measuredMax = Math.max(measuredMax, ctx.measureText(line).width);
      }

      const padX = 11;
      const padY = 7;
      const dotReserve = 13;
      const lineHeight = 16;
      const boxW = Math.ceil(measuredMax + padX * 2 + dotReserve);
      const boxH = lines.length * lineHeight + padY * 2;
      const gap = coreRadius + 12;

      const placeBelow = cy - gap - boxH < 8;
      const boxY = placeBelow
        ? Math.min(cssHeight - boxH - 8, cy + gap)
        : Math.max(8, cy - gap - boxH);
      const boxX = Math.min(Math.max(8, cx - boxW / 2), Math.max(8, cssWidth - boxW - 8));

      const stemY1 = placeBelow ? cy + coreRadius + 2 : cy - coreRadius - 2;
      const stemY2 = placeBelow ? boxY : boxY + boxH;
      const stemX = Math.min(Math.max(boxX + 12, cx), boxX + boxW - 12);

      ctx.beginPath();
      ctx.moveTo(cx, stemY1);
      ctx.lineTo(stemX, stemY2);
      ctx.strokeStyle = `rgba(5, 150, 105, ${(0.75 * alpha).toFixed(3)})`;
      ctx.lineWidth = 1.6;
      ctx.stroke();

      ctx.save();
      ctx.globalAlpha = alpha;
      traceRoundedRect(ctx, boxX, boxY, boxW, boxH, 8);
      ctx.shadowColor = "rgba(15, 23, 42, 0.24)";
      ctx.shadowBlur = 14;
      ctx.shadowOffsetX = 0;
      ctx.shadowOffsetY = 4;
      ctx.fillStyle = "rgba(17, 17, 17, 0.92)";
      ctx.fill();

      ctx.shadowColor = "transparent";
      ctx.lineWidth = 1;
      ctx.strokeStyle = "rgba(255, 255, 255, 0.18)";
      ctx.stroke();

      ctx.beginPath();
      ctx.arc(boxX + padX + 3.5, boxY + padY + lineHeight / 2, 3.2, 0, Math.PI * 2);
      ctx.fillStyle = "#34d399";
      ctx.fill();

      ctx.fillStyle = "#f8fafc";
      ctx.textAlign = "left";
      ctx.textBaseline = "middle";
      const textX = boxX + padX + dotReserve;
      for (let i = 0; i < lines.length; i++) {
        const lineY = boxY + padY + i * lineHeight + lineHeight / 2;
        ctx.fillText(lines[i], textX, lineY);
      }
      ctx.restore();
    }
  }

  ctx.restore();
}

function setupCanvasOverlay(): void {
  const ctx = el.overlayCanvas.getContext("2d");
  if (!ctx) return;

  let cssWidth = 0;
  let cssHeight = 0;
  let hadDrawing = false;
  let lastFrameAt = 0;
  let lastStaticSig = "";

  const resize = (): void => {
    const rect = el.viewportFrame.getBoundingClientRect();
    const dpr = Math.min(window.devicePixelRatio || 1, 2);
    cssWidth = Math.max(1, rect.width);
    cssHeight = Math.max(1, rect.height);
    const targetW = Math.round(cssWidth * dpr);
    const targetH = Math.round(cssHeight * dpr);
    if (el.overlayCanvas.width !== targetW || el.overlayCanvas.height !== targetH) {
      el.overlayCanvas.width = targetW;
      el.overlayCanvas.height = targetH;
    }
    ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
    lastStaticSig = "";
  };

  resize();
  new ResizeObserver(resize).observe(el.viewportFrame);

  const render = (now: number): void => {
    const dt = lastFrameAt > 0 ? Math.min(Math.max(now - lastFrameAt, 0), 100) : 16;
    lastFrameAt = now;

    const showDragPreview = humanControl && Boolean(viewportPress?.moved);
    const showPortalCursor = humanControl && portalCursor.visible;
    const active =
      rings.length > 0 ||
      pointAtCallout !== null ||
      highRisk.active ||
      agentCursor.visible ||
      showDragPreview ||
      showPortalCursor;
    if (!active) {
      if (hadDrawing) {
        ctx.clearRect(0, 0, cssWidth, cssHeight);
        hadDrawing = false;
        lastStaticSig = "";
      }
      window.requestAnimationFrame(render);
      return;
    }

    const agentIsMoving =
      agentCursor.visible &&
      (agentCursor.nx !== agentCursor.targetNx || agentCursor.ny !== agentCursor.targetNy);
    const isDynamic =
      rings.length > 0 ||
      pointAtCallout !== null ||
      highRisk.active ||
      showDragPreview ||
      showPortalCursor ||
      agentWaypoints.length > 0 ||
      agentIsMoving ||
      (agentCursor.visible && (now < agentCursor.pressedUntil || agentCursor.dragFromNx !== null));

    const lowerState = controlState.toLowerCase();
    const isAiActive =
      lowerState === "thinking" ||
      lowerState === "acting" ||
      lowerState === "executing" ||
      pointAtCallout !== null ||
      isRiskState(controlState) ||
      highRisk.active;
    const agentOpacity = isAiActive ? 1.0 : humanControl ? 0.35 : 0.55;

    if (!isDynamic && agentCursor.visible) {
      const staticSig = `${cssWidth}|${cssHeight}|${agentCursor.nx}|${agentCursor.ny}|${agentCursor.risk ? 1 : 0}|${agentOpacity}`;
      if (hadDrawing && staticSig === lastStaticSig) {
        window.requestAnimationFrame(render);
        return;
      }
      lastStaticSig = staticSig;
    } else {
      lastStaticSig = "";
    }

    ctx.clearRect(0, 0, cssWidth, cssHeight);
    hadDrawing = true;

    for (let i = rings.length - 1; i >= 0; i--) {
      const r = rings[i];
      const age = now - r.bornAt;
      if (age >= RING_TTL_MS) {
        rings.splice(i, 1);
        continue;
      }
      const progress = age / RING_TTL_MS;
      const eased = 1 - (1 - progress) * (1 - progress);
      const radius = 6 + eased * 18;
      const baseAlpha = r.variant === "risk" ? 0.8 : r.variant === "human" ? 0.65 : 0.55;
      const alpha = (1 - progress) * baseAlpha;
      ctx.beginPath();
      ctx.arc(r.x * cssWidth, r.y * cssHeight, radius, 0, Math.PI * 2);
      ctx.strokeStyle =
        r.variant === "risk"
          ? `rgba(220, 38, 38, ${alpha.toFixed(3)})`
          : r.variant === "human"
            ? `rgba(37, 99, 235, ${alpha.toFixed(3)})`
            : `rgba(17, 17, 17, ${alpha.toFixed(3)})`;
      ctx.lineWidth = 1.5;
      ctx.stroke();
    }

    if (pointAtCallout) {
      drawPointAtCallout(ctx, pointAtCallout, now, cssWidth, cssHeight);
    }

    if (showDragPreview && viewportPress) {
      const sx = viewportPress.startNx * cssWidth;
      const sy = viewportPress.startNy * cssHeight;
      const ex = viewportPress.currNx * cssWidth;
      const ey = viewportPress.currNy * cssHeight;

      ctx.save();
      ctx.beginPath();
      ctx.setLineDash([4, 3]);
      ctx.moveTo(sx, sy);
      ctx.lineTo(ex, ey);
      ctx.strokeStyle = "rgba(37, 99, 235, 0.78)";
      ctx.lineWidth = 1.5;
      ctx.stroke();

      ctx.setLineDash([]);
      ctx.beginPath();
      ctx.arc(sx, sy, 3, 0, Math.PI * 2);
      ctx.fillStyle = "#2563eb";
      ctx.fill();

      ctx.beginPath();
      ctx.arc(ex, ey, 3.5, 0, Math.PI * 2);
      ctx.strokeStyle = "#2563eb";
      ctx.lineWidth = 1.5;
      ctx.stroke();
      ctx.restore();
    }

    if (highRisk.active) {
      const elapsed = now - highRisk.startedAt;
      const remaining = Math.max(0, highRisk.durationMs - elapsed);
      const ratio = remaining / highRisk.durationMs;
      el.highRiskCountdown.textContent = `${(remaining / 1000).toFixed(1)}s`;

      if (remaining === 0 && !highRisk.submitted) {
        lockHighRiskSubmission();
        void rpc("ApproveHighRisk")
          .then(() => clearHighRisk())
          .catch((err) => {
            clearHighRisk();
            showError(`Auto-approve failed: ${formatError(err)}`);
          });
      }

      const cx = highRisk.x * cssWidth;
      const cy = highRisk.y * cssHeight;
      const ringRadius = 20;

      ctx.beginPath();
      ctx.arc(cx, cy, ringRadius, 0, Math.PI * 2);
      ctx.strokeStyle = "rgba(220, 38, 38, 0.2)";
      ctx.lineWidth = 2;
      ctx.stroke();

      ctx.beginPath();
      ctx.arc(cx, cy, ringRadius, -Math.PI / 2, -Math.PI / 2 + Math.PI * 2 * ratio);
      ctx.strokeStyle = "rgba(220, 38, 38, 0.8)";
      ctx.lineWidth = 2;
      ctx.stroke();
    }

    if (agentCursor.visible) {
      const distBeforePop = Math.hypot(
        agentCursor.targetNx - agentCursor.nx,
        agentCursor.targetNy - agentCursor.ny
      );
      if (agentWaypoints.length > 0 && now >= agentWaypoints[0].minAt && distBeforePop < 0.02) {
        const next = agentWaypoints.shift()!;
        agentCursor.targetNx = next.nx;
        agentCursor.targetNy = next.ny;
        agentCursor.risk = next.risk;
        if (next.dragFromNx !== undefined && next.dragFromNy !== undefined) {
          agentCursor.dragFromNx = next.dragFromNx;
          agentCursor.dragFromNy = next.dragFromNy;
          agentCursor.dragTraceUntil = now + 520;
        } else {
          agentCursor.dragFromNx = null;
          agentCursor.dragFromNy = null;
          agentCursor.dragTraceUntil = 0;
        }
        if (next.pulse) {
          agentCursor.pressedUntil = now + 220;
          pushClickRingNormalized(next.nx, next.ny, next.risk ? "risk" : "agent");
        } else {
          lastCursor = { x: next.nx, y: next.ny };
        }
      }

      const dx = agentCursor.targetNx - agentCursor.nx;
      const dy = agentCursor.targetNy - agentCursor.ny;
      const dist = Math.hypot(dx, dy);
      if (dist <= 0.0005) {
        agentCursor.nx = agentCursor.targetNx;
        agentCursor.ny = agentCursor.targetNy;
      } else {
        const step = 1 - Math.exp(-dt * 0.022);
        agentCursor.nx += dx * step;
        agentCursor.ny += dy * step;
      }

      const opacity = agentOpacity;
      const fillHex = agentCursor.risk ? "#dc2626" : "#111111";
      const cx = agentCursor.nx * cssWidth;
      const cy = agentCursor.ny * cssHeight;

      if (agentCursor.dragFromNx !== null && agentCursor.dragFromNy !== null) {
        const remainingTrace = agentCursor.dragTraceUntil - now;
        if (remainingTrace > 0 || dist > 0.001) {
          const sx = agentCursor.dragFromNx * cssWidth;
          const sy = agentCursor.dragFromNy * cssHeight;
          const traceFactor = dist > 0.001 ? 1 : Math.min(Math.max(remainingTrace / 220, 0), 1);
          const traceAlpha = 0.52 * traceFactor * opacity;

          ctx.save();
          ctx.beginPath();
          ctx.setLineDash([4, 3]);
          ctx.moveTo(sx, sy);
          ctx.lineTo(cx, cy);
          ctx.strokeStyle = agentCursor.risk
            ? `rgba(220, 38, 38, ${traceAlpha.toFixed(3)})`
            : `rgba(17, 17, 17, ${traceAlpha.toFixed(3)})`;
          ctx.lineWidth = 1.5;
          ctx.stroke();

          ctx.setLineDash([]);
          ctx.beginPath();
          ctx.arc(sx, sy, 2.5, 0, Math.PI * 2);
          ctx.fillStyle = agentCursor.risk
            ? `rgba(220, 38, 38, ${(traceAlpha * 1.25).toFixed(3)})`
            : `rgba(17, 17, 17, ${(traceAlpha * 1.25).toFixed(3)})`;
          ctx.fill();
          ctx.restore();
        } else {
          agentCursor.dragFromNx = null;
          agentCursor.dragFromNy = null;
        }
      }

      ctx.save();
      ctx.globalAlpha = opacity;
      ctx.translate(cx, cy);
      if (now < agentCursor.pressedUntil) {
        ctx.scale(0.92, 0.92);
      }

      ctx.beginPath();
      ctx.moveTo(0, 0);
      ctx.lineTo(1.5, 17.5);
      ctx.lineTo(6.8, 12.6);
      ctx.lineTo(14.8, 11.4);
      ctx.closePath();

      ctx.shadowColor = "rgba(0, 0, 0, 0.22)";
      ctx.shadowBlur = 3;
      ctx.shadowOffsetX = 0;
      ctx.shadowOffsetY = 1;
      ctx.fillStyle = fillHex;
      ctx.fill();

      ctx.shadowColor = "transparent";
      ctx.lineJoin = "round";
      ctx.lineCap = "round";
      ctx.lineWidth = 1.75;
      ctx.strokeStyle = "#ffffff";
      ctx.stroke();

      const pillW = 22;
      const pillH = 14;
      const pillX = cx + 11 + pillW > cssWidth - 2 ? -pillW - 4 : 11;
      const pillY = cy + 13 + pillH > cssHeight - 2 ? -pillH - 4 : 13;

      traceRoundedRect(ctx, pillX, pillY, pillW, pillH, 4);
      ctx.shadowColor = "rgba(0, 0, 0, 0.18)";
      ctx.shadowBlur = 2;
      ctx.shadowOffsetX = 0;
      ctx.shadowOffsetY = 1;
      ctx.fillStyle = fillHex;
      ctx.fill();

      ctx.shadowColor = "transparent";
      ctx.lineWidth = 1;
      ctx.strokeStyle = "#ffffff";
      ctx.stroke();

      ctx.fillStyle = "#ffffff";
      ctx.font = '600 9px -apple-system, BlinkMacSystemFont, "SF Pro Text", system-ui, sans-serif';
      ctx.textAlign = "center";
      ctx.textBaseline = "middle";
      ctx.fillText("AI", pillX + pillW / 2, pillY + pillH / 2 + 0.5);

      ctx.restore();
    }

    if (showPortalCursor) {
      const px = portalCursor.nx * cssWidth;
      const py = portalCursor.ny * cssHeight;
      ctx.save();
      ctx.translate(px, py);
      if (portalCursor.pressed) {
        ctx.scale(0.92, 0.92);
      }
      drawHumanChevron(ctx);
      ctx.restore();
    }

    window.requestAnimationFrame(render);
  };

  window.requestAnimationFrame(render);
}

function isEditableTarget(target: EventTarget | null): boolean {
  if (!(target instanceof HTMLElement)) return false;
  if (
    target instanceof HTMLInputElement ||
    target instanceof HTMLTextAreaElement ||
    target instanceof HTMLSelectElement
  ) {
    return true;
  }
  return target.isContentEditable;
}

function setupControls(): void {
  el.modeSilentBtn.addEventListener("click", () => {
    void switchLiveMode("silent");
  });

  el.modeVoiceBtn.addEventListener("click", () => {
    void switchLiveMode("voice");
  });

  el.micBtn.addEventListener("click", () => {
    void toggleMicStream();
  });

  el.windowShelfBtn.addEventListener("click", () => {
    setWindowShelfOpen(Boolean(el.windowShelf.hidden));
  });

  el.windowRefreshBtn.addEventListener("click", () => {
    void refreshWindows();
  });

  el.windowShelfCloseBtn.addEventListener("click", () => {
    setWindowShelfOpen(false);
  });

  el.modelSelect.addEventListener("change", async () => {
    const selectedID = el.modelSelect.value;
    const selectedLabel = el.modelSelect.selectedOptions[0]?.textContent || selectedID;
    const snapSeq = eventSeq;
    try {
      const res = await rpc("SetModel", selectedID);
      await syncStatusOrRefresh(res, snapSeq);
      showToast(`Model switched to ${selectedLabel}`);
    } catch (err) {
      showError(`Failed to switch model: ${formatError(err)}`);
      try {
        await fetchStatusSnapshot();
      } catch {
      }
    }
  });

  el.stopTaskBtn.addEventListener("click", async () => {
    if (el.stopTaskBtn.disabled) return;
    el.stopTaskBtn.disabled = true;
    flushAudioPlayback();
    const lockedHighRisk = highRisk.active && !highRisk.submitted;
    if (lockedHighRisk) {
      lockHighRiskSubmission();
    }
    const snapSeq = eventSeq;
    try {
      const res = await rpc("StopTask");
      clearPortalState();
      resetInputInjectionState();
      agentWaypoints.length = 0;
      pointAtCallout = null;
      if (highRisk.active) {
        clearHighRisk();
      }
      await syncStatusOrRefresh(res, snapSeq);
      showToast("Task stopped");
    } catch (err) {
      if (lockedHighRisk && highRisk.active) {
        highRisk.submitted = false;
        el.highRiskApprove.disabled = false;
        el.highRiskReject.disabled = false;
      }
      showError(`Failed to stop task: ${formatError(err)}`);
    } finally {
      el.stopTaskBtn.disabled = false;
    }
  });

  el.takeoverBtn.addEventListener("click", async () => {
    if (el.takeoverBtn.disabled) return;
    el.takeoverBtn.disabled = true;
    const hadActiveTask = hasActiveTask;
    const lockedHighRisk = highRisk.active && !highRisk.submitted;
    if (lockedHighRisk) {
      lockHighRiskSubmission();
    }
    const snapSeq = eventSeq;
    try {
      const res = await rpc("ToggleHumanControl");
      await syncStatusOrRefresh(res, snapSeq);
      if (humanControl) {
        el.viewportFrame.focus({ preventScroll: true });
        showToast("Human control active");
      } else {
        showToast(hadActiveTask || hasActiveTask ? "AI resumed" : "Human control ended");
      }
    } catch (err) {
      if (lockedHighRisk && highRisk.active) {
        highRisk.submitted = false;
        el.highRiskApprove.disabled = false;
        el.highRiskReject.disabled = false;
      }
      showError(`Failed to toggle control: ${formatError(err)}`);
    } finally {
      el.takeoverBtn.disabled = false;
    }
  });

  el.transcriptToggleBtn.addEventListener("click", () => {
    transcriptCollapsed = !transcriptCollapsed;
    el.transcriptPanel.classList.toggle("transcript-panel--collapsed", transcriptCollapsed);
    el.transcriptToggleBtn.setAttribute("aria-pressed", String(!transcriptCollapsed));
    exitPortalOnLayoutChange();
  });

  el.transcriptClearBtn.addEventListener("click", () => {
    currentTurnNumber = 0;
    currentTurnItemsEl = null;
    activeVoiceBubble = null;
    lastRenderedNoteKey = "";
    lastRenderedActionKey = "";
    pendingUserMessages.length = 0;
    pointAtCallout = null;
    agentCursor.visible = false;
    agentCursor.risk = false;
    agentCursor.dragFromNx = null;
    agentCursor.dragFromNy = null;
    agentCursor.dragTraceUntil = 0;
    agentWaypoints.length = 0;
    lastScheduledCursor = { nx: -1, ny: -1, at: 0, action: "" };
    el.transcriptList.innerHTML = '<div class="transcript-empty">No activity yet</div>';
    if (!hasActiveTask && window.mygo) {
      void rpc("ClearSession").catch(() => {});
    }
  });

  el.errorBannerClose.addEventListener("click", () => {
    showError("");
  });

  el.vddBannerClose.addEventListener("click", () => {
    vddBannerDismissed = true;
    renderVirtualDisplayGuidance();
  });

  el.vddInstallBtn.addEventListener("click", async () => {
    if (el.vddInstallBtn.disabled) return;
    el.vddInstallBtn.disabled = true;
    el.vddInstallBtn.dataset.busy = "1";
    const prevLabel = el.vddInstallBtn.textContent;
    el.vddInstallBtn.textContent = "Installing…";
    const snapSeq = eventSeq;
    try {
      const res = await rpc("InstallVirtualDisplay");
      showError("");
      const snap = await syncStatusOrRefresh(res, snapSeq);
      if (snap.display?.virtual || snap.vdd?.active) {
        showToast("Virtual display enabled");
        await refreshWindows();
      } else {
        showToast("Driver installed. Click Re-check or restart HachimiLive if display is not yet active.", true);
      }
    } catch (err) {
      const msg = formatError(err);
      showError(msg);
      showToast(msg, true);
    } finally {
      delete el.vddInstallBtn.dataset.busy;
      if (!vddState?.installing) {
        el.vddInstallBtn.textContent = prevLabel;
        el.vddInstallBtn.disabled = false;
      }
    }
  });

  el.permScreenBtn.addEventListener("click", async () => {
    el.permScreenBtn.disabled = true;
    const snapSeq = eventSeq;
    try {
      const res = await rpc("OpenPermissionSettings", "screen");
      await syncStatusOrRefresh(res, snapSeq);
      showToast("Opened Screen Recording settings");
    } catch (err) {
      const msg = formatError(err);
      showError(msg);
      showToast(msg, true);
    } finally {
      el.permScreenBtn.disabled = false;
    }
  });

  el.permAxBtn.addEventListener("click", async () => {
    el.permAxBtn.disabled = true;
    const snapSeq = eventSeq;
    try {
      const res = await rpc("OpenPermissionSettings", "accessibility");
      await syncStatusOrRefresh(res, snapSeq);
      showToast("Opened Accessibility settings");
    } catch (err) {
      const msg = formatError(err);
      showError(msg);
      showToast(msg, true);
    } finally {
      el.permAxBtn.disabled = false;
    }
  });

  el.permRetryBtn.addEventListener("click", async () => {
    el.permRetryBtn.disabled = true;
    const origText = el.permRetryBtn.textContent;
    el.permRetryBtn.textContent = "Checking…";
    const snapSeq = eventSeq;
    try {
      const res = await rpc("RetryDisplayInit");
      const snap = await syncStatusOrRefresh(res, snapSeq);
      if (!snap.error) {
        showError("");
      }
      if (screenGranted && !streamLive) {
        startStreamLoop(true);
      }
      if (screenGranted && axTrusted) {
        showToast("Permissions granted");
        const virtualCount = await refreshWindows();
        if (virtualCount === 0) {
          setWindowShelfOpen(true, true);
        }
      } else if (screenGranted) {
        showToast("Accessibility permission still required");
        void refreshWindows();
      } else {
        showToast("Permissions not detected yet. Restart HachimiLive after enabling.", true);
      }
    } catch (err) {
      const msg = formatError(err);
      showError(msg);
      showToast(msg, true);
    } finally {
      el.permRetryBtn.textContent = origText;
      el.permRetryBtn.disabled = false;
    }
  });

  el.highRiskApprove.addEventListener("click", async () => {
    if (!highRisk.active || highRisk.submitted) return;
    lockHighRiskSubmission();
    try {
      await rpc("ApproveHighRisk");
      clearHighRisk();
      showToast("Action approved");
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
      showToast("Action cancelled");
    } catch (err) {
      clearHighRisk();
      showError(`Cancel failed: ${formatError(err)}`);
    }
  });

  el.commandInput.addEventListener("compositionstart", () => {
    commandComposing = true;
  });

  el.commandInput.addEventListener("compositionend", () => {
    commandComposing = false;
    commandCompositionEndedAt = performance.now();
  });

  el.commandInput.addEventListener("blur", () => {
    commandComposing = false;
  });

  el.commandInput.addEventListener("keydown", (e) => {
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

  el.commandForm.addEventListener("submit", async (e) => {
    e.preventDefault();
    const text = el.commandInput.value.trim();
    if (!text) return;
    ensurePlaybackContext();
    el.commandInput.value = "";
    pendingUserMessages.push(text);
    appendUserTranscript(text, hasActiveTask);
    try {
      await rpc("SubmitOrSteer", text);
      clearPortalState();
    } catch (err) {
      const idx = pendingUserMessages.lastIndexOf(text);
      if (idx !== -1) {
        pendingUserMessages.splice(idx, 1);
      }
      if (el.commandInput.value === "") {
        el.commandInput.value = text;
      }
      showError(`Send failed: ${formatError(err)}`);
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
      if (humanControl && document.activeElement === el.viewportFrame) {
        return;
      }
      if (isEditableTarget(e.target) || isEditableTarget(document.activeElement)) {
        return;
      }
      e.preventDefault();
      void toggleMicStream();
      return;
    }

    if (e.key !== "Escape") return;

    if (humanControl && document.activeElement === el.viewportFrame) {
      return;
    }

    if (highRisk.active) {
      e.preventDefault();
      if (highRisk.submitted) return;
      lockHighRiskSubmission();
      try {
        await rpc("RejectHighRisk");
        clearHighRisk();
        showToast("Action cancelled");
      } catch (err) {
        clearHighRisk();
        showError(`Cancel failed: ${formatError(err)}`);
      }
      return;
    }

    if (!el.windowShelf.hidden) {
      e.preventDefault();
      setWindowShelfOpen(false);
    }
  });
}

async function boot(): Promise<void> {
  el.viewportFrame.style.setProperty("--human-cursor", buildHumanCursorCSS());
  renderLiveMode();
  renderLiveTelemetry();
  setupStream();
  setupCanvasOverlay();
  setupViewportInput();
  setupControls();

  if (window.mygo) {
    window.mygo.on<OrchestratorEvent>("hachimi:event", handleOrchestratorEvent);
    try {
      await fetchStatusSnapshot();
    } catch (err) {
      showError(`Failed to load status: ${formatError(err)}`);
    }
    const virtualCount = await refreshWindows();
    if (!initialShelfAutoChecked) {
      initialShelfAutoChecked = true;
      if (screenGranted && axTrusted && virtualCount === 0) {
        setWindowShelfOpen(true, true);
      }
    }
  } else {
    el.statusDot.className = "status-dot status-dot--warn";
    el.statusText.textContent = "Preview";
  }
}

void boot();

export {};

