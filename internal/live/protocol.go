package live

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"hachimi/internal/core"
)

type wireEmptyObject struct{}

type wireClientMessage struct {
	Setup         *wireSetup         `json:"setup,omitempty"`
	ClientContent *wireClientContent `json:"clientContent,omitempty"`
	RealtimeInput *wireRealtimeInput `json:"realtimeInput,omitempty"`
	ToolResponse  *wireToolResponse  `json:"toolResponse,omitempty"`
}

type wireSetup struct {
	Model                    string                        `json:"model"`
	GenerationConfig         *wireGenerationConfig         `json:"generationConfig,omitempty"`
	SystemInstruction        *wireContent                  `json:"systemInstruction,omitempty"`
	Tools                    []Tool                        `json:"tools,omitempty"`
	RealtimeInputConfig      *wireRealtimeInputConfig      `json:"realtimeInputConfig,omitempty"`
	SessionResumption        *wireSessionResumptionConfig  `json:"sessionResumption,omitempty"`
	ContextWindowCompression *wireContextWindowCompression `json:"contextWindowCompression,omitempty"`
	InputAudioTranscription  *wireEmptyObject              `json:"inputAudioTranscription,omitempty"`
	OutputAudioTranscription *wireEmptyObject              `json:"outputAudioTranscription,omitempty"`
	Proactivity              *wireProactivityConfig        `json:"proactivity,omitempty"`
}

type wireRealtimeInputConfig struct {
	AutomaticActivityDetection *wireAutomaticActivityDetection `json:"automaticActivityDetection,omitempty"`
}

type wireAutomaticActivityDetection struct {
	StartOfSpeechSensitivity string `json:"startOfSpeechSensitivity,omitempty"`
	EndOfSpeechSensitivity   string `json:"endOfSpeechSensitivity,omitempty"`
	PrefixPaddingMs          int    `json:"prefixPaddingMs,omitempty"`
	SilenceDurationMs        int    `json:"silenceDurationMs,omitempty"`
}

type wireGenerationConfig struct {
	ResponseModalities []string            `json:"responseModalities,omitempty"`
	MediaResolution    string              `json:"mediaResolution,omitempty"`
	ThinkingConfig     *wireThinkingConfig `json:"thinkingConfig,omitempty"`
	SpeechConfig       *wireSpeechConfig   `json:"speechConfig,omitempty"`
}

type wireThinkingConfig struct {
	ThinkingLevel string `json:"thinkingLevel,omitempty"`
}

type wireSpeechConfig struct {
	VoiceConfig *wireVoiceConfig `json:"voiceConfig,omitempty"`
}

type wireVoiceConfig struct {
	PrebuiltVoiceConfig *wirePrebuiltVoiceConfig `json:"prebuiltVoiceConfig,omitempty"`
}

type wirePrebuiltVoiceConfig struct {
	VoiceName string `json:"voiceName,omitempty"`
}

type wireProactivityConfig struct {
	ProactiveAudio bool `json:"proactiveAudio"`
	ProactiveVideo bool `json:"proactiveVideo"`
}

type wireSessionResumptionConfig struct {
	Handle string `json:"handle,omitempty"`
}

type wireContextWindowCompression struct {
	TriggerTokens string                        `json:"triggerTokens,omitempty"`
	SlidingWindow *wireContextCompressionWindow `json:"slidingWindow,omitempty"`
}

type wireContextCompressionWindow struct {
	TargetTokens string `json:"targetTokens,omitempty"`
}

type wireClientContent struct {
	Turns        []wireContent `json:"turns"`
	TurnComplete bool          `json:"turnComplete"`
}

type wireContent struct {
	Role  string     `json:"role,omitempty"`
	Parts []wirePart `json:"parts"`
}

type wirePart struct {
	Text       *string   `json:"text,omitempty"`
	InlineData *wireBlob `json:"inlineData,omitempty"`
	Thought    bool      `json:"thought,omitempty"`
}

type wireBlob struct {
	MimeType string `json:"mimeType"`
	Data     string `json:"data"`
}

type wireRealtimeInput struct {
	Video          *wireBlob `json:"video,omitempty"`
	Audio          *wireBlob `json:"audio,omitempty"`
	AudioStreamEnd bool      `json:"audioStreamEnd,omitempty"`
	Text           *string   `json:"text,omitempty"`
}

type wireToolResponse struct {
	FunctionResponses []wireFunctionResponse `json:"functionResponses"`
}

type wireFunctionResponse struct {
	ID       string                     `json:"id,omitempty"`
	Name     string                     `json:"name"`
	Response map[string]any             `json:"response"`
	Parts    []wireFunctionResponsePart `json:"parts,omitempty"`
}

type wireFunctionResponsePart struct {
	InlineData *wireBlob `json:"inlineData,omitempty"`
}

type wireServerMessage struct {
	SetupComplete           map[string]any               `json:"setupComplete,omitempty"`
	ServerContent           *wireServerContent           `json:"serverContent,omitempty"`
	ToolCall                *wireToolCall                `json:"toolCall,omitempty"`
	GoAway                  *wireGoAway                  `json:"goAway,omitempty"`
	SessionResumptionUpdate *wireSessionResumptionUpdate `json:"sessionResumptionUpdate,omitempty"`
	UsageMetadata           *wireUsageMetadata           `json:"usageMetadata,omitempty"`
	Error                   *wireRPCError                `json:"error,omitempty"`
}

type wireServerContent struct {
	ModelTurn           *wireContent       `json:"modelTurn,omitempty"`
	InputTranscription  *wireTranscription `json:"inputTranscription,omitempty"`
	OutputTranscription *wireTranscription `json:"outputTranscription,omitempty"`
	TurnComplete        bool               `json:"turnComplete,omitempty"`
	Interrupted         bool               `json:"interrupted,omitempty"`
}

type wireTranscription struct {
	Text string `json:"text,omitempty"`
}

type wireToolCall struct {
	FunctionCalls []wireFunctionCall `json:"functionCalls,omitempty"`
}

type wireFunctionCall struct {
	ID   string         `json:"id,omitempty"`
	Name string         `json:"name"`
	Args map[string]any `json:"args,omitempty"`
}

type wireGoAway struct {
	TimeLeft json.RawMessage `json:"timeLeft,omitempty"`
}

type wireSessionResumptionUpdate struct {
	NewHandle string `json:"newHandle,omitempty"`
	Resumable bool   `json:"resumable,omitempty"`
}

type wireUsageMetadata struct {
	PromptTokenCount        int `json:"promptTokenCount,omitempty"`
	CachedContentTokenCount int `json:"cachedContentTokenCount,omitempty"`
	ToolUsePromptTokenCount int `json:"toolUsePromptTokenCount,omitempty"`
	ResponseTokenCount      int `json:"responseTokenCount,omitempty"`
	CandidatesTokenCount    int `json:"candidatesTokenCount,omitempty"`
	ThoughtsTokenCount      int `json:"thoughtsTokenCount,omitempty"`
	TotalTokenCount         int `json:"totalTokenCount,omitempty"`
}

type wireRPCError struct {
	Code    int    `json:"code,omitempty"`
	Status  string `json:"status,omitempty"`
	Message string `json:"message,omitempty"`
}

func buildSetupMessage(model, wsURL string, params core.LiveConnectParams, resumptionHandle string) (wireClientMessage, bool) {
	canonicalModel := core.CanonicalLiveModel(model)
	lowerModel := strings.ToLower(canonicalModel)
	isRobotics := strings.Contains(lowerModel, "robotics-er")
	isTranscribe := strings.Contains(lowerModel, "transcribe")
	isTextOnly := isRobotics || isTranscribe
	isExtendedThinking := !isTextOnly && strings.Contains(lowerModel, "extended-thinking")
	nonBlocking := isExtendedThinking

	setup := &wireSetup{
		Model: canonicalModel,
	}

	if prompt := strings.TrimSpace(params.SystemPrompt); prompt != "" {
		setup.SystemInstruction = &wireContent{
			Parts: []wirePart{{Text: &prompt}},
		}
	}

	if isTextOnly {
		genCfg := &wireGenerationConfig{
			ResponseModalities: []string{"TEXT"},
		}
		if !isTranscribe {
			genCfg.MediaResolution = "MEDIA_RESOLUTION_HIGH"
			setup.Tools = CUATools(ToolBehaviorBlocking)
			setup.ContextWindowCompression = &wireContextWindowCompression{
				TriggerTokens: "32000",
				SlidingWindow: &wireContextCompressionWindow{TargetTokens: "16000"},
			}
		}
		setup.GenerationConfig = genCfg
		setup.InputAudioTranscription = &wireEmptyObject{}
		if resumptionHandle != "" || !isTranscribe {
			setup.SessionResumption = &wireSessionResumptionConfig{Handle: resumptionHandle}
		}
		return wireClientMessage{Setup: setup}, false
	}

	toolBehavior := ToolBehaviorBlocking
	if nonBlocking {
		toolBehavior = ToolBehaviorNonBlocking
	}

	genCfg := &wireGenerationConfig{
		ResponseModalities: []string{"AUDIO"},
		MediaResolution:    "MEDIA_RESOLUTION_HIGH",
	}
	if isExtendedThinking {
		genCfg.ThinkingConfig = &wireThinkingConfig{ThinkingLevel: "LOW"}
	}
	if voice := strings.TrimSpace(params.VoiceName); voice != "" {
		genCfg.SpeechConfig = &wireSpeechConfig{
			VoiceConfig: &wireVoiceConfig{
				PrebuiltVoiceConfig: &wirePrebuiltVoiceConfig{VoiceName: voice},
			},
		}
	}
	setup.GenerationConfig = genCfg
	setup.RealtimeInputConfig = &wireRealtimeInputConfig{
		AutomaticActivityDetection: &wireAutomaticActivityDetection{
			StartOfSpeechSensitivity: "START_SENSITIVITY_LOW",
			EndOfSpeechSensitivity:   "END_SENSITIVITY_HIGH",
			PrefixPaddingMs:          200,
			SilenceDurationMs:        500,
		},
	}

	if strings.Contains(strings.ToLower(wsURL), "v1alpha") {
		setup.Proactivity = &wireProactivityConfig{
			ProactiveAudio: true,
			ProactiveVideo: params.ProactiveVideo,
		}
	}

	setup.InputAudioTranscription = &wireEmptyObject{}
	setup.OutputAudioTranscription = &wireEmptyObject{}
	setup.ContextWindowCompression = &wireContextWindowCompression{
		TriggerTokens: "32000",
		SlidingWindow: &wireContextCompressionWindow{TargetTokens: "16000"},
	}
	setup.SessionResumption = &wireSessionResumptionConfig{Handle: resumptionHandle}
	setup.Tools = CUATools(toolBehavior)

	return wireClientMessage{Setup: setup}, nonBlocking
}

func buildInitialTurnMessage(jpeg []byte, text string) wireClientMessage {
	var parts []wirePart
	if len(jpeg) > 0 {
		parts = append(parts, wirePart{
			InlineData: &wireBlob{
				MimeType: "image/jpeg",
				Data:     base64.StdEncoding.EncodeToString(jpeg),
			},
		})
	}
	if text != "" || len(parts) == 0 {
		t := text
		parts = append(parts, wirePart{Text: &t})
	}
	return wireClientMessage{
		ClientContent: &wireClientContent{
			Turns: []wireContent{
				{
					Role:  "user",
					Parts: parts,
				},
			},
			TurnComplete: true,
		},
	}
}

func buildScreenUpdateTurnMessage(jpegs [][]byte, text string) wireClientMessage {
	parts := make([]wirePart, 0, len(jpegs)+1)
	for _, jpg := range jpegs {
		if len(jpg) == 0 {
			continue
		}
		parts = append(parts, wirePart{
			InlineData: &wireBlob{
				MimeType: "image/jpeg",
				Data:     base64.StdEncoding.EncodeToString(jpg),
			},
		})
	}
	if text != "" || len(parts) == 0 {
		t := text
		parts = append(parts, wirePart{Text: &t})
	}
	return wireClientMessage{
		ClientContent: &wireClientContent{
			Turns: []wireContent{
				{
					Role:  "user",
					Parts: parts,
				},
			},
			TurnComplete: true,
		},
	}
}

func collectResponseJPEGs(responses []core.LiveToolResponse) [][]byte {
	var out [][]byte
	for _, r := range responses {
		for _, jpg := range r.JPEGs {
			if len(jpg) > 0 {
				out = append(out, jpg)
			}
		}
	}
	return out
}

func extractInt64Field(m map[string]any, key string) (int64, bool) {
	v, ok := m[key]
	if !ok || v == nil {
		return 0, false
	}
	switch n := v.(type) {
	case int64:
		return n, true
	case int:
		return int64(n), true
	case uint64:
		return int64(n), true
	case float64:
		return int64(n), true
	}
	return 0, false
}

func formatScreenUpdateTrigger(responses []core.LiveToolResponse) string {
	var pinnedGoal string
	var recentContext string
	for _, r := range responses {
		if r.Response == nil {
			continue
		}
		if pinnedGoal == "" {
			if pg, ok := r.Response["pinned_goal"].(string); ok && strings.TrimSpace(pg) != "" {
				pinnedGoal = strings.TrimSpace(pg)
			}
		}
		if recentContext == "" {
			if rc, ok := r.Response["recent_context"].(string); ok && strings.TrimSpace(rc) != "" {
				recentContext = strings.TrimSpace(rc)
			}
		}
	}
	var prefixBuf strings.Builder
	if pinnedGoal != "" {
		prefixBuf.WriteString("Active goal: ")
		prefixBuf.WriteString(pinnedGoal)
		prefixBuf.WriteByte('\n')
	}
	if recentContext != "" {
		prefixBuf.WriteString("Recent context (continue from current screen, do not repeat completed steps): ")
		prefixBuf.WriteString(recentContext)
		prefixBuf.WriteByte('\n')
	}
	prefix := prefixBuf.String()
	for _, r := range responses {
		if r.Response == nil {
			continue
		}
		var hints []string
		if epoch, ok := extractInt64Field(r.Response, "frame_epoch"); ok && epoch > 0 {
			hints = append(hints, fmt.Sprintf("frame #%d", epoch))
		}
		if deltaMs, ok := extractInt64Field(r.Response, "delta_ms"); ok && deltaMs >= 0 {
			hints = append(hints, fmt.Sprintf("+%dms", deltaMs))
		}
		if hold, ok := r.Response["hold_done"].(bool); ok && hold {
			hints = append(hints, "done_held_verify_screen")
		}
		if fs, ok := r.Response["frame_status"].(string); ok && fs != "" {
			hints = append(hints, "frame_status="+fs)
		}
		if snapped, ok := r.Response["snapped_to"].(string); ok && snapped != "" {
			hints = append(hints, "snapped_to="+snapped)
		}
		if notClicked, ok := r.Response["not_clicked"].(bool); ok && notClicked {
			if under, ok2 := r.Response["under_cursor"].(string); ok2 && under != "" {
				hints = append(hints, fmt.Sprintf("not_clicked(under_cursor=%q)", under))
			} else {
				hints = append(hints, "not_clicked")
			}
		}
		if dead, ok := r.Response["dead_click"].(bool); ok && dead {
			hints = append(hints, "dead_click_refused")
		}
		if reason, ok := r.Response["aborted_reason"].(string); ok && reason != "" {
			hints = append(hints, "aborted="+reason)
		}
		if errMsg, ok := r.Response["error"].(string); ok && errMsg != "" {
			hints = append(hints, "error="+errMsg)
		}
		if len(hints) > 0 {
			return fmt.Sprintf("%sUpdated screen after %s (%s). Inspect this frame and decide the next action.", prefix, r.Name, strings.Join(hints, ", "))
		}
		return fmt.Sprintf("%sUpdated screen after %s. Inspect this frame and decide the next action.", prefix, r.Name)
	}
	return prefix + "Updated screen frame. Inspect and continue."
}

func buildToolResponseMessage(responses []core.LiveToolResponse, nonBlocking bool) wireClientMessage {
	hasFollowUpFrames := nonBlocking && len(collectResponseJPEGs(responses)) > 0
	out := make([]wireFunctionResponse, 0, len(responses))
	for _, r := range responses {
		respMap := make(map[string]any, len(r.Response)+1)
		for k, v := range r.Response {
			respMap[k] = v
		}
		if nonBlocking {
			if _, exists := respMap["scheduling"]; !exists {
				isSilent := hasFollowUpFrames ||
					r.Name == "done" ||
					r.Name == "ask_user" ||
					r.Response["skipped"] != nil
				if isSilent {
					respMap["scheduling"] = "SILENT"
				} else {
					respMap["scheduling"] = "INTERRUPT"
				}
			}
		}
		item := wireFunctionResponse{
			ID:       r.ID,
			Name:     r.Name,
			Response: respMap,
		}
		if !nonBlocking {
			for _, jpg := range r.JPEGs {
				if len(jpg) == 0 {
					continue
				}
				item.Parts = append(item.Parts, wireFunctionResponsePart{
					InlineData: &wireBlob{
						MimeType: "image/jpeg",
						Data:     base64.StdEncoding.EncodeToString(jpg),
					},
				})
			}
		}
		out = append(out, item)
	}
	return wireClientMessage{
		ToolResponse: &wireToolResponse{
			FunctionResponses: out,
		},
	}
}

func parseServerMessage(msg wireServerMessage) (ev core.LiveServerEvent, hasEvent bool, newHandle string, rpcErr error) {
	if msg.Error != nil && (msg.Error.Code != 0 || msg.Error.Message != "") {
		rpcErr = fmt.Errorf("live server error (%d %s): %s", msg.Error.Code, msg.Error.Status, msg.Error.Message)
		return ev, false, "", rpcErr
	}

	if msg.SessionResumptionUpdate != nil && msg.SessionResumptionUpdate.Resumable && msg.SessionResumptionUpdate.NewHandle != "" {
		newHandle = msg.SessionResumptionUpdate.NewHandle
	}

	if msg.SetupComplete != nil {
		ev.SetupComplete = true
		hasEvent = true
	}

	if msg.ToolCall != nil {
		for _, fc := range msg.ToolCall.FunctionCalls {
			args := fc.Args
			if args == nil {
				args = map[string]any{}
			}
			ev.ToolCalls = append(ev.ToolCalls, core.LiveToolCall{
				ID:   fc.ID,
				Name: fc.Name,
				Args: args,
			})
		}
		if len(ev.ToolCalls) > 0 {
			hasEvent = true
		}
	}

	if sc := msg.ServerContent; sc != nil {
		if sc.ModelTurn != nil {
			var textBuilder strings.Builder
			for _, part := range sc.ModelTurn.Parts {
				if part.InlineData != nil && part.InlineData.Data != "" {
					lowerMime := strings.ToLower(part.InlineData.MimeType)
					if lowerMime == "" || strings.HasPrefix(lowerMime, "audio/") {
						if pcm, err := decodeBase64(part.InlineData.Data); err == nil && len(pcm) > 0 {
							ev.AudioPCM24k = append(ev.AudioPCM24k, pcm...)
							hasEvent = true
						}
					}
				}
				if !part.Thought && part.Text != nil && *part.Text != "" {
					textBuilder.WriteString(*part.Text)
				}
			}
			if textBuilder.Len() > 0 {
				ev.TextDelta = textBuilder.String()
				hasEvent = true
			}
		}
		if sc.InputTranscription != nil && sc.InputTranscription.Text != "" {
			ev.InputTranscription = sc.InputTranscription.Text
			hasEvent = true
		}
		if sc.OutputTranscription != nil && sc.OutputTranscription.Text != "" {
			ev.OutputTranscription = sc.OutputTranscription.Text
			hasEvent = true
		}
		if sc.TurnComplete {
			ev.TurnComplete = true
			hasEvent = true
		}
		if sc.Interrupted {
			ev.Interrupted = true
			hasEvent = true
		}
	}

	if msg.GoAway != nil {
		ev.GoAwayTimeLeftMs = parseDurationMs(msg.GoAway.TimeLeft)
		hasEvent = true
	}

	if u := msg.UsageMetadata; u != nil {
		promptTokens := u.PromptTokenCount + u.ToolUsePromptTokenCount
		respTokens := u.ResponseTokenCount
		if respTokens == 0 && u.CandidatesTokenCount > 0 {
			respTokens = u.CandidatesTokenCount
		}
		respTokens += u.ThoughtsTokenCount
		if respTokens == 0 && u.TotalTokenCount > promptTokens {
			respTokens = u.TotalTokenCount - promptTokens
		}
		if promptTokens == 0 && u.TotalTokenCount > respTokens {
			promptTokens = u.TotalTokenCount - respTokens
		}
		if promptTokens > 0 || respTokens > 0 || u.CachedContentTokenCount > 0 {
			ev.PromptTokens = promptTokens
			ev.CachedTokens = u.CachedContentTokenCount
			ev.ResponseTokens = respTokens
			hasEvent = true
		}
	}

	return ev, hasEvent, newHandle, nil
}

func decodeBase64(s string) ([]byte, error) {
	if b, err := base64.StdEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	return base64.RawStdEncoding.DecodeString(s)
}

func parseDurationMs(raw json.RawMessage) int64 {
	if len(raw) == 0 {
		return 0
	}
	var str string
	if err := json.Unmarshal(raw, &str); err == nil {
		str = strings.TrimSpace(str)
		if str == "" {
			return 0
		}
		if d, err := time.ParseDuration(str); err == nil {
			return d.Milliseconds()
		}
		if secs, err := strconv.ParseFloat(strings.TrimSuffix(str, "s"), 64); err == nil {
			return int64(secs * 1000)
		}
		return 0
	}

	var obj struct {
		Seconds any   `json:"seconds"`
		Nanos   int64 `json:"nanos"`
	}
	if err := json.Unmarshal(raw, &obj); err == nil {
		var secs int64
		switch v := obj.Seconds.(type) {
		case float64:
			secs = int64(v)
		case string:
			secs, _ = strconv.ParseInt(v, 10, 64)
		}
		return secs*1000 + obj.Nanos/1_000_000
	}
	return 0
}
