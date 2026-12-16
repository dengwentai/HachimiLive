import { mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import {
  ACTIVE_THRESHOLD,
  FrameRing,
  GRID_CELLS,
  GRID_H,
  GRID_W,
  RingFrame,
  STABLE_THRESHOLD,
  classify,
  diffRatio,
  shouldSettleEarly,
} from "./classifier.ts";

let VIEWPORT_WIDTH = 1280;
let VIEWPORT_HEIGHT = 800;

type ImageFormat = "png" | "jpeg";

interface ServerConfig {
  port: number;
  format: ImageFormat;
  jpegQuality: number;
  settleMs: number;
  width: number;
  height: number;
}

interface PixelBox {
  x1: number;
  y1: number;
  x2: number;
  y2: number;
}

interface ActionInput {
  a: string;
  x?: number;
  y?: number;
  x2?: number;
  y2?: number;
  dy?: number;
  dx?: number;
  ms?: number;
  t?: string;
  k?: string;
  box?: PixelBox;
}

interface CaptureResponse {
  seq: number;
  width: number;
  height: number;
  status: string;
  diff_ratio: number;
  timestamps_ms: number[];
  format: ImageFormat;
  frame_b64: string;
  frames_b64?: string[];
}

interface KeySpec {
  key: string;
  code: string;
  vk: number;
  text?: string;
}

const NAMED_KEYS: Record<string, KeySpec> = {
  return: { key: "Enter", code: "Enter", vk: 13, text: "\r" },
  enter: { key: "Enter", code: "Enter", vk: 13, text: "\r" },
  escape: { key: "Escape", code: "Escape", vk: 27 },
  esc: { key: "Escape", code: "Escape", vk: 27 },
  tab: { key: "Tab", code: "Tab", vk: 9 },
  backspace: { key: "Backspace", code: "Backspace", vk: 8 },
  bs: { key: "Backspace", code: "Backspace", vk: 8 },
  delete: { key: "Delete", code: "Delete", vk: 46 },
  del: { key: "Delete", code: "Delete", vk: 46 },
  space: { key: " ", code: "Space", vk: 32, text: " " },
  spacebar: { key: " ", code: "Space", vk: 32, text: " " },
  up: { key: "ArrowUp", code: "ArrowUp", vk: 38 },
  arrowup: { key: "ArrowUp", code: "ArrowUp", vk: 38 },
  down: { key: "ArrowDown", code: "ArrowDown", vk: 40 },
  arrowdown: { key: "ArrowDown", code: "ArrowDown", vk: 40 },
  left: { key: "ArrowLeft", code: "ArrowLeft", vk: 37 },
  arrowleft: { key: "ArrowLeft", code: "ArrowLeft", vk: 37 },
  right: { key: "ArrowRight", code: "ArrowRight", vk: 39 },
  arrowright: { key: "ArrowRight", code: "ArrowRight", vk: 39 },
  home: { key: "Home", code: "Home", vk: 36 },
  end: { key: "End", code: "End", vk: 35 },
  pageup: { key: "PageUp", code: "PageUp", vk: 33 },
  pgup: { key: "PageUp", code: "PageUp", vk: 33 },
  pagedown: { key: "PageDown", code: "PageDown", vk: 34 },
  pgdn: { key: "PageDown", code: "PageDown", vk: 34 },
  f1: { key: "F1", code: "F1", vk: 112 },
  f2: { key: "F2", code: "F2", vk: 113 },
  f3: { key: "F3", code: "F3", vk: 114 },
  f4: { key: "F4", code: "F4", vk: 115 },
  f5: { key: "F5", code: "F5", vk: 116 },
  f6: { key: "F6", code: "F6", vk: 117 },
  f7: { key: "F7", code: "F7", vk: 118 },
  f8: { key: "F8", code: "F8", vk: 119 },
  f9: { key: "F9", code: "F9", vk: 120 },
  f10: { key: "F10", code: "F10", vk: 121 },
  f11: { key: "F11", code: "F11", vk: 122 },
  f12: { key: "F12", code: "F12", vk: 123 },
};

function clamp(val: number, min: number, max: number): number {
  return Math.max(min, Math.min(max, val));
}

function clampPixel(x: number, y: number): { px: number; py: number } {
  return {
    px: clamp(Number.isFinite(x) ? x : 0, 0, VIEWPORT_WIDTH - 1),
    py: clamp(Number.isFinite(y) ? y : 0, 0, VIEWPORT_HEIGHT - 1),
  };
}

function parseArgs(argv: string[]): ServerConfig {
  const cfg: ServerConfig = {
    port: Number(process.env.TRICE_CDP_PORT ?? 0) || 0,
    format: process.env.TRICE_CDP_FORMAT === "png" ? "png" : "jpeg",
    jpegQuality: clamp(Number(process.env.TRICE_CDP_JPEG_QUALITY ?? 55) || 55, 1, 100),
    settleMs: Math.max(0, Number(process.env.TRICE_CDP_SETTLE_MS ?? 220) || 220),
    width: 1280,
    height: 800,
  };

  for (let i = 0; i < argv.length; i++) {
    const raw = argv[i];
    const eqIdx = raw.indexOf("=");
    const flag = eqIdx >= 0 ? raw.slice(0, eqIdx) : raw;
    const nextVal = (): string => {
      if (eqIdx >= 0) return raw.slice(eqIdx + 1);
      i++;
      return argv[i] ?? "";
    };

    switch (flag) {
      case "--port": {
        const n = Number(nextVal());
        if (Number.isInteger(n) && n >= 0 && n <= 65535) cfg.port = n;
        break;
      }
      case "--format": {
        const f = nextVal().toLowerCase();
        if (f === "png" || f === "jpeg") cfg.format = f;
        break;
      }
      case "--jpeg-quality": {
        const q = Number(nextVal());
        if (Number.isFinite(q)) cfg.jpegQuality = clamp(Math.round(q), 1, 100);
        break;
      }
      case "--settle-ms": {
        const ms = Number(nextVal());
        if (Number.isFinite(ms) && ms >= 0) cfg.settleMs = Math.round(ms);
        break;
      }
      case "--viewport": {
        const m = nextVal().trim().toLowerCase().match(/^(\d+)x(\d+)$/);
        if (m) {
          cfg.width = clamp(Number(m[1]), 640, 2560);
          cfg.height = clamp(Number(m[2]), 480, 1600);
        }
        break;
      }
    }
  }
  VIEWPORT_WIDTH = cfg.width;
  VIEWPORT_HEIGHT = cfg.height;
  return cfg;
}

function queryWindowsAppPath(exeName: string): string | null {
  for (const hive of ["HKLM", "HKCU"]) {
    const res = Bun.spawnSync(
      ["reg", "query", `${hive}\\SOFTWARE\\Microsoft\\Windows\\CurrentVersion\\App Paths\\${exeName}`, "/ve"],
      { stdout: "pipe", stderr: "pipe" }
    );
    if (res.exitCode !== 0) continue;
    const out = new TextDecoder().decode(res.stdout);
    const m = out.match(/REG_(?:EXPAND_)?SZ\s+(.+)/i);
    if (m) {
      const candidate = m[1].trim().replace(/^"|"$/g, "");
      if (candidate) return candidate;
    }
  }
  return null;
}

async function findChromeBinary(): Promise<string> {
  const envBin = process.env.TRICE_CHROME_BIN?.trim();
  if (envBin && (await Bun.file(envBin).exists())) {
    return envBin;
  }

  if (process.platform === "win32") {
    for (const exe of ["chrome.exe", "msedge.exe"]) {
      const regPath = queryWindowsAppPath(exe);
      if (regPath && (await Bun.file(regPath).exists())) {
        return regPath;
      }
    }
    const roots = [
      process.env.ProgramFiles,
      process.env["ProgramFiles(x86)"],
      process.env.LOCALAPPDATA,
    ].filter((v): v is string => Boolean(v && v.trim()));
    const relCandidates = [
      ["Google", "Chrome", "Application", "chrome.exe"],
      ["Microsoft", "Edge", "Application", "msedge.exe"],
    ];
    for (const root of roots) {
      for (const parts of relCandidates) {
        const candidate = join(root, ...parts);
        if (await Bun.file(candidate).exists()) {
          return candidate;
        }
      }
    }
  }

  if (process.platform === "darwin") {
    const md = Bun.spawnSync(
      ["mdfind", "kMDItemCFBundleIdentifier == 'com.google.Chrome'"],
      { stdout: "pipe", stderr: "pipe" }
    );
    if (md.exitCode === 0) {
      const lines = new TextDecoder()
        .decode(md.stdout)
        .split(/\r?\n/)
        .map((s) => s.trim())
        .filter(Boolean);
      for (const appBundle of lines) {
        const candidate = join(appBundle, "Contents", "MacOS", "Google Chrome");
        if (await Bun.file(candidate).exists()) {
          return candidate;
        }
      }
    }
  }

  const fromPath =
    Bun.which("google-chrome") ??
    Bun.which("google-chrome-stable") ??
    Bun.which("chromium") ??
    Bun.which("chromium-browser") ??
    Bun.which("chrome") ??
    Bun.which("msedge");
  if (fromPath) {
    return fromPath;
  }

  throw new Error(
    "Chrome/Edge binary not found; set TRICE_CHROME_BIN or install Google Chrome / Chromium"
  );
}

async function waitForDevToolsUrl(
  stderr: ReadableStream<Uint8Array>,
  timeoutMs: number
): Promise<string> {
  const reader = stderr.getReader();
  const decoder = new TextDecoder();
  let buffer = "";

  const drain = async () => {
    try {
      while (true) {
        const { done } = await reader.read();
        if (done) break;
      }
    } catch {}
  };

  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    const remaining = Math.max(1, deadline - Date.now());
    const result = await Promise.race([
      reader.read(),
      Bun.sleep(remaining).then(() => ({ timeout: true as const })),
    ]);

    if ("timeout" in result) {
      break;
    }
    if (result.done) {
      break;
    }
    buffer += decoder.decode(result.value, { stream: true });
    const match = buffer.match(/DevTools listening on (ws:\/\/[^\s]+)/);
    if (match) {
      void drain();
      return match[1];
    }
  }

  throw new Error(`Timed out waiting for Chrome DevTools endpoint (stderr tail: ${buffer.slice(-300)})`);
}

async function findPageTargetWsUrl(debugPort: string, appUrl: string): Promise<string> {
  const deadline = Date.now() + 8000;
  while (Date.now() < deadline) {
    try {
      const resp = await fetch(`http://127.0.0.1:${debugPort}/json/list`);
      if (resp.ok) {
        const targets = (await resp.json()) as Array<{
          type?: string;
          url?: string;
          webSocketDebuggerUrl?: string;
        }>;
        const pageTargets = targets.filter(
          (t) => t.type === "page" && typeof t.webSocketDebuggerUrl === "string"
        );
        const preferred =
          pageTargets.find((t) => t.url?.startsWith(appUrl)) ?? pageTargets[0];
        if (preferred?.webSocketDebuggerUrl) {
          return preferred.webSocketDebuggerUrl;
        }
      }
    } catch {}
    await Bun.sleep(50);
  }
  throw new Error(`No inspectable page target found on debug port ${debugPort}`);
}

class CDPClient {
  private ws: WebSocket;
  private nextId = 1;
  public healthy = true;
  private eventHandlers = new Map<string, Array<(params: any) => void>>();
  private pending = new Map<
    number,
    {
      resolve: (val: any) => void;
      reject: (err: Error) => void;
      timer: ReturnType<typeof setTimeout>;
    }
  >();

  private constructor(ws: WebSocket) {
    this.ws = ws;
    this.ws.addEventListener("message", (ev) => {
      let msg: any;
      try {
        msg = JSON.parse(typeof ev.data === "string" ? ev.data : new TextDecoder().decode(ev.data as ArrayBuffer));
      } catch {
        return;
      }
      if (typeof msg.id === "number") {
        const entry = this.pending.get(msg.id);
        if (!entry) return;
        clearTimeout(entry.timer);
        this.pending.delete(msg.id);
        if (msg.error) {
          entry.reject(new Error(`CDP ${msg.error.code ?? ""}: ${msg.error.message ?? "unknown error"}`));
        } else {
          entry.resolve(msg.result);
        }
      } else if (typeof msg.method === "string") {
        const handlers = this.eventHandlers.get(msg.method);
        if (handlers) {
          for (const h of handlers) {
            try { h(msg.params); } catch {}
          }
        }
      }
    });

    const failAll = (reason: string) => {
      this.healthy = false;
      for (const [id, entry] of this.pending.entries()) {
        clearTimeout(entry.timer);
        entry.reject(new Error(reason));
        this.pending.delete(id);
      }
    };

    this.ws.addEventListener("close", () => failAll("CDP WebSocket closed"));
    this.ws.addEventListener("error", () => failAll("CDP WebSocket error"));
  }

  static connect(wsUrl: string, timeoutMs = 8000): Promise<CDPClient> {
    return new Promise((resolve, reject) => {
      const ws = new WebSocket(wsUrl);
      const timer = setTimeout(() => {
        ws.close();
        reject(new Error("Timed out connecting to CDP WebSocket"));
      }, timeoutMs);

      ws.addEventListener(
        "open",
        () => {
          clearTimeout(timer);
          resolve(new CDPClient(ws));
        },
        { once: true }
      );

      ws.addEventListener(
        "error",
        () => {
          clearTimeout(timer);
          reject(new Error(`Failed to connect to CDP WebSocket: ${wsUrl}`));
        },
        { once: true }
      );
    });
  }

  send<T = any>(
    method: string,
    params: Record<string, unknown> = {},
    timeoutMs = 15000
  ): Promise<T> {
    if (this.ws.readyState !== WebSocket.OPEN) {
      this.healthy = false;
      return Promise.reject(new Error(`CDP WebSocket not open for ${method}`));
    }
    const id = this.nextId++;
    return new Promise<T>((resolve, reject) => {
      const timer = setTimeout(() => {
        this.pending.delete(id);
        this.healthy = false;
        reject(new Error(`CDP timeout waiting for ${method}`));
      }, timeoutMs);
      this.pending.set(id, { resolve, reject, timer });
      this.ws.send(JSON.stringify({ id, method, params }));
    });
  }

  onEvent(method: string, handler: (params: any) => void): void {
    const list = this.eventHandlers.get(method) ?? [];
    list.push(handler);
    this.eventHandlers.set(method, list);
  }

  close(): void {
    try {
      this.ws.close();
    } catch {}
  }
}

async function dispatchKeyCombo(cdp: CDPClient, comboRaw: string): Promise<void> {
  const parts = comboRaw
    .split("+")
    .map((p) => p.trim())
    .filter(Boolean);
  if (parts.length === 0) return;

  let modifiers = 0;
  let hasCmd = false;
  let hasCtrl = false;
  let hasAlt = false;
  let hasShift = false;

  for (let i = 0; i < parts.length - 1; i++) {
    const mod = parts[i].toLowerCase();
    if (mod === "alt" || mod === "option" || mod === "opt") {
      modifiers |= 1;
      hasAlt = true;
    } else if (mod === "ctrl" || mod === "control") {
      modifiers |= 2;
      hasCtrl = true;
    } else if (mod === "cmd" || mod === "command" || mod === "meta" || mod === "super") {
      modifiers |= 4;
      hasCmd = true;
    } else if (mod === "shift") {
      modifiers |= 8;
      hasShift = true;
    }
  }

  const keyToken = parts[parts.length - 1];
  const lower = keyToken.toLowerCase();
  let spec: KeySpec | undefined = NAMED_KEYS[lower];

  if (!spec && keyToken.length === 1) {
    const ch = keyToken;
    if (/[a-zA-Z]/.test(ch)) {
      const upper = ch.toUpperCase();
      spec = {
        key: hasShift ? upper : ch.toLowerCase(),
        code: `Key${upper}`,
        vk: upper.charCodeAt(0),
        text: modifiers === 0 || modifiers === 8 ? (hasShift ? upper : ch.toLowerCase()) : undefined,
      };
    } else if (/[0-9]/.test(ch)) {
      spec = {
        key: ch,
        code: `Digit${ch}`,
        vk: ch.charCodeAt(0),
        text: modifiers === 0 ? ch : undefined,
      };
    } else {
      spec = {
        key: ch,
        code: ch,
        vk: ch.charCodeAt(0),
        text: modifiers === 0 ? ch : undefined,
      };
    }
  }

  if (!spec) {
    spec = { key: keyToken, code: keyToken, vk: 0 };
  }

  let commands: string[] | undefined;
  if ((hasCmd || hasCtrl) && !hasAlt) {
    if (!hasShift) {
      if (lower === "a") commands = ["selectAll"];
      else if (lower === "c") commands = ["copy"];
      else if (lower === "v") commands = ["paste"];
      else if (lower === "x") commands = ["cut"];
      else if (lower === "z") commands = ["undo"];
    } else if (lower === "z") {
      commands = ["redo"];
    }
  }

  // Omit nativeVirtualKeyCode: spec.vk uses platform-independent Windows VK codes,
  // and sending Windows VKs as macOS nativeVirtualKeyCode deadlocks Chrome 154 --headless=new.
  if (commands) {
    await cdp.send("Input.dispatchKeyEvent", {
      type: "rawKeyDown",
      key: spec.key,
      code: spec.code,
      windowsVirtualKeyCode: spec.vk,
      modifiers,
      commands,
    });
    await cdp.send("Input.dispatchKeyEvent", {
      type: "keyUp",
      key: spec.key,
      code: spec.code,
      windowsVirtualKeyCode: spec.vk,
      modifiers,
    });
    return;
  }

  if (spec.text !== undefined && !hasCmd && !hasCtrl && !hasAlt) {
    await cdp.send("Input.dispatchKeyEvent", {
      type: "keyDown",
      key: spec.key,
      code: spec.code,
      windowsVirtualKeyCode: spec.vk,
      modifiers,
      text: spec.text,
      unmodifiedText: spec.text,
    });
    await cdp.send("Input.dispatchKeyEvent", {
      type: "keyUp",
      key: spec.key,
      code: spec.code,
      windowsVirtualKeyCode: spec.vk,
      modifiers,
    });
    return;
  }

  await cdp.send("Input.dispatchKeyEvent", {
    type: "rawKeyDown",
    key: spec.key,
    code: spec.code,
    windowsVirtualKeyCode: spec.vk,
    modifiers,
  });
  await cdp.send("Input.dispatchKeyEvent", {
    type: "keyUp",
    key: spec.key,
    code: spec.code,
    windowsVirtualKeyCode: spec.vk,
    modifiers,
  });
}

async function executeAction(cdp: CDPClient, act: ActionInput): Promise<void> {
  switch (act.a) {
    case "click": {
      const { px, py } = clampPixel(act.x ?? 0, act.y ?? 0);
      await cdp.send("Input.dispatchMouseEvent", {
        type: "mouseMoved",
        x: px,
        y: py,
        button: "none",
        buttons: 0,
      });
      await cdp.send("Input.dispatchMouseEvent", {
        type: "mousePressed",
        x: px,
        y: py,
        button: "left",
        buttons: 1,
        clickCount: 1,
      });
      await cdp.send("Input.dispatchMouseEvent", {
        type: "mouseReleased",
        x: px,
        y: py,
        button: "left",
        buttons: 0,
        clickCount: 1,
      });
      break;
    }

    case "dbl": {
      const { px, py } = clampPixel(act.x ?? 0, act.y ?? 0);
      await cdp.send("Input.dispatchMouseEvent", {
        type: "mouseMoved",
        x: px,
        y: py,
        button: "none",
        buttons: 0,
      });
      for (const clickCount of [1, 2]) {
        await cdp.send("Input.dispatchMouseEvent", {
          type: "mousePressed",
          x: px,
          y: py,
          button: "left",
          buttons: 1,
          clickCount,
        });
        await cdp.send("Input.dispatchMouseEvent", {
          type: "mouseReleased",
          x: px,
          y: py,
          button: "left",
          buttons: 0,
          clickCount,
        });
      }
      break;
    }

    case "rclick": {
      const { px, py } = clampPixel(act.x ?? 0, act.y ?? 0);
      await cdp.send("Input.dispatchMouseEvent", {
        type: "mouseMoved",
        x: px,
        y: py,
        button: "none",
        buttons: 0,
      });
      await cdp.send("Input.dispatchMouseEvent", {
        type: "mousePressed",
        x: px,
        y: py,
        button: "right",
        buttons: 2,
        clickCount: 1,
      });
      await cdp.send("Input.dispatchMouseEvent", {
        type: "mouseReleased",
        x: px,
        y: py,
        button: "right",
        buttons: 0,
        clickCount: 1,
      });
      break;
    }

    case "hover": {
      const { px, py } = clampPixel(act.x ?? 0, act.y ?? 0);
      await cdp.send("Input.dispatchMouseEvent", {
        type: "mouseMoved",
        x: px,
        y: py,
        button: "none",
        buttons: 0,
      });
      break;
    }

    case "drag": {
      const p1 = clampPixel(act.x ?? 0, act.y ?? 0);
      const p2 = clampPixel(act.x2 ?? 0, act.y2 ?? 0);
      await cdp.send("Input.dispatchMouseEvent", {
        type: "mouseMoved",
        x: p1.px,
        y: p1.py,
        button: "none",
        buttons: 0,
      });
      await cdp.send("Input.dispatchMouseEvent", {
        type: "mousePressed",
        x: p1.px,
        y: p1.py,
        button: "left",
        buttons: 1,
        clickCount: 1,
      });
      const steps = 6;
      for (let i = 1; i <= steps; i++) {
        const frac = i / steps;
        await cdp.send("Input.dispatchMouseEvent", {
          type: "mouseMoved",
          x: p1.px + (p2.px - p1.px) * frac,
          y: p1.py + (p2.py - p1.py) * frac,
          button: "left",
          buttons: 1,
        });
        await Bun.sleep(10);
      }
      await cdp.send("Input.dispatchMouseEvent", {
        type: "mouseReleased",
        x: p2.px,
        y: p2.py,
        button: "left",
        buttons: 0,
        clickCount: 1,
      });
      break;
    }

    case "scroll": {
      const { px, py } = clampPixel(act.x ?? VIEWPORT_WIDTH / 2, act.y ?? VIEWPORT_HEIGHT / 2);
      const dy = Number.isFinite(Number(act.dy)) ? Number(act.dy) : 0;
      const dx = Number.isFinite(Number(act.dx)) ? Number(act.dx) : 0;
      await cdp.send("Input.dispatchMouseEvent", {
        type: "mouseMoved",
        x: px,
        y: py,
        button: "none",
        buttons: 0,
      });
      await cdp.send("Input.dispatchMouseEvent", {
        type: "mouseWheel",
        x: px,
        y: py,
        deltaX: dx,
        deltaY: dy,
      });
      break;
    }

    case "type": {
      const text = act.t ?? "";
      if (text.length > 0) {
        await cdp.send("Input.insertText", { text });
      }
      break;
    }

    case "key": {
      if (act.k) {
        await dispatchKeyCombo(cdp, act.k);
      }
      break;
    }

    case "wait": {
      await Bun.sleep(clamp(act.ms ?? 1000, 100, 5000));
      break;
    }
  }
}

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

async function main() {
  const cfg = parseArgs(Bun.argv.slice(2));
  const appHtmlPath = join(import.meta.dir, "app.html");
  const devV2JsPath = join(import.meta.dir, "dev_v2_tasks.js");
  const holdoutHtmlPath = join(import.meta.dir, "holdout_app.html");
  const gamesHtmlPath = join(import.meta.dir, "games_app.html");
  const gamesHoldoutHtmlPath = join(import.meta.dir, "games_holdout_app.html");
  const hardHtmlPath = join(import.meta.dir, "hard_app.html");
  const hardHoldoutHtmlPath = join(import.meta.dir, "hard_holdout_app.html");
  const frontierHtmlPath = join(import.meta.dir, "frontier_app.html");
  const frontierHoldoutHtmlPath = join(import.meta.dir, "frontier_holdout_app.html");
  if (!(await Bun.file(appHtmlPath).exists())) {
    throw new Error(`Missing app.html at ${appHtmlPath}`);
  }

  const chromeBin = await findChromeBinary();
  let tmpProfileDir = mkdtempSync(join(tmpdir(), "trice-cdp-"));

  let appServer: ReturnType<typeof Bun.serve> | null = null;
  let controlServer: ReturnType<typeof Bun.serve> | null = null;
  let chromeProc: ReturnType<typeof Bun.spawn> | null = null;
  let cdp: CDPClient | null = null;
  let cleanedUp = false;

  const stopChrome = () => {
    try { cdp?.close(); } catch {}
    cdp = null;
    try { chromeProc?.kill(); } catch {}
    chromeProc = null;
    try { rmSync(tmpProfileDir, { recursive: true, force: true }); } catch {}
  };

  const cleanup = () => {
    if (cleanedUp) return;
    cleanedUp = true;
    try { controlServer?.stop(true); } catch {}
    try { appServer?.stop(true); } catch {}
    stopChrome();
  };

  process.on("SIGINT", () => {
    cleanup();
    process.exit(0);
  });
  process.on("SIGTERM", () => {
    cleanup();
    process.exit(0);
  });

  try {
    appServer = Bun.serve({
      hostname: "127.0.0.1",
      port: 0,
      fetch(req) {
        const pathname = new URL(req.url).pathname;
        if (pathname === "/dev_v2_tasks.js") {
          return new Response(Bun.file(devV2JsPath), {
            headers: { "Content-Type": "application/javascript; charset=utf-8", "Cache-Control": "no-store" },
          });
        }
        if (pathname === "/holdout_app.html") {
          return new Response(Bun.file(holdoutHtmlPath), {
            headers: { "Content-Type": "text/html; charset=utf-8", "Cache-Control": "no-store" },
          });
        }
        if (pathname === "/games_app.html") {
          return new Response(Bun.file(gamesHtmlPath), {
            headers: { "Content-Type": "text/html; charset=utf-8", "Cache-Control": "no-store" },
          });
        }
        if (pathname === "/games_holdout_app.html") {
          return new Response(Bun.file(gamesHoldoutHtmlPath), {
            headers: { "Content-Type": "text/html; charset=utf-8", "Cache-Control": "no-store" },
          });
        }
        if (pathname === "/hard_app.html") {
          return new Response(Bun.file(hardHtmlPath), {
            headers: { "Content-Type": "text/html; charset=utf-8", "Cache-Control": "no-store" },
          });
        }
        if (pathname === "/hard_holdout_app.html") {
          return new Response(Bun.file(hardHoldoutHtmlPath), {
            headers: { "Content-Type": "text/html; charset=utf-8", "Cache-Control": "no-store" },
          });
        }
        if (pathname === "/frontier_app.html") {
          return new Response(Bun.file(frontierHtmlPath), {
            headers: { "Content-Type": "text/html; charset=utf-8", "Cache-Control": "no-store" },
          });
        }
        if (pathname === "/frontier_holdout_app.html") {
          return new Response(Bun.file(frontierHoldoutHtmlPath), {
            headers: { "Content-Type": "text/html; charset=utf-8", "Cache-Control": "no-store" },
          });
        }
        return new Response(Bun.file(appHtmlPath), {
          headers: { "Content-Type": "text/html; charset=utf-8", "Cache-Control": "no-store" },
        });
      },
    });
    const appOrigin = `http://127.0.0.1:${appServer.port}`;
    const devUrl = `${appOrigin}/app.html`;
    const holdoutUrl = `${appOrigin}/holdout_app.html`;
    const gamesDevUrl = `${appOrigin}/games_app.html`;
    const gamesHoldoutUrl = `${appOrigin}/games_holdout_app.html`;
    const hardDevUrl = `${appOrigin}/hard_app.html`;
    const hardHoldoutUrl = `${appOrigin}/hard_holdout_app.html`;
    const frontierDevUrl = `${appOrigin}/frontier_app.html`;
    const frontierHoldoutUrl = `${appOrigin}/frontier_holdout_app.html`;

    const lumaHelperScript = `
      try {
        if (document.documentElement) document.documentElement.style.overscrollBehavior = "none";
        document.addEventListener("DOMContentLoaded", () => {
          if (document.documentElement) document.documentElement.style.overscrollBehavior = "none";
          if (document.body) document.body.style.overscrollBehavior = "none";
        });
      } catch {}
      if (!window.__decodeLumaGrid) {
        const __c = new OffscreenCanvas(${GRID_W}, ${GRID_H});
        const __ctx = __c.getContext("2d", { willReadFrequently: true });
        __ctx.imageSmoothingEnabled = false;
        window.__decodeLumaGrid = async (b64, mime) => {
          const bin = atob(b64);
          const bytes = new Uint8Array(bin.length);
          for (let i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i);
          const bmp = await createImageBitmap(new Blob([bytes], { type: mime || "image/jpeg" }));
          __ctx.drawImage(bmp, 0, 0, ${GRID_W}, ${GRID_H});
          bmp.close();
          const data = __ctx.getImageData(0, 0, ${GRID_W}, ${GRID_H}).data;
          const out = new Uint8Array(${GRID_CELLS});
          for (let i = 0, j = 0; i < ${GRID_CELLS}; i++, j += 4) {
            out[i] = ((data[j] * 77 + data[j + 1] * 150 + data[j + 2] * 29) >> 8);
          }
          let s = "";
          for (let i = 0; i < out.length; i++) s += String.fromCharCode(out[i]);
          return btoa(s);
        };
      }
    `;

    const waitForBenchReady = async (expectedPath?: string) => {
      const readyDeadline = Date.now() + 6000;
      const expr = expectedPath
        ? `window.location.pathname === ${JSON.stringify(expectedPath)} && typeof window.__benchReset === 'function'`
        : "typeof window.__benchReset === 'function'";
      while (Date.now() < readyDeadline) {
        const res = await cdp!.send<{ result?: { value?: boolean } }>("Runtime.evaluate", {
          expression: expr,
          returnByValue: true,
        });
        if (res.result?.value === true) return;
        await Bun.sleep(40);
      }
      throw new Error(`Timed out waiting for window.__benchReset (${expectedPath ?? "any"})`);
    };

    const startChromeSession = async (initialUrl: string) => {
      stopChrome();
      tmpProfileDir = mkdtempSync(join(tmpdir(), "trice-cdp-"));
      const spawned = Bun.spawn(
        [
          chromeBin,
          "--headless=new",
          "--disable-gpu",
          "--no-first-run",
          "--no-default-browser-check",
          "--disable-background-timer-throttling",
          "--disable-renderer-backgrounding",
          "--disable-backgrounding-occluded-windows",
          "--overscroll-history-navigation=0",
          "--disable-features=OverscrollHistoryNavigation",
          "--remote-debugging-port=0",
          `--window-size=${VIEWPORT_WIDTH},${VIEWPORT_HEIGHT}`,
          "--force-device-scale-factor=1",
          `--user-data-dir=${tmpProfileDir}`,
          initialUrl,
        ],
        { stdout: "ignore", stderr: "pipe" }
      );
      chromeProc = spawned;

      const browserWsUrl = await waitForDevToolsUrl(spawned.stderr, 10000);
      const debugPort = new URL(browserWsUrl).port;
      const pageWsUrl = await findPageTargetWsUrl(debugPort, appOrigin);
      cdp = await CDPClient.connect(pageWsUrl);

      await cdp.send("Page.enable");
      await cdp.send("Runtime.enable");
      await cdp.send("Emulation.setDeviceMetricsOverride", {
        width: VIEWPORT_WIDTH,
        height: VIEWPORT_HEIGHT,
        deviceScaleFactor: 1,
        mobile: false,
      });
      await cdp.send("Page.addScriptToEvaluateOnNewDocument", { source: lumaHelperScript });
      await cdp.send("Runtime.evaluate", { expression: lumaHelperScript });
      await waitForBenchReady(new URL(initialUrl).pathname);
    };

    await startChromeSession(devUrl);

    const decodeLumaGrid = async (b64: string, mime = "image/jpeg"): Promise<Uint8Array> => {
      const res = await cdp!.send<{ result?: { value?: string } }>("Runtime.evaluate", {
        expression: `window.__decodeLumaGrid(${JSON.stringify(b64)}, ${JSON.stringify(mime)})`,
        awaitPromise: true,
        returnByValue: true,
      });
      const raw = res.result?.value;
      if (!raw) return new Uint8Array(GRID_CELLS);
      const bin = atob(raw);
      const out = new Uint8Array(GRID_CELLS);
      const n = Math.min(GRID_CELLS, bin.length);
      for (let i = 0; i < n; i++) out[i] = bin.charCodeAt(i);
      return out;
    };

    let currentApp: "dev" | "holdout" | "games_dev" | "games_holdout" | "hard_dev" | "hard_holdout" | "frontier_dev" | "frontier_holdout" = "dev";
    let pendingStreamBaseline: RingFrame<string> | null = null;
    let frameSeq = 0;
    const ring = new FrameRing<string>();

    let queue: Promise<unknown> = Promise.resolve();
    const serialize = <T>(fn: () => Promise<T>): Promise<T> => {
      const next = queue.then(fn, fn);
      queue = next.catch(() => {});
      return next;
    };

    const resolveFormat = (reqFmt?: string): ImageFormat =>
      reqFmt === "jpeg" || reqFmt === "png" ? reqFmt : cfg.format;

    const resolveQuality = (reqQuality?: number): number =>
      typeof reqQuality === "number" && Number.isFinite(reqQuality)
        ? clamp(Math.round(reqQuality), 1, 100)
        : cfg.jpegQuality;

    const captureSnapshotFrame = async (fmt: ImageFormat, q: number): Promise<RingFrame<string>> => {
      const params: Record<string, unknown> = { format: fmt };
      if (fmt === "jpeg") params.quality = q;
      const shot = await cdp!.send<{ data: string }>("Page.captureScreenshot", params);
      const grid = await decodeLumaGrid(shot.data, fmt === "png" ? "image/png" : "image/jpeg");
      frameSeq += 1;
      const frame: RingFrame<string> = {
        seq: frameSeq,
        timestampMs: Date.now(),
        width: VIEWPORT_WIDTH,
        height: VIEWPORT_HEIGHT,
        grid,
        payload: shot.data,
      };
      ring.push(frame);
      return frame;
    };

    const captureFrame = async (opts: {
      mode?: string;
      zoomBox?: PixelBox;
      format?: string;
      quality?: number;
      status?: string;
      diffRatio?: number;
    }): Promise<CaptureResponse> => {
      const fmt = resolveFormat(opts.format);
      const q = resolveQuality(opts.quality);
      const params: Record<string, unknown> = { format: fmt };
      if (fmt === "jpeg") {
        params.quality = q;
      }

      let outW = VIEWPORT_WIDTH;
      let outH = VIEWPORT_HEIGHT;
      let status = opts.status ?? "STATIC";

      if (opts.mode === "zoom" && opts.zoomBox) {
        const rx1 = clamp(Number.isFinite(opts.zoomBox.x1) ? opts.zoomBox.x1 : 0, 0, VIEWPORT_WIDTH);
        const ry1 = clamp(Number.isFinite(opts.zoomBox.y1) ? opts.zoomBox.y1 : 0, 0, VIEWPORT_HEIGHT);
        const rx2 = clamp(Number.isFinite(opts.zoomBox.x2) ? opts.zoomBox.x2 : VIEWPORT_WIDTH, 0, VIEWPORT_WIDTH);
        const ry2 = clamp(Number.isFinite(opts.zoomBox.y2) ? opts.zoomBox.y2 : VIEWPORT_HEIGHT, 0, VIEWPORT_HEIGHT);
        const x1 = Math.min(rx1, rx2);
        const y1 = Math.min(ry1, ry2);
        const x2 = Math.max(rx1, rx2);
        const y2 = Math.max(ry1, ry2);
        const width = Math.max(1, x2 - x1);
        const height = Math.max(1, y2 - y1);
        params.clip = { x: x1, y: y1, width, height, scale: 2 };
        outW = Math.round(width * 2);
        outH = Math.round(height * 2);
        if (!opts.status) {
          status = "ZOOM_CROP";
        }
      }

      const shot = await cdp!.send<{ data: string }>("Page.captureScreenshot", params);
      frameSeq += 1;
      if (opts.mode !== "zoom") {
        const grid = await decodeLumaGrid(shot.data, fmt === "png" ? "image/png" : "image/jpeg");
        ring.push({
          seq: frameSeq,
          timestampMs: Date.now(),
          width: outW,
          height: outH,
          grid,
          payload: shot.data,
        });
      }
      return {
        seq: frameSeq,
        width: outW,
        height: outH,
        status,
        diff_ratio: opts.diffRatio ?? 0,
        timestamps_ms: [Date.now()],
        format: fmt,
        frame_b64: shot.data,
        frames_b64: [shot.data],
      };
    };

    controlServer = Bun.serve({
      hostname: "127.0.0.1",
      port: cfg.port,
      idleTimeout: 60,
      async fetch(req) {
        const url = new URL(req.url);
        try {
          if (req.method === "GET" && url.pathname === "/health") {
            return jsonResponse({ ok: true, width: VIEWPORT_WIDTH, height: VIEWPORT_HEIGHT });
          }

          if (req.method === "POST" && url.pathname === "/reset") {
            const body = (await req.json().catch(() => ({}))) as {
              task_id?: string;
              seed?: number;
              app?: string;
            };
            const taskId = body.task_id ?? "";
            const seed = typeof body.seed === "number" ? body.seed : 101;
            let wantApp: "dev" | "holdout" | "games_dev" | "games_holdout" | "hard_dev" | "hard_holdout" | "frontier_dev" | "frontier_holdout" = "dev";
            if (body.app === "frontier_holdout" || taskId.startsWith("FH")) {
              wantApp = "frontier_holdout";
            } else if (body.app === "frontier_dev" || taskId.startsWith("F")) {
              wantApp = "frontier_dev";
            } else if (body.app === "hard_holdout" || taskId.startsWith("XH")) {
              wantApp = "hard_holdout";
            } else if (body.app === "hard_dev" || taskId.startsWith("X")) {
              wantApp = "hard_dev";
            } else if (body.app === "games_holdout" || taskId.startsWith("GH")) {
              wantApp = "games_holdout";
            } else if (body.app === "games_dev" || taskId.startsWith("G")) {
              wantApp = "games_dev";
            } else if (body.app === "holdout" || taskId.startsWith("H")) {
              wantApp = "holdout";
            }
            const targetUrlMap = {
              dev: devUrl,
              holdout: holdoutUrl,
              games_dev: gamesDevUrl,
              games_holdout: gamesHoldoutUrl,
              hard_dev: hardDevUrl,
              hard_holdout: hardHoldoutUrl,
              frontier_dev: frontierDevUrl,
              frontier_holdout: frontierHoldoutUrl,
            } as const;

            await serialize(async () => {
              const targetUrl = targetUrlMap[wantApp];
              const targetPath = new URL(targetUrl).pathname;
              const runReset = async () => {
                if (!cdp || !cdp.healthy) {
                  currentApp = wantApp;
                  await startChromeSession(targetUrl);
                } else {
                  const locRes = await cdp.send<{ result?: { value?: string } }>("Runtime.evaluate", {
                    expression: "window.location.pathname",
                    returnByValue: true,
                  }, 5000);
                  const livePath = locRes.result?.value ?? "";
                  if (wantApp !== currentApp || livePath !== targetPath) {
                    currentApp = wantApp;
                    await cdp.send("Page.navigate", { url: targetUrl }, 8000);
                    await Bun.sleep(80);
                    await waitForBenchReady(targetPath);
                    await cdp.send("Page.resetNavigationHistory", {}, 5000).catch(() => {});
                  }
                }
                await cdp!.send("Input.dispatchMouseEvent", {
                  type: "mouseMoved",
                  x: 0,
                  y: 0,
                  button: "none",
                  buttons: 0,
                }, 5000);
                await cdp!.send("Runtime.evaluate", {
                  expression: `window.__benchReset(${JSON.stringify(taskId)}, ${JSON.stringify(seed)})`,
                  returnByValue: true,
                }, 5000);
                await Bun.sleep(70);
                ring.clear();
                pendingStreamBaseline = null;
                await captureSnapshotFrame(cfg.format, cfg.jpegQuality);
              };

              try {
                await runReset();
              } catch {
                currentApp = wantApp;
                await startChromeSession(targetUrl);
                await runReset();
              }
            });
            return jsonResponse({ ok: true });
          }

          if (req.method === "GET" && url.pathname === "/verify") {
            const taskId = url.searchParams.get("task_id") ?? "";
            const verdict = await serialize(async () => {
              const evalRes = await cdp!.send<{ result?: { value?: string } }>("Runtime.evaluate", {
                expression: `JSON.stringify(window.__benchVerify(${JSON.stringify(taskId)}))`,
                returnByValue: true,
              });
              const raw = evalRes.result?.value;
              if (!raw) return { passed: false, detail: "empty verification response" };
              return JSON.parse(raw);
            });
            return jsonResponse(verdict);
          }

          if (req.method === "POST" && url.pathname === "/capture") {
            const body = (await req.json().catch(() => ({}))) as {
              mode?: string;
              zoom_box?: PixelBox;
              box?: PixelBox;
              format?: string;
              quality?: number;
            };
            const frame = await serialize(() =>
              captureFrame({
                mode: body.mode,
                zoomBox: body.zoom_box ?? body.box,
                format: body.format,
                quality: body.quality,
              })
            );
            return jsonResponse(frame);
          }

          if (req.method === "GET" && url.pathname === "/ax_snapshot") {
            const snap = await serialize(async () => {
              const expr = `(() => {
                const W = window.innerWidth || ${VIEWPORT_WIDTH};
                const H = window.innerHeight || ${VIEWPORT_HEIGHT};
                const selector = [
                  'button', 'a[href]', 'input', 'textarea', 'select',
                  '[role="button"]', '[role="tab"]', '[role="checkbox"]', '[role="switch"]',
                  '[role="radio"]', '[role="combobox"]', '[role="option"]', '[role="menuitem"]',
                  '[role="textbox"]', '[role="slider"]', '[role="link"]', '[role="alert"]', '[role="status"]',
                  '[draggable="true"]', '[contenteditable="true"]'
                ].join(',');
                const clean = (s, maxLen) => {
                  const t = String(s || '').replace(/\\s+/g, ' ').trim();
                  return t.length > maxLen ? t.slice(0, maxLen) + '…' : t;
                };
                const isVisible = (el) => {
                  const st = getComputedStyle(el);
                  if (st.display === 'none' || st.visibility === 'hidden' || parseFloat(st.opacity) === 0) return false;
                  const r = el.getBoundingClientRect();
                  if (r.width < 4 || r.height < 4) return false;
                  if (r.right <= 0 || r.bottom <= 0 || r.left >= W || r.top >= H) return false;
                  return true;
                };
                const rawEls = Array.from(document.querySelectorAll(selector));
                const seenPt = new Set();
                const items = [];
                for (const el of rawEls) {
                  if (!isVisible(el)) continue;
                  const r = el.getBoundingClientRect();
                  const cx = Math.max(0, Math.min(W - 1, Math.round(r.left + r.width / 2)));
                  const cy = Math.max(0, Math.min(H - 1, Math.round(r.top + r.height / 2)));
                  const tag = el.tagName.toLowerCase();
                  const role = el.getAttribute('role') || (tag === 'a' ? 'link' : tag === 'input' ? (el.type || 'input') : tag);
                  let label = el.getAttribute('aria-label') || el.getAttribute('title') || '';
                  if (!label && el.id) {
                    const lbl = document.querySelector('label[for="' + CSS.escape(el.id) + '"]');
                    if (lbl) label = lbl.textContent || '';
                  }
                  if (!label && (tag === 'input' || tag === 'textarea')) {
                    label = el.getAttribute('placeholder') || '';
                  }
                  if (!label) label = el.innerText || el.textContent || '';
                  label = clean(label, 40);
                  const row = el.closest('tr, [role="row"]');
                  if (row && (label.length <= 4 || /^(edit|delete|archive|p[0-3]|open|select|view|☰|≡)$/i.test(label))) {
                    const cells = Array.from(row.querySelectorAll('td, th, [role="cell"]'));
                    let rowCtx = '';
                    for (const c of cells) {
                      const ct = clean(c.innerText || c.textContent || '', 24);
                      if (ct && ct !== label && !/^(☰|≡|#?\\d+)$/.test(ct)) { rowCtx = ct; break; }
                    }
                    if (rowCtx) label = label ? (rowCtx + ' / ' + label) : rowCtx;
                  }
                  const states = [];
                  if (el.disabled || el.getAttribute('aria-disabled') === 'true') states.push('disabled');
                  if (tag === 'input' && (el.type === 'checkbox' || el.type === 'radio')) {
                    states.push(el.checked ? 'checked' : 'unchecked');
                  } else if (el.getAttribute('aria-checked') !== null) {
                    states.push(el.getAttribute('aria-checked') === 'true' ? 'checked' : 'unchecked');
                  }
                  if (el.getAttribute('aria-selected') === 'true') states.push('selected');
                  if (el.getAttribute('aria-expanded') === 'true') states.push('expanded');
                  if (el.getAttribute('draggable') === 'true') states.push('draggable');
                  if (tag === 'input' && el.type !== 'checkbox' && el.type !== 'radio' && el.value) {
                    states.push('val="' + clean(el.value, 24) + '"');
                  } else if ((tag === 'textarea' || tag === 'select') && el.value) {
                    states.push('val="' + clean(el.value, 24) + '"');
                  }
                  const ptKey = role + '@' + Math.round(cx/4) + ',' + Math.round(cy/4);
                  if (seenPt.has(ptKey)) continue;
                  seenPt.add(ptKey);
                  const stateStr = states.length ? (' [' + states.join(',') + ']') : '';
                  const line = role + (label ? ' "' + label + '"' : '') + stateStr + ' (' + cx + ',' + cy + ')';
                  const key = el.id ? ('#' + el.id) : (role + '|' + label + '|' + Math.round(cy/12));
                  items.push({ key, line, y: cy, x: cx });
                }
                items.sort((a, b) => (Math.abs(a.y - b.y) > 8 ? a.y - b.y : a.x - b.x));
                const trimmed = items.slice(0, 55).map(({ key, line }) => ({ key, line }));
                let moreBelow = (document.documentElement.scrollHeight - window.scrollY - H) > 20;
                let moreRight = (document.documentElement.scrollWidth - window.scrollX - W) > 20;
                for (const sc of document.querySelectorAll('*')) {
                  if (sc.scrollHeight > sc.clientHeight + 24 && (sc.scrollHeight - sc.scrollTop - sc.clientHeight) > 20) {
                    const st = getComputedStyle(sc);
                    if (st.overflowY === 'auto' || st.overflowY === 'scroll') moreBelow = true;
                  }
                  if (sc.scrollWidth > sc.clientWidth + 24 && (sc.scrollWidth - sc.scrollLeft - sc.clientWidth) > 20) {
                    const st = getComputedStyle(sc);
                    if (st.overflowX === 'auto' || st.overflowX === 'scroll') moreRight = true;
                  }
                }
                return JSON.stringify({ items: trimmed, more_below: moreBelow, more_right: moreRight });
              })()`;
              const evalRes = await cdp!.send<{ result?: { value?: string } }>("Runtime.evaluate", {
                expression: expr,
                returnByValue: true,
              });
              const raw = evalRes.result?.value;
              if (!raw) return { items: [], more_below: false, more_right: false };
              return JSON.parse(raw);
            });
            return jsonResponse(snap);
          }

          if (req.method === "POST" && url.pathname === "/get_element_at") {
            const body = (await req.json().catch(() => ({}))) as { x?: number; y?: number };
            const { px, py } = clampPixel(body.x ?? 0, body.y ?? 0);
            const info = await serialize(async () => {
              const evalRes = await cdp!.send<{ result?: { value?: string } }>("Runtime.evaluate", {
                expression: `JSON.stringify(window.__benchElementAt(${px}, ${py}))`,
                returnByValue: true,
              });
              const raw = evalRes.result?.value;
              if (!raw) {
                return {
                  found: false,
                  role: "",
                  title: "",
                  description: "",
                  supports_press: false,
                  supports_set_value: false,
                };
              }
              return JSON.parse(raw);
            });
            return jsonResponse(info);
          }

          if (req.method === "POST" && url.pathname === "/execute_chunk") {
            const body = (await req.json().catch(() => ({}))) as {
              chunk_id?: number;
              actions?: ActionInput[];
              abort_diff_threshold?: number;
              skip_settle?: boolean;
              format?: string;
              quality?: number;
            };
            const chunkId = body.chunk_id ?? 0;
            const actions = Array.isArray(body.actions) ? body.actions : [];
            const abortThresh = typeof body.abort_diff_threshold === "number" ? body.abort_diff_threshold : 0.25;
            const skipSettle = body.skip_settle === true;

            const result = await serialize(async () => {
              const fmt = resolveFormat(body.format);
              const q = resolveQuality(body.quality);

              const baseline = ring.latest() ?? (await captureSnapshotFrame(fmt, q));

              const isStandaloneWait =
                actions.length === 1 && (actions[0].a ?? "").trim().toLowerCase() === "wait";

              let effectiveBaseline = baseline;
              if (isStandaloneWait) {
                pendingStreamBaseline = null;
              } else if (skipSettle) {
                if (!pendingStreamBaseline) {
                  pendingStreamBaseline = baseline;
                }
                effectiveBaseline = pendingStreamBaseline;
              } else if (pendingStreamBaseline) {
                effectiveBaseline = pendingStreamBaseline;
                pendingStreamBaseline = null;
              }

              let executedCount = 0;
              let abortedReason = "";
              const windowFrames: RingFrame<string>[] = [];

              if (isStandaloneWait) {
                const maxMs = clamp(actions[0].ms ?? 1000, 100, 3000);
                const waitStart = Date.now();
                const waitDeadline = waitStart + maxMs;
                let sawChange = false;
                let lastChangeMs = waitStart;
                let prevGrid = effectiveBaseline.grid;

                const firstSnap = await captureSnapshotFrame(fmt, q);
                windowFrames.push(firstSnap);
                if (diffRatio(effectiveBaseline.grid, firstSnap.grid) >= ACTIVE_THRESHOLD) {
                  sawChange = true;
                  prevGrid = firstSnap.grid;
                  if (Date.now() < waitDeadline) {
                    await Bun.sleep(Math.min(280, Math.max(1, waitDeadline - Date.now())));
                    const confirmSnap = await captureSnapshotFrame(fmt, q);
                    windowFrames.push(confirmSnap);
                    if (diffRatio(prevGrid, confirmSnap.grid) < STABLE_THRESHOLD) {
                      lastChangeMs = Date.now() - 300;
                    } else {
                      lastChangeMs = Date.now();
                    }
                    prevGrid = confirmSnap.grid;
                  }
                } else {
                  prevGrid = firstSnap.grid;
                }

                while (Date.now() < waitDeadline && !(sawChange && Date.now() - lastChangeMs >= 280)) {
                  await Bun.sleep(Math.min(40, Math.max(1, waitDeadline - Date.now())));
                  const snap = await captureSnapshotFrame(fmt, q);
                  windowFrames.push(snap);
                  const fromBase = diffRatio(effectiveBaseline.grid, snap.grid);
                  const fromPrev = diffRatio(prevGrid, snap.grid);
                  if (fromBase >= ACTIVE_THRESHOLD) {
                    if (!sawChange || fromPrev >= STABLE_THRESHOLD) {
                      sawChange = true;
                      lastChangeMs = Date.now();
                    }
                  } else if (sawChange && fromPrev >= STABLE_THRESHOLD) {
                    lastChangeMs = Date.now();
                  }
                  prevGrid = snap.grid;
                }
                if (windowFrames.length === 0) {
                  windowFrames.push(await captureSnapshotFrame(fmt, q));
                }
                executedCount = 1;
              } else {
                for (let i = 0; i < actions.length; i++) {
                  const verb = (actions[i].a ?? "").trim().toLowerCase();
                  if (i > 0 && abortThresh > 0 && verb !== "type" && verb !== "key" && verb !== "wait") {
                    const probe = await captureSnapshotFrame(fmt, q);
                    if (diffRatio(effectiveBaseline.grid, probe.grid) > abortThresh) {
                      abortedReason = "diff_threshold_exceeded";
                      break;
                    }
                  }
                  await executeAction(cdp!, actions[i]);
                  executedCount += 1;
                  if (i < actions.length - 1) {
                    await Bun.sleep(25);
                  }
                }

                if (skipSettle) {
                  return {
                    chunk_id: chunkId,
                    executed_count: executedCount,
                    aborted_reason: abortedReason,
                    layer_used: "CDP",
                    frame: {
                      seq: effectiveBaseline.seq,
                      width: VIEWPORT_WIDTH,
                      height: VIEWPORT_HEIGHT,
                      status: "STATIC",
                      diff_ratio: 0,
                      timestamps_ms: [Date.now()],
                      format: fmt,
                      frame_b64: "",
                      frames_b64: [],
                    },
                    frame_b64: "",
                  };
                }

                // Post-action settle window with Dynamic Auto-Settle when motion is still active at 220ms.
                const settleStartMs = Date.now();
                const settleDeadline = settleStartMs + cfg.settleMs;
                let settledEarly = false;
                while (true) {
                  const snap = await captureSnapshotFrame(fmt, q);
                  windowFrames.push(snap);
                  if (shouldSettleEarly(baseline, windowFrames)) {
                    settledEarly = true;
                    break;
                  }
                  if (Date.now() >= settleDeadline) {
                    break;
                  }
                  const rem = settleDeadline - Date.now();
                  if (rem <= 0) break;
                  await Bun.sleep(Math.min(45, rem));
                }

                if (!settledEarly && windowFrames.length >= 2) {
                  const now = Date.now();
                  let sawOnset = false;
                  let changeCount = 0;
                  let lastChangeMs = baseline.timestampMs;
                  let prevG = baseline.grid;
                  for (const wf of windowFrames) {
                    if (diffRatio(baseline.grid, wf.grid) >= ACTIVE_THRESHOLD) {
                      sawOnset = true;
                    }
                    if (diffRatio(prevG, wf.grid) >= STABLE_THRESHOLD) {
                      changeCount += 1;
                      lastChangeMs = wf.timestampMs;
                    }
                    prevG = wf.grid;
                  }
                  if (sawOnset && changeCount >= 2 && now - lastChangeMs <= 120) {
                    const dynamicDeadline = settleStartMs + 1500;
                    let lastChangeMs = now;
                    let prevGrid = windowFrames[windowFrames.length - 1].grid;
                    while (Date.now() < dynamicDeadline && Date.now() - lastChangeMs < 280) {
                      await Bun.sleep(Math.min(45, Math.max(1, dynamicDeadline - Date.now())));
                      const snap = await captureSnapshotFrame(fmt, q);
                      windowFrames.push(snap);
                      if (diffRatio(prevGrid, snap.grid) >= STABLE_THRESHOLD) {
                        lastChangeMs = Date.now();
                      }
                      prevGrid = snap.grid;
                    }
                  }
                }
              }

              const cls = classify(effectiveBaseline, windowFrames);
              const selected = cls.selected.length > 0 ? cls.selected : [windowFrames[windowFrames.length - 1]];
              const lastSel = selected[selected.length - 1];

              return {
                chunk_id: chunkId,
                executed_count: executedCount,
                aborted_reason: abortedReason,
                layer_used: "CDP",
                frame: {
                  seq: lastSel.seq,
                  width: VIEWPORT_WIDTH,
                  height: VIEWPORT_HEIGHT,
                  status: cls.status,
                  diff_ratio: cls.diffRatio,
                  timestamps_ms: selected.map((f) => f.timestampMs),
                  format: fmt,
                  frame_b64: lastSel.payload,
                  frames_b64: selected.map((f) => f.payload),
                },
              };
            });

            return jsonResponse(result);
          }

          if (req.method === "POST" && url.pathname === "/shutdown") {
            setTimeout(() => {
              cleanup();
              process.exit(0);
            }, 20);
            return jsonResponse({ ok: true });
          }

          return jsonResponse({ error: "not found" }, 404);
        } catch (err) {
          const message = err instanceof Error ? err.message : String(err);
          return jsonResponse({ error: message }, 500);
        }
      },
    });

    process.stdout.write(`READY http://127.0.0.1:${controlServer.port}\n`);
  } catch (err) {
    cleanup();
    const message = err instanceof Error ? err.message : String(err);
    process.stderr.write(`cdp_server error: ${message}\n`);
    process.exit(1);
  }
}

void main();
