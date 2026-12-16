# HachimiLive Engineering Rules

## 1. No hardcoded absolute paths
- Do not hardcode absolute filesystem paths in source code, tests, scripts, or config files.
- Resolve project paths relative to the repository root, current working directory, or runtime anchor.
- Resolve external binaries dynamically via environment variables, `PATH`, or toolchain queries.

## 2. Branching and merge gates (`dev` -> `main`)
- Perform development on `dev` or short-lived feature branches merged into `dev`.
- Run full verification before proposing a merge into `main`:
  - `./scripts/test.ps1` (Windows) or `./scripts/test.sh` (macOS/Linux)
  - `./scripts/build.ps1` (Windows) or `./scripts/build.sh` (macOS/Linux)
  - End-to-end live verification against the compiled binary
- Require explicit human confirmation before merging `dev` into `main`.

## 3. Dual-channel Gemini Live invariants
- Normalize all model-facing spatial coordinates and AX control centers to integers in `[0, 1000]`. Convert to physical viewport pixels once at the `internal/core` boundary.
- Keep Watch Mode (`realtimeInput.video` change-gated stream + `realtimeInput.audio`/`text` barge-in) strictly separated from Act Mode (causally ordered `FunctionResponse.parts` post-action JPEG + single-flight `frameEpoch` fence).
- Verify latency, pass rate, and silent-audio invariants with controlled benchmarks in `cmd/hachimi-bench` against `bench/closed_loop`. Keep `*_holdout.sha256` seals intact.
