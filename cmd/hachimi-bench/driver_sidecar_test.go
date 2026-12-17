package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestSidecarBrowserLaunchArgsDarwinOmitsKiosk(t *testing.T) {
	macArgs := sidecarBrowserLaunchArgs("darwin", "http://127.0.0.1:1234/app.html", 1920, 1080, "tmp-profile")
	if slices.Contains(macArgs, "--kiosk") {
		t.Fatalf("darwin launch args should omit --kiosk: %v", macArgs)
	}
	if !slices.Contains(macArgs, "--window-size=1920,1080") {
		t.Fatalf("darwin launch args missing --window-size=1920,1080: %v", macArgs)
	}

	winArgs := sidecarBrowserLaunchArgs("windows", "http://127.0.0.1:1234/app.html", 1920, 1080, "tmp-profile")
	if !slices.Contains(winArgs, "--kiosk") {
		t.Fatalf("windows launch args should keep --kiosk: %v", winArgs)
	}
}

func TestResolveMacOSBundleExecutable(t *testing.T) {
	appDir := filepath.Join(t.TempDir(), "TestBrowser.app")
	macOSDir := filepath.Join(appDir, "Contents", "MacOS")
	if err := os.MkdirAll(macOSDir, 0o755); err != nil {
		t.Fatalf("mkdir MacOS dir: %v", err)
	}
	binPath := filepath.Join(macOSDir, "Google Chrome")
	if err := os.WriteFile(binPath, []byte("stub"), 0o755); err != nil {
		t.Fatalf("write fake binary: %v", err)
	}

	got := resolveMacOSBundleExecutable(appDir, []string{"Google Chrome"})
	if got != binPath {
		t.Fatalf("expected %q, got %q", binPath, got)
	}
}
