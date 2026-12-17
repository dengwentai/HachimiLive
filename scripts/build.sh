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

if [[ "$(uname -s)" == "Darwin" ]]; then
    APP_DIR="$BIN_DIR/HachimiLive.app"
    echo "==> Assembling macOS app bundle ($APP_DIR)..."
    rm -rf "$APP_DIR"
    mkdir -p "$APP_DIR/Contents/MacOS" "$APP_DIR/Contents/Resources"

    cat > "$APP_DIR/Contents/Info.plist" <<'PLIST'
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>CFBundleDevelopmentRegion</key>
    <string>en</string>
    <key>CFBundleDisplayName</key>
    <string>HachimiLive</string>
    <key>CFBundleExecutable</key>
    <string>hachimi</string>
    <key>CFBundleIdentifier</key>
    <string>com.hachimi.live</string>
    <key>CFBundleInfoDictionaryVersion</key>
    <string>6.0</string>
    <key>CFBundleName</key>
    <string>HachimiLive</string>
    <key>CFBundlePackageType</key>
    <string>APPL</string>
    <key>CFBundleShortVersionString</key>
    <string>1.0.0</string>
    <key>CFBundleVersion</key>
    <string>1</string>
    <key>LSMinimumSystemVersion</key>
    <string>14.0</string>
    <key>NSHighResolutionCapable</key>
    <true/>
    <key>NSMicrophoneUsageDescription</key>
    <string>HachimiLive uses the microphone for live voice instructions.</string>
    <key>NSScreenCaptureUsageDescription</key>
    <string>HachimiLive requires Screen Recording access to capture and stream the virtual desktop.</string>
    <key>NSAccessibilityUsageDescription</key>
    <string>HachimiLive requires Accessibility access to inspect UI controls and send desktop input.</string>
</dict>
</plist>
PLIST

    cp -f "$BIN_DIR/hachimi" "$APP_DIR/Contents/MacOS/hachimi"
    chmod +x "$APP_DIR/Contents/MacOS/hachimi"
    if [[ -f "$BIN_DIR/hachimi-display-mac" ]]; then
        cp -f "$BIN_DIR/hachimi-display-mac" "$APP_DIR/Contents/Resources/hachimi-display-mac"
        chmod +x "$APP_DIR/Contents/Resources/hachimi-display-mac"
    fi

    if command -v codesign >/dev/null 2>&1; then
        SIGN_ID="${HACHIMI_CODESIGN_IDENTITY:-}"
        if [[ -z "$SIGN_ID" ]] && command -v security >/dev/null 2>&1; then
            SIGN_ID="$(security find-identity -v -p codesigning 2>/dev/null | sed -n 's/.*"\(HachimiLive Dev\|Apple Development[^"]*\)".*/\1/p' | head -n 1 || true)"
        fi
        if [[ -n "$SIGN_ID" ]]; then
            if [[ -f "$APP_DIR/Contents/Resources/hachimi-display-mac" ]]; then
                codesign --force --sign "$SIGN_ID" --identifier "com.hachimi.live.sidecar" "$APP_DIR/Contents/Resources/hachimi-display-mac"
            fi
            codesign --force --sign "$SIGN_ID" "$APP_DIR"
        else
            if [[ -f "$APP_DIR/Contents/Resources/hachimi-display-mac" ]]; then
                codesign --force --sign - --identifier "com.hachimi.live.sidecar" -r='designated => identifier "com.hachimi.live.sidecar"' "$APP_DIR/Contents/Resources/hachimi-display-mac"
            fi
            codesign --force --sign - -r='designated => identifier "com.hachimi.live"' "$APP_DIR"
        fi
    fi
fi

echo "Built artifacts in $BIN_DIR"
