package main

import (
	"bytes"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hachimi/internal/driver"
)

func TestStartLoopbackAppServerServesRootFrameAndShutsDown(t *testing.T) {
	hub := NewPreviewHub()
	defer hub.Close()

	origin, shutdown, err := startLoopbackAppServer(newAppMux(hub))
	if err != nil {
		t.Fatalf("startLoopbackAppServer: %v", err)
	}
	defer shutdown()

	if !strings.HasPrefix(origin, "http://127.0.0.1:") {
		t.Fatalf("expected ephemeral 127.0.0.1 origin, got %q", origin)
	}

	client := &http.Client{Timeout: 2 * time.Second}

	respRoot, err := client.Get(origin + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	bodyRoot, err := io.ReadAll(respRoot.Body)
	respRoot.Body.Close()
	if err != nil {
		t.Fatalf("read GET /: %v", err)
	}
	if respRoot.StatusCode != http.StatusOK || !bytes.Contains(bodyRoot, []byte("HachimiLive")) {
		t.Fatalf("expected 200 index.html containing HachimiLive, got status=%d len=%d", respRoot.StatusCode, len(bodyRoot))
	}

	respEmpty, err := client.Get(origin + "/frame")
	if err != nil {
		t.Fatalf("GET /frame before publish: %v", err)
	}
	respEmpty.Body.Close()
	if respEmpty.StatusCode != http.StatusNoContent {
		t.Fatalf("expected 204 before frame publish, got %d", respEmpty.StatusCode)
	}

	wantFrame := []byte{0xff, 0xd8, 0xff, 0xd9}
	hub.Publish(wantFrame, 7)

	respFrame, err := client.Get(origin + "/frame")
	if err != nil {
		t.Fatalf("GET /frame after publish: %v", err)
	}
	gotFrame, err := io.ReadAll(respFrame.Body)
	respFrame.Body.Close()
	if err != nil {
		t.Fatalf("read GET /frame: %v", err)
	}
	if respFrame.StatusCode != http.StatusOK || !bytes.Equal(gotFrame, wantFrame) || respFrame.Header.Get("X-Frame-Seq") != "7" {
		t.Fatalf("unexpected /frame response: status=%d seq=%q body=%x", respFrame.StatusCode, respFrame.Header.Get("X-Frame-Seq"), gotFrame)
	}

	hub.Close()
	shutdown()
	shutdown()

	if respAfter, err := client.Get(origin + "/frame"); err == nil {
		respAfter.Body.Close()
		t.Fatalf("expected connection error after shutdown, got status %d", respAfter.StatusCode)
	}
}

func TestResolveDotEnvPathBundleRelative(t *testing.T) {
	root := t.TempDir()
	emptyWorkDir := filepath.Join(root, "empty-cwd")
	if err := os.MkdirAll(emptyWorkDir, 0o755); err != nil {
		t.Fatalf("mkdir workdir: %v", err)
	}

	appMacOS := filepath.Join(root, "bin", "HachimiLive.app", "Contents", "MacOS")
	appResources := filepath.Join(root, "bin", "HachimiLive.app", "Contents", "Resources")
	if err := os.MkdirAll(appMacOS, 0o755); err != nil {
		t.Fatalf("mkdir app MacOS: %v", err)
	}
	if err := os.MkdirAll(appResources, 0o755); err != nil {
		t.Fatalf("mkdir app Resources: %v", err)
	}
	exePath := filepath.Join(appMacOS, "hachimi")

	repoEnv := filepath.Join(root, ".env")
	if err := os.WriteFile(repoEnv, []byte("GEMINI_API_KEY=repo\n"), 0o600); err != nil {
		t.Fatalf("write repo .env: %v", err)
	}
	got := resolveDotEnvPathFrom("", emptyWorkDir, exePath)
	if filepath.Clean(got) != filepath.Clean(repoEnv) {
		t.Fatalf("expected repo root .env %q, got %q", repoEnv, got)
	}

	resEnv := filepath.Join(appResources, ".env")
	if err := os.WriteFile(resEnv, []byte("GEMINI_API_KEY=bundle\n"), 0o600); err != nil {
		t.Fatalf("write bundle Resources .env: %v", err)
	}
	got = resolveDotEnvPathFrom("", emptyWorkDir, exePath)
	if filepath.Clean(got) != filepath.Clean(resEnv) {
		t.Fatalf("expected bundle Resources .env %q to take precedence over repo root, got %q", resEnv, got)
	}

	got = resolveDotEnvPathFrom("custom.env", emptyWorkDir, exePath)
	if got != "custom.env" {
		t.Fatalf("expected explicit env path to win, got %q", got)
	}
}

func TestComputeWindowDimensionsMatchesDisplayAspect(t *testing.T) {
	w, h, minW, minH, aspect := computeWindowDimensions(1920, 1080)
	if w != 1440 || h != 810 || minW != 880 || minH != 495 || math.Abs(aspect-16.0/9.0) > 1e-6 {
		t.Fatalf("16:9 unexpected: w=%d h=%d minW=%d minH=%d aspect=%f", w, h, minW, minH, aspect)
	}

	w1610, h1610, minW1610, minH1610, aspect1610 := computeWindowDimensions(2560, 1600)
	if w1610 != 1440 || h1610 != 900 || minW1610 != 880 || minH1610 != 550 || math.Abs(aspect1610-1.6) > 1e-6 {
		t.Fatalf("16:10 unexpected: w=%d h=%d minW=%d minH=%d aspect=%f", w1610, h1610, minW1610, minH1610, aspect1610)
	}

	wDef, hDef, _, _, _ := computeWindowDimensions(0, 0)
	if wDef != 1440 || hDef != 810 {
		t.Fatalf("zero display fallback unexpected: w=%d h=%d", wDef, hDef)
	}
}

func TestFormatAgentCursorActionLine(t *testing.T) {
	if got := formatAgentCursorActionLine(driver.AgentCursorEvent{Kind: "click", X: 173.4, Y: 1025.6}); got != "click 173 1026" {
		t.Fatalf("click = %q", got)
	}
	if got := formatAgentCursorActionLine(driver.AgentCursorEvent{Kind: "hover", X: 500, Y: 300}); got != "hover 500 300" {
		t.Fatalf("hover = %q", got)
	}
	if got := formatAgentCursorActionLine(driver.AgentCursorEvent{Kind: "scroll", X: 960, Y: 540}); got != "scroll 960 540" {
		t.Fatalf("scroll = %q", got)
	}
	x2, y2 := 614.0, 1026.0
	if got := formatAgentCursorActionLine(driver.AgentCursorEvent{Kind: "drag", X: 499, Y: 1026, X2: &x2, Y2: &y2}); got != "drag 499 1026 614 1026" {
		t.Fatalf("drag = %q", got)
	}
	if got := formatAgentCursorActionLine(driver.AgentCursorEvent{Kind: "drag", X: 499, Y: 1026}); got != "" {
		t.Fatalf("drag without endpoint = %q, want empty", got)
	}
}
