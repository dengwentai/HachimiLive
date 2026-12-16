package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"hachimi/internal/core"
	"hachimi/internal/live"
)

type voiceE2EDriver struct {
	mu      sync.Mutex
	jpegImg []byte
	clicks  [][2]int
}

func newVoiceE2EDriver(t *testing.T) *voiceE2EDriver {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 1280, 800))
	bg := color.RGBA{R: 245, G: 247, B: 250, A: 255}
	btn := color.RGBA{R: 37, G: 99, B: 235, A: 255}
	for y := 0; y < 800; y++ {
		for x := 0; x < 1280; x++ {
			if x >= 520 && x <= 760 && y >= 360 && y <= 440 {
				img.SetRGBA(x, y, btn)
			} else {
				img.SetRGBA(x, y, bg)
			}
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 75}); err != nil {
		t.Fatalf("encode voice e2e jpeg: %v", err)
	}
	return &voiceE2EDriver{jpegImg: buf.Bytes()}
}

func (d *voiceE2EDriver) Capture(_ context.Context, _ string, _ *core.NormBox) (core.FrameBundle, error) {
	return core.FrameBundle{
		Seq:    1,
		Width:  1280,
		Height: 800,
		Status: core.FrameStatic,
		PNGs:   [][]byte{d.jpegImg},
	}, nil
}

func (d *voiceE2EDriver) ExecuteChunk(_ context.Context, req core.ExecuteChunkRequest) (core.ChunkResult, error) {
	d.mu.Lock()
	for _, a := range req.Actions {
		if a.A == "click" {
			d.clicks = append(d.clicks, [2]int{a.X, a.Y})
		}
	}
	d.mu.Unlock()
	return core.ChunkResult{
		ChunkID:       req.ChunkID,
		ExecutedCount: len(req.Actions),
		Frame: core.FrameBundle{
			Seq:    2,
			Width:  1280,
			Height: 800,
			Status: core.FrameStatic,
			PNGs:   [][]byte{d.jpegImg},
		},
	}, nil
}

func (d *voiceE2EDriver) CancelChunk(_ context.Context, _ uint64) error { return nil }

func (d *voiceE2EDriver) GetElementAt(_ context.Context, _, _ int) (core.ElementInfo, error) {
	return core.ElementInfo{}, nil
}

func (d *voiceE2EDriver) CaptureAXSnapshot(_ context.Context) (core.AXSnapshot, error) {
	return core.AXSnapshot{
		Items: []core.AXItem{{Key: "start", Line: `button "Start Audit" (640,400)`}},
	}, nil
}

func TestLiveVoiceBidirectionalE2E(t *testing.T) {
	if os.Getenv("HACHIMI_LIVE_E2E") != "1" {
		t.Skip("set HACHIMI_LIVE_E2E=1 to run live Gemini 4 Live voice E2E")
	}
	pcmPath := strings.TrimSpace(os.Getenv("HACHIMI_TEST_PCM16K"))
	if pcmPath == "" {
		t.Fatal("HACHIMI_TEST_PCM16K must point to a 16kHz 16-bit mono PCM file")
	}
	pcm, err := os.ReadFile(pcmPath)
	if err != nil {
		t.Fatalf("read PCM file: %v", err)
	}

	envPath := resolveDotEnvPath()
	if _, statErr := os.Stat(envPath); statErr != nil {
		candidate := filepath.Join("..", "..", ".env")
		if _, cErr := os.Stat(candidate); cErr == nil {
			envPath = candidate
		}
	}
	cfg, err := core.LoadLiveConfig(envPath)
	if err != nil {
		t.Fatalf("LoadLiveConfig: %v", err)
	}
	if strings.TrimSpace(cfg.APIKey) == "" {
		t.Fatal("missing GEMINI_API_KEY")
	}
	cfg.Mode = core.LiveModeVoice

	drv := newVoiceE2EDriver(t)
	svc := NewHachimiService(cfg)

	var (
		mu          sync.Mutex
		userText    strings.Builder
		agentText   strings.Builder
		audioOutLen int
		chunkDone   int
	)
	doneSignal := make(chan struct{}, 1)

	orch := core.NewOrchestrator(live.NewDialer(cfg), drv, cfg, func(ev core.OrchestratorEvent) {
		svc.observeEvent(ev)
		mu.Lock()
		switch ev.Type {
		case "voice_user":
			userText.WriteString(ev.Message)
		case "voice_agent":
			agentText.WriteString(ev.Message)
		case "audio_out":
			audioOutLen += ev.AudioBytesOut
		case "chunk_done":
			chunkDone++
		}
		ready := chunkDone >= 1 && audioOutLen > 0 && userText.Len() > 0
		mu.Unlock()
		if ready {
			select {
			case doneSignal <- struct{}{}:
			default:
			}
		}
	})
	defer orch.Close()
	svc.setOrchestrator(orch)

	if err := svc.StartVoiceStream(); err != nil {
		t.Fatalf("StartVoiceStream: %v", err)
	}

	const frameBytes = 3200
	for off := 0; off < len(pcm); off += frameBytes {
		end := off + frameBytes
		if end > len(pcm) {
			end = len(pcm)
		}
		b64 := base64.StdEncoding.EncodeToString(pcm[off:end])
		if err := svc.PushAudioChunk(b64); err != nil {
			t.Fatalf("PushAudioChunk offset %d: %v", off, err)
		}
		time.Sleep(15 * time.Millisecond)
	}
	if err := svc.EndAudioTurn(); err != nil {
		t.Fatalf("EndAudioTurn: %v", err)
	}

	select {
	case <-doneSignal:
	case <-time.After(25 * time.Second):
	}

	drv.mu.Lock()
	clicks := append([][2]int(nil), drv.clicks...)
	drv.mu.Unlock()

	mu.Lock()
	gotUser := strings.TrimSpace(userText.String())
	gotAgent := strings.TrimSpace(agentText.String())
	gotAudioBytes := audioOutLen
	mu.Unlock()

	t.Logf("LIVE_VOICE_E2E: user_transcript=%q | clicks=%v | agent_transcript=%q | audio_24k_bytes=%d", gotUser, clicks, gotAgent, gotAudioBytes)

	if gotUser == "" {
		t.Fatal("expected non-empty inputAudioTranscription from 16kHz PCM voice stream")
	}
	if len(clicks) == 0 {
		t.Fatal("expected Gemini 4 Live to execute click tool from spoken voice command")
	}
	cx, cy := clicks[0][0], clicks[0][1]
	if cx < 500 || cx > 780 || cy < 340 || cy > 460 {
		t.Fatalf("voice-commanded click (%d, %d) missed Start Audit button [520..760, 360..440]", cx, cy)
	}
	if gotAudioBytes == 0 {
		t.Fatal("expected non-zero 24kHz PCM spoken co-pilot audio_out in LiveModeVoice")
	}
}
