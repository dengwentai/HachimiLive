export interface ShortcutKeyEvent {
  altKey: boolean;
  ctrlKey: boolean;
  metaKey: boolean;
  shiftKey: boolean;
  code: string;
  key: string;
}

export function isMacHost(hostPlatform: string, navigatorPlatform = ""): boolean {
  const host = hostPlatform.trim().toLowerCase();
  if (host) {
    return host === "darwin" || host === "macos" || host === "mac";
  }
  return /mac/i.test(navigatorPlatform);
}

export function isMicToggleShortcut(e: ShortcutKeyEvent, isMac: boolean): boolean {
  if (e.metaKey || e.shiftKey) return false;
  if (isMac) {
    return e.altKey && !e.ctrlKey && e.code === "Space";
  }
  return e.ctrlKey && !e.altKey && (e.code === "Space" || e.key === " ");
}

export function isTakeoverShortcut(e: ShortcutKeyEvent): boolean {
  return e.altKey && !e.ctrlKey && !e.metaKey && !e.shiftKey && e.code === "KeyC";
}

export function shortcutLabels(isMac: boolean): { mic: string; takeover: string } {
  return isMac
    ? { mic: "⌥Space", takeover: "⌥C" }
    : { mic: "Ctrl+Space", takeover: "Alt+C" };
}
