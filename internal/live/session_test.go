package live

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/websocket"

	"hachimi/internal/core"
)

func recvEvent(t *testing.T, ch <-chan core.LiveServerEvent) core.LiveServerEvent {
	t.Helper()
	select {
	case ev, ok := <-ch:
		if !ok {
			t.Fatal("events channel closed unexpectedly")
		}
		return ev
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for LiveServerEvent")
		return core.LiveServerEvent{}
	}
}

func TestSetupHandshakeGemini4LiveAndExtendedThinking(t *testing.T) {
	var (
		mu          sync.Mutex
		rawRequests []string
		rawSetups   []map[string]any
		toolResps   []map[string]any
	)

	wsHandler := websocket.Handler(func(ws *websocket.Conn) {
		ws.MaxPayloadBytes = maxPayloadBytes
		defer ws.Close()

		mu.Lock()
		rawRequests = append(rawRequests, ws.Request().URL.RawQuery)
		mu.Unlock()

		var first map[string]any
		if err := websocket.JSON.Receive(ws, &first); err != nil {
			t.Errorf("receive setup: %v", err)
			return
		}
		setupObj, _ := first["setup"].(map[string]any)
		mu.Lock()
		rawSetups = append(rawSetups, setupObj)
		mu.Unlock()

		if err := websocket.JSON.Send(ws, map[string]any{"setupComplete": map[string]any{}}); err != nil {
			return
		}

		var next map[string]any
		if err := websocket.JSON.Receive(ws, &next); err == nil {
			if tr, ok := next["toolResponse"].(map[string]any); ok {
				mu.Lock()
				toolResps = append(toolResps, tr)
				mu.Unlock()
			}
		}
	})

	mux := http.NewServeMux()
	mux.Handle("/ws/v1alpha/BidiGenerateContent", wsHandler)
	mux.Handle("/ws/v1beta/BidiGenerateContent", wsHandler)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	wsAlpha := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws/v1alpha/BidiGenerateContent"
	dialer := NewDialer(core.LiveConfig{
		APIKey: "key+with/special=chars",
		WSURL:  wsAlpha,
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	sess, err := dialer.Connect(ctx, core.LiveConnectParams{
		Model:          "gemini-4-live",
		Mode:           core.LiveModeVoice,
		VoiceName:      "Puck",
		SystemPrompt:   "Operate desktop cleanly.",
		ProactiveVideo: true,
	})
	if err != nil {
		t.Fatalf("Connect gemini-4-live: %v", err)
	}
	ev := recvEvent(t, sess.Events())
	if !ev.SetupComplete {
		t.Fatalf("expected initial SetupComplete event, got %+v", ev)
	}
	_ = sess.Close()

	wsBetaPresetKey := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws/v1beta/BidiGenerateContent?key=already_set"
	dialer.UpdateConfig(core.LiveConfig{
		APIKey: "ignored_key",
		WSURL:  wsBetaPresetKey,
	})

	sessExt, err := dialer.Connect(ctx, core.LiveConnectParams{
		Model:        "gemini-3.8-live-extended-thinking",
		Mode:         core.LiveModeVoice,
		VoiceName:    "",
		SystemPrompt: "Background reasoning mode.",
	})
	if err != nil {
		t.Fatalf("Connect extended-thinking: %v", err)
	}

	callerMap := map[string]any{"ok": true}
	if err := sessExt.SendToolResponses(ctx, []core.LiveToolResponse{
		{ID: "call-1", Name: "click", Response: callerMap},
	}); err != nil {
		t.Fatalf("SendToolResponses extended-thinking: %v", err)
	}
	if _, mutated := callerMap["scheduling"]; mutated {
		t.Fatal("SendToolResponses must not mutate caller Response map")
	}
	_ = sessExt.Close()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		done := len(toolResps) == 1
		mu.Unlock()
		if done {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	mu.Lock()
	defer mu.Unlock()

	if len(rawRequests) != 2 {
		t.Fatalf("expected 2 connections, got %d", len(rawRequests))
	}
	if rawRequests[0] != "key=key%2Bwith%2Fspecial%3Dchars" {
		t.Fatalf("unexpected query on conn 1: %q", rawRequests[0])
	}
	if rawRequests[1] != "key=already_set" {
		t.Fatalf("expected existing key query preserved, got %q", rawRequests[1])
	}

	s1 := rawSetups[0]
	if s1["model"] != "models/gemini-4-live" {
		t.Fatalf("expected models/gemini-4-live, got %v", s1["model"])
	}
	gen1 := s1["generationConfig"].(map[string]any)
	mods1 := gen1["responseModalities"].([]any)
	if len(mods1) != 1 || mods1[0] != "AUDIO" {
		t.Fatalf("expected AUDIO modality, got %v", mods1)
	}
	if gen1["mediaResolution"] != "MEDIA_RESOLUTION_HIGH" {
		t.Fatalf("expected MEDIA_RESOLUTION_HIGH, got %v", gen1["mediaResolution"])
	}
	if _, hasThink := gen1["thinkingConfig"]; hasThink {
		t.Fatalf("expected thinkingConfig omitted for gemini-4-live native thinking, got %v", gen1["thinkingConfig"])
	}
	rtCfg1 := s1["realtimeInputConfig"].(map[string]any)["automaticActivityDetection"].(map[string]any)
	if rtCfg1["startOfSpeechSensitivity"] != "START_SENSITIVITY_LOW" ||
		rtCfg1["endOfSpeechSensitivity"] != "END_SENSITIVITY_HIGH" ||
		rtCfg1["prefixPaddingMs"] != float64(200) ||
		rtCfg1["silenceDurationMs"] != float64(500) {
		t.Fatalf("unexpected automaticActivityDetection: %v", rtCfg1)
	}
	speech1 := gen1["speechConfig"].(map[string]any)["voiceConfig"].(map[string]any)["prebuiltVoiceConfig"].(map[string]any)
	if speech1["voiceName"] != "Puck" {
		t.Fatalf("expected voiceName Puck, got %v", speech1["voiceName"])
	}
	proact1 := s1["proactivity"].(map[string]any)
	if proact1["proactiveAudio"] != true || proact1["proactiveVideo"] != true {
		t.Fatalf("unexpected proactivity: %v", proact1)
	}
	if _, ok := s1["inputAudioTranscription"].(map[string]any); !ok {
		t.Fatal("missing inputAudioTranscription")
	}
	if _, ok := s1["outputAudioTranscription"].(map[string]any); !ok {
		t.Fatal("missing outputAudioTranscription")
	}
	comp1 := s1["contextWindowCompression"].(map[string]any)
	if _, ok := comp1["slidingWindow"].(map[string]any); !ok {
		t.Fatal("missing contextWindowCompression.slidingWindow")
	}
	sys1 := s1["systemInstruction"].(map[string]any)["parts"].([]any)[0].(map[string]any)
	if sys1["text"] != "Operate desktop cleanly." {
		t.Fatalf("unexpected systemInstruction: %v", sys1)
	}

	tools1 := s1["tools"].([]any)[0].(map[string]any)["functionDeclarations"].([]any)
	wantTools := []string{
		"batch", "point_at", "click", "dbl", "rclick", "hover", "drag", "scroll",
		"type_text", "press_key", "open_app", "zoom", "wait_screen", "ask_user", "done",
	}
	if len(tools1) != len(wantTools) {
		t.Fatalf("expected %d tools, got %d", len(wantTools), len(tools1))
	}
	for i, wt := range wantTools {
		decl := tools1[i].(map[string]any)
		if decl["name"] != wt {
			t.Fatalf("tool[%d]: want %q, got %v", i, wt, decl["name"])
		}
		if decl["behavior"] != "NON_BLOCKING" {
			t.Fatalf("tool %s: want NON_BLOCKING, got %v", wt, decl["behavior"])
		}
		params := decl["parameters"].(map[string]any)
		order := params["propertyOrdering"].([]any)
		if len(order) < 1 || order[0] != "think" {
			t.Fatalf("tool %s: expected think first in propertyOrdering, got %v", wt, order)
		}
		if _, hasLedger := params["properties"].(map[string]any)["ledger"]; hasLedger {
			t.Fatalf("tool %s: legacy ledger field must not exist in stream-native schema", wt)
		}
		if wt == "click" {
			if _, hasTarget := params["properties"].(map[string]any)["target"]; !hasTarget {
				t.Fatalf("click tool must expose optional semantic target property")
			}
		}
		if wt == "point_at" {
			xProp := params["properties"].(map[string]any)["x"].(map[string]any)
			if xProp["minimum"] != float64(0) || xProp["maximum"] != float64(1000) {
				t.Fatalf("point_at.x bounds missing or wrong: %v", xProp)
			}
		}
	}

	s2 := rawSetups[1]
	gen2 := s2["generationConfig"].(map[string]any)
	if gen2["thinkingConfig"].(map[string]any)["thinkingLevel"] != "LOW" {
		t.Fatalf("expected LOW thinkingLevel for extended-thinking, got %v", gen2["thinkingConfig"])
	}
	if _, hasSpeech := gen2["speechConfig"]; hasSpeech {
		t.Fatal("expected speechConfig omitted when VoiceName is empty")
	}
	if _, hasProact := s2["proactivity"]; hasProact {
		t.Fatal("expected proactivity omitted on non-v1alpha endpoint")
	}
	tools2 := s2["tools"].([]any)[0].(map[string]any)["functionDeclarations"].([]any)
	for _, rawDecl := range tools2 {
		decl := rawDecl.(map[string]any)
		if decl["behavior"] != "NON_BLOCKING" {
			t.Fatalf("expected NON_BLOCKING on %v, got %v", decl["name"], decl["behavior"])
		}
	}

	if len(toolResps) != 1 {
		t.Fatalf("expected 1 toolResponse on extended-thinking, got %d", len(toolResps))
	}
	fr := toolResps[0]["functionResponses"].([]any)[0].(map[string]any)
	respObj := fr["response"].(map[string]any)
	if respObj["scheduling"] != "INTERRUPT" {
		t.Fatalf("expected scheduling=INTERRUPT for NON_BLOCKING session, got %v", respObj)
	}
}

func TestSetupHandshakeRoboticsERAndTranscribe(t *testing.T) {
	var (
		mu     sync.Mutex
		setups []map[string]any
	)

	srv := httptest.NewServer(websocket.Handler(func(ws *websocket.Conn) {
		defer ws.Close()
		var first map[string]any
		if err := websocket.JSON.Receive(ws, &first); err != nil {
			return
		}
		mu.Lock()
		setups = append(setups, first["setup"].(map[string]any))
		mu.Unlock()
		_ = websocket.JSON.Send(ws, map[string]any{"setupComplete": map[string]any{}})
	}))
	defer srv.Close()

	dialer := NewDialer(core.LiveConfig{
		APIKey: "test-key",
		WSURL:  "ws" + strings.TrimPrefix(srv.URL, "http") + "/v1alpha/ws",
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	for _, model := range []string{"gemini-robotics-er-2-streaming-preview", "models/gemini-3.5-transcribe-live"} {
		sess, err := dialer.Connect(ctx, core.LiveConnectParams{
			Model:          model,
			VoiceName:      "Puck",
			ProactiveVideo: true,
			SystemPrompt:   "Observe.",
		})
		if err != nil {
			t.Fatalf("Connect %s: %v", model, err)
		}
		_ = sess.Close()
	}

	mu.Lock()
	defer mu.Unlock()
	if len(setups) != 2 {
		t.Fatalf("expected 2 setups, got %d", len(setups))
	}

	for i, s := range setups {
		gen := s["generationConfig"].(map[string]any)
		mods := gen["responseModalities"].([]any)
		if len(mods) != 1 || mods[0] != "TEXT" {
			t.Fatalf("setup[%d]: expected TEXT modality, got %v", i, mods)
		}
		if _, ok := s["proactivity"]; ok {
			t.Fatalf("setup[%d]: expected no proactivity on text-only model", i)
		}
		if _, ok := gen["speechConfig"]; ok {
			t.Fatalf("setup[%d]: expected no speechConfig on text-only model", i)
		}
		if _, ok := gen["thinkingConfig"]; ok {
			t.Fatalf("setup[%d]: expected thinkingConfig omitted on text-only model", i)
		}
		if _, ok := s["outputAudioTranscription"]; ok {
			t.Fatalf("setup[%d]: expected no outputAudioTranscription on text-only model", i)
		}
	}
	if _, hasTools := setups[0]["tools"]; !hasTools {
		t.Fatal("expected CUA tools on robotics-er")
	}
}

func TestCausalInitialTurnRealtimeStreamsAndInboundEvents(t *testing.T) {
	wantInitialJPEG := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x01, 0x02, 0x03, 0xFF, 0xD9}
	wantVideoJPEG := []byte{0xFF, 0xD8, 0xFF, 0xDB, 0x09, 0x08, 0xFF, 0xD9}
	wantPCM16k := []byte{0x10, 0x00, 0x20, 0x00, 0x30, 0x00, 0x40, 0x00}
	wantOutPCM1 := []byte{0x01, 0x02, 0x03, 0x04}
	wantOutPCM2 := []byte{0x05, 0x06, 0x07, 0x08}

	receivedCh := make(chan []map[string]any, 1)

	srv := httptest.NewServer(websocket.Handler(func(ws *websocket.Conn) {
		ws.MaxPayloadBytes = maxPayloadBytes
		defer ws.Close()

		var setup map[string]any
		if err := websocket.JSON.Receive(ws, &setup); err != nil {
			return
		}
		if err := websocket.JSON.Send(ws, map[string]any{"setupComplete": map[string]any{}}); err != nil {
			return
		}

		var msgs []map[string]any
		for i := 0; i < 5; i++ {
			var m map[string]any
			if err := websocket.JSON.Receive(ws, &m); err != nil {
				t.Errorf("server receive msg %d: %v", i, err)
				return
			}
			msgs = append(msgs, m)
		}
		receivedCh <- msgs

		_ = websocket.JSON.Send(ws, map[string]any{
			"serverContent": map[string]any{
				"inputTranscription": map[string]any{"text": "open calculator please"},
			},
		})

		binaryFrameJSON, _ := json.Marshal(map[string]any{
			"serverContent": map[string]any{
				"modelTurn": map[string]any{
					"parts": []any{
						map[string]any{"thought": true, "text": "internal hidden thought"},
						map[string]any{
							"inlineData": map[string]any{
								"mimeType": "audio/pcm;rate=24000",
								"data":     base64.StdEncoding.EncodeToString(wantOutPCM1),
							},
						},
						map[string]any{
							"inlineData": map[string]any{
								"mimeType": "audio/pcm;rate=24000",
								"data":     base64.StdEncoding.EncodeToString(wantOutPCM2),
							},
						},
						map[string]any{"text": "Opening Calculator"},
					},
				},
				"outputTranscription": map[string]any{"text": "Opening Calculator now"},
			},
		})
		_ = websocket.Message.Send(ws, binaryFrameJSON)

		_ = websocket.JSON.Send(ws, map[string]any{
			"serverContent": map[string]any{
				"interrupted":  true,
				"turnComplete": true,
			},
			"usageMetadata": map[string]any{
				"promptTokenCount":   412,
				"responseTokenCount": 57,
			},
		})

		_ = websocket.JSON.Send(ws, map[string]any{
			"goAway": map[string]any{
				"timeLeft": "12.5s",
			},
		})
	}))
	defer srv.Close()

	dialer := NewDialer(core.LiveConfig{
		APIKey: "test-key",
		WSURL:  "ws" + strings.TrimPrefix(srv.URL, "http") + "/v1alpha/ws",
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	sess, err := dialer.Connect(ctx, core.LiveConnectParams{Model: "models/gemini-4-live"})
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer sess.Close()

	if ev := recvEvent(t, sess.Events()); !ev.SetupComplete {
		t.Fatalf("expected SetupComplete, got %+v", ev)
	}

	if err := sess.SendInitialTurn(ctx, wantInitialJPEG, "Open Calculator"); err != nil {
		t.Fatalf("SendInitialTurn: %v", err)
	}
	if err := sess.SendRealtimeVideo(ctx, wantVideoJPEG); err != nil {
		t.Fatalf("SendRealtimeVideo: %v", err)
	}
	if err := sess.SendRealtimeAudio(ctx, wantPCM16k); err != nil {
		t.Fatalf("SendRealtimeAudio: %v", err)
	}
	if err := sess.SendAudioStreamEnd(ctx); err != nil {
		t.Fatalf("SendAudioStreamEnd: %v", err)
	}
	if err := sess.SendRealtimeText(ctx, "cancel that"); err != nil {
		t.Fatalf("SendRealtimeText: %v", err)
	}

	msgs := <-receivedCh

	cc := msgs[0]["clientContent"].(map[string]any)
	if cc["turnComplete"] != true {
		t.Fatalf("expected turnComplete=true, got %v", cc["turnComplete"])
	}
	turn0 := cc["turns"].([]any)[0].(map[string]any)
	if turn0["role"] != "user" {
		t.Fatalf("expected role=user, got %v", turn0["role"])
	}
	parts := turn0["parts"].([]any)
	if len(parts) != 2 {
		t.Fatalf("expected 2 causal parts (image then text), got %d", len(parts))
	}
	imgInline := parts[0].(map[string]any)["inlineData"].(map[string]any)
	if imgInline["mimeType"] != "image/jpeg" {
		t.Fatalf("expected image/jpeg, got %v", imgInline["mimeType"])
	}
	gotInitBytes, _ := base64.StdEncoding.DecodeString(imgInline["data"].(string))
	if !bytes.Equal(gotInitBytes, wantInitialJPEG) {
		t.Fatalf("initial turn JPEG mismatch: got %x, want %x", gotInitBytes, wantInitialJPEG)
	}
	if parts[1].(map[string]any)["text"] != "Open Calculator" {
		t.Fatalf("expected text in part[1], got %v", parts[1])
	}

	riVideo := msgs[1]["realtimeInput"].(map[string]any)
	if len(riVideo) != 1 {
		t.Fatalf("expected only video key in realtimeInput, got %v", riVideo)
	}
	vidBlob := riVideo["video"].(map[string]any)
	gotVidBytes, _ := base64.StdEncoding.DecodeString(vidBlob["data"].(string))
	if vidBlob["mimeType"] != "image/jpeg" || !bytes.Equal(gotVidBytes, wantVideoJPEG) {
		t.Fatalf("realtime video mismatch: %v", vidBlob)
	}

	riAudio := msgs[2]["realtimeInput"].(map[string]any)
	if len(riAudio) != 1 {
		t.Fatalf("expected only audio key in realtimeInput, got %v", riAudio)
	}
	audBlob := riAudio["audio"].(map[string]any)
	gotPCM, _ := base64.StdEncoding.DecodeString(audBlob["data"].(string))
	if audBlob["mimeType"] != "audio/pcm;rate=16000" || !bytes.Equal(gotPCM, wantPCM16k) {
		t.Fatalf("realtime audio mismatch: %v", audBlob)
	}

	riEnd := msgs[3]["realtimeInput"].(map[string]any)
	if len(riEnd) != 1 || riEnd["audioStreamEnd"] != true {
		t.Fatalf("unexpected audioStreamEnd payload: %v", riEnd)
	}

	riText := msgs[4]["realtimeInput"].(map[string]any)
	if len(riText) != 1 || riText["text"] != "cancel that" {
		t.Fatalf("unexpected realtimeInput text payload: %v", riText)
	}

	ev1 := recvEvent(t, sess.Events())
	if ev1.InputTranscription != "open calculator please" {
		t.Fatalf("unexpected InputTranscription: %+v", ev1)
	}

	ev2 := recvEvent(t, sess.Events())
	wantCombinedPCM := append(append([]byte{}, wantOutPCM1...), wantOutPCM2...)
	if !bytes.Equal(ev2.AudioPCM24k, wantCombinedPCM) {
		t.Fatalf("AudioPCM24k mismatch: got %x, want %x", ev2.AudioPCM24k, wantCombinedPCM)
	}
	if ev2.TextDelta != "Opening Calculator" {
		t.Fatalf("TextDelta should exclude thought parts: got %q", ev2.TextDelta)
	}
	if ev2.OutputTranscription != "Opening Calculator now" {
		t.Fatalf("OutputTranscription mismatch: got %q", ev2.OutputTranscription)
	}

	ev3 := recvEvent(t, sess.Events())
	if !ev3.Interrupted || !ev3.TurnComplete || ev3.PromptTokens != 412 || ev3.ResponseTokens != 57 {
		t.Fatalf("unexpected turnComplete/usage event: %+v", ev3)
	}

	ev4 := recvEvent(t, sess.Events())
	if ev4.GoAwayTimeLeftMs != 12500 {
		t.Fatalf("expected GoAwayTimeLeftMs=12500, got %d", ev4.GoAwayTimeLeftMs)
	}
}

func TestToolCallsAndMultimodalToolResponses(t *testing.T) {
	cropJPEG := []byte{0xFF, 0xD8, 0xFF, 0xC0, 0xAA, 0xBB, 0xCC, 0xFF, 0xD9}
	gotMsgsCh := make(chan []map[string]any, 1)

	srv := httptest.NewServer(websocket.Handler(func(ws *websocket.Conn) {
		defer ws.Close()
		var setup map[string]any
		if err := websocket.JSON.Receive(ws, &setup); err != nil {
			return
		}
		_ = websocket.JSON.Send(ws, map[string]any{"setupComplete": map[string]any{}})

		_ = websocket.JSON.Send(ws, map[string]any{
			"toolCall": map[string]any{
				"functionCalls": []any{
					map[string]any{
						"id":   "tc-zoom-1",
						"name": "zoom",
						"args": map[string]any{"think": "inspect small button", "x1": 100, "y1": 200, "x2": 300, "y2": 400},
					},
					map[string]any{
						"id":   "tc-batch-2",
						"name": "batch",
						"args": map[string]any{
							"think":  "focus search and submit",
							"ledger": "step=1",
							"steps": []any{
								map[string]any{"kind": "click", "x": 250, "y": 310},
								map[string]any{"kind": "type_text", "text": "Hachimi", "press_enter": true},
							},
						},
					},
				},
			},
		})

		var msgs []map[string]any
		for i := 0; i < 2; i++ {
			var m map[string]any
			if err := websocket.JSON.Receive(ws, &m); err != nil {
				break
			}
			msgs = append(msgs, m)
		}
		gotMsgsCh <- msgs
	}))
	defer srv.Close()

	dialer := NewDialer(core.LiveConfig{
		APIKey: "test-key",
		WSURL:  "ws" + strings.TrimPrefix(srv.URL, "http") + "/v1alpha/ws",
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	sess, err := dialer.Connect(ctx, core.LiveConnectParams{Model: "gemini-4-live"})
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer sess.Close()

	_ = recvEvent(t, sess.Events())
	tcEv := recvEvent(t, sess.Events())
	if len(tcEv.ToolCalls) != 2 {
		t.Fatalf("expected 2 tool calls, got %d", len(tcEv.ToolCalls))
	}
	if tcEv.ToolCalls[0].ID != "tc-zoom-1" || tcEv.ToolCalls[0].Name != "zoom" {
		t.Fatalf("unexpected toolCall[0]: %+v", tcEv.ToolCalls[0])
	}
	if tcEv.ToolCalls[1].ID != "tc-batch-2" || tcEv.ToolCalls[1].Name != "batch" {
		t.Fatalf("unexpected toolCall[1]: %+v", tcEv.ToolCalls[1])
	}

	err = sess.SendToolResponses(ctx, []core.LiveToolResponse{
		{
			ID:       "tc-zoom-1",
			Name:     "zoom",
			Response: map[string]any{"status": "ZOOM_CROP", "frame_status": "ZOOM_CROP"},
			JPEGs:    [][]byte{cropJPEG},
		},
		{
			ID:       "tc-batch-2",
			Name:     "batch",
			Response: map[string]any{"executed_count": 2},
		},
	})
	if err != nil {
		t.Fatalf("SendToolResponses: %v", err)
	}

	msgs := <-gotMsgsCh
	if len(msgs) != 2 {
		t.Fatalf("expected 2 wire messages (SILENT toolResponse + high-res clientContent), got %d", len(msgs))
	}

	frs := msgs[0]["toolResponse"].(map[string]any)["functionResponses"].([]any)
	if len(frs) != 2 {
		t.Fatalf("expected 2 functionResponses, got %d", len(frs))
	}

	fr0 := frs[0].(map[string]any)
	if fr0["id"] != "tc-zoom-1" || fr0["name"] != "zoom" {
		t.Fatalf("unexpected fr0 header: %v", fr0)
	}
	if fr0["response"].(map[string]any)["scheduling"] != "SILENT" {
		t.Fatalf("expected scheduling=SILENT before high-res clientContent turn, got %v", fr0["response"])
	}
	if _, hasParts := fr0["parts"]; hasParts {
		t.Fatalf("NON_BLOCKING toolResponse must not attach low-res parts, got %v", fr0["parts"])
	}

	cc := msgs[1]["clientContent"].(map[string]any)
	if cc["turnComplete"] != true {
		t.Fatalf("expected turnComplete=true on follow-up clientContent, got %v", cc)
	}
	turns := cc["turns"].([]any)
	parts := turns[0].(map[string]any)["parts"].([]any)
	if len(parts) != 2 {
		t.Fatalf("expected 2 parts (inlineData + trigger text), got %d", len(parts))
	}
	inline0 := parts[0].(map[string]any)["inlineData"].(map[string]any)
	if inline0["mimeType"] != "image/jpeg" {
		t.Fatalf("expected image/jpeg in clientContent part, got %v", inline0["mimeType"])
	}
	decodedCrop, _ := base64.StdEncoding.DecodeString(inline0["data"].(string))
	if !bytes.Equal(decodedCrop, cropJPEG) {
		t.Fatalf("high-res clientContent JPEG mismatch: got %x, want %x", decodedCrop, cropJPEG)
	}
}

func TestConcurrentWritesAndLargePayload(t *testing.T) {
	const workers = 20
	const totalExpected = workers*3 + 1

	var receivedCount atomic.Int32
	allReceived := make(chan struct{})

	srv := httptest.NewServer(websocket.Handler(func(ws *websocket.Conn) {
		ws.MaxPayloadBytes = maxPayloadBytes
		defer ws.Close()

		var setup map[string]any
		if err := websocket.JSON.Receive(ws, &setup); err != nil {
			return
		}
		_ = websocket.JSON.Send(ws, map[string]any{"setupComplete": map[string]any{}})

		for {
			var msg map[string]any
			if err := websocket.JSON.Receive(ws, &msg); err != nil {
				return
			}
			if int(receivedCount.Add(1)) == totalExpected {
				close(allReceived)
				return
			}
		}
	}))
	defer srv.Close()

	dialer := NewDialer(core.LiveConfig{
		APIKey: "test-key",
		WSURL:  "ws" + strings.TrimPrefix(srv.URL, "http") + "/v1alpha/ws",
	})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	sess, err := dialer.Connect(ctx, core.LiveConnectParams{Model: "gemini-4-live"})
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}

	largeFrame := bytes.Repeat([]byte{0xAB}, 1536*1024)
	if err := sess.SendRealtimeVideo(ctx, largeFrame); err != nil {
		t.Fatalf("SendRealtimeVideo 1.5MB: %v", err)
	}

	var wg sync.WaitGroup
	errCh := make(chan error, workers*3)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			if err := sess.SendRealtimeVideo(ctx, []byte{0xFF, 0xD8, byte(id), 0xFF, 0xD9}); err != nil {
				errCh <- err
			}
			if err := sess.SendRealtimeAudio(ctx, []byte{byte(id), 0x00, byte(id), 0x00}); err != nil {
				errCh <- err
			}
			if err := sess.SendToolResponses(ctx, []core.LiveToolResponse{
				{ID: "id", Name: "click", Response: map[string]any{"worker": id}},
			}); err != nil {
				errCh <- err
			}
		}(i)
	}
	wg.Wait()
	close(errCh)

	for err := range errCh {
		t.Fatalf("concurrent write error: %v", err)
	}

	select {
	case <-allReceived:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for %d messages, got %d", totalExpected, receivedCount.Load())
	}

	if err := sess.Close(); err != nil {
		t.Fatalf("first Close: %v", err)
	}
	if err := sess.Close(); err != nil {
		t.Fatalf("idempotent second Close: %v", err)
	}
}

func TestSessionResumptionHandlePersistenceAcrossReconnects(t *testing.T) {
	var (
		mu      sync.Mutex
		handles []string
		connIdx int
	)

	srv := httptest.NewServer(websocket.Handler(func(ws *websocket.Conn) {
		defer ws.Close()
		var first map[string]any
		if err := websocket.JSON.Receive(ws, &first); err != nil {
			return
		}
		setup := first["setup"].(map[string]any)
		var gotHandle string
		if sr, ok := setup["sessionResumption"].(map[string]any); ok {
			gotHandle, _ = sr["handle"].(string)
		}

		mu.Lock()
		idx := connIdx
		connIdx++
		handles = append(handles, gotHandle)
		mu.Unlock()

		_ = websocket.JSON.Send(ws, map[string]any{"setupComplete": map[string]any{}})

		if idx == 0 {
			_ = websocket.JSON.Send(ws, map[string]any{
				"sessionResumptionUpdate": map[string]any{
					"newHandle": "handle-v1",
					"resumable": true,
				},
			})
			_ = websocket.JSON.Send(ws, map[string]any{
				"sessionResumptionUpdate": map[string]any{
					"newHandle": "",
					"resumable": false,
				},
			})
			_ = websocket.JSON.Send(ws, map[string]any{
				"sessionResumptionUpdate": map[string]any{
					"newHandle": "handle-v2",
					"resumable": true,
				},
			})
			_ = websocket.JSON.Send(ws, map[string]any{
				"serverContent": map[string]any{"turnComplete": true},
			})
		}
		var drain map[string]any
		_ = websocket.JSON.Receive(ws, &drain)
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/v1alpha/ws"
	dialer := NewDialer(core.LiveConfig{
		APIKey: "key-1",
		WSURL:  wsURL,
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	sess1, err := dialer.Connect(ctx, core.LiveConnectParams{
		Model: "gemini-4-live",
		Mode:  core.LiveModeVoice,
	})
	if err != nil {
		t.Fatalf("Connect 1: %v", err)
	}
	if ev := recvEvent(t, sess1.Events()); !ev.SetupComplete {
		t.Fatalf("expected SetupComplete on sess1, got %+v", ev)
	}
	if ev := recvEvent(t, sess1.Events()); !ev.TurnComplete {
		t.Fatalf("expected TurnComplete after resumption updates without empty events, got %+v", ev)
	}
	_ = sess1.Close()

	sess2, err := dialer.Connect(ctx, core.LiveConnectParams{
		Model: "models/gemini-4-live",
		Mode:  core.LiveModeVoice,
	})
	if err != nil {
		t.Fatalf("Connect 2 (same model+mode): %v", err)
	}
	_ = sess2.Close()

	sess3, err := dialer.Connect(ctx, core.LiveConnectParams{
		Model: "models/gemini-4-live",
		Mode:  core.LiveModeSilent,
	})
	if err != nil {
		t.Fatalf("Connect 3 (different mode): %v", err)
	}
	_ = sess3.Close()

	dialer.UpdateConfig(core.LiveConfig{
		APIKey: "key-2",
		WSURL:  wsURL,
	})
	sess4, err := dialer.Connect(ctx, core.LiveConnectParams{
		Model: "models/gemini-4-live",
		Mode:  core.LiveModeVoice,
	})
	if err != nil {
		t.Fatalf("Connect 4 (after APIKey change): %v", err)
	}
	_ = sess4.Close()

	mu.Lock()
	defer mu.Unlock()
	want := []string{"", "handle-v2", "", ""}
	if len(handles) != len(want) {
		t.Fatalf("expected %d connects, got %d (%v)", len(want), len(handles), handles)
	}
	for i := range want {
		if handles[i] != want[i] {
			t.Fatalf("connect[%d] handle: got %q, want %q", i, handles[i], want[i])
		}
	}
}

func TestDirectTLSAndHTTPConnectProxyTunnel(t *testing.T) {
	tlsBackend := httptest.NewTLSServer(websocket.Handler(func(ws *websocket.Conn) {
		defer ws.Close()
		var setup map[string]any
		if err := websocket.JSON.Receive(ws, &setup); err != nil {
			return
		}
		_ = websocket.JSON.Send(ws, map[string]any{"setupComplete": map[string]any{}})
		var msg map[string]any
		if err := websocket.JSON.Receive(ws, &msg); err != nil {
			return
		}
		_ = websocket.JSON.Send(ws, map[string]any{
			"serverContent": map[string]any{"turnComplete": true},
		})
	}))
	defer tlsBackend.Close()

	certPool := x509.NewCertPool()
	certPool.AddCert(tlsBackend.Certificate())
	testTLS := &tls.Config{RootCAs: certPool}

	wssURL := "wss" + strings.TrimPrefix(tlsBackend.URL, "https") + "/v1alpha/ws"

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	directDialer := NewDialer(core.LiveConfig{
		APIKey: "tls-direct-key",
		WSURL:  wssURL,
	})
	directDialer.tlsConfig = testTLS

	directSess, err := directDialer.Connect(ctx, core.LiveConnectParams{Model: "gemini-4-live"})
	if err != nil {
		t.Fatalf("Direct TLS Connect: %v", err)
	}
	_ = recvEvent(t, directSess.Events())
	if err := directSess.SendRealtimeText(ctx, "hello over direct tls"); err != nil {
		t.Fatalf("Direct TLS SendRealtimeText: %v", err)
	}
	if ev := recvEvent(t, directSess.Events()); !ev.TurnComplete {
		t.Fatalf("Direct TLS expected TurnComplete, got %+v", ev)
	}
	_ = directSess.Close()

	var proxyConnectHits atomic.Int32
	var proxyAuthSaw atomic.Value

	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		proxyConnectHits.Add(1)
		proxyAuthSaw.Store(r.Header.Get("Proxy-Authorization"))

		upConn, err := net.DialTimeout("tcp", r.Host, 5*time.Second)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		hj, ok := w.(http.Hijacker)
		if !ok {
			_ = upConn.Close()
			http.Error(w, "no hijacker", http.StatusInternalServerError)
			return
		}
		clientConn, clientBuf, err := hj.Hijack()
		if err != nil {
			_ = upConn.Close()
			return
		}
		_, _ = clientConn.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"))

		go func() {
			if clientBuf.Reader.Buffered() > 0 {
				_, _ = io.CopyN(upConn, clientBuf, int64(clientBuf.Reader.Buffered()))
			}
			_, _ = io.Copy(upConn, clientConn)
			_ = upConn.Close()
		}()
		go func() {
			_, _ = io.Copy(clientConn, upConn)
			_ = clientConn.Close()
		}()
	}))
	defer proxySrv.Close()

	proxyHost := strings.TrimPrefix(proxySrv.URL, "http://")
	proxyDialer := NewDialer(core.LiveConfig{
		APIKey:   "tls-proxy-key",
		WSURL:    wssURL,
		ProxyURL: "http://agent:secret@" + proxyHost,
	})
	proxyDialer.tlsConfig = testTLS

	proxySess, err := proxyDialer.Connect(ctx, core.LiveConnectParams{Model: "gemini-4-live"})
	if err != nil {
		t.Fatalf("HTTP CONNECT Proxy TLS Connect: %v", err)
	}
	_ = recvEvent(t, proxySess.Events())
	if err := proxySess.SendRealtimeText(ctx, "hello through connect tunnel"); err != nil {
		t.Fatalf("Proxy TLS SendRealtimeText: %v", err)
	}
	if ev := recvEvent(t, proxySess.Events()); !ev.TurnComplete {
		t.Fatalf("Proxy TLS expected TurnComplete, got %+v", ev)
	}
	_ = proxySess.Close()

	if proxyConnectHits.Load() != 1 {
		t.Fatalf("expected 1 HTTP CONNECT request through proxy, got %d", proxyConnectHits.Load())
	}
	wantAuth := "Basic " + base64.StdEncoding.EncodeToString([]byte("agent:secret"))
	if gotAuth, _ := proxyAuthSaw.Load().(string); gotAuth != wantAuth {
		t.Fatalf("Proxy-Authorization mismatch: got %q, want %q", gotAuth, wantAuth)
	}
}

func TestDialerFallsBackToColdConnectOnStaleResumptionHandle(t *testing.T) {
	var (
		mu      sync.Mutex
		handles []string
		connIdx int
	)

	srv := httptest.NewServer(websocket.Handler(func(ws *websocket.Conn) {
		defer ws.Close()
		var first map[string]any
		if err := websocket.JSON.Receive(ws, &first); err != nil {
			return
		}
		setup, _ := first["setup"].(map[string]any)
		var gotHandle string
		if sr, ok := setup["sessionResumption"].(map[string]any); ok {
			gotHandle, _ = sr["handle"].(string)
		}

		mu.Lock()
		idx := connIdx
		connIdx++
		handles = append(handles, gotHandle)
		mu.Unlock()

		if idx == 0 {
			return
		}

		_ = websocket.JSON.Send(ws, map[string]any{"setupComplete": map[string]any{}})
		var drain map[string]any
		_ = websocket.JSON.Receive(ws, &drain)
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/v1alpha/ws"
	dialer := NewDialer(core.LiveConfig{
		APIKey: "test-key",
		WSURL:  wsURL,
	})
	rKey := resumptionKey{
		model: core.CanonicalLiveModel("gemini-4-live"),
		mode:  core.LiveModeVoice,
	}
	dialer.setResumptionHandle(rKey, "stale-handle")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	sess, err := dialer.Connect(ctx, core.LiveConnectParams{
		Model: "gemini-4-live",
		Mode:  core.LiveModeVoice,
	})
	if err != nil {
		t.Fatalf("Connect with stale handle should fall back to cold connect, got err: %v", err)
	}
	defer sess.Close()

	if ev := recvEvent(t, sess.Events()); !ev.SetupComplete {
		t.Fatalf("expected SetupComplete after cold fallback, got %+v", ev)
	}

	mu.Lock()
	gotHandles := append([]string(nil), handles...)
	mu.Unlock()

	if len(gotHandles) != 2 {
		t.Fatalf("expected 2 WS attempts (stale + cold retry), got %d (%v)", len(gotHandles), gotHandles)
	}
	if gotHandles[0] != "stale-handle" {
		t.Fatalf("attempt[0] handle = %q, want %q", gotHandles[0], "stale-handle")
	}
	if gotHandles[1] != "" {
		t.Fatalf("attempt[1] handle = %q, want empty string", gotHandles[1])
	}
	if remaining := dialer.getResumptionHandle(rKey); remaining != "" {
		t.Fatalf("stale handle was not cleared: got %q", remaining)
	}
}

func TestBuildSetupMessageVADAndFormatScreenUpdateTrigger(t *testing.T) {
	msg, nonBlocking := buildSetupMessage("gemini-4-live", "wss://example.com/v1alpha/ws", core.LiveConnectParams{
		Mode:      core.LiveModeVoice,
		VoiceName: "Puck",
	}, "")
	if !nonBlocking {
		t.Fatal("expected nonBlocking=true for gemini-4-live")
	}
	if msg.Setup == nil || msg.Setup.RealtimeInputConfig == nil || msg.Setup.RealtimeInputConfig.AutomaticActivityDetection == nil {
		t.Fatalf("missing AutomaticActivityDetection in setup: %+v", msg.Setup)
	}
	vad := msg.Setup.RealtimeInputConfig.AutomaticActivityDetection
	if vad.StartOfSpeechSensitivity != "START_SENSITIVITY_LOW" ||
		vad.EndOfSpeechSensitivity != "END_SENSITIVITY_HIGH" ||
		vad.PrefixPaddingMs != 200 ||
		vad.SilenceDurationMs != 500 {
		t.Fatalf("unexpected VAD config: %+v", vad)
	}

	got := formatScreenUpdateTrigger([]core.LiveToolResponse{
		{
			ID:   "tc-1",
			Name: "click",
			Response: map[string]any{
				"pinned_goal":    "Export monthly report",
				"recent_context": "user: Export monthly report | agent: Opening reports tab",
				"frame_epoch":    uint64(7),
				"delta_ms":       int64(420),
				"frame_status":   "STATIC",
			},
		},
	})
	wantPrefix := "Active goal: Export monthly report\nRecent context: user: Export monthly report | agent: Opening reports tab\n"
	if !strings.HasPrefix(got, wantPrefix) {
		t.Fatalf("trigger missing expected Active goal + Recent context prefix:\ngot:  %q\nwant: %q", got, wantPrefix)
	}
	if !strings.Contains(got, "after click (frame #7, +420ms, frame_status=STATIC).") {
		t.Fatalf("trigger missing monotonic temporal anchor hints: %q", got)
	}

	gotFloat := formatScreenUpdateTrigger([]core.LiveToolResponse{
		{
			ID:   "tc-2",
			Name: "wait_screen",
			Response: map[string]any{
				"frame_epoch": float64(12),
				"delta_ms":    float64(0),
			},
		},
	})
	if !strings.Contains(gotFloat, "after wait_screen (frame #12, +0ms).") {
		t.Fatalf("trigger did not handle float64 frame_epoch/delta_ms: %q", gotFloat)
	}
}
