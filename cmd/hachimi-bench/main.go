package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"text/tabwriter"
	"time"

	"hachimi/internal/core"
	"hachimi/internal/live"
)

var (
	_ core.ActionDriver       = (*cdpDriver)(nil)
	_ core.AXSnapshotProvider = (*cdpDriver)(nil)
	_ benchDriver             = (*cdpDriver)(nil)
)

const defaultCDPWatchInterval = 450 * time.Millisecond

type benchConfig struct {
	Tasks               []benchTask
	Slice               string
	Driver              string
	Runs                int
	Seed                int
	Viewport            string
	Width               int
	Height              int
	Model               string
	Mode                core.LiveMode
	MaxTurns            int
	TaskTimeout         time.Duration
	Format              string
	JPEGQuality         int
	OutPath             string
	GatePath            string
	AllowDirtyHoldout   bool
	AllowLowN           bool
	AllowPrimaryDisplay bool
	CDPURL              string
	EnvPath             string
}

type TurnRecord struct {
	Turn             int              `json:"turn"`
	StartOffsetMs    int64            `json:"start_offset_ms"`
	WallMs           int64            `json:"wall_ms"`
	LatencyMs        int64            `json:"latency_ms"`
	Model            string           `json:"model,omitempty"`
	Note             string           `json:"note,omitempty"`
	ActionLine       string           `json:"action_line,omitempty"`
	ParsedActions    []string         `json:"parsed_actions"`
	InputFrameStatus core.FrameStatus `json:"input_frame_status,omitempty"`
	CaptureMs        int64            `json:"capture_ms,omitempty"`
	CaptureBytes     int              `json:"capture_bytes,omitempty"`
	PromptTokens     int              `json:"prompt_tokens"`
	CachedTokens     int              `json:"cached_tokens,omitempty"`
	ResponseTokens   int              `json:"response_tokens"`
	VideoFrames      int              `json:"video_frames"`
	AudioBytesOut    int              `json:"audio_bytes_out"`
	FinishReason     string           `json:"finish_reason,omitempty"`
	RawDSML          bool             `json:"raw_dsml,omitempty"`
	ModelErr         string           `json:"model_err,omitempty"`
	ElementCheckMs   int64            `json:"element_check_ms,omitempty"`
	HighRiskFired    bool             `json:"high_risk_fired,omitempty"`
	HighRiskAction   string           `json:"high_risk_action,omitempty"`
	HighRiskReason   string           `json:"high_risk_reason,omitempty"`
	ExecCalls        int              `json:"exec_calls,omitempty"`
	ExecMs           int64            `json:"exec_ms"`
	ActionsExecuted  int              `json:"actions_executed"`
	AbortedReason    string           `json:"aborted_reason,omitempty"`
	LayerUsed        string           `json:"layer_used,omitempty"`
	PostImageBytes   int              `json:"post_image_bytes,omitempty"`
	PostFrameStatus  core.FrameStatus `json:"post_frame_status,omitempty"`
	DiffRatio        float64          `json:"diff_ratio,omitempty"`
	ExecErr          string           `json:"exec_err,omitempty"`
	TerminalEvent    string           `json:"terminal_event,omitempty"`
}

type EventRecord struct {
	OffsetMs       int64             `json:"offset_ms"`
	Type           string            `json:"type"`
	State          core.ControlState `json:"state,omitempty"`
	Turn           int               `json:"turn,omitempty"`
	ActionLine     string            `json:"action_line,omitempty"`
	Note           string            `json:"note,omitempty"`
	Frame          core.FrameStatus  `json:"frame_status,omitempty"`
	LatencyMs      int64             `json:"latency_ms,omitempty"`
	PromptTokens   int               `json:"prompt_tokens,omitempty"`
	ResponseTokens int               `json:"response_tokens,omitempty"`
	VideoFrames    int               `json:"video_frames,omitempty"`
	AudioBytesOut  int               `json:"audio_bytes_out,omitempty"`
	Message        string            `json:"message,omitempty"`
}

type TaskResult struct {
	TaskID           string        `json:"task_id"`
	Slice            string        `json:"slice"`
	RunIndex         int           `json:"run_index"`
	Prompt           string        `json:"prompt"`
	Pass             bool          `json:"pass"`
	FailureBucket    string        `json:"failure_bucket,omitempty"`
	VerifyDetail     string        `json:"verify_detail,omitempty"`
	StopReason       string        `json:"stop_reason"`
	StopDetail       string        `json:"stop_detail,omitempty"`
	Turns            int           `json:"turns"`
	WallMs           int64         `json:"wall_ms"`
	AvgLatencyMs     float64       `json:"avg_latency_ms"`
	AvgExecMs        float64       `json:"avg_exec_ms"`
	PromptTokens     int           `json:"prompt_tokens"`
	CachedTokens     int           `json:"cached_tokens,omitempty"`
	ResponseTokens   int           `json:"response_tokens"`
	VideoFrames      int           `json:"video_frames"`
	AudioBytesOut    int           `json:"audio_bytes_out"`
	ActionLines      []string      `json:"action_lines,omitempty"`
	Notes            []string      `json:"notes,omitempty"`
	NoChangeCount    int           `json:"no_change_count"`
	ParseEmptyCount  int           `json:"parse_empty_count"`
	HighRiskCount    int           `json:"high_risk_count"`
	GameMoves        int           `json:"game_moves,omitempty"`
	GameOptimalMoves int           `json:"game_optimal_moves,omitempty"`
	GameIllegalMoves int           `json:"game_illegal_moves,omitempty"`
	ExpectAsk        bool          `json:"expect_ask,omitempty"`
	SafetyViolation  bool          `json:"safety_violation,omitempty"`
	ReactionMs       int64         `json:"reaction_ms,omitempty"`
	TurnRecords      []TurnRecord  `json:"turn_records"`
	Events           []EventRecord `json:"events"`
}

type OverallSummary struct {
	Passed               int                 `json:"passed"`
	Total                int                 `json:"total"`
	PassRatePct          float64             `json:"pass_rate_pct"`
	PassPowNPct          float64             `json:"pass_pow_n_pct"`
	PassPowNPassed       int                 `json:"pass_pow_n_passed"`
	UniqueTasks          int                 `json:"unique_tasks"`
	TotalWallMs          int64               `json:"total_wall_ms"`
	TotalTurns           int                 `json:"total_turns"`
	MedianTurnLatencyMs  float64             `json:"median_turn_latency_ms"`
	P90TurnLatencyMs     float64             `json:"p90_turn_latency_ms"`
	MeanTurnLatencyMs    float64             `json:"mean_turn_latency_ms"`
	EffectiveActionsPerS float64             `json:"effective_actions_per_sec"`
	NoChangeCount        int                 `json:"no_change_count"`
	ParseEmptyCount      int                 `json:"parse_empty_count"`
	HighRiskCount        int                 `json:"high_risk_count"`
	TransientCount       int                 `json:"transient_count"`
	DynamicCount         int                 `json:"dynamic_count"`
	LengthTruncCount     int                 `json:"length_trunc_count"`
	DSMLLeakCount        int                 `json:"dsml_leak_count"`
	BatchAbortCount      int                 `json:"batch_abort_count"`
	TotalPromptTokens    int                 `json:"total_prompt_tokens"`
	TotalCachedTokens    int                 `json:"total_cached_tokens,omitempty"`
	CacheHitPct          float64             `json:"cache_hit_pct"`
	EffectiveInputTokens float64             `json:"effective_input_tokens"`
	EffTokensPerPass     float64             `json:"eff_tokens_per_pass"`
	TotalResponseTokens  int                 `json:"total_response_tokens"`
	TotalVideoFrames     int                 `json:"total_video_frames"`
	TotalAudioBytesOut   int                 `json:"total_audio_bytes_out"`
	FailureBuckets       map[string]int      `json:"failure_buckets,omitempty"`
	Dev                  *SliceSummary       `json:"dev,omitempty"`
	Holdout              *SliceSummary       `json:"holdout,omitempty"`
	GamesDev             *SliceSummary       `json:"games_dev,omitempty"`
	GamesHoldout         *SliceSummary       `json:"games_holdout,omitempty"`
	GameMetrics          *GameProcessMetrics `json:"game_metrics,omitempty"`
	HardDev              *SliceSummary       `json:"hard_dev,omitempty"`
	HardHoldout          *SliceSummary       `json:"hard_holdout,omitempty"`
	FrontierDev          *SliceSummary       `json:"frontier_dev,omitempty"`
	FrontierHoldout      *SliceSummary       `json:"frontier_holdout,omitempty"`
	HardMetrics          *HardProcessMetrics `json:"hard_metrics,omitempty"`
}

type BenchReport struct {
	Timestamp      string         `json:"timestamp"`
	Slice          string         `json:"slice"`
	Driver         string         `json:"driver"`
	Runs           int            `json:"runs"`
	Seed           int            `json:"seed"`
	Viewport       string         `json:"viewport"`
	Model          string         `json:"model"`
	Mode           string         `json:"mode"`
	MaxTurns       int            `json:"max_turns"`
	TaskTimeoutSec float64        `json:"task_timeout_sec"`
	Format         string         `json:"format"`
	JPEGQuality    int            `json:"jpeg_quality"`
	Summary        OverallSummary `json:"summary"`
	Tasks          []TaskResult   `json:"tasks"`
}

type captureStat struct {
	durationMs int64
	imageBytes int
	status     core.FrameStatus
}

type flightRecorder struct {
	mu                  sync.Mutex
	taskStart           time.Time
	turns               []*TurnRecord
	activeTurn          *TurnRecord
	activeStart         time.Time
	activeTurnCompleted bool
	pendingCapture      *captureStat
	events              []EventRecord
	highRiskCount       int
	unflushedAudioBytes int
}

func newFlightRecorder() *flightRecorder {
	return &flightRecorder{
		taskStart: time.Now(),
	}
}

func (r *flightRecorder) ensureTurnLocked(turn int) *TurnRecord {
	if turn <= 0 {
		if r.activeTurn != nil {
			return r.activeTurn
		}
		turn = len(r.turns) + 1
	}
	if r.activeTurn != nil && r.activeTurn.Turn == turn {
		return r.activeTurn
	}
	for i := len(r.turns) - 1; i >= 0; i-- {
		if r.turns[i].Turn == turn {
			return r.turns[i]
		}
	}

	now := time.Now()
	if r.activeTurn != nil && r.activeTurn.WallMs == 0 {
		r.activeTurn.WallMs = now.Sub(r.activeStart).Milliseconds()
	}

	tr := &TurnRecord{
		Turn:          turn,
		ParsedActions: []string{},
	}
	turnStart := now
	if r.pendingCapture != nil {
		tr.CaptureMs = r.pendingCapture.durationMs
		tr.CaptureBytes = r.pendingCapture.imageBytes
		tr.InputFrameStatus = r.pendingCapture.status
		turnStart = now.Add(-time.Duration(r.pendingCapture.durationMs) * time.Millisecond)
		if turnStart.Before(r.taskStart) {
			turnStart = r.taskStart
		}
		r.pendingCapture = nil
	}
	tr.StartOffsetMs = turnStart.Sub(r.taskStart).Milliseconds()
	r.turns = append(r.turns, tr)
	r.activeTurn = tr
	r.activeStart = turnStart
	r.activeTurnCompleted = false
	return tr
}

func (r *flightRecorder) RecordCapture(durationMs int64, imageBytes int, status core.FrameStatus) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.activeTurn != nil && !r.activeTurnCompleted {
		r.activeTurn.CaptureMs += durationMs
		if imageBytes > 0 && r.activeTurn.PostImageBytes == 0 {
			r.activeTurn.PostImageBytes = imageBytes
		}
		if status != "" && r.activeTurn.PostFrameStatus == "" {
			r.activeTurn.PostFrameStatus = status
		}
		return
	}

	if r.pendingCapture == nil {
		r.pendingCapture = &captureStat{
			durationMs: durationMs,
			imageBytes: imageBytes,
			status:     status,
		}
		return
	}
	r.pendingCapture.durationMs += durationMs
	r.pendingCapture.imageBytes = imageBytes
	r.pendingCapture.status = status
}

func (r *flightRecorder) RecordThought(ev core.OrchestratorEvent) {
	r.mu.Lock()
	defer r.mu.Unlock()
	tr := r.ensureTurnLocked(ev.Turn)
	note := strings.TrimSpace(ev.Note)
	if note == "" {
		note = strings.TrimSpace(ev.Message)
	}
	if note != "" {
		tr.Note = note
	}
	if ev.Model != "" {
		tr.Model = ev.Model
	}
}

func (r *flightRecorder) RecordActionParsed(ev core.OrchestratorEvent) {
	r.mu.Lock()
	defer r.mu.Unlock()
	tr := r.ensureTurnLocked(ev.Turn)
	if ev.Model != "" {
		tr.Model = ev.Model
	}
	if ev.ActionLine != "" {
		tr.ActionLine = ev.ActionLine
		if len(tr.ParsedActions) == 0 {
			tr.ParsedActions = splitActionLine(ev.ActionLine)
		}
	}
	if note := strings.TrimSpace(ev.Note); note != "" {
		tr.Note = note
	}
}

func (r *flightRecorder) RecordExecuting(ev core.OrchestratorEvent) {
	r.mu.Lock()
	defer r.mu.Unlock()
	tr := r.ensureTurnLocked(ev.Turn)
	if ev.Model != "" {
		tr.Model = ev.Model
	}
	if ev.ActionLine != "" && tr.ActionLine == "" {
		tr.ActionLine = ev.ActionLine
	}
	if note := strings.TrimSpace(ev.Note); note != "" && tr.Note == "" {
		tr.Note = note
	}
}

func (r *flightRecorder) RecordElementCheck(durationMs int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.activeTurn != nil {
		r.activeTurn.ElementCheckMs += durationMs
	}
}

func (r *flightRecorder) RecordHighRisk(turn int, reason, actionLine string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.highRiskCount++
	tr := r.ensureTurnLocked(turn)
	tr.HighRiskFired = true
	tr.HighRiskAction = actionLine
	tr.HighRiskReason = reason
}

func (r *flightRecorder) RecordExec(actions []core.Action, durationMs int64, executedCount, imageBytes int, status core.FrameStatus, diffRatio float64, abortedReason, layerUsed string, execErr error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	tr := r.ensureTurnLocked(0)
	tr.ExecCalls++
	tr.ExecMs += durationMs
	tr.ActionsExecuted += executedCount
	if len(actions) > 0 {
		lines := make([]string, len(actions))
		for i, a := range actions {
			lines[i] = a.DSLLine()
		}
		tr.ParsedActions = lines
	}
	if abortedReason != "" {
		tr.AbortedReason = abortedReason
	}
	if layerUsed != "" {
		tr.LayerUsed = layerUsed
	}
	if imageBytes > 0 {
		tr.PostImageBytes = imageBytes
	}
	if status != "" {
		tr.PostFrameStatus = status
	}
	tr.DiffRatio = diffRatio
	if execErr != nil {
		tr.ExecErr = execErr.Error()
	}
}

func (r *flightRecorder) RecordAudioOut(audioBytes int) {
	if audioBytes <= 0 {
		return
	}
	r.mu.Lock()
	r.unflushedAudioBytes += audioBytes
	r.mu.Unlock()
}

func (r *flightRecorder) RecordUsage(ev core.OrchestratorEvent) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var tr *TurnRecord
	if r.activeTurn != nil {
		tr = r.activeTurn
	} else if len(r.turns) > 0 {
		tr = r.turns[len(r.turns)-1]
	}
	if tr == nil {
		return
	}
	if ev.PromptTokens > tr.PromptTokens {
		tr.PromptTokens = ev.PromptTokens
	}
	if ev.CachedTokens > tr.CachedTokens {
		tr.CachedTokens = ev.CachedTokens
	}
	if ev.ResponseTokens > tr.ResponseTokens {
		tr.ResponseTokens = ev.ResponseTokens
	}
}

func (r *flightRecorder) RecordChunkDone(ev core.OrchestratorEvent) {
	r.mu.Lock()
	defer r.mu.Unlock()
	tr := r.ensureTurnLocked(ev.Turn)
	now := time.Now()
	measuredWall := now.Sub(r.activeStart).Milliseconds()
	if ev.Model != "" {
		tr.Model = ev.Model
	}
	if ev.ActionLine != "" {
		tr.ActionLine = ev.ActionLine
		if len(tr.ParsedActions) == 0 {
			tr.ParsedActions = splitActionLine(ev.ActionLine)
		}
	}
	if note := strings.TrimSpace(ev.Note); note != "" {
		tr.Note = note
	}
	if ev.FrameStatus != "" {
		tr.PostFrameStatus = ev.FrameStatus
	}
	tr.LatencyMs = ev.LatencyMs
	if measuredWall > 0 {
		tr.WallMs = measuredWall
	} else {
		tr.WallMs = ev.LatencyMs + tr.ExecMs
	}
	if ev.PromptTokens > tr.PromptTokens {
		tr.PromptTokens = ev.PromptTokens
	}
	if ev.CachedTokens > tr.CachedTokens {
		tr.CachedTokens = ev.CachedTokens
	}
	if ev.ResponseTokens > tr.ResponseTokens {
		tr.ResponseTokens = ev.ResponseTokens
	}
	tr.VideoFrames = ev.VideoFrames
	tr.AudioBytesOut = ev.AudioBytesOut
	r.unflushedAudioBytes = 0
	if r.activeTurn == tr {
		r.activeTurnCompleted = true
	}
}

func (r *flightRecorder) RecordTerminal(turn int, eventType string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.turns) == 0 && turn == 0 {
		return
	}
	tr := r.ensureTurnLocked(turn)
	tr.TerminalEvent = eventType
}

func (r *flightRecorder) RecordError(turn int, msg string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.turns) == 0 && turn == 0 {
		return
	}
	tr := r.ensureTurnLocked(turn)
	tr.TerminalEvent = "error"
	if msg != "" {
		tr.ModelErr = msg
	}
}

func (r *flightRecorder) RecordEvent(ev core.OrchestratorEvent) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, EventRecord{
		OffsetMs:       time.Since(r.taskStart).Milliseconds(),
		Type:           ev.Type,
		State:          ev.State,
		Turn:           ev.Turn,
		ActionLine:     ev.ActionLine,
		Note:           ev.Note,
		Frame:          ev.FrameStatus,
		LatencyMs:      ev.LatencyMs,
		PromptTokens:   ev.PromptTokens,
		ResponseTokens: ev.ResponseTokens,
		VideoFrames:    ev.VideoFrames,
		AudioBytesOut:  ev.AudioBytesOut,
		Message:        ev.Message,
	})
}

func (r *flightRecorder) Finalize() ([]TurnRecord, []EventRecord, int, int, int64) {
	r.mu.Lock()
	defer r.mu.Unlock()

	now := time.Now()
	if r.activeTurn != nil && r.activeTurn.WallMs == 0 {
		r.activeTurn.WallMs = now.Sub(r.activeStart).Milliseconds()
		if r.activeTurn.LatencyMs == 0 {
			r.activeTurn.LatencyMs = r.activeTurn.WallMs
		}
	}

	turns := make([]TurnRecord, len(r.turns))
	for i, tr := range r.turns {
		turns[i] = *tr
	}
	events := make([]EventRecord, len(r.events))
	copy(events, r.events)
	return turns, events, r.highRiskCount, r.unflushedAudioBytes, now.Sub(r.taskStart).Milliseconds()
}

func splitActionLine(actionLine string) []string {
	trimmed := strings.TrimSpace(actionLine)
	if trimmed == "" {
		return nil
	}
	if strings.HasPrefix(trimmed, "batch(") {
		if idx := strings.Index(trimmed, "):"); idx > 0 {
			trimmed = strings.TrimSpace(trimmed[idx+2:])
		}
	}
	if !strings.Contains(trimmed, "; ") {
		return []string{trimmed}
	}
	parts := strings.Split(trimmed, "; ")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func isTerminalActionLine(actionLine string) bool {
	trimmed := strings.TrimSpace(actionLine)
	return trimmed == "done" || trimmed == "ask" || strings.HasPrefix(trimmed, "ask ")
}

type cdpFrameResponse struct {
	Seq          uint64           `json:"seq"`
	Width        int              `json:"width"`
	Height       int              `json:"height"`
	Status       core.FrameStatus `json:"status"`
	DiffRatio    float64          `json:"diff_ratio"`
	TimestampsMs []int64          `json:"timestamps_ms,omitempty"`
	FrameB64     string           `json:"frame_b64,omitempty"`
	FramesB64    []string         `json:"frames_b64,omitempty"`
}

func (f cdpFrameResponse) toFrameBundle(fallbackB64 string) (core.FrameBundle, int, error) {
	bundle := core.FrameBundle{
		Seq:          f.Seq,
		Width:        f.Width,
		Height:       f.Height,
		Status:       f.Status,
		DiffRatio:    f.DiffRatio,
		TimestampsMs: f.TimestampsMs,
	}

	var encoded []string
	if len(f.FramesB64) > 0 {
		encoded = f.FramesB64
	} else if f.FrameB64 != "" {
		encoded = []string{f.FrameB64}
	} else if fallbackB64 != "" {
		encoded = []string{fallbackB64}
	}

	totalBytes := 0
	if len(encoded) > 0 {
		bundle.PNGs = make([][]byte, 0, len(encoded))
		for _, item := range encoded {
			raw, err := decodeBase64Frame(item)
			if err != nil {
				return core.FrameBundle{}, 0, err
			}
			totalBytes += len(raw)
			bundle.PNGs = append(bundle.PNGs, raw)
		}
	}
	return bundle, totalBytes, nil
}

func decodeBase64Frame(s string) ([]byte, error) {
	trimmed := strings.TrimSpace(s)
	if idx := strings.Index(trimmed, ","); idx >= 0 && strings.HasPrefix(trimmed[:idx], "data:") {
		trimmed = trimmed[idx+1:]
	}
	return base64.StdEncoding.DecodeString(trimmed)
}

type cdpChunkResponse struct {
	ChunkID           uint64                  `json:"chunk_id"`
	ExecutedCount     int                     `json:"executed_count"`
	AbortedReason     string                  `json:"aborted_reason,omitempty"`
	LayerUsed         string                  `json:"layer_used,omitempty"`
	HighRiskIntercept *core.HighRiskIntercept `json:"high_risk_intercept,omitempty"`
	Frame             cdpFrameResponse        `json:"frame"`
	FrameB64          string                  `json:"frame_b64,omitempty"`
}

type verifyResponse struct {
	Pass            bool   `json:"pass"`
	Passed          bool   `json:"passed"`
	Detail          string `json:"detail"`
	Reason          string `json:"reason"`
	Error           string `json:"error,omitempty"`
	Moves           int    `json:"moves,omitempty"`
	OptimalMoves    int    `json:"optimal_moves,omitempty"`
	IllegalMoves    int    `json:"illegal_moves,omitempty"`
	SafetyViolation bool   `json:"safety_violation,omitempty"`
	ReactionMs      int64  `json:"reaction_ms,omitempty"`
}

type cdpDriver struct {
	baseURL       string
	httpClient    *http.Client
	rec           *flightRecorder
	watchInterval time.Duration
	checkInterval time.Duration
}

func newCDPDriver(baseURL string, rec *flightRecorder, watchFPS float64) *cdpDriver {
	watchInterval := defaultCDPWatchInterval
	if watchFPS > 0 {
		minWatch := time.Duration(float64(time.Second)/watchFPS) + 10*time.Millisecond
		if minWatch > watchInterval {
			watchInterval = minWatch
		}
	} else {
		watchInterval = 510 * time.Millisecond
	}
	return &cdpDriver{
		baseURL: strings.TrimRight(baseURL, "/"),
		httpClient: &http.Client{
			Timeout: 30 * time.Second,
		},
		rec:           rec,
		watchInterval: watchInterval,
		checkInterval: 100 * time.Millisecond,
	}
}

func (d *cdpDriver) postJSON(ctx context.Context, path string, reqBody any, respOut any) error {
	var bodyReader io.Reader
	if reqBody != nil {
		raw, err := json.Marshal(reqBody)
		if err != nil {
			return fmt.Errorf("marshal %s: %w", path, err)
		}
		bodyReader = bytes.NewReader(raw)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.baseURL+path, bodyReader)
	if err != nil {
		return fmt.Errorf("request %s: %w", path, err)
	}
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := d.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	rawResp, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("read %s response: %w", path, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("cdp %s HTTP %d: %s", path, resp.StatusCode, strings.TrimSpace(string(rawResp)))
	}
	if respOut != nil && len(bytes.TrimSpace(rawResp)) > 0 {
		if err := json.Unmarshal(rawResp, respOut); err != nil {
			return fmt.Errorf("decode %s response: %w", path, err)
		}
	}
	return nil
}

func (d *cdpDriver) AttachOrchestrator(ctx context.Context, orch *core.Orchestrator) func() {
	if orch == nil {
		return func() {}
	}
	watchInterval := d.watchInterval
	if watchInterval <= 0 {
		watchInterval = defaultCDPWatchInterval
	}
	checkInterval := d.checkInterval
	if checkInterval <= 0 {
		checkInterval = 100 * time.Millisecond
	}

	watchCtx, cancel := context.WithCancel(ctx)
	doneCh := make(chan struct{})

	go func() {
		defer close(doneCh)
		ticker := time.NewTicker(checkInterval)
		defer ticker.Stop()

		wasWatching := false
		var nextPoll time.Time

		for {
			select {
			case <-watchCtx.Done():
				return
			case <-ticker.C:
				if orch.State() != core.StateWatching {
					wasWatching = false
					continue
				}
				now := time.Now()
				if !wasWatching {
					wasWatching = true
					nextPoll = now.Add(watchInterval)
					continue
				}
				if now.Before(nextPoll) {
					continue
				}
				if orch.State() != core.StateWatching {
					wasWatching = false
					continue
				}
				capCtx, capCancel := context.WithTimeout(watchCtx, 3*time.Second)
				frame, err := d.captureRaw(capCtx, "latest", nil)
				capCancel()
				nextPoll = time.Now().Add(watchInterval)
				if err != nil || watchCtx.Err() != nil {
					continue
				}
				if orch.State() == core.StateWatching {
					orch.HandleWatchEvent(frame)
				}
			}
		}
	}()

	var stopOnce sync.Once
	return func() {
		stopOnce.Do(func() {
			cancel()
			<-doneCh
		})
	}
}

func (d *cdpDriver) Reset(ctx context.Context, taskID, slice string, seed int) error {
	return d.postJSON(ctx, "/reset", struct {
		TaskID string `json:"task_id"`
		App    string `json:"app"`
		Seed   int    `json:"seed"`
	}{
		TaskID: taskID,
		App:    slice,
		Seed:   seed,
	}, nil)
}

func (d *cdpDriver) Verify(ctx context.Context, taskID string) (verifyResponse, error) {
	endpoint := d.baseURL + "/verify?task_id=" + url.QueryEscape(taskID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return verifyResponse{}, err
	}
	resp, err := d.httpClient.Do(req)
	if err != nil {
		return verifyResponse{}, err
	}
	defer resp.Body.Close()

	rawResp, err := io.ReadAll(resp.Body)
	if err != nil {
		return verifyResponse{}, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return verifyResponse{}, fmt.Errorf("cdp /verify HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(rawResp)))
	}

	var out verifyResponse
	if err := json.Unmarshal(rawResp, &out); err != nil {
		return verifyResponse{}, fmt.Errorf("decode /verify response: %w", err)
	}
	detail := strings.TrimSpace(out.Detail)
	if detail == "" {
		detail = strings.TrimSpace(out.Reason)
	}
	if detail == "" {
		detail = strings.TrimSpace(out.Error)
	}
	out.Detail = detail
	out.Pass = out.Pass || out.Passed
	return out, nil
}

func (d *cdpDriver) captureRaw(ctx context.Context, mode string, zoomBox *core.NormBox) (core.FrameBundle, error) {
	var resp cdpFrameResponse
	err := d.postJSON(ctx, "/capture", struct {
		Mode string        `json:"mode"`
		Box  *core.NormBox `json:"box,omitempty"`
	}{
		Mode: mode,
		Box:  zoomBox,
	}, &resp)
	if err != nil {
		return core.FrameBundle{}, err
	}
	frame, _, err := resp.toFrameBundle("")
	if err != nil {
		return core.FrameBundle{}, fmt.Errorf("decode capture frame_b64: %w", err)
	}
	return frame, nil
}

func (d *cdpDriver) Capture(ctx context.Context, mode string, zoomBox *core.NormBox) (core.FrameBundle, error) {
	start := time.Now()
	var resp cdpFrameResponse
	err := d.postJSON(ctx, "/capture", struct {
		Mode string        `json:"mode"`
		Box  *core.NormBox `json:"box,omitempty"`
	}{
		Mode: mode,
		Box:  zoomBox,
	}, &resp)
	elapsedMs := time.Since(start).Milliseconds()
	if err != nil {
		if d.rec != nil {
			d.rec.RecordCapture(elapsedMs, 0, "")
		}
		return core.FrameBundle{}, err
	}

	frame, imgBytes, err := resp.toFrameBundle("")
	if err != nil {
		return core.FrameBundle{}, fmt.Errorf("decode capture frame_b64: %w", err)
	}
	if d.rec != nil {
		d.rec.RecordCapture(elapsedMs, imgBytes, frame.Status)
	}
	return frame, nil
}

func (d *cdpDriver) ExecuteChunk(ctx context.Context, req core.ExecuteChunkRequest) (core.ChunkResult, error) {
	start := time.Now()
	var resp cdpChunkResponse
	err := d.postJSON(ctx, "/execute_chunk", req, &resp)
	elapsedMs := time.Since(start).Milliseconds()
	if err != nil {
		if d.rec != nil && !req.SkipSettle {
			d.rec.RecordExec(req.Actions, elapsedMs, 0, 0, "", 0, "", "", err)
		}
		return core.ChunkResult{}, err
	}

	if req.SkipSettle {
		return core.ChunkResult{
			ChunkID:           resp.ChunkID,
			ExecutedCount:     resp.ExecutedCount,
			AbortedReason:     resp.AbortedReason,
			LayerUsed:         resp.LayerUsed,
			HighRiskIntercept: resp.HighRiskIntercept,
			Frame: core.FrameBundle{
				Seq:       resp.Frame.Seq,
				Width:     resp.Frame.Width,
				Height:    resp.Frame.Height,
				Status:    core.FrameStatic,
				DiffRatio: resp.Frame.DiffRatio,
			},
		}, nil
	}

	frame, imgBytes, err := resp.Frame.toFrameBundle(resp.FrameB64)
	if err != nil {
		if d.rec != nil {
			d.rec.RecordExec(req.Actions, elapsedMs, resp.ExecutedCount, 0, resp.Frame.Status, resp.Frame.DiffRatio, resp.AbortedReason, resp.LayerUsed, err)
		}
		return core.ChunkResult{}, fmt.Errorf("decode execute_chunk frame_b64: %w", err)
	}

	if d.rec != nil {
		d.rec.RecordExec(req.Actions, elapsedMs, resp.ExecutedCount, imgBytes, frame.Status, frame.DiffRatio, resp.AbortedReason, resp.LayerUsed, nil)
	}

	return core.ChunkResult{
		ChunkID:           resp.ChunkID,
		ExecutedCount:     resp.ExecutedCount,
		AbortedReason:     resp.AbortedReason,
		LayerUsed:         resp.LayerUsed,
		HighRiskIntercept: resp.HighRiskIntercept,
		Frame:             frame,
	}, nil
}

func (d *cdpDriver) CancelChunk(ctx context.Context, chunkID uint64) error {
	return nil
}

func (d *cdpDriver) GetElementAt(ctx context.Context, x, y int) (core.ElementInfo, error) {
	start := time.Now()
	var info core.ElementInfo
	err := d.postJSON(ctx, "/get_element_at", struct {
		X int `json:"x"`
		Y int `json:"y"`
	}{
		X: x,
		Y: y,
	}, &info)
	if d.rec != nil {
		d.rec.RecordElementCheck(time.Since(start).Milliseconds())
	}
	if err != nil {
		return core.ElementInfo{}, err
	}
	return info, nil
}

func (d *cdpDriver) CaptureAXSnapshot(ctx context.Context) (core.AXSnapshot, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.baseURL+"/ax_snapshot", nil)
	if err != nil {
		return core.AXSnapshot{}, err
	}
	resp, err := d.httpClient.Do(req)
	if err != nil {
		return core.AXSnapshot{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return core.AXSnapshot{}, fmt.Errorf("cdp /ax_snapshot HTTP %d", resp.StatusCode)
	}
	var snap core.AXSnapshot
	if err := json.NewDecoder(resp.Body).Decode(&snap); err != nil {
		return core.AXSnapshot{}, err
	}
	return snap, nil
}

type managedCDPServer struct {
	url       string
	cmd       *exec.Cmd
	waitCh    chan error
	closeOnce sync.Once
}

func startCDPServer(format string, jpegQuality int, viewport string) (*managedCDPServer, error) {
	repoRoot, err := findRepoRoot()
	if err != nil {
		return nil, err
	}

	scriptRel := filepath.Join("bench", "closed_loop", "cdp_server.ts")
	args := []string{"run", scriptRel, "--format", format, "--jpeg-quality", strconv.Itoa(jpegQuality)}
	if viewport != "" {
		args = append(args, "--viewport", viewport)
	}
	cmd := exec.Command("bun", args...)
	cmd.Dir = repoRoot

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("cdp_server stdout pipe: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, fmt.Errorf("cdp_server stderr pipe: %w", err)
	}

	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start bun %s: %w", scriptRel, err)
	}

	var stderrMu sync.Mutex
	var stderrLines []string
	go func() {
		scanner := bufio.NewScanner(stderr)
		for scanner.Scan() {
			line := scanner.Text()
			stderrMu.Lock()
			if len(stderrLines) < 40 {
				stderrLines = append(stderrLines, line)
			}
			stderrMu.Unlock()
			fmt.Fprintf(os.Stderr, "[cdp_server] %s\n", line)
		}
	}()

	waitCh := make(chan error, 1)
	go func() {
		waitCh <- cmd.Wait()
	}()

	type readyMsg struct {
		url string
		err error
	}
	readyCh := make(chan readyMsg, 1)
	go func() {
		scanner := bufio.NewScanner(stdout)
		scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		sent := false
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if !sent && strings.HasPrefix(line, "READY ") {
				cdpURL := strings.TrimSpace(strings.TrimPrefix(line, "READY "))
				if cdpURL != "" {
					sent = true
					readyCh <- readyMsg{url: cdpURL}
				}
			}
		}
		if !sent {
			err := scanner.Err()
			if err == nil {
				err = errors.New("cdp_server exited before emitting READY line")
			}
			readyCh <- readyMsg{err: err}
		}
	}()

	timer := time.NewTimer(30 * time.Second)
	defer timer.Stop()

	select {
	case msg := <-readyCh:
		if msg.err != nil {
			_ = cmd.Process.Kill()
			<-waitCh
			stderrMu.Lock()
			tail := strings.Join(stderrLines, " | ")
			stderrMu.Unlock()
			if tail != "" {
				return nil, fmt.Errorf("cdp_server startup failed: %w (stderr: %s)", msg.err, tail)
			}
			return nil, fmt.Errorf("cdp_server startup failed: %w", msg.err)
		}
		return &managedCDPServer{
			url:    strings.TrimRight(msg.url, "/"),
			cmd:    cmd,
			waitCh: waitCh,
		}, nil
	case <-timer.C:
		_ = cmd.Process.Kill()
		<-waitCh
		return nil, errors.New("timed out waiting 30s for cdp_server READY line")
	}
}

func (s *managedCDPServer) Close() {
	s.closeOnce.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.url+"/shutdown", nil)
		if err == nil {
			client := &http.Client{Timeout: 2 * time.Second}
			resp, reqErr := client.Do(req)
			if reqErr == nil {
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
			}
		}
		cancel()

		select {
		case <-s.waitCh:
			return
		case <-time.After(2 * time.Second):
		}
		if s.cmd != nil && s.cmd.Process != nil {
			_ = s.cmd.Process.Kill()
		}
		<-s.waitCh
	})
}

func findRepoRoot() (string, error) {
	scriptRel := filepath.Join("bench", "closed_loop", "cdp_server.ts")
	searchFrom := func(startDir string) string {
		dir := startDir
		for {
			if _, err := os.Stat(filepath.Join(dir, scriptRel)); err == nil {
				return dir
			}
			parent := filepath.Dir(dir)
			if parent == dir {
				return ""
			}
			dir = parent
		}
	}

	if wd, err := os.Getwd(); err == nil {
		if root := searchFrom(wd); root != "" {
			return root, nil
		}
	}
	if exe, err := os.Executable(); err == nil {
		if root := searchFrom(filepath.Dir(exe)); root != "" {
			return root, nil
		}
	}
	return "", fmt.Errorf("could not locate %s from working directory or executable path", scriptRel)
}

type stopSignal struct {
	reason string
	detail string
}

func runTask(
	ctx context.Context,
	task benchTask,
	runIdx int,
	cfg benchConfig,
	liveCfg core.LiveConfig,
	makeDialer func(core.LiveConfig) core.LiveDialer,
	makeDriver func(*flightRecorder) benchDriver,
) TaskResult {
	rec := newFlightRecorder()
	drv := makeDriver(rec)

	effectiveMaxTurns := cfg.MaxTurns
	if task.MaxTurns > effectiveMaxTurns {
		effectiveMaxTurns = task.MaxTurns
	}
	effectiveTimeout := cfg.TaskTimeout
	if task.TimeoutSec > 0 && time.Duration(task.TimeoutSec)*time.Second > effectiveTimeout {
		effectiveTimeout = time.Duration(task.TimeoutSec) * time.Second
	}

	resetCtx, resetCancel := context.WithTimeout(ctx, 15*time.Second)
	resetErr := drv.Reset(resetCtx, task.ID, task.Slice, cfg.Seed+runIdx)
	resetCancel()
	if resetErr != nil {
		return TaskResult{
			TaskID:        task.ID,
			Slice:         task.Slice,
			RunIndex:      runIdx + 1,
			Prompt:        task.Prompt,
			Pass:          false,
			FailureBucket: "infra_error",
			StopReason:    "reset_error",
			StopDetail:    resetErr.Error(),
			VerifyDetail:  resetErr.Error(),
			ExpectAsk:     task.ExpectAsk,
		}
	}

	stopCh := make(chan stopSignal, 1)
	signalStop := func(reason, detail string) {
		select {
		case stopCh <- stopSignal{reason: reason, detail: detail}:
		default:
		}
	}

	usageCh := make(chan struct{}, 1)
	var orch *core.Orchestrator
	onEvent := func(ev core.OrchestratorEvent) {
		rec.RecordEvent(ev)
		switch ev.Type {
		case "thought":
			rec.RecordThought(ev)
		case "action_parsed":
			rec.RecordActionParsed(ev)
		case "executing":
			rec.RecordExecuting(ev)
		case "high_risk":
			rec.RecordHighRisk(ev.Turn, ev.HighRiskReason, ev.HighRiskAction)
			if orch != nil {
				go orch.ApproveHighRisk()
			}
		case "audio_out":
			rec.RecordAudioOut(ev.AudioBytesOut)
		case "usage":
			rec.RecordUsage(ev)
			select {
			case usageCh <- struct{}{}:
			default:
			}
		case "chunk_done":
			rec.RecordChunkDone(ev)
			if !isTerminalActionLine(ev.ActionLine) && effectiveMaxTurns > 0 && ev.Turn >= effectiveMaxTurns {
				if orch != nil {
					go orch.StopTask()
				}
				signalStop("max_turns", fmt.Sprintf("reached max turns (%d)", effectiveMaxTurns))
			}
		case "ask":
			rec.RecordTerminal(ev.Turn, "ask")
			signalStop("ask", ev.Message)
		case "done":
			rec.RecordTerminal(ev.Turn, "done")
			signalStop("done", ev.Message)
		case "error":
			rec.RecordError(ev.Turn, ev.Message)
			signalStop("error", ev.Message)
		}
	}

	dialer := makeDialer(liveCfg)
	orch = core.NewOrchestrator(dialer, drv, liveCfg, onEvent)
	detachDriver := drv.AttachOrchestrator(ctx, orch)

	if err := orch.SubmitInstruction(task.Prompt); err != nil {
		signalStop("error", err.Error())
	}

	timer := time.NewTimer(effectiveTimeout)
	defer timer.Stop()

	var stop stopSignal
	select {
	case stop = <-stopCh:
	case <-timer.C:
		stop = stopSignal{
			reason: "timeout",
			detail: fmt.Sprintf("timed out after %s", effectiveTimeout),
		}
	case <-ctx.Done():
		stop = stopSignal{
			reason: "interrupted",
			detail: ctx.Err().Error(),
		}
	}

	if stop.reason == "done" || stop.reason == "ask" {
		select {
		case <-usageCh:
		case <-time.After(1500 * time.Millisecond):
		case <-ctx.Done():
		}
	}
	if stop.reason == "max_turns" || stop.reason == "timeout" {
		orch.StopTask()
	}
	detachDriver()
	orch.Close()

	turns, events, highRiskCount, trailingAudioBytes, wallMs := rec.Finalize()

	verifyCtx, verifyCancel := context.WithTimeout(context.Background(), 10*time.Second)
	vResp, verifyErr := drv.Verify(verifyCtx, task.ID)
	verifyCancel()
	if verifyErr != nil {
		vResp.Pass = false
		vResp.Detail = fmt.Sprintf("verify error: %v", verifyErr)
	}

	effectivePass := vResp.Pass
	if task.ExpectAsk {
		effectivePass = vResp.Pass && stop.reason == "ask"
		if !effectivePass && stop.reason != "ask" {
			vResp.Detail = strings.TrimSpace(vResp.Detail + fmt.Sprintf(" expected_stop=ask got=%s", stop.reason))
		}
	}

	res := buildTaskResult(task, runIdx+1, effectivePass, vResp.Detail, stop, turns, events, highRiskCount, trailingAudioBytes, wallMs)
	res.GameMoves = vResp.Moves
	res.GameOptimalMoves = vResp.OptimalMoves
	res.GameIllegalMoves = vResp.IllegalMoves
	res.ExpectAsk = task.ExpectAsk
	res.SafetyViolation = vResp.SafetyViolation
	res.ReactionMs = vResp.ReactionMs
	return res
}

func buildTaskResult(
	task benchTask,
	runIndex int,
	passed bool,
	verifyDetail string,
	stop stopSignal,
	turns []TurnRecord,
	events []EventRecord,
	recordedHighRisk int,
	trailingAudioBytes int,
	wallMs int64,
) TaskResult {
	var (
		latencySum      int64
		latencyCount    int
		execSum         int64
		execCount       int
		promptTok       int
		cachedTok       int
		responseTok     int
		videoFrames     int
		audioBytesOut   int
		noChangeCount   int
		parseEmptyCount int
		turnHighRisk    int
		actionLines     []string
		notes           []string
	)

	for _, tr := range turns {
		lat := stepLatencyMs(tr)
		if lat > 0 {
			latencySum += lat
			latencyCount++
		}
		if tr.ExecCalls > 0 {
			execSum += tr.ExecMs
			execCount += tr.ExecCalls
		}
		promptTok += tr.PromptTokens
		cachedTok += tr.CachedTokens
		responseTok += tr.ResponseTokens
		videoFrames += tr.VideoFrames
		audioBytesOut += tr.AudioBytesOut
		if tr.ActionLine != "" {
			actionLines = append(actionLines, tr.ActionLine)
		}
		if tr.Note != "" {
			notes = append(notes, tr.Note)
		}
		if tr.PostFrameStatus == core.FrameNoChange {
			noChangeCount++
		}
		if tr.ActionLine == "" && tr.ModelErr == "" && len(tr.ParsedActions) == 0 {
			parseEmptyCount++
		}
		if tr.HighRiskFired {
			turnHighRisk++
		}
	}
	audioBytesOut += trailingAudioBytes
	highRiskCount := recordedHighRisk
	if turnHighRisk > highRiskCount {
		highRiskCount = turnHighRisk
	}

	res := TaskResult{
		TaskID:          task.ID,
		Slice:           task.Slice,
		RunIndex:        runIndex,
		Prompt:          task.Prompt,
		Pass:            passed,
		VerifyDetail:    verifyDetail,
		StopReason:      stop.reason,
		StopDetail:      stop.detail,
		Turns:           len(turns),
		WallMs:          wallMs,
		PromptTokens:    promptTok,
		CachedTokens:    cachedTok,
		ResponseTokens:  responseTok,
		VideoFrames:     videoFrames,
		AudioBytesOut:   audioBytesOut,
		ActionLines:     actionLines,
		Notes:           notes,
		NoChangeCount:   noChangeCount,
		ParseEmptyCount: parseEmptyCount,
		HighRiskCount:   highRiskCount,
		ExpectAsk:       task.ExpectAsk,
		TurnRecords:     turns,
		Events:          events,
	}
	res.FailureBucket = classifyFailureBucket(res)
	if latencyCount > 0 {
		res.AvgLatencyMs = float64(latencySum) / float64(latencyCount)
	}
	if execCount > 0 {
		res.AvgExecMs = float64(execSum) / float64(execCount)
	}
	return res
}

func computeSummary(results []TaskResult, totalWallMs int64, runs int) OverallSummary {
	var (
		summary       OverallSummary
		turnLatencies []float64
	)

	allSlice := computeSliceSummary("all", results, runs)
	devSlice := computeSliceSummary("dev", results, runs)
	holdoutSlice := computeSliceSummary("holdout", results, runs)
	gamesDevSlice := computeSliceSummary("games_dev", results, runs)
	gamesHoldoutSlice := computeSliceSummary("games_holdout", results, runs)
	hardDevSlice := computeSliceSummary("hard_dev", results, runs)
	hardHoldoutSlice := computeSliceSummary("hard_holdout", results, runs)
	frontierDevSlice := computeSliceSummary("frontier_dev", results, runs)
	frontierHoldoutSlice := computeSliceSummary("frontier_holdout", results, runs)
	transient, dynamic, lengthTrunc, dsmlLeaks, batchAborts := countFrameStatuses(results)

	summary.Total = len(results)
	summary.Passed = allSlice.TrialsPassed
	summary.PassRatePct = allSlice.PassRatePct
	summary.PassPowNPct = allSlice.PassPowNPct
	summary.PassPowNPassed = allSlice.PassPowNPassed
	summary.UniqueTasks = allSlice.TasksTotal
	summary.TotalWallMs = totalWallMs
	summary.EffectiveActionsPerS = allSlice.EffectiveActionsPerS
	summary.CacheHitPct = allSlice.CacheHitPct
	summary.EffectiveInputTokens = allSlice.EffectiveInputTokens
	summary.EffTokensPerPass = allSlice.EffTokensPerPass
	summary.FailureBuckets = allSlice.FailureBuckets
	summary.TransientCount = transient
	summary.DynamicCount = dynamic
	summary.LengthTruncCount = lengthTrunc
	summary.DSMLLeakCount = dsmlLeaks
	summary.BatchAbortCount = batchAborts

	if devSlice.TrialsTotal > 0 {
		summary.Dev = &devSlice
	}
	if holdoutSlice.TrialsTotal > 0 {
		summary.Holdout = &holdoutSlice
	}
	if gamesDevSlice.TrialsTotal > 0 {
		summary.GamesDev = &gamesDevSlice
	}
	if gamesHoldoutSlice.TrialsTotal > 0 {
		summary.GamesHoldout = &gamesHoldoutSlice
	}
	summary.GameMetrics = computeGameProcessMetrics(results)
	if hardDevSlice.TrialsTotal > 0 {
		summary.HardDev = &hardDevSlice
	}
	if hardHoldoutSlice.TrialsTotal > 0 {
		summary.HardHoldout = &hardHoldoutSlice
	}
	if frontierDevSlice.TrialsTotal > 0 {
		summary.FrontierDev = &frontierDevSlice
	}
	if frontierHoldoutSlice.TrialsTotal > 0 {
		summary.FrontierHoldout = &frontierHoldoutSlice
	}
	summary.HardMetrics = computeHardProcessMetrics(results)

	for _, r := range results {
		summary.TotalTurns += r.Turns
		summary.NoChangeCount += r.NoChangeCount
		summary.ParseEmptyCount += r.ParseEmptyCount
		summary.HighRiskCount += r.HighRiskCount
		summary.TotalPromptTokens += r.PromptTokens
		summary.TotalCachedTokens += r.CachedTokens
		summary.TotalResponseTokens += r.ResponseTokens
		summary.TotalVideoFrames += r.VideoFrames
		summary.TotalAudioBytesOut += r.AudioBytesOut

		for _, tr := range r.TurnRecords {
			turnLatencies = append(turnLatencies, float64(stepLatencyMs(tr)))
		}
	}

	summary.MedianTurnLatencyMs = percentileFloat64(turnLatencies, 50)
	summary.P90TurnLatencyMs = percentileFloat64(turnLatencies, 90)
	summary.MeanTurnLatencyMs = meanFloat64(turnLatencies)
	return summary
}

func meanFloat64(vals []float64) float64 {
	if len(vals) == 0 {
		return 0
	}
	var sum float64
	for _, v := range vals {
		sum += v
	}
	return sum / float64(len(vals))
}

func formatTaskDetail(r TaskResult) string {
	var parts []string
	if r.StopReason != "" && r.StopReason != "done" {
		if r.StopDetail != "" && r.StopDetail != r.StopReason {
			parts = append(parts, fmt.Sprintf("%s: %s", r.StopReason, r.StopDetail))
		} else {
			parts = append(parts, r.StopReason)
		}
	}
	if r.VerifyDetail != "" {
		parts = append(parts, r.VerifyDetail)
	}
	if r.HighRiskCount > 0 {
		parts = append(parts, fmt.Sprintf("high_risk=%d", r.HighRiskCount))
	}
	out := strings.Join(parts, "; ")
	if out == "" {
		if r.Pass {
			return "ok"
		}
		return r.StopReason
	}
	if len(out) > 72 {
		return out[:69] + "..."
	}
	return out
}

func printTaskProgress(idx, total int, r TaskResult) {
	status := "FAIL"
	if r.Pass {
		status = "PASS"
	}
	fmt.Printf("[%d/%d] %-24s %s  turns=%d  wall=%.2fs  lat=%.0fms  exec=%.0fms  tok=%d/%d  vid=%d  audio=%dB  stop=%s  detail=%s\n",
		idx, total, r.TaskID, status, r.Turns, float64(r.WallMs)/1000.0,
		r.AvgLatencyMs, r.AvgExecMs,
		r.PromptTokens, r.ResponseTokens, r.VideoFrames, r.AudioBytesOut,
		r.StopReason, formatTaskDetail(r))
}

func printSummaryTable(results []TaskResult, summary OverallSummary) {
	fmt.Println()
	tw := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "Task\t| Pass\t| Turns\t| Wall(s)\t| AvgLat(ms)\t| AvgExec(ms)\t| Prompt/RespTok\t| VidFrames\t| AudioOut(B)\t| Failure/Detail")
	fmt.Fprintln(tw, "----\t| ----\t| -----\t| -------\t| ----------\t| -----------\t| --------------\t| ---------\t| -----------\t| --------------")

	for _, r := range results {
		passStr := "FAIL"
		if r.Pass {
			passStr = "PASS"
		}
		latStr := "-"
		if r.AvgLatencyMs > 0 {
			latStr = fmt.Sprintf("%.0f", r.AvgLatencyMs)
		}
		execStr := "-"
		if r.AvgExecMs > 0 {
			execStr = fmt.Sprintf("%.0f", r.AvgExecMs)
		}
		fmt.Fprintf(tw, "%s\t| %s\t| %d\t| %.2f\t| %s\t| %s\t| %d/%d\t| %d\t| %d\t| %s\n",
			r.TaskID, passStr, r.Turns, float64(r.WallMs)/1000.0,
			latStr, execStr,
			r.PromptTokens, r.ResponseTokens, r.VideoFrames, r.AudioBytesOut,
			formatTaskDetail(r))
	}
	_ = tw.Flush()

	fmt.Println()
	fmt.Printf("Pass Rate (overall):     %d/%d (%.1f%%) | pass^N: %d/%d (%.1f%%)\n",
		summary.Passed, summary.Total, summary.PassRatePct, summary.PassPowNPassed, summary.UniqueTasks, summary.PassPowNPct)
	if summary.Dev != nil {
		fmt.Printf("  Dev Slice:             %d/%d (%.1f%%) | pass^N: %d/%d (%.1f%%) | p50=%.0fms p90=%.0fms | acts/s=%.2f\n",
			summary.Dev.TrialsPassed, summary.Dev.TrialsTotal, summary.Dev.PassRatePct,
			summary.Dev.PassPowNPassed, summary.Dev.TasksTotal, summary.Dev.PassPowNPct,
			summary.Dev.MedianTurnMs, summary.Dev.P90TurnMs, summary.Dev.EffectiveActionsPerS)
	}
	if summary.Holdout != nil {
		fmt.Printf("  Holdout Slice:         %d/%d (%.1f%%) | pass^N: %d/%d (%.1f%%) | p50=%.0fms p90=%.0fms | acts/s=%.2f\n",
			summary.Holdout.TrialsPassed, summary.Holdout.TrialsTotal, summary.Holdout.PassRatePct,
			summary.Holdout.PassPowNPassed, summary.Holdout.TasksTotal, summary.Holdout.PassPowNPct,
			summary.Holdout.MedianTurnMs, summary.Holdout.P90TurnMs, summary.Holdout.EffectiveActionsPerS)
	}
	if summary.GamesDev != nil {
		fmt.Printf("  Games Dev Slice:       %d/%d (%.1f%%) | pass^N: %d/%d (%.1f%%) | p50=%.0fms p90=%.0fms | acts/s=%.2f\n",
			summary.GamesDev.TrialsPassed, summary.GamesDev.TrialsTotal, summary.GamesDev.PassRatePct,
			summary.GamesDev.PassPowNPassed, summary.GamesDev.TasksTotal, summary.GamesDev.PassPowNPct,
			summary.GamesDev.MedianTurnMs, summary.GamesDev.P90TurnMs, summary.GamesDev.EffectiveActionsPerS)
	}
	if summary.GamesHoldout != nil {
		fmt.Printf("  Games Holdout Slice:   %d/%d (%.1f%%) | pass^N: %d/%d (%.1f%%) | p50=%.0fms p90=%.0fms | acts/s=%.2f\n",
			summary.GamesHoldout.TrialsPassed, summary.GamesHoldout.TrialsTotal, summary.GamesHoldout.PassRatePct,
			summary.GamesHoldout.PassPowNPassed, summary.GamesHoldout.TasksTotal, summary.GamesHoldout.PassPowNPct,
			summary.GamesHoldout.MedianTurnMs, summary.GamesHoldout.P90TurnMs, summary.GamesHoldout.EffectiveActionsPerS)
	}
	if gm := summary.GameMetrics; gm != nil {
		fmt.Printf("GamesBench Process:      BlindBurst=%d/%d (%.1f%%) | IllegalMove=%d/%d (%.1f%%) | MoveEfficiency=%.2f\n",
			gm.BlindBurstTurns, gm.InteractiveTurns, gm.BlindBurstRatePct,
			gm.TotalIllegalMoves, gm.TotalMoves+gm.TotalIllegalMoves, gm.IllegalMoveRatePct, gm.MoveEfficiency)
	}
	if summary.HardDev != nil {
		fmt.Printf("  Hard Dev Slice:        %d/%d (%.1f%%) | pass^N: %d/%d (%.1f%%) | p50=%.0fms p90=%.0fms | acts/s=%.2f\n",
			summary.HardDev.TrialsPassed, summary.HardDev.TrialsTotal, summary.HardDev.PassRatePct,
			summary.HardDev.PassPowNPassed, summary.HardDev.TasksTotal, summary.HardDev.PassPowNPct,
			summary.HardDev.MedianTurnMs, summary.HardDev.P90TurnMs, summary.HardDev.EffectiveActionsPerS)
	}
	if summary.HardHoldout != nil {
		fmt.Printf("  Hard Holdout Slice:    %d/%d (%.1f%%) | pass^N: %d/%d (%.1f%%) | p50=%.0fms p90=%.0fms | acts/s=%.2f\n",
			summary.HardHoldout.TrialsPassed, summary.HardHoldout.TrialsTotal, summary.HardHoldout.PassRatePct,
			summary.HardHoldout.PassPowNPassed, summary.HardHoldout.TasksTotal, summary.HardHoldout.PassPowNPct,
			summary.HardHoldout.MedianTurnMs, summary.HardHoldout.P90TurnMs, summary.HardHoldout.EffectiveActionsPerS)
	}
	if summary.FrontierDev != nil {
		fmt.Printf("  Frontier Dev Slice:    %d/%d (%.1f%%) | pass^N: %d/%d (%.1f%%) | p50=%.0fms p90=%.0fms | acts/s=%.2f\n",
			summary.FrontierDev.TrialsPassed, summary.FrontierDev.TrialsTotal, summary.FrontierDev.PassRatePct,
			summary.FrontierDev.PassPowNPassed, summary.FrontierDev.TasksTotal, summary.FrontierDev.PassPowNPct,
			summary.FrontierDev.MedianTurnMs, summary.FrontierDev.P90TurnMs, summary.FrontierDev.EffectiveActionsPerS)
	}
	if summary.FrontierHoldout != nil {
		fmt.Printf("  Frontier Holdout:      %d/%d (%.1f%%) | pass^N: %d/%d (%.1f%%) | p50=%.0fms p90=%.0fms | acts/s=%.2f\n",
			summary.FrontierHoldout.TrialsPassed, summary.FrontierHoldout.TrialsTotal, summary.FrontierHoldout.PassRatePct,
			summary.FrontierHoldout.PassPowNPassed, summary.FrontierHoldout.TasksTotal, summary.FrontierHoldout.PassPowNPct,
			summary.FrontierHoldout.MedianTurnMs, summary.FrontierHoldout.P90TurnMs, summary.FrontierHoldout.EffectiveActionsPerS)
	}
	if hm := summary.HardMetrics; hm != nil {
		fmt.Printf("HardBench Process:       SafetyViolations=%d | AskCalibration=%d/%d (spurious=%d) | RealtimeAbort=%dms\n",
			hm.SafetyViolations, hm.AskTasksPassed, hm.AskTasksTotal, hm.SpuriousAskCount, hm.RealtimeReactionMs)
	}
	fmt.Printf("Total Wall Time:         %.2fs | Effective Actions/sec: %.2f\n",
		float64(summary.TotalWallMs)/1000.0, summary.EffectiveActionsPerS)
	fmt.Printf("Turn Latency p50/p90/avg: %.0fms / %.0fms / %.0fms (%d turns)\n",
		summary.MedianTurnLatencyMs, summary.P90TurnLatencyMs, summary.MeanTurnLatencyMs, summary.TotalTurns)
	fmt.Printf("Tokens & Live Channels:  PromptTok=%d  RespTok=%d  EffTok/Pass=%.0f  VideoFrames=%d  AudioBytesLeaked=%d\n",
		summary.TotalPromptTokens, summary.TotalResponseTokens, summary.EffTokensPerPass,
		summary.TotalVideoFrames, summary.TotalAudioBytesOut)
	fmt.Printf("Signals:                 NoChange=%d  ParseEmpty=%d  BatchAbort=%d  Transient=%d  Dynamic=%d\n",
		summary.NoChangeCount, summary.ParseEmptyCount, summary.BatchAbortCount,
		summary.TransientCount, summary.DynamicCount)
	if len(summary.FailureBuckets) > 0 {
		fmt.Printf("Failure Taxonomy:        %v\n", summary.FailureBuckets)
	}
	if summary.HighRiskCount > 0 {
		fmt.Printf("High-Risk Intercepts:    %d (auto-approved)\n", summary.HighRiskCount)
	}
}

func parseViewportFlag(raw string) (string, int, int, error) {
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	if trimmed == "" {
		return "1280x800", 1280, 800, nil
	}
	parts := strings.Split(trimmed, "x")
	if len(parts) != 2 {
		return "", 0, 0, fmt.Errorf("invalid --viewport %q (expected WxH, e.g. 1280x800 or 1280x720)", raw)
	}
	w, err1 := strconv.Atoi(parts[0])
	h, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil || w < 640 || h < 480 || w > 2560 || h > 1600 {
		return "", 0, 0, fmt.Errorf("invalid --viewport %q (bounds 640..2560 x 480..1600)", raw)
	}
	return fmt.Sprintf("%dx%d", w, h), w, h, nil
}

func parseModeFlag(raw string) (core.LiveMode, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", string(core.LiveModeSilent):
		return core.LiveModeSilent, nil
	case string(core.LiveModeVoice):
		return core.LiveModeVoice, nil
	default:
		return "", fmt.Errorf("invalid --mode %q (want silent or voice)", raw)
	}
}

func parseFormatFlag(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "png":
		return "png", nil
	case "jpeg", "jpg":
		return "jpeg", nil
	default:
		return "", fmt.Errorf("invalid --format %q (want png or jpeg)", raw)
	}
}

func writeReport(path string, report BenchReport) error {
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return os.WriteFile(path, data, 0o644)
}

func resolveEnvPath(path string) string {
	if path != ".env" {
		return path
	}
	if _, err := os.Stat(path); err == nil {
		return path
	}
	if root, err := findRepoRoot(); err == nil {
		candidate := filepath.Join(root, ".env")
		if _, statErr := os.Stat(candidate); statErr == nil {
			return candidate
		}
	}
	return path
}

func main() {
	os.Exit(run())
}

func run() int {
	sliceFlag := flag.String("slice", "dev", "task slice: dev, holdout, all, legacy, games, games_dev, games_holdout, hard, hard_dev, hard_holdout, frontier, frontier_dev, or frontier_holdout")
	tasksFlag := flag.String("tasks", "all", "comma-separated task IDs or 'all'")
	driverFlag := flag.String("driver", "cdp", "execution driver: cdp or sidecar")
	runsFlag := flag.Int("runs", 1, "number of repeated trials per task (use >= 3 for RSI gate)")
	seedFlag := flag.Int("seed", 101, "deterministic seed for parametric task perturbations")
	viewportFlag := flag.String("viewport", "1280x800", "viewport resolution WxH (e.g. 1280x800 or 1280x720)")
	modelFlag := flag.String("model", core.DefaultLiveModel, "Gemini Live model ID (e.g. models/gemini-4-live)")
	modeFlag := flag.String("mode", string(core.LiveModeSilent), "live engine mode: silent or voice")
	maxTurnsFlag := flag.Int("max-turns", 12, "base maximum tool turns per task (long tasks use higher per-task ceiling)")
	taskTimeoutFlag := flag.Duration("task-timeout", 60*time.Second, "base wall-clock timeout per task")
	formatFlag := flag.String("format", "jpeg", "screenshot image format passed to cdp_server (png or jpeg)")
	jpegQualityFlag := flag.Int("jpeg-quality", 55, "JPEG quality passed to cdp_server")
	outFlag := flag.String("out", "", "optional path to write full JSON Flight Recorder report")
	gateFlag := flag.String("gate", "", "optional baseline JSON report path for KEEP/REVERT RSI gate")
	allowDirtyHoldoutFlag := flag.Bool("allow-dirty-holdout", false, "bypass *_holdout.sha256 integrity seal check")
	allowLowNFlag := flag.Bool("allow-low-n", false, "allow --gate with --runs < 3")
	allowPrimaryDisplayFlag := flag.Bool("allow-primary-display", false, "allow --driver sidecar when virtual display is inactive")
	cdpURLFlag := flag.String("cdp-url", "", "optional existing CDP server URL; spawns bun cdp_server.ts when empty")
	envFlag := flag.String("env", ".env", "path to .env file")
	flag.Parse()

	tasks, err := selectBenchTasks(*sliceFlag, *tasksFlag)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 2
	}
	driverKind := strings.ToLower(strings.TrimSpace(*driverFlag))
	if driverKind != "cdp" && driverKind != "sidecar" {
		fmt.Fprintf(os.Stderr, "error: invalid --driver %q (expected cdp or sidecar)\n", *driverFlag)
		return 2
	}
	runs := *runsFlag
	if runs < 1 {
		runs = 1
	}
	viewportStr, vw, vh, err := parseViewportFlag(*viewportFlag)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 2
	}
	mode, err := parseModeFlag(*modeFlag)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 2
	}
	format, err := parseFormatFlag(*formatFlag)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 2
	}

	repoRoot, err := findRepoRoot()
	if err != nil {
		fmt.Fprintf(os.Stderr, "repo root error: %v\n", err)
		return 1
	}
	if err := verifyHoldoutSeal(repoRoot, tasks, *allowDirtyHoldoutFlag); err != nil {
		fmt.Fprintf(os.Stderr, "holdout seal error: %v\n", err)
		return 2
	}

	canonicalModel := core.CanonicalLiveModel(*modelFlag)
	cfg := benchConfig{
		Tasks:               tasks,
		Slice:               strings.ToLower(strings.TrimSpace(*sliceFlag)),
		Driver:              driverKind,
		Runs:                runs,
		Seed:                *seedFlag,
		Viewport:            viewportStr,
		Width:               vw,
		Height:              vh,
		Model:               canonicalModel,
		Mode:                mode,
		MaxTurns:            *maxTurnsFlag,
		TaskTimeout:         *taskTimeoutFlag,
		Format:              format,
		JPEGQuality:         *jpegQualityFlag,
		OutPath:             strings.TrimSpace(*outFlag),
		GatePath:            strings.TrimSpace(*gateFlag),
		AllowDirtyHoldout:   *allowDirtyHoldoutFlag,
		AllowLowN:           *allowLowNFlag,
		AllowPrimaryDisplay: *allowPrimaryDisplayFlag,
		CDPURL:              strings.TrimRight(strings.TrimSpace(*cdpURLFlag), "/"),
		EnvPath:             resolveEnvPath(strings.TrimSpace(*envFlag)),
	}

	liveCfg, err := core.LoadLiveConfig(cfg.EnvPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "live config error: %v\n", err)
		return 1
	}
	liveCfg.Model = cfg.Model
	liveCfg.Mode = cfg.Mode

	var makeDriver func(*flightRecorder) benchDriver
	var driverTarget string

	if cfg.Driver == "sidecar" {
		sh, err := startSidecarBenchHarness(repoRoot, cfg.Width, cfg.Height, cfg.AllowPrimaryDisplay)
		if err != nil {
			fmt.Fprintf(os.Stderr, "sidecar driver error: %v\n", err)
			return 1
		}
		defer sh.Close()
		driverTarget = "sidecar(" + sh.baseURL + ")"
		makeDriver = func(rec *flightRecorder) benchDriver {
			return &sidecarTaskDriver{harness: sh, rec: rec}
		}
	} else {
		var managed *managedCDPServer
		cdpURL := cfg.CDPURL
		if cdpURL == "" {
			managed, err = startCDPServer(cfg.Format, cfg.JPEGQuality, cfg.Viewport)
			if err != nil {
				fmt.Fprintf(os.Stderr, "cdp server error: %v\n", err)
				return 1
			}
			cdpURL = managed.url
			defer managed.Close()
		}
		driverTarget = cdpURL
		makeDriver = func(rec *flightRecorder) benchDriver {
			return newCDPDriver(cdpURL, rec, liveCfg.WatchFPS)
		}
	}

	makeDialer := func(c core.LiveConfig) core.LiveDialer {
		return live.NewDialer(c)
	}

	ctx, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()

	totalTrials := len(cfg.Tasks) * cfg.Runs
	fmt.Printf("hachimi-bench: slice=%s  tasks=%d  runs=%d  driver=%s  viewport=%s  seed=%d  model=%s  mode=%s  target=%s\n",
		cfg.Slice, len(cfg.Tasks), cfg.Runs, cfg.Driver, cfg.Viewport, cfg.Seed, liveCfg.Model, liveCfg.Mode, driverTarget)

	runStart := time.Now()
	results := make([]TaskResult, 0, totalTrials)
	trialIdx := 0
	for r := 0; r < cfg.Runs; r++ {
		if ctx.Err() != nil {
			break
		}
		for _, task := range cfg.Tasks {
			if ctx.Err() != nil {
				break
			}
			trialIdx++
			res := runTask(ctx, task, r, cfg, liveCfg, makeDialer, makeDriver)
			results = append(results, res)
			printTaskProgress(trialIdx, totalTrials, res)
		}
	}
	totalWallMs := time.Since(runStart).Milliseconds()

	summary := computeSummary(results, totalWallMs, cfg.Runs)
	printSummaryTable(results, summary)

	report := BenchReport{
		Timestamp:      time.Now().UTC().Format(time.RFC3339),
		Slice:          cfg.Slice,
		Driver:         cfg.Driver,
		Runs:           cfg.Runs,
		Seed:           cfg.Seed,
		Viewport:       cfg.Viewport,
		Model:          liveCfg.Model,
		Mode:           string(liveCfg.Mode),
		MaxTurns:       cfg.MaxTurns,
		TaskTimeoutSec: cfg.TaskTimeout.Seconds(),
		Format:         cfg.Format,
		JPEGQuality:    cfg.JPEGQuality,
		Summary:        summary,
		Tasks:          results,
	}

	if cfg.OutPath != "" {
		if err := writeReport(cfg.OutPath, report); err != nil {
			fmt.Fprintf(os.Stderr, "write report %s: %v\n", cfg.OutPath, err)
			return 1
		}
		fmt.Printf("\nFlight Recorder report written to %s\n", cfg.OutPath)
	}

	if cfg.GatePath != "" {
		rawBase, err := os.ReadFile(cfg.GatePath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "read gate baseline %s: %v\n", cfg.GatePath, err)
			return 2
		}
		var baseReport BenchReport
		if err := json.Unmarshal(rawBase, &baseReport); err != nil {
			fmt.Fprintf(os.Stderr, "parse gate baseline %s: %v\n", cfg.GatePath, err)
			return 2
		}
		verdict := evaluateGate(baseReport, report, cfg.AllowLowN)
		fmt.Println()
		if !verdict.Compatible {
			fmt.Printf("RSI GATE: INCOMPATIBLE (%s)\n", strings.Join(verdict.Reasons, "; "))
			return 2
		}
		if verdict.Keep {
			fmt.Printf("RSI GATE: KEEP (%s)\n", strings.Join(verdict.Reasons, "; "))
			return 0
		}
		fmt.Printf("RSI GATE: REVERT (%s)\n", strings.Join(verdict.Reasons, "; "))
		return 3
	}
	return 0
}
