# HachimiLive

HachimiLive is a full-duplex video-stream and voice Computer Use Agent powered by `models/gemini-4-live` over persistent `BidiGenerateContent` WebSockets, running inside an isolated virtual display on Windows and macOS.

## Architecture

- `internal/live`: Pure Go `BidiGenerateContent` WebSocket session manager with `ContextWindowCompression`, `SessionResumptionUpdate` auto-reconnect, `HTTPS_PROXY` tunneling, concurrent `realtimeInput` (`video`, `audio`, `text`), and multimodal `FunctionResponse.parts`.
- `internal/core`: Stream-native state machine (`Idle`, `Connecting`, `Watching`, `Acting`, `AwaitingApproval`, `HumanTakeover`), `[0, 1000]` normalized coordinate mapper, `[0, 1000]` AX snapshot formatter, multi-frame `[t-400ms, latest]` dynamic motion perception, 2× zoom `[0, 1000]` coordinate ruler, single-flight `frameEpoch` fence, and high-risk action guard.
- `internal/driver`: Cross-platform length-prefixed binary wire driver talking to the native OS display sidecar.
- `sidecar/windows`: Rust virtual display sidecar (IDD virtual display lifecycle, DXGI/GDI capture, Luma-diff multi-frame settle classifier, COM `IUIAutomation` viewport AX snapshot, popup-safe Win32 `SendInput` executor).
- `sidecar/macos`: Swift virtual display sidecar (`CGVirtualDisplay`, `ScreenCaptureKit`, Luma-diff settle classifier, `ApplicationServices` AX snapshot, background/CG hybrid executor).
- `cmd/hachimi` & `frontend`: Zero-chrome 1080p (`4:4:4` Q92) desktop WebView host locked to `models/gemini-4-live`, with default 16kHz voice input, text input switch, independent 24kHz AI speech reply toggle, single active-step HUD card, full on-disk `transcript.md` + frame/AX session recording, and Windows/macOS physical cursor fence.
- `cmd/hachimi-bench` & `bench/closed_loop`: Deterministic closed-loop benchmark suite (Dev, Games, Hard, Frontier, and SHA-256 sealed Holdout slices).

## Build and test

1. Copy `.env.example` to `.env` and set `GEMINI_API_KEY`.
2. Run tests:
   - Windows: `.\scripts\test.ps1`
   - macOS: `./scripts/test.sh`
3. Build release binaries into `bin/`:
   - Windows: `.\scripts\build.ps1`
   - macOS: `./scripts/build.sh`
4. Run closed-loop benchmarks:
   - `.\bin\hachimi-bench.exe --slice frontier --runs 1`
