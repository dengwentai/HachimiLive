#!/usr/bin/env bash
set -euo pipefail

CONFIG="${1:-release}"
case "$CONFIG" in
    debug|release) ;;
    *)
        echo "Usage: $0 [debug|release]" >&2
        exit 2
        ;;
esac

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT_DIR="$(cd "$SCRIPT_DIR/.." && pwd)"
BIN_DIR="$ROOT_DIR/bin"
WEBDIST_DIR="$ROOT_DIR/cmd/hachimi/webdist"

mkdir -p "$BIN_DIR" "$WEBDIST_DIR"

if ! command -v bun >/dev/null 2>&1; then
    echo "bun is required in PATH to build frontend/" >&2
    exit 1
fi
if ! command -v go >/dev/null 2>&1; then
    echo "go is required in PATH to build cmd/hachimi" >&2
    exit 1
fi

echo "==> Building frontend into cmd/hachimi/webdist..."
(
    cd "$ROOT_DIR/frontend"
    bun run build
)

if [[ "$(uname -s)" == "Darwin" && -f "$ROOT_DIR/sidecar/macos/Package.swift" ]]; then
    if ! command -v swift >/dev/null 2>&1; then
        echo "swift is required in PATH to build sidecar/macos" >&2
        exit 1
    fi
    echo "==> Building macOS sidecar ($CONFIG)..."
    (
        cd "$ROOT_DIR/sidecar/macos"
        swift build -c "$CONFIG"
        SIDECAR_BIN_DIR="$(swift build -c "$CONFIG" --show-bin-path)"
        SIDECAR_SRC="$SIDECAR_BIN_DIR/hachimi-display-mac"
        if [[ ! -f "$SIDECAR_SRC" ]]; then
            echo "Expected sidecar binary not found: $SIDECAR_SRC" >&2
            exit 1
        fi
        cp -f "$SIDECAR_SRC" "$BIN_DIR/hachimi-display-mac"
        chmod +x "$BIN_DIR/hachimi-display-mac"
    )
fi

echo "==> Building HachimiLive host binaries (CGO_ENABLED=0)..."
(
    cd "$ROOT_DIR"
    CGO_ENABLED=0 go build -o "$BIN_DIR/hachimi" ./cmd/hachimi
    CGO_ENABLED=0 go build -o "$BIN_DIR/hachimi-bench" ./cmd/hachimi-bench
)

echo "Built artifacts in $BIN_DIR"
