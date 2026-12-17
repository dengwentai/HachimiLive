#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT_DIR="$(cd "$SCRIPT_DIR/.." && pwd)"

echo "==> Checking for hardcoded absolute paths..."
"$SCRIPT_DIR/check_no_abs_paths.sh"

echo "==> Running Go tests (CGO_ENABLED=0)..."
(
    cd "$ROOT_DIR"
    CGO_ENABLED=0 go test ./...
)

if command -v bun >/dev/null 2>&1 && [[ -f "$ROOT_DIR/frontend/package.json" ]]; then
    echo "==> Running frontend tests (bun test)..."
    (
        cd "$ROOT_DIR/frontend"
        bun test
    )
fi

if [[ "$(uname -s)" == "Darwin" && -f "$ROOT_DIR/sidecar/macos/Package.swift" ]]; then
    echo "==> Running macOS sidecar Swift tests..."
    DEVELOPER_DIR="$(xcode-select -p)"
    TESTING_PLUGIN="${DEVELOPER_DIR}/usr/lib/swift/host/plugins/testing/libTestingMacros.dylib"
    EXTRA_FLAGS=()
    if [[ -f "$TESTING_PLUGIN" ]]; then
        EXTRA_FLAGS=(-Xswiftc -load-plugin-library -Xswiftc "$TESTING_PLUGIN")
    fi
    (
        cd "$ROOT_DIR/sidecar/macos"
        swift test "${EXTRA_FLAGS[@]}" "$@"
    )
fi
