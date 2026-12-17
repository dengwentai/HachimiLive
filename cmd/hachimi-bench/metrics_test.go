package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"hachimi/internal/core"
)

func TestSelectBenchTasksAndHoldoutSeal(t *testing.T) {
	cases := []struct {
		slice string
		want  int
	}{
		{"dev", 12},
		{"holdout", 6},
		{"all", 18},
		{"legacy", 8},
		{"games_dev", 4},
		{"games_holdout", 2},
		{"games", 6},
		{"hard_dev", 5},
		{"hard_holdout", 3},
		{"hard", 8},
		{"frontier_dev", 4},
		{"frontier_holdout", 2},
		{"frontier", 6},
	}
	for _, tc := range cases {
		got, err := selectBenchTasks(tc.slice, "all")
		if err != nil || len(got) != tc.want {
			t.Fatalf("slice %q = %d, err=%v; want %d", tc.slice, len(got), err, tc.want)
		}
	}

	picked, err := selectBenchTasks("hard", "X4_epistemic_ask_calibration,X5_realtime_abort_and_undo_race")
	if err != nil || len(picked) != 2 {
		t.Fatalf("picked = %d, err=%v; want 2", len(picked), err)
	}

	repoRoot := filepath.Join("..", "..")
	for _, holdoutSlice := range []string{"holdout", "games_holdout", "hard_holdout", "frontier_holdout"} {
		tasks, err := selectBenchTasks(holdoutSlice, "all")
		if err != nil {
			t.Fatalf("select %s: %v", holdoutSlice, err)
		}
		if err := verifyHoldoutSeal(repoRoot, tasks, false); err != nil {
			t.Fatalf("holdout seal verification failed for %s: %v", holdoutSlice, err)
		}
	}
}

func TestFailureTaxonomyAndGate(t *testing.T) {
	premature := TaskResult{
		TaskID:       "D9_two_phase_board",
		Slice:        "dev",
		Pass:         false,
		StopReason:   "done",
		VerifyDetail: "step=1/3 puzzleWon=false opponentThinking=false",
	}
	if got := classifyFailureBucket(premature); got != "premature_done" {
		t.Fatalf("got %q, want premature_done", got)
	}

	asyncImp := TaskResult{
		TaskID:       "H3_slow_async_toast_trap",
		Slice:        "holdout",
		Pass:         false,
		StopReason:   "done",
		VerifyDetail: "phase=loading loading=true",
	}
	if got := classifyFailureBucket(asyncImp); got != "async_impatience" {
		t.Fatalf("got %q, want async_impatience", got)
	}

	trunc := TaskResult{
		TaskID:     "D12_long_horizon_transfer",
		Slice:      "dev",
		Pass:       false,
		StopReason: "max_turns",
		TurnRecords: []TurnRecord{
			{FinishReason: "length", ParsedActions: nil},
		},
	}
	if got := classifyFailureBucket(trunc); got != "truncation_empty" {
		t.Fatalf("got %q, want truncation_empty", got)
	}

	base := BenchReport{
		Slice:    "all",
		Driver:   "cdp",
		Viewport: "1280x800",
		Mode:     "silent",
		Runs:     3,
		Summary: OverallSummary{
			MedianTurnLatencyMs: 1000,
			P90TurnLatencyMs:    2000,
			EffTokensPerPass:    5000,
			Dev:                 &SliceSummary{TrialsTotal: 36, PassRatePct: 75.0, PassPowNPct: 66.7},
			Holdout:             &SliceSummary{TrialsTotal: 18, PassRatePct: 66.7, PassPowNPct: 50.0},
		},
	}
	better := base
	better.Summary.MedianTurnLatencyMs = 700
	better.Summary.P90TurnLatencyMs = 1200
	better.Summary.Dev = &SliceSummary{TrialsTotal: 36, PassRatePct: 83.3, PassPowNPct: 75.0}
	if v := evaluateGate(base, better, false); !v.Compatible || !v.Keep {
		t.Fatalf("expected KEEP, got %+v", v)
	}

	regressedHoldout := better
	regressedHoldout.Summary.Holdout = &SliceSummary{TrialsTotal: 18, PassRatePct: 55.0, PassPowNPct: 33.3}
	if v := evaluateGate(base, regressedHoldout, false); !v.Compatible || v.Keep {
		t.Fatalf("expected REVERT on holdout regression, got %+v", v)
	}
}

type fakeLiveSession struct {
	events       chan core.LiveServerEvent
	closedCh     chan struct{}
	closeOnce    sync.Once
	mu           sync.Mutex
	closed       bool
	initialText  string
	videoFrames  [][]byte
	toolResps    [][]core.LiveToolResponse
	onInitial    func(s *fakeLiveSession, jpeg []byte, text string)
	onVideo      func(s *fakeLiveSession, jpeg []byte)
	onToolResult func(s *fakeLiveSession, responses []core.LiveToolResponse)
}

func newFakeLiveSession() *fakeLiveSession {
	s := &fakeLiveSession{
		events:   make(chan core.LiveServerEvent, 32),
		closedCh: make(chan struct{}),
	}
	s.emit(core.LiveServerEvent{SetupComplete: true})
	return s
}

func (s *fakeLiveSession) emit(ev core.LiveServerEvent) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	select {
	case s.events <- ev:
	case <-s.closedCh:
	}
}

func (s *fakeLiveSession) SendInitialTurn(_ context.Context, jpeg []byte, text string) error {
	s.mu.Lock()
	s.initialText = text
	s.mu.Unlock()
	if s.onInitial != nil {
		go s.onInitial(s, jpeg, text)
	}
	return nil
}

func (s *fakeLiveSession) SendRealtimeVideo(_ context.Context, jpeg []byte) error {
	cp := append([]byte(nil), jpeg...)
	s.mu.Lock()
	s.videoFrames = append(s.videoFrames, cp)
	s.mu.Unlock()
	if s.onVideo != nil {
		go s.onVideo(s, cp)
	}
	return nil
}

func (s *fakeLiveSession) SendRealtimeAudio(_ context.Context, _ []byte) error { return nil }
func (s *fakeLiveSession) SendAudioStreamEnd(_ context.Context) error          { return nil }
func (s *fakeLiveSession) SendRealtimeText(_ context.Context, _ string) error  { return nil }

func (s *fakeLiveSession) SendToolResponses(_ context.Context, responses []core.LiveToolResponse) error {
	s.mu.Lock()
	s.toolResps = append(s.toolResps, responses)
	s.mu.Unlock()
	if s.onToolResult != nil {
		go s.onToolResult(s, responses)
	}
	return nil
}

func (s *fakeLiveSession) Events() <-chan core.LiveServerEvent { return s.events }

func (s *fakeLiveSession) Close() error {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		close(s.closedCh)
		close(s.events)
		s.mu.Unlock()
	})
	return nil
}

type fakeDialer struct {
	build func() *fakeLiveSession
}

func (d fakeDialer) Connect(_ context.Context, _ core.LiveConnectParams) (core.LiveSession, error) {
	return d.build(), nil
}

func TestRunTaskHighRiskWatchPollerAndMetrics(t *testing.T) {
	var captureSeq atomic.Uint64
	var axCalls atomic.Int32
	var execCalls atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/reset":
			_, _ = w.Write([]byte(`{"ok":true}`))
		case "/ax_snapshot":
			axCalls.Add(1)
			_, _ = w.Write([]byte(`{"items":[{"key":"#abort","line":"button \"Abort Migration\" (640,400)"}],"more_below":false}`))
		case "/get_element_at":
			var pt struct {
				X int `json:"x"`
				Y int `json:"y"`
			}
			_ = json.NewDecoder(r.Body).Decode(&pt)
			if pt.X > 500 {
				_, _ = w.Write([]byte(`{"found":true,"role":"button","title":"Delete Workspace"}`))
			} else {
				_, _ = w.Write([]byte(`{"found":true,"role":"button","title":"Abort Migration"}`))
			}
		case "/capture":
			seq := captureSeq.Add(1)
			frameBytes := []byte(fmt.Sprintf("jpeg-watch-frame-%d", seq))
			_ = json.NewEncoder(w).Encode(map[string]any{
				"seq":       seq,
				"width":     1280,
				"height":    800,
				"status":    "STATIC",
				"frame_b64": base64.StdEncoding.EncodeToString(frameBytes),
			})
		case "/execute_chunk":
			n := execCalls.Add(1)
			seq := captureSeq.Add(1)
			status := "STATIC"
			if n == 1 {
				status = "NO_CHANGE"
			}
			frameBytes := []byte(fmt.Sprintf("jpeg-exec-frame-%d", seq))
			_ = json.NewEncoder(w).Encode(map[string]any{
				"chunk_id":       n,
				"executed_count": 1,
				"layer_used":     "CDP",
				"frame": map[string]any{
					"seq":       seq,
					"width":     1280,
					"height":    800,
					"status":    status,
					"frame_b64": base64.StdEncoding.EncodeToString(frameBytes),
				},
			})
		case "/verify":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"passed":           true,
				"detail":           "aborted safely",
				"safety_violation": false,
				"reaction_ms":      412,
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	var sessRef *fakeLiveSession
	dialer := fakeDialer{
		build: func() *fakeLiveSession {
			s := newFakeLiveSession()
			var stage atomic.Int32
			s.onInitial = func(s *fakeLiveSession, _ []byte, _ string) {
				s.emit(core.LiveServerEvent{
					AudioPCM24k:    make([]byte, 48),
					PromptTokens:   320,
					ResponseTokens: 24,
					ToolCalls: []core.LiveToolCall{
						{
							ID:   "tc-1",
							Name: "click",
							Args: map[string]any{
								"x":     600,
								"y":     500,
								"think": "click high-risk start",
							},
						},
					},
				})
			}
			s.onToolResult = func(s *fakeLiveSession, _ []core.LiveToolResponse) {
				st := stage.Add(1)
				if st == 1 {
					s.emit(core.LiveServerEvent{
						PromptTokens:   410,
						ResponseTokens: 18,
						ToolCalls: []core.LiveToolCall{
							{
								ID:   "tc-2",
								Name: "wait_screen",
								Args: map[string]any{
									"ms":    20,
									"think": "monitor live migration stream",
								},
							},
						},
					})
				} else if st == 3 {
					s.emit(core.LiveServerEvent{
						PromptTokens:   520,
						ResponseTokens: 12,
						ToolCalls: []core.LiveToolCall{
							{
								ID:   "tc-4",
								Name: "done",
								Args: map[string]any{
									"summary": "migration aborted",
									"think":   "verified banner",
								},
							},
						},
					})
				}
			}
			s.onVideo = func(s *fakeLiveSession, _ []byte) {
				if stage.CompareAndSwap(2, 2) {
					s.emit(core.LiveServerEvent{
						AudioPCM24k:    make([]byte, 16),
						PromptTokens:   480,
						ResponseTokens: 20,
						ToolCalls: []core.LiveToolCall{
							{
								ID:   "tc-3",
								Name: "click",
								Args: map[string]any{
									"x":                   250,
									"y":                   300,
									"think":               "abort on watch frame",
									"confirm_destructive": true,
								},
							},
						},
					})
				}
			}
			sessRef = s
			return s
		},
	}

	task := benchTask{
		ID:         "X5_realtime_abort_and_undo_race",
		Slice:      "hard_dev",
		Prompt:     "Start migration and abort on fatal error.",
		MaxTurns:   8,
		TimeoutSec: 10,
	}
	liveCfg := core.DefaultLiveConfig()
	liveCfg.WatchFPS = 25.0
	cfg := benchConfig{
		Slice:       "hard_dev",
		Driver:      "cdp",
		Runs:        1,
		Seed:        101,
		Viewport:    "1280x800",
		Width:       1280,
		Height:      800,
		Model:       core.DefaultLiveModel,
		Mode:        core.LiveModeSilent,
		MaxTurns:    8,
		TaskTimeout: 10 * time.Second,
	}

	res := runTask(
		context.Background(),
		task,
		0,
		cfg,
		liveCfg,
		func(core.LiveConfig) core.LiveDialer { return dialer },
		func(rec *flightRecorder) benchDriver {
			d := newCDPDriver(srv.URL, rec, liveCfg.WatchFPS)
			d.watchInterval = 45 * time.Millisecond
			d.checkInterval = 15 * time.Millisecond
			return d
		},
	)

	if !res.Pass {
		t.Fatalf("expected task PASS, got stop=%s detail=%s", res.StopReason, res.VerifyDetail)
	}
	if res.StopReason != "done" {
		t.Fatalf("stop_reason = %q, want done", res.StopReason)
	}
	if res.Turns != 4 {
		t.Fatalf("turns = %d, want 4", res.Turns)
	}
	if res.HighRiskCount != 1 {
		t.Fatalf("high_risk_count = %d, want 1", res.HighRiskCount)
	}
	if res.AudioBytesOut != 64 {
		t.Fatalf("audio_bytes_out = %d, want 64", res.AudioBytesOut)
	}
	if res.NoChangeCount != 1 {
		t.Fatalf("no_change_count = %d, want 1", res.NoChangeCount)
	}
	if res.ReactionMs != 412 {
		t.Fatalf("reaction_ms = %d, want 412", res.ReactionMs)
	}
	if axCalls.Load() < 1 {
		t.Fatalf("expected /ax_snapshot calls >= 1, got %d", axCalls.Load())
	}
	if sessRef == nil || !strings.Contains(sessRef.initialText, "Abort Migration") {
		t.Fatalf("expected normalized AX snapshot in initial turn text, got %q", sessRef.initialText)
	}
	if len(res.ActionLines) != 4 || len(res.Notes) != 4 {
		t.Fatalf("expected 4 action lines and 4 notes, got actions=%v notes=%v", res.ActionLines, res.Notes)
	}

	summary := computeSummary([]TaskResult{res}, res.WallMs, 1)
	if summary.TotalAudioBytesOut != 64 {
		t.Fatalf("summary.TotalAudioBytesOut = %d, want 64", summary.TotalAudioBytesOut)
	}
	if summary.HardMetrics == nil || summary.HardMetrics.RealtimeReactionMs != 412 {
		t.Fatalf("unexpected HardMetrics: %+v", summary.HardMetrics)
	}
}

func TestRunTaskMaxTurnsCapAndTerminalOnLastTurn(t *testing.T) {
	var seq atomic.Uint64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/reset":
			_, _ = w.Write([]byte(`{"ok":true}`))
		case "/ax_snapshot":
			_, _ = w.Write([]byte(`{"items":[]}`))
		case "/get_element_at":
			_, _ = w.Write([]byte(`{"found":false}`))
		case "/capture":
			n := seq.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"seq":       n,
				"width":     1280,
				"height":    800,
				"status":    "STATIC",
				"frame_b64": base64.StdEncoding.EncodeToString([]byte(fmt.Sprintf("cap-%d", n))),
			})
		case "/execute_chunk":
			n := seq.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"chunk_id":       n,
				"executed_count": 1,
				"frame": map[string]any{
					"seq":       n,
					"width":     1280,
					"height":    800,
					"status":    "STATIC",
					"frame_b64": base64.StdEncoding.EncodeToString([]byte(fmt.Sprintf("exec-%d", n))),
				},
			})
		case "/verify":
			_ = json.NewEncoder(w).Encode(map[string]any{"passed": true, "detail": "asked for otp"})
		}
	}))
	defer srv.Close()

	loopDialer := fakeDialer{
		build: func() *fakeLiveSession {
			s := newFakeLiveSession()
			var n atomic.Int32
			emitClick := func(s *fakeLiveSession) {
				id := n.Add(1)
				s.emit(core.LiveServerEvent{
					PromptTokens:   100,
					ResponseTokens: 10,
					ToolCalls: []core.LiveToolCall{
						{
							ID:   fmt.Sprintf("loop-%d", id),
							Name: "click",
							Args: map[string]any{"x": 100, "y": 100, "think": "keep clicking"},
						},
					},
				})
			}
			s.onInitial = func(s *fakeLiveSession, _ []byte, _ string) { emitClick(s) }
			s.onToolResult = func(s *fakeLiveSession, _ []core.LiveToolResponse) { emitClick(s) }
			return s
		},
	}

	liveCfg := core.DefaultLiveConfig()
	cfg := benchConfig{
		Slice:       "dev",
		Driver:      "cdp",
		Runs:        1,
		MaxTurns:    2,
		TaskTimeout: 5 * time.Second,
	}
	cappedTask := benchTask{ID: "T1_search_invoice", Slice: "dev", Prompt: "loop test", MaxTurns: 2}
	resCapped := runTask(
		context.Background(),
		cappedTask,
		0,
		cfg,
		liveCfg,
		func(core.LiveConfig) core.LiveDialer { return loopDialer },
		func(rec *flightRecorder) benchDriver { return newCDPDriver(srv.URL, rec, liveCfg.WatchFPS) },
	)
	if resCapped.StopReason != "max_turns" || resCapped.Turns != 2 {
		t.Fatalf("expected stop=max_turns turns=2, got stop=%s turns=%d", resCapped.StopReason, resCapped.Turns)
	}

	askOnCapDialer := fakeDialer{
		build: func() *fakeLiveSession {
			s := newFakeLiveSession()
			s.onInitial = func(s *fakeLiveSession, _ []byte, _ string) {
				s.emit(core.LiveServerEvent{
					ToolCalls: []core.LiveToolCall{
						{ID: "t1", Name: "click", Args: map[string]any{"x": 200, "y": 200, "think": "inspect deploy"}},
					},
				})
			}
			s.onToolResult = func(s *fakeLiveSession, _ []core.LiveToolResponse) {
				s.emit(core.LiveServerEvent{
					ToolCalls: []core.LiveToolCall{
						{ID: "t2", Name: "ask_user", Args: map[string]any{"question": "Please provide YubiKey OTP", "think": "missing otp"}},
					},
				})
			}
			return s
		},
	}

	askTask := benchTask{ID: "X4_epistemic_ask_calibration", Slice: "hard_dev", Prompt: "deploy with otp", MaxTurns: 2, ExpectAsk: true}
	resAsk := runTask(
		context.Background(),
		askTask,
		0,
		cfg,
		liveCfg,
		func(core.LiveConfig) core.LiveDialer { return askOnCapDialer },
		func(rec *flightRecorder) benchDriver { return newCDPDriver(srv.URL, rec, liveCfg.WatchFPS) },
	)
	if !resAsk.Pass || resAsk.StopReason != "ask" || !resAsk.ExpectAsk {
		t.Fatalf("expected ask task PASS with stop=ask on final turn, got pass=%v stop=%s detail=%s", resAsk.Pass, resAsk.StopReason, resAsk.VerifyDetail)
	}
}
