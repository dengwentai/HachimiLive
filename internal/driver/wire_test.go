package driver

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"hachimi/internal/core"
)

func TestWireRoundTripMultiFrame(t *testing.T) {
	f1 := []byte("fake-png-one")
	f2 := []byte("fake-png-two-longer")
	payload := append(append([]byte(nil), f1...), f2...)

	hdr := WireHeader{
		Kind:         KindResp,
		ID:           42,
		Method:       "capture",
		Result:       json.RawMessage(`{"seq":7,"width":1280,"height":800,"status":"DYNAMIC"}`),
		FrameLengths: []int{len(f1), len(f2)},
	}

	encoded, err := EncodeFrame(hdr, payload)
	if err != nil {
		t.Fatalf("EncodeFrame error: %v", err)
	}

	gotHdr, gotPayload, err := ReadFrame(bytes.NewReader(encoded))
	if err != nil {
		t.Fatalf("ReadFrame error: %v", err)
	}

	if gotHdr.Kind != KindResp || gotHdr.ID != 42 || gotHdr.Method != "capture" {
		t.Fatalf("header mismatch: %+v", gotHdr)
	}
	if !bytes.Equal(gotPayload, payload) {
		t.Fatalf("payload mismatch: got %q, want %q", gotPayload, payload)
	}

	frames, err := SplitPayload(gotPayload, gotHdr.FrameLengths)
	if err != nil {
		t.Fatalf("SplitPayload error: %v", err)
	}
	if len(frames) != 2 || !bytes.Equal(frames[0], f1) || !bytes.Equal(frames[1], f2) {
		t.Fatalf("split frames mismatch: %+v", frames)
	}
}

func TestWireRejectsTruncatedAndOversizeFrames(t *testing.T) {
	t.Run("oversize encode rejected", func(t *testing.T) {
		huge := make([]byte, maxTotalLen+1)
		if _, err := EncodeFrame(WireHeader{Kind: KindEvent, Method: "preview_frame"}, huge); err == nil {
			t.Fatal("expected error for oversize frame")
		}
	})

	t.Run("oversize read rejected", func(t *testing.T) {
		var buf [4]byte
		binary.BigEndian.PutUint32(buf[:], maxTotalLen+100)
		if _, _, err := ReadFrame(bytes.NewReader(buf[:])); err == nil {
			t.Fatal("expected error reading oversize frame")
		}
	})

	t.Run("totalLen smaller than headerLen prefix rejected", func(t *testing.T) {
		var buf [4]byte
		binary.BigEndian.PutUint32(buf[:], 3)
		if _, _, err := ReadFrame(bytes.NewReader(buf[:])); err == nil {
			t.Fatal("expected error for totalLen < 4")
		}
	})

	t.Run("truncated body returns unexpected EOF", func(t *testing.T) {
		encoded, err := EncodeFrame(WireHeader{Kind: KindReq, ID: 1, Method: "list_windows"}, []byte("payload"))
		if err != nil {
			t.Fatalf("EncodeFrame: %v", err)
		}
		if _, _, err := ReadFrame(bytes.NewReader(encoded[:len(encoded)-3])); !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatalf("got err = %v, want io.ErrUnexpectedEOF", err)
		}
		if _, _, err := ReadFrame(bytes.NewReader(encoded[:4])); !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatalf("got err = %v after prefix-only EOF, want io.ErrUnexpectedEOF", err)
		}
	})

	t.Run("invalid headerLen rejected", func(t *testing.T) {
		var buf bytes.Buffer
		_ = binary.Write(&buf, binary.BigEndian, uint32(8))
		_ = binary.Write(&buf, binary.BigEndian, uint32(99))
		buf.Write([]byte("abcd"))
		if _, _, err := ReadFrame(&buf); err == nil {
			t.Fatal("expected error for headerLen > totalLen-4")
		}
	})

	t.Run("SplitPayload validation", func(t *testing.T) {
		if _, err := SplitPayload([]byte("abc"), []int{2, 2}); err == nil {
			t.Error("expected error for truncated payload")
		}
		if _, err := SplitPayload([]byte("abcd"), []int{2}); err == nil {
			t.Error("expected error for trailing payload")
		}
		if _, err := SplitPayload([]byte("ab"), []int{-1}); err == nil {
			t.Error("expected error for negative length")
		}
		if _, err := SplitPayload([]byte("ab"), nil); err == nil {
			t.Error("expected error for non-empty payload with empty lengths")
		}
	})
}

func TestSidecarDriverPipeMultiplexingAndEvents(t *testing.T) {
	driverToSidecarR, driverToSidecarW := io.Pipe()
	sidecarToDriverR, sidecarToDriverW := io.Pipe()

	var writeMu sync.Mutex
	sendToDriver := func(h WireHeader, payload []byte) error {
		frame, err := EncodeFrame(h, payload)
		if err != nil {
			return err
		}
		writeMu.Lock()
		defer writeMu.Unlock()
		_, err = sidecarToDriverW.Write(frame)
		return err
	}

	initReceived := make(chan struct{})
	sidecarDone := make(chan struct{})
	go func() {
		defer close(sidecarDone)
		defer sidecarToDriverW.Close()

		holdRelease := make(chan struct{})

		for {
			hdr, _, err := ReadFrame(driverToSidecarR)
			if err != nil {
				return
			}
			switch hdr.Method {
			case "init_display":
				initHdr := hdr
				close(initReceived)
				go func() {
					<-holdRelease
					_ = sendToDriver(WireHeader{
						Kind:   KindResp,
						ID:     initHdr.ID,
						Method: initHdr.Method,
						Result: json.RawMessage(`{"display_id":77,"width":1280,"height":800}`),
					}, nil)
				}()

			case "list_windows":
				_ = sendToDriver(WireHeader{
					Kind:   KindResp,
					ID:     hdr.ID,
					Method: hdr.Method,
					Result: json.RawMessage(`{"windows":[{"window_id":10,"app_name":"Chrome","title":"Docs","on_virtual_display":true}]}`),
				}, nil)
				close(holdRelease)

			case "capture":
				f1 := []byte("png-1")
				f2 := []byte("png-2")
				_ = sendToDriver(WireHeader{
					Kind:         KindResp,
					ID:           hdr.ID,
					Method:       hdr.Method,
					Result:       json.RawMessage(`{"seq":5,"width":1280,"height":800,"status":"DYNAMIC","timestamps_ms":[100,500]}`),
					FrameLengths: []int{len(f1), len(f2)},
				}, append(append([]byte(nil), f1...), f2...))

			case "get_element_at":
				_ = sendToDriver(WireHeader{
					Kind:   KindResp,
					ID:     hdr.ID,
					Method: hdr.Method,
					Result: json.RawMessage(`{"found":true,"role":"AXButton","title":"Send","supports_press":true}`),
				}, nil)
			}
		}
	}()

	drv := newSidecarDriverFromPipes(sidecarToDriverR, driverToSidecarW, func() error {
		_ = driverToSidecarW.Close()
		<-sidecarDone
		return nil
	})
	defer drv.Close()

	previewCh := make(chan uint64, 1)
	watchCh := make(chan core.FrameBundle, 1)
	interruptCh := make(chan string, 1)

	drv.OnPreviewFrame(func(jpeg []byte, seq uint64) {
		if bytes.Equal(jpeg, []byte("jpeg-bytes")) {
			previewCh <- seq
		}
	})
	drv.OnWatchEvent(func(frame core.FrameBundle) {
		watchCh <- frame
	})
	drv.OnHumanInterrupt(func(reason string) {
		interruptCh <- reason
	})

	if err := sendToDriver(WireHeader{
		Kind:   KindEvent,
		Method: "preview_frame",
		Params: json.RawMessage(`{"seq":99}`),
	}, []byte("jpeg-bytes")); err != nil {
		t.Fatalf("send preview_frame: %v", err)
	}
	if err := sendToDriver(WireHeader{
		Kind:         KindEvent,
		Method:       "watch_event",
		Params:       json.RawMessage(`{"seq":101,"status":"DYNAMIC","timestamps_ms":[10,210]}`),
		FrameLengths: []int{4, 4},
	}, []byte("aaaaBBBB")); err != nil {
		t.Fatalf("send watch_event: %v", err)
	}
	if err := sendToDriver(WireHeader{
		Kind:   KindEvent,
		Method: "human_interrupt",
		Params: json.RawMessage(`{"reason":"mouse moved"}`),
	}, nil); err != nil {
		t.Fatalf("send human_interrupt: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	var initInfo DisplayInfo
	var initErr error
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		initInfo, initErr = drv.InitDisplay(ctx, 1280, 800)
	}()

	select {
	case <-initReceived:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for init_display request")
	}

	windows, err := drv.ListWindows(ctx)
	if err != nil {
		t.Fatalf("ListWindows error: %v", err)
	}
	if len(windows) != 1 || windows[0].AppName != "Chrome" || !windows[0].OnVirtualDisplay {
		t.Fatalf("unexpected windows: %+v", windows)
	}

	wg.Wait()
	if initErr != nil {
		t.Fatalf("InitDisplay error: %v", initErr)
	}
	if initInfo.DisplayID != 77 || initInfo.Width != 1280 || initInfo.Height != 800 {
		t.Fatalf("unexpected DisplayInfo: %+v", initInfo)
	}

	frame, err := drv.Capture(ctx, "latest", nil)
	if err != nil {
		t.Fatalf("Capture error: %v", err)
	}
	if frame.Status != core.FrameDynamic || len(frame.PNGs) != 2 || string(frame.PNGs[0]) != "png-1" || string(frame.PNGs[1]) != "png-2" {
		t.Fatalf("unexpected captured frame: %+v", frame)
	}

	elem, err := drv.GetElementAt(ctx, 300, 400)
	if err != nil {
		t.Fatalf("GetElementAt error: %v", err)
	}
	if !elem.Found || elem.Title != "Send" || !elem.SupportsPress {
		t.Fatalf("unexpected ElementInfo: %+v", elem)
	}

	select {
	case seq := <-previewCh:
		if seq != 99 {
			t.Errorf("preview seq = %d, want 99", seq)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for preview_frame event")
	}

	select {
	case wf := <-watchCh:
		if wf.Seq != 101 || wf.Status != core.FrameDynamic || len(wf.PNGs) != 2 || string(wf.PNGs[1]) != "BBBB" {
			t.Errorf("unexpected watch_event frame: %+v", wf)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for watch_event")
	}

	select {
	case reason := <-interruptCh:
		if reason != "mouse moved" {
			t.Errorf("interrupt reason = %q, want %q", reason, "mouse moved")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for human_interrupt")
	}
}

func TestResolveSidecarBinaryFromEnv(t *testing.T) {
	binPath := filepath.Join(t.TempDir(), "fake-sidecar")
	if err := os.WriteFile(binPath, []byte("bin"), 0o755); err != nil {
		t.Fatalf("write fake binary: %v", err)
	}
	t.Setenv("HACHIMI_SIDECAR_BIN", binPath)

	got, err := ResolveSidecarBinary()
	if err != nil {
		t.Fatalf("ResolveSidecarBinary error: %v", err)
	}
	if got != binPath {
		t.Fatalf("ResolveSidecarBinary() = %q, want %q", got, binPath)
	}
}

func TestSidecarDriverPermissionsAndMoveWindowErrors(t *testing.T) {
	driverToSidecarR, driverToSidecarW := io.Pipe()
	sidecarToDriverR, sidecarToDriverW := io.Pipe()

	sidecarDone := make(chan struct{})
	go func() {
		defer close(sidecarDone)
		defer sidecarToDriverW.Close()

		for {
			hdr, _, err := ReadFrame(driverToSidecarR)
			if err != nil {
				return
			}
			switch hdr.Method {
			case "init_display":
				frame, _ := EncodeFrame(WireHeader{
					Kind:   KindResp,
					ID:     hdr.ID,
					Method: hdr.Method,
					Result: json.RawMessage(`{"display_id":0,"width":1280,"height":800,"virtual":false,"ax_trusted":false,"screen_capture_granted":false}`),
				}, nil)
				_, _ = sidecarToDriverW.Write(frame)

			case "request_permission":
				var req struct {
					Kind string `json:"kind"`
				}
				_ = json.Unmarshal(hdr.Params, &req)
				res := `{"screen_capture_granted":true,"ax_trusted":false}`
				if req.Kind == "accessibility" {
					res = `{"screen_capture_granted":true,"ax_trusted":true}`
				}
				frame, _ := EncodeFrame(WireHeader{
					Kind:   KindResp,
					ID:     hdr.ID,
					Method: hdr.Method,
					Result: json.RawMessage(res),
				}, nil)
				_, _ = sidecarToDriverW.Write(frame)

			case "move_window":
				var req struct {
					WindowID uint32 `json:"window_id"`
				}
				_ = json.Unmarshal(hdr.Params, &req)
				respHdr := WireHeader{Kind: KindResp, ID: hdr.ID, Method: hdr.Method}
				switch req.WindowID {
				case 1:
					respHdr.Error = "accessibility permission required"
				case 2:
					respHdr.Result = json.RawMessage(`{"ok":false}`)
				case 3:
					respHdr.Result = json.RawMessage(`{"ok":true}`)
				}
				frame, _ := EncodeFrame(respHdr, nil)
				_, _ = sidecarToDriverW.Write(frame)
			}
		}
	}()

	drv := newSidecarDriverFromPipes(sidecarToDriverR, driverToSidecarW, func() error {
		_ = driverToSidecarW.Close()
		<-sidecarDone
		return nil
	})
	defer drv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	info, err := drv.InitDisplay(ctx, 1280, 800)
	if err != nil {
		t.Fatalf("InitDisplay error: %v", err)
	}
	if info.DisplayID != 0 || info.Virtual || info.ScreenCaptureGranted || info.AXTrusted {
		t.Fatalf("unexpected denied DisplayInfo: %+v", info)
	}

	perm, err := drv.RequestPermission(ctx, "screen")
	if err != nil {
		t.Fatalf("RequestPermission(screen) error: %v", err)
	}
	if !perm.ScreenCaptureGranted || perm.AXTrusted {
		t.Fatalf("unexpected screen PermissionStatus: %+v", perm)
	}

	perm2, err := drv.RequestPermission(ctx, "accessibility")
	if err != nil {
		t.Fatalf("RequestPermission(accessibility) error: %v", err)
	}
	if !perm2.ScreenCaptureGranted || !perm2.AXTrusted {
		t.Fatalf("unexpected accessibility PermissionStatus: %+v", perm2)
	}

	if err := drv.MoveWindow(ctx, 1, true); err == nil {
		t.Fatal("expected error for RPC error on move_window")
	}
	if err := drv.MoveWindow(ctx, 2, true); err == nil {
		t.Fatal("expected error for ok=false on move_window")
	}
	if err := drv.MoveWindow(ctx, 3, true); err != nil {
		t.Fatalf("expected ok=true move_window to succeed, got %v", err)
	}
}

func TestSidecarDriverListWindowsThumbnailsAndInjectInput(t *testing.T) {
	driverToSidecarR, driverToSidecarW := io.Pipe()
	sidecarToDriverR, sidecarToDriverW := io.Pipe()

	var (
		mu              sync.Mutex
		sawIncludeThumb bool
		receivedInputs  []HumanInputEvent
	)

	sidecarDone := make(chan struct{})
	go func() {
		defer close(sidecarDone)
		defer sidecarToDriverW.Close()

		for {
			hdr, _, err := ReadFrame(driverToSidecarR)
			if err != nil {
				return
			}
			switch hdr.Method {
			case "list_windows":
				var req struct {
					IncludeThumbnails bool `json:"include_thumbnails"`
				}
				_ = json.Unmarshal(hdr.Params, &req)
				mu.Lock()
				sawIncludeThumb = req.IncludeThumbnails
				mu.Unlock()

				frame, _ := EncodeFrame(WireHeader{
					Kind:   KindResp,
					ID:     hdr.ID,
					Method: hdr.Method,
					Result: json.RawMessage(`{"windows":[{"window_id":42,"app_name":"Safari","title":"Docs","pid":1234,"on_virtual_display":false,"thumbnail_b64":"iVBORw0KGgo="}]}`),
				}, nil)
				_, _ = sidecarToDriverW.Write(frame)

			case "inject_input":
				var ev HumanInputEvent
				_ = json.Unmarshal(hdr.Params, &ev)
				mu.Lock()
				receivedInputs = append(receivedInputs, ev)
				mu.Unlock()

				respHdr := WireHeader{
					Kind:   KindResp,
					ID:     hdr.ID,
					Method: hdr.Method,
					Result: json.RawMessage(`{"ok":true}`),
				}
				if ev.Kind == "fail" {
					respHdr.Error = "unsupported event kind"
					respHdr.Result = nil
				}
				frame, _ := EncodeFrame(respHdr, nil)
				_, _ = sidecarToDriverW.Write(frame)
			}
		}
	}()

	drv := newSidecarDriverFromPipes(sidecarToDriverR, driverToSidecarW, func() error {
		_ = driverToSidecarW.Close()
		<-sidecarDone
		return nil
	})
	defer drv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	windows, err := drv.ListWindows(ctx)
	if err != nil {
		t.Fatalf("ListWindows error: %v", err)
	}
	mu.Lock()
	gotIncludeThumb := sawIncludeThumb
	mu.Unlock()
	if !gotIncludeThumb {
		t.Fatal("expected list_windows request to set include_thumbnails=true")
	}
	if len(windows) != 1 || windows[0].WindowID != 42 || windows[0].ThumbnailB64 != "iVBORw0KGgo=" {
		t.Fatalf("unexpected windows with thumbnail: %+v", windows)
	}

	clickEv := HumanInputEvent{
		Kind:       "mouse_down",
		X:          0.5,
		Y:          0.25,
		Button:     "left",
		ClickCount: 2,
	}
	if err := drv.InjectInput(ctx, clickEv); err != nil {
		t.Fatalf("InjectInput(mouse_down) error: %v", err)
	}

	keyEv := HumanInputEvent{
		Kind: "key_down",
		Key:  "Enter",
		Text: "\n",
	}
	if err := drv.InjectInput(ctx, keyEv); err != nil {
		t.Fatalf("InjectInput(key_down) error: %v", err)
	}

	if err := drv.InjectInput(ctx, HumanInputEvent{Kind: "fail"}); err == nil {
		t.Fatal("expected error when sidecar rejects inject_input")
	}

	mu.Lock()
	defer mu.Unlock()
	if len(receivedInputs) != 3 {
		t.Fatalf("received %d inject_input calls, want 3", len(receivedInputs))
	}
	if receivedInputs[0] != clickEv {
		t.Fatalf("first inject_input = %+v, want %+v", receivedInputs[0], clickEv)
	}
	if receivedInputs[1] != keyEv {
		t.Fatalf("second inject_input = %+v, want %+v", receivedInputs[1], keyEv)
	}
}

func TestHumanInputEventJSONRoundTrip(t *testing.T) {
	t.Run("drag round-trip", func(t *testing.T) {
		drag := HumanInputEvent{
			Kind:   "drag",
			X:      100.5,
			Y:      200.25,
			X2:     350.75,
			Y2:     425.5,
			Button: "left",
		}
		data, err := json.Marshal(drag)
		if err != nil {
			t.Fatalf("marshal drag: %v", err)
		}

		var got HumanInputEvent
		if err := json.Unmarshal(data, &got); err != nil {
			t.Fatalf("unmarshal drag: %v", err)
		}
		if got != drag {
			t.Fatalf("round-trip drag = %+v, want %+v", got, drag)
		}

		var raw map[string]any
		if err := json.Unmarshal(data, &raw); err != nil {
			t.Fatalf("unmarshal drag raw: %v", err)
		}
		for _, key := range []string{"kind", "x", "y", "x2", "y2", "button"} {
			if _, ok := raw[key]; !ok {
				t.Fatalf("expected key %q in drag JSON %s", key, data)
			}
		}
	})

	t.Run("click omits zero x2 and y2", func(t *testing.T) {
		click := HumanInputEvent{
			Kind:   "click",
			X:      120,
			Y:      240,
			Button: "left",
		}
		data, err := json.Marshal(click)
		if err != nil {
			t.Fatalf("marshal click: %v", err)
		}

		var raw map[string]any
		if err := json.Unmarshal(data, &raw); err != nil {
			t.Fatalf("unmarshal click raw: %v", err)
		}
		if _, ok := raw["x2"]; ok {
			t.Fatalf("expected x2 to be omitted from click JSON %s", data)
		}
		if _, ok := raw["y2"]; ok {
			t.Fatalf("expected y2 to be omitted from click JSON %s", data)
		}
	})
}

func TestSidecarDriverPortalCursorEvent(t *testing.T) {
	_, driverToSidecarW := io.Pipe()
	sidecarToDriverR, sidecarToDriverW := io.Pipe()

	drv := newSidecarDriverFromPipes(sidecarToDriverR, driverToSidecarW, func() error {
		_ = sidecarToDriverW.Close()
		_ = driverToSidecarW.Close()
		return nil
	})
	defer drv.Close()

	evCh := make(chan PortalCursorEvent, 2)
	drv.OnPortalCursor(func(ev PortalCursorEvent) {
		evCh <- ev
	})

	activeFrame, err := EncodeFrame(WireHeader{
		Kind:   KindEvent,
		Method: "portal_cursor",
		Params: json.RawMessage(`{"active":true,"x":640.5,"y":412.25,"pressed":true,"input_kind":"click"}`),
	}, nil)
	if err != nil {
		t.Fatalf("EncodeFrame active portal_cursor: %v", err)
	}
	if _, err := sidecarToDriverW.Write(activeFrame); err != nil {
		t.Fatalf("write active portal_cursor: %v", err)
	}

	exitFrame, err := EncodeFrame(WireHeader{
		Kind:   KindEvent,
		Method: "portal_cursor",
		Params: json.RawMessage(`{"active":false,"x":0,"y":0,"pressed":false}`),
	}, nil)
	if err != nil {
		t.Fatalf("EncodeFrame exit portal_cursor: %v", err)
	}
	if _, err := sidecarToDriverW.Write(exitFrame); err != nil {
		t.Fatalf("write exit portal_cursor: %v", err)
	}

	wantActive := PortalCursorEvent{
		Active:    true,
		X:         640.5,
		Y:         412.25,
		Pressed:   true,
		InputKind: "click",
	}
	select {
	case got := <-evCh:
		if got != wantActive {
			t.Fatalf("active portal_cursor = %+v, want %+v", got, wantActive)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for active portal_cursor event")
	}

	wantExit := PortalCursorEvent{}
	select {
	case got := <-evCh:
		if got != wantExit {
			t.Fatalf("exit portal_cursor = %+v, want %+v", got, wantExit)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for exit portal_cursor event")
	}
}

func TestSidecarDriverAgentCursorEvent(t *testing.T) {
	_, driverToSidecarW := io.Pipe()
	sidecarToDriverR, sidecarToDriverW := io.Pipe()

	drv := newSidecarDriverFromPipes(sidecarToDriverR, driverToSidecarW, func() error {
		_ = sidecarToDriverW.Close()
		_ = driverToSidecarW.Close()
		return nil
	})
	defer drv.Close()

	evCh := make(chan AgentCursorEvent, 2)
	drv.OnAgentCursor(func(ev AgentCursorEvent) {
		evCh <- ev
	})

	clickFrame, err := EncodeFrame(WireHeader{
		Kind:   KindEvent,
		Method: "agent_cursor",
		Params: json.RawMessage(`{"kind":"click","x":173,"y":1026}`),
	}, nil)
	if err != nil {
		t.Fatalf("EncodeFrame click agent_cursor: %v", err)
	}
	if _, err := sidecarToDriverW.Write(clickFrame); err != nil {
		t.Fatalf("write click agent_cursor: %v", err)
	}

	dragFrame, err := EncodeFrame(WireHeader{
		Kind:   KindEvent,
		Method: "agent_cursor",
		Params: json.RawMessage(`{"kind":"drag","x":499,"y":1026,"x2":614,"y2":1026}`),
	}, nil)
	if err != nil {
		t.Fatalf("EncodeFrame drag agent_cursor: %v", err)
	}
	if _, err := sidecarToDriverW.Write(dragFrame); err != nil {
		t.Fatalf("write drag agent_cursor: %v", err)
	}

	select {
	case got := <-evCh:
		if got.Kind != "click" || got.X != 173 || got.Y != 1026 || got.X2 != nil || got.Y2 != nil {
			t.Fatalf("click agent_cursor = %+v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for click agent_cursor event")
	}

	select {
	case got := <-evCh:
		if got.Kind != "drag" || got.X != 499 || got.Y != 1026 || got.X2 == nil || *got.X2 != 614 || got.Y2 == nil || *got.Y2 != 1026 {
			t.Fatalf("drag agent_cursor = %+v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for drag agent_cursor event")
	}
}

func TestSidecarDriverHumanInterruptCanCallRPCWithoutDeadlock(t *testing.T) {
	driverToSidecarR, driverToSidecarW := io.Pipe()
	sidecarToDriverR, sidecarToDriverW := io.Pipe()

	var writeMu sync.Mutex
	sendToDriver := func(h WireHeader) error {
		frame, err := EncodeFrame(h, nil)
		if err != nil {
			return err
		}
		writeMu.Lock()
		defer writeMu.Unlock()
		_, err = sidecarToDriverW.Write(frame)
		return err
	}

	canceledChunkCh := make(chan uint64, 1)
	sidecarDone := make(chan struct{})
	go func() {
		defer close(sidecarDone)
		defer sidecarToDriverW.Close()

		for {
			hdr, _, err := ReadFrame(driverToSidecarR)
			if err != nil {
				return
			}
			if hdr.Method == "cancel_chunk" {
				var req struct {
					ChunkID uint64 `json:"chunk_id"`
				}
				_ = json.Unmarshal(hdr.Params, &req)
				canceledChunkCh <- req.ChunkID
				_ = sendToDriver(WireHeader{
					Kind:   KindResp,
					ID:     hdr.ID,
					Method: hdr.Method,
					Result: json.RawMessage(`{"ok":true}`),
				})
			}
		}
	}()

	drv := newSidecarDriverFromPipes(sidecarToDriverR, driverToSidecarW, func() error {
		_ = driverToSidecarW.Close()
		<-sidecarDone
		return nil
	})
	defer drv.Close()

	callbackDone := make(chan error, 1)
	drv.OnHumanInterrupt(func(reason string) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		callbackDone <- drv.CancelChunk(ctx, 42)
	})

	if err := sendToDriver(WireHeader{
		Kind:   KindEvent,
		Method: "human_interrupt",
		Params: json.RawMessage(`{"reason":"keyboard"}`),
	}); err != nil {
		t.Fatalf("send human_interrupt: %v", err)
	}

	select {
	case err := <-callbackDone:
		if err != nil {
			t.Fatalf("CancelChunk inside OnHumanInterrupt returned error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("deadlock: CancelChunk inside OnHumanInterrupt did not complete")
	}

	select {
	case gotID := <-canceledChunkCh:
		if gotID != 42 {
			t.Fatalf("canceled chunk_id = %d, want 42", gotID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for cancel_chunk RPC")
	}
}

type countingWriteCloser struct {
	mu     sync.Mutex
	writes int
}

func (c *countingWriteCloser) Write(p []byte) (int, error) {
	c.mu.Lock()
	c.writes++
	c.mu.Unlock()
	return len(p), nil
}

func (c *countingWriteCloser) Close() error { return nil }

func (c *countingWriteCloser) writeCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.writes
}

func TestSidecarDriverCancelledContextDoesNotWrite(t *testing.T) {
	sidecarToDriverR, sidecarToDriverW := io.Pipe()
	writer := &countingWriteCloser{}

	drv := newSidecarDriverFromPipes(sidecarToDriverR, writer, func() error {
		_ = sidecarToDriverW.Close()
		return nil
	})
	defer drv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if err := drv.CancelChunk(ctx, 7); !errors.Is(err, context.Canceled) {
		t.Fatalf("CancelChunk(canceled) err = %v, want context.Canceled", err)
	}
	if _, err := drv.ListWindows(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("ListWindows(canceled) err = %v, want context.Canceled", err)
	}
	if got := writer.writeCount(); got != 0 {
		t.Fatalf("cancelled RPCs wrote %d frames to stdin, want 0", got)
	}
}

type signalingWriteCloser struct {
	inner   io.WriteCloser
	entered chan struct{}
	once    sync.Once
}

func (s *signalingWriteCloser) Write(p []byte) (int, error) {
	s.once.Do(func() { close(s.entered) })
	return s.inner.Write(p)
}

func (s *signalingWriteCloser) Close() error {
	return s.inner.Close()
}

func TestSidecarDriverCloseUnblocksHungWrite(t *testing.T) {
	_, driverToSidecarW := io.Pipe()
	sidecarToDriverR, sidecarToDriverW := io.Pipe()

	sw := &signalingWriteCloser{
		inner:   driverToSidecarW,
		entered: make(chan struct{}),
	}

	drv := newSidecarDriverFromPipes(sidecarToDriverR, sw, func() error {
		_ = driverToSidecarW.Close()
		_ = sidecarToDriverW.Close()
		return nil
	})

	callDone := make(chan error, 1)
	go func() {
		_, err := drv.ListWindows(context.Background())
		callDone <- err
	}()

	select {
	case <-sw.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for write to enter hung pipe")
	}

	closeDone := make(chan error, 1)
	go func() {
		closeDone <- drv.Close()
	}()

	select {
	case <-closeDone:
	case <-time.After(2 * time.Second):
		t.Fatal("Close() deadlocked on hung write")
	}

	select {
	case err := <-callDone:
		if err == nil {
			t.Fatal("expected blocked RPC to return error after Close()")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("blocked RPC did not unblock after Close()")
	}
}

func TestSidecarDriverListWindowSummariesAndLaunchApp(t *testing.T) {
	driverToSidecarR, driverToSidecarW := io.Pipe()
	sidecarToDriverR, sidecarToDriverW := io.Pipe()

	var (
		mu              sync.Mutex
		sawIncludeThumb *bool
		sawMovedID      uint32
		sawMovedVirtual bool
		launchedReqs    []string
	)

	sidecarDone := make(chan struct{})
	go func() {
		defer close(sidecarDone)
		defer sidecarToDriverW.Close()

		for {
			hdr, _, err := ReadFrame(driverToSidecarR)
			if err != nil {
				return
			}
			switch hdr.Method {
			case "list_windows":
				var req struct {
					IncludeThumbnails *bool `json:"include_thumbnails"`
				}
				_ = json.Unmarshal(hdr.Params, &req)
				mu.Lock()
				sawIncludeThumb = req.IncludeThumbnails
				mu.Unlock()

				frame, _ := EncodeFrame(WireHeader{
					Kind:   KindResp,
					ID:     hdr.ID,
					Method: hdr.Method,
					Result: json.RawMessage(`{"windows":[{"window_id":77,"app_name":"飞书","title":"收件箱","on_virtual_display":false},{"window_id":88,"app_name":"Notes","title":"Todo","on_virtual_display":true}]}`),
				}, nil)
				_, _ = sidecarToDriverW.Write(frame)

			case "move_window":
				var req struct {
					WindowID  uint32 `json:"window_id"`
					ToVirtual bool   `json:"to_virtual"`
				}
				_ = json.Unmarshal(hdr.Params, &req)
				mu.Lock()
				sawMovedID = req.WindowID
				sawMovedVirtual = req.ToVirtual
				mu.Unlock()

				frame, _ := EncodeFrame(WireHeader{
					Kind:   KindResp,
					ID:     hdr.ID,
					Method: hdr.Method,
					Result: json.RawMessage(`{"ok":true}`),
				}, nil)
				_, _ = sidecarToDriverW.Write(frame)

			case "launch_app":
				var req struct {
					App string `json:"app"`
				}
				_ = json.Unmarshal(hdr.Params, &req)
				mu.Lock()
				launchedReqs = append(launchedReqs, req.App)
				mu.Unlock()

				resp := WireHeader{Kind: KindResp, ID: hdr.ID, Method: hdr.Method}
				switch req.App {
				case "Calculator":
					resp.Result = json.RawMessage(`{"ok":true,"launched":"Calculator"}`)
				case "Missing":
					resp.Result = json.RawMessage(`{"ok":false,"error":"not found"}`)
				default:
					resp.Error = "launch error"
				}
				frame, _ := EncodeFrame(resp, nil)
				_, _ = sidecarToDriverW.Write(frame)
			}
		}
	}()

	drv := newSidecarDriverFromPipes(sidecarToDriverR, driverToSidecarW, func() error {
		_ = driverToSidecarW.Close()
		<-sidecarDone
		return nil
	})
	defer drv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	var wc core.WindowController = drv
	summaries, err := wc.ListWindowSummaries(ctx)
	if err != nil {
		t.Fatalf("ListWindowSummaries error: %v", err)
	}
	mu.Lock()
	thumbFlag := sawIncludeThumb
	mu.Unlock()
	if thumbFlag == nil || *thumbFlag {
		t.Fatalf("expected list_windows include_thumbnails=false, got %v", thumbFlag)
	}
	if len(summaries) != 2 || summaries[0].WindowID != 77 || summaries[0].AppName != "飞书" || summaries[0].OnVirtualDisplay ||
		summaries[1].WindowID != 88 || !summaries[1].OnVirtualDisplay {
		t.Fatalf("unexpected summaries: %+v", summaries)
	}

	if err := wc.MoveWindowToVirtual(ctx, 77); err != nil {
		t.Fatalf("MoveWindowToVirtual error: %v", err)
	}
	mu.Lock()
	gotID, gotVirt := sawMovedID, sawMovedVirtual
	mu.Unlock()
	if gotID != 77 || !gotVirt {
		t.Fatalf("MoveWindowToVirtual sent (id=%d, to_virtual=%v), want (77, true)", gotID, gotVirt)
	}

	launched, err := wc.LaunchApp(ctx, "Calculator")
	if err != nil {
		t.Fatalf("LaunchApp(Calculator) error: %v", err)
	}
	if launched != "Calculator" {
		t.Fatalf("LaunchApp(Calculator) = %q, want Calculator", launched)
	}
	if _, err := wc.LaunchApp(ctx, "Missing"); err == nil {
		t.Fatal("expected error for ok=false launch_app")
	}
	if _, err := wc.LaunchApp(ctx, "Boom"); err == nil {
		t.Fatal("expected error for RPC error launch_app")
	}

	mu.Lock()
	defer mu.Unlock()
	if len(launchedReqs) != 3 || launchedReqs[0] != "Calculator" || launchedReqs[1] != "Missing" || launchedReqs[2] != "Boom" {
		t.Fatalf("unexpected launch_app requests: %+v", launchedReqs)
	}
}

func TestSidecarDriverCaptureAXSnapshotAndUnknownMethodFallback(t *testing.T) {
	t.Run("decodes viewport snapshot", func(t *testing.T) {
		driverToSidecarR, driverToSidecarW := io.Pipe()
		sidecarToDriverR, sidecarToDriverW := io.Pipe()

		done := make(chan struct{})
		go func() {
			defer close(done)
			defer sidecarToDriverW.Close()
			hdr, _, err := ReadFrame(driverToSidecarR)
			if err != nil {
				return
			}
			if hdr.Method != "capture_ax_snapshot" {
				return
			}
			frame, _ := EncodeFrame(WireHeader{
				Kind:   KindResp,
				ID:     hdr.ID,
				Method: hdr.Method,
				Result: json.RawMessage(`{"items":[{"key":"button|Save|33","line":"button \"Save\" (900,400)"}],"more_below":true}`),
			}, nil)
			_, _ = sidecarToDriverW.Write(frame)
		}()

		drv := newSidecarDriverFromPipes(sidecarToDriverR, driverToSidecarW, func() error {
			_ = driverToSidecarW.Close()
			<-done
			return nil
		})
		defer drv.Close()

		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		snap, err := drv.CaptureAXSnapshot(ctx)
		if err != nil {
			t.Fatalf("CaptureAXSnapshot error: %v", err)
		}
		if len(snap.Items) != 1 || snap.Items[0].Line != `button "Save" (900,400)` || !snap.MoreBelow {
			t.Fatalf("unexpected AXSnapshot: %+v", snap)
		}
	})

	t.Run("degrades gracefully when sidecar reports unknown method", func(t *testing.T) {
		driverToSidecarR, driverToSidecarW := io.Pipe()
		sidecarToDriverR, sidecarToDriverW := io.Pipe()

		var rpcCalls atomic.Int32
		done := make(chan struct{})
		go func() {
			defer close(done)
			defer sidecarToDriverW.Close()
			for {
				hdr, _, err := ReadFrame(driverToSidecarR)
				if err != nil {
					return
				}
				rpcCalls.Add(1)
				frame, _ := EncodeFrame(WireHeader{
					Kind:   KindResp,
					ID:     hdr.ID,
					Method: hdr.Method,
					Error:  "unknown method: capture_ax_snapshot",
				}, nil)
				_, _ = sidecarToDriverW.Write(frame)
			}
		}()

		drv := newSidecarDriverFromPipes(sidecarToDriverR, driverToSidecarW, func() error {
			_ = driverToSidecarW.Close()
			<-done
			return nil
		})
		defer drv.Close()

		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		snap1, err := drv.CaptureAXSnapshot(ctx)
		if err != nil || len(snap1.Items) != 0 {
			t.Fatalf("first call got (%+v, %v), want empty/nil", snap1, err)
		}
		snap2, err := drv.CaptureAXSnapshot(ctx)
		if err != nil || len(snap2.Items) != 0 {
			t.Fatalf("second call got (%+v, %v), want empty/nil", snap2, err)
		}
		if got := rpcCalls.Load(); got != 1 {
			t.Fatalf("expected unknown method to be cached after 1 RPC, got %d", got)
		}
	})
}
