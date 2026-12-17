import { describe, expect, test } from "bun:test";
import { isMacHost, isMicToggleShortcut, isTakeoverShortcut, shortcutLabels } from "./shortcuts";

describe("platform shortcuts", () => {
  test("detects macOS from hostPlatform or navigator platform", () => {
    expect(isMacHost("darwin", "Win32")).toBe(true);
    expect(isMacHost("windows", "MacIntel")).toBe(false);
    expect(isMacHost("", "MacIntel")).toBe(true);
    expect(isMacHost("", "Win32")).toBe(false);
  });

  test("uses Option+Space on macOS and Ctrl+Space on non-Mac", () => {
    const optionSpace = {
      altKey: true,
      ctrlKey: false,
      metaKey: false,
      shiftKey: false,
      code: "Space",
      key: "\u00a0",
    };
    const ctrlSpace = {
      altKey: false,
      ctrlKey: true,
      metaKey: false,
      shiftKey: false,
      code: "Space",
      key: " ",
    };

    expect(isMicToggleShortcut(optionSpace, true)).toBe(true);
    expect(isMicToggleShortcut(ctrlSpace, true)).toBe(false);
    expect(isMicToggleShortcut(ctrlSpace, false)).toBe(true);
    expect(isMicToggleShortcut(optionSpace, false)).toBe(false);
  });

  test("formats macOS and non-Mac shortcut labels", () => {
    expect(shortcutLabels(true)).toEqual({ mic: "⌥Space", takeover: "⌥C" });
    expect(shortcutLabels(false)).toEqual({ mic: "Ctrl+Space", takeover: "Alt+C" });
  });

  test("matches Alt/Option+C takeover shortcut", () => {
    expect(
      isTakeoverShortcut({
        altKey: true,
        ctrlKey: false,
        metaKey: false,
        shiftKey: false,
        code: "KeyC",
        key: "ç",
      })
    ).toBe(true);
  });
});
