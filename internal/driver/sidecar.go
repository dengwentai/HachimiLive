package driver

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"hachimi/internal/core"
)

var (
	_ DisplayDriver         = (*SidecarDriver)(nil)
	_ core.WindowController = (*SidecarDriver)(nil)

	errDriverClosed = errors.New("sidecar driver closed")
)

func sidecarBinaryName() string {
	switch runtime.GOOS {
	case "darwin":
		return "hachimi-display-mac"
	case "windows":
		return "hachimi-display-win.exe"
	default:
		return "hachimi-display-" + runtime.GOOS
	}
}

func ResolveSidecarBinary() (string, error) {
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

	binName := sidecarBinaryName()
	var candidates []string

	if exePath, err := os.Executable(); err == nil && exePath != "" {
		exeDir := filepath.Dir(exePath)
		candidates = append(candidates,
			filepath.Join(exeDir, binName),
			filepath.Join(exeDir, "..", "Resources", binName),
		)
	}

	candidates = append(candidates, filepath.Join("bin", binName))

	for _, candidate := range candidates {
		info, err := os.Stat(candidate)
		if err == nil && !info.IsDir() {
			return candidate, nil
		}
	}

	return "", fmt.Errorf("sidecar binary %q not found (set HACHIMI_SIDECAR_BIN or place in %s)", binName, filepath.Join("bin", binName))
}

type rpcResponse struct {
	header  WireHeader
	payload []byte
	err     error
}

type SidecarDriver struct {
	r       io.Reader
	w       io.WriteCloser
	closeFn func() error
	pid     int

	writeMu sync.Mutex

	pendingMu sync.Mutex
	pending   map[uint64]chan rpcResponse
	closed    bool
	closeErr  error

	cbMu             sync.RWMutex
	onPreviewFrame   func([]byte, uint64)
	onWatchEvent     func(core.FrameBundle)
	onHumanInterrupt func(string)
	onPortalCursor   func(PortalCursorEvent)
	onAgentCursor    func(AgentCursorEvent)

	nextID                atomic.Uint64
	axSnapshotUnsupported atomic.Bool
	readDone              chan struct{}
	closeOnce             sync.Once
}

var _ core.AXSnapshotProvider = (*SidecarDriver)(nil)

func NewSidecarDriver(binPath string) (*SidecarDriver, error) {
	if strings.TrimSpace(binPath) == "" {
		resolved, err := ResolveSidecarBinary()
		if err != nil {
			return nil, err
		}
		binPath = resolved
	}

	cmd := exec.Command(binPath)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("sidecar stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("sidecar stdout pipe: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, fmt.Errorf("sidecar stderr pipe: %w", err)
	}

	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("start sidecar %q: %w", binPath, err)
	}

	go forwardSidecarStderr(stderr)

	waitDone := make(chan error, 1)
	go func() {
		waitDone <- cmd.Wait()
	}()

	closeFn := func() error {
		_ = stdin.Close()
		select {
		case err := <-waitDone:
			return err
		case <-time.After(1500 * time.Millisecond):
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
			return <-waitDone
		}
	}

	drv := newSidecarDriverFromPipes(stdout, stdin, closeFn)
	if cmd.Process != nil {
		drv.pid = cmd.Process.Pid
		allowSidecarForeground(drv.pid)
	}
	return drv, nil
}

func forwardSidecarStderr(r io.Reader) {
	br := bufio.NewReader(r)
	for {
		line, err := br.ReadString('\n')
		if len(line) > 0 {
			line = strings.TrimRight(line, "\r\n")
			fmt.Fprintf(os.Stderr, "[sidecar] %s\n", line)
		}
		if err != nil {
			return
		}
	}
}

func newSidecarDriverFromPipes(r io.Reader, w io.WriteCloser, closeFn func() error) *SidecarDriver {
	d := &SidecarDriver{
		r:        r,
		w:        w,
		closeFn:  closeFn,
		pending:  make(map[uint64]chan rpcResponse),
		readDone: make(chan struct{}),
	}
	go d.readLoop()
	return d
}

func (d *SidecarDriver) OnPreviewFrame(fn func([]byte, uint64)) {
	d.cbMu.Lock()
	d.onPreviewFrame = fn
	d.cbMu.Unlock()
}

func (d *SidecarDriver) OnWatchEvent(fn func(core.FrameBundle)) {
	d.cbMu.Lock()
	d.onWatchEvent = fn
	d.cbMu.Unlock()
}

func (d *SidecarDriver) OnHumanInterrupt(fn func(string)) {
	d.cbMu.Lock()
	d.onHumanInterrupt = fn
	d.cbMu.Unlock()
}

func (d *SidecarDriver) OnPortalCursor(fn func(PortalCursorEvent)) {
	d.cbMu.Lock()
	d.onPortalCursor = fn
	d.cbMu.Unlock()
}

func (d *SidecarDriver) OnAgentCursor(fn func(AgentCursorEvent)) {
	d.cbMu.Lock()
	d.onAgentCursor = fn
	d.cbMu.Unlock()
}

func (d *SidecarDriver) readLoop() {
	defer close(d.readDone)

	for {
		header, payload, err := ReadFrame(d.r)
		if err != nil {
			d.failAllPending(err)
			return
		}

		switch header.Kind {
		case KindResp:
			d.deliverResponse(header, payload)
		case KindEvent:
			d.dispatchEvent(header, payload)
		}
	}
}

func (d *SidecarDriver) deliverResponse(header WireHeader, payload []byte) {
	d.pendingMu.Lock()
	ch, ok := d.pending[header.ID]
	if ok {
		delete(d.pending, header.ID)
	}
	d.pendingMu.Unlock()

	if ok {
		ch <- rpcResponse{header: header, payload: payload}
	}
}

func (d *SidecarDriver) failAllPending(err error) {
	d.pendingMu.Lock()
	if !d.closed {
		d.closed = true
		d.closeErr = err
	}
	pending := d.pending
	d.pending = make(map[uint64]chan rpcResponse)
	d.pendingMu.Unlock()

	for _, ch := range pending {
		ch <- rpcResponse{err: err}
	}
}

func (d *SidecarDriver) dispatchEvent(header WireHeader, payload []byte) {
	switch header.Method {
	case "preview_frame":
		var meta struct {
			Seq uint64 `json:"seq"`
		}
		if len(header.Params) > 0 {
			_ = json.Unmarshal(header.Params, &meta)
		}
		d.cbMu.RLock()
		fn := d.onPreviewFrame
		d.cbMu.RUnlock()
		if fn != nil {
			fn(payload, meta.Seq)
		}

	case "watch_event":
		var frame core.FrameBundle
		if len(header.Params) > 0 {
			_ = json.Unmarshal(header.Params, &frame)
		}
		pngs, err := decodePayloadFrames(payload, header.FrameLengths)
		if err == nil {
			frame.PNGs = pngs
		}
		d.cbMu.RLock()
		fn := d.onWatchEvent
		d.cbMu.RUnlock()
		if fn != nil {
			go fn(frame)
		}

	case "human_interrupt", "human_input_interrupt":
		var meta struct {
			Reason string `json:"reason"`
		}
		if len(header.Params) > 0 {
			_ = json.Unmarshal(header.Params, &meta)
		}
		d.cbMu.RLock()
		fn := d.onHumanInterrupt
		d.cbMu.RUnlock()
		if fn != nil {
			go fn(meta.Reason)
		}

	case "portal_cursor":
		var ev PortalCursorEvent
		if len(header.Params) > 0 {
			_ = json.Unmarshal(header.Params, &ev)
		}
		d.cbMu.RLock()
		fn := d.onPortalCursor
		d.cbMu.RUnlock()
		if fn != nil {
			fn(ev)
		}

	case "agent_cursor":
		var ev AgentCursorEvent
		if len(header.Params) > 0 {
			_ = json.Unmarshal(header.Params, &ev)
		}
		d.cbMu.RLock()
		fn := d.onAgentCursor
		d.cbMu.RUnlock()
		if fn != nil {
			fn(ev)
		}
	}
}

func (d *SidecarDriver) call(ctx context.Context, method string, params any) (WireHeader, []byte, error) {
	if err := ctx.Err(); err != nil {
		return WireHeader{}, nil, err
	}

	var rawParams json.RawMessage
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			return WireHeader{}, nil, fmt.Errorf("marshal %s params: %w", method, err)
		}
		rawParams = b
	}

	id := d.nextID.Add(1)
	ch := make(chan rpcResponse, 1)

	d.pendingMu.Lock()
	if d.closed {
		err := d.closeErr
		if err == nil {
			err = errDriverClosed
		}
		d.pendingMu.Unlock()
		return WireHeader{}, nil, err
	}
	d.pending[id] = ch
	d.pendingMu.Unlock()

	frameBytes, err := EncodeFrame(WireHeader{
		Kind:   KindReq,
		ID:     id,
		Method: method,
		Params: rawParams,
	}, nil)
	if err != nil {
		d.removePending(id)
		return WireHeader{}, nil, err
	}

	d.writeMu.Lock()
	if err := ctx.Err(); err != nil {
		d.writeMu.Unlock()
		d.removePending(id)
		return WireHeader{}, nil, err
	}
	_, writeErr := d.w.Write(frameBytes)
	d.writeMu.Unlock()
	if writeErr != nil {
		d.removePending(id)
		return WireHeader{}, nil, fmt.Errorf("write %s request: %w", method, writeErr)
	}

	select {
	case <-ctx.Done():
		d.removePending(id)
		return WireHeader{}, nil, ctx.Err()
	case resp := <-ch:
		if resp.err != nil {
			return WireHeader{}, nil, resp.err
		}
		if resp.header.Error != "" {
			return WireHeader{}, nil, fmt.Errorf("sidecar %s: %s", method, resp.header.Error)
		}
		return resp.header, resp.payload, nil
	}
}

func (d *SidecarDriver) removePending(id uint64) {
	d.pendingMu.Lock()
	delete(d.pending, id)
	d.pendingMu.Unlock()
}

func (d *SidecarDriver) InitDisplay(ctx context.Context, width, height int) (DisplayInfo, error) {
	hdr, _, err := d.call(ctx, "init_display", struct {
		Width  int `json:"width"`
		Height int `json:"height"`
	}{
		Width:  width,
		Height: height,
	})
	if err != nil {
		return DisplayInfo{}, err
	}
	var info DisplayInfo
	if len(hdr.Result) > 0 {
		if err := json.Unmarshal(hdr.Result, &info); err != nil {
			return DisplayInfo{}, fmt.Errorf("decode init_display result: %w", err)
		}
	}
	return info, nil
}

func (d *SidecarDriver) RequestPermission(ctx context.Context, kind string) (PermissionStatus, error) {
	hdr, _, err := d.call(ctx, "request_permission", struct {
		Kind string `json:"kind"`
	}{
		Kind: kind,
	})
	if err != nil {
		return PermissionStatus{}, err
	}
	var status PermissionStatus
	if len(hdr.Result) > 0 {
		if err := json.Unmarshal(hdr.Result, &status); err != nil {
			return PermissionStatus{}, fmt.Errorf("decode request_permission result: %w", err)
		}
	}
	return status, nil
}

func (d *SidecarDriver) ListWindows(ctx context.Context) ([]WindowInfo, error) {
	return d.listWindows(ctx, true)
}

func (d *SidecarDriver) ListWindowSummaries(ctx context.Context) ([]core.WindowSummary, error) {
	wins, err := d.listWindows(ctx, false)
	if err != nil {
		return nil, err
	}
	out := make([]core.WindowSummary, len(wins))
	for i, w := range wins {
		out[i] = core.WindowSummary{
			WindowID:         w.WindowID,
			AppName:          w.AppName,
			Title:            w.Title,
			OnVirtualDisplay: w.OnVirtualDisplay,
		}
	}
	return out, nil
}

func (d *SidecarDriver) listWindows(ctx context.Context, includeThumbnails bool) ([]WindowInfo, error) {
	hdr, _, err := d.call(ctx, "list_windows", struct {
		IncludeThumbnails bool `json:"include_thumbnails"`
	}{
		IncludeThumbnails: includeThumbnails,
	})
	if err != nil {
		return nil, err
	}
	trimmed := bytes.TrimSpace(hdr.Result)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	if trimmed[0] == '[' {
		var windows []WindowInfo
		if err := json.Unmarshal(trimmed, &windows); err != nil {
			return nil, fmt.Errorf("decode list_windows array: %w", err)
		}
		return windows, nil
	}
	var wrapped struct {
		Windows []WindowInfo `json:"windows"`
	}
	if err := json.Unmarshal(trimmed, &wrapped); err != nil {
		return nil, fmt.Errorf("decode list_windows object: %w", err)
	}
	return wrapped.Windows, nil
}

func (d *SidecarDriver) MoveWindowToVirtual(ctx context.Context, windowID uint32) error {
	return d.MoveWindow(ctx, windowID, true)
}

func (d *SidecarDriver) LaunchApp(ctx context.Context, appName string) (string, error) {
	hdr, _, err := d.call(ctx, "launch_app", struct {
		App string `json:"app"`
	}{
		App: appName,
	})
	if err != nil {
		return "", err
	}
	var res struct {
		OK       *bool  `json:"ok"`
		Launched string `json:"launched"`
		Error    string `json:"error"`
	}
	if len(bytes.TrimSpace(hdr.Result)) > 0 {
		if err := json.Unmarshal(hdr.Result, &res); err != nil {
			return "", fmt.Errorf("decode launch_app result: %w", err)
		}
		if res.OK != nil && !*res.OK {
			if msg := strings.TrimSpace(res.Error); msg != "" {
				return "", fmt.Errorf("sidecar launch_app: %s", msg)
			}
			return "", fmt.Errorf("sidecar launch_app: failed to launch %q", appName)
		}
	}
	return strings.TrimSpace(res.Launched), nil
}

func (d *SidecarDriver) MoveWindow(ctx context.Context, windowID uint32, toVirtual bool) error {
	hdr, _, err := d.call(ctx, "move_window", struct {
		WindowID  uint32 `json:"window_id"`
		ToVirtual bool   `json:"to_virtual"`
	}{
		WindowID:  windowID,
		ToVirtual: toVirtual,
	})
	if err != nil {
		return err
	}
	if len(bytes.TrimSpace(hdr.Result)) > 0 {
		var res struct {
			OK    *bool  `json:"ok"`
			Error string `json:"error"`
		}
		if err := json.Unmarshal(hdr.Result, &res); err != nil {
			return fmt.Errorf("decode move_window result: %w", err)
		}
		if res.OK != nil && !*res.OK {
			if msg := strings.TrimSpace(res.Error); msg != "" {
				return fmt.Errorf("sidecar move_window: %s", msg)
			}
			return fmt.Errorf("sidecar move_window: failed to move window %d (check Accessibility permission and virtual display status)", windowID)
		}
	}
	return nil
}

func (d *SidecarDriver) InjectInput(ctx context.Context, ev HumanInputEvent) error {
	allowSidecarForeground(d.pid)
	hdr, _, err := d.call(ctx, "inject_input", ev)
	if err != nil {
		return err
	}
	if len(bytes.TrimSpace(hdr.Result)) > 0 {
		var res struct {
			OK    *bool  `json:"ok"`
			Error string `json:"error"`
		}
		if err := json.Unmarshal(hdr.Result, &res); err == nil && res.OK != nil && !*res.OK {
			if msg := strings.TrimSpace(res.Error); msg != "" {
				return fmt.Errorf("sidecar inject_input: %s", msg)
			}
			return fmt.Errorf("sidecar inject_input: %s rejected", ev.Kind)
		}
	}
	return nil
}

func (d *SidecarDriver) Capture(ctx context.Context, mode string, zoomBox *core.NormBox) (core.FrameBundle, error) {
	hdr, payload, err := d.call(ctx, "capture", struct {
		Mode string        `json:"mode"`
		Box  *core.NormBox `json:"box,omitempty"`
	}{
		Mode: mode,
		Box:  zoomBox,
	})
	if err != nil {
		return core.FrameBundle{}, err
	}

	var frame core.FrameBundle
	if len(hdr.Result) > 0 {
		if err := json.Unmarshal(hdr.Result, &frame); err != nil {
			return core.FrameBundle{}, fmt.Errorf("decode capture result: %w", err)
		}
	}
	pngs, err := decodePayloadFrames(payload, hdr.FrameLengths)
	if err != nil {
		return core.FrameBundle{}, fmt.Errorf("decode capture payload: %w", err)
	}
	frame.PNGs = pngs
	return frame, nil
}

func (d *SidecarDriver) ExecuteChunk(ctx context.Context, req core.ExecuteChunkRequest) (core.ChunkResult, error) {
	allowSidecarForeground(d.pid)
	hdr, payload, err := d.call(ctx, "execute_chunk", req)
	if err != nil {
		return core.ChunkResult{}, err
	}

	var res core.ChunkResult
	if len(hdr.Result) > 0 {
		if err := json.Unmarshal(hdr.Result, &res); err != nil {
			return core.ChunkResult{}, fmt.Errorf("decode execute_chunk result: %w", err)
		}
	}
	pngs, err := decodePayloadFrames(payload, hdr.FrameLengths)
	if err != nil {
		return core.ChunkResult{}, fmt.Errorf("decode execute_chunk payload: %w", err)
	}
	res.Frame.PNGs = pngs
	return res, nil
}

func (d *SidecarDriver) CancelChunk(ctx context.Context, chunkID uint64) error {
	_, _, err := d.call(ctx, "cancel_chunk", struct {
		ChunkID uint64 `json:"chunk_id"`
	}{
		ChunkID: chunkID,
	})
	return err
}

func (d *SidecarDriver) GetElementAt(ctx context.Context, x, y int) (core.ElementInfo, error) {
	hdr, _, err := d.call(ctx, "get_element_at", struct {
		X int `json:"x"`
		Y int `json:"y"`
	}{
		X: x,
		Y: y,
	})
	if err != nil {
		return core.ElementInfo{}, err
	}
	var elem core.ElementInfo
	if len(hdr.Result) > 0 {
		if err := json.Unmarshal(hdr.Result, &elem); err != nil {
			return core.ElementInfo{}, fmt.Errorf("decode get_element_at result: %w", err)
		}
	}
	return elem, nil
}

func (d *SidecarDriver) CaptureAXSnapshot(ctx context.Context) (core.AXSnapshot, error) {
	if d.axSnapshotUnsupported.Load() {
		return core.AXSnapshot{}, nil
	}
	hdr, _, err := d.call(ctx, "capture_ax_snapshot", struct{}{})
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unknown method") {
			d.axSnapshotUnsupported.Store(true)
			return core.AXSnapshot{}, nil
		}
		return core.AXSnapshot{}, err
	}
	var snap core.AXSnapshot
	if len(hdr.Result) > 0 {
		if err := json.Unmarshal(hdr.Result, &snap); err != nil {
			return core.AXSnapshot{}, fmt.Errorf("decode capture_ax_snapshot result: %w", err)
		}
	}
	return snap, nil
}

func (d *SidecarDriver) Close() error {
	var err error
	d.closeOnce.Do(func() {
		d.failAllPending(errDriverClosed)
		if d.closeFn != nil {
			err = d.closeFn()
		} else if d.w != nil {
			err = d.w.Close()
		}
		<-d.readDone
	})
	return err
}

func decodePayloadFrames(payload []byte, lengths []int) ([][]byte, error) {
	if len(lengths) > 0 {
		return SplitPayload(payload, lengths)
	}
	if len(payload) == 0 {
		return nil, nil
	}
	return [][]byte{payload}, nil
}
