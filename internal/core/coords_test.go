package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNormPixelRoundTrip(t *testing.T) {
	if got := NormToPixelX(437, 1280); got != 559 {
		t.Fatalf("NormToPixelX(437, 1280) = %d, want 559", got)
	}
	if got := NormToPixelY(569, 800); got != 455 {
		t.Fatalf("NormToPixelY(569, 800) = %d, want 455", got)
	}
	if got := PixelToNormX(640, 1280); got != 500 {
		t.Fatalf("PixelToNormX(640, 1280) = %d, want 500", got)
	}
	if got := PixelToNormY(400, 800); got != 500 {
		t.Fatalf("PixelToNormY(400, 800) = %d, want 500", got)
	}
	if got := NormToPixelX(-25, 1280); got != 0 {
		t.Fatalf("negative clamp failed: %d", got)
	}
	if got := NormToPixelY(1500, 800); got != 800 {
		t.Fatalf("upper clamp failed: %d", got)
	}
}

func TestNormalizeAXSnapshot(t *testing.T) {
	snap := AXSnapshot{
		Items: []AXItem{
			{Key: "button|Save|10", Line: `button "Save" (640,400)`},
			{Key: "input|Query|2", Line: `input "Query" [val="abc"] (320,200)`},
		},
		MoreBelow: true,
	}
	text := FormatNormalizedAXSnapshot(snap, 1280, 800, 10)
	if !strings.Contains(text, "more_below=true") {
		t.Fatalf("missing more_below flag in %q", text)
	}
	if !strings.Contains(text, `button "Save" (500,500)`) {
		t.Fatalf("expected normalized (500,500) in %q", text)
	}
	if !strings.Contains(text, `input "Query" [val="abc"] (250,250)`) {
		t.Fatalf("expected normalized (250,250) in %q", text)
	}
}

func TestLoadLiveConfigPrioritizesDotEnv(t *testing.T) {
	dir := t.TempDir()
	envPath := filepath.Join(dir, ".env")
	content := "GEMINI_API_KEY=\"test-key-123\"\nHACHIMI_LIVE_MODEL=gemini-4-live\nHACHIMI_LIVE_MODE=voice\n"
	if err := os.WriteFile(envPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GEMINI_API_KEY", "ambient-ignored")
	cfg, err := LoadLiveConfig(envPath)
	if err != nil {
		t.Fatalf("LoadLiveConfig: %v", err)
	}
	if cfg.APIKey != "test-key-123" {
		t.Fatalf("APIKey = %q, want test-key-123", cfg.APIKey)
	}
	if cfg.Model != "models/gemini-4-live" {
		t.Fatalf("Model = %q, want models/gemini-4-live", cfg.Model)
	}
	if cfg.Mode != LiveModeVoice {
		t.Fatalf("Mode = %q, want voice", cfg.Mode)
	}
}
