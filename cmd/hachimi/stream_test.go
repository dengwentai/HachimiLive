package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"hachimi/internal/core"
	"hachimi/internal/driver"
)

type fakeLiveSession struct {
	mu              sync.Mutex
	events          chan core.LiveServerEvent
	videoFrames     [][]byte
	audioChunks     [][]byte
	audioStreamEnds int
	texts           []string
	closed          bool
}

func newFakeLiveSession() *fakeLiveSession {
	return &fakeLiveSession{
		events: make(chan core.LiveServerEvent, 16),
	}
}

func (s *fakeLiveSession) SendInitialTurn(_ context.Context, jpeg []byte, text string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(jpeg) > 0 {
		cp := make([]byte, len(jpeg))
		copy(cp, jpeg)
		s.videoFrames = append(s.videoFrames, cp)
	}
	s.texts = append(s.texts, text)
	return nil
}

func (s *fakeLiveSession) SendRealtimeVideo(_ context.Context, jpeg []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := make([]byte, len(jpeg))
	copy(cp, jpeg)
	s.videoFrames = append(s.videoFrames, cp)
	return nil
}

func (s *fakeLiveSession) SendRealtimeAudio(_ context.Context, pcm16k []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := make([]byte, len(pcm16k))
	copy(cp, pcm16k)
	s.audioChunks = append(s.audioChunks, cp)
	return nil
}

func (s *fakeLiveSession) SendAudioStreamEnd(_ context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.audioStreamEnds++
	return nil
}

func (s *fakeLiveSession) SendRealtimeText(_ context.Context, text string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.texts = append(s.texts, text)
	return nil
}

func (s *fakeLiveSession) SendToolResponses(_ context.Context, _ []core.LiveToolResponse) error {
	return nil
}

func (s *fakeLiveSession) Events() <-chan core.LiveServerEvent {
	return s.events
}

func (s *fakeLiveSession) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closed {
		s.closed = true
		close(s.events)
	}
	return nil
}

type fakeLiveDialer struct {
	mu       sync.Mutex
	sessions []*fakeLiveSession
	connects []core.LiveConnectParams
}

func (d *fakeLiveDialer) Connect(_ context.Context, params core.LiveConnectParams) (core.LiveSession, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.connects = append(d.connects, params)
	sess := newFakeLiveSession()
	sess.events <- core.LiveServerEvent{SetupComplete: true}
	d.sessions = append(d.sessions, sess)
	return sess, nil
}

type fakeDisplayDriver struct {
	mu          sync.Mutex
	frameJPEG   []byte
	displayInfo driver.DisplayInfo
	windows     []driver.WindowInfo
	inputs      []driver.HumanInputEvent
	elementInfo core.ElementInfo
	axSnap      core.AXSnapshot
}

var (
	_ driver.DisplayDriver    = (*fakeDisplayDriver)(nil)
	_ core.WindowController   = (*fakeDisplayDriver)(nil)
	_ core.AXSnapshotProvider = (*fakeDisplayDriver)(nil)
)

func (d *fakeDisplayDriver) Capture(_ context.Context, _ string, zoomBox *core.NormBox) (core.FrameBundle, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	var frames [][]byte
	if len(d.frameJPEG) > 0 {
		cp := make([]byte, len(d.frameJPEG))
		copy(cp, d.frameJPEG)
		frames = [][]byte{cp}
	}
	return core.FrameBundle{
		Seq:     1,
		Width:   1280,
		Height:  800,
		Status:  core.FrameStatic,
		ZoomBox: zoomBox,
		PNGs:    frames,
	}, nil
}

func (d *fakeDisplayDriver) ExecuteChunk(_ context.Context, req core.ExecuteChunkRequest) (core.ChunkResult, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	var frames [][]byte
	if len(d.frameJPEG) > 0 {
		cp := make([]byte, len(d.frameJPEG))
		copy(cp, d.frameJPEG)
		frames = [][]byte{cp}
	}
	return core.ChunkResult{
		ChunkID:       req.ChunkID,
		ExecutedCount: len(req.Actions),
		LayerUsed:     "cgevent",
		Frame: core.FrameBundle{
			Seq:       2,
			Width:     1280,
			Height:    800,
			Status:    core.FrameStatic,
			DiffRatio: 0.12,
			PNGs:      frames,
		},
	}, nil
}

func (d *fakeDisplayDriver) CancelChunk(_ context.Context, _ uint64) error { return nil }

func (d *fakeDisplayDriver) GetElementAt(_ context.Context, _, _ int) (core.ElementInfo, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.elementInfo, nil
}

func (d *fakeDisplayDriver) InitDisplay(_ context.Context, width, height int) (driver.DisplayInfo, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	info := d.displayInfo
	if info.Width == 0 {
		info.Width = width
	}
	if info.Height == 0 {
		info.Height = height
	}
	return info, nil
}

func (d *fakeDisplayDriver) RequestPermission(_ context.Context, _ string) (driver.PermissionStatus, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return driver.PermissionStatus{
		ScreenCaptureGranted: d.displayInfo.ScreenCaptureGranted,
		AXTrusted:            d.displayInfo.AXTrusted,
	}, nil
}

func (d *fakeDisplayDriver) ListWindows(_ context.Context) ([]driver.WindowInfo, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]driver.WindowInfo, len(d.windows))
	copy(out, d.windows)
	return out, nil
}

func (d *fakeDisplayDriver) ListWindowSummaries(_ context.Context) ([]core.WindowSummary, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]core.WindowSummary, len(d.windows))
	for i, w := range d.windows {
		out[i] = core.WindowSummary{
			WindowID:         w.WindowID,
			AppName:          w.AppName,
			Title:            w.Title,
			OnVirtualDisplay: w.OnVirtualDisplay,
		}
	}
	return out, nil
}

func (d *fakeDisplayDriver) MoveWindow(_ context.Context, _ uint32, _ bool) error { return nil }
func (d *fakeDisplayDriver) MoveWindowToVirtual(_ context.Context, _ uint32) error {
	return nil
}
func (d *fakeDisplayDriver) LaunchApp(_ context.Context, app string) (string, error) {
	return app, nil
}

func (d *fakeDisplayDriver) InjectInput(_ context.Context, ev driver.HumanInputEvent) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.inputs = append(d.inputs, ev)
	return nil
}

func (d *fakeDisplayDriver) CaptureAXSnapshot(_ context.Context) (core.AXSnapshot, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.axSnap, nil
}

func (d *fakeDisplayDriver) OnPreviewFrame(_ func([]byte, uint64))           {}
func (d *fakeDisplayDriver) OnWatchEvent(_ func(core.FrameBundle))           {}
func (d *fakeDisplayDriver) OnHumanInterrupt(_ func(string))                 {}
func (d *fakeDisplayDriver) OnPortalCursor(_ func(driver.PortalCursorEvent)) {}
func (d *fakeDisplayDriver) OnAgentCursor(_ func(driver.AgentCursorEvent))   {}
func (d *fakeDisplayDriver) Close() error                                    { return nil }

func TestPreviewHubFrameLongPollAndTimeout(t *testing.T) {
	hub := NewPreviewHub()
	defer hub.Close()

	srv := httptest.NewServer(newAppMux(hub))
	defer srv.Close()

	res, err := http.Get(srv.URL + "/frame")
	if err != nil {
		t.Fatalf("initial /frame request failed: %v", err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("expected 204 before first frame, got %d", res.StatusCode)
	}

	frame1 := []byte{0xff, 0xd8, 0xff, 0xe0, 0x01, 0xff, 0xd9}
	hub.Publish(frame1, 1)

	res, err = http.Get(srv.URL + "/frame")
	if err != nil {
		t.Fatalf("latest /frame request failed: %v", err)
	}
	body1, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for frame 1, got %d", res.StatusCode)
	}
	if got := res.Header.Get("X-Frame-Seq"); got != "1" {
		t.Fatalf("expected X-Frame-Seq=1, got %q", got)
	}
	if !bytes.Equal(body1, frame1) {
		t.Fatalf("frame 1 body mismatch: got %v, want %v", body1, frame1)
	}

	res, err = http.Get(srv.URL + "/frame?after=1&wait_ms=50")
	if err != nil {
		t.Fatalf("timeout /frame request failed: %v", err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("expected 204 on long-poll timeout, got %d", res.StatusCode)
	}

	frame2 := []byte{0xff, 0xd8, 0xff, 0xe0, 0x02, 0xff, 0xd9}
	go func() {
		time.Sleep(35 * time.Millisecond)
		hub.Publish(frame2, 2)
	}()

	res, err = http.Get(srv.URL + "/frame?after=1&wait_ms=1500")
	if err != nil {
		t.Fatalf("long-poll /frame request failed: %v", err)
	}
	body2, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on long-poll wakeup, got %d", res.StatusCode)
	}
	if got := res.Header.Get("X-Frame-Seq"); got != "2" {
		t.Fatalf("expected X-Frame-Seq=2, got %q", got)
	}
	if !bytes.Equal(body2, frame2) {
		t.Fatalf("frame 2 body mismatch: got %v, want %v", body2, frame2)
	}

	indexRes, err := http.Get(srv.URL + "/")
	if err != nil {
		t.Fatalf("GET / failed: %v", err)
	}
	indexHTML, _ := io.ReadAll(indexRes.Body)
	_ = indexRes.Body.Close()
	if indexRes.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for index.html, got %d", indexRes.StatusCode)
	}
	if !strings.Contains(string(indexHTML), "HachimiLive") {
		t.Fatalf("embedded index.html missing HachimiLive title")
	}
}

func TestHachimiServiceRPCStatusModeVoiceAndDirectInput(t *testing.T) {
	cfg := core.DefaultLiveConfig()
	cfg.APIKey = "test-key"

	dialer := &fakeLiveDialer{}
	drv := &fakeDisplayDriver{
		frameJPEG: []byte{0xff, 0xd8, 0xaa, 0xff, 0xd9},
		displayInfo: driver.DisplayInfo{
			DisplayID:            7,
			Width:                1280,
			Height:               800,
			Virtual:              true,
			AXTrusted:            true,
			ScreenCaptureGranted: true,
		},
	}

	svc := NewHachimiService(cfg)
	orch := core.NewOrchestrator(dialer, drv, cfg, svc.observeEvent)
	defer orch.Close()

	svc.setDriver(drv, drv.displayInfo, true)
	svc.setOrchestrator(orch)

	snap := svc.GetStatus()
	if !snap.DriverReady || !snap.ScreenCaptureGranted || !snap.AXTrusted {
		t.Fatalf("unexpected initial readiness in snapshot: %+v", snap)
	}
	if snap.LiveMode != core.LiveModeSilent {
		t.Fatalf("expected initial live_mode=silent, got %q", snap.LiveMode)
	}
	if snap.Model != core.DefaultLiveModel {
		t.Fatalf("expected fixed model=%q, got %q", core.DefaultLiveModel, snap.Model)
	}

	modeSnap, err := svc.SetLiveMode("voice")
	if err != nil {
		t.Fatalf("SetLiveMode(voice) error: %v", err)
	}
	if modeSnap.LiveMode != core.LiveModeVoice {
		t.Fatalf("expected live_mode=voice, got %q", modeSnap.LiveMode)
	}
	if _, err := svc.SetLiveMode("telepathy"); err == nil {
		t.Fatalf("expected error for unsupported live mode")
	}

	if err := svc.InjectInput(driver.HumanInputEvent{Kind: "click", X: 300, Y: 200, Button: "left", ClickCount: 1}); err != nil {
		t.Fatalf("InjectInput while idle error: %v", err)
	}
	drv.mu.Lock()
	idleInputs := len(drv.inputs)
	drv.mu.Unlock()
	if idleInputs != 0 {
		t.Fatalf("expected direct input blocked while idle without human control, got %d", idleInputs)
	}

	idleHumanSnap, err := svc.ToggleHumanControl()
	if err != nil || !idleHumanSnap.HumanControl || idleHumanSnap.State != string(core.StateHumanActive) {
		t.Fatalf("ToggleHumanControl enter while idle unexpected: snap=%+v err=%v", idleHumanSnap, err)
	}
	if err := svc.InjectInput(driver.HumanInputEvent{Kind: "click", X: 300, Y: 200, Button: "left", ClickCount: 1}); err != nil {
		t.Fatalf("InjectInput while idle with human control error: %v", err)
	}
	drv.mu.Lock()
	idleHumanInputs := len(drv.inputs)
	drv.mu.Unlock()
	if idleHumanInputs != 1 {
		t.Fatalf("expected 1 direct input while idle with human control, got %d", idleHumanInputs)
	}
	idleExitSnap, err := svc.ToggleHumanControl()
	if err != nil || idleExitSnap.HumanControl || idleExitSnap.State != string(core.StateIdle) {
		t.Fatalf("ToggleHumanControl exit while idle unexpected: snap=%+v err=%v", idleExitSnap, err)
	}
	if err := svc.InjectInput(driver.HumanInputEvent{Kind: "click", X: 310, Y: 210, Button: "left", ClickCount: 1}); err != nil {
		t.Fatalf("InjectInput after exiting idle human control error: %v", err)
	}
	drv.mu.Lock()
	afterIdleExitInputs := len(drv.inputs)
	drv.mu.Unlock()
	if afterIdleExitInputs != 1 {
		t.Fatalf("expected direct input suppressed after exiting human control, got %d", afterIdleExitInputs)
	}

	if err := svc.StartVoiceStream(); err != nil {
		t.Fatalf("StartVoiceStream error: %v", err)
	}

	pcmSample := []byte{0x10, 0x00, 0xf0, 0xff, 0x20, 0x01, 0xe0, 0xfe}
	encodedPCM := base64.StdEncoding.EncodeToString(pcmSample)
	if err := svc.PushAudioChunk(encodedPCM); err != nil {
		t.Fatalf("PushAudioChunk error: %v", err)
	}
	if err := svc.PushAudioChunk("%%%invalid-base64%%%"); err == nil {
		t.Fatalf("expected error for invalid base64 audio chunk")
	}
	if err := svc.EndAudioTurn(); err != nil {
		t.Fatalf("EndAudioTurn error: %v", err)
	}

	dialer.mu.Lock()
	if len(dialer.sessions) != 1 {
		dialer.mu.Unlock()
		t.Fatalf("expected 1 live session, got %d", len(dialer.sessions))
	}
	sess := dialer.sessions[0]
	connParams := dialer.connects[0]
	dialer.mu.Unlock()

	if connParams.Mode != core.LiveModeVoice {
		t.Fatalf("expected session connected in voice mode, got %q", connParams.Mode)
	}
	if connParams.Model != core.DefaultLiveModel {
		t.Fatalf("expected session model=%q, got %q", core.DefaultLiveModel, connParams.Model)
	}

	sess.mu.Lock()
	gotChunks := len(sess.audioChunks)
	var firstChunk []byte
	if gotChunks > 0 {
		firstChunk = sess.audioChunks[0]
	}
	gotEnds := sess.audioStreamEnds
	sess.mu.Unlock()

	if gotChunks != 1 || !bytes.Equal(firstChunk, pcmSample) {
		t.Fatalf("decoded PCM chunk mismatch: count=%d got=%v want=%v", gotChunks, firstChunk, pcmSample)
	}
	if gotEnds != 1 {
		t.Fatalf("expected 1 audioStreamEnd, got %d", gotEnds)
	}

	var openedLink string
	svc.openSettingsFn = func(link string) error {
		openedLink = link
		return nil
	}
	if _, err := svc.OpenPermissionSettings("screen"); err != nil || !strings.Contains(openedLink, "Privacy_ScreenCapture") {
		t.Fatalf("OpenPermissionSettings(screen) unexpected: link=%q err=%v", openedLink, err)
	}

	if err := svc.SubmitOrSteer("Open the docs window"); err != nil {
		t.Fatalf("SubmitOrSteer error: %v", err)
	}
	if !svc.GetStatus().HasActiveTask {
		t.Fatalf("expected HasActiveTask=true after SubmitOrSteer")
	}

	if err := svc.InjectInput(driver.HumanInputEvent{Kind: "click", X: 500, Y: 400, Button: "left", ClickCount: 1}); err != nil {
		t.Fatalf("InjectInput during active task error: %v", err)
	}
	drv.mu.Lock()
	duringActiveInputs := len(drv.inputs)
	drv.mu.Unlock()
	if duringActiveInputs != 1 {
		t.Fatalf("expected passive/stray input suppressed while task active, got %d inputs", duringActiveInputs)
	}

	humanSnap, err := svc.ToggleHumanControl()
	if err != nil || !humanSnap.HumanControl || humanSnap.State != string(core.StateHumanActive) {
		t.Fatalf("ToggleHumanControl enter unexpected: snap=%+v err=%v", humanSnap, err)
	}
	if err := svc.InjectInput(driver.HumanInputEvent{Kind: "click", X: 520, Y: 410, Button: "left", ClickCount: 1}); err != nil {
		t.Fatalf("InjectInput during human takeover error: %v", err)
	}
	drv.mu.Lock()
	duringTakeoverInputs := len(drv.inputs)
	drv.mu.Unlock()
	if duringTakeoverInputs != 2 {
		t.Fatalf("expected direct input enabled during human takeover, got %d inputs", duringTakeoverInputs)
	}
	resumedSnap, err := svc.ToggleHumanControl()
	if err != nil || resumedSnap.HumanControl || resumedSnap.HasActiveTask {
		t.Fatalf("ToggleHumanControl exit unexpected: snap=%+v err=%v", resumedSnap, err)
	}

	if err := svc.ApproveHighRisk(); err != nil {
		t.Fatalf("ApproveHighRisk error: %v", err)
	}
	if err := svc.RejectHighRisk(); err != nil {
		t.Fatalf("RejectHighRisk error: %v", err)
	}

	stoppedSnap, err := svc.StopTask()
	if err != nil || stoppedSnap.HasActiveTask {
		t.Fatalf("StopTask unexpected: snap=%+v err=%v", stoppedSnap, err)
	}

	clearedSnap, err := svc.ClearSession()
	if err != nil || clearedSnap.LiveConnected {
		t.Fatalf("ClearSession unexpected: snap=%+v err=%v", clearedSnap, err)
	}

	svc.installVDDFn = func(_ context.Context) error { return nil }
	svc.vddPollInterval = time.Millisecond
	vddSnap, err := svc.InstallVirtualDisplay()
	if err != nil || !vddSnap.Display.Virtual {
		t.Fatalf("InstallVirtualDisplay unexpected: snap=%+v err=%v", vddSnap, err)
	}

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if svc.GetStatus().LiveConnected {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !svc.GetStatus().LiveConnected {
		t.Fatalf("expected WarmStart to pre-connect Live session after display init with APIKey")
	}
}

func TestSessionTraceRecorderRollingPruneAndCapture(t *testing.T) {
	sessionsRoot := t.TempDir()
	for i := 1; i <= 24; i++ {
		dirName := fmt.Sprintf("20260101-%06d", i)
		if err := os.MkdirAll(filepath.Join(sessionsRoot, dirName), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", dirName, err)
		}
	}

	activeDir := filepath.Join(sessionsRoot, "20260101-000025")
	rec := newSessionTraceRecorder(activeDir, sessionsRoot)
	if rec == nil {
		t.Fatalf("expected non-nil trace recorder")
	}

	inJPEG := []byte{0xff, 0xd8, 0x11, 0xff, 0xd9}
	outJPEG := []byte{0xff, 0xd8, 0x22, 0xff, 0xd9}
	drv := &fakeDisplayDriver{
		frameJPEG: inJPEG,
		elementInfo: core.ElementInfo{
			Found: true,
			Role:  "AXButton",
			Title: "Submit",
		},
		axSnap: core.AXSnapshot{
			Items: []core.AXItem{{Key: "b1", Line: "btn Submit @ 640,400"}},
		},
	}

	wrapped := rec.WrapActionDriver(drv)

	rec.RecordEvent(core.OrchestratorEvent{
		Type:           "audio_out",
		State:          core.StateThinking,
		Model:          core.DefaultLiveModel,
		LiveMode:       core.LiveModeVoice,
		Turn:           1,
		AudioPCM24kB64: "AAAA",
		AudioBytesOut:  3,
	})
	rec.RecordEvent(core.OrchestratorEvent{
		Type:    "voice_user",
		Message: "Click the",
	})
	rec.RecordEvent(core.OrchestratorEvent{
		Type:    "voice_user",
		Message: "Submit button.",
	})
	rec.RecordEvent(core.OrchestratorEvent{
		Type:      "action_parsed",
		Turn:      1,
		LatencyMs: 620,
		Note:      "Clicking Submit",
	})

	axProvider, ok := wrapped.(core.AXSnapshotProvider)
	if !ok {
		t.Fatalf("wrapped driver does not implement core.AXSnapshotProvider")
	}
	axSnap, err := axProvider.CaptureAXSnapshot(context.Background())
	if err != nil || len(axSnap.Items) != 1 {
		t.Fatalf("wrapped CaptureAXSnapshot unexpected: snap=%+v err=%v", axSnap, err)
	}

	if _, err := wrapped.Capture(context.Background(), "latest", nil); err != nil {
		t.Fatalf("wrapped Capture error: %v", err)
	}
	if _, err := wrapped.GetElementAt(context.Background(), 640, 400); err != nil {
		t.Fatalf("wrapped GetElementAt error: %v", err)
	}

	drv.mu.Lock()
	drv.frameJPEG = outJPEG
	drv.mu.Unlock()

	_, err = wrapped.ExecuteChunk(context.Background(), core.ExecuteChunkRequest{
		ChunkID: 9,
		Actions: []core.Action{{A: "click", X: 640, Y: 400}},
	})
	if err != nil {
		t.Fatalf("wrapped ExecuteChunk error: %v", err)
	}

	rec.RecordEvent(core.OrchestratorEvent{
		Type:    "done",
		Turn:    1,
		Message: "Submitted successfully",
	})

	rec.Close()

	entries, err := os.ReadDir(sessionsRoot)
	if err != nil {
		t.Fatalf("readdir sessionsRoot: %v", err)
	}
	var keptDirs []string
	for _, entry := range entries {
		if entry.IsDir() {
			keptDirs = append(keptDirs, entry.Name())
		}
	}
	if len(keptDirs) != maxRetainedTraceSessions {
		t.Fatalf("expected %d retained session dirs, got %d (%v)", maxRetainedTraceSessions, len(keptDirs), keptDirs)
	}
	for i := 1; i <= 5; i++ {
		pruned := fmt.Sprintf("20260101-%06d", i)
		if _, statErr := os.Stat(filepath.Join(sessionsRoot, pruned)); !os.IsNotExist(statErr) {
			t.Fatalf("expected old session %s to be pruned", pruned)
		}
	}

	latestBytes, err := os.ReadFile(filepath.Join(sessionsRoot, "latest.txt"))
	if err != nil {
		t.Fatalf("read latest.txt: %v", err)
	}
	if strings.TrimSpace(string(latestBytes)) != "20260101-000025" {
		t.Fatalf("unexpected latest.txt: %q", string(latestBytes))
	}

	eventsRaw, err := os.ReadFile(filepath.Join(activeDir, "events.jsonl"))
	if err != nil {
		t.Fatalf("read events.jsonl: %v", err)
	}
	eventsLines := bytes.Split(bytes.TrimSpace(eventsRaw), []byte("\n"))
	var evEntry traceEventEntry
	if err := json.Unmarshal(eventsLines[0], &evEntry); err != nil {
		t.Fatalf("unmarshal events.jsonl: %v", err)
	}
	if evEntry.Event.AudioPCM24kB64 != "" || evEntry.Event.AudioBytesOut != 3 {
		t.Fatalf("expected audio base64 stripped and byte count preserved, got %+v", evEntry.Event)
	}

	transcriptRaw, err := os.ReadFile(filepath.Join(activeDir, "transcript.md"))
	if err != nil {
		t.Fatalf("read transcript.md: %v", err)
	}
	mdText := string(transcriptRaw)
	for _, want := range []string{"User (voice)", "Click the Submit button.", "Clicking Submit", "click 640 400", "model=620ms", "Submitted successfully"} {
		if !strings.Contains(mdText, want) {
			t.Fatalf("transcript.md missing %q:\n%s", want, mdText)
		}
	}

	axRaw, err := os.ReadFile(filepath.Join(activeDir, "turn_0001_ax.txt"))
	if err != nil || !strings.Contains(string(axRaw), "btn Submit @ 640,400") {
		t.Fatalf("turn_0001_ax.txt mismatch: got=%q err=%v", string(axRaw), err)
	}

	traceRaw, err := os.ReadFile(filepath.Join(activeDir, "trace.jsonl"))
	if err != nil {
		t.Fatalf("read trace.jsonl: %v", err)
	}
	var turnEntry traceTurnEntry
	if err := json.Unmarshal(bytes.TrimSpace(traceRaw), &turnEntry); err != nil {
		t.Fatalf("unmarshal trace.jsonl: %v", err)
	}
	if len(turnEntry.Actions) != 1 || turnEntry.Actions[0] != "click 640 400" {
		t.Fatalf("unexpected traced actions: %+v", turnEntry.Actions)
	}
	if turnEntry.ElementHit == nil || turnEntry.ElementHit.Title != "Submit" {
		t.Fatalf("expected traced element hit Submit, got %+v", turnEntry.ElementHit)
	}

	gotIn, err := os.ReadFile(filepath.Join(activeDir, "turn_0001_in.jpg"))
	if err != nil || !bytes.Equal(gotIn, inJPEG) {
		t.Fatalf("turn_0001_in.jpg mismatch: got=%v err=%v", gotIn, err)
	}
	gotOut, err := os.ReadFile(filepath.Join(activeDir, "turn_0001_out.jpg"))
	if err != nil || !bytes.Equal(gotOut, outJPEG) {
		t.Fatalf("turn_0001_out.jpg mismatch: got=%v err=%v", gotOut, err)
	}
}

func TestResolveDotEnvAndTraceDirEnvOverride(t *testing.T) {
	tmp := t.TempDir()
	customEnv := filepath.Join(tmp, "custom.env")
	if err := os.WriteFile(customEnv, []byte("GEMINI_API_KEY=abc\n"), 0o644); err != nil {
		t.Fatalf("write custom.env: %v", err)
	}
	t.Setenv("HACHIMI_ENV_FILE", customEnv)
	if got := resolveDotEnvPath(); got != customEnv {
		t.Fatalf("resolveDotEnvPath() = %q, want %q", got, customEnv)
	}

	traceRoot := filepath.Join(tmp, "traces")
	dir, root := resolveTraceDir("", traceRoot)
	if root != traceRoot || filepath.Dir(dir) != traceRoot {
		t.Fatalf("resolveTraceDir env root mismatch: dir=%q root=%q", dir, root)
	}
	if offDir, offRoot := resolveTraceDir("", "off"); offDir != "" || offRoot != "" {
		t.Fatalf("expected trace disabled for 'off', got dir=%q root=%q", offDir, offRoot)
	}
}
