package core

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type initialTurnCall struct {
	JPEG []byte
	Text string
}

type fakeLiveSession struct {
	mu           sync.Mutex
	eventsCh     chan LiveServerEvent
	initialTurns []initialTurnCall
	videos       [][]byte
	audios       [][]byte
	audioEnds    int
	texts        []string
	toolResps    [][]LiveToolResponse
	sendToolHook func([]LiveToolResponse) error
	closed       bool

	notifyCh chan struct{}
}

func newFakeLiveSession() *fakeLiveSession {
	return &fakeLiveSession{
		eventsCh: make(chan LiveServerEvent, 64),
		notifyCh: make(chan struct{}, 1),
	}
}

func (s *fakeLiveSession) signal() {
	select {
	case s.notifyCh <- struct{}{}:
	default:
	}
}

func (s *fakeLiveSession) SendInitialTurn(_ context.Context, jpg []byte, text string) error {
	s.mu.Lock()
	cp := append([]byte(nil), jpg...)
	s.initialTurns = append(s.initialTurns, initialTurnCall{JPEG: cp, Text: text})
	s.mu.Unlock()
	s.signal()
	return nil
}

func (s *fakeLiveSession) SendRealtimeVideo(_ context.Context, jpg []byte) error {
	s.mu.Lock()
	s.videos = append(s.videos, append([]byte(nil), jpg...))
	s.mu.Unlock()
	s.signal()
	return nil
}

func (s *fakeLiveSession) SendRealtimeAudio(_ context.Context, pcm16k []byte) error {
	s.mu.Lock()
	s.audios = append(s.audios, append([]byte(nil), pcm16k...))
	s.mu.Unlock()
	s.signal()
	return nil
}

func (s *fakeLiveSession) SendAudioStreamEnd(_ context.Context) error {
	s.mu.Lock()
	s.audioEnds++
	s.mu.Unlock()
	s.signal()
	return nil
}

func (s *fakeLiveSession) SendRealtimeText(_ context.Context, text string) error {
	s.mu.Lock()
	s.texts = append(s.texts, text)
	s.mu.Unlock()
	s.signal()
	return nil
}

func (s *fakeLiveSession) SendToolResponses(_ context.Context, responses []LiveToolResponse) error {
	s.mu.Lock()
	hook := s.sendToolHook
	cp := make([]LiveToolResponse, len(responses))
	copy(cp, responses)
	s.toolResps = append(s.toolResps, cp)
	s.mu.Unlock()
	s.signal()
	if hook != nil {
		return hook(cp)
	}
	return nil
}

func (s *fakeLiveSession) Events() <-chan LiveServerEvent {
	return s.eventsCh
}

func (s *fakeLiveSession) Close() error {
	s.mu.Lock()
	if !s.closed {
		s.closed = true
		close(s.eventsCh)
	}
	s.mu.Unlock()
	s.signal()
	return nil
}

func (s *fakeLiveSession) waitFor(t *testing.T, desc string, pred func(*fakeLiveSession) bool) {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		s.mu.Lock()
		ok := pred(s)
		s.mu.Unlock()
		if ok {
			return
		}
		select {
		case <-s.notifyCh:
		case <-deadline:
			t.Fatalf("timed out waiting for %s", desc)
		}
	}
}

type fakeLiveDialer struct {
	mu       sync.Mutex
	sessions []*fakeLiveSession
	params   []LiveConnectParams
}

func (d *fakeLiveDialer) Connect(_ context.Context, params LiveConnectParams) (LiveSession, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.params = append(d.params, params)
	sess := newFakeLiveSession()
	d.sessions = append(d.sessions, sess)
	return sess, nil
}

func (d *fakeLiveDialer) count() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.sessions)
}

func (d *fakeLiveDialer) latestSession() *fakeLiveSession {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.sessions) == 0 {
		return nil
	}
	return d.sessions[len(d.sessions)-1]
}

type fakeDriver struct {
	mu              sync.Mutex
	width           int
	height          int
	captureJPEG     []byte
	zoomCaptureBox  *NormBox
	axSnap          AXSnapshot
	axSnapshotCalls int
	elements        map[[2]int]ElementInfo
	chunks          []ExecuteChunkRequest
	canceledChunks  []uint64
	windows         []WindowSummary
	movedWindows    []uint32
	launchedApps    []string
	moveErrByID     map[uint32]error
	launchWindow    *WindowSummary

	executeHook func(ctx context.Context, req ExecuteChunkRequest) (ChunkResult, error)
	chunkEnter  chan uint64
}

func newFakeDriver() *fakeDriver {
	return &fakeDriver{
		width:       1280,
		height:      800,
		captureJPEG: []byte("frame-initial-jpeg"),
		elements:    make(map[[2]int]ElementInfo),
		chunkEnter:  make(chan uint64, 8),
	}
}

func (d *fakeDriver) Capture(_ context.Context, mode string, zoomBox *NormBox) (FrameBundle, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if mode == "zoom" && zoomBox != nil {
		cp := *zoomBox
		d.zoomCaptureBox = &cp
	}
	jpg := append([]byte(nil), d.captureJPEG...)
	status := FrameStatic
	if mode == "zoom" {
		status = FrameZoomCrop
	}
	return FrameBundle{
		Seq:    1,
		Width:  d.width,
		Height: d.height,
		Status: status,
		PNGs:   [][]byte{jpg},
	}, nil
}

func (d *fakeDriver) ExecuteChunk(ctx context.Context, req ExecuteChunkRequest) (ChunkResult, error) {
	d.mu.Lock()
	cpActions := append([]Action(nil), req.Actions...)
	reqCopy := req
	reqCopy.Actions = cpActions
	d.chunks = append(d.chunks, reqCopy)
	hook := d.executeHook
	jpg := append([]byte(nil), d.captureJPEG...)
	w, h := d.width, d.height
	d.mu.Unlock()

	select {
	case d.chunkEnter <- req.ChunkID:
	default:
	}

	if hook != nil {
		return hook(ctx, reqCopy)
	}
	return ChunkResult{
		ChunkID:       req.ChunkID,
		ExecutedCount: len(req.Actions),
		LayerUsed:     "CG",
		Frame: FrameBundle{
			Seq:    req.ChunkID + 1,
			Width:  w,
			Height: h,
			Status: FrameStatic,
			PNGs:   [][]byte{jpg},
		},
	}, nil
}

func (d *fakeDriver) CancelChunk(_ context.Context, chunkID uint64) error {
	d.mu.Lock()
	d.canceledChunks = append(d.canceledChunks, chunkID)
	d.mu.Unlock()
	return nil
}

func (d *fakeDriver) GetElementAt(_ context.Context, x, y int) (ElementInfo, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if el, ok := d.elements[[2]int{x, y}]; ok {
		return el, nil
	}
	return ElementInfo{}, nil
}

func (d *fakeDriver) CaptureAXSnapshot(_ context.Context) (AXSnapshot, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.axSnapshotCalls++
	return d.axSnap, nil
}

func (d *fakeDriver) ListWindowSummaries(_ context.Context) ([]WindowSummary, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]WindowSummary(nil), d.windows...), nil
}

func (d *fakeDriver) MoveWindowToVirtual(_ context.Context, windowID uint32) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.movedWindows = append(d.movedWindows, windowID)
	if err := d.moveErrByID[windowID]; err != nil {
		return err
	}
	for i := range d.windows {
		if d.windows[i].WindowID == windowID {
			d.windows[i].OnVirtualDisplay = true
		}
	}
	return nil
}

func (d *fakeDriver) LaunchApp(_ context.Context, appName string) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.launchedApps = append(d.launchedApps, appName)
	if d.launchWindow != nil {
		win := *d.launchWindow
		d.windows = append(d.windows, win)
		return win.AppName, nil
	}
	d.windows = append(d.windows, WindowSummary{
		WindowID:         901,
		AppName:          "Notepad",
		Title:            "Untitled - Notepad",
		OnVirtualDisplay: false,
	})
	return "Notepad", nil
}

type eventCollector struct {
	mu       sync.Mutex
	events   []OrchestratorEvent
	notifyCh chan struct{}
}

func newEventCollector() *eventCollector {
	return &eventCollector{notifyCh: make(chan struct{}, 1)}
}

func (c *eventCollector) record(ev OrchestratorEvent) {
	c.mu.Lock()
	c.events = append(c.events, ev)
	c.mu.Unlock()
	select {
	case c.notifyCh <- struct{}{}:
	default:
	}
}

func (c *eventCollector) waitForType(t *testing.T, evType string) OrchestratorEvent {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		c.mu.Lock()
		for _, ev := range c.events {
			if ev.Type == evType {
				c.mu.Unlock()
				return ev
			}
		}
		c.mu.Unlock()
		select {
		case <-c.notifyCh:
		case <-deadline:
			t.Fatalf("timed out waiting for event type %q", evType)
		}
	}
}

func (c *eventCollector) waitForCount(t *testing.T, evType string, want int) []OrchestratorEvent {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		c.mu.Lock()
		var matched []OrchestratorEvent
		for _, ev := range c.events {
			if ev.Type == evType {
				matched = append(matched, ev)
			}
		}
		c.mu.Unlock()
		if len(matched) >= want {
			return matched
		}
		select {
		case <-c.notifyCh:
		case <-deadline:
			t.Fatalf("timed out waiting for %d %q events (got %d)", want, evType, len(matched))
		}
	}
}

func TestClickTypeSelectAllCausalToolResponseAndDone(t *testing.T) {
	dialer := &fakeLiveDialer{}
	drv := newFakeDriver()
	drv.axSnap = AXSnapshot{
		Items: []AXItem{
			{Key: "input|Search", Line: `input "Search" (640,200)`},
		},
	}
	collector := newEventCollector()
	orch := NewOrchestrator(dialer, drv, DefaultLiveConfig(), collector.record)
	defer orch.Close()

	if err := orch.SubmitInstruction("Search for HachimiLive"); err != nil {
		t.Fatalf("SubmitInstruction: %v", err)
	}
	if !orch.HasActiveTask() || orch.ActiveTaskSummary() != "Search for HachimiLive" {
		t.Fatalf("unexpected active task state: has=%v summary=%q", orch.HasActiveTask(), orch.ActiveTaskSummary())
	}

	sess := dialer.latestSession()
	sess.waitFor(t, "initial turn", func(s *fakeLiveSession) bool { return len(s.initialTurns) == 1 })
	sess.mu.Lock()
	initTurn := sess.initialTurns[0]
	sess.mu.Unlock()
	if !strings.Contains(initTurn.Text, `input "Search" (500,250)`) {
		t.Fatalf("initial turn missing normalized [0, 1000] AX coordinates: %q", initTurn.Text)
	}

	drv.mu.Lock()
	drv.captureJPEG = []byte("post-click-jpeg")
	drv.mu.Unlock()

	sess.eventsCh <- LiveServerEvent{
		PromptTokens:   120,
		ResponseTokens: 18,
		ToolCalls: []LiveToolCall{{
			ID:   "call-1",
			Name: "click",
			Args: map[string]any{
				"x":    500,
				"y":    250,
				"note": "focus search input",
			},
		}},
	}

	sess.waitFor(t, "click tool response", func(s *fakeLiveSession) bool { return len(s.toolResps) == 1 })

	drv.mu.Lock()
	if len(drv.chunks) != 1 || len(drv.chunks[0].Actions) != 1 {
		t.Fatalf("expected 1 click chunk, got %+v", drv.chunks)
	}
	gotClick := drv.chunks[0].Actions[0]
	drv.captureJPEG = []byte("post-type-jpeg")
	drv.mu.Unlock()

	if gotClick.A != "click" || gotClick.X != 640 || gotClick.Y != 200 {
		t.Fatalf("click pixel action = %+v, want click (640, 200)", gotClick)
	}

	sess.mu.Lock()
	resp1 := sess.toolResps[0][0]
	sess.mu.Unlock()
	if len(resp1.JPEGs) != 1 || string(resp1.JPEGs[0]) != "post-click-jpeg" {
		t.Fatalf("resp1 JPEGs = %q, want [post-click-jpeg]", resp1.JPEGs)
	}
	axResp, _ := resp1.Response["ax_snapshot"].(string)
	if !strings.Contains(axResp, `(500,250)`) {
		t.Fatalf("expected normalized AX snapshot on changed frame resp1, got %q", axResp)
	}
	drv.mu.Lock()
	drv.axSnap = AXSnapshot{
		Items: []AXItem{{Key: "search-filled", Line: `textbox "Search" val="HachimiLive" (640,200)`}},
	}
	drv.mu.Unlock()

	sess.eventsCh <- LiveServerEvent{
		ToolCalls: []LiveToolCall{{
			ID:   "call-2",
			Name: "type_text",
			Args: map[string]any{
				"text":        "HachimiLive",
				"select_all":  true,
				"press_enter": true,
				"note":        "replace text and submit",
			},
		}},
	}

	sess.waitFor(t, "type_text tool response", func(s *fakeLiveSession) bool { return len(s.toolResps) == 2 })

	wantSelectAll := "Ctrl+a"
	if runtime.GOOS == "darwin" {
		wantSelectAll = "Cmd+a"
	}
	drv.mu.Lock()
	typeActions := drv.chunks[1].Actions
	drv.mu.Unlock()
	if len(typeActions) != 4 ||
		typeActions[0].A != "key" || typeActions[0].K != wantSelectAll ||
		typeActions[1].A != "key" || typeActions[1].K != "Backspace" ||
		typeActions[2].A != "type" || typeActions[2].T != "HachimiLive" ||
		typeActions[3].A != "key" || typeActions[3].K != "Return" {
		t.Fatalf("unexpected type_text chunk actions: %+v", typeActions)
	}

	sess.mu.Lock()
	resp2 := sess.toolResps[1][0]
	sess.mu.Unlock()
	axDelta, _ := resp2.Response["ax_snapshot"].(string)
	if !strings.Contains(axDelta, `val="HachimiLive"`) || !strings.Contains(axDelta, `(500,250)`) {
		t.Fatalf("expected delta-emitted normalized AX snapshot when AX changed, got %q", axDelta)
	}
	if _, hasNotes := resp2.Response["notes"]; hasNotes {
		t.Fatalf("legacy notes array must not be echoed in stream-native tool response: %+v", resp2.Response)
	}

	sess.eventsCh <- LiveServerEvent{
		ToolCalls: []LiveToolCall{{
			ID:   "call-3",
			Name: "done",
			Args: map[string]any{"summary": "Searched for HachimiLive"},
		}},
	}

	doneEv := collector.waitForType(t, "done")
	if doneEv.Message != "Searched for HachimiLive" {
		t.Fatalf("done message = %q, want %q", doneEv.Message, "Searched for HachimiLive")
	}
	if orch.State() != StateIdle || orch.HasActiveTask() || !orch.LiveConnected() {
		t.Fatalf("post-done state: state=%s hasTask=%v connected=%v", orch.State(), orch.HasActiveTask(), orch.LiveConnected())
	}
	thoughts := collector.waitForCount(t, "thought", 2)
	if thoughts[0].Note != "focus search input" {
		t.Fatalf("thought[0] = %+v", thoughts[0])
	}
	chunkDones := collector.waitForCount(t, "chunk_done", 3)
	if chunkDones[0].PromptTokens != 120 || chunkDones[0].ResponseTokens != 18 {
		t.Fatalf("chunk_done token metrics missing: %+v", chunkDones[0])
	}
}

func TestSingleFlightFenceSuppressesWatchDuringActAndStreamsInWatch(t *testing.T) {
	dialer := &fakeLiveDialer{}
	drv := newFakeDriver()
	cfg := DefaultLiveConfig()
	cfg.WatchFPS = 20.0

	blockAct := make(chan struct{})
	drv.executeHook = func(ctx context.Context, req ExecuteChunkRequest) (ChunkResult, error) {
		<-blockAct
		return ChunkResult{
			ChunkID:       req.ChunkID,
			ExecutedCount: len(req.Actions),
			Frame: FrameBundle{
				Width:  1280,
				Height: 800,
				Status: FrameStatic,
				PNGs:   [][]byte{[]byte("settled-after-act")},
			},
		}, nil
	}

	collector := newEventCollector()
	orch := NewOrchestrator(dialer, drv, cfg, collector.record)
	defer orch.Close()

	if err := orch.SubmitInstruction("Click button once"); err != nil {
		t.Fatalf("SubmitInstruction: %v", err)
	}
	sess := dialer.latestSession()

	sess.eventsCh <- LiveServerEvent{
		ToolCalls: []LiveToolCall{
			{ID: "c1", Name: "click", Args: map[string]any{"x": 100, "y": 100}},
			{ID: "c2", Name: "click", Args: map[string]any{"x": 200, "y": 200}},
			{ID: "c_done", Name: "done", Args: map[string]any{"summary": "done"}},
		},
	}

	select {
	case <-drv.chunkEnter:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for primary click to enter ExecuteChunk")
	}

	if orch.State() != StateActing {
		t.Fatalf("State() = %s, want acting", orch.State())
	}

	orch.HandleWatchEvent(FrameBundle{
		Width:  1280,
		Height: 800,
		Status: FrameDynamic,
		PNGs:   [][]byte{[]byte("concurrent-watch-during-act")},
	})

	sess.eventsCh <- LiveServerEvent{
		ToolCalls: []LiveToolCall{
			{ID: "c3", Name: "click", Args: map[string]any{"x": 300, "y": 300}},
		},
	}
	sess.waitFor(t, "fenced response for concurrent c3", func(s *fakeLiveSession) bool { return len(s.toolResps) == 1 })
	sess.mu.Lock()
	fencedC3 := sess.toolResps[0][0]
	watchVideosDuringAct := len(sess.videos)
	sess.mu.Unlock()

	if fencedC3.ID != "c3" || fencedC3.Response["skipped"] != "fenced_inspect_updated_frame" {
		t.Fatalf("expected c3 fenced, got %+v", fencedC3)
	}
	if watchVideosDuringAct != 0 {
		t.Fatalf("expected 0 SendRealtimeVideo during StateActing, got %d", watchVideosDuringAct)
	}

	close(blockAct)
	sess.waitFor(t, "primary + extra batch response", func(s *fakeLiveSession) bool { return len(s.toolResps) == 2 })

	sess.mu.Lock()
	batchResp := sess.toolResps[1]
	sess.mu.Unlock()
	if len(batchResp) != 3 ||
		batchResp[0].ID != "c1" || batchResp[0].Response["ok"] != true || batchResp[0].Response["executed_count"] != 2 ||
		batchResp[1].ID != "c2" || batchResp[1].Response["ok"] != true || batchResp[1].Response["speculative"] != true ||
		batchResp[2].ID != "c_done" || batchResp[2].Response["skipped"] != "fenced_inspect_updated_frame" {
		t.Fatalf("unexpected batch responses: %+v", batchResp)
	}
	if !orch.HasActiveTask() {
		t.Fatal("fenced c_done must not finish active task")
	}

	drv.mu.Lock()
	executedCount := len(drv.chunks)
	mergedActionCount := 0
	if executedCount > 0 {
		mergedActionCount = len(drv.chunks[0].Actions)
	}
	drv.executeHook = nil
	drv.mu.Unlock()
	if executedCount != 1 || mergedActionCount != 2 {
		t.Fatalf("expected 1 merged driver chunk with 2 actions, got chunks=%d actions=%d", executedCount, mergedActionCount)
	}

	sess.eventsCh <- LiveServerEvent{
		ToolCalls: []LiveToolCall{
			{ID: "w1", Name: "wait_screen", Args: map[string]any{"ms": 10}},
		},
	}
	sess.waitFor(t, "wait_screen response", func(s *fakeLiveSession) bool { return len(s.toolResps) == 3 })
	if orch.State() != StateWatching {
		t.Fatalf("State() after wait_screen = %s, want watching", orch.State())
	}

	time.Sleep(60 * time.Millisecond)

	orch.HandleWatchEvent(FrameBundle{Status: FrameNoChange, PNGs: [][]byte{[]byte("ignored-no-change")}})
	orch.HandleWatchEvent(FrameBundle{Status: FrameDynamic, PNGs: [][]byte{[]byte("live-watch-frame-1")}})
	orch.HandleWatchEvent(FrameBundle{Status: FrameDynamic, PNGs: [][]byte{[]byte("live-watch-frame-2-throttled")}})
	time.Sleep(60 * time.Millisecond)
	orch.HandleWatchEvent(FrameBundle{Status: FrameDynamic, PNGs: [][]byte{[]byte("live-watch-frame-1")}})
	orch.HandleWatchEvent(FrameBundle{Status: FrameDynamic, PNGs: [][]byte{[]byte("live-watch-frame-3")}})

	sess.mu.Lock()
	gotVideos := append([][]byte(nil), sess.videos...)
	sess.mu.Unlock()
	if len(gotVideos) != 2 || string(gotVideos[0]) != "live-watch-frame-1" || string(gotVideos[1]) != "live-watch-frame-3" {
		t.Fatalf("unexpected throttled/deduped watch videos: count=%d %q", len(gotVideos), gotVideos)
	}
}

func TestRealtimeVoiceFlowAndInterruption(t *testing.T) {
	dialer := &fakeLiveDialer{}
	drv := newFakeDriver()
	drv.captureJPEG = []byte("voice-initial-screen")
	cfg := DefaultLiveConfig()
	cfg.Mode = LiveModeVoice

	collector := newEventCollector()
	orch := NewOrchestrator(dialer, drv, cfg, collector.record)
	defer orch.Close()

	pcmIn := []byte{0x01, 0x02, 0x03, 0x04}
	if err := orch.PushAudioChunk(pcmIn); err != nil {
		t.Fatalf("PushAudioChunk: %v", err)
	}
	if orch.State() != StateWatching || !orch.LiveConnected() {
		t.Fatalf("expected watching & connected after PushAudioChunk, got state=%s connected=%v", orch.State(), orch.LiveConnected())
	}
	if err := orch.EndAudioTurn(); err != nil {
		t.Fatalf("EndAudioTurn: %v", err)
	}

	sess := dialer.latestSession()
	sess.mu.Lock()
	gotVideos := len(sess.videos)
	gotAudios := len(sess.audios)
	gotEnds := sess.audioEnds
	sess.mu.Unlock()
	if gotVideos != 1 || gotAudios != 1 || gotEnds != 1 {
		t.Fatalf("voice upstream mismatch: videos=%d audios=%d ends=%d", gotVideos, gotAudios, gotEnds)
	}

	pcmOut := []byte{0x10, 0x20, 0x30, 0x40, 0x50, 0x60}
	sess.eventsCh <- LiveServerEvent{
		InputTranscription:  "Open calculator for me",
		OutputTranscription: "Opening Calculator now.",
		AudioPCM24k:         pcmOut,
	}

	userEv := collector.waitForType(t, "voice_user")
	agentEv := collector.waitForType(t, "voice_agent")
	audioEv := collector.waitForType(t, "audio_out")

	if userEv.Message != "Open calculator for me" || userEv.TranscriptRole != "user" {
		t.Fatalf("unexpected voice_user event: %+v", userEv)
	}
	if !orch.HasActiveTask() || orch.ActiveTaskSummary() != "Open calculator for me" {
		t.Fatalf("expected voice input to set active task label, got %q", orch.ActiveTaskSummary())
	}
	if agentEv.Message != "Opening Calculator now." || agentEv.TranscriptRole != "agent" {
		t.Fatalf("unexpected voice_agent event: %+v", agentEv)
	}
	if audioEv.AudioPCM24kB64 != base64.StdEncoding.EncodeToString(pcmOut) || audioEv.AudioBytesOut != len(pcmOut) {
		t.Fatalf("unexpected audio_out event: %+v", audioEv)
	}

	sess.eventsCh <- LiveServerEvent{Interrupted: true}
	collector.waitForType(t, "audio_interrupted")
}

func TestHighRiskInterceptionApproveAndReject(t *testing.T) {
	dialer := &fakeLiveDialer{}
	drv := newFakeDriver()
	drv.elements[[2]int{640, 400}] = ElementInfo{
		Found:       true,
		Role:        "AXGroup",
		Title:       "Delete Repository",
		Description: "press enter and backspace to add and remove notes",
	}

	collector := newEventCollector()
	orch := NewOrchestrator(dialer, drv, DefaultLiveConfig(), collector.record)
	defer orch.Close()

	if err := orch.SubmitInstruction("Clean up test items"); err != nil {
		t.Fatalf("SubmitInstruction: %v", err)
	}
	sess := dialer.latestSession()

	// Unflagged clicks must NOT be heuristically intercepted by AX keywords.
	sess.eventsCh <- LiveServerEvent{
		ToolCalls: []LiveToolCall{{
			ID:   "no-flag-1",
			Name: "click",
			Args: map[string]any{"x": 500, "y": 500},
		}},
	}
	sess.waitFor(t, "unflagged click executed directly", func(s *fakeLiveSession) bool { return len(s.toolResps) == 1 })
	drv.mu.Lock()
	if len(drv.chunks) != 1 {
		drv.mu.Unlock()
		t.Fatalf("expected unflagged click to execute directly, got %d chunks", len(drv.chunks))
	}
	drv.mu.Unlock()

	// Model-flagged confirm_destructive=true intercepts for approval.
	sess.eventsCh <- LiveServerEvent{
		ToolCalls: []LiveToolCall{{
			ID:   "hr-1",
			Name: "click",
			Args: map[string]any{"x": 500, "y": 500, "confirm_destructive": true},
		}},
	}

	hrEv := collector.waitForType(t, "high_risk")
	if orch.State() != StateAwaitingApproval {
		t.Fatalf("State() = %s, want awaiting_approval", orch.State())
	}
	if !strings.Contains(hrEv.HighRiskAction, "click! 640 400") || !strings.Contains(hrEv.HighRiskReason, "confirm_destructive") {
		t.Fatalf("unexpected high_risk event: %+v", hrEv)
	}
	drv.mu.Lock()
	if len(drv.chunks) != 1 {
		t.Fatalf("expected no new executed chunk before approval, got %d", len(drv.chunks))
	}
	drv.captureJPEG = []byte("after-approved-delete")
	drv.mu.Unlock()

	orch.ApproveHighRisk()

	sess.waitFor(t, "approved tool response", func(s *fakeLiveSession) bool { return len(s.toolResps) == 2 })
	drv.mu.Lock()
	if len(drv.chunks) != 2 || !drv.chunks[1].Approved {
		t.Fatalf("expected 1 approved chunk, got %+v", drv.chunks)
	}
	drv.mu.Unlock()
	sess.mu.Lock()
	approvedResp := sess.toolResps[1][0]
	sess.mu.Unlock()
	if len(approvedResp.JPEGs) != 1 || string(approvedResp.JPEGs[0]) != "after-approved-delete" {
		t.Fatalf("approved response JPEGs = %q", approvedResp.JPEGs)
	}

	sess.eventsCh <- LiveServerEvent{
		ToolCalls: []LiveToolCall{{
			ID:   "hr-2",
			Name: "click",
			Args: map[string]any{"x": 500, "y": 500, "confirm_destructive": true},
		}},
	}
	collector.waitForCount(t, "high_risk", 2)
	if orch.State() != StateAwaitingApproval {
		t.Fatalf("State() = %s, want awaiting_approval on second click", orch.State())
	}

	orch.RejectHighRisk()

	sess.waitFor(t, "rejected tool response", func(s *fakeLiveSession) bool { return len(s.toolResps) == 3 })
	sess.mu.Lock()
	rejResp := sess.toolResps[2][0]
	sess.mu.Unlock()
	if rejResp.Response["rejected_by_user"] != true {
		t.Fatalf("expected rejected_by_user=true, got %+v", rejResp.Response)
	}
	drv.mu.Lock()
	totalChunks := len(drv.chunks)
	drv.mu.Unlock()
	if totalChunks != 2 {
		t.Fatalf("rejected action must not execute on driver; chunks=%d", totalChunks)
	}
}

func TestMidTaskSteerCancelsInFlightChunkAndAdvancesEpoch(t *testing.T) {
	dialer := &fakeLiveDialer{}
	drv := newFakeDriver()
	var sawCtxCancel atomic.Bool
	drv.executeHook = func(ctx context.Context, req ExecuteChunkRequest) (ChunkResult, error) {
		<-ctx.Done()
		sawCtxCancel.Store(true)
		return ChunkResult{}, ctx.Err()
	}

	collector := newEventCollector()
	orch := NewOrchestrator(dialer, drv, DefaultLiveConfig(), collector.record)
	defer orch.Close()

	if err := orch.SubmitInstruction("Fill long form"); err != nil {
		t.Fatalf("SubmitInstruction: %v", err)
	}
	sess := dialer.latestSession()

	sess.eventsCh <- LiveServerEvent{
		ToolCalls: []LiveToolCall{{
			ID:   "slow-1",
			Name: "click",
			Args: map[string]any{"x": 250, "y": 250},
		}},
	}

	var activeChunkID uint64
	select {
	case activeChunkID = <-drv.chunkEnter:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for slow chunk to start")
	}

	steered, err := orch.SubmitOrSteer("Switch to Settings tab instead")
	if err != nil {
		t.Fatalf("SubmitOrSteer: %v", err)
	}
	if !steered {
		t.Fatal("expected SubmitOrSteer to steer active task")
	}

	steerEv := collector.waitForType(t, "steered")
	if steerEv.Message != "Switch to Settings tab instead" || steerEv.FrameEpoch < 3 {
		t.Fatalf("unexpected steered event: %+v", steerEv)
	}

	deadline := time.Now().Add(2 * time.Second)
	for !sawCtxCancel.Load() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !sawCtxCancel.Load() {
		t.Fatal("expected in-flight ExecuteChunk context to be cancelled by Steer")
	}

	drv.mu.Lock()
	canceled := append([]uint64(nil), drv.canceledChunks...)
	drv.mu.Unlock()
	if len(canceled) != 1 || canceled[0] != activeChunkID {
		t.Fatalf("expected CancelChunk(%d), got %+v", activeChunkID, canceled)
	}

	sess.waitFor(t, "steer realtime text", func(s *fakeLiveSession) bool { return len(s.texts) == 1 })
	sess.mu.Lock()
	gotSteerText := sess.texts[0]
	gotToolResps := len(sess.toolResps)
	sess.mu.Unlock()
	if !strings.Contains(gotSteerText, "[USER STEER / BARGE-IN] Switch to Settings tab instead") {
		t.Fatalf("unexpected steer text: %q", gotSteerText)
	}
	if gotToolResps != 0 {
		t.Fatalf("cancelled in-flight tool must not send stale tool response; got %d", gotToolResps)
	}
}

func TestWarmStartBatchBrakePersistentLedgerPointAtOpenAppAndZoomRuler(t *testing.T) {
	dialer := &fakeLiveDialer{}
	drv := newFakeDriver()
	drv.captureJPEG = []byte("warm-desktop-0")
	drv.windows = []WindowSummary{
		{WindowID: 42, AppName: "Notepad", Title: "notes.txt - Notepad", OnVirtualDisplay: false},
	}

	cfg := DefaultLiveConfig()
	cfg.WatchFPS = 50.0
	collector := newEventCollector()
	orch := NewOrchestrator(dialer, drv, cfg, collector.record)
	orch.openSettleDelay = 0
	defer orch.Close()

	orch.WarmStart()

	deadline := time.Now().Add(2 * time.Second)
	for (orch.State() != StateWatching || !orch.LiveConnected()) && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if orch.State() != StateWatching || !orch.LiveConnected() {
		t.Fatalf("WarmStart failed to enter StateWatching: state=%s connected=%v", orch.State(), orch.LiveConnected())
	}

	sess := dialer.latestSession()
	sess.waitFor(t, "initial warm video frame", func(s *fakeLiveSession) bool { return len(s.videos) >= 1 })

	time.Sleep(25 * time.Millisecond)
	orch.HandleWatchEvent(FrameBundle{
		Width:  1280,
		Height: 800,
		Status: FrameDynamic,
		PNGs:   [][]byte{[]byte("warm-desktop-prefill-1")},
	})
	sess.waitFor(t, "prefill watch video frame", func(s *fakeLiveSession) bool { return len(s.videos) >= 2 })

	drv.mu.Lock()
	drv.captureJPEG = []byte("submit-fresh-causal-frame")
	drv.axSnap = AXSnapshot{Items: []AXItem{{Key: "btn", Line: `button "Run" (320,400)`}}}
	drv.mu.Unlock()

	if err := orch.SubmitInstruction("Audit rows, highlight export, open notepad, and inspect handle"); err != nil {
		t.Fatalf("SubmitInstruction on warm session: %v", err)
	}
	if dialer.count() != 1 {
		t.Fatalf("expected WarmStart session reuse (1 connect), got %d connects", dialer.count())
	}
	sess.waitFor(t, "SendInitialTurn on warm session", func(s *fakeLiveSession) bool { return len(s.initialTurns) == 1 })
	sess.mu.Lock()
	warmInit := sess.initialTurns[0]
	sess.mu.Unlock()
	if string(warmInit.JPEG) != "submit-fresh-causal-frame" || !strings.Contains(warmInit.Text, `(250,500)`) {
		t.Fatalf("SubmitInstruction on warm session missed fresh JPEG or normalized AX: jpeg=%q text=%q", string(warmInit.JPEG), warmInit.Text)
	}

	drv.mu.Lock()
	drv.executeHook = func(_ context.Context, req ExecuteChunkRequest) (ChunkResult, error) {
		return ChunkResult{
			ChunkID:       req.ChunkID,
			ExecutedCount: 2,
			AbortedReason: "diff_threshold_exceeded",
			LayerUsed:     "CG",
			Frame: FrameBundle{
				Width:  1280,
				Height: 800,
				Status: FrameDynamic,
				PNGs:   [][]byte{[]byte("modal-appeared-mid-batch")},
			},
		}, nil
	}
	drv.mu.Unlock()

	sess.eventsCh <- LiveServerEvent{
		ToolCalls: []LiveToolCall{{
			ID:   "b-1",
			Name: "batch",
			Args: map[string]any{
				"think":  "fill fields rapidly on same screen",
				"ledger": "rows=1..10; flagged=ID-402",
				"steps": []any{
					map[string]any{"action": "click", "x": 250, "y": 500},
					map[string]any{"action": "type_text", "text": "402"},
					map[string]any{"action": "click", "x": 750, "y": 500},
				},
			},
		}},
	}

	sess.waitFor(t, "batch tool response", func(s *fakeLiveSession) bool { return len(s.toolResps) == 1 })
	drv.mu.Lock()
	batchReq := drv.chunks[0]
	drv.executeHook = nil
	drv.mu.Unlock()

	if batchReq.AbortDiffThreshold != DefaultBatchAbortDiffThreshold || len(batchReq.Actions) != 3 {
		t.Fatalf("unexpected batch ExecuteChunkRequest: %+v", batchReq)
	}
	if batchReq.Actions[0].X != 320 || batchReq.Actions[0].Y != 400 || batchReq.Actions[2].X != 960 || batchReq.Actions[2].Y != 400 {
		t.Fatalf("batch coordinate normalization mismatch: %+v", batchReq.Actions)
	}

	sess.mu.Lock()
	batchResp := sess.toolResps[0][0].Response
	sess.mu.Unlock()
	if batchResp["executed_count"] != 2 || batchResp["aborted_reason"] != "diff_threshold_exceeded" {
		t.Fatalf("batch brake metadata missing: %+v", batchResp)
	}
	if _, hasLedger := batchResp["ledger"]; hasLedger {
		t.Fatalf("legacy ledger must not exist in stream-native batch response: %+v", batchResp)
	}

	sess.eventsCh <- LiveServerEvent{
		ToolCalls: []LiveToolCall{{
			ID:   "p-1",
			Name: "point_at",
			Args: map[string]any{
				"x":     250,
				"y":     750,
				"label": "Export CSV button",
			},
		}},
	}

	ptEv := collector.waitForType(t, "point_at")
	if !ptEv.HasCursor || ptEv.CursorX != 320 || ptEv.CursorY != 600 || ptEv.Message != "Export CSV button" {
		t.Fatalf("unexpected point_at event: %+v", ptEv)
	}
	sess.waitFor(t, "point_at response", func(s *fakeLiveSession) bool { return len(s.toolResps) == 2 })
	sess.mu.Lock()
	ptResp := sess.toolResps[1][0]
	sess.mu.Unlock()
	if len(ptResp.JPEGs) != 0 {
		t.Fatalf("point_at must not re-upload duplicate screen JPEG, got %d frames", len(ptResp.JPEGs))
	}

	sess.eventsCh <- LiveServerEvent{
		ToolCalls: []LiveToolCall{{
			ID:   "o-1",
			Name: "open_app",
			Args: map[string]any{"target": "记事本"},
		}},
	}
	sess.waitFor(t, "open_app response", func(s *fakeLiveSession) bool { return len(s.toolResps) == 3 })
	drv.mu.Lock()
	moved := append([]uint32(nil), drv.movedWindows...)
	drv.mu.Unlock()
	if len(moved) != 1 || moved[0] != 42 {
		t.Fatalf("expected CJK alias '记事本' to move Notepad window 42, moved=%+v", moved)
	}

	solidImg := image.NewRGBA(image.Rect(0, 0, 320, 200))
	bg := color.RGBA{R: 30, G: 30, B: 30, A: 255}
	for y := 0; y < 200; y++ {
		for x := 0; x < 320; x++ {
			solidImg.SetRGBA(x, y, bg)
		}
	}
	var rawZoomBuf bytes.Buffer
	if err := jpeg.Encode(&rawZoomBuf, solidImg, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatalf("encode test zoom jpeg: %v", err)
	}
	drv.mu.Lock()
	drv.captureJPEG = rawZoomBuf.Bytes()
	drv.mu.Unlock()

	sess.eventsCh <- LiveServerEvent{
		ToolCalls: []LiveToolCall{{
			ID:   "z-1",
			Name: "zoom",
			Args: map[string]any{"x1": 200, "y1": 250, "x2": 600, "y2": 750},
		}},
	}

	collector.waitForType(t, "zoom")
	sess.waitFor(t, "zoom tool response", func(s *fakeLiveSession) bool { return len(s.toolResps) == 4 })

	drv.mu.Lock()
	gotBox := drv.zoomCaptureBox
	drv.mu.Unlock()
	if gotBox == nil || *gotBox != (NormBox{X1: 256, Y1: 200, X2: 768, Y2: 600}) {
		t.Fatalf("zoom pixel NormBox = %+v, want {256 200 768 600}", gotBox)
	}

	sess.mu.Lock()
	zoomToolResp := sess.toolResps[3][0]
	sess.mu.Unlock()
	if len(zoomToolResp.JPEGs) != 1 {
		t.Fatalf("expected 1 stamped zoom JPEG, got %d", len(zoomToolResp.JPEGs))
	}

	decodedZoom, err := jpeg.Decode(bytes.NewReader(zoomToolResp.JPEGs[0]))
	if err != nil {
		t.Fatalf("stamped zoom JPEG failed to decode: %v", err)
	}
	if decodedZoom.Bounds().Dx() != 320 || decodedZoom.Bounds().Dy() != 200 {
		t.Fatalf("stamped zoom dimensions = %v, want 320x200", decodedZoom.Bounds())
	}

	stampedPixels := 0
	for y := 0; y < 200; y++ {
		for x := 0; x < 320; x++ {
			r, g, b, _ := decodedZoom.At(x, y).RGBA()
			r8, g8, b8 := int(r>>8), int(g>>8), int(b>>8)
			if r8 > 90 || g8 > 90 || b8 > 90 {
				stampedPixels++
			}
		}
	}
	if stampedPixels < 400 {
		t.Fatalf("expected border, grid ticks, and [0, 1000] digit stamps on zoom image, found only %d bright pixels", stampedPixels)
	}
}

func TestLifecycleAskUserHumanTakeoverOpenLaunchAndSilentAudioMetrics(t *testing.T) {
	dialer := &fakeLiveDialer{}
	drv := newFakeDriver()
	collector := newEventCollector()

	orch := NewOrchestrator(dialer, drv, DefaultLiveConfig(), collector.record)
	orch.openSettleDelay = 0
	defer orch.Close()

	if orch.LiveMode() != LiveModeSilent || orch.Model() != DefaultLiveModel {
		t.Fatalf("unexpected defaults: mode=%s model=%s", orch.LiveMode(), orch.Model())
	}
	orch.SetModel("gemini-3.8-live")
	if orch.Model() != "models/gemini-3.8-live" {
		t.Fatalf("Model() = %q, want models/gemini-3.8-live", orch.Model())
	}

	steered, err := orch.SubmitOrSteer("Launch Notepad and ask before closing")
	if err != nil || steered {
		t.Fatalf("initial SubmitOrSteer: steered=%v err=%v", steered, err)
	}
	sess := dialer.latestSession()

	sess.eventsCh <- LiveServerEvent{
		AudioPCM24k: []byte{1, 2, 3, 4, 5, 6, 7, 8},
		ToolCalls: []LiveToolCall{{
			ID:   "launch-1",
			Name: "open_app",
			Args: map[string]any{"target": "记事本"},
		}},
	}
	sess.waitFor(t, "open_app launch response", func(s *fakeLiveSession) bool { return len(s.toolResps) == 1 })

	drv.mu.Lock()
	launched := append([]string(nil), drv.launchedApps...)
	moved := append([]uint32(nil), drv.movedWindows...)
	drv.mu.Unlock()
	if len(launched) != 1 || len(moved) != 1 || moved[0] != 901 {
		t.Fatalf("expected LaunchApp + MoveWindowToVirtual(901), launched=%v moved=%v", launched, moved)
	}

	chunkEvs := collector.waitForCount(t, "chunk_done", 1)
	if chunkEvs[0].AudioBytesOut != 8 {
		t.Fatalf("expected AudioBytesOut=8 tracked in silent mode chunk_done, got %d", chunkEvs[0].AudioBytesOut)
	}
	collector.mu.Lock()
	for _, ev := range collector.events {
		if ev.Type == "audio_out" {
			collector.mu.Unlock()
			t.Fatal("LiveModeSilent must not emit audio_out playback events")
		}
	}
	collector.mu.Unlock()

	sess.eventsCh <- LiveServerEvent{
		ToolCalls: []LiveToolCall{{
			ID:   "ask-1",
			Name: "ask_user",
			Args: map[string]any{"question": "Which file name should I save?"},
		}},
	}
	askEv := collector.waitForType(t, "ask")
	if askEv.TranscriptRole != "agent" || askEv.Message != "Which file name should I save?" {
		t.Fatalf("unexpected ask event: %+v", askEv)
	}
	if orch.State() != StatePaused {
		t.Fatalf("State() after ask_user = %s, want paused", orch.State())
	}

	sess.mu.Lock()
	textsBeforeHuman := len(sess.texts)
	videosBeforeHuman := len(sess.videos)
	sess.mu.Unlock()

	orch.TakeHumanControl()
	if orch.State() != StateHumanActive {
		t.Fatalf("State() after TakeHumanControl = %s, want human_active", orch.State())
	}
	orch.ResumeFromHuman()
	if orch.State() != StateWatching {
		t.Fatalf("State() after ResumeFromHuman = %s, want watching", orch.State())
	}
	if orch.HasActiveTask() {
		t.Fatalf("HasActiveTask() after ResumeFromHuman = true, want false")
	}
	sess.mu.Lock()
	textsAfterHuman := len(sess.texts)
	videosAfterHuman := len(sess.videos)
	sess.mu.Unlock()
	if textsAfterHuman != textsBeforeHuman || videosAfterHuman != videosBeforeHuman {
		t.Fatalf("human control must not send realtime text/video to live session: texts %d->%d videos %d->%d",
			textsBeforeHuman, textsAfterHuman, videosBeforeHuman, videosAfterHuman)
	}

	if _, err := orch.SubmitOrSteer("Continue saving the file"); err != nil {
		t.Fatalf("SubmitOrSteer after ResumeFromHuman: %v", err)
	}

	orch.HandleHumanInterrupt("mouse_down")
	collector.waitForType(t, "human_interrupt")
	if orch.State() != StateHumanActive {
		t.Fatalf("State() after HandleHumanInterrupt = %s, want human_active", orch.State())
	}

	orch.StopTask()
	collector.waitForType(t, "stopped")
	if orch.State() != StateIdle || orch.HasActiveTask() {
		t.Fatalf("State() after StopTask = %s hasTask=%v", orch.State(), orch.HasActiveTask())
	}

	orch.SetLiveMode(LiveModeVoice)
	if orch.LiveMode() != LiveModeVoice {
		t.Fatalf("LiveMode() = %s, want voice", orch.LiveMode())
	}
	if err := orch.StartVoiceStream(); err != nil {
		t.Fatalf("StartVoiceStream: %v", err)
	}
	if orch.State() != StateWatching {
		t.Fatalf("State() after StartVoiceStream = %s, want watching", orch.State())
	}

	orch.RecordHumanInput()
	orch.ClearSession()
	collector.waitForType(t, "session_cleared")
	if orch.LiveConnected() || orch.State() != StateIdle {
		t.Fatalf("after ClearSession: connected=%v state=%s", orch.LiveConnected(), orch.State())
	}
}

func TestSessionEOFAutoRecoversMidTask(t *testing.T) {
	dialer := &fakeLiveDialer{}
	drv := newFakeDriver()
	collector := newEventCollector()

	orch := NewOrchestrator(dialer, drv, LiveConfig{
		Model: DefaultLiveModel,
		Mode:  LiveModeSilent,
	}, collector.record)
	defer orch.Close()

	if err := orch.SubmitInstruction("Audit matrix and certify"); err != nil {
		t.Fatalf("SubmitInstruction: %v", err)
	}
	sess1 := dialer.latestSession()
	sess1.eventsCh <- LiveServerEvent{
		ToolCalls: []LiveToolCall{{
			ID:   "c-1",
			Name: "scroll",
			Args: map[string]any{
				"think":  "scan top rows",
				"ledger": "eu-west: ACCT-108",
				"x":      500,
				"y":      500,
				"dx":     600,
			},
		}},
	}
	sess1.waitFor(t, "scroll tool response", func(s *fakeLiveSession) bool { return len(s.toolResps) == 1 })

	sess1.eventsCh <- LiveServerEvent{Err: io.EOF}

	deadline := time.Now().Add(3 * time.Second)
	for dialer.count() < 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if dialer.count() != 2 {
		t.Fatalf("expected auto-reconnect dial count = 2, got %d", dialer.count())
	}
	sess2 := dialer.latestSession()
	sess2.waitFor(t, "resumed initial turn", func(s *fakeLiveSession) bool { return len(s.initialTurns) == 1 })

	sess2.mu.Lock()
	resumeText := sess2.initialTurns[0].Text
	sess2.mu.Unlock()
	if !strings.Contains(resumeText, "Audit matrix and certify") {
		t.Fatalf("resumed turn missing task: %s", resumeText)
	}

	sess2.eventsCh <- LiveServerEvent{
		ToolCalls: []LiveToolCall{{
			ID:   "c-2",
			Name: "done",
			Args: map[string]any{
				"think":   "verified",
				"summary": "Audit certified after transparent reconnect",
			},
		}},
	}
	doneEv := collector.waitForType(t, "done")
	if doneEv.Message != "Audit certified after transparent reconnect" {
		t.Fatalf("unexpected done message: %q", doneEv.Message)
	}
	collector.mu.Lock()
	for _, ev := range collector.events {
		if ev.Type == "error" {
			collector.mu.Unlock()
			t.Fatalf("expected zero error events during transparent EOF recovery, got %+v", ev)
		}
	}
	collector.mu.Unlock()
}

func TestStreamNativeNoChangeDedupAndMultiFrameTemporalDelivery(t *testing.T) {
	dialer := &fakeLiveDialer{}
	drv := newFakeDriver()
	collector := newEventCollector()

	orch := NewOrchestrator(dialer, drv, DefaultLiveConfig(), collector.record)
	defer orch.Close()

	if err := orch.SubmitInstruction("Click canvas and watch dynamic animation"); err != nil {
		t.Fatalf("SubmitInstruction: %v", err)
	}
	sess := dialer.latestSession()

	drv.mu.Lock()
	drv.executeHook = func(_ context.Context, req ExecuteChunkRequest) (ChunkResult, error) {
		return ChunkResult{
			ChunkID:       req.ChunkID,
			ExecutedCount: 1,
			Frame: FrameBundle{
				Width:  1280,
				Height: 800,
				Status: FrameNoChange,
				PNGs:   [][]byte{[]byte("duplicate-unchanged-frame")},
			},
		}, nil
	}
	drv.mu.Unlock()

	sess.eventsCh <- LiveServerEvent{
		ToolCalls: []LiveToolCall{{
			ID:   "nc-1",
			Name: "click",
			Args: map[string]any{"x": 100, "y": 100},
		}},
	}
	sess.waitFor(t, "NO_CHANGE response", func(s *fakeLiveSession) bool { return len(s.toolResps) == 1 })

	sess.mu.Lock()
	ncResp := sess.toolResps[0][0]
	sess.mu.Unlock()
	if len(ncResp.JPEGs) != 1 {
		t.Fatalf("NO_CHANGE must still attach causal frame for attention-head grounding, got %d", len(ncResp.JPEGs))
	}
	if _, hasAX := ncResp.Response["ax_snapshot"]; hasAX {
		t.Fatalf("NO_CHANGE must omit ax_snapshot, got %+v", ncResp.Response)
	}
	if _, hasHint := ncResp.Response["hint"]; hasHint {
		t.Fatalf("NO_CHANGE must report raw physical status without heuristic prose hints, got %+v", ncResp.Response)
	}

	drv.mu.Lock()
	drv.executeHook = func(_ context.Context, req ExecuteChunkRequest) (ChunkResult, error) {
		return ChunkResult{
			ChunkID:       req.ChunkID,
			ExecutedCount: 1,
			Frame: FrameBundle{
				Width:  1280,
				Height: 800,
				Status: FrameDynamic,
				PNGs:   [][]byte{[]byte("dynamic-t400-frame"), []byte("dynamic-latest-frame")},
			},
		}, nil
	}
	drv.mu.Unlock()

	sess.eventsCh <- LiveServerEvent{
		ToolCalls: []LiveToolCall{{
			ID:   "dyn-2",
			Name: "click",
			Args: map[string]any{"x": 500, "y": 500},
		}},
	}
	sess.waitFor(t, "DYNAMIC multi-frame response", func(s *fakeLiveSession) bool { return len(s.toolResps) == 2 })

	sess.mu.Lock()
	dynResp := sess.toolResps[1][0]
	sess.mu.Unlock()
	if len(dynResp.JPEGs) != 2 || string(dynResp.JPEGs[0]) != "dynamic-t400-frame" || string(dynResp.JPEGs[1]) != "dynamic-latest-frame" {
		t.Fatalf("DYNAMIC must deliver both temporal keyframes, got %q", dynResp.JPEGs)
	}
}

func TestAudioInterruptedDoesNotCancelActiveToolChunk(t *testing.T) {
	dialer := &fakeLiveDialer{}
	drv := newFakeDriver()
	blockAct := make(chan struct{})
	ctxErrCh := make(chan error, 1)
	drv.executeHook = func(ctx context.Context, req ExecuteChunkRequest) (ChunkResult, error) {
		select {
		case <-blockAct:
		case <-ctx.Done():
		}
		ctxErrCh <- ctx.Err()
		if ctx.Err() != nil {
			return ChunkResult{}, ctx.Err()
		}
		return ChunkResult{
			ChunkID:       req.ChunkID,
			ExecutedCount: len(req.Actions),
			LayerUsed:     "CG",
			Frame: FrameBundle{
				Width:  1280,
				Height: 800,
				Status: FrameStatic,
				PNGs:   [][]byte{[]byte("post-interrupt-click")},
			},
		}, nil
	}

	cfg := DefaultLiveConfig()
	cfg.Mode = LiveModeVoice
	collector := newEventCollector()
	orch := NewOrchestrator(dialer, drv, cfg, collector.record)
	defer orch.Close()

	if err := orch.SubmitInstruction("Click target button"); err != nil {
		t.Fatalf("SubmitInstruction: %v", err)
	}
	sess := dialer.latestSession()
	sess.waitFor(t, "initial turn", func(s *fakeLiveSession) bool { return len(s.initialTurns) == 1 })

	sess.eventsCh <- LiveServerEvent{
		ToolCalls: []LiveToolCall{{
			ID:   "int-1",
			Name: "click",
			Args: map[string]any{"x": 250, "y": 250},
		}},
	}

	select {
	case <-drv.chunkEnter:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for ExecuteChunk to start")
	}

	if orch.State() != StateActing {
		t.Fatalf("State() = %s, want acting", orch.State())
	}

	sess.eventsCh <- LiveServerEvent{Interrupted: true}
	collector.waitForType(t, "audio_interrupted")

	close(blockAct)

	var gotCtxErr error
	select {
	case gotCtxErr = <-ctxErrCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for ExecuteChunk to exit")
	}

	drv.mu.Lock()
	canceled := append([]uint64(nil), drv.canceledChunks...)
	drv.mu.Unlock()
	if len(canceled) != 0 {
		t.Errorf("expected no canceled chunks on audio_interrupted, got %v", canceled)
	}
	if gotCtxErr != nil {
		t.Fatalf("expected active ExecuteChunk ctx.Err() == nil on audio_interrupted, got %v", gotCtxErr)
	}

	sess.waitFor(t, "tool response after audio_interrupted", func(s *fakeLiveSession) bool { return len(s.toolResps) == 1 })
	sess.mu.Lock()
	resp := sess.toolResps[0][0]
	sess.mu.Unlock()
	if resp.ID != "int-1" || resp.Response["ok"] != true {
		t.Fatalf("unexpected tool response after audio_interrupted: %+v", resp)
	}
	if len(resp.JPEGs) != 1 || string(resp.JPEGs[0]) != "post-interrupt-click" {
		t.Fatalf("unexpected tool response JPEGs: %q", resp.JPEGs)
	}
}

func TestPinnedGoalDoneDoubtGateAndVoiceContinuationNudge(t *testing.T) {
	dialer := &fakeLiveDialer{}
	drv := newFakeDriver()
	cfg := DefaultLiveConfig()
	cfg.Mode = LiveModeVoice
	collector := newEventCollector()

	orch := NewOrchestrator(dialer, drv, cfg, collector.record)
	defer orch.Close()

	if err := orch.SubmitInstruction("Solve the daily chess puzzle"); err != nil {
		t.Fatalf("SubmitInstruction: %v", err)
	}
	sess := dialer.latestSession()
	sess.waitFor(t, "initial turn", func(s *fakeLiveSession) bool { return len(s.initialTurns) == 1 })

	sess.eventsCh <- LiveServerEvent{InputTranscription: "Do not view the solution"}
	collector.waitForType(t, "voice_user")

	sess.eventsCh <- LiveServerEvent{TurnComplete: true}
	sess.waitFor(t, "voice continuation nudge SendInitialTurn", func(s *fakeLiveSession) bool { return len(s.initialTurns) == 2 })

	sess.mu.Lock()
	nudgeText := sess.initialTurns[1].Text
	sess.mu.Unlock()
	if !strings.Contains(nudgeText, "Solve the daily chess puzzle") || !strings.Contains(nudgeText, "Do not view the solution") {
		t.Fatalf("continuation nudge missing goal or constraint: %q", nudgeText)
	}

	sess.eventsCh <- LiveServerEvent{TurnComplete: true}
	sess.eventsCh <- LiveServerEvent{PromptTokens: 1}
	collector.waitForType(t, "usage")

	sess.mu.Lock()
	nudgeCount := len(sess.initialTurns)
	sess.mu.Unlock()
	if nudgeCount != 2 {
		t.Fatalf("second empty TurnComplete triggered extra SendInitialTurn: got %d, want 2", nudgeCount)
	}

	drv.mu.Lock()
	drv.executeHook = func(_ context.Context, req ExecuteChunkRequest) (ChunkResult, error) {
		return ChunkResult{
			ChunkID:       req.ChunkID,
			ExecutedCount: len(req.Actions),
			LayerUsed:     "CG",
			Frame: FrameBundle{
				Width:  1280,
				Height: 800,
				Status: FrameNoChange,
				PNGs:   [][]byte{[]byte("chess-no-change-jpeg")},
			},
		}, nil
	}
	drv.mu.Unlock()

	sess.eventsCh <- LiveServerEvent{
		ToolCalls: []LiveToolCall{{
			ID:   "chess-click-1",
			Name: "click",
			Args: map[string]any{"x": 400, "y": 400},
		}},
	}
	sess.waitFor(t, "NO_CHANGE click response", func(s *fakeLiveSession) bool { return len(s.toolResps) == 1 })

	sess.mu.Lock()
	clickResp := sess.toolResps[0][0].Response
	sess.mu.Unlock()
	pinnedGoal, _ := clickResp["pinned_goal"].(string)
	if !strings.Contains(pinnedGoal, "Solve the daily chess puzzle") || !strings.Contains(pinnedGoal, "Do not view the solution") {
		t.Fatalf("NO_CHANGE tool response missing pinned_goal with goal and constraint: %+v", clickResp)
	}

	drv.mu.Lock()
	drv.captureJPEG = []byte("done-doubt-fresh-jpeg")
	drv.mu.Unlock()

	sess.eventsCh <- LiveServerEvent{
		ToolCalls: []LiveToolCall{{
			ID:   "chess-done-1",
			Name: "done",
			Args: map[string]any{"summary": "Solved daily puzzle"},
		}},
	}
	sess.waitFor(t, "held done response", func(s *fakeLiveSession) bool { return len(s.toolResps) == 2 })

	sess.mu.Lock()
	holdResp := sess.toolResps[1][0]
	sess.mu.Unlock()
	if holdResp.Response["hold_done"] != true {
		t.Fatalf("expected hold_done=true right after NO_CHANGE, got %+v", holdResp.Response)
	}
	if len(holdResp.JPEGs) != 1 || string(holdResp.JPEGs[0]) != "done-doubt-fresh-jpeg" {
		t.Fatalf("expected 1 fresh JPEG on held done, got %q", holdResp.JPEGs)
	}
	if !orch.HasActiveTask() || orch.State() != StateThinking {
		t.Fatalf("held done must keep task active in StateThinking, got hasTask=%v state=%s", orch.HasActiveTask(), orch.State())
	}

	sess.eventsCh <- LiveServerEvent{
		ToolCalls: []LiveToolCall{{
			ID:   "chess-done-2",
			Name: "done",
			Args: map[string]any{"summary": "Confirmed puzzle solved"},
		}},
	}
	doneEv := collector.waitForType(t, "done")
	if doneEv.Message != "Confirmed puzzle solved" {
		t.Fatalf("done message = %q, want %q", doneEv.Message, "Confirmed puzzle solved")
	}
	if orch.HasActiveTask() {
		t.Fatalf("expected HasActiveTask() == false after second done")
	}
}

func TestSpeculativeMultiToolBatchingAndPartialAbort(t *testing.T) {
	t.Run("MergedSpeculativeClicksAndFencedDone", func(t *testing.T) {
		dialer := &fakeLiveDialer{}
		drv := newFakeDriver()
		collector := newEventCollector()
		orch := NewOrchestrator(dialer, drv, DefaultLiveConfig(), collector.record)
		defer orch.Close()

		if err := orch.SubmitInstruction("Click two controls then finish"); err != nil {
			t.Fatalf("SubmitInstruction: %v", err)
		}
		sess := dialer.latestSession()
		sess.waitFor(t, "initial turn", func(s *fakeLiveSession) bool { return len(s.initialTurns) == 1 })

		sess.eventsCh <- LiveServerEvent{
			ToolCalls: []LiveToolCall{
				{ID: "c1", Name: "click", Args: map[string]any{"x": 100, "y": 100}},
				{ID: "c2", Name: "click", Args: map[string]any{"x": 200, "y": 200}},
				{ID: "c_done", Name: "done", Args: map[string]any{"summary": "Completed"}},
			},
		}
		sess.waitFor(t, "speculative batch responses", func(s *fakeLiveSession) bool { return len(s.toolResps) == 1 })

		drv.mu.Lock()
		chunks := append([]ExecuteChunkRequest(nil), drv.chunks...)
		drv.mu.Unlock()
		if len(chunks) != 1 || len(chunks[0].Actions) != 2 {
			t.Fatalf("expected 1 merged chunk with 2 actions, got %+v", chunks)
		}
		if chunks[0].AbortDiffThreshold != DefaultBatchAbortDiffThreshold {
			t.Fatalf("AbortDiffThreshold = %v, want %v", chunks[0].AbortDiffThreshold, DefaultBatchAbortDiffThreshold)
		}

		sess.mu.Lock()
		resps := append([]LiveToolResponse(nil), sess.toolResps[0]...)
		sess.mu.Unlock()
		if len(resps) != 3 {
			t.Fatalf("expected 3 tool responses, got %d: %+v", len(resps), resps)
		}
		if resps[0].ID != "c1" || resps[0].Response["ok"] != true || resps[0].Response["executed_count"] != 2 {
			t.Fatalf("c1 response = %+v, want ok=true executed_count=2", resps[0])
		}
		if resps[1].ID != "c2" || resps[1].Response["ok"] != true || resps[1].Response["speculative"] != true {
			t.Fatalf("c2 response = %+v, want ok=true speculative=true", resps[1])
		}
		if resps[2].ID != "c_done" || resps[2].Response["skipped"] != "fenced_inspect_updated_frame" {
			t.Fatalf("c_done response = %+v, want skipped=fenced_inspect_updated_frame", resps[2])
		}
		if !orch.HasActiveTask() {
			t.Fatal("fenced done must not finish active task")
		}
	})

	t.Run("PartialAbortMarksUnexecutedToolsSkipped", func(t *testing.T) {
		dialer := &fakeLiveDialer{}
		drv := newFakeDriver()
		drv.executeHook = func(_ context.Context, req ExecuteChunkRequest) (ChunkResult, error) {
			return ChunkResult{
				ChunkID:       req.ChunkID,
				ExecutedCount: 1,
				AbortedReason: "diff_threshold_exceeded",
				LayerUsed:     "CG",
				Frame: FrameBundle{
					Width:  1280,
					Height: 800,
					Status: FrameDynamic,
					PNGs:   [][]byte{[]byte("aborted-mid-speculative-batch")},
				},
			}, nil
		}
		collector := newEventCollector()
		orch := NewOrchestrator(dialer, drv, DefaultLiveConfig(), collector.record)
		defer orch.Close()

		if err := orch.SubmitInstruction("Click three controls"); err != nil {
			t.Fatalf("SubmitInstruction: %v", err)
		}
		sess := dialer.latestSession()
		sess.waitFor(t, "initial turn", func(s *fakeLiveSession) bool { return len(s.initialTurns) == 1 })

		sess.eventsCh <- LiveServerEvent{
			ToolCalls: []LiveToolCall{
				{ID: "s1", Name: "click", Args: map[string]any{"x": 150, "y": 150}},
				{ID: "s2", Name: "click", Args: map[string]any{"x": 250, "y": 250}},
				{ID: "s3", Name: "click", Args: map[string]any{"x": 350, "y": 350}},
			},
		}
		sess.waitFor(t, "partial abort batch responses", func(s *fakeLiveSession) bool { return len(s.toolResps) == 1 })

		drv.mu.Lock()
		chunks := append([]ExecuteChunkRequest(nil), drv.chunks...)
		drv.mu.Unlock()
		if len(chunks) != 1 || len(chunks[0].Actions) != 3 || chunks[0].AbortDiffThreshold != DefaultBatchAbortDiffThreshold {
			t.Errorf("expected 1 merged chunk of 3 actions with AbortDiffThreshold=%v, got %+v", DefaultBatchAbortDiffThreshold, chunks)
		}

		sess.mu.Lock()
		resps := append([]LiveToolResponse(nil), sess.toolResps[0]...)
		sess.mu.Unlock()
		if len(resps) != 3 {
			t.Fatalf("expected 3 tool responses, got %d: %+v", len(resps), resps)
		}
		if resps[0].ID != "s1" || resps[0].Response["executed_count"] != 1 || resps[0].Response["aborted_reason"] != "diff_threshold_exceeded" {
			t.Fatalf("s1 response = %+v, want executed_count=1 aborted_reason=diff_threshold_exceeded", resps[0])
		}
		if resps[1].ID != "s2" || resps[1].Response["skipped"] != "diff_threshold_exceeded" {
			t.Fatalf("s2 response = %+v, want skipped=diff_threshold_exceeded", resps[1])
		}
		if resps[2].ID != "s3" || resps[2].Response["skipped"] != "diff_threshold_exceeded" {
			t.Fatalf("s3 response = %+v, want skipped=diff_threshold_exceeded", resps[2])
		}
	})
}

func TestCheckedClickHitSkipsAXSnapshotFetch(t *testing.T) {
	dialer := &fakeLiveDialer{}
	drv := newFakeDriver()
	drv.elements[[2]int{320, 400}] = ElementInfo{
		Found: true,
		Role:  "Button",
		Title: "Submit",
	}
	drv.executeHook = func(_ context.Context, req ExecuteChunkRequest) (ChunkResult, error) {
		return ChunkResult{
			ChunkID:       req.ChunkID,
			ExecutedCount: len(req.Actions),
			LayerUsed:     "CG",
			Frame: FrameBundle{
				Width:  1280,
				Height: 800,
				Status: FrameNoChange,
				PNGs:   [][]byte{[]byte("submit-no-change-jpeg")},
			},
		}, nil
	}
	collector := newEventCollector()
	orch := NewOrchestrator(dialer, drv, DefaultLiveConfig(), collector.record)
	defer orch.Close()

	if err := orch.SubmitInstruction("Click Submit"); err != nil {
		t.Fatalf("SubmitInstruction: %v", err)
	}
	sess := dialer.latestSession()
	sess.waitFor(t, "initial turn", func(s *fakeLiveSession) bool { return len(s.initialTurns) == 1 })

	drv.mu.Lock()
	drv.axSnapshotCalls = 0
	drv.mu.Unlock()

	sess.eventsCh <- LiveServerEvent{
		ToolCalls: []LiveToolCall{{
			ID:   "hit-1",
			Name: "click",
			Args: map[string]any{"x": 250, "y": 500, "target": "Submit"},
		}},
	}
	sess.waitFor(t, "checked click hit response", func(s *fakeLiveSession) bool { return len(s.toolResps) == 1 })

	drv.mu.Lock()
	axCalls := drv.axSnapshotCalls
	chunks := append([]ExecuteChunkRequest(nil), drv.chunks...)
	drv.mu.Unlock()

	if len(chunks) != 1 || len(chunks[0].Actions) != 1 || chunks[0].Actions[0].X != 320 || chunks[0].Actions[0].Y != 400 {
		t.Fatalf("expected 1 click at (320,400), got %+v", chunks)
	}
	if axCalls != 0 {
		t.Fatalf("CaptureAXSnapshot calls during ClickCheckHit = %d, want 0", axCalls)
	}
}

func TestStandbyWaitScreenAndDoneAreIgnoredWithoutActiveTask(t *testing.T) {
	dialer := &fakeLiveDialer{}
	drv := newFakeDriver()
	drv.captureJPEG = []byte("standby-desktop-frame")
	collector := newEventCollector()

	cfg := DefaultLiveConfig()
	cfg.Mode = LiveModeVoice
	orch := NewOrchestrator(dialer, drv, cfg, collector.record)
	defer orch.Close()

	orch.WarmStart()

	deadline := time.Now().Add(2 * time.Second)
	for (orch.State() != StateWatching || !orch.LiveConnected()) && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if orch.State() != StateWatching || !orch.LiveConnected() {
		t.Fatalf("WarmStart failed to enter StateWatching: state=%s connected=%v", orch.State(), orch.LiveConnected())
	}

	sess := dialer.latestSession()
	sess.waitFor(t, "initial warm video frame", func(s *fakeLiveSession) bool { return len(s.videos) == 1 })

	orch.mu.Lock()
	orch.lastWatchTime = time.Now().Add(-5 * time.Second)
	orch.mu.Unlock()

	if err := orch.StartVoiceStream(); err != nil {
		t.Fatalf("StartVoiceStream: %v", err)
	}
	sess.mu.Lock()
	videoCount := len(sess.videos)
	sess.mu.Unlock()
	if videoCount != 1 {
		t.Fatalf("StartVoiceStream sent duplicate identical video frame: got %d videos, want 1", videoCount)
	}

	standbyCalls := []LiveToolCall{
		{ID: "standby-wait-1", Name: "wait_screen", Args: map[string]any{"think": "waiting for user", "ms": 1000}},
		{ID: "standby-wait-2", Name: "wait", Args: map[string]any{"ms": 500}},
		{ID: "standby-done-1", Name: "done", Args: map[string]any{"think": "nothing to do", "summary": "nothing"}},
	}
	for i, call := range standbyCalls {
		sess.eventsCh <- LiveServerEvent{
			ToolCalls: []LiveToolCall{call},
		}
		wantResps := i + 1
		sess.waitFor(t, "standby skipped response "+call.ID, func(s *fakeLiveSession) bool { return len(s.toolResps) == wantResps })

		sess.mu.Lock()
		resps := append([]LiveToolResponse(nil), sess.toolResps[i]...)
		sess.mu.Unlock()
		if len(resps) != 1 {
			t.Fatalf("%s: expected 1 tool response, got %d: %+v", call.ID, len(resps), resps)
		}
		if resps[0].Response["skipped"] != "no_active_task" {
			t.Fatalf("%s: response = %+v, want skipped=no_active_task", call.ID, resps[0].Response)
		}
		if len(resps[0].JPEGs) != 0 {
			t.Fatalf("%s: expected 0 JPEGs on standby skip, got %d", call.ID, len(resps[0].JPEGs))
		}
	}

	if orch.HasActiveTask() {
		t.Fatal("HasActiveTask() = true after standby wait_screen/done, want false")
	}
	if got := orch.ActiveTaskSummary(); got != "" {
		t.Fatalf("ActiveTaskSummary() = %q after standby tools, want empty", got)
	}
	if got := orch.State(); got != StateWatching {
		t.Fatalf("State() = %s after standby tools, want %s", got, StateWatching)
	}

	collector.mu.Lock()
	for _, ev := range collector.events {
		switch ev.Type {
		case "thought", "action_parsed", "executing", "chunk_done", "done":
			collector.mu.Unlock()
			t.Fatalf("unexpected task event emitted during standby: %+v", ev)
		}
	}
	collector.mu.Unlock()

	sess.eventsCh <- LiveServerEvent{
		InputTranscription: "Click the submit button and wait",
		ToolCalls: []LiveToolCall{{
			ID:   "real-click-1",
			Name: "click",
			Args: map[string]any{"x": 500, "y": 500},
		}},
	}
	wantAfterClick := len(standbyCalls) + 1
	sess.waitFor(t, "real click tool response", func(s *fakeLiveSession) bool { return len(s.toolResps) == wantAfterClick })
	chunkDone := collector.waitForCount(t, "chunk_done", 1)
	if chunkDone[0].Turn != 1 {
		t.Fatalf("first real tool call Turn = %d, want 1", chunkDone[0].Turn)
	}
	if !orch.HasActiveTask() {
		t.Fatal("HasActiveTask() = false after real instruction, want true")
	}
	if got := orch.ActiveTaskSummary(); got != "Click the submit button and wait" {
		t.Fatalf("ActiveTaskSummary() = %q, want %q", got, "Click the submit button and wait")
	}

	sess.eventsCh <- LiveServerEvent{
		ToolCalls: []LiveToolCall{{
			ID:   "real-wait-2",
			Name: "wait_screen",
			Args: map[string]any{"ms": 10},
		}},
	}
	wantAfterWait := wantAfterClick + 1
	sess.waitFor(t, "active task wait_screen tool response", func(s *fakeLiveSession) bool { return len(s.toolResps) == wantAfterWait })
	chunkDone = collector.waitForCount(t, "chunk_done", 2)
	if chunkDone[1].Turn != 2 {
		t.Fatalf("active wait_screen Turn = %d, want 2", chunkDone[1].Turn)
	}
	sess.mu.Lock()
	waitResp := sess.toolResps[wantAfterWait-1][0]
	sess.mu.Unlock()
	if waitResp.Response["ok"] != true {
		t.Fatalf("active wait_screen response = %+v, want ok=true", waitResp.Response)
	}
	if _, skipped := waitResp.Response["skipped"]; skipped {
		t.Fatalf("active wait_screen must not be skipped: %+v", waitResp.Response)
	}
	if len(waitResp.JPEGs) != 1 {
		t.Fatalf("active wait_screen expected 1 JPEG, got %d", len(waitResp.JPEGs))
	}
}

func TestStandbyEOFTransitionsSilentlyWithoutErrorEvent(t *testing.T) {
	dialer := &fakeLiveDialer{}
	drv := newFakeDriver()
	drv.captureJPEG = []byte("standby-eof-frame")
	collector := newEventCollector()

	cfg := DefaultLiveConfig()
	cfg.Mode = LiveModeVoice
	orch := NewOrchestrator(dialer, drv, cfg, collector.record)
	defer orch.Close()

	orch.WarmStart()

	deadline := time.Now().Add(2 * time.Second)
	for (orch.State() != StateWatching || !orch.LiveConnected()) && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if orch.State() != StateWatching || !orch.LiveConnected() {
		t.Fatalf("WarmStart failed to enter StateWatching: state=%s connected=%v", orch.State(), orch.LiveConnected())
	}
	if orch.HasActiveTask() {
		t.Fatal("HasActiveTask() = true during standby, want false")
	}

	standbySess := dialer.latestSession()
	standbySess.eventsCh <- LiveServerEvent{Err: io.EOF}

	deadline = time.Now().Add(2 * time.Second)
	for (orch.State() != StateIdle || orch.LiveConnected()) && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if orch.State() != StateIdle {
		t.Fatalf("State() after standby EOF = %s, want %s", orch.State(), StateIdle)
	}
	if orch.LiveConnected() {
		t.Fatal("LiveConnected() = true after standby EOF, want false")
	}
	if dialer.count() != 1 {
		t.Fatalf("standby EOF should not auto-reconnect, got %d dial attempts", dialer.count())
	}

	collector.mu.Lock()
	for _, ev := range collector.events {
		if ev.Type == "error" {
			collector.mu.Unlock()
			t.Fatalf("standby EOF emitted unexpected error event: %+v", ev)
		}
	}
	collector.mu.Unlock()

	if err := orch.SubmitInstruction("Play 2048"); err != nil {
		t.Fatalf("SubmitInstruction after standby EOF: %v", err)
	}
	if dialer.count() != 2 {
		t.Fatalf("expected second session after SubmitInstruction, got %d", dialer.count())
	}
	activeSess := dialer.latestSession()
	activeSess.waitFor(t, "active initial turn", func(s *fakeLiveSession) bool { return len(s.initialTurns) == 1 })
	if orch.State() != StateThinking || !orch.HasActiveTask() {
		t.Fatalf("expected StateThinking with active task, got state=%s active=%v", orch.State(), orch.HasActiveTask())
	}

	activeSess.eventsCh <- LiveServerEvent{Err: io.EOF}

	deadline = time.Now().Add(2 * time.Second)
	for dialer.count() < 3 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if dialer.count() != 3 {
		t.Fatalf("active-task EOF should trigger recoverActiveSession reconnect, got %d dial attempts", dialer.count())
	}
	recoveredSess := dialer.latestSession()
	recoveredSess.waitFor(t, "recovered initial turn", func(s *fakeLiveSession) bool { return len(s.initialTurns) == 1 })
	recoveredSess.mu.Lock()
	recoveredText := recoveredSess.initialTurns[0].Text
	recoveredSess.mu.Unlock()
	if !strings.Contains(recoveredText, "Session reconnected. Continue from current screen:") {
		t.Fatalf("expected recovery prompt on reconnected session, got %q", recoveredText)
	}
}

func TestGoAwaySeamlessIdleReconnect(t *testing.T) {
	t.Run("ActiveTaskCompletesBeforeReconnect", func(t *testing.T) {
		dialer := &fakeLiveDialer{}
		drv := newFakeDriver()
		collector := newEventCollector()

		orch := NewOrchestrator(dialer, drv, DefaultLiveConfig(), collector.record)
		defer orch.Close()

		if err := orch.SubmitInstruction("Finish form submission"); err != nil {
			t.Fatalf("SubmitInstruction: %v", err)
		}
		sess1 := dialer.latestSession()
		sess1.waitFor(t, "initial turn", func(s *fakeLiveSession) bool { return len(s.initialTurns) == 1 })

		sess1.eventsCh <- LiveServerEvent{GoAwayTimeLeftMs: 5000}
		sess1.eventsCh <- LiveServerEvent{
			ToolCalls: []LiveToolCall{{
				ID:   "click-during-goaway",
				Name: "click",
				Args: map[string]any{"x": 200, "y": 300},
			}},
		}
		sess1.waitFor(t, "click response during GoAway", func(s *fakeLiveSession) bool { return len(s.toolResps) == 1 })

		if dialer.count() != 1 {
			t.Fatalf("GoAway during active task must not reconnect early; dial count = %d", dialer.count())
		}
		if !orch.HasActiveTask() {
			t.Fatal("GoAway during active task must not clear active task")
		}

		sess1.eventsCh <- LiveServerEvent{
			ToolCalls: []LiveToolCall{{
				ID:   "done-after-goaway",
				Name: "done",
				Args: map[string]any{"summary": "Form submitted"},
			}},
		}
		collector.waitForType(t, "done")

		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			sess1.mu.Lock()
			s1Closed := sess1.closed
			sess1.mu.Unlock()
			if s1Closed && dialer.count() == 2 && orch.LiveConnected() && orch.State() == StateWatching {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}

		sess1.mu.Lock()
		s1Closed := sess1.closed
		sess1.mu.Unlock()
		if !s1Closed {
			t.Fatal("expiring session was not closed after done")
		}
		if dialer.count() != 2 {
			t.Fatalf("expected fresh WarmStart session after done on GoAway, got dial count = %d", dialer.count())
		}
		if !orch.LiveConnected() || orch.State() != StateWatching {
			t.Fatalf("expected connected StateWatching after GoAway reconnect, got connected=%v state=%s", orch.LiveConnected(), orch.State())
		}
	})

	t.Run("IdleWatchingTurnCompleteReconnect", func(t *testing.T) {
		dialer := &fakeLiveDialer{}
		drv := newFakeDriver()
		collector := newEventCollector()

		cfg := DefaultLiveConfig()
		cfg.Mode = LiveModeVoice
		orch := NewOrchestrator(dialer, drv, cfg, collector.record)
		defer orch.Close()

		orch.WarmStart()
		deadline := time.Now().Add(2 * time.Second)
		for (orch.State() != StateWatching || !orch.LiveConnected()) && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		if orch.State() != StateWatching || !orch.LiveConnected() {
			t.Fatalf("WarmStart failed: state=%s connected=%v", orch.State(), orch.LiveConnected())
		}

		sess1 := dialer.latestSession()
		sess1.eventsCh <- LiveServerEvent{
			GoAwayTimeLeftMs: 5000,
			TurnComplete:     true,
		}

		deadline = time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			sess1.mu.Lock()
			s1Closed := sess1.closed
			sess1.mu.Unlock()
			if s1Closed && dialer.count() == 2 && orch.LiveConnected() && orch.State() == StateWatching {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}

		sess1.mu.Lock()
		s1Closed := sess1.closed
		sess1.mu.Unlock()
		if !s1Closed {
			t.Fatal("idle expiring session was not closed on TurnComplete")
		}
		if dialer.count() != 2 {
			t.Fatalf("expected reconnect dial count = 2 on idle TurnComplete GoAway, got %d", dialer.count())
		}
	})
}

func TestSlidingWindowCompressionReanchorsGoalAndMemory(t *testing.T) {
	dialer := &fakeLiveDialer{}
	drv := newFakeDriver()
	collector := newEventCollector()

	orch := NewOrchestrator(dialer, drv, DefaultLiveConfig(), collector.record)
	defer orch.Close()

	if err := orch.SubmitInstruction("Download Q4 invoice PDF"); err != nil {
		t.Fatalf("SubmitInstruction: %v", err)
	}
	sess := dialer.latestSession()
	sess.waitFor(t, "initial turn", func(s *fakeLiveSession) bool { return len(s.initialTurns) == 1 })

	sess.eventsCh <- LiveServerEvent{
		OutputTranscription: "Opening billing portal now",
		PromptTokens:        20000,
	}
	collector.waitForType(t, "voice_agent")

	sess.eventsCh <- LiveServerEvent{
		PromptTokens: 12000,
		ToolCalls: []LiveToolCall{{
			ID:   "post-compress-1",
			Name: "click",
			Args: map[string]any{"x": 400, "y": 400},
		}},
	}
	sess.waitFor(t, "post-compression click response", func(s *fakeLiveSession) bool { return len(s.toolResps) == 1 })

	sess.mu.Lock()
	resp1 := sess.toolResps[0][0].Response
	sess.mu.Unlock()
	if pg, _ := resp1["pinned_goal"].(string); !strings.Contains(pg, "Download Q4 invoice PDF") {
		t.Fatalf("expected pinned_goal after compression drop, got %+v", resp1)
	}
	rc, _ := resp1["recent_context"].(string)
	if !strings.Contains(rc, "user: Download Q4 invoice PDF") || !strings.Contains(rc, "agent: Opening billing portal now") {
		t.Fatalf("expected recent_context with user+agent turns after >25%% token drop, got %q", rc)
	}

	sess.eventsCh <- LiveServerEvent{
		PromptTokens: 13000,
		ToolCalls: []LiveToolCall{{
			ID:   "post-compress-2",
			Name: "click",
			Args: map[string]any{"x": 450, "y": 450},
		}},
	}
	sess.waitFor(t, "second click response", func(s *fakeLiveSession) bool { return len(s.toolResps) == 2 })

	sess.mu.Lock()
	resp2 := sess.toolResps[1][0].Response
	sess.mu.Unlock()
	if _, hasRC := resp2["recent_context"]; hasRC {
		t.Fatalf("recent_context should only attach once per compression event, got %+v", resp2)
	}
}

func TestColdReconnectReplaysSessionMemory(t *testing.T) {
	var mem sessionMemory
	mem.Record("user", "repeat me")
	mem.Record("user", "repeat me")
	if got := mem.Format(); got != "user: repeat me" {
		t.Fatalf("expected adjacent duplicate to be deduped, got %q", got)
	}
	for i := 0; i < 8; i++ {
		mem.Record("agent", string(rune('0'+i))+":"+strings.Repeat("a", 150))
	}
	formatted := mem.Format()
	if strings.Count(formatted, " | ") != 5 {
		t.Fatalf("expected ring buffer of 6 entries (5 separators), got %q", formatted)
	}
	if strings.Contains(formatted, "user: repeat me") || !strings.Contains(formatted, "agent: 7:") {
		t.Fatalf("expected ring buffer to keep last 6 entries, got %q", formatted)
	}
	for _, seg := range strings.Split(formatted, " | ") {
		textPart := strings.TrimPrefix(seg, "agent: ")
		if len([]rune(textPart)) > maxMemoryEntryRunes {
			t.Fatalf("memory entry exceeded %d runes: %d", maxMemoryEntryRunes, len([]rune(textPart)))
		}
	}

	dialer := &fakeLiveDialer{}
	drv := newFakeDriver()
	collector := newEventCollector()

	orch := NewOrchestrator(dialer, drv, DefaultLiveConfig(), collector.record)
	defer orch.Close()

	if err := orch.SubmitInstruction("Prepare release notes"); err != nil {
		t.Fatalf("SubmitInstruction: %v", err)
	}
	sess1 := dialer.latestSession()
	sess1.waitFor(t, "initial turn", func(s *fakeLiveSession) bool { return len(s.initialTurns) == 1 })

	sess1.eventsCh <- LiveServerEvent{OutputTranscription: "Drafting changelog entries"}
	collector.waitForType(t, "voice_agent")

	if err := orch.Steer("Include macOS sidecar fixes"); err != nil {
		t.Fatalf("Steer: %v", err)
	}
	sess1.waitFor(t, "steer text", func(s *fakeLiveSession) bool { return len(s.texts) == 1 })

	sess1.eventsCh <- LiveServerEvent{Err: io.EOF}

	deadline := time.Now().Add(3 * time.Second)
	for dialer.count() < 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if dialer.count() != 2 {
		t.Fatalf("expected cold reconnect dial count = 2, got %d", dialer.count())
	}

	sess2 := dialer.latestSession()
	sess2.waitFor(t, "reconnected initial turn", func(s *fakeLiveSession) bool { return len(s.initialTurns) == 1 })
	sess2.mu.Lock()
	replayText := sess2.initialTurns[0].Text
	sess2.mu.Unlock()

	if !strings.Contains(replayText, "Prepare release notes") ||
		!strings.Contains(replayText, "Recent context:") ||
		!strings.Contains(replayText, "agent: Drafting changelog entries") ||
		!strings.Contains(replayText, "user: Include macOS sidecar fixes") {
		t.Fatalf("cold reconnect payload missing memory replay: %q", replayText)
	}

	orch.ClearSession()
	orch.mu.Lock()
	clearedMem := orch.memory.Format()
	orch.mu.Unlock()
	if clearedMem != "" {
		t.Fatalf("ClearSession must reset sessionMemory, got %q", clearedMem)
	}
}

func TestEventDrivenWaitScreenAndTemporalAnchors(t *testing.T) {
	dialer := &fakeLiveDialer{}
	drv := newFakeDriver()
	collector := newEventCollector()

	orch := NewOrchestrator(dialer, drv, DefaultLiveConfig(), collector.record)
	defer orch.Close()

	if err := orch.SubmitInstruction("Wait for build to settle then click OK"); err != nil {
		t.Fatalf("SubmitInstruction: %v", err)
	}
	sess := dialer.latestSession()
	sess.waitFor(t, "initial turn", func(s *fakeLiveSession) bool { return len(s.initialTurns) == 1 })

	sess.eventsCh <- LiveServerEvent{
		ToolCalls: []LiveToolCall{{
			ID:   "wait-1",
			Name: "wait_screen",
			Args: map[string]any{"ms": 1500},
		}},
	}
	sess.waitFor(t, "wait_screen tool response", func(s *fakeLiveSession) bool { return len(s.toolResps) == 1 })

	drv.mu.Lock()
	if len(drv.chunks) != 1 {
		drv.mu.Unlock()
		t.Fatalf("expected wait_screen to delegate to ExecuteChunk, got %d chunks", len(drv.chunks))
	}
	waitChunk := drv.chunks[0]
	drv.mu.Unlock()

	if waitChunk.HumanIdleMs != 0 || len(waitChunk.Actions) != 1 || waitChunk.Actions[0].A != "wait" || waitChunk.Actions[0].MS != 1500 {
		t.Fatalf("unexpected wait ExecuteChunkRequest: %+v", waitChunk)
	}

	sess.mu.Lock()
	waitResp := sess.toolResps[0][0].Response
	sess.mu.Unlock()
	epoch1, okEpoch1 := waitResp["frame_epoch"].(uint64)
	delta1, okDelta1 := waitResp["delta_ms"].(int64)
	if !okEpoch1 || epoch1 == 0 || !okDelta1 || delta1 != 0 {
		t.Fatalf("expected first frame_epoch>0 and delta_ms=0 on wait_screen response, got %+v", waitResp)
	}

	time.Sleep(15 * time.Millisecond)

	sess.eventsCh <- LiveServerEvent{
		ToolCalls: []LiveToolCall{{
			ID:   "click-2",
			Name: "click",
			Args: map[string]any{"x": 500, "y": 500},
		}},
	}
	sess.waitFor(t, "second tool response", func(s *fakeLiveSession) bool { return len(s.toolResps) == 2 })

	sess.mu.Lock()
	clickResp := sess.toolResps[1][0].Response
	sess.mu.Unlock()
	epoch2, okEpoch2 := clickResp["frame_epoch"].(uint64)
	delta2, okDelta2 := clickResp["delta_ms"].(int64)
	if !okEpoch2 || epoch2 <= epoch1 || !okDelta2 || delta2 < 10 {
		t.Fatalf("expected monotonic frame_epoch (%d > %d) and delta_ms >= 10 (got %d) on second tool response: %+v", epoch2, epoch1, delta2, clickResp)
	}

	drv.mu.Lock()
	drv.executeHook = func(_ context.Context, _ ExecuteChunkRequest) (ChunkResult, error) {
		return ChunkResult{}, errors.New("sidecar wait unsupported")
	}
	drv.mu.Unlock()

	sess.eventsCh <- LiveServerEvent{
		ToolCalls: []LiveToolCall{{
			ID:   "wait-fallback-3",
			Name: "wait_screen",
			Args: map[string]any{"ms": 10},
		}},
	}
	sess.waitFor(t, "fallback wait_screen response", func(s *fakeLiveSession) bool { return len(s.toolResps) == 3 })

	sess.mu.Lock()
	fbResp := sess.toolResps[2][0]
	sess.mu.Unlock()
	if fbResp.Response["ok"] != true || len(fbResp.JPEGs) != 1 {
		t.Fatalf("wait_screen fallback failed on ExecuteChunk error: %+v", fbResp)
	}
	epoch3, okEpoch3 := fbResp.Response["frame_epoch"].(uint64)
	if !okEpoch3 || epoch3 <= epoch2 {
		t.Fatalf("expected monotonic frame_epoch on fallback wait_screen (%d > %d): %+v", epoch3, epoch2, fbResp.Response)
	}
}

func TestFinishToolTurnFencesCallsUntilResponseSent(t *testing.T) {
	dialer := &fakeLiveDialer{}
	drv := newFakeDriver()
	collector := newEventCollector()

	orch := NewOrchestrator(dialer, drv, DefaultLiveConfig(), collector.record)
	defer orch.Close()

	if err := orch.SubmitInstruction("Click once"); err != nil {
		t.Fatalf("SubmitInstruction: %v", err)
	}
	sess := dialer.latestSession()
	sess.waitFor(t, "initial turn", func(s *fakeLiveSession) bool { return len(s.initialTurns) == 1 })

	sendingEntered := make(chan struct{})
	releaseSend := make(chan struct{})
	var primaryHookOnce sync.Once
	sess.mu.Lock()
	sess.sendToolHook = func(resps []LiveToolResponse) error {
		if len(resps) > 0 && resps[0].ID == "call-1" {
			primaryHookOnce.Do(func() {
				close(sendingEntered)
				<-releaseSend
			})
		}
		return nil
	}
	sess.mu.Unlock()

	sess.eventsCh <- LiveServerEvent{
		ToolCalls: []LiveToolCall{{
			ID:   "call-1",
			Name: "click",
			Args: map[string]any{"x": 200, "y": 200},
		}},
	}

	select {
	case <-sendingEntered:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for SendToolResponses to start")
	}

	if st := orch.State(); st != StateActing {
		t.Fatalf("expected StateActing while SendToolResponses is in flight, got %s", st)
	}

	sess.eventsCh <- LiveServerEvent{
		ToolCalls: []LiveToolCall{{
			ID:   "stale-2",
			Name: "click",
			Args: map[string]any{"x": 300, "y": 300},
		}},
	}
	sess.waitFor(t, "fenced response for stale-2", func(s *fakeLiveSession) bool { return len(s.toolResps) >= 2 })

	close(releaseSend)
	collector.waitForCount(t, "chunk_done", 1)

	drv.mu.Lock()
	chunkCount := len(drv.chunks)
	drv.mu.Unlock()
	if chunkCount != 1 {
		t.Fatalf("stale tool call executed during SendToolResponses: got %d driver chunks, want 1", chunkCount)
	}

	sess.mu.Lock()
	fencedResp := sess.toolResps[1][0]
	sess.mu.Unlock()
	if fencedResp.ID != "stale-2" || fencedResp.Response["skipped"] != "fenced_inspect_updated_frame" {
		t.Fatalf("expected stale-2 to be fenced, got %+v", fencedResp)
	}
}

func TestOpenAppFallsBackToLaunchWhenMoveFails(t *testing.T) {
	drv := newFakeDriver()
	drv.windows = []WindowSummary{
		{WindowID: 37196, AppName: "Google Chrome", Title: "Off-Space Tab", OnVirtualDisplay: false},
	}
	drv.moveErrByID = map[uint32]error{
		37196: errors.New("axMoveFailed"),
	}
	drv.launchWindow = &WindowSummary{
		WindowID:         99001,
		AppName:          "Google Chrome",
		Title:            "New Tab",
		OnVirtualDisplay: false,
	}

	dialer := &fakeLiveDialer{}
	orch := NewOrchestrator(dialer, drv, LiveConfig{APIKey: "test-key", Mode: LiveModeSilent}, nil)
	orch.openSettleDelay = 0
	defer orch.Close()

	_, resp := orch.executeOpenApp(context.Background(), "Google Chrome")
	if resp["ok"] != true || resp["status"] != "launched" || resp["window_id"] != uint32(99001) {
		t.Fatalf("expected launch fallback onto new window 99001, got %+v", resp)
	}
	if len(drv.launchedApps) != 1 || drv.launchedApps[0] != "Google Chrome" {
		t.Fatalf("expected LaunchApp(\"Google Chrome\"), got %+v", drv.launchedApps)
	}
	if len(drv.movedWindows) != 2 || drv.movedWindows[0] != 37196 || drv.movedWindows[1] != 99001 {
		t.Fatalf("expected move attempts [37196, 99001], got %+v", drv.movedWindows)
	}
}

func TestDoneSuppressesDuplicatePostDoneVoiceWhenAlreadySpoken(t *testing.T) {
	drv := newFakeDriver()
	dialer := &fakeLiveDialer{}
	collector := newEventCollector()
	orch := NewOrchestrator(dialer, drv, LiveConfig{APIKey: "test-key", Mode: LiveModeVoice}, collector.record)
	defer orch.Close()

	if err := orch.SubmitInstruction("Play a scale"); err != nil {
		t.Fatalf("SubmitInstruction: %v", err)
	}
	sess := dialer.latestSession()

	sess.eventsCh <- LiveServerEvent{
		OutputTranscription: "已经为您设置好了。",
		AudioPCM24k:         []byte{1, 2, 3, 4},
	}
	collector.waitForCount(t, "voice_agent", 1)
	collector.waitForCount(t, "audio_out", 1)

	sess.eventsCh <- LiveServerEvent{
		ToolCalls: []LiveToolCall{{
			ID:   "done-1",
			Name: "done",
			Args: map[string]any{"summary": "已经为您设置好了。"},
		}},
	}
	sess.waitFor(t, "done tool response", func(s *fakeLiveSession) bool { return len(s.toolResps) >= 1 })

	sess.mu.Lock()
	doneResp := sess.toolResps[0][0].Response
	sess.mu.Unlock()
	if doneResp["already_spoken_to_user"] != true || doneResp["do_not_repeat"] != true {
		t.Fatalf("expected already_spoken_to_user and do_not_repeat in done response, got %+v", doneResp)
	}

	sess.eventsCh <- LiveServerEvent{
		OutputTranscription: "已经为您设置好了。",
		AudioPCM24k:         []byte{5, 6, 7, 8},
	}
	sess.eventsCh <- LiveServerEvent{TurnComplete: true}

	sess.eventsCh <- LiveServerEvent{InputTranscription: "谢谢"}
	collector.waitForCount(t, "voice_user", 1)
	sess.eventsCh <- LiveServerEvent{
		OutputTranscription: "不客气！",
		AudioPCM24k:         []byte{9, 10},
	}
	collector.waitForCount(t, "voice_agent", 2)
	collector.waitForCount(t, "audio_out", 2)

	collector.mu.Lock()
	var voiceMsgs []string
	var audioCount int
	for _, ev := range collector.events {
		if ev.Type == "voice_agent" {
			voiceMsgs = append(voiceMsgs, ev.Message)
		}
		if ev.Type == "audio_out" {
			audioCount++
		}
	}
	collector.mu.Unlock()

	if len(voiceMsgs) != 2 || voiceMsgs[0] != "已经为您设置好了。" || voiceMsgs[1] != "不客气！" {
		t.Fatalf("unexpected voice_agent transcripts: %+v", voiceMsgs)
	}
	if audioCount != 2 {
		t.Fatalf("expected exactly 2 audio_out events (duplicate post-done suppressed), got %d", audioCount)
	}
}

func TestPostToolEmptyTurnCompleteNudgesImmediatelyInsteadOfStalling(t *testing.T) {
	drv := newFakeDriver()
	drv.executeHook = func(_ context.Context, req ExecuteChunkRequest) (ChunkResult, error) {
		return ChunkResult{
			ChunkID:       req.ChunkID,
			ExecutedCount: len(req.Actions),
			LayerUsed:     "CG",
			Frame: FrameBundle{
				Width:  1280,
				Height: 800,
				Status: FrameNoChange,
				PNGs:   [][]byte{[]byte("stall-no-change-jpeg")},
			},
		}, nil
	}

	dialer := &fakeLiveDialer{}
	collector := newEventCollector()
	orch := NewOrchestrator(dialer, drv, LiveConfig{APIKey: "test-key", Mode: LiveModeSilent}, collector.record)
	defer orch.Close()

	if err := orch.SubmitInstruction("Finish Song Maker"); err != nil {
		t.Fatalf("SubmitInstruction: %v", err)
	}
	sess := dialer.latestSession()
	sess.waitFor(t, "initial turn", func(s *fakeLiveSession) bool { return len(s.initialTurns) == 1 })

	sess.eventsCh <- LiveServerEvent{
		ToolCalls: []LiveToolCall{{
			ID:   "click-1",
			Name: "click",
			Args: map[string]any{"x": 200, "y": 200},
		}},
	}
	sess.waitFor(t, "click response", func(s *fakeLiveSession) bool { return len(s.toolResps) == 1 })
	collector.waitForCount(t, "chunk_done", 1)

	sess.eventsCh <- LiveServerEvent{
		ToolCalls: []LiveToolCall{{
			ID:   "done-hold-1",
			Name: "done",
			Args: map[string]any{"summary": "done"},
		}},
	}
	sess.waitFor(t, "hold_done response", func(s *fakeLiveSession) bool { return len(s.toolResps) == 2 })
	collector.waitForCount(t, "chunk_done", 2)

	sess.eventsCh <- LiveServerEvent{TurnComplete: true}
	sess.waitFor(t, "post-tool continuation nudge", func(s *fakeLiveSession) bool { return len(s.initialTurns) == 2 })

	sess.mu.Lock()
	nudgeText := sess.initialTurns[1].Text
	sess.mu.Unlock()
	if !strings.Contains(nudgeText, "Finish Song Maker") {
		t.Fatalf("expected continuation nudge with goal, got %q", nudgeText)
	}
}

func TestAXButtonPressNotMarkedDeadClickOnLowPixelDiff(t *testing.T) {
	drv := newFakeDriver()
	drv.executeHook = func(_ context.Context, req ExecuteChunkRequest) (ChunkResult, error) {
		return ChunkResult{
			ChunkID:       req.ChunkID,
			ExecutedCount: len(req.Actions),
			LayerUsed:     "AX",
			Frame: FrameBundle{
				Width:  1280,
				Height: 800,
				Status: FrameNoChange,
				PNGs:   [][]byte{[]byte("tiny-ax-button-diff-jpeg")},
			},
		}, nil
	}

	dialer := &fakeLiveDialer{}
	collector := newEventCollector()
	orch := NewOrchestrator(dialer, drv, LiveConfig{APIKey: "test-key", Mode: LiveModeSilent}, collector.record)
	defer orch.Close()

	if err := orch.SubmitInstruction("Cycle instrument to Synth"); err != nil {
		t.Fatalf("SubmitInstruction: %v", err)
	}
	sess := dialer.latestSession()
	sess.waitFor(t, "initial turn", func(s *fakeLiveSession) bool { return len(s.initialTurns) == 1 })

	for i := 1; i <= 4; i++ {
		sess.eventsCh <- LiveServerEvent{
			ToolCalls: []LiveToolCall{{
				ID:   fmt.Sprintf("ax-click-%d", i),
				Name: "click",
				Args: map[string]any{"x": 228, "y": 746},
			}},
		}
		sess.waitFor(t, fmt.Sprintf("ax click %d response", i), func(s *fakeLiveSession) bool { return len(s.toolResps) == i })
		collector.waitForCount(t, "chunk_done", i)
	}

	drv.mu.Lock()
	executed := len(drv.chunks)
	drv.mu.Unlock()
	if executed != 4 {
		t.Fatalf("expected all 4 AX button clicks to execute without dead-click refusal, got %d", executed)
	}
}

func TestSubtleLocalDiffPromotesNoChangeToStaticAndRefreshesAX(t *testing.T) {
	drv := newFakeDriver()
	drv.axSnap = AXSnapshot{Items: []AXItem{{Key: "tempo", Line: `input [val="120"] (760,746)`}}}
	step := 0
	drv.executeHook = func(_ context.Context, req ExecuteChunkRequest) (ChunkResult, error) {
		step++
		drv.mu.Lock()
		drv.axSnap = AXSnapshot{Items: []AXItem{{Key: "tempo", Line: fmt.Sprintf(`input [val="%d"] (760,746)`, 120+step*10)}}}
		drv.mu.Unlock()
		return ChunkResult{
			ChunkID:       req.ChunkID,
			ExecutedCount: len(req.Actions),
			LayerUsed:     "CG",
			Frame: FrameBundle{
				Width:     1280,
				Height:    800,
				Status:    FrameNoChange,
				DiffRatio: 0.0012,
				PNGs:      [][]byte{[]byte("subtle-drum-or-slider-change-jpeg")},
			},
		}, nil
	}

	dialer := &fakeLiveDialer{}
	collector := newEventCollector()
	orch := NewOrchestrator(dialer, drv, LiveConfig{APIKey: "test-key", Mode: LiveModeSilent}, collector.record)
	defer orch.Close()

	if err := orch.SubmitInstruction("Add drum beats and adjust tempo"); err != nil {
		t.Fatalf("SubmitInstruction: %v", err)
	}
	sess := dialer.latestSession()
	sess.waitFor(t, "initial turn", func(s *fakeLiveSession) bool { return len(s.initialTurns) == 1 })

	for i := 1; i <= 3; i++ {
		sess.eventsCh <- LiveServerEvent{
			ToolCalls: []LiveToolCall{{
				ID:   fmt.Sprintf("subtle-click-%d", i),
				Name: "click",
				Args: map[string]any{"x": 578, "y": 643},
			}},
		}
		sess.waitFor(t, fmt.Sprintf("subtle click %d response", i), func(s *fakeLiveSession) bool { return len(s.toolResps) == i })
		collector.waitForCount(t, "chunk_done", i)
	}

	sess.mu.Lock()
	r1 := sess.toolResps[0][0].Response
	r3 := sess.toolResps[2][0].Response
	sess.mu.Unlock()

	if r1["frame_status"] != string(FrameStatic) {
		t.Fatalf("expected subtle diff (0.0012) promoted to STATIC, got %+v", r1)
	}
	if ax1, _ := r1["ax_snapshot"].(string); !strings.Contains(ax1, `val="130"`) {
		t.Fatalf("expected refreshed ax_snapshot with val=130, got %q", ax1)
	}
	if r3["dead_click"] == true || r3["ok"] != true {
		t.Fatalf("expected 3rd click with subtle diff not refused as dead_click, got %+v", r3)
	}
}
