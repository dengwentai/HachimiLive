package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"hachimi/internal/core"
)

const maxRetainedTraceSessions = 20

type traceElementHit struct {
	X           int    `json:"x"`
	Y           int    `json:"y"`
	Found       bool   `json:"found"`
	Role        string `json:"role,omitempty"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	Err         string `json:"err,omitempty"`
}

type traceTurnEntry struct {
	Timestamp        string           `json:"timestamp"`
	Turn             int              `json:"turn"`
	OrchestratorTurn int              `json:"orchestrator_turn,omitempty"`
	ChunkID          uint64           `json:"chunk_id,omitempty"`
	Kind             string           `json:"kind"`
	Model            string           `json:"model,omitempty"`
	LiveMode         string           `json:"live_mode,omitempty"`
	Actions          []string         `json:"actions,omitempty"`
	Approved         bool             `json:"approved,omitempty"`
	ExecutedCount    int              `json:"executed_count,omitempty"`
	ExecMs           int64            `json:"exec_ms,omitempty"`
	LayerUsed        string           `json:"layer_used,omitempty"`
	FrameStatus      string           `json:"frame_status,omitempty"`
	DiffRatio        float64          `json:"diff_ratio,omitempty"`
	ZoomBox          *core.NormBox    `json:"zoom_box,omitempty"`
	AbortedReason    string           `json:"aborted_reason,omitempty"`
	ElementHit       *traceElementHit `json:"element_hit,omitempty"`
	InFrame          string           `json:"in_frame,omitempty"`
	OutFrame         string           `json:"out_frame,omitempty"`
	Err              string           `json:"err,omitempty"`
}

type traceEventEntry struct {
	Timestamp string                 `json:"timestamp"`
	Event     core.OrchestratorEvent `json:"event"`
}

type sessionTraceRecorder struct {
	mu               sync.Mutex
	dir              string
	sessionsDir      string
	logFile          *os.File
	eventsFile       *os.File
	dirReady         bool
	turnSeq          int
	orchestratorTurn int
	latestModel      string
	latestMode       string
	lastCapturedJPEG []byte
	pendingHit       *traceElementHit
	closed           bool
}

func defaultSessionsRoot() (string, error) {
	if runtime.GOOS == "darwin" {
		home, err := os.UserHomeDir()
		if err == nil && strings.TrimSpace(home) != "" {
			return filepath.Join(home, "Library", "Logs", "HachimiLive", "sessions"), nil
		}
	}
	cacheDir, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(cacheDir, "HachimiLive", "sessions"), nil
}

func isTraceDisabled(val string) bool {
	switch strings.ToLower(strings.TrimSpace(val)) {
	case "off", "0", "false", "none", "disabled":
		return true
	default:
		return false
	}
}

func resolveTraceDir(flagVal, envVal string) (dir string, sessionsRoot string) {
	if explicit := strings.TrimSpace(flagVal); explicit != "" {
		if isTraceDisabled(explicit) {
			return "", ""
		}
		return explicit, ""
	}
	var root string
	if env := strings.TrimSpace(envVal); env != "" {
		if isTraceDisabled(env) {
			return "", ""
		}
		root = env
	} else {
		var err error
		root, err = defaultSessionsRoot()
		if err != nil || strings.TrimSpace(root) == "" {
			return "", ""
		}
	}
	name := time.Now().Format("20060102-150405")
	candidate := filepath.Join(root, name)
	if _, statErr := os.Stat(candidate); statErr == nil {
		candidate = filepath.Join(root, fmt.Sprintf("%s-%d", name, os.Getpid()))
	}
	return candidate, root
}

func pruneOldSessions(sessionsRoot string, keep int) {
	if strings.TrimSpace(sessionsRoot) == "" || keep <= 0 {
		return
	}
	entries, err := os.ReadDir(sessionsRoot)
	if err != nil {
		return
	}
	var dirs []string
	for _, entry := range entries {
		if entry.IsDir() {
			dirs = append(dirs, entry.Name())
		}
	}
	if len(dirs) <= keep {
		return
	}
	sort.Strings(dirs)
	for _, old := range dirs[:len(dirs)-keep] {
		_ = os.RemoveAll(filepath.Join(sessionsRoot, old))
	}
}

func newSessionTraceRecorder(dir string, sessionsRoot ...string) *sessionTraceRecorder {
	trimmed := strings.TrimSpace(dir)
	if trimmed == "" {
		return nil
	}
	var root string
	if len(sessionsRoot) > 0 {
		root = strings.TrimSpace(sessionsRoot[0])
	}
	return &sessionTraceRecorder{
		dir:         trimmed,
		sessionsDir: root,
	}
}

func (r *sessionTraceRecorder) Dir() string {
	if r == nil {
		return ""
	}
	return r.dir
}

func (r *sessionTraceRecorder) ensureDirLocked() bool {
	if r.dirReady {
		return true
	}
	if err := os.MkdirAll(r.dir, 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "[hachimi-trace] create dir %q: %v\n", r.dir, err)
		return false
	}
	r.dirReady = true
	if r.sessionsDir != "" {
		_ = os.WriteFile(filepath.Join(r.sessionsDir, "latest.txt"), []byte(filepath.Base(r.dir)+"\n"), 0o644)
		pruneOldSessions(r.sessionsDir, maxRetainedTraceSessions)
	}
	return true
}

func (r *sessionTraceRecorder) ensureTraceFileLocked() bool {
	if r.logFile != nil {
		return true
	}
	if !r.ensureDirLocked() {
		return false
	}
	logPath := filepath.Join(r.dir, "trace.jsonl")
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[hachimi-trace] open %q: %v\n", logPath, err)
		return false
	}
	r.logFile = f
	return true
}

func (r *sessionTraceRecorder) ensureEventsFileLocked() bool {
	if r.eventsFile != nil {
		return true
	}
	if !r.ensureDirLocked() {
		return false
	}
	eventsPath := filepath.Join(r.dir, "events.jsonl")
	f, err := os.OpenFile(eventsPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[hachimi-trace] open %q: %v\n", eventsPath, err)
		return false
	}
	r.eventsFile = f
	return true
}

func (r *sessionTraceRecorder) WrapActionDriver(inner core.ActionDriver) core.ActionDriver {
	if r == nil || inner == nil {
		return inner
	}
	return &tracedActionDriver{
		recorder: r,
		inner:    inner,
	}
}

func (r *sessionTraceRecorder) RecordEvent(ev core.OrchestratorEvent) {
	if r == nil || strings.EqualFold(ev.Type, "portal_cursor") {
		return
	}
	ev.AudioPCM24kB64 = ""

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	if ev.Turn > 0 {
		r.orchestratorTurn = ev.Turn
	}
	if ev.Model != "" {
		r.latestModel = ev.Model
	}
	if ev.LiveMode != "" {
		r.latestMode = string(ev.LiveMode)
	}
	if !r.ensureEventsFileLocked() {
		return
	}
	rec := traceEventEntry{
		Timestamp: time.Now().UTC().Format(time.RFC3339Nano),
		Event:     ev,
	}
	line, err := json.Marshal(rec)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[hachimi-trace] marshal event %s: %v\n", ev.Type, err)
		return
	}
	line = append(line, '\n')
	if _, err := r.eventsFile.Write(line); err != nil {
		fmt.Fprintf(os.Stderr, "[hachimi-trace] write events.jsonl: %v\n", err)
	}
}

func (r *sessionTraceRecorder) Close() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	if r.pendingHit != nil {
		r.turnSeq++
		r.appendTurnLocked(&traceTurnEntry{
			Timestamp:        time.Now().UTC().Format(time.RFC3339Nano),
			Turn:             r.turnSeq,
			OrchestratorTurn: r.orchestratorTurn,
			Kind:             "element_probe",
			Model:            r.latestModel,
			LiveMode:         r.latestMode,
			ElementHit:       r.pendingHit,
		})
		r.pendingHit = nil
	}
	r.closed = true
	if r.logFile != nil {
		_ = r.logFile.Close()
		r.logFile = nil
	}
	if r.eventsFile != nil {
		_ = r.eventsFile.Close()
		r.eventsFile = nil
	}
}

func (r *sessionTraceRecorder) recordCapture(mode string, zoomBox *core.NormBox, bundle core.FrameBundle, capErr error) {
	frame := lastNonEmptyFrame(bundle.PNGs)

	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return
	}
	if mode != "zoom" {
		if len(frame) > 0 {
			copied := make([]byte, len(frame))
			copy(copied, frame)
			r.lastCapturedJPEG = copied
		}
		r.mu.Unlock()
		return
	}

	r.turnSeq++
	turn := r.turnSeq
	entry := &traceTurnEntry{
		Timestamp:        time.Now().UTC().Format(time.RFC3339Nano),
		Turn:             turn,
		OrchestratorTurn: r.orchestratorTurn,
		Kind:             "zoom_capture",
		Model:            r.latestModel,
		LiveMode:         r.latestMode,
		FrameStatus:      string(bundle.Status),
		ZoomBox:          zoomBox,
	}
	if capErr != nil {
		entry.Err = capErr.Error()
	}
	var outName string
	ready := r.ensureDirLocked()
	if ready && len(frame) > 0 {
		outName = fmt.Sprintf("turn_%04d_zoom.jpg", turn)
		entry.OutFrame = outName
	}
	r.appendTurnLocked(entry)
	r.mu.Unlock()

	if outName != "" {
		r.writeFrameFile(outName, frame)
	}
}

func (r *sessionTraceRecorder) recordExecuteChunk(req core.ExecuteChunkRequest, res core.ChunkResult, execMs int64, execErr error) {
	outJPEG := lastNonEmptyFrame(res.Frame.PNGs)

	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return
	}
	r.turnSeq++
	turn := r.turnSeq
	inJPEG := r.lastCapturedJPEG
	if len(outJPEG) > 0 {
		copied := make([]byte, len(outJPEG))
		copy(copied, outJPEG)
		r.lastCapturedJPEG = copied
	}
	hit := r.pendingHit
	r.pendingHit = nil

	ready := r.ensureDirLocked()
	var inName, outName string
	if ready && len(inJPEG) > 0 {
		inName = fmt.Sprintf("turn_%04d_in.jpg", turn)
	}
	if ready && len(outJPEG) > 0 {
		outName = fmt.Sprintf("turn_%04d_out.jpg", turn)
	}

	entry := &traceTurnEntry{
		Timestamp:        time.Now().UTC().Format(time.RFC3339Nano),
		Turn:             turn,
		OrchestratorTurn: r.orchestratorTurn,
		ChunkID:          req.ChunkID,
		Kind:             "execute_chunk",
		Model:            r.latestModel,
		LiveMode:         r.latestMode,
		Actions:          formatTraceActionLines(req.Actions),
		Approved:         req.Approved,
		ExecutedCount:    res.ExecutedCount,
		ExecMs:           execMs,
		LayerUsed:        res.LayerUsed,
		FrameStatus:      string(res.Frame.Status),
		DiffRatio:        res.Frame.DiffRatio,
		AbortedReason:    res.AbortedReason,
		ElementHit:       hit,
		InFrame:          inName,
		OutFrame:         outName,
	}
	if execErr != nil {
		entry.Err = execErr.Error()
	}
	r.appendTurnLocked(entry)
	r.mu.Unlock()

	if inName != "" {
		r.writeFrameFile(inName, inJPEG)
	}
	if outName != "" {
		r.writeFrameFile(outName, outJPEG)
	}
}

func (r *sessionTraceRecorder) recordElementHit(x, y int, elem core.ElementInfo, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	hit := &traceElementHit{
		X:           x,
		Y:           y,
		Found:       elem.Found,
		Role:        elem.Role,
		Title:       elem.Title,
		Description: elem.Description,
	}
	if err != nil {
		hit.Err = err.Error()
	}
	r.pendingHit = hit
}

func (r *sessionTraceRecorder) writeFrameFile(name string, data []byte) {
	path := filepath.Join(r.dir, name)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "[hachimi-trace] write %s: %v\n", name, err)
	}
}

func (r *sessionTraceRecorder) appendTurnLocked(entry *traceTurnEntry) {
	if entry == nil || !r.ensureTraceFileLocked() {
		return
	}
	line, err := json.Marshal(entry)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[hachimi-trace] marshal turn %d: %v\n", entry.Turn, err)
		return
	}
	line = append(line, '\n')
	if _, err := r.logFile.Write(line); err != nil {
		fmt.Fprintf(os.Stderr, "[hachimi-trace] write trace.jsonl: %v\n", err)
	}
}

type tracedActionDriver struct {
	recorder *sessionTraceRecorder
	inner    core.ActionDriver
}

var (
	_ core.ActionDriver       = (*tracedActionDriver)(nil)
	_ core.WindowController   = (*tracedActionDriver)(nil)
	_ core.AXSnapshotProvider = (*tracedActionDriver)(nil)
)

func (d *tracedActionDriver) Capture(ctx context.Context, mode string, zoomBox *core.NormBox) (core.FrameBundle, error) {
	bundle, err := d.inner.Capture(ctx, mode, zoomBox)
	d.recorder.recordCapture(mode, zoomBox, bundle, err)
	return bundle, err
}

func (d *tracedActionDriver) ExecuteChunk(ctx context.Context, req core.ExecuteChunkRequest) (core.ChunkResult, error) {
	start := time.Now()
	res, err := d.inner.ExecuteChunk(ctx, req)
	execMs := time.Since(start).Milliseconds()
	if req.SkipSettle && err == nil {
		return res, nil
	}
	d.recorder.recordExecuteChunk(req, res, execMs, err)
	return res, err
}

func (d *tracedActionDriver) CancelChunk(ctx context.Context, chunkID uint64) error {
	return d.inner.CancelChunk(ctx, chunkID)
}

func (d *tracedActionDriver) GetElementAt(ctx context.Context, x, y int) (core.ElementInfo, error) {
	elem, err := d.inner.GetElementAt(ctx, x, y)
	d.recorder.recordElementHit(x, y, elem, err)
	return elem, err
}

func (d *tracedActionDriver) ListWindowSummaries(ctx context.Context) ([]core.WindowSummary, error) {
	if wc, ok := d.inner.(core.WindowController); ok {
		return wc.ListWindowSummaries(ctx)
	}
	return nil, errors.New("window control unsupported")
}

func (d *tracedActionDriver) MoveWindowToVirtual(ctx context.Context, windowID uint32) error {
	if wc, ok := d.inner.(core.WindowController); ok {
		return wc.MoveWindowToVirtual(ctx, windowID)
	}
	return errors.New("window control unsupported")
}

func (d *tracedActionDriver) LaunchApp(ctx context.Context, appName string) (string, error) {
	if wc, ok := d.inner.(core.WindowController); ok {
		return wc.LaunchApp(ctx, appName)
	}
	return "", errors.New("window control unsupported")
}

func (d *tracedActionDriver) CaptureAXSnapshot(ctx context.Context) (core.AXSnapshot, error) {
	if p, ok := d.inner.(core.AXSnapshotProvider); ok {
		return p.CaptureAXSnapshot(ctx)
	}
	return core.AXSnapshot{}, errors.New("ax snapshot unsupported")
}

func formatTraceActionLines(actions []core.Action) []string {
	lines := make([]string, 0, len(actions))
	for _, act := range actions {
		lines = append(lines, act.DSLLine())
	}
	return lines
}

func lastNonEmptyFrame(frames [][]byte) []byte {
	for i := len(frames) - 1; i >= 0; i-- {
		if len(frames[i]) > 0 {
			return frames[i]
		}
	}
	return nil
}
