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
	InferLatencyMs   int64            `json:"infer_latency_ms,omitempty"`
	ExecMs           int64            `json:"exec_ms,omitempty"`
	LayerUsed        string           `json:"layer_used,omitempty"`
	FrameStatus      string           `json:"frame_status,omitempty"`
	DiffRatio        float64          `json:"diff_ratio,omitempty"`
	ZoomBox          *core.NormBox    `json:"zoom_box,omitempty"`
	AbortedReason    string           `json:"aborted_reason,omitempty"`
	ElementHit       *traceElementHit `json:"element_hit,omitempty"`
	InFrame          string           `json:"in_frame,omitempty"`
	OutFrame         string           `json:"out_frame,omitempty"`
	AXFile           string           `json:"ax_file,omitempty"`
	Err              string           `json:"err,omitempty"`
}

type traceEventEntry struct {
	Timestamp string                 `json:"timestamp"`
	Event     core.OrchestratorEvent `json:"event"`
}

type pendingVoiceTranscript struct {
	role      string
	startedAt time.Time
	text      string
}

type sessionTraceRecorder struct {
	mu               sync.Mutex
	dir              string
	sessionsDir      string
	logFile          *os.File
	eventsFile       *os.File
	transcriptFile   *os.File
	dirReady         bool
	turnSeq          int
	orchestratorTurn int
	latestModel      string
	latestMode       string
	latestNote       string
	latestNoteTurn   int
	latestInferMs    int64
	lastCapturedJPEG []byte
	lastAXLines      string
	pendingHit       *traceElementHit
	pendingVoice     *pendingVoiceTranscript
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

func (r *sessionTraceRecorder) ensureTranscriptFileLocked() bool {
	if r.transcriptFile != nil {
		return true
	}
	if !r.ensureDirLocked() {
		return false
	}
	mdPath := filepath.Join(r.dir, "transcript.md")
	isNew := false
	if _, err := os.Stat(mdPath); os.IsNotExist(err) {
		isNew = true
	}
	f, err := os.OpenFile(mdPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[hachimi-trace] open %q: %v\n", mdPath, err)
		return false
	}
	r.transcriptFile = f
	if isNew {
		model := r.latestModel
		if model == "" {
			model = core.DefaultLiveModel
		}
		header := fmt.Sprintf("# HachimiLive Session Transcript\n\n- Started: `%s`\n- Model: `%s`\n- Directory: `%s`\n\n",
			time.Now().Format(time.RFC3339), model, filepath.Base(r.dir))
		_, _ = r.transcriptFile.WriteString(header)
	}
	return true
}

func (r *sessionTraceRecorder) writeTranscriptBlockLocked(block string) {
	if block == "" || !r.ensureTranscriptFileLocked() {
		return
	}
	_, _ = r.transcriptFile.WriteString(block)
}

func mergeStreamingText(prev, next string) string {
	p := strings.TrimSpace(prev)
	n := strings.TrimSpace(next)
	if p == "" {
		return n
	}
	if n == "" {
		return p
	}
	if strings.HasPrefix(n, p) && len(n) >= len(p) {
		return n
	}
	firstRune := rune(n[0])
	if strings.ContainsRune(".,!?;:%)]}'", firstRune) || strings.HasSuffix(p, "-") || strings.HasSuffix(p, "/") {
		return p + n
	}
	return p + " " + n
}

func (r *sessionTraceRecorder) flushPendingVoiceLocked() {
	if r.pendingVoice == nil {
		return
	}
	pv := r.pendingVoice
	r.pendingVoice = nil
	clean := strings.TrimSpace(pv.text)
	if clean == "" {
		return
	}
	label := "AI (voice)"
	if pv.role == "user" {
		label = "User (voice)"
	}
	r.writeTranscriptBlockLocked(fmt.Sprintf("## [%s] %s\n\n%s\n\n",
		pv.startedAt.Format("15:04:05.000"), label, clean))
}

func (r *sessionTraceRecorder) appendVoiceChunkLocked(role, chunk string, now time.Time) {
	clean := strings.TrimSpace(chunk)
	if clean == "" {
		return
	}
	if r.pendingVoice != nil && r.pendingVoice.role == role {
		r.pendingVoice.text = mergeStreamingText(r.pendingVoice.text, clean)
		return
	}
	r.flushPendingVoiceLocked()
	r.pendingVoice = &pendingVoiceTranscript{
		role:      role,
		startedAt: now,
		text:      clean,
	}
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
	now := time.Now()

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
	if ev.LatencyMs > 0 {
		r.latestInferMs = ev.LatencyMs
	}
	if note := strings.TrimSpace(ev.Note); note != "" {
		r.latestNote = note
		r.latestNoteTurn = ev.Turn
	}

	if r.ensureEventsFileLocked() {
		rec := traceEventEntry{
			Timestamp: now.UTC().Format(time.RFC3339Nano),
			Event:     ev,
		}
		if line, err := json.Marshal(rec); err == nil {
			line = append(line, '\n')
			_, _ = r.eventsFile.Write(line)
		}
	}

	ts := now.Format("15:04:05.000")
	switch strings.ToLower(strings.TrimSpace(ev.Type)) {
	case "voice_user":
		r.appendVoiceChunkLocked("user", ev.Message, now)
	case "voice_agent":
		r.appendVoiceChunkLocked("agent", ev.Message, now)
	case "transcript":
		role := "agent"
		if strings.EqualFold(ev.TranscriptRole, "user") {
			role = "user"
		}
		r.appendVoiceChunkLocked(role, ev.Message, now)
	case "turn_complete", "audio_interrupted":
		r.flushPendingVoiceLocked()
	case "instruction":
		r.flushPendingVoiceLocked()
		if msg := strings.TrimSpace(ev.Message); msg != "" {
			r.writeTranscriptBlockLocked(fmt.Sprintf("## [%s] User\n\n%s\n\n", ts, msg))
		}
	case "steered":
		r.flushPendingVoiceLocked()
		if msg := strings.TrimSpace(ev.Message); msg != "" {
			r.writeTranscriptBlockLocked(fmt.Sprintf("## [%s] User (steer)\n\n%s\n\n", ts, msg))
		}
	case "thought":
		r.flushPendingVoiceLocked()
		if msg := strings.TrimSpace(ev.Message); msg != "" {
			r.latestNote = msg
			r.latestNoteTurn = ev.Turn
		}
	case "point_at":
		r.flushPendingVoiceLocked()
		r.writeTranscriptBlockLocked(fmt.Sprintf("## [%s] Turn %d · Point At\n\n- Target: `(%d, %d)` %s\n\n",
			ts, ev.Turn, ev.CursorX, ev.CursorY, strings.TrimSpace(ev.Message)))
	case "high_risk":
		r.flushPendingVoiceLocked()
		r.writeTranscriptBlockLocked(fmt.Sprintf("## [%s] Turn %d · High-Risk Intercept\n\n- Action: `%s`\n- Reason: %s\n\n",
			ts, ev.Turn, strings.TrimSpace(ev.HighRiskAction), strings.TrimSpace(ev.HighRiskReason)))
	case "ask":
		r.flushPendingVoiceLocked()
		r.writeTranscriptBlockLocked(fmt.Sprintf("## [%s] Turn %d · Ask User\n\n%s\n\n",
			ts, ev.Turn, strings.TrimSpace(ev.Message)))
	case "done":
		r.flushPendingVoiceLocked()
		msg := strings.TrimSpace(ev.Message)
		if msg == "" {
			msg = "Completed"
		}
		r.writeTranscriptBlockLocked(fmt.Sprintf("## [%s] Turn %d · Done\n\n%s\n\n",
			ts, ev.Turn, msg))
	case "stopped":
		r.flushPendingVoiceLocked()
		r.writeTranscriptBlockLocked(fmt.Sprintf("## [%s] Stopped\n\n", ts))
	case "error":
		r.flushPendingVoiceLocked()
		r.writeTranscriptBlockLocked(fmt.Sprintf("## [%s] Error\n\n`%s`\n\n", ts, strings.TrimSpace(ev.Message)))
	case "usage":
		r.flushPendingVoiceLocked()
		r.writeTranscriptBlockLocked(fmt.Sprintf("- Usage: `prompt=%d cached=%d response=%d`\n\n",
			ev.PromptTokens, ev.CachedTokens, ev.ResponseTokens))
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
	r.flushPendingVoiceLocked()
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
	if r.transcriptFile != nil {
		_ = r.transcriptFile.Close()
		r.transcriptFile = nil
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

	r.flushPendingVoiceLocked()
	r.turnSeq++
	turn := r.turnSeq
	now := time.Now()
	entry := &traceTurnEntry{
		Timestamp:        now.UTC().Format(time.RFC3339Nano),
		Turn:             turn,
		OrchestratorTurn: r.orchestratorTurn,
		Kind:             "zoom_capture",
		Model:            r.latestModel,
		LiveMode:         r.latestMode,
		InferLatencyMs:   r.latestInferMs,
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
	boxDesc := ""
	if zoomBox != nil {
		boxDesc = fmt.Sprintf("(%d, %d) - (%d, %d)", zoomBox.X1, zoomBox.Y1, zoomBox.X2, zoomBox.Y2)
	}
	r.writeTranscriptBlockLocked(fmt.Sprintf("## [%s] Step %04d (Turn %d) · Zoom\n\n- Region: `%s`\n- Frame: `%s`\n\n",
		now.Format("15:04:05.000"), turn, r.orchestratorTurn, boxDesc, outName))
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
	r.flushPendingVoiceLocked()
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
	axContent := r.lastAXLines
	r.lastAXLines = ""
	inferMs := r.latestInferMs
	r.latestInferMs = 0

	note := ""
	if r.latestNote != "" && (r.latestNoteTurn == 0 || r.latestNoteTurn == r.orchestratorTurn) {
		note = r.latestNote
		r.latestNote = ""
	}

	ready := r.ensureDirLocked()
	var inName, outName, axName string
	if ready && len(inJPEG) > 0 {
		inName = fmt.Sprintf("turn_%04d_in.jpg", turn)
	}
	if ready && len(outJPEG) > 0 {
		outName = fmt.Sprintf("turn_%04d_out.jpg", turn)
	}
	if ready && axContent != "" {
		axName = fmt.Sprintf("turn_%04d_ax.txt", turn)
	}

	now := time.Now()
	actions := formatTraceActionLines(req.Actions)
	entry := &traceTurnEntry{
		Timestamp:        now.UTC().Format(time.RFC3339Nano),
		Turn:             turn,
		OrchestratorTurn: r.orchestratorTurn,
		ChunkID:          req.ChunkID,
		Kind:             "execute_chunk",
		Model:            r.latestModel,
		LiveMode:         r.latestMode,
		Actions:          actions,
		Approved:         req.Approved,
		ExecutedCount:    res.ExecutedCount,
		InferLatencyMs:   inferMs,
		ExecMs:           execMs,
		LayerUsed:        res.LayerUsed,
		FrameStatus:      string(res.Frame.Status),
		DiffRatio:        res.Frame.DiffRatio,
		AbortedReason:    res.AbortedReason,
		ElementHit:       hit,
		InFrame:          inName,
		OutFrame:         outName,
		AXFile:           axName,
	}
	if execErr != nil {
		entry.Err = execErr.Error()
	}
	r.appendTurnLocked(entry)

	var md strings.Builder
	fmt.Fprintf(&md, "## [%s] Step %04d (Turn %d) · `%s`\n\n",
		now.Format("15:04:05.000"), turn, r.orchestratorTurn, res.Frame.Status)
	if note != "" {
		fmt.Fprintf(&md, "- Thought: %s\n", note)
	}
	fmt.Fprintf(&md, "- Actions (%d/%d): `%s`\n", res.ExecutedCount, len(actions), strings.Join(actions, "; "))
	fmt.Fprintf(&md, "- Timing: `model=%dms exec=%dms layer=%s diff=%.4f`\n",
		inferMs, execMs, res.LayerUsed, res.Frame.DiffRatio)
	if hit != nil && hit.Found {
		fmt.Fprintf(&md, "- Target: `%s` %q @ `(%d, %d)`\n", hit.Role, hit.Title, hit.X, hit.Y)
	}
	if inName != "" || outName != "" {
		fmt.Fprintf(&md, "- Frames: `%s` -> `%s`", inName, outName)
		if axName != "" {
			fmt.Fprintf(&md, " (`%s`)", axName)
		}
		md.WriteByte('\n')
	}
	if res.AbortedReason != "" {
		fmt.Fprintf(&md, "- Aborted: `%s`\n", res.AbortedReason)
	}
	if execErr != nil {
		fmt.Fprintf(&md, "- Error: `%v`\n", execErr)
	}
	md.WriteByte('\n')
	r.writeTranscriptBlockLocked(md.String())
	r.mu.Unlock()

	if inName != "" {
		r.writeFrameFile(inName, inJPEG)
	}
	if outName != "" {
		r.writeFrameFile(outName, outJPEG)
	}
	if axName != "" {
		r.writeFrameFile(axName, []byte(axContent))
	}
}

func (r *sessionTraceRecorder) recordAXSnapshot(snap core.AXSnapshot) {
	if r == nil || len(snap.Items) == 0 {
		return
	}
	var b strings.Builder
	for _, item := range snap.Items {
		line := strings.TrimSpace(item.Line)
		if line != "" {
			b.WriteString(line)
			b.WriteByte('\n')
		}
	}
	if b.Len() == 0 {
		return
	}
	r.mu.Lock()
	if !r.closed {
		r.lastAXLines = b.String()
	}
	r.mu.Unlock()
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
		snap, err := p.CaptureAXSnapshot(ctx)
		if err == nil {
			d.recorder.recordAXSnapshot(snap)
		}
		return snap, err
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
