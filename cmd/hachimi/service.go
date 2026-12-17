package main

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"

	"hachimi/internal/core"
	"hachimi/internal/driver"
)

var UIEventBus = mygo.NewEvent[core.OrchestratorEvent]("hachimi:event")

type DisplaySnapshot struct {
	DisplayID            uint32 `json:"display_id"`
	Width                int    `json:"width"`
	Height               int    `json:"height"`
	Virtual              bool   `json:"virtual"`
	AXTrusted            bool   `json:"ax_trusted"`
	ScreenCaptureGranted bool   `json:"screen_capture_granted"`
}

type PermissionSnapshot struct {
	ScreenCaptureGranted bool `json:"screen_capture_granted"`
	AXTrusted            bool `json:"ax_trusted"`
}

type VddSnapshot struct {
	Supported  bool   `json:"supported"`
	Installed  bool   `json:"installed"`
	Active     bool   `json:"active"`
	Installing bool   `json:"installing"`
	LastError  string `json:"last_error,omitempty"`
}

type StatusSnapshot struct {
	State                string             `json:"state"`
	Platform             string             `json:"platform"`
	HumanControl         bool               `json:"human_control"`
	DriverReady          bool               `json:"driver_ready"`
	Display              DisplaySnapshot    `json:"display"`
	Permissions          PermissionSnapshot `json:"permissions"`
	AXTrusted            bool               `json:"ax_trusted"`
	ScreenCaptureGranted bool               `json:"screen_capture_granted"`
	Model                string             `json:"model"`
	LiveConnected        bool               `json:"live_connected"`
	LiveMode             core.LiveMode      `json:"live_mode"`
	FrameEpoch           uint64             `json:"frame_epoch"`
	HasActiveTask        bool               `json:"has_active_task"`
	ActiveTask           string             `json:"active_task,omitempty"`
	TraceDir             string             `json:"trace_dir,omitempty"`
	VDD                  VddSnapshot        `json:"vdd"`
	Error                string             `json:"error,omitempty"`
}

type HachimiService struct {
	mu              sync.RWMutex
	driver          driver.DisplayDriver
	orch            *core.Orchestrator
	display         DisplaySnapshot
	liveMode        core.LiveMode
	frameEpoch      uint64
	hasAPIKey       bool
	driverReady     bool
	displayReady    bool
	humanControl    bool
	vddInstalled    bool
	vddInstalling   bool
	vddLastErr      string
	configErr       string
	displayErr      string
	traceDir        string
	openSettingsFn  func(string) error
	installVDDFn    func(context.Context) error
	displayResizeFn func(int, int)
	vddPollInterval time.Duration
}

func NewHachimiService(cfg core.LiveConfig) *HachimiService {
	mode := cfg.Mode
	if mode != core.LiveModeVoice && mode != core.LiveModeSilent {
		mode = core.LiveModeSilent
	}
	return &HachimiService{
		liveMode:        mode,
		hasAPIKey:       strings.TrimSpace(cfg.APIKey) != "",
		vddInstalled:    detectCachedVDDDriver(),
		vddPollInterval: 500 * time.Millisecond,
	}
}

func detectCachedVDDDriver() bool {
	if runtime.GOOS != "windows" {
		return false
	}
	cacheRoot, err := os.UserCacheDir()
	if err != nil || strings.TrimSpace(cacheRoot) == "" {
		return false
	}
	infPath := filepath.Join(cacheRoot, "HachimiLive", "vdd", "driver", "MttVDD.inf")
	info, err := os.Stat(infPath)
	return err == nil && !info.IsDir()
}

func (s *HachimiService) setDriver(drv driver.DisplayDriver, info driver.DisplayInfo, initialized bool) {
	s.mu.Lock()
	s.driver = drv
	s.display = DisplaySnapshot{
		DisplayID:            info.DisplayID,
		Width:                info.Width,
		Height:               info.Height,
		Virtual:              info.Virtual,
		AXTrusted:            info.AXTrusted,
		ScreenCaptureGranted: info.ScreenCaptureGranted,
	}
	s.driverReady = drv != nil
	if initialized {
		s.displayReady = true
	}
	if info.Virtual {
		s.vddInstalled = true
		s.vddLastErr = ""
	}
	resizeFn := s.displayResizeFn
	s.mu.Unlock()

	if resizeFn != nil && info.Width > 0 && info.Height > 0 {
		resizeFn(info.Width, info.Height)
	}
}

func (s *HachimiService) setDisplayResizeHook(fn func(int, int)) {
	s.mu.Lock()
	s.displayResizeFn = fn
	s.mu.Unlock()
}

func (s *HachimiService) setOrchestrator(orch *core.Orchestrator) {
	s.mu.Lock()
	s.orch = orch
	modeToApply := s.liveMode
	s.mu.Unlock()

	if orch != nil {
		orch.SetModel(core.DefaultLiveModel)
		if modeToApply == core.LiveModeVoice || modeToApply == core.LiveModeSilent {
			orch.SetLiveMode(modeToApply)
		}
	}
}

func (s *HachimiService) orchestrator() *core.Orchestrator {
	s.mu.RLock()
	orch := s.orch
	s.mu.RUnlock()
	return orch
}

func (s *HachimiService) observeEvent(ev core.OrchestratorEvent) {
	s.mu.Lock()
	if ev.FrameEpoch > 0 {
		s.frameEpoch = ev.FrameEpoch
	}
	if ev.LiveMode == core.LiveModeSilent || ev.LiveMode == core.LiveModeVoice {
		s.liveMode = ev.LiveMode
	}
	if ev.State != "" {
		s.humanControl = ev.State == core.StateHumanActive
	}
	s.mu.Unlock()
}

func (s *HachimiService) setConfigError(err error) {
	s.mu.Lock()
	if err == nil {
		s.configErr = ""
	} else {
		s.configErr = err.Error()
	}
	s.mu.Unlock()
}

func (s *HachimiService) setDisplayError(err error) {
	s.mu.Lock()
	if err == nil {
		s.displayErr = ""
	} else {
		s.displayErr = err.Error()
	}
	s.mu.Unlock()
}

func (s *HachimiService) setTraceDir(dir string) {
	s.mu.Lock()
	s.traceDir = strings.TrimSpace(dir)
	s.mu.Unlock()
}

func (s *HachimiService) maybeWarmStart() {
	s.mu.RLock()
	orch := s.orch
	ready := s.displayReady && s.hasAPIKey
	s.mu.RUnlock()

	if ready && orch != nil {
		orch.WarmStart()
	}
}

func (s *HachimiService) GetStatus() StatusSnapshot {
	s.mu.RLock()
	orch := s.orch
	display := s.display
	liveMode := s.liveMode
	frameEpoch := s.frameEpoch
	driverReady := s.driverReady
	humanControl := s.humanControl
	vddInstalled := s.vddInstalled
	vddInstalling := s.vddInstalling
	vddLastErr := s.vddLastErr
	configErr := s.configErr
	displayErr := s.displayErr
	traceDir := s.traceDir
	s.mu.RUnlock()

	if liveMode != core.LiveModeVoice && liveMode != core.LiveModeSilent {
		liveMode = core.LiveModeSilent
	}

	state := string(core.StateIdle)
	orchHuman := false
	hasActiveTask := false
	activeTask := ""
	liveConnected := false

	if orch != nil {
		if st := orch.State(); st != "" {
			state = string(st)
			orchHuman = st == core.StateHumanActive
		}
		hasActiveTask = orch.HasActiveTask()
		activeTask = orch.ActiveTaskSummary()
		liveConnected = orch.LiveConnected()
		if lm := orch.LiveMode(); lm == core.LiveModeVoice || lm == core.LiveModeSilent {
			liveMode = lm
		}
	}

	human := humanControl
	if orch != nil {
		human = orchHuman
	} else if human {
		state = string(core.StateHumanActive)
	}

	var combinedErr string
	switch {
	case configErr != "" && displayErr != "":
		combinedErr = configErr + "; " + displayErr
	case configErr != "":
		combinedErr = configErr
	case displayErr != "":
		combinedErr = displayErr
	}

	vddSupported := runtime.GOOS == "windows"
	vddSnap := VddSnapshot{
		Supported:  vddSupported,
		Installed:  vddSupported && (vddInstalled || display.Virtual),
		Active:     display.Virtual,
		Installing: vddInstalling,
		LastError:  vddLastErr,
	}

	return StatusSnapshot{
		State:                state,
		Platform:             runtime.GOOS,
		HumanControl:         human,
		DriverReady:          driverReady,
		Display:              display,
		Permissions:          PermissionSnapshot{ScreenCaptureGranted: display.ScreenCaptureGranted, AXTrusted: display.AXTrusted},
		AXTrusted:            display.AXTrusted,
		ScreenCaptureGranted: display.ScreenCaptureGranted,
		Model:                core.DefaultLiveModel,
		LiveConnected:        liveConnected,
		LiveMode:             liveMode,
		FrameEpoch:           frameEpoch,
		HasActiveTask:        hasActiveTask,
		ActiveTask:           activeTask,
		TraceDir:             traceDir,
		VDD:                  vddSnap,
		Error:                combinedErr,
	}
}

func (s *HachimiService) OpenPermissionSettings(kind string) (StatusSnapshot, error) {
	normalized, deepLink, err := permissionSettingsDeepLink(kind)
	if err != nil {
		return s.GetStatus(), err
	}

	s.mu.RLock()
	drv := s.driver
	openFn := s.openSettingsFn
	s.mu.RUnlock()

	if drv == nil {
		return s.GetStatus(), errors.New("display driver not initialized")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	perm, err := drv.RequestPermission(ctx, normalized)
	if err != nil {
		return s.GetStatus(), err
	}

	s.mu.Lock()
	s.display.ScreenCaptureGranted = perm.ScreenCaptureGranted
	s.display.AXTrusted = perm.AXTrusted
	s.mu.Unlock()

	if openFn == nil {
		openFn = openSystemSettingsDeepLink
	}
	if err := openFn(deepLink); err != nil {
		return s.GetStatus(), err
	}

	return s.GetStatus(), nil
}

func (s *HachimiService) RetryDisplayInit() (StatusSnapshot, error) {
	s.mu.RLock()
	drv := s.driver
	s.mu.RUnlock()

	if drv == nil {
		return s.GetStatus(), errors.New("display driver not initialized")
	}

	ctx, cancel := context.WithTimeout(context.Background(), initTimeoutSec*time.Second)
	defer cancel()

	info, err := drv.InitDisplay(ctx, virtualWidth, virtualHeight)
	if err != nil {
		return s.GetStatus(), err
	}

	s.setDriver(drv, info, true)
	if info.ScreenCaptureGranted {
		s.setDisplayError(nil)
	}
	s.maybeWarmStart()

	return s.GetStatus(), nil
}

func (s *HachimiService) InstallVirtualDisplay() (StatusSnapshot, error) {
	s.mu.Lock()
	if s.vddInstalling {
		s.mu.Unlock()
		return s.GetStatus(), errors.New("virtual display installation already in progress")
	}
	s.vddInstalling = true
	s.vddLastErr = ""
	drv := s.driver
	installFn := s.installVDDFn
	pollInterval := s.vddPollInterval
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		s.vddInstalling = false
		s.mu.Unlock()
	}()

	if installFn == nil {
		installFn = installVirtualDisplayDriver
	}
	if pollInterval <= 0 {
		pollInterval = 500 * time.Millisecond
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	if err := installFn(ctx); err != nil {
		s.mu.Lock()
		s.vddLastErr = err.Error()
		s.mu.Unlock()
		return s.GetStatus(), err
	}

	s.mu.Lock()
	s.vddInstalled = true
	s.mu.Unlock()

	if drv == nil {
		return s.GetStatus(), nil
	}

	var lastInfo driver.DisplayInfo
	var lastErr error
	for attempt := 0; attempt < 8; attempt++ {
		initCtx, initCancel := context.WithTimeout(context.Background(), initTimeoutSec*time.Second)
		info, err := drv.InitDisplay(initCtx, virtualWidth, virtualHeight)
		initCancel()
		if err == nil {
			lastInfo = info
			lastErr = nil
			s.setDriver(drv, info, true)
			if info.Virtual {
				s.setDisplayError(nil)
				s.maybeWarmStart()
				return s.GetStatus(), nil
			}
		} else {
			lastErr = err
		}
		time.Sleep(pollInterval)
	}

	if lastErr != nil {
		s.mu.Lock()
		s.vddLastErr = lastErr.Error()
		s.mu.Unlock()
		return s.GetStatus(), lastErr
	}
	s.setDriver(drv, lastInfo, true)
	s.maybeWarmStart()
	return s.GetStatus(), nil
}

func (s *HachimiService) SubmitOrSteer(text string) error {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return errors.New("instruction cannot be empty")
	}
	s.mu.Lock()
	orch := s.orch
	if orch == nil {
		s.mu.Unlock()
		return errors.New("orchestrator not initialized")
	}
	s.humanControl = false
	s.mu.Unlock()
	_, err := orch.SubmitOrSteer(trimmed)
	return err
}

func (s *HachimiService) StartVoiceStream() error {
	orch := s.orchestrator()
	if orch == nil {
		return errors.New("orchestrator not initialized")
	}
	return orch.StartVoiceStream()
}

func (s *HachimiService) PushAudioChunk(pcm16kBase64 string) error {
	trimmed := strings.TrimSpace(pcm16kBase64)
	if trimmed == "" {
		return nil
	}
	pcm, err := decodeBase64PCM(trimmed)
	if err != nil {
		return fmt.Errorf("decode audio chunk: %w", err)
	}
	if len(pcm) == 0 {
		return nil
	}
	orch := s.orchestrator()
	if orch == nil {
		return errors.New("orchestrator not initialized")
	}
	return orch.PushAudioChunk(pcm)
}

func (s *HachimiService) EndAudioTurn() error {
	orch := s.orchestrator()
	if orch == nil {
		return errors.New("orchestrator not initialized")
	}
	return orch.EndAudioTurn()
}

func (s *HachimiService) SetLiveMode(mode string) (StatusSnapshot, error) {
	var parsed core.LiveMode
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case string(core.LiveModeSilent):
		parsed = core.LiveModeSilent
	case string(core.LiveModeVoice):
		parsed = core.LiveModeVoice
	default:
		return s.GetStatus(), fmt.Errorf("unsupported live mode %q", mode)
	}

	s.mu.Lock()
	s.liveMode = parsed
	orch := s.orch
	s.mu.Unlock()

	if orch != nil {
		orch.SetLiveMode(parsed)
	}
	return s.GetStatus(), nil
}

func (s *HachimiService) StopTask() (StatusSnapshot, error) {
	s.mu.Lock()
	orch := s.orch
	s.humanControl = false
	s.mu.Unlock()
	if orch != nil {
		orch.StopTask()
	}
	return s.GetStatus(), nil
}

func (s *HachimiService) ClearSession() (StatusSnapshot, error) {
	s.mu.Lock()
	orch := s.orch
	if orch != nil && orch.HasActiveTask() {
		s.mu.Unlock()
		return s.GetStatus(), nil
	}
	s.humanControl = false
	s.mu.Unlock()
	if orch != nil {
		orch.ClearSession()
	}
	return s.GetStatus(), nil
}

func (s *HachimiService) ToggleHumanControl() (StatusSnapshot, error) {
	s.mu.Lock()
	orch := s.orch
	currentlyHuman := s.humanControl || (orch != nil && orch.State() == core.StateHumanActive)
	s.humanControl = !currentlyHuman
	s.mu.Unlock()

	if orch != nil {
		if currentlyHuman {
			orch.ResumeFromHuman()
		} else {
			orch.TakeHumanControl()
		}
	}
	return s.GetStatus(), nil
}

func (s *HachimiService) ApproveHighRisk() error {
	orch := s.orchestrator()
	if orch == nil {
		return errors.New("orchestrator not initialized")
	}
	orch.ApproveHighRisk()
	return nil
}

func (s *HachimiService) RejectHighRisk() error {
	orch := s.orchestrator()
	if orch == nil {
		return errors.New("orchestrator not initialized")
	}
	orch.RejectHighRisk()
	return nil
}

func (s *HachimiService) InjectInput(ev driver.HumanInputEvent) error {
	if ev.Kind == "enter_portal" || ev.Kind == "exit_portal" {
		return nil
	}
	s.mu.RLock()
	human := s.humanControl
	orch := s.orch
	drv := s.driver
	s.mu.RUnlock()

	if drv == nil {
		return errors.New("display driver not initialized")
	}
	isHuman := human || (orch != nil && orch.State() == core.StateHumanActive)
	if !isHuman {
		return nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	if err := drv.InjectInput(ctx, ev); err != nil {
		return err
	}
	if orch != nil && ev.Kind != "mouse_move" {
		orch.RecordHumanInput()
	}
	return nil
}

func decodeBase64PCM(raw string) ([]byte, error) {
	if pcm, err := base64.StdEncoding.DecodeString(raw); err == nil {
		return pcm, nil
	}
	return base64.RawStdEncoding.DecodeString(raw)
}

func permissionSettingsDeepLink(kind string) (string, string, error) {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "screen":
		return "screen", "x-apple.systempreferences:com.apple.preference.security?Privacy_ScreenCapture", nil
	case "accessibility":
		return "accessibility", "x-apple.systempreferences:com.apple.preference.security?Privacy_Accessibility", nil
	default:
		return "", "", fmt.Errorf("unsupported permission kind %q", kind)
	}
}

func openSystemSettingsDeepLink(deepLink string) error {
	if runtime.GOOS != "darwin" {
		return nil
	}
	cmd := exec.Command("open", deepLink)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("open system settings: %w", err)
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
