package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"math"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"

	"hachimi/internal/core"
	"hachimi/internal/driver"
	"hachimi/internal/live"
)

const (
	appVersion     = "1.0.0-dev"
	virtualWidth   = 1920
	virtualHeight  = 1080
	initTimeoutSec = 12
)

func main() {
	showVersion := flag.Bool("version", false, "print HachimiLive version and exit")
	runCheck := flag.Bool("check", false, "validate .env, Gemini Live models endpoint, and sidecar binary without opening GUI")
	traceDir := flag.String("trace", "", "optional directory path for session trace output")
	flag.Parse()

	if *showVersion {
		fmt.Printf("hachimi %s\n", appVersion)
		return
	}
	if *runCheck {
		os.Exit(runPreflightCheck())
	}

	liveCfg, cfgErr := core.LoadLiveConfig(resolveDotEnvPath())
	liveCfg.Model = core.DefaultLiveModel
	dialer := live.NewDialer(liveCfg)
	hub := NewPreviewHub()
	svc := NewHachimiService(liveCfg)

	if cfgErr != nil {
		log.Printf("live config warning: %v", cfgErr)
		svc.setConfigError(fmt.Errorf("live config: %w", cfgErr))
	} else if strings.TrimSpace(liveCfg.APIKey) == "" {
		log.Printf("live config warning: GEMINI_API_KEY is not configured")
		svc.setConfigError(errors.New("GEMINI_API_KEY is not configured"))
	}

	var (
		sidecarDrv driver.DisplayDriver
		orch       *core.Orchestrator
		traceRec   *sessionTraceRecorder
	)

	resolvedTraceDir, sessionsRoot := resolveTraceDir(*traceDir, os.Getenv("HACHIMI_TRACE_DIR"))
	if resolvedTraceDir != "" {
		traceRec = newSessionTraceRecorder(resolvedTraceDir, sessionsRoot)
		if traceRec != nil {
			svc.setTraceDir(resolvedTraceDir)
			log.Printf("session trace enabled: %s", resolvedTraceDir)
		}
	}

	if drv, err := driver.NewSidecarDriver(""); err != nil {
		log.Printf("sidecar start warning: %v", err)
		svc.setDisplayError(fmt.Errorf("sidecar: %w", err))
	} else {
		sidecarDrv = drv
		var actionDriver core.ActionDriver = drv
		if traceRec != nil {
			actionDriver = traceRec.WrapActionDriver(drv)
		}

		orch = core.NewOrchestrator(dialer, actionDriver, liveCfg, func(ev core.OrchestratorEvent) {
			svc.observeEvent(ev)
			if traceRec != nil {
				traceRec.RecordEvent(ev)
			}
			_ = UIEventBus.Broadcast(ev)
		})

		drv.OnPreviewFrame(hub.Publish)
		drv.OnWatchEvent(orch.HandleWatchEvent)
		drv.OnHumanInterrupt(orch.HandleHumanInterrupt)
		drv.OnAgentCursor(func(ev driver.AgentCursorEvent) {
			actionLine := formatAgentCursorActionLine(ev)
			if actionLine == "" {
				return
			}
			uiEv := core.OrchestratorEvent{
				Type:       "agent_cursor",
				ActionLine: actionLine,
				CursorX:    int(math.Round(ev.X)),
				CursorY:    int(math.Round(ev.Y)),
				HasCursor:  true,
			}
			if traceRec != nil {
				traceRec.RecordEvent(uiEv)
			}
			_ = UIEventBus.Broadcast(uiEv)
		})

		svc.setOrchestrator(orch)

		initCtx, cancelInit := context.WithTimeout(context.Background(), initTimeoutSec*time.Second)
		displayInfo, initErr := drv.InitDisplay(initCtx, virtualWidth, virtualHeight)
		cancelInit()

		svc.setDriver(drv, displayInfo, initErr == nil)
		if initErr != nil {
			log.Printf("display init warning: %v", initErr)
			svc.setDisplayError(fmt.Errorf("display init: %w", initErr))
		} else {
			svc.setDisplayError(nil)
			if strings.TrimSpace(liveCfg.APIKey) != "" {
				orch.WarmStart()
			}
		}
	}

	var (
		cleanupOnce  sync.Once
		stopLoopback func()
	)
	cleanup := func() {
		cleanupOnce.Do(func() {
			if orch != nil {
				orch.Close()
			}
			if traceRec != nil {
				traceRec.Close()
			}
			if sidecarDrv != nil {
				_ = sidecarDrv.Close()
			}
			hub.Close()
			if stopLoopback != nil {
				stopLoopback()
			}
		})
	}
	defer cleanup()

	mygo.App.SetName("HachimiLive")
	mygo.App.SetVersion(appVersion)
	mygo.Bind(svc)

	windowURL := "hachimi://app/"
	pageOpts := mygo.PageOptions{
		Autoplay:             mygo.AutoplayAllow,
		BackgroundThrottling: mygo.ThrottlingOff,
	}
	if runtime.GOOS == "darwin" {
		origin, stop, err := startLoopbackAppServer(newAppMux(hub))
		if err != nil {
			cleanup()
			log.Fatalf("start loopback app server: %v", err)
		}
		stopLoopback = stop
		windowURL = origin + "/"
		pageOpts.TrustedOrigins = []string{origin}
	} else {
		if err := mygo.Protocol.Handle("hachimi", newAppMux(hub)); err != nil {
			cleanup()
			log.Fatalf("register hachimi protocol: %v", err)
		}
	}

	mygo.App.OnBeforeQuit(func(e *mygo.QuitEvent) {
		cleanup()
	})

	mygo.App.WhenReady(func() {
		disp := svc.GetStatus().Display
		winW, winH, minW, minH, aspect := computeWindowDimensions(disp.Width, disp.Height)
		win := mygo.NewWindow(mygo.WindowOptions{
			Title:           "HachimiLive",
			Width:           winW,
			Height:          winH,
			MinWidth:        minW,
			MinHeight:       minH,
			UseContentSize:  true,
			BackgroundColor: "#0b0c0e",
			URL:             windowURL,
			Page:            pageOpts,
		})
		win.SetAspectRatio(aspect)

		lastAspect := aspect
		svc.setDisplayResizeHook(func(w, h int) {
			if w <= 0 || h <= 0 {
				return
			}
			nextAspect := float64(w) / float64(h)
			if math.Abs(nextAspect-lastAspect) < 0.005 {
				return
			}
			lastAspect = nextAspect
			curW, _ := win.ContentSize()
			if curW <= 0 {
				curW = winW
			}
			win.SetAspectRatio(nextAspect)
			win.SetContentSize(curW, int(math.Round(float64(curW)/nextAspect)))
		})
	})

	if err := mygo.App.Run(); err != nil {
		cleanup()
		log.Fatal(err)
	}
}

func runPreflightCheck() int {
	envPath := resolveDotEnvPath()
	ok := true

	cfg, err := core.LoadLiveConfig(envPath)
	cfg.Model = core.DefaultLiveModel
	if err != nil {
		fmt.Fprintf(os.Stderr, "live_config: FAIL (%v)\n", err)
		ok = false
	} else if strings.TrimSpace(cfg.APIKey) == "" {
		fmt.Fprintf(os.Stderr, "live_config: FAIL (missing GEMINI_API_KEY)\n")
		ok = false
	} else {
		fmt.Printf("live_config: OK (model=%s, mode=%s, ws=%s)\n", cfg.Model, cfg.Mode, cfg.WSURL)
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		models, listErr := core.ListLiveModels(ctx, cfg)
		cancel()
		if listErr != nil {
			fmt.Fprintf(os.Stderr, "models_endpoint: FAIL (%v)\n", listErr)
			ok = false
		} else {
			sample := ""
			if len(models) > 0 {
				sample = models[0].ID
			}
			fmt.Printf("models_endpoint: OK (count=%d, sample=%s)\n", len(models), sample)
		}
	}

	binPath, err := driver.ResolveSidecarBinary()
	if err != nil {
		fmt.Fprintf(os.Stderr, "sidecar_binary: FAIL (%v)\n", err)
		ok = false
	} else {
		fmt.Printf("sidecar_binary: OK (%s)\n", binPath)
	}

	if !ok {
		return 1
	}
	return 0
}

func computeWindowDimensions(displayW, displayH int) (width, height, minW, minH int, aspect float64) {
	if displayW <= 0 || displayH <= 0 {
		displayW = virtualWidth
		displayH = virtualHeight
	}
	aspect = float64(displayW) / float64(displayH)
	width = 1440
	height = int(math.Round(float64(width) / aspect))
	minW = 880
	minH = int(math.Round(float64(minW) / aspect))
	return width, height, minW, minH, aspect
}

func startLoopbackAppServer(handler http.Handler) (string, func(), error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", nil, err
	}
	origin := "http://" + ln.Addr().String()
	srv := &http.Server{Handler: handler}
	go func() {
		if serveErr := srv.Serve(ln); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			log.Printf("loopback app server error: %v", serveErr)
		}
	}()

	var stopOnce sync.Once
	shutdown := func() {
		stopOnce.Do(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			if err := srv.Shutdown(ctx); err != nil {
				_ = srv.Close()
			}
		})
	}
	return origin, shutdown, nil
}

func resolveDotEnvPath() string {
	exe, _ := os.Executable()
	return resolveDotEnvPathFrom(os.Getenv("HACHIMI_ENV_FILE"), ".", exe)
}

func formatAgentCursorActionLine(ev driver.AgentCursorEvent) string {
	x := int(math.Round(ev.X))
	y := int(math.Round(ev.Y))
	switch strings.ToLower(strings.TrimSpace(ev.Kind)) {
	case "click":
		return fmt.Sprintf("click %d %d", x, y)
	case "hover":
		return fmt.Sprintf("hover %d %d", x, y)
	case "scroll":
		return fmt.Sprintf("scroll %d %d", x, y)
	case "drag":
		if ev.X2 == nil || ev.Y2 == nil {
			return ""
		}
		x2 := int(math.Round(*ev.X2))
		y2 := int(math.Round(*ev.Y2))
		return fmt.Sprintf("drag %d %d %d %d", x, y, x2, y2)
	default:
		return ""
	}
}

func resolveDotEnvPathFrom(explicitEnv, workDir, exePath string) string {
	if explicit := strings.TrimSpace(explicitEnv); explicit != "" {
		return explicit
	}
	cwdEnv := filepath.Join(workDir, ".env")
	if _, err := os.Stat(cwdEnv); err == nil {
		return cwdEnv
	}
	if strings.TrimSpace(exePath) != "" {
		exeDir := filepath.Dir(exePath)
		candidates := []string{
			filepath.Join(exeDir, "..", ".env"),
			filepath.Join(exeDir, ".env"),
			filepath.Join(exeDir, "..", "Resources", ".env"),
			filepath.Join(exeDir, "..", "..", "..", "..", ".env"),
		}
		for _, candidate := range candidates {
			if _, statErr := os.Stat(candidate); statErr == nil {
				return candidate
			}
		}
	}
	return ".env"
}
