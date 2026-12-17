package driver

import (
	"context"

	"hachimi/internal/core"
)

type WindowInfo struct {
	WindowID         uint32 `json:"window_id"`
	AppName          string `json:"app_name"`
	Title            string `json:"title"`
	PID              int32  `json:"pid,omitempty"`
	OnVirtualDisplay bool   `json:"on_virtual_display"`
	ThumbnailB64     string `json:"thumbnail_b64,omitempty"`
}

type HumanInputEvent struct {
	Kind       string  `json:"kind"`
	X          float64 `json:"x,omitempty"`
	Y          float64 `json:"y,omitempty"`
	X2         float64 `json:"x2,omitempty"`
	Y2         float64 `json:"y2,omitempty"`
	Button     string  `json:"button,omitempty"`
	ClickCount int     `json:"click_count,omitempty"`
	DY         float64 `json:"dy,omitempty"`
	DX         float64 `json:"dx,omitempty"`
	Key        string  `json:"key,omitempty"`
	Text       string  `json:"text,omitempty"`
}

type DisplayInfo struct {
	DisplayID            uint32 `json:"display_id"`
	Width                int    `json:"width"`
	Height               int    `json:"height"`
	Virtual              bool   `json:"virtual"`
	AXTrusted            bool   `json:"ax_trusted"`
	ScreenCaptureGranted bool   `json:"screen_capture_granted"`
}

type PermissionStatus struct {
	ScreenCaptureGranted bool `json:"screen_capture_granted"`
	AXTrusted            bool `json:"ax_trusted"`
}

type PortalCursorEvent struct {
	Active    bool    `json:"active"`
	X         float64 `json:"x"`
	Y         float64 `json:"y"`
	Pressed   bool    `json:"pressed"`
	InputKind string  `json:"input_kind,omitempty"`
}

type AgentCursorEvent struct {
	Kind string   `json:"kind"`
	X    float64  `json:"x"`
	Y    float64  `json:"y"`
	X2   *float64 `json:"x2,omitempty"`
	Y2   *float64 `json:"y2,omitempty"`
}

type DisplayDriver interface {
	core.ActionDriver
	InitDisplay(ctx context.Context, width, height int) (DisplayInfo, error)
	RequestPermission(ctx context.Context, kind string) (PermissionStatus, error)
	ListWindows(ctx context.Context) ([]WindowInfo, error)
	MoveWindow(ctx context.Context, windowID uint32, toVirtual bool) error
	LaunchApp(ctx context.Context, appName string) (string, error)
	InjectInput(ctx context.Context, ev HumanInputEvent) error
	OnPreviewFrame(fn func([]byte, uint64))
	OnWatchEvent(fn func(core.FrameBundle))
	OnHumanInterrupt(fn func(string))
	OnPortalCursor(fn func(PortalCursorEvent))
	OnAgentCursor(fn func(AgentCursorEvent))
	Close() error
}
