package core

import "context"

type FrameStatus string

const (
	FrameStatic          FrameStatus = "STATIC"
	FrameDynamic         FrameStatus = "DYNAMIC"
	FrameTransient       FrameStatus = "TRANSIENT"
	FrameNoChange        FrameStatus = "NO_CHANGE"
	FrameZoomCrop        FrameStatus = "ZOOM_CROP"
	FrameHumanIntervened FrameStatus = "HUMAN_INTERVENED"
)

type FrameBundle struct {
	Seq          uint64      `json:"seq"`
	Width        int         `json:"width"`
	Height       int         `json:"height"`
	Status       FrameStatus `json:"status"`
	DiffRatio    float64     `json:"diff_ratio"`
	TimestampsMs []int64     `json:"timestamps_ms,omitempty"`
	ZoomBox      *NormBox    `json:"zoom_box,omitempty"`
	PNGs         [][]byte    `json:"-"`
}

type ExecuteChunkRequest struct {
	ChunkID            uint64   `json:"chunk_id"`
	Actions            []Action `json:"actions"`
	AbortDiffThreshold float64  `json:"abort_diff_threshold,omitempty"`
	HumanIdleMs        int      `json:"human_idle_ms,omitempty"`
	Approved           bool     `json:"approved,omitempty"`
	SkipSettle         bool     `json:"skip_settle,omitempty"`
}

type HighRiskIntercept struct {
	Index int    `json:"index"`
	Title string `json:"title"`
	Role  string `json:"role"`
}

type ChunkResult struct {
	ChunkID           uint64             `json:"chunk_id"`
	ExecutedCount     int                `json:"executed_count"`
	AbortedReason     string             `json:"aborted_reason,omitempty"`
	LayerUsed         string             `json:"layer_used,omitempty"`
	HighRiskIntercept *HighRiskIntercept `json:"high_risk_intercept,omitempty"`
	Frame             FrameBundle        `json:"frame"`
}

type ElementInfo struct {
	Found            bool   `json:"found"`
	Role             string `json:"role,omitempty"`
	Title            string `json:"title,omitempty"`
	Description      string `json:"description,omitempty"`
	PID              int32  `json:"pid,omitempty"`
	SupportsPress    bool   `json:"supports_press,omitempty"`
	SupportsSetValue bool   `json:"supports_set_value,omitempty"`
}

type ActionDriver interface {
	Capture(ctx context.Context, mode string, zoomBox *NormBox) (FrameBundle, error)
	ExecuteChunk(ctx context.Context, req ExecuteChunkRequest) (ChunkResult, error)
	CancelChunk(ctx context.Context, chunkID uint64) error
	GetElementAt(ctx context.Context, x, y int) (ElementInfo, error)
}

type AXItem struct {
	Key  string `json:"key"`
	Line string `json:"line"`
}

type AXSnapshot struct {
	Items     []AXItem `json:"items"`
	MoreBelow bool     `json:"more_below,omitempty"`
	MoreRight bool     `json:"more_right,omitempty"`
}

type AXSnapshotProvider interface {
	CaptureAXSnapshot(ctx context.Context) (AXSnapshot, error)
}

type WindowSummary struct {
	WindowID         uint32 `json:"window_id"`
	AppName          string `json:"app_name"`
	Title            string `json:"title"`
	OnVirtualDisplay bool   `json:"on_virtual_display"`
}

type WindowController interface {
	ListWindowSummaries(ctx context.Context) ([]WindowSummary, error)
	MoveWindowToVirtual(ctx context.Context, windowID uint32) error
	LaunchApp(ctx context.Context, appName string) (string, error)
}

type ControlState string

const (
	StateIdle             ControlState = "idle"
	StateConnecting       ControlState = "connecting"
	StateWatching         ControlState = "watching"
	StateThinking         ControlState = "thinking"
	StateActing           ControlState = "acting"
	StateAwaitingApproval ControlState = "awaiting_approval"
	StatePaused           ControlState = "paused"
	StateHumanActive      ControlState = "human_active"
)

type LiveMode string

const (
	LiveModeSilent LiveMode = "silent"
	LiveModeVoice  LiveMode = "voice"
)

type ModelOption struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

type OrchestratorEvent struct {
	Type           string       `json:"type"`
	State          ControlState `json:"state,omitempty"`
	Model          string       `json:"model,omitempty"`
	LiveConnected  bool         `json:"live_connected"`
	LiveMode       LiveMode     `json:"live_mode,omitempty"`
	FrameEpoch     uint64       `json:"frame_epoch,omitempty"`
	Turn           int          `json:"turn,omitempty"`
	ActionLine     string       `json:"action_line,omitempty"`
	Note           string       `json:"note,omitempty"`
	FrameStatus    FrameStatus  `json:"frame_status,omitempty"`
	CursorX        int          `json:"cursor_x,omitempty"`
	CursorY        int          `json:"cursor_y,omitempty"`
	HasCursor      bool         `json:"has_cursor,omitempty"`
	HighRiskAction string       `json:"high_risk_action,omitempty"`
	HighRiskReason string       `json:"high_risk_reason,omitempty"`
	Message        string       `json:"message,omitempty"`
	TranscriptRole string       `json:"transcript_role,omitempty"`
	AudioPCM24kB64 string       `json:"audio_pcm24k_b64,omitempty"`
	LatencyMs      int64        `json:"latency_ms,omitempty"`
	PromptTokens   int          `json:"prompt_tokens,omitempty"`
	CachedTokens   int          `json:"cached_tokens,omitempty"`
	ResponseTokens int          `json:"response_tokens,omitempty"`
	VideoFrames    int          `json:"video_frames,omitempty"`
	AudioBytesOut  int          `json:"audio_bytes_out,omitempty"`
	HasActiveTask  bool         `json:"has_active_task"`
	ActiveTask     string       `json:"active_task,omitempty"`
	PortalActive   bool         `json:"portal_active,omitempty"`
	PortalPressed  bool         `json:"portal_pressed,omitempty"`
}

type LiveToolCall struct {
	ID   string
	Name string
	Args map[string]any
}

type LiveToolResponse struct {
	ID       string
	Name     string
	Response map[string]any
	JPEGs    [][]byte
}

type LiveServerEvent struct {
	SetupComplete       bool
	ToolCalls           []LiveToolCall
	AudioPCM24k         []byte
	InputTranscription  string
	OutputTranscription string
	TextDelta           string
	TurnComplete        bool
	Interrupted         bool
	GoAwayTimeLeftMs    int64
	PromptTokens        int
	CachedTokens        int
	ResponseTokens      int
	Err                 error
}

type LiveConnectParams struct {
	Model          string
	Mode           LiveMode
	VoiceName      string
	SystemPrompt   string
	ProactiveVideo bool
}

type LiveSession interface {
	SendInitialTurn(ctx context.Context, jpeg []byte, text string) error
	SendRealtimeVideo(ctx context.Context, jpeg []byte) error
	SendRealtimeAudio(ctx context.Context, pcm16k []byte) error
	SendAudioStreamEnd(ctx context.Context) error
	SendRealtimeText(ctx context.Context, text string) error
	SendToolResponses(ctx context.Context, responses []LiveToolResponse) error
	Events() <-chan LiveServerEvent
	Close() error
}

type LiveDialer interface {
	Connect(ctx context.Context, params LiveConnectParams) (LiveSession, error)
}
