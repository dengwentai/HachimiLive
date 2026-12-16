package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"math"
	"os"
	"path/filepath"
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
	virtualWidth   = 1280
	virtualHeight  = 800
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

	modelsCtx, cancelModels := context.WithTimeout(context.Background(), 10*time.Second)
	go func(cfg core.LiveConfig) {
		defer cancelModels()
		models, err := core.ListLiveModels(modelsCtx, cfg)
		if err != nil {
			if modelsCtx.Err() == nil {
				log.Printf("list live models warning: %v", err)
			}
			models = core.DefaultLiveModelOptions()
		}
		if len(models) == 0 {
			models = core.DefaultLiveModelOptions()
		}
		svc.setAvailableModels(models)
		_ = UIEventBus.Broadcast(core.OrchestratorEvent{Type: "models_updated"})
	}(liveCfg)

	var (
		sidecarDrv driver.DisplayDriver
		orch       *core.Orchestrator
		traceRec   *sessionTraceRecorder
	)

	resolvedTraceDir, sessionsRoot := resolveTraceDir(*traceDir, os.Getenv("HACHIMI_TRACE_DIR"))
	if resolvedTraceDir != "" {
		traceRec = newSessionTraceRecorder(resolvedTraceDir, sessionsRoot)
		if traceRec != nil {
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
		drv.OnPortalCursor(func(ev driver.PortalCursorEvent) {
			if ev.InputKind != "" {
				orch.RecordHumanInput()
			}
			_ = UIEventBus.Broadcast(core.OrchestratorEvent{
				Type:          "portal_cursor",
				HasCursor:     ev.Active,
				CursorX:       int(math.Round(ev.X)),
				CursorY:       int(math.Round(ev.Y)),
				PortalActive:  ev.Active,
				PortalPressed: ev.Pressed,
			})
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

	var cleanupOnce sync.Once
	cleanup := func() {
		cleanupOnce.Do(func() {
			cancelModels()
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
		})
	}
	defer cleanup()

	mygo.App.SetName("HachimiLive")
	mygo.App.SetVersion(appVersion)
	mygo.Bind(svc)

	if err := mygo.Protocol.Handle("hachimi", newAppMux(hub)); err != nil {
		log.Fatalf("register hachimi protocol: %v", err)
	}

	mygo.App.OnBeforeQuit(func(e *mygo.QuitEvent) {
		cleanup()
	})

	mygo.App.WhenReady(func() {
		mygo.NewWindow(mygo.WindowOptions{
			Title:           "HachimiLive",
			Width:           1380,
			Height:          860,
			MinWidth:        960,
			MinHeight:       640,
			BackgroundColor: "#f7f7f8",
			URL:             "hachimi://app/",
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

func resolveDotEnvPath() string {
	if explicit := strings.TrimSpace(os.Getenv("HACHIMI_ENV_FILE")); explicit != "" {
		return explicit
	}
	if _, err := os.Stat(".env"); err == nil {
		return ".env"
	}
	if exe, err := os.Executable(); err == nil {
		exeDir := filepath.Dir(exe)
		candidates := []string{
			filepath.Join(exeDir, "..", ".env"),
			filepath.Join(exeDir, ".env"),
		}
		for _, candidate := range candidates {
			if _, statErr := os.Stat(candidate); statErr == nil {
				return candidate
			}
		}
	}
	return ".env"
}
