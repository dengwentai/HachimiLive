package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"hachimi/internal/core"
	"hachimi/internal/driver"
)

type benchDriver interface {
	core.ActionDriver
	Reset(ctx context.Context, taskID, slice string, seed int) error
	Verify(ctx context.Context, taskID string) (verifyResponse, error)
	AttachOrchestrator(ctx context.Context, orch *core.Orchestrator) func()
}

type oracleCommand struct {
	ID     uint64 `json:"id"`
	Cmd    string `json:"cmd"`
	TaskID string `json:"task_id"`
	Seed   int    `json:"seed,omitempty"`
}

type oracleReply struct {
	ID     uint64          `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  string          `json:"error,omitempty"`
}

type sidecarBenchHarness struct {
	sidecar    *driver.SidecarDriver
	httpServer *http.Server
	baseURL    string
	browserCmd *exec.Cmd
	tmpDir     string
	currentApp string
	width      int
	height     int

	nextCmdID atomic.Uint64
	cmdCh     chan oracleCommand
	mu        sync.Mutex
	waiters   map[uint64]chan oracleReply
}

func resolveSidecarBinaryForBench(repoRoot string) (string, error) {
	if envBin := strings.TrimSpace(os.Getenv("HACHIMI_SIDECAR_BIN")); envBin != "" {
		info, err := os.Stat(envBin)
		if err != nil {
			return "", fmt.Errorf("HACHIMI_SIDECAR_BIN %q: %w", envBin, err)
		}
		if info.IsDir() {
			return "", fmt.Errorf("HACHIMI_SIDECAR_BIN %q is a directory", envBin)
		}
		return envBin, nil
	}

	binName := "hachimi-display-mac"
	if runtime.GOOS == "windows" {
		binName = "hachimi-display-win.exe"
	} else if runtime.GOOS != "darwin" {
		binName = "hachimi-display-" + runtime.GOOS
	}
	sidecarBin := filepath.Join(repoRoot, "bin", binName)
	if info, err := os.Stat(sidecarBin); err == nil && !info.IsDir() {
		return sidecarBin, nil
	}
	if resolved, err := driver.ResolveSidecarBinary(); err == nil {
		return resolved, nil
	}
	return "", fmt.Errorf("sidecar binary not found at %s (build first or set HACHIMI_SIDECAR_BIN)", sidecarBin)
}

func startSidecarBenchHarness(repoRoot string, width, height int, allowPrimary bool) (*sidecarBenchHarness, error) {
	sidecarBin, err := resolveSidecarBinaryForBench(repoRoot)
	if err != nil {
		return nil, err
	}

	sd, err := driver.NewSidecarDriver(sidecarBin)
	if err != nil {
		return nil, fmt.Errorf("start sidecar: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	info, err := sd.InitDisplay(ctx, width, height)
	if err != nil {
		_ = sd.Close()
		return nil, fmt.Errorf("init virtual display: %w", err)
	}
	if !info.Virtual && !allowPrimary {
		_ = sd.Close()
		return nil, fmt.Errorf("sidecar display is not virtual (virtual=false); enable Virtual Display or pass --allow-primary-display")
	}

	h := &sidecarBenchHarness{
		sidecar: sd,
		width:   width,
		height:  height,
		cmdCh:   make(chan oracleCommand, 4),
		waiters: make(map[uint64]chan oracleReply),
	}

	mux := http.NewServeMux()
	closedLoopDir := filepath.Join(repoRoot, "bench", "closed_loop")
	serveStatic := func(route, filename string) {
		mux.HandleFunc(route, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			http.ServeFile(w, r, filepath.Join(closedLoopDir, filename))
		})
	}
	serveStatic("/app.html", "app.html")
	serveStatic("/dev_v2_tasks.js", "dev_v2_tasks.js")
	serveStatic("/holdout_app.html", "holdout_app.html")
	serveStatic("/games_app.html", "games_app.html")
	serveStatic("/games_holdout_app.html", "games_holdout_app.html")
	serveStatic("/hard_app.html", "hard_app.html")
	serveStatic("/hard_holdout_app.html", "hard_holdout_app.html")
	serveStatic("/frontier_app.html", "frontier_app.html")
	serveStatic("/frontier_holdout_app.html", "frontier_holdout_app.html")

	mux.HandleFunc("/oracle/next", func(w http.ResponseWriter, r *http.Request) {
		select {
		case cmd := <-h.cmdCh:
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(cmd)
		case <-r.Context().Done():
		case <-time.After(20 * time.Second):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{}`))
		}
	})
	mux.HandleFunc("/oracle/reply", func(w http.ResponseWriter, r *http.Request) {
		var rep oracleReply
		if err := json.NewDecoder(r.Body).Decode(&rep); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		h.mu.Lock()
		ch := h.waiters[rep.ID]
		delete(h.waiters, rep.ID)
		h.mu.Unlock()
		if ch != nil {
			select {
			case ch <- rep:
			default:
			}
		}
		w.WriteHeader(http.StatusOK)
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		_ = sd.Close()
		return nil, fmt.Errorf("listen oracle server: %w", err)
	}
	h.baseURL = "http://" + ln.Addr().String()
	h.httpServer = &http.Server{Handler: mux}
	go func() { _ = h.httpServer.Serve(ln) }()

	return h, nil
}

func (h *sidecarBenchHarness) ensureBrowserApp(ctx context.Context, slice string) error {
	want := "dev"
	page := "/app.html?oracle=1"
	switch slice {
	case "holdout":
		want = "holdout"
		page = "/holdout_app.html?oracle=1"
	case "games_dev":
		want = "games_dev"
		page = "/games_app.html?oracle=1"
	case "games_holdout":
		want = "games_holdout"
		page = "/games_holdout_app.html?oracle=1"
	case "hard_dev":
		want = "hard_dev"
		page = "/hard_app.html?oracle=1"
	case "hard_holdout":
		want = "hard_holdout"
		page = "/hard_holdout_app.html?oracle=1"
	case "frontier_dev":
		want = "frontier_dev"
		page = "/frontier_app.html?oracle=1"
	case "frontier_holdout":
		want = "frontier_holdout"
		page = "/frontier_holdout_app.html?oracle=1"
	}
	if h.currentApp == want && h.browserCmd != nil && h.browserCmd.Process != nil {
		return nil
	}
	h.stopBrowser()

	chromeBin, err := resolveBrowserBinaryForSidecar()
	if err != nil {
		return err
	}
	tmpDir, err := os.MkdirTemp("", "hachimi-sidecar-bench-*")
	if err != nil {
		return err
	}
	h.tmpDir = tmpDir
	appURL := h.baseURL + page
	args := sidecarBrowserLaunchArgs(runtime.GOOS, appURL, h.width, h.height, tmpDir)
	cmd := exec.Command(chromeBin, args...)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("launch browser for sidecar bench: %w", err)
	}
	h.browserCmd = cmd
	h.currentApp = want

	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		wins, err := h.sidecar.ListWindows(ctx)
		if err == nil {
			for _, w := range wins {
				isBenchWin := strings.Contains(w.Title, "Acme Ops Console") ||
					strings.Contains(w.Title, "Atlas Studio Workbench") ||
					strings.Contains(w.Title, "GamesBench") ||
					strings.Contains(w.Title, "Arcade Lab") ||
					strings.Contains(w.Title, "HardBench") ||
					strings.Contains(w.Title, "FrontierBench")
				if !w.OnVirtualDisplay && isBenchWin {
					_ = h.sidecar.MoveWindow(ctx, w.WindowID, true)
					time.Sleep(250 * time.Millisecond)
					return nil
				}
				if w.OnVirtualDisplay && isBenchWin {
					return nil
				}
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	return nil
}

func (h *sidecarBenchHarness) stopBrowser() {
	if h.browserCmd != nil && h.browserCmd.Process != nil {
		_ = h.browserCmd.Process.Kill()
		_, _ = h.browserCmd.Process.Wait()
	}
	h.browserCmd = nil
	if h.tmpDir != "" {
		_ = os.RemoveAll(h.tmpDir)
		h.tmpDir = ""
	}
}

func (h *sidecarBenchHarness) sendOracle(ctx context.Context, cmd oracleCommand) (oracleReply, error) {
	id := h.nextCmdID.Add(1)
	cmd.ID = id
	ch := make(chan oracleReply, 1)
	h.mu.Lock()
	h.waiters[id] = ch
	h.mu.Unlock()

	select {
	case h.cmdCh <- cmd:
	case <-ctx.Done():
		return oracleReply{}, ctx.Err()
	}

	select {
	case rep := <-ch:
		if rep.Error != "" {
			return rep, fmt.Errorf("oracle %s error: %s", cmd.Cmd, rep.Error)
		}
		return rep, nil
	case <-ctx.Done():
		return oracleReply{}, ctx.Err()
	}
}

func (h *sidecarBenchHarness) Close() {
	h.stopBrowser()
	if h.httpServer != nil {
		_ = h.httpServer.Close()
	}
	if h.sidecar != nil {
		_ = h.sidecar.Close()
	}
}

type sidecarTaskDriver struct {
	harness *sidecarBenchHarness
	rec     *flightRecorder
}

var (
	_ benchDriver             = (*sidecarTaskDriver)(nil)
	_ core.AXSnapshotProvider = (*sidecarTaskDriver)(nil)
	_ core.WindowController   = (*sidecarTaskDriver)(nil)
)

func (d *sidecarTaskDriver) AttachOrchestrator(_ context.Context, orch *core.Orchestrator) func() {
	if d.harness == nil || d.harness.sidecar == nil || orch == nil {
		return func() {}
	}
	d.harness.sidecar.OnWatchEvent(orch.HandleWatchEvent)
	return func() {
		d.harness.sidecar.OnWatchEvent(nil)
	}
}

func (d *sidecarTaskDriver) Reset(ctx context.Context, taskID, slice string, seed int) error {
	if err := d.harness.ensureBrowserApp(ctx, slice); err != nil {
		return err
	}
	_, err := d.harness.sendOracle(ctx, oracleCommand{Cmd: "reset", TaskID: taskID, Seed: seed})
	if err == nil {
		time.Sleep(120 * time.Millisecond)
	}
	return err
}

func (d *sidecarTaskDriver) Verify(ctx context.Context, taskID string) (verifyResponse, error) {
	rep, err := d.harness.sendOracle(ctx, oracleCommand{Cmd: "verify", TaskID: taskID})
	if err != nil {
		return verifyResponse{}, err
	}
	var out verifyResponse
	if err := json.Unmarshal(rep.Result, &out); err != nil {
		return verifyResponse{}, err
	}
	if strings.TrimSpace(out.Detail) == "" {
		out.Detail = strings.TrimSpace(out.Reason)
	}
	out.Pass = out.Pass || out.Passed
	return out, nil
}

func (d *sidecarTaskDriver) Capture(ctx context.Context, mode string, zoomBox *core.NormBox) (core.FrameBundle, error) {
	start := time.Now()
	fb, err := d.harness.sidecar.Capture(ctx, mode, zoomBox)
	elapsed := time.Since(start).Milliseconds()
	totalBytes := 0
	for _, p := range fb.PNGs {
		totalBytes += len(p)
	}
	if d.rec != nil {
		d.rec.RecordCapture(elapsed, totalBytes, fb.Status)
	}
	return fb, err
}

func (d *sidecarTaskDriver) ExecuteChunk(ctx context.Context, req core.ExecuteChunkRequest) (core.ChunkResult, error) {
	start := time.Now()
	res, err := d.harness.sidecar.ExecuteChunk(ctx, req)
	elapsed := time.Since(start).Milliseconds()
	totalBytes := 0
	for _, p := range res.Frame.PNGs {
		totalBytes += len(p)
	}
	if d.rec != nil && !req.SkipSettle {
		d.rec.RecordExec(req.Actions, elapsed, res.ExecutedCount, totalBytes, res.Frame.Status, res.Frame.DiffRatio, res.AbortedReason, res.LayerUsed, err)
	}
	return res, err
}

func (d *sidecarTaskDriver) CancelChunk(ctx context.Context, chunkID uint64) error {
	return d.harness.sidecar.CancelChunk(ctx, chunkID)
}

func (d *sidecarTaskDriver) GetElementAt(ctx context.Context, x, y int) (core.ElementInfo, error) {
	start := time.Now()
	info, err := d.harness.sidecar.GetElementAt(ctx, x, y)
	if d.rec != nil {
		d.rec.RecordElementCheck(time.Since(start).Milliseconds())
	}
	return info, err
}

func (d *sidecarTaskDriver) CaptureAXSnapshot(ctx context.Context) (core.AXSnapshot, error) {
	return d.harness.sidecar.CaptureAXSnapshot(ctx)
}

func (d *sidecarTaskDriver) ListWindowSummaries(ctx context.Context) ([]core.WindowSummary, error) {
	return d.harness.sidecar.ListWindowSummaries(ctx)
}

func (d *sidecarTaskDriver) MoveWindowToVirtual(ctx context.Context, windowID uint32) error {
	return d.harness.sidecar.MoveWindowToVirtual(ctx, windowID)
}

func (d *sidecarTaskDriver) LaunchApp(ctx context.Context, appName string) (string, error) {
	return d.harness.sidecar.LaunchApp(ctx, appName)
}

func sidecarBrowserLaunchArgs(goos, appURL string, width, height int, tmpDir string) []string {
	args := []string{
		"--app=" + appURL,
	}
	if goos != "darwin" {
		args = append(args, "--kiosk")
	}
	args = append(args,
		fmt.Sprintf("--window-size=%d,%d", width, height),
		"--force-device-scale-factor=1",
		"--force-renderer-accessibility",
		"--no-first-run",
		"--no-default-browser-check",
		"--user-data-dir="+tmpDir,
	)
	return args
}

func resolveMacOSBundleExecutable(appPath string, fallbackNames []string) string {
	appPath = strings.TrimSpace(appPath)
	if appPath == "" || !strings.HasSuffix(appPath, ".app") {
		return ""
	}
	var names []string
	plistPath := filepath.Join(appPath, "Contents", "Info.plist")
	if out, err := exec.Command("plutil", "-extract", "CFBundleExecutable", "raw", "-o", "-", plistPath).Output(); err == nil {
		if execName := strings.TrimSpace(string(out)); execName != "" {
			names = append(names, execName)
		}
	}
	names = append(names, fallbackNames...)
	for _, name := range names {
		if strings.TrimSpace(name) == "" {
			continue
		}
		cand := filepath.Join(appPath, "Contents", "MacOS", name)
		if info, err := os.Stat(cand); err == nil && !info.IsDir() {
			return cand
		}
	}
	return ""
}

func resolveMacOSBrowserBinary() string {
	type bundleCandidate struct {
		bundleID      string
		fallbackNames []string
	}
	candidates := []bundleCandidate{
		{bundleID: "com.google.Chrome", fallbackNames: []string{"Google Chrome"}},
		{bundleID: "com.brave.Browser", fallbackNames: []string{"Brave Browser"}},
		{bundleID: "com.microsoft.edgemac", fallbackNames: []string{"Microsoft Edge"}},
		{bundleID: "org.chromium.Chromium", fallbackNames: []string{"Chromium"}},
	}
	for _, c := range candidates {
		out, err := exec.Command("mdfind", fmt.Sprintf("kMDItemCFBundleIdentifier == '%s'", c.bundleID)).Output()
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(out), "\n") {
			if bin := resolveMacOSBundleExecutable(line, c.fallbackNames); bin != "" {
				return bin
			}
		}
	}
	return ""
}

func resolveBrowserBinaryForSidecar() (string, error) {
	if envBin := strings.TrimSpace(os.Getenv("HACHIMI_CHROME_BIN")); envBin != "" {
		if _, err := os.Stat(envBin); err == nil {
			return envBin, nil
		}
	}
	if runtime.GOOS == "darwin" {
		if bin := resolveMacOSBrowserBinary(); bin != "" {
			return bin, nil
		}
	}
	if runtime.GOOS == "windows" {
		for _, root := range []string{os.Getenv("ProgramFiles"), os.Getenv("ProgramFiles(x86)"), os.Getenv("LOCALAPPDATA")} {
			if strings.TrimSpace(root) == "" {
				continue
			}
			for _, rel := range [][]string{
				{"Google", "Chrome", "Application", "chrome.exe"},
				{"Microsoft", "Edge", "Application", "msedge.exe"},
			} {
				cand := filepath.Join(append([]string{root}, rel...)...)
				if _, err := os.Stat(cand); err == nil {
					return cand, nil
				}
			}
		}
	}
	for _, name := range []string{"google-chrome", "chromium", "chrome", "msedge"} {
		if p, err := exec.LookPath(name); err == nil {
			return p, nil
		}
	}
	return "", fmt.Errorf("browser binary not found for --driver sidecar; set HACHIMI_CHROME_BIN")
}
