package core

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"math"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	DefaultBatchAbortDiffThreshold = 0.18
	maxAXSnapshotItems             = 90
	highRiskProbeTimeout           = 250 * time.Millisecond
	defaultOpenSettleDelay         = 80 * time.Millisecond
	maxAutoReconnects              = 2
)

type toolKind int

const (
	toolKindActions toolKind = iota
	toolKindBatch
	toolKindZoom
	toolKindPointAt
	toolKindOpenApp
	toolKindWaitScreen
	toolKindAskUser
	toolKindDone
)

type speculativeCallRange struct {
	call     LiveToolCall
	startIdx int
	endIdx   int
}

type decodedTool struct {
	kind               toolKind
	actions            []Action
	actionLine         string
	abortDiffThreshold float64
	speculativeCalls   []speculativeCallRange
	executedActions    int
	abortedReason      string
	normX1             NormCoord
	normY1             NormCoord
	normX2             NormCoord
	normY2             NormCoord
	zoomBox            NormBox
	pointX             int
	pointY             int
	pointNormX         NormCoord
	pointNormY         NormCoord
	text               string
	waitMs             int
	think              string
	cursorX            int
	cursorY            int
	hasCursor          bool
	snappedTo          string
}

type pendingApproval struct {
	sess               LiveSession
	sessionGen         uint64
	turn               int
	call               LiveToolCall
	extraCalls         []LiveToolCall
	decoded            decodedTool
	highRiskActionLine string
	reason             string
}

type Orchestrator struct {
	dialer  LiveDialer
	driver  ActionDriver
	onEvent func(OrchestratorEvent)

	connectMu   sync.Mutex
	videoSendMu sync.Mutex
	mu          sync.Mutex

	cfg    LiveConfig
	state  ControlState
	closed bool

	session              LiveSession
	sessionGen           uint64
	sessionHasVideoFrame bool

	frameEpoch  uint64
	turn        int
	nextChunkID uint64
	activeChunk uint64
	actCancel   context.CancelFunc
	warmCancel  context.CancelFunc

	hasActiveTask bool
	guard         taskGuard
	memory        sessionMemory
	axCache       axCache

	screenW int
	screenH int

	reconnectAttempts int
	reconnectWhenIdle bool
	peakPromptTokens  int
	needsGoalReanchor bool
	lastFrameSentAt   time.Time

	pending *pendingApproval

	lastWatchTime time.Time
	lastWatchHash [32]byte
	hasWatchHash  bool

	lastAXHash [32]byte
	hasAXHash  bool
	deadClicks deadClickTracker
	wrongClick wrongClickAllowance

	thinkStart         time.Time
	lastPromptTokens   int
	lastCachedTokens   int
	lastResponseTokens int
	turnVideoFrames       int
	turnAudioBytesOut     int
	turnSpokeOutput       bool
	suppressPostDoneAudio bool

	openSettleDelay time.Duration
}

func NewOrchestrator(dialer LiveDialer, driver ActionDriver, cfg LiveConfig, onEvent func(OrchestratorEvent)) *Orchestrator {
	cfg.Model = CanonicalLiveModel(cfg.Model)
	if cfg.Mode != LiveModeVoice && cfg.Mode != LiveModeSilent {
		cfg.Mode = LiveModeSilent
	}
	if strings.TrimSpace(cfg.VoiceName) == "" {
		cfg.VoiceName = DefaultLiveVoice
	}
	if cfg.WatchFPS <= 0 {
		cfg.WatchFPS = DefaultWatchFPS
	}
	return &Orchestrator{
		dialer:          dialer,
		driver:          driver,
		onEvent:         onEvent,
		cfg:             cfg,
		state:           StateIdle,
		screenW:         DefaultScreenWidth,
		screenH:         DefaultScreenHeight,
		openSettleDelay: defaultOpenSettleDelay,
	}
}

func (o *Orchestrator) WarmStart() {
	o.mu.Lock()
	if o.closed || o.dialer == nil || o.session != nil || o.warmCancel != nil {
		o.mu.Unlock()
		return
	}
	warmCtx, warmCancel := context.WithCancel(context.Background())
	o.warmCancel = warmCancel
	o.mu.Unlock()

	go o.runWarmStart(warmCtx)
}

func (o *Orchestrator) runWarmStart(ctx context.Context) {
	sess, sessGen, err := o.ensureSession(ctx)

	o.mu.Lock()
	o.warmCancel = nil
	if err != nil || ctx.Err() != nil || o.closed || o.sessionGen != sessGen {
		o.mu.Unlock()
		return
	}
	var ev *OrchestratorEvent
	if !o.hasActiveTask && (o.state == StateIdle || o.state == StateConnecting) {
		o.state = StateWatching
		e := o.snapshotEventLocked("state")
		ev = &e
	}
	o.mu.Unlock()

	if ev != nil {
		o.deliverEvent(*ev)
	}

	_ = o.ensureInitialWatchFrame(ctx, sess, sessGen, false)
}

func (o *Orchestrator) SubmitInstruction(instruction string) error {
	trimmed := strings.TrimSpace(instruction)
	if trimmed == "" {
		return errors.New("instruction cannot be empty")
	}

	o.mu.Lock()
	if o.closed {
		o.mu.Unlock()
		return errors.New("orchestrator is closed")
	}
	chunkToCancel := o.cancelInFlightLocked()
	o.mu.Unlock()

	o.cancelDriverChunk(chunkToCancel)

	ctx := context.Background()
	sess, sessGen, err := o.ensureSession(ctx)
	if err != nil {
		o.emitError(err.Error())
		return err
	}

	frame, _ := o.captureFrame(ctx, "latest", nil)
	jpeg := latestFrameBytes(frame)
	axText := o.captureNormalizedAX(ctx)

	o.mu.Lock()
	if o.closed {
		o.mu.Unlock()
		return errors.New("orchestrator is closed")
	}
	if o.sessionGen != sessGen || o.session == nil {
		o.mu.Unlock()
		return errors.New("live session changed during instruction submit")
	}
	o.frameEpoch++
	o.hasActiveTask = true
	o.guard.Start(trimmed)
	o.memory.Record("user", trimmed)
	o.pending = nil
	o.reconnectAttempts = 0
	o.hasAXHash = false
	o.deadClicks.Reset()
	o.wrongClick.Clear()
	o.state = StateThinking
	o.thinkStart = time.Now()
	o.turnVideoFrames = 0
	o.turnAudioBytesOut = 0
	o.turnSpokeOutput = false
	o.suppressPostDoneAudio = false
	if len(jpeg) > 0 {
		o.recordSentFrameLocked(jpeg)
	}
	stateEv := o.snapshotEventLocked("state")
	o.mu.Unlock()

	o.deliverEvent(stateEv)

	turnText := formatInstructionPayload(trimmed, axText)
	if err := sess.SendInitialTurn(ctx, jpeg, turnText); err != nil {
		o.emitError(err.Error())
		return err
	}
	return nil
}

func (o *Orchestrator) Steer(instruction string) error {
	trimmed := strings.TrimSpace(instruction)
	if trimmed == "" {
		return errors.New("steer instruction cannot be empty")
	}

	o.mu.Lock()
	if o.closed {
		o.mu.Unlock()
		return errors.New("orchestrator is closed")
	}
	hasSess := o.session != nil
	if !hasSess {
		o.mu.Unlock()
		return o.SubmitInstruction(trimmed)
	}
	chunkToCancel := o.cancelInFlightLocked()
	o.frameEpoch++
	o.hasActiveTask = true
	o.guard.AddConstraint(trimmed)
	o.memory.Record("user", trimmed)
	o.pending = nil
	o.reconnectAttempts = 0
	o.hasAXHash = false
	o.axCache.Invalidate()
	o.deadClicks.Reset()
	o.wrongClick.Clear()
	o.state = StateThinking
	o.thinkStart = time.Now()
	steerEv := o.snapshotEventLocked("steered")
	steerEv.Message = trimmed
	o.mu.Unlock()

	o.cancelDriverChunk(chunkToCancel)
	o.deliverEvent(steerEv)

	ctx := context.Background()
	sess, sessGen, err := o.ensureSession(ctx)
	if err != nil {
		o.emitError(err.Error())
		return err
	}

	frame, _ := o.captureFrame(ctx, "latest", nil)
	jpeg := latestFrameBytes(frame)
	axText := o.captureNormalizedAX(ctx)

	if len(jpeg) > 0 {
		o.videoSendMu.Lock()
		o.mu.Lock()
		valid := !o.closed && o.sessionGen == sessGen
		if valid {
			o.recordSentFrameLocked(jpeg)
		}
		o.mu.Unlock()
		if valid {
			_ = sess.SendRealtimeVideo(ctx, jpeg)
		}
		o.videoSendMu.Unlock()
	}

	steerText := formatSteerPayload(trimmed, axText)
	if err := sess.SendRealtimeText(ctx, steerText); err != nil {
		o.emitError(err.Error())
		return err
	}
	return nil
}

func (o *Orchestrator) SubmitOrSteer(instruction string) (bool, error) {
	o.mu.Lock()
	active := o.hasActiveTask || o.state == StateThinking || o.state == StateActing || o.state == StateAwaitingApproval || o.state == StatePaused
	o.mu.Unlock()

	if active {
		return true, o.Steer(instruction)
	}
	return false, o.SubmitInstruction(instruction)
}

func (o *Orchestrator) StartVoiceStream() error {
	ctx := context.Background()
	sess, sessGen, err := o.ensureSession(ctx)
	if err != nil {
		o.emitError(err.Error())
		return err
	}

	var stateEv *OrchestratorEvent
	o.mu.Lock()
	if o.closed {
		o.mu.Unlock()
		return errors.New("orchestrator is closed")
	}
	if o.state == StateIdle || o.state == StateConnecting {
		o.state = StateWatching
		e := o.snapshotEventLocked("state")
		stateEv = &e
	}
	o.mu.Unlock()

	if stateEv != nil {
		o.deliverEvent(*stateEv)
	}

	_ = o.ensureInitialWatchFrame(ctx, sess, sessGen, true)
	return nil
}

func (o *Orchestrator) PushAudioChunk(pcm16k []byte) error {
	if len(pcm16k) == 0 {
		return nil
	}
	ctx := context.Background()
	sess, sessGen, err := o.ensureSession(ctx)
	if err != nil {
		o.emitError(err.Error())
		return err
	}

	var stateEv *OrchestratorEvent
	o.mu.Lock()
	if o.closed {
		o.mu.Unlock()
		return errors.New("orchestrator is closed")
	}
	needInitialVideo := !o.sessionHasVideoFrame
	if o.state == StateIdle || o.state == StateConnecting {
		o.state = StateWatching
		e := o.snapshotEventLocked("state")
		stateEv = &e
	}
	o.mu.Unlock()

	if stateEv != nil {
		o.deliverEvent(*stateEv)
	}

	if needInitialVideo {
		_ = o.ensureInitialWatchFrame(ctx, sess, sessGen, false)
	}

	if err := sess.SendRealtimeAudio(ctx, pcm16k); err != nil {
		o.emitError(err.Error())
		return err
	}
	return nil
}

func (o *Orchestrator) EndAudioTurn() error {
	o.mu.Lock()
	if o.closed || o.session == nil {
		o.mu.Unlock()
		return nil
	}
	sess := o.session
	o.thinkStart = time.Now()
	o.mu.Unlock()

	if err := sess.SendAudioStreamEnd(context.Background()); err != nil {
		o.emitError(err.Error())
		return err
	}
	return nil
}

func (o *Orchestrator) SetLiveMode(mode LiveMode) {
	if mode != LiveModeVoice && mode != LiveModeSilent {
		mode = LiveModeSilent
	}

	var oldSess LiveSession
	var ev OrchestratorEvent
	o.mu.Lock()
	changed := o.cfg.Mode != mode
	o.cfg.Mode = mode
	if changed && !o.hasActiveTask && o.session != nil && o.state != StateActing && o.state != StateAwaitingApproval {
		oldSess = o.detachSessionLocked()
		if o.state == StateWatching || o.state == StateConnecting {
			o.state = StateIdle
		}
	}
	ev = o.snapshotEventLocked("state")
	o.mu.Unlock()

	if oldSess != nil {
		_ = oldSess.Close()
	}
	o.deliverEvent(ev)
}

func (o *Orchestrator) LiveMode() LiveMode {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.cfg.Mode
}

func (o *Orchestrator) SetModel(model string) {
	canon := CanonicalLiveModel(model)

	var oldSess LiveSession
	var ev OrchestratorEvent
	o.mu.Lock()
	changed := o.cfg.Model != canon
	o.cfg.Model = canon
	if changed && !o.hasActiveTask && o.session != nil && o.state != StateActing && o.state != StateAwaitingApproval {
		oldSess = o.detachSessionLocked()
		if o.state == StateWatching || o.state == StateConnecting {
			o.state = StateIdle
		}
	}
	ev = o.snapshotEventLocked("state")
	o.mu.Unlock()

	if oldSess != nil {
		_ = oldSess.Close()
	}
	o.deliverEvent(ev)
}

func (o *Orchestrator) Model() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.cfg.Model
}

func (o *Orchestrator) StopTask() {
	o.mu.Lock()
	if o.closed {
		o.mu.Unlock()
		return
	}
	chunkToCancel := o.cancelInFlightLocked()
	o.frameEpoch++
	o.pending = nil
	o.hasActiveTask = false
	o.guard.Reset()
	o.hasAXHash = false
	o.deadClicks.Reset()
	o.wrongClick.Clear()
	o.state = StateIdle
	ev := o.snapshotEventLocked("stopped")
	o.mu.Unlock()

	o.cancelDriverChunk(chunkToCancel)
	o.deliverEvent(ev)
}

func (o *Orchestrator) ClearSession() {
	o.mu.Lock()
	if o.warmCancel != nil {
		o.warmCancel()
		o.warmCancel = nil
	}
	chunkToCancel := o.cancelInFlightLocked()
	oldSess := o.detachSessionLocked()
	o.frameEpoch++
	o.turn = 0
	o.pending = nil
	o.hasActiveTask = false
	o.guard.Reset()
	o.memory.Reset()
	o.reconnectAttempts = 0
	o.reconnectWhenIdle = false
	o.peakPromptTokens = 0
	o.needsGoalReanchor = false
	o.lastFrameSentAt = time.Time{}
	o.hasAXHash = false
	o.axCache.Invalidate()
	o.deadClicks.Reset()
	o.wrongClick.Clear()
	o.lastPromptTokens = 0
	o.lastCachedTokens = 0
	o.lastResponseTokens = 0
	o.turnVideoFrames = 0
	o.turnAudioBytesOut = 0
	o.turnSpokeOutput = false
	o.suppressPostDoneAudio = false
	if !o.closed {
		o.state = StateIdle
	}
	ev := o.snapshotEventLocked("session_cleared")
	o.mu.Unlock()

	o.cancelDriverChunk(chunkToCancel)
	if oldSess != nil {
		_ = oldSess.Close()
	}
	o.deliverEvent(ev)
}

func (o *Orchestrator) ApproveHighRisk() {
	o.mu.Lock()
	if o.closed || o.state != StateAwaitingApproval || o.pending == nil {
		o.mu.Unlock()
		return
	}
	p := o.pending
	o.pending = nil
	o.frameEpoch++
	epoch := o.frameEpoch
	actCtx, actCancel := context.WithCancel(context.Background())
	o.actCancel = actCancel
	o.state = StateActing
	o.mu.Unlock()

	o.executeApprovedPending(actCtx, epoch, p)
}

func (o *Orchestrator) RejectHighRisk() {
	o.mu.Lock()
	if o.closed || o.state != StateAwaitingApproval || o.pending == nil {
		o.mu.Unlock()
		return
	}
	p := o.pending
	o.pending = nil
	o.frameEpoch++
	nextState := StatePaused
	if o.cfg.Mode == LiveModeVoice {
		nextState = StateWatching
	}
	o.state = nextState
	ev := o.snapshotEventLocked("high_risk_rejected")
	ev.ActionLine = p.highRiskActionLine
	o.mu.Unlock()

	ctx := context.Background()
	frame, _ := o.captureFrame(ctx, "latest", nil)
	jpegs := nonEmptyFrames(frame)
	axText := o.captureNormalizedAX(ctx)

	respPayload := map[string]any{
		"ok":               false,
		"rejected_by_user": true,
	}
	if axText != "" {
		respPayload["ax_snapshot"] = axText
	}

	responses := make([]LiveToolResponse, 0, 1+len(p.decoded.speculativeCalls)+len(p.extraCalls))
	responses = append(responses, LiveToolResponse{
		ID:       p.call.ID,
		Name:     p.call.Name,
		Response: respPayload,
		JPEGs:    jpegs,
	})
	for _, spec := range p.decoded.speculativeCalls {
		responses = append(responses, skippedToolResponse(spec.call, "rejected_by_user"))
	}
	for _, extra := range p.extraCalls {
		responses = append(responses, fencedToolResponse(extra))
	}

	if p.sess != nil {
		if len(jpegs) > 0 {
			o.mu.Lock()
			if o.sessionGen == p.sessionGen {
				o.recordSentFrameLocked(jpegs[len(jpegs)-1])
			}
			o.mu.Unlock()
		}
		_ = p.sess.SendToolResponses(ctx, responses)
	}
	o.deliverEvent(ev)
}

func (o *Orchestrator) TakeHumanControl() {
	o.mu.Lock()
	if o.closed {
		o.mu.Unlock()
		return
	}
	chunkToCancel := o.cancelInFlightLocked()
	o.frameEpoch++
	o.pending = nil
	o.state = StateHumanActive
	ev := o.snapshotEventLocked("human_control")
	o.mu.Unlock()

	o.cancelDriverChunk(chunkToCancel)
	o.deliverEvent(ev)
}

func (o *Orchestrator) ResumeFromHuman() {
	o.mu.Lock()
	if o.closed {
		o.mu.Unlock()
		return
	}
	o.frameEpoch++
	o.hasActiveTask = false
	o.guard.Reset()
	o.hasAXHash = false
	o.axCache.Invalidate()
	o.deadClicks.Reset()
	o.wrongClick.Clear()
	if o.session != nil {
		o.state = StateWatching
	} else {
		o.state = StateIdle
	}
	ev := o.snapshotEventLocked("state")
	o.mu.Unlock()

	o.deliverEvent(ev)
}

func (o *Orchestrator) RecordHumanInput() {
	o.mu.Lock()
	if o.closed {
		o.mu.Unlock()
		return
	}
	if o.state != StateActing && o.state != StateAwaitingApproval {
		o.mu.Unlock()
		return
	}
	chunkToCancel := o.cancelInFlightLocked()
	o.frameEpoch++
	o.pending = nil
	o.state = StateHumanActive
	ev := o.snapshotEventLocked("human_control")
	o.mu.Unlock()

	o.cancelDriverChunk(chunkToCancel)
	o.deliverEvent(ev)
}

func (o *Orchestrator) HandleHumanInterrupt(kind string) {
	o.mu.Lock()
	if o.closed {
		o.mu.Unlock()
		return
	}
	if o.state != StateActing && o.state != StateThinking && o.state != StateAwaitingApproval {
		o.mu.Unlock()
		return
	}
	chunkToCancel := o.cancelInFlightLocked()
	o.frameEpoch++
	o.pending = nil
	o.state = StateHumanActive
	ev := o.snapshotEventLocked("human_interrupt")
	ev.Message = strings.TrimSpace(kind)
	o.mu.Unlock()

	o.cancelDriverChunk(chunkToCancel)
	o.deliverEvent(ev)
}

func (o *Orchestrator) HandleWatchEvent(frame FrameBundle) {
	if frame.Width > 0 && frame.Height > 0 {
		o.mu.Lock()
		o.screenW = frame.Width
		o.screenH = frame.Height
		o.mu.Unlock()
	}
	if frame.Status == FrameNoChange {
		return
	}
	jpeg := latestFrameBytes(frame)
	if len(jpeg) == 0 {
		return
	}
	sum := sha256.Sum256(jpeg)

	o.videoSendMu.Lock()
	defer o.videoSendMu.Unlock()

	now := time.Now()
	o.mu.Lock()
	if o.closed || o.session == nil || o.state != StateWatching {
		o.mu.Unlock()
		return
	}
	minInterval := o.watchMinIntervalLocked()
	if !o.lastWatchTime.IsZero() && now.Sub(o.lastWatchTime) < minInterval {
		o.mu.Unlock()
		return
	}
	if o.hasWatchHash && o.lastWatchHash == sum {
		o.mu.Unlock()
		return
	}
	sess := o.session
	o.lastWatchTime = now
	o.lastWatchHash = sum
	o.hasWatchHash = true
	o.sessionHasVideoFrame = true
	o.turnVideoFrames++
	o.mu.Unlock()

	_ = sess.SendRealtimeVideo(context.Background(), jpeg)
}

func (o *Orchestrator) State() ControlState {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.state
}

func (o *Orchestrator) HasActiveTask() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.hasActiveTask
}

func (o *Orchestrator) ActiveTaskSummary() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.guard.Goal()
}

func (o *Orchestrator) LiveConnected() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return !o.closed && o.session != nil
}

func (o *Orchestrator) Close() {
	o.mu.Lock()
	if o.closed {
		o.mu.Unlock()
		return
	}
	o.closed = true
	if o.warmCancel != nil {
		o.warmCancel()
		o.warmCancel = nil
	}
	chunkToCancel := o.cancelInFlightLocked()
	oldSess := o.detachSessionLocked()
	o.frameEpoch++
	o.pending = nil
	o.hasActiveTask = false
	o.guard.Reset()
	o.memory.Reset()
	o.axCache.Invalidate()
	o.state = StateIdle
	o.mu.Unlock()

	o.cancelDriverChunk(chunkToCancel)
	if oldSess != nil {
		_ = oldSess.Close()
	}
}

func (o *Orchestrator) ensureSession(ctx context.Context) (LiveSession, uint64, error) {
	o.mu.Lock()
	if o.closed {
		o.mu.Unlock()
		return nil, 0, errors.New("orchestrator is closed")
	}
	if o.session != nil {
		sess := o.session
		gen := o.sessionGen
		o.mu.Unlock()
		return sess, gen, nil
	}
	o.mu.Unlock()

	o.connectMu.Lock()
	defer o.connectMu.Unlock()

	o.mu.Lock()
	if o.closed {
		o.mu.Unlock()
		return nil, 0, errors.New("orchestrator is closed")
	}
	if o.session != nil {
		sess := o.session
		gen := o.sessionGen
		o.mu.Unlock()
		return sess, gen, nil
	}
	if o.dialer == nil {
		o.mu.Unlock()
		return nil, 0, errors.New("live dialer is nil")
	}
	prevState := o.state
	o.state = StateConnecting
	params := LiveConnectParams{
		Model:          CanonicalLiveModel(o.cfg.Model),
		Mode:           o.cfg.Mode,
		VoiceName:      o.cfg.VoiceName,
		SystemPrompt:   BuildSystemPrompt(o.cfg.Mode),
		ProactiveVideo: true,
	}
	connEv := o.snapshotEventLocked("state")
	o.mu.Unlock()

	o.deliverEvent(connEv)

	sess, err := o.dialer.Connect(ctx, params)
	if err != nil {
		var failEv *OrchestratorEvent
		o.mu.Lock()
		if !o.closed && o.session == nil && o.state == StateConnecting {
			if prevState == StateConnecting {
				o.state = StateIdle
			} else {
				o.state = prevState
			}
			e := o.snapshotEventLocked("state")
			failEv = &e
		}
		o.mu.Unlock()
		if failEv != nil {
			o.deliverEvent(*failEv)
		}
		return nil, 0, err
	}

	o.mu.Lock()
	if o.closed {
		o.mu.Unlock()
		_ = sess.Close()
		return nil, 0, errors.New("orchestrator is closed")
	}
	o.sessionGen++
	gen := o.sessionGen
	o.session = sess
	o.sessionHasVideoFrame = false
	o.hasWatchHash = false
	o.lastWatchTime = time.Time{}
	o.peakPromptTokens = 0
	o.needsGoalReanchor = false
	o.reconnectWhenIdle = false
	o.lastFrameSentAt = time.Time{}
	o.mu.Unlock()

	go o.readSessionLoop(sess, gen)
	return sess, gen, nil
}

func (o *Orchestrator) ensureInitialWatchFrame(ctx context.Context, sess LiveSession, sessGen uint64, force bool) error {
	if o.driver == nil || sess == nil {
		return nil
	}

	o.mu.Lock()
	if o.closed || o.sessionGen != sessGen {
		o.mu.Unlock()
		return nil
	}
	if !force && o.sessionHasVideoFrame {
		o.mu.Unlock()
		return nil
	}
	minInterval := o.watchMinIntervalLocked()
	if force && o.sessionHasVideoFrame && !o.lastWatchTime.IsZero() && time.Since(o.lastWatchTime) < minInterval {
		o.mu.Unlock()
		return nil
	}
	o.mu.Unlock()

	frame, err := o.captureFrame(ctx, "latest", nil)
	if err != nil {
		return err
	}
	jpeg := latestFrameBytes(frame)
	if len(jpeg) == 0 {
		return nil
	}
	sum := sha256.Sum256(jpeg)

	o.videoSendMu.Lock()
	defer o.videoSendMu.Unlock()

	o.mu.Lock()
	if o.closed || o.sessionGen != sessGen || o.state != StateWatching {
		o.mu.Unlock()
		return nil
	}
	if !force && o.sessionHasVideoFrame {
		o.mu.Unlock()
		return nil
	}
	if o.hasWatchHash && o.lastWatchHash == sum {
		o.mu.Unlock()
		return nil
	}
	o.lastWatchTime = time.Now()
	o.lastWatchHash = sum
	o.hasWatchHash = true
	o.sessionHasVideoFrame = true
	o.turnVideoFrames++
	o.mu.Unlock()

	return sess.SendRealtimeVideo(ctx, jpeg)
}

func (o *Orchestrator) readSessionLoop(sess LiveSession, sessGen uint64) {
	eventsCh := sess.Events()
	if eventsCh == nil {
		return
	}
	for ev := range eventsCh {
		if !o.handleServerEvent(sess, sessGen, ev) {
			return
		}
	}

	var discEv *OrchestratorEvent
	shouldRecover := false
	o.mu.Lock()
	if !o.closed && o.sessionGen == sessGen && o.session == sess {
		o.session = nil
		o.sessionHasVideoFrame = false
		if o.hasActiveTask && o.state == StateThinking && o.reconnectAttempts < maxAutoReconnects {
			o.reconnectAttempts++
			shouldRecover = true
		} else {
			if o.state == StateWatching || o.state == StateConnecting || o.state == StateThinking {
				o.state = StateIdle
			}
			e := o.snapshotEventLocked("state")
			discEv = &e
		}
	}
	o.mu.Unlock()

	if shouldRecover {
		o.recoverActiveSession()
		return
	}
	if discEv != nil {
		o.deliverEvent(*discEv)
	}
}

func (o *Orchestrator) handleServerEvent(sess LiveSession, sessGen uint64, ev LiveServerEvent) bool {
	o.mu.Lock()
	if o.closed || o.sessionGen != sessGen {
		o.mu.Unlock()
		return false
	}
	if ev.GoAwayTimeLeftMs > 0 {
		o.reconnectWhenIdle = true
	}
	var usageEv *OrchestratorEvent
	if ev.PromptTokens > 0 || ev.ResponseTokens > 0 || ev.CachedTokens > 0 {
		if ev.PromptTokens > 0 {
			o.lastPromptTokens = ev.PromptTokens
			if o.peakPromptTokens >= 12000 && ev.PromptTokens*100 <= o.peakPromptTokens*75 {
				o.needsGoalReanchor = true
				o.peakPromptTokens = ev.PromptTokens
			} else if ev.PromptTokens > o.peakPromptTokens {
				o.peakPromptTokens = ev.PromptTokens
			}
		}
		if ev.CachedTokens > 0 {
			o.lastCachedTokens = ev.CachedTokens
		}
		if ev.ResponseTokens > 0 {
			o.lastResponseTokens = ev.ResponseTokens
		}
		e := o.snapshotEventLocked("usage")
		e.PromptTokens = o.lastPromptTokens
		e.CachedTokens = o.lastCachedTokens
		e.ResponseTokens = o.lastResponseTokens
		usageEv = &e
	}
	var setupEv *OrchestratorEvent
	if ev.SetupComplete {
		e := o.snapshotEventLocked("connected")
		setupEv = &e
	}
	o.mu.Unlock()

	if setupEv != nil {
		o.deliverEvent(*setupEv)
	}
	if usageEv != nil {
		o.deliverEvent(*usageEv)
	}

	if text := strings.TrimSpace(ev.InputTranscription); text != "" {
		o.mu.Lock()
		if !o.closed && o.sessionGen == sessGen {
			o.suppressPostDoneAudio = false
			o.turnSpokeOutput = false
			if !o.hasActiveTask || o.guard.Goal() == "" {
				o.hasActiveTask = true
				o.guard.Start(text)
			} else {
				o.guard.AddConstraint(text)
			}
			o.memory.Record("user", text)
			o.deadClicks.Reset()
			o.wrongClick.Clear()
			voiceUserEv := o.snapshotEventLocked("voice_user")
			voiceUserEv.TranscriptRole = "user"
			voiceUserEv.Message = text
			o.mu.Unlock()
			o.deliverEvent(voiceUserEv)
		} else {
			o.mu.Unlock()
		}
	}

	if text := strings.TrimSpace(ev.OutputTranscription); text != "" {
		o.mu.Lock()
		if !o.closed && o.sessionGen == sessGen {
			if o.suppressPostDoneAudio {
				o.mu.Unlock()
			} else {
				o.turnSpokeOutput = true
				o.memory.Record("agent", text)
				voiceAgentEv := o.snapshotEventLocked("voice_agent")
				voiceAgentEv.TranscriptRole = "agent"
				voiceAgentEv.Message = text
				o.mu.Unlock()
				o.deliverEvent(voiceAgentEv)
			}
		} else {
			o.mu.Unlock()
		}
	}

	if len(ev.AudioPCM24k) > 0 {
		var audioEv *OrchestratorEvent
		o.mu.Lock()
		if !o.closed && o.sessionGen == sessGen {
			if !o.suppressPostDoneAudio {
				o.turnAudioBytesOut += len(ev.AudioPCM24k)
				o.turnSpokeOutput = true
				if o.cfg.Mode == LiveModeVoice {
					e := o.snapshotEventLocked("audio_out")
					e.AudioPCM24kB64 = base64.StdEncoding.EncodeToString(ev.AudioPCM24k)
					e.AudioBytesOut = len(ev.AudioPCM24k)
					audioEv = &e
				}
			}
		}
		o.mu.Unlock()
		if audioEv != nil {
			o.deliverEvent(*audioEv)
		}
	}

	if ev.Interrupted {
		var intEv *OrchestratorEvent
		o.mu.Lock()
		if !o.closed && o.sessionGen == sessGen {
			o.suppressPostDoneAudio = false
			e := o.snapshotEventLocked("audio_interrupted")
			intEv = &e
		}
		o.mu.Unlock()
		if intEv != nil {
			o.deliverEvent(*intEv)
		}
	}

	if len(ev.ToolCalls) > 0 {
		o.dispatchToolCalls(sess, sessGen, ev.ToolCalls)
	}

	if ev.TurnComplete {
		var turnEv *OrchestratorEvent
		var nudgeGoal string
		shouldGoAwayReconnect := false
		o.mu.Lock()
		if !o.closed && o.sessionGen == sessGen {
			o.suppressPostDoneAudio = false
			o.turnSpokeOutput = false
			if o.hasActiveTask &&
				o.state != StateActing &&
				o.state != StateAwaitingApproval &&
				o.state != StateHumanActive &&
				o.state != StatePaused {
				if goal, ok := o.guard.TakeContinuationNudge(); ok {
					o.state = StateThinking
					o.thinkStart = time.Now()
					nudgeGoal = goal
					e := o.snapshotEventLocked("state")
					turnEv = &e
				}
			}
			if nudgeGoal == "" && o.state == StateThinking && o.cfg.Mode == LiveModeVoice {
				o.state = StateWatching
				e := o.snapshotEventLocked("state")
				turnEv = &e
			}
			if o.reconnectWhenIdle && !o.hasActiveTask && o.state == StateWatching {
				shouldGoAwayReconnect = true
			}
		}
		o.mu.Unlock()
		if turnEv != nil {
			o.deliverEvent(*turnEv)
		}
		if nudgeGoal != "" {
			go o.nudgeContinuation(sess, sessGen, nudgeGoal)
		}
		if shouldGoAwayReconnect && o.maybeReconnectOnGoAway(sessGen) {
			return false
		}
	}

	if ev.Err != nil {
		var chunkToCancel uint64
		var postEv *OrchestratorEvent
		shouldRecover := false
		o.mu.Lock()
		if !o.closed && o.sessionGen == sessGen {
			chunkToCancel = o.cancelInFlightLocked()
			if o.session == sess {
				o.session = nil
				o.sessionHasVideoFrame = false
			}
			if o.hasActiveTask && (o.state == StateThinking || o.state == StateActing || o.state == StateWatching) && o.reconnectAttempts < maxAutoReconnects {
				o.reconnectAttempts++
				o.frameEpoch++
				o.state = StateThinking
				shouldRecover = true
			} else if !o.hasActiveTask && (errors.Is(ev.Err, io.EOF) || errors.Is(ev.Err, io.ErrUnexpectedEOF)) {
				if o.state != StateHumanActive {
					o.state = StateIdle
				}
				e := o.snapshotEventLocked("state")
				postEv = &e
			} else {
				if o.state != StateHumanActive {
					o.state = StateIdle
				}
				e := o.snapshotEventLocked("error")
				e.Message = ev.Err.Error()
				postEv = &e
			}
		}
		o.mu.Unlock()
		o.cancelDriverChunk(chunkToCancel)
		_ = sess.Close()
		if shouldRecover {
			go o.recoverActiveSession()
			return false
		}
		if postEv != nil {
			o.deliverEvent(*postEv)
		}
		return false
	}

	return true
}

func (o *Orchestrator) dispatchToolCalls(sess LiveSession, sessGen uint64, calls []LiveToolCall) {
	o.mu.Lock()
	if o.closed || o.sessionGen != sessGen {
		o.mu.Unlock()
		return
	}

	if o.state == StateActing || o.state == StateAwaitingApproval {
		o.mu.Unlock()
		resps := make([]LiveToolResponse, len(calls))
		for i, c := range calls {
			resps[i] = fencedToolResponse(c)
		}
		_ = sess.SendToolResponses(context.Background(), resps)
		return
	}

	if o.state == StateHumanActive {
		o.mu.Unlock()
		resps := make([]LiveToolResponse, len(calls))
		for i, c := range calls {
			resps[i] = skippedToolResponse(c, "human_control_active")
		}
		_ = sess.SendToolResponses(context.Background(), resps)
		return
	}

	if !o.hasActiveTask && (o.state == StateIdle || isStandbyNoOpTool(calls[0].Name)) {
		o.mu.Unlock()
		resps := make([]LiveToolResponse, len(calls))
		for i, c := range calls {
			resps[i] = skippedToolResponse(c, "no_active_task")
		}
		_ = sess.SendToolResponses(context.Background(), resps)
		return
	}

	primary := calls[0]
	var extras []LiveToolCall
	if len(calls) > 1 {
		extras = append([]LiveToolCall(nil), calls[1:]...)
	}

	o.frameEpoch++
	epoch := o.frameEpoch
	o.turn++
	turn := o.turn
	o.reconnectAttempts = 0
	o.state = StateActing
	o.guard.OnToolDispatched()
	if !o.hasActiveTask {
		o.hasActiveTask = true
		if o.guard.Goal() == "" {
			o.guard.Start(primary.Name)
			o.guard.OnToolDispatched()
		}
	}
	inferLatencyMs := int64(0)
	if !o.thinkStart.IsZero() {
		inferLatencyMs = time.Since(o.thinkStart).Milliseconds()
	} else {
		o.thinkStart = time.Now()
	}
	actCtx, actCancel := context.WithCancel(context.Background())
	o.actCancel = actCancel
	screenW := o.screenW
	screenH := o.screenH
	o.mu.Unlock()

	go o.executeToolBatch(actCtx, sess, sessGen, epoch, turn, inferLatencyMs, screenW, screenH, primary, extras)
}

func (o *Orchestrator) executeToolBatch(
	ctx context.Context,
	sess LiveSession,
	sessGen uint64,
	epoch uint64,
	turn int,
	inferLatencyMs int64,
	screenW int,
	screenH int,
	primary LiveToolCall,
	extras []LiveToolCall,
) {
	o.videoSendMu.Lock()
	o.videoSendMu.Unlock()

	dec, decErr := decodeToolCall(primary, screenW, screenH)
	if decErr == nil && len(extras) > 0 && (dec.kind == toolKindActions || dec.kind == toolKindBatch) {
		extras = mergeSpeculativeToolCalls(&dec, extras, screenW, screenH)
	}

	o.mu.Lock()
	if o.closed || ctx.Err() != nil || o.frameEpoch != epoch || o.sessionGen != sessGen {
		o.mu.Unlock()
		return
	}
	var thoughtEv *OrchestratorEvent
	if dec.think != "" {
		e := o.snapshotEventLocked("thought")
		e.Turn = turn
		e.Note = dec.think
		e.Message = dec.think
		thoughtEv = &e
	}
	var parsedEv *OrchestratorEvent
	if decErr == nil {
		e := o.snapshotEventLocked("action_parsed")
		e.Turn = turn
		e.ActionLine = dec.actionLine
		e.Note = dec.think
		e.CursorX = dec.cursorX
		e.CursorY = dec.cursorY
		e.HasCursor = dec.hasCursor
		parsedEv = &e
	}
	o.mu.Unlock()

	if thoughtEv != nil {
		o.deliverEvent(*thoughtEv)
	}
	if parsedEv != nil {
		o.deliverEvent(*parsedEv)
	}

	if decErr != nil {
		o.mu.Lock()
		o.guard.OnStepOutcome(true)
		o.mu.Unlock()
		frame, _ := o.captureFrame(ctx, "latest", nil)
		jpegs := nonEmptyFrames(frame)
		resp := o.buildResponseMap(ctx, sessGen, map[string]any{
			"ok":    false,
			"error": decErr.Error(),
		}, frame.Status, true)
		o.finishToolTurn(ctx, sess, sessGen, epoch, turn, inferLatencyMs, primary, extras, dec, frame, jpegs, resp, StateThinking, nil)
		return
	}

	if dec.kind == toolKindActions || dec.kind == toolKindBatch {
		if refused := o.applySemanticAndDeadClickGuards(ctx, &dec, screenW); refused != nil {
			o.mu.Lock()
			o.guard.OnStepOutcome(true)
			o.mu.Unlock()
			frame, _ := o.captureFrame(ctx, "latest", nil)
			jpegs := nonEmptyFrames(frame)
			resp := o.buildResponseMap(ctx, sessGen, refused, FrameNoChange, true)
			o.finishToolTurn(ctx, sess, sessGen, epoch, turn, inferLatencyMs, primary, extras, dec, frame, jpegs, resp, StateThinking, nil)
			return
		}
		if hrAct, hrReason, intercepted := o.probeHighRisk(ctx, dec.actions); intercepted {
			o.parkForHighRiskApproval(ctx, sess, sessGen, epoch, turn, primary, extras, dec, hrAct, hrReason)
			return
		}
	}

	var execEv *OrchestratorEvent
	o.mu.Lock()
	if !o.closed && ctx.Err() == nil && o.frameEpoch == epoch && o.sessionGen == sessGen {
		e := o.snapshotEventLocked("executing")
		e.Turn = turn
		e.ActionLine = dec.actionLine
		e.Note = dec.think
		e.CursorX = dec.cursorX
		e.CursorY = dec.cursorY
		e.HasCursor = dec.hasCursor
		execEv = &e
	}
	o.mu.Unlock()

	if execEv == nil {
		return
	}
	o.deliverEvent(*execEv)

	switch dec.kind {
	case toolKindActions, toolKindBatch:
		o.runDriverChunkTool(ctx, sess, sessGen, epoch, turn, inferLatencyMs, primary, extras, dec, false)

	case toolKindZoom:
		frame, err := o.captureFrame(ctx, "zoom", &dec.zoomBox)
		if ctx.Err() != nil {
			return
		}
		rawJPEG := latestFrameBytes(frame)
		var outJPEGs [][]byte
		if len(rawJPEG) > 0 {
			outJPEG := rawJPEG
			if stamped, stampErr := StampZoomRuler(rawJPEG, dec.normX1, dec.normY1, dec.normX2, dec.normY2); stampErr == nil && len(stamped) > 0 {
				outJPEG = stamped
			}
			outJPEGs = [][]byte{outJPEG}
		}
		fields := map[string]any{
			"ok": err == nil,
			"zoom_box_norm": map[string]int{
				"x1": int(dec.normX1),
				"y1": int(dec.normY1),
				"x2": int(dec.normX2),
				"y2": int(dec.normY2),
			},
		}
		if err != nil {
			fields["error"] = err.Error()
		}
		resp := o.buildResponseMap(ctx, sessGen, fields, frame.Status, false)
		postEv := &OrchestratorEvent{
			Type:        "zoom",
			Turn:        turn,
			ActionLine:  dec.actionLine,
			FrameStatus: frame.Status,
		}
		o.finishToolTurn(ctx, sess, sessGen, epoch, turn, inferLatencyMs, primary, extras, dec, frame, outJPEGs, resp, StateThinking, postEv)

	case toolKindPointAt:
		resp := o.buildResponseMap(ctx, sessGen, map[string]any{
			"ok":    true,
			"label": dec.text,
		}, "", false)
		postEv := &OrchestratorEvent{
			Type:       "point_at",
			Turn:       turn,
			ActionLine: dec.actionLine,
			CursorX:    dec.pointX,
			CursorY:    dec.pointY,
			HasCursor:  true,
			Message:    dec.text,
		}
		o.finishToolTurn(ctx, sess, sessGen, epoch, turn, inferLatencyMs, primary, extras, dec, FrameBundle{Status: FrameStatic}, nil, resp, StateThinking, postEv)

	case toolKindOpenApp:
		frame, openFields := o.executeOpenApp(ctx, dec.text)
		if ctx.Err() != nil || openFields == nil {
			return
		}
		okOpen, _ := openFields["ok"].(bool)
		o.mu.Lock()
		o.axCache.Invalidate()
		o.guard.OnStepOutcome(!okOpen)
		o.mu.Unlock()
		jpegs := nonEmptyFrames(frame)
		resp := o.buildResponseMap(ctx, sessGen, openFields, frame.Status, true)
		o.finishToolTurn(ctx, sess, sessGen, epoch, turn, inferLatencyMs, primary, extras, dec, frame, jpegs, resp, StateThinking, nil)

	case toolKindWaitScreen:
		var frame FrameBundle
		usedDriverWait := false
		if o.driver != nil && dec.waitMs > 0 {
			o.mu.Lock()
			if o.closed || ctx.Err() != nil || o.frameEpoch != epoch || o.sessionGen != sessGen {
				o.mu.Unlock()
				return
			}
			o.nextChunkID++
			chunkID := o.nextChunkID
			o.activeChunk = chunkID
			o.mu.Unlock()

			res, err := o.driver.ExecuteChunk(ctx, ExecuteChunkRequest{
				ChunkID: chunkID,
				Actions: []Action{{A: "wait", MS: dec.waitMs}},
			})

			o.mu.Lock()
			if o.activeChunk == chunkID {
				o.activeChunk = 0
			}
			o.mu.Unlock()

			if ctx.Err() != nil {
				return
			}
			if err == nil {
				usedDriverWait = true
				frame = res.Frame
				if frame.Width > 0 && frame.Height > 0 {
					o.mu.Lock()
					o.screenW = frame.Width
					o.screenH = frame.Height
					o.mu.Unlock()
				}
				if frame.Status == "" {
					frame.Status = FrameStatic
				}
			}
		}
		if !usedDriverWait {
			if dec.waitMs > 0 && !sleepWithContext(ctx, time.Duration(dec.waitMs)*time.Millisecond) {
				return
			}
			frame, _ = o.captureFrame(ctx, "latest", nil)
			if ctx.Err() != nil {
				return
			}
		}
		jpegs := nonEmptyFrames(frame)
		if usedDriverWait && len(jpegs) == 0 {
			if fallbackFrame, capErr := o.captureFrame(ctx, "latest", nil); capErr == nil {
				frame.PNGs = fallbackFrame.PNGs
				jpegs = nonEmptyFrames(frame)
			}
		}
		o.mu.Lock()
		o.guard.OnStepOutcome(false)
		if frame.Status != FrameNoChange {
			o.axCache.Invalidate()
		}
		o.mu.Unlock()
		includeAX := frame.Status != FrameNoChange
		resp := o.buildResponseMap(ctx, sessGen, map[string]any{
			"ok":        true,
			"waited_ms": dec.waitMs,
		}, frame.Status, includeAX)
		o.finishToolTurn(ctx, sess, sessGen, epoch, turn, inferLatencyMs, primary, extras, dec, frame, jpegs, resp, StateWatching, nil)

	case toolKindAskUser:
		resp := map[string]any{
			"ok":     true,
			"status": "awaiting_user_reply",
		}
		postEv := &OrchestratorEvent{
			Type:           "ask",
			Turn:           turn,
			ActionLine:     dec.actionLine,
			TranscriptRole: "agent",
			Message:        dec.text,
		}
		o.finishToolTurn(ctx, sess, sessGen, epoch, turn, inferLatencyMs, primary, extras, dec, FrameBundle{Status: FrameStatic}, nil, resp, StatePaused, postEv)

	case toolKindDone:
		o.mu.Lock()
		holdDone := o.guard.ConsumeDoneHold()
		o.mu.Unlock()
		if holdDone {
			frame, _ := o.captureFrame(ctx, "latest", nil)
			if ctx.Err() != nil {
				return
			}
			jpegs := nonEmptyFrames(frame)
			resp := o.buildResponseMap(ctx, sessGen, map[string]any{
				"ok":        false,
				"hold_done": true,
				"reason":    "previous_step_uncertain_verify_screen",
			}, frame.Status, true)
			o.finishToolTurn(ctx, sess, sessGen, epoch, turn, inferLatencyMs, primary, extras, dec, frame, jpegs, resp, StateThinking, nil)
			return
		}
		o.mu.Lock()
		alreadySpoke := o.turnSpokeOutput || o.turnAudioBytesOut > 0
		if alreadySpoke && o.cfg.Mode == LiveModeVoice {
			o.suppressPostDoneAudio = true
		}
		o.mu.Unlock()
		resp := map[string]any{
			"ok": true,
		}
		if alreadySpoke {
			resp["already_spoken_to_user"] = true
			resp["do_not_repeat"] = true
		}
		postEv := &OrchestratorEvent{
			Type:       "done",
			Turn:       turn,
			ActionLine: dec.actionLine,
			Message:    dec.text,
		}
		o.finishToolTurn(ctx, sess, sessGen, epoch, turn, inferLatencyMs, primary, extras, dec, FrameBundle{Status: FrameStatic}, nil, resp, StateIdle, postEv)
	}
}

func (o *Orchestrator) runDriverChunkTool(
	ctx context.Context,
	sess LiveSession,
	sessGen uint64,
	epoch uint64,
	turn int,
	inferLatencyMs int64,
	primary LiveToolCall,
	extras []LiveToolCall,
	dec decodedTool,
	approved bool,
) {
	if o.driver == nil {
		o.mu.Lock()
		o.guard.OnStepOutcome(true)
		o.mu.Unlock()
		resp := o.buildResponseMap(ctx, sessGen, map[string]any{
			"ok":    false,
			"error": "action_driver_unavailable",
		}, FrameStatic, false)
		o.finishToolTurn(ctx, sess, sessGen, epoch, turn, inferLatencyMs, primary, extras, dec, FrameBundle{Status: FrameStatic}, nil, resp, StateThinking, nil)
		return
	}

	o.mu.Lock()
	if o.closed || ctx.Err() != nil || o.frameEpoch != epoch || o.sessionGen != sessGen {
		o.mu.Unlock()
		return
	}
	o.nextChunkID++
	chunkID := o.nextChunkID
	o.activeChunk = chunkID
	o.mu.Unlock()

	req := ExecuteChunkRequest{
		ChunkID:            chunkID,
		Actions:            dec.actions,
		AbortDiffThreshold: dec.abortDiffThreshold,
		Approved:           approved,
	}
	res, err := o.driver.ExecuteChunk(ctx, req)

	o.mu.Lock()
	if o.activeChunk == chunkID {
		o.activeChunk = 0
	}
	o.mu.Unlock()

	if ctx.Err() != nil {
		return
	}

	if res.Frame.Width > 0 && res.Frame.Height > 0 {
		o.mu.Lock()
		o.screenW = res.Frame.Width
		o.screenH = res.Frame.Height
		o.mu.Unlock()
	}

	if !approved && err == nil && res.HighRiskIntercept != nil {
		idx := res.HighRiskIntercept.Index
		hrAct := dec.actions[0]
		if idx >= 0 && idx < len(dec.actions) {
			hrAct = dec.actions[idx]
		}
		hrAct.Risk = RiskHigh
		reason := formatElementHighRiskReason(res.HighRiskIntercept.Title, "", res.HighRiskIntercept.Role)
		o.parkForHighRiskApproval(ctx, sess, sessGen, epoch, turn, primary, extras, dec, hrAct, reason)
		return
	}

	frame := res.Frame
	jpegs := nonEmptyFrames(frame)
	if len(jpegs) == 0 && ctx.Err() == nil {
		if fallbackFrame, capErr := o.captureFrame(ctx, "latest", nil); capErr == nil {
			if frame.Status == "" {
				frame.Status = fallbackFrame.Status
			}
			jpegs = nonEmptyFrames(fallbackFrame)
		}
	}
	if frame.Status == "" {
		frame.Status = FrameStatic
	}

	dec.executedActions = res.ExecutedCount
	dec.abortedReason = res.AbortedReason

	fields := map[string]any{
		"ok": err == nil,
	}
	if dec.snappedTo != "" {
		fields["snapped_to"] = dec.snappedTo
	}
	if dec.kind == toolKindBatch || len(dec.speculativeCalls) > 0 || res.AbortedReason != "" {
		fields["executed_count"] = res.ExecutedCount
	}
	if res.AbortedReason != "" {
		fields["aborted_reason"] = res.AbortedReason
	}
	if err != nil {
		fields["error"] = err.Error()
	}

	effectiveFrame := frame
	if effectiveFrame.Status == FrameNoChange && effectiveFrame.DiffRatio > 0 {
		effectiveFrame.Status = FrameStatic
	}
	changed := effectiveFrame.Status != FrameNoChange
	axPressSucceeded := strings.EqualFold(res.LayerUsed, "AX") && err == nil && res.ExecutedCount > 0
	o.mu.Lock()
	o.guard.OnStepOutcome(err != nil || (!changed && !axPressSucceeded))
	if changed || axPressSucceeded {
		o.axCache.Invalidate()
	}
	o.mu.Unlock()
	o.recordChunkClickOutcome(dec.actions, changed || axPressSucceeded)

	includeAX := changed || axPressSucceeded
	resp := o.buildResponseMap(ctx, sessGen, fields, effectiveFrame.Status, includeAX)
	o.finishToolTurn(ctx, sess, sessGen, epoch, turn, inferLatencyMs, primary, extras, dec, effectiveFrame, jpegs, resp, StateThinking, nil)
}

func (o *Orchestrator) applySemanticAndDeadClickGuards(ctx context.Context, dec *decodedTool, screenW int) map[string]any {
	if len(dec.actions) == 0 {
		return nil
	}

	if lastClick, ok := pureClickBatchTarget(dec.actions); ok {
		o.mu.Lock()
		refuseDead := o.deadClicks.ShouldRefuse(lastClick.X, lastClick.Y)
		o.mu.Unlock()
		if refuseDead {
			return map[string]any{
				"ok":         false,
				"dead_click": true,
				"error":      "refused: the last two clicks at this exact spot produced NO_CHANGE; inspect the newest frame and choose a different target or action",
			}
		}
	}

	if o.driver == nil {
		return nil
	}

	var cachedSnap AXSnapshot
	snapFetched := false
	snapped := false

	for i := range dec.actions {
		act := &dec.actions[i]
		if !isClickActionVerb(act.A) || strings.TrimSpace(act.Target) == "" {
			continue
		}
		probeCtx, cancel := context.WithTimeout(ctx, highRiskProbeTimeout)
		under, _ := o.driver.GetElementAt(probeCtx, act.X, act.Y)
		cancel()
		if ctx.Err() != nil {
			return nil
		}

		check := DecideCheckedClick(act.X, act.Y, act.Target, under, AXSnapshot{}, screenW)
		if check.Outcome != ClickCheckHit {
			if !snapFetched {
				cachedSnap = o.getCachedAXSnapshot(ctx)
				snapFetched = true
			}
			if ctx.Err() != nil {
				return nil
			}
			check = DecideCheckedClick(act.X, act.Y, act.Target, under, cachedSnap, screenW)
		}
		switch check.Outcome {
		case ClickCheckMoved:
			act.X = check.SnapX
			act.Y = check.SnapY
			dec.snappedTo = check.SnapLabel
			snapped = true
			o.mu.Lock()
			o.wrongClick.Clear()
			o.mu.Unlock()

		case ClickCheckWrong:
			o.mu.Lock()
			confirmedRetry := o.wrongClick.Matches(act.X, act.Y)
			if confirmedRetry {
				o.wrongClick.Clear()
			} else {
				o.wrongClick.Set(act.X, act.Y)
			}
			o.mu.Unlock()
			if !confirmedRetry {
				return map[string]any{
					"ok":              false,
					"not_clicked":     true,
					"expected_target": act.Target,
					"under_cursor":    check.UnderLabel,
					"under_role":      check.UnderRole,
					"error":           fmt.Sprintf("not clicked: aimed at %q (%s) instead of %q; inspect the newest frame and re-aim (or repeat the exact same click to confirm)", check.UnderLabel, check.UnderRole, act.Target),
				}
			}

		default:
			o.mu.Lock()
			o.wrongClick.Clear()
			o.mu.Unlock()
		}
	}

	if snapped {
		if dec.kind == toolKindBatch || len(dec.speculativeCalls) > 0 {
			dec.actionLine = fmt.Sprintf("batch(%d): %s", len(dec.actions), formatActionLines(dec.actions))
		} else {
			dec.actionLine = formatActionLines(dec.actions)
		}
		dec.cursorX, dec.cursorY, dec.hasCursor = lastCursorFromActions(dec.actions)
	}
	return nil
}

func (o *Orchestrator) recordChunkClickOutcome(actions []Action, changed bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if changed {
		o.deadClicks.Reset()
		o.wrongClick.Clear()
		return
	}
	if lastClick, ok := pureClickBatchTarget(actions); ok {
		o.deadClicks.RecordOutcome(lastClick.X, lastClick.Y, false)
	}
}

func pureClickBatchTarget(actions []Action) (Action, bool) {
	if len(actions) == 0 {
		return Action{}, false
	}
	for _, act := range actions {
		if !isClickActionVerb(act.A) {
			return Action{}, false
		}
	}
	return actions[len(actions)-1], true
}

func isClickActionVerb(verb string) bool {
	return verb == "click" || verb == "dbl" || verb == "rclick"
}

func (o *Orchestrator) executeApprovedPending(ctx context.Context, epoch uint64, p *pendingApproval) {
	var execEv *OrchestratorEvent
	o.mu.Lock()
	if !o.closed && ctx.Err() == nil && o.frameEpoch == epoch && o.sessionGen == p.sessionGen {
		e := o.snapshotEventLocked("executing")
		e.Turn = p.turn
		e.ActionLine = p.decoded.actionLine
		e.Note = p.decoded.think
		e.CursorX = p.decoded.cursorX
		e.CursorY = p.decoded.cursorY
		e.HasCursor = p.decoded.hasCursor
		execEv = &e
	}
	o.mu.Unlock()

	if execEv == nil {
		return
	}
	o.deliverEvent(*execEv)

	o.runDriverChunkTool(ctx, p.sess, p.sessionGen, epoch, p.turn, 0, p.call, p.extraCalls, p.decoded, true)
}

func (o *Orchestrator) parkForHighRiskApproval(
	ctx context.Context,
	sess LiveSession,
	sessGen uint64,
	epoch uint64,
	turn int,
	primary LiveToolCall,
	extras []LiveToolCall,
	dec decodedTool,
	hrAct Action,
	reason string,
) {
	var hrEv *OrchestratorEvent
	o.mu.Lock()
	if o.closed || ctx.Err() != nil || o.frameEpoch != epoch || o.sessionGen != sessGen {
		o.mu.Unlock()
		return
	}
	o.actCancel = nil
	o.state = StateAwaitingApproval
	hrLine := hrAct.DSLLine()
	o.pending = &pendingApproval{
		sess:               sess,
		sessionGen:         sessGen,
		turn:               turn,
		call:               primary,
		extraCalls:         extras,
		decoded:            dec,
		highRiskActionLine: hrLine,
		reason:             reason,
	}
	e := o.snapshotEventLocked("high_risk")
	e.Turn = turn
	e.ActionLine = dec.actionLine
	e.HighRiskAction = hrLine
	e.HighRiskReason = reason
	if cx, cy, ok := hrAct.TargetPoint(); ok {
		e.CursorX = cx
		e.CursorY = cy
		e.HasCursor = true
	}
	hrEv = &e
	o.mu.Unlock()

	if hrEv != nil {
		o.deliverEvent(*hrEv)
	}
}

func (o *Orchestrator) finishToolTurn(
	ctx context.Context,
	sess LiveSession,
	sessGen uint64,
	epoch uint64,
	turn int,
	inferLatencyMs int64,
	primary LiveToolCall,
	extras []LiveToolCall,
	dec decodedTool,
	frame FrameBundle,
	jpegs [][]byte,
	respMap map[string]any,
	nextState ControlState,
	postEv *OrchestratorEvent,
) {
	o.mu.Lock()
	if o.closed || ctx.Err() != nil || o.frameEpoch != epoch || o.sessionGen != sessGen {
		o.mu.Unlock()
		return
	}
	hasFrame := false
	for _, jpg := range jpegs {
		if len(jpg) > 0 {
			hasFrame = true
			o.recordSentFrameLocked(jpg)
		}
	}
	if hasFrame {
		now := time.Now()
		var deltaMs int64
		if !o.lastFrameSentAt.IsZero() {
			deltaMs = now.Sub(o.lastFrameSentAt).Milliseconds()
		}
		o.lastFrameSentAt = now
		if respMap != nil {
			respMap["frame_epoch"] = epoch
			respMap["delta_ms"] = deltaMs
		}
	}
	latencyMs := inferLatencyMs
	if latencyMs <= 0 && !o.thinkStart.IsZero() {
		latencyMs = time.Since(o.thinkStart).Milliseconds()
	}
	promptToks := o.lastPromptTokens
	cachedToks := o.lastCachedTokens
	respToks := o.lastResponseTokens
	videoFrames := o.turnVideoFrames
	audioBytes := o.turnAudioBytesOut

	o.lastPromptTokens = 0
	o.lastCachedTokens = 0
	o.lastResponseTokens = 0
	o.turnVideoFrames = 0
	o.turnAudioBytesOut = 0
	o.turnSpokeOutput = false
	o.mu.Unlock()

	responses := make([]LiveToolResponse, 0, 1+len(dec.speculativeCalls)+len(extras))
	responses = append(responses, LiveToolResponse{
		ID:       primary.ID,
		Name:     primary.Name,
		Response: respMap,
		JPEGs:    jpegs,
	})
	abortReason := dec.abortedReason
	if abortReason == "" {
		abortReason = "aborted_mid_speculation_screen_changed"
	}
	for _, spec := range dec.speculativeCalls {
		switch {
		case dec.executedActions >= spec.endIdx:
			responses = append(responses, LiveToolResponse{
				ID:   spec.call.ID,
				Name: spec.call.Name,
				Response: map[string]any{
					"ok":          true,
					"speculative": true,
				},
			})
		case dec.executedActions > spec.startIdx:
			responses = append(responses, LiveToolResponse{
				ID:   spec.call.ID,
				Name: spec.call.Name,
				Response: map[string]any{
					"ok":             false,
					"executed_count": dec.executedActions - spec.startIdx,
					"aborted_reason": abortReason,
				},
			})
		default:
			responses = append(responses, skippedToolResponse(spec.call, abortReason))
		}
	}
	for _, extra := range extras {
		responses = append(responses, fencedToolResponse(extra))
	}

	sendErr := sess.SendToolResponses(ctx, responses)

	var chunkDoneEv *OrchestratorEvent
	var finalEv *OrchestratorEvent
	var errEv *OrchestratorEvent
	o.mu.Lock()
	if !o.closed && ctx.Err() == nil && o.frameEpoch == epoch && o.sessionGen == sessGen {
		o.actCancel = nil
		o.thinkStart = time.Now()
		if dec.kind == toolKindDone && nextState == StateIdle {
			o.hasActiveTask = false
			o.guard.Reset()
			if dec.text != "" {
				o.memory.Record("agent", dec.text)
			}
		}
		if sendErr != nil && o.hasActiveTask && !(dec.kind == toolKindDone && nextState == StateIdle) && dec.kind != toolKindAskUser && o.reconnectAttempts < maxAutoReconnects {
			o.reconnectAttempts++
			if o.session == sess {
				o.session = nil
				o.sessionHasVideoFrame = false
			}
			o.state = StateThinking
			o.mu.Unlock()
			_ = sess.Close()
			go o.recoverActiveSession()
			return
		}
		o.state = nextState
		if sendErr == nil && o.hasActiveTask && nextState == StateThinking {
			o.guard.ExpectNextAction()
		}

		cd := o.snapshotEventLocked("chunk_done")
		cd.Turn = turn
		cd.ActionLine = dec.actionLine
		cd.Note = dec.think
		cd.FrameStatus = frame.Status
		cd.CursorX = dec.cursorX
		cd.CursorY = dec.cursorY
		cd.HasCursor = dec.hasCursor
		cd.LatencyMs = latencyMs
		cd.PromptTokens = promptToks
		cd.CachedTokens = cachedToks
		cd.ResponseTokens = respToks
		cd.VideoFrames = videoFrames
		cd.AudioBytesOut = audioBytes
		cd.FrameEpoch = epoch
		chunkDoneEv = &cd

		if postEv != nil {
			pe := o.snapshotEventLocked(postEv.Type)
			pe.Turn = turn
			if postEv.ActionLine != "" {
				pe.ActionLine = postEv.ActionLine
			}
			if postEv.FrameStatus != "" {
				pe.FrameStatus = postEv.FrameStatus
			}
			if postEv.HasCursor {
				pe.CursorX = postEv.CursorX
				pe.CursorY = postEv.CursorY
				pe.HasCursor = true
			}
			if postEv.TranscriptRole != "" {
				pe.TranscriptRole = postEv.TranscriptRole
			}
			if postEv.Message != "" {
				pe.Message = postEv.Message
			}
			finalEv = &pe
		}
		if sendErr != nil {
			ee := o.snapshotEventLocked("error")
			ee.Message = sendErr.Error()
			errEv = &ee
		}
	}
	o.mu.Unlock()

	if chunkDoneEv != nil {
		o.deliverEvent(*chunkDoneEv)
	}
	if finalEv != nil {
		o.deliverEvent(*finalEv)
	}
	if errEv != nil {
		o.deliverEvent(*errEv)
	}
	if sendErr == nil && dec.kind == toolKindDone && nextState == StateIdle {
		o.maybeReconnectOnGoAway(sessGen)
	}
}

func (o *Orchestrator) probeHighRisk(_ context.Context, actions []Action) (Action, string, bool) {
	for _, act := range actions {
		if act.IsHighRisk() {
			marked := act
			marked.Risk = RiskHigh
			return marked, "confirm_destructive flagged by model", true
		}
	}
	return Action{}, "", false
}

func formatElementHighRiskReason(title, desc, role string) string {
	label := strings.TrimSpace(title)
	if label == "" {
		label = strings.TrimSpace(desc)
	}
	r := strings.TrimSpace(role)
	switch {
	case label != "" && r != "":
		return fmt.Sprintf("high-risk target %q (%s)", label, r)
	case label != "":
		return fmt.Sprintf("high-risk target %q", label)
	case r != "":
		return fmt.Sprintf("high-risk target (%s)", r)
	default:
		return "high-risk target detected"
	}
}

func (o *Orchestrator) buildResponseMap(ctx context.Context, _ uint64, base map[string]any, status FrameStatus, includeAX bool) map[string]any {
	out := make(map[string]any, len(base)+3)
	for k, v := range base {
		out[k] = v
	}
	if status != "" {
		out["frame_status"] = string(status)
	}
	o.mu.Lock()
	pinned := o.guard.PinnedGoal()
	var recentContext string
	if o.needsGoalReanchor && o.hasActiveTask {
		o.needsGoalReanchor = false
		recentContext = o.memory.Format()
	}
	o.mu.Unlock()
	if pinned != "" {
		out["pinned_goal"] = pinned
	}
	if recentContext != "" {
		out["recent_context"] = "Continue from the current screen without repeating completed steps. " + recentContext
	}
	if includeAX {
		if axText := o.captureNormalizedAX(ctx); axText != "" {
			h := sha256.Sum256([]byte(axText))
			o.mu.Lock()
			unchanged := o.hasAXHash && o.lastAXHash == h
			if !unchanged {
				o.lastAXHash = h
				o.hasAXHash = true
			}
			o.mu.Unlock()
			if !unchanged {
				out["ax_snapshot"] = axText
			}
		}
	}
	return out
}

func (o *Orchestrator) captureFrame(ctx context.Context, mode string, zoomBox *NormBox) (FrameBundle, error) {
	if o.driver == nil {
		return FrameBundle{}, errors.New("driver is nil")
	}
	frame, err := o.driver.Capture(ctx, mode, zoomBox)
	if err == nil && frame.Width > 0 && frame.Height > 0 && mode != "zoom" {
		o.mu.Lock()
		o.screenW = frame.Width
		o.screenH = frame.Height
		o.mu.Unlock()
	}
	return frame, err
}

func (o *Orchestrator) getCachedAXSnapshot(ctx context.Context) AXSnapshot {
	now := time.Now()
	o.mu.Lock()
	if snap, ok := o.axCache.Get(now, axCacheTTL); ok {
		o.mu.Unlock()
		return snap
	}
	o.mu.Unlock()

	provider, ok := o.driver.(AXSnapshotProvider)
	if !ok || provider == nil {
		return AXSnapshot{}
	}
	axCtx, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	snap, err := provider.CaptureAXSnapshot(axCtx)
	cancel()
	if err != nil {
		return AXSnapshot{}
	}
	o.mu.Lock()
	o.axCache.Set(snap, time.Now())
	o.mu.Unlock()
	return snap
}

func (o *Orchestrator) captureNormalizedAX(ctx context.Context) string {
	provider, ok := o.driver.(AXSnapshotProvider)
	if !ok || provider == nil {
		return ""
	}
	axCtx, cancel := context.WithTimeout(ctx, 750*time.Millisecond)
	snap, err := provider.CaptureAXSnapshot(axCtx)
	cancel()
	if err != nil {
		return ""
	}
	o.mu.Lock()
	o.axCache.Set(snap, time.Now())
	sw, sh := o.screenW, o.screenH
	o.mu.Unlock()
	return FormatNormalizedAXSnapshot(snap, sw, sh, maxAXSnapshotItems)
}

func (o *Orchestrator) watchMinIntervalLocked() time.Duration {
	fps := o.cfg.WatchFPS
	if fps <= 0 {
		fps = DefaultWatchFPS
	}
	return time.Duration(float64(time.Second) / fps)
}

func (o *Orchestrator) recordSentFrameLocked(jpeg []byte) {
	o.sessionHasVideoFrame = true
	o.turnVideoFrames++
	o.lastWatchHash = sha256.Sum256(jpeg)
	o.hasWatchHash = true
	o.lastWatchTime = time.Now()
}

func (o *Orchestrator) cancelInFlightLocked() uint64 {
	if o.actCancel != nil {
		o.actCancel()
		o.actCancel = nil
	}
	chunk := o.activeChunk
	o.activeChunk = 0
	return chunk
}

func (o *Orchestrator) cancelDriverChunk(chunkID uint64) {
	if chunkID == 0 || o.driver == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	_ = o.driver.CancelChunk(ctx, chunkID)
}

func (o *Orchestrator) detachSessionLocked() LiveSession {
	sess := o.session
	o.session = nil
	o.sessionGen++
	o.sessionHasVideoFrame = false
	o.hasWatchHash = false
	o.lastWatchTime = time.Time{}
	return sess
}

func (o *Orchestrator) maybeReconnectOnGoAway(sessGen uint64) bool {
	o.mu.Lock()
	if o.closed || o.sessionGen != sessGen || !o.reconnectWhenIdle || o.hasActiveTask {
		o.mu.Unlock()
		return false
	}
	if o.warmCancel != nil {
		o.warmCancel()
		o.warmCancel = nil
	}
	o.reconnectWhenIdle = false
	oldSess := o.detachSessionLocked()
	if o.state != StateHumanActive {
		o.state = StateIdle
	}
	stateEv := o.snapshotEventLocked("state")
	o.mu.Unlock()

	if oldSess != nil {
		_ = oldSess.Close()
	}
	o.deliverEvent(stateEv)
	go o.WarmStart()
	return true
}

func (o *Orchestrator) recoverActiveSession() {
	ctx := context.Background()
	sess, sessGen, err := o.ensureSession(ctx)
	if err != nil {
		var errEv *OrchestratorEvent
		o.mu.Lock()
		if !o.closed {
			if o.state != StateHumanActive {
				o.state = StateIdle
			}
			e := o.snapshotEventLocked("error")
			e.Message = err.Error()
			errEv = &e
		}
		o.mu.Unlock()
		if errEv != nil {
			o.deliverEvent(*errEv)
		}
		return
	}

	frame, _ := o.captureFrame(ctx, "latest", nil)
	jpeg := latestFrameBytes(frame)
	axText := o.captureNormalizedAX(ctx)

	o.mu.Lock()
	if o.closed || !o.hasActiveTask || o.sessionGen != sessGen || o.session != sess {
		o.mu.Unlock()
		return
	}
	o.state = StateThinking
	o.thinkStart = time.Now()
	if len(jpeg) > 0 {
		o.recordSentFrameLocked(jpeg)
	}
	taskSnap := o.guard.PinnedGoal()
	recentCtx := o.memory.Format()
	o.mu.Unlock()

	resumePrompt := "Session reconnected. Continue from current screen: " + taskSnap
	if recentCtx != "" {
		resumePrompt += "\nRecent context: " + recentCtx
	}
	payload := formatInstructionPayload(resumePrompt, axText)
	if sendErr := sess.SendInitialTurn(ctx, jpeg, payload); sendErr != nil {
		o.emitError(sendErr.Error())
	}
}

func (o *Orchestrator) nudgeContinuation(sess LiveSession, sessGen uint64, goal string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	frame, _ := o.captureFrame(ctx, "latest", nil)
	jpeg := latestFrameBytes(frame)

	o.mu.Lock()
	if o.closed || o.sessionGen != sessGen || o.session != sess || !o.hasActiveTask || o.state != StateThinking {
		o.mu.Unlock()
		return
	}
	if len(jpeg) > 0 {
		o.recordSentFrameLocked(jpeg)
	}
	o.mu.Unlock()

	msg := fmt.Sprintf("[TASK CONTINUATION]\nActive goal: %s\nInspect the current screen and execute the next required UI action tool call, or call done/ask_user if finished or blocked.", goal)
	if err := sess.SendInitialTurn(ctx, jpeg, msg); err != nil {
		o.emitError(err.Error())
	}
}

func mergeSpeculativeToolCalls(primary *decodedTool, extras []LiveToolCall, screenW, screenH int) []LiveToolCall {
	if primary == nil || len(extras) == 0 || (primary.kind != toolKindActions && primary.kind != toolKindBatch) {
		return extras
	}
	consumed := 0
	for _, extra := range extras {
		extraDec, err := decodeToolCall(extra, screenW, screenH)
		if err != nil || (extraDec.kind != toolKindActions && extraDec.kind != toolKindBatch) || len(extraDec.actions) == 0 {
			break
		}
		startIdx := len(primary.actions)
		primary.actions = append(primary.actions, extraDec.actions...)
		endIdx := len(primary.actions)
		primary.speculativeCalls = append(primary.speculativeCalls, speculativeCallRange{
			call:     extra,
			startIdx: startIdx,
			endIdx:   endIdx,
		})
		consumed++
	}
	if consumed == 0 {
		return extras
	}
	if primary.abortDiffThreshold <= 0 {
		primary.abortDiffThreshold = DefaultBatchAbortDiffThreshold
	}
	primary.actionLine = fmt.Sprintf("batch(%d): %s", len(primary.actions), formatActionLines(primary.actions))
	primary.cursorX, primary.cursorY, primary.hasCursor = lastCursorFromActions(primary.actions)
	return extras[consumed:]
}

func (o *Orchestrator) snapshotEventLocked(eventType string) OrchestratorEvent {
	return OrchestratorEvent{
		Type:          eventType,
		State:         o.state,
		Model:         o.cfg.Model,
		LiveConnected: !o.closed && o.session != nil,
		LiveMode:      o.cfg.Mode,
		FrameEpoch:    o.frameEpoch,
		Turn:          o.turn,
		HasActiveTask: o.hasActiveTask,
		ActiveTask:    o.guard.Goal(),
	}
}

func (o *Orchestrator) emitError(msg string) {
	o.mu.Lock()
	ev := o.snapshotEventLocked("error")
	ev.Message = msg
	o.mu.Unlock()
	o.deliverEvent(ev)
}

func (o *Orchestrator) deliverEvent(ev OrchestratorEvent) {
	if o.onEvent != nil {
		o.onEvent(ev)
	}
}

func isStandbyNoOpTool(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "wait_screen", "wait", "done":
		return true
	default:
		return false
	}
}

func fencedToolResponse(call LiveToolCall) LiveToolResponse {
	return skippedToolResponse(call, "fenced_inspect_updated_frame")
}

func skippedToolResponse(call LiveToolCall, reason string) LiveToolResponse {
	return LiveToolResponse{
		ID:   call.ID,
		Name: call.Name,
		Response: map[string]any{
			"skipped": reason,
		},
	}
}

func nonEmptyFrames(frame FrameBundle) [][]byte {
	var out [][]byte
	for _, b := range frame.PNGs {
		if len(b) > 0 {
			out = append(out, b)
		}
	}
	return out
}

func latestFrameBytes(frame FrameBundle) []byte {
	for i := len(frame.PNGs) - 1; i >= 0; i-- {
		if len(frame.PNGs[i]) > 0 {
			return frame.PNGs[i]
		}
	}
	return nil
}

func formatInstructionPayload(instruction, axText string) string {
	var b strings.Builder
	b.WriteString("Task: ")
	b.WriteString(instruction)
	if strings.TrimSpace(axText) != "" {
		b.WriteByte('\n')
		b.WriteString(axText)
	}
	return b.String()
}

func formatSteerPayload(instruction, axText string) string {
	var b strings.Builder
	b.WriteString("[USER STEER / BARGE-IN] ")
	b.WriteString(instruction)
	if strings.TrimSpace(axText) != "" {
		b.WriteByte('\n')
		b.WriteString(axText)
	}
	return b.String()
}

func selectAllCombo() string {
	if runtime.GOOS == "darwin" {
		return "Cmd+a"
	}
	return "Ctrl+a"
}

func decodeToolCall(call LiveToolCall, screenW, screenH int) (decodedTool, error) {
	name := strings.ToLower(strings.TrimSpace(call.Name))
	args := call.Args
	think := firstStringArg(args, "think", "note")

	base := decodedTool{
		think: think,
	}

	switch name {
	case "click", "double_click", "dbl", "dbl_click", "right_click", "rclick", "context_click", "hover", "move", "mouse_move", "drag", "scroll", "type_text", "type", "press_key", "key", "hotkey":
		acts, err := decodeStepActions(name, args, screenW, screenH, think)
		if err != nil {
			return base, err
		}
		base.kind = toolKindActions
		base.actions = acts
		base.actionLine = formatActionLines(acts)
		base.cursorX, base.cursorY, base.hasCursor = lastCursorFromActions(acts)
		return base, nil

	case "batch":
		rawSteps, ok := args["steps"]
		if !ok || rawSteps == nil {
			return base, errors.New("batch requires steps array")
		}
		stepMaps, err := coerceStepSlice(rawSteps)
		if err != nil {
			return base, err
		}
		if len(stepMaps) == 0 {
			return base, errors.New("batch steps array is empty")
		}
		var allActions []Action
		for i, stepArgs := range stepMaps {
			verb := resolveBatchStepVerb(stepArgs)
			if verb == "" {
				return base, fmt.Errorf("batch step %d missing action name", i)
			}
			acts, stepErr := decodeStepActions(verb, stepArgs, screenW, screenH, think)
			if stepErr != nil {
				return base, fmt.Errorf("batch step %d (%s): %w", i, verb, stepErr)
			}
			allActions = append(allActions, acts...)
		}
		if len(allActions) == 0 {
			return base, errors.New("batch resolved to zero executable actions")
		}
		thresh := floatArgDefault(args, DefaultBatchAbortDiffThreshold, "abort_diff_threshold")
		if thresh <= 0 {
			thresh = DefaultBatchAbortDiffThreshold
		}
		base.kind = toolKindBatch
		base.actions = allActions
		base.abortDiffThreshold = thresh
		base.actionLine = fmt.Sprintf("batch(%d): %s", len(allActions), formatActionLines(allActions))
		base.cursorX, base.cursorY, base.hasCursor = lastCursorFromActions(allActions)
		return base, nil

	case "zoom":
		x1, ok1 := intArg(args, "x1", "left")
		y1, ok2 := intArg(args, "y1", "top")
		x2, ok3 := intArg(args, "x2", "right")
		y2, ok4 := intArg(args, "y2", "bottom")
		if !ok1 || !ok2 || !ok3 || !ok4 {
			return base, errors.New("zoom requires x1, y1, x2, y2 in [0, 1000]")
		}
		nx1, ny1, nx2, ny2 := normalizeZoomNormCoords(x1, y1, x2, y2)
		pxBox := buildPixelZoomBox(nx1, ny1, nx2, ny2, screenW, screenH)
		base.kind = toolKindZoom
		base.normX1 = nx1
		base.normY1 = ny1
		base.normX2 = nx2
		base.normY2 = ny2
		base.zoomBox = pxBox
		base.actionLine = (Action{A: "zoom", Box: &pxBox}).DSLLine()
		return base, nil

	case "point_at":
		nxRaw, okX := intArg(args, "x")
		nyRaw, okY := intArg(args, "y")
		if !okX || !okY {
			return base, errors.New("point_at requires x and y in [0, 1000]")
		}
		nx := ClampNorm(nxRaw)
		ny := ClampNorm(nyRaw)
		px := NormToPixelX(nx, screenW)
		py := NormToPixelY(ny, screenH)
		label := strings.TrimSpace(firstStringArg(args, "label", "message", "text"))
		base.kind = toolKindPointAt
		base.pointNormX = nx
		base.pointNormY = ny
		base.pointX = px
		base.pointY = py
		base.text = label
		base.cursorX = px
		base.cursorY = py
		base.hasCursor = true
		if label != "" {
			base.actionLine = fmt.Sprintf("point_at %d %d %s", px, py, label)
		} else {
			base.actionLine = fmt.Sprintf("point_at %d %d", px, py)
		}
		return base, nil

	case "open_app", "open":
		target := strings.TrimSpace(firstStringArg(args, "target", "app", "app_name", "name"))
		if target == "" {
			return base, errors.New("open_app requires target")
		}
		base.kind = toolKindOpenApp
		base.text = target
		base.actionLine = (Action{A: "open", T: target}).DSLLine()
		return base, nil

	case "wait_screen", "wait":
		ms := intArgDefault(args, 500, "ms", "duration_ms")
		if ms < 0 {
			ms = 0
		}
		if ms > 5000 {
			ms = 5000
		}
		base.kind = toolKindWaitScreen
		base.waitMs = ms
		base.actionLine = (Action{A: "wait", MS: ms}).DSLLine()
		return base, nil

	case "ask_user", "ask":
		q := strings.TrimSpace(firstStringArg(args, "question", "message", "text"))
		base.kind = toolKindAskUser
		base.text = q
		base.actionLine = (Action{A: "ask", T: q}).DSLLine()
		return base, nil

	case "done":
		summary := strings.TrimSpace(firstStringArg(args, "summary", "message", "result", "text"))
		base.kind = toolKindDone
		base.text = summary
		base.actionLine = "done"
		return base, nil

	default:
		return base, fmt.Errorf("unknown tool %q", call.Name)
	}
}

func decodeStepActions(verb string, args map[string]any, screenW, screenH int, note string) ([]Action, error) {
	switch strings.ToLower(strings.TrimSpace(verb)) {
	case "click":
		px, py, err := resolveNormPoint(args, screenW, screenH)
		if err != nil {
			return nil, err
		}
		risk := RiskLow
		if boolArg(args, "confirm_destructive", "high_risk") {
			risk = RiskHigh
		}
		target := strings.TrimSpace(firstStringArg(args, "target", "label"))
		return []Action{{A: "click", X: px, Y: py, Risk: risk, Note: note, Target: target}}, nil

	case "double_click", "dbl", "dbl_click":
		px, py, err := resolveNormPoint(args, screenW, screenH)
		if err != nil {
			return nil, err
		}
		risk := RiskLow
		if boolArg(args, "confirm_destructive", "high_risk") {
			risk = RiskHigh
		}
		target := strings.TrimSpace(firstStringArg(args, "target", "label"))
		return []Action{{A: "dbl", X: px, Y: py, Risk: risk, Note: note, Target: target}}, nil

	case "right_click", "rclick", "context_click":
		px, py, err := resolveNormPoint(args, screenW, screenH)
		if err != nil {
			return nil, err
		}
		risk := RiskLow
		if boolArg(args, "confirm_destructive", "high_risk") {
			risk = RiskHigh
		}
		target := strings.TrimSpace(firstStringArg(args, "target", "label"))
		return []Action{{A: "rclick", X: px, Y: py, Risk: risk, Note: note, Target: target}}, nil

	case "hover", "move", "mouse_move":
		px, py, err := resolveNormPoint(args, screenW, screenH)
		if err != nil {
			return nil, err
		}
		target := strings.TrimSpace(firstStringArg(args, "target", "label"))
		return []Action{{A: "hover", X: px, Y: py, Note: note, Target: target}}, nil

	case "drag":
		x1, ok1 := intArg(args, "x1", "from_x", "start_x", "x")
		y1, ok2 := intArg(args, "y1", "from_y", "start_y", "y")
		x2, ok3 := intArg(args, "x2", "to_x", "end_x")
		y2, ok4 := intArg(args, "y2", "to_y", "end_y")
		if !ok1 || !ok2 || !ok3 || !ok4 {
			return nil, errors.New("drag requires x1, y1, x2, y2 in [0, 1000]")
		}
		px1 := NormToPixelX(ClampNorm(x1), screenW)
		py1 := NormToPixelY(ClampNorm(y1), screenH)
		px2 := NormToPixelX(ClampNorm(x2), screenW)
		py2 := NormToPixelY(ClampNorm(y2), screenH)
		return []Action{{A: "drag", X: px1, Y: py1, X2: px2, Y2: py2, Note: note}}, nil

	case "scroll":
		nx := intArgDefault(args, 500, "x")
		ny := intArgDefault(args, 500, "y")
		px := NormToPixelX(ClampNorm(nx), screenW)
		py := NormToPixelY(ClampNorm(ny), screenH)
		dy, hasDY := intArg(args, "dy", "delta_y")
		dx, hasDX := intArg(args, "dx", "delta_x")
		if !hasDY && !hasDX {
			dir := strings.ToLower(strings.TrimSpace(firstStringArg(args, "direction")))
			amt := intArgDefault(args, 3, "amount", "ticks", "clicks")
			if amt <= 0 {
				amt = 3
			}
			switch dir {
			case "up":
				dy = -amt * 120
			case "left":
				dx = -amt * 120
			case "right":
				dx = amt * 120
			default:
				dy = amt * 120
			}
		}
		return []Action{{A: "scroll", X: px, Y: py, DY: dy, DX: dx, Note: note}}, nil

	case "type_text", "type":
		text, hasText := rawStringArg(args, "text", "t")
		if !hasText {
			return nil, errors.New("type_text requires text")
		}
		var acts []Action
		if xRaw, hasX := intArg(args, "x"); hasX {
			if yRaw, hasY := intArg(args, "y"); hasY {
				acts = append(acts, Action{
					A: "click",
					X: NormToPixelX(ClampNorm(xRaw), screenW),
					Y: NormToPixelY(ClampNorm(yRaw), screenH),
				})
			}
		}
		if boolArg(args, "select_all") {
			acts = append(acts, Action{A: "key", K: selectAllCombo()}, Action{A: "key", K: "Backspace"})
		}
		risk := RiskLow
		if boolArg(args, "confirm_destructive", "high_risk") {
			risk = RiskHigh
		}
		acts = append(acts, Action{A: "type", T: text, Risk: risk, Note: note})
		if boolArg(args, "press_enter") {
			acts = append(acts, Action{A: "key", K: "Return", Risk: risk})
		}
		return acts, nil

	case "press_key", "key", "hotkey":
		rawKey := strings.TrimSpace(firstStringArg(args, "key", "k", "combo", "keys"))
		if rawKey == "" {
			return nil, errors.New("press_key requires key")
		}
		keyVal, ok := CanonicalizeKeyCombo(rawKey)
		if !ok {
			if !isValidSingleFallbackKey(rawKey) {
				return nil, fmt.Errorf("invalid key combo %q", rawKey)
			}
			keyVal = rawKey
		}
		risk := RiskLow
		if boolArg(args, "confirm_destructive", "high_risk") {
			risk = RiskHigh
		}
		return []Action{{A: "key", K: keyVal, Risk: risk, Note: note}}, nil

	default:
		return nil, fmt.Errorf("unsupported step action %q", verb)
	}
}

func resolveNormPoint(args map[string]any, screenW, screenH int) (int, int, error) {
	nx, okX := intArg(args, "x")
	ny, okY := intArg(args, "y")
	if !okX || !okY {
		return 0, 0, errors.New("x and y coordinates in [0, 1000] are required")
	}
	return NormToPixelX(ClampNorm(nx), screenW), NormToPixelY(ClampNorm(ny), screenH), nil
}

func normalizeZoomNormCoords(x1, y1, x2, y2 int) (NormCoord, NormCoord, NormCoord, NormCoord) {
	nx1 := int(ClampNorm(x1))
	ny1 := int(ClampNorm(y1))
	nx2 := int(ClampNorm(x2))
	ny2 := int(ClampNorm(y2))
	if nx1 > nx2 {
		nx1, nx2 = nx2, nx1
	}
	if ny1 > ny2 {
		ny1, ny2 = ny2, ny1
	}
	if nx2-nx1 < 20 {
		mid := (nx1 + nx2) / 2
		nx1 = int(ClampNorm(mid - 25))
		nx2 = int(ClampNorm(mid + 25))
		if nx2 <= nx1 {
			nx1 = maxInt(0, nx2-25)
			nx2 = minInt(NormScale, nx1+25)
		}
	}
	if ny2-ny1 < 20 {
		mid := (ny1 + ny2) / 2
		ny1 = int(ClampNorm(mid - 25))
		ny2 = int(ClampNorm(mid + 25))
		if ny2 <= ny1 {
			ny1 = maxInt(0, ny2-25)
			ny2 = minInt(NormScale, ny1+25)
		}
	}
	return NormCoord(nx1), NormCoord(ny1), NormCoord(nx2), NormCoord(ny2)
}

func buildPixelZoomBox(nx1, ny1, nx2, ny2 NormCoord, screenW, screenH int) NormBox {
	if screenW <= 0 {
		screenW = DefaultScreenWidth
	}
	if screenH <= 0 {
		screenH = DefaultScreenHeight
	}
	px1 := NormToPixelX(nx1, screenW)
	py1 := NormToPixelY(ny1, screenH)
	px2 := NormToPixelX(nx2, screenW)
	py2 := NormToPixelY(ny2, screenH)
	if px2 <= px1 {
		if px1 < screenW {
			px2 = px1 + 1
		} else {
			px1 = maxInt(0, screenW-1)
			px2 = screenW
		}
	}
	if py2 <= py1 {
		if py1 < screenH {
			py2 = py1 + 1
		} else {
			py1 = maxInt(0, screenH-1)
			py2 = screenH
		}
	}
	return NormBox{X1: px1, Y1: py1, X2: px2, Y2: py2}
}

func coerceStepSlice(raw any) ([]map[string]any, error) {
	switch v := raw.(type) {
	case []map[string]any:
		return v, nil
	case []any:
		out := make([]map[string]any, 0, len(v))
		for i, item := range v {
			m, ok := item.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("batch step %d is not an object", i)
			}
			out = append(out, m)
		}
		return out, nil
	default:
		return nil, errors.New("batch steps must be an array of objects")
	}
}

func resolveBatchStepVerb(m map[string]any) string {
	for _, k := range []string{"action", "a", "tool", "name", "op", "kind"} {
		if v := strings.TrimSpace(firstStringArg(m, k)); v != "" {
			return v
		}
	}
	if v := strings.TrimSpace(firstStringArg(m, "type")); v != "" {
		return v
	}
	return ""
}

func formatActionLines(actions []Action) string {
	if len(actions) == 0 {
		return ""
	}
	if len(actions) == 1 {
		return actions[0].DSLLine()
	}
	parts := make([]string, len(actions))
	for i, a := range actions {
		parts[i] = a.DSLLine()
	}
	return strings.Join(parts, "; ")
}

func lastCursorFromActions(actions []Action) (int, int, bool) {
	for i := len(actions) - 1; i >= 0; i-- {
		a := actions[i]
		if a.A == "drag" {
			return a.X2, a.Y2, true
		}
		if cx, cy, ok := a.TargetPoint(); ok {
			return cx, cy, true
		}
	}
	return 0, 0, false
}

func isValidSingleFallbackKey(s string) bool {
	if s == "" || strings.ContainsAny(s, " \t\r\n") {
		return false
	}
	return utf8.RuneCountInString(s) == 1
}

func firstStringArg(args map[string]any, keys ...string) string {
	s, _ := rawStringArg(args, keys...)
	return s
}

func rawStringArg(args map[string]any, keys ...string) (string, bool) {
	if args == nil {
		return "", false
	}
	for _, k := range keys {
		raw, exists := args[k]
		if !exists || raw == nil {
			continue
		}
		switch v := raw.(type) {
		case string:
			return v, true
		case fmt.Stringer:
			return v.String(), true
		}
	}
	return "", false
}

func boolArg(args map[string]any, keys ...string) bool {
	if args == nil {
		return false
	}
	for _, k := range keys {
		raw, exists := args[k]
		if !exists || raw == nil {
			continue
		}
		switch v := raw.(type) {
		case bool:
			return v
		case string:
			b, err := strconv.ParseBool(strings.TrimSpace(v))
			if err == nil {
				return b
			}
		case float64:
			return v != 0
		case int:
			return v != 0
		}
	}
	return false
}

func intArg(args map[string]any, keys ...string) (int, bool) {
	if args == nil {
		return 0, false
	}
	for _, k := range keys {
		raw, exists := args[k]
		if !exists || raw == nil {
			continue
		}
		switch v := raw.(type) {
		case int:
			return v, true
		case int64:
			return int(v), true
		case int32:
			return int(v), true
		case float64:
			return int(math.Round(v)), true
		case float32:
			return int(math.Round(float64(v))), true
		case NormCoord:
			return int(v), true
		case string:
			if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
				return n, true
			}
			if f, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil {
				return int(math.Round(f)), true
			}
		}
	}
	return 0, false
}

func intArgDefault(args map[string]any, def int, keys ...string) int {
	if v, ok := intArg(args, keys...); ok {
		return v
	}
	return def
}

func floatArgDefault(args map[string]any, def float64, keys ...string) float64 {
	if args == nil {
		return def
	}
	for _, k := range keys {
		raw, exists := args[k]
		if !exists || raw == nil {
			continue
		}
		switch v := raw.(type) {
		case float64:
			return v
		case float32:
			return float64(v)
		case int:
			return float64(v)
		case int64:
			return float64(v)
		case string:
			if f, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil {
				return f
			}
		}
	}
	return def
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
