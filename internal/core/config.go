package core

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"
)

const (
	DefaultLiveModel   = "models/gemini-4-live"
	DefaultLiveWSURL   = "wss://generativelanguage.googleapis.com/ws/google.ai.generativelanguage.v1alpha.GenerativeService.BidiGenerateContent"
	DefaultLiveRESTURL = "https://generativelanguage.googleapis.com/v1alpha"
	DefaultLiveVoice   = "Puck"
	DefaultWatchFPS    = 2.0
)

type LiveConfig struct {
	APIKey      string
	WSURL       string
	RESTBaseURL string
	Model       string
	Mode        LiveMode
	VoiceName   string
	WatchFPS    float64
	ProxyURL    string
}

func DefaultLiveConfig() LiveConfig {
	return LiveConfig{
		WSURL:       DefaultLiveWSURL,
		RESTBaseURL: DefaultLiveRESTURL,
		Model:       DefaultLiveModel,
		Mode:        LiveModeSilent,
		VoiceName:   DefaultLiveVoice,
		WatchFPS:    DefaultWatchFPS,
	}
}

func CanonicalLiveModel(model string) string {
	m := strings.TrimSpace(model)
	if m == "" {
		return DefaultLiveModel
	}
	if !strings.HasPrefix(m, "models/") {
		return "models/" + m
	}
	return m
}

func LoadLiveConfig(dotEnvPath string) (LiveConfig, error) {
	cfg := DefaultLiveConfig()
	fileVars := make(map[string]string)

	if strings.TrimSpace(dotEnvPath) != "" {
		if f, err := os.Open(dotEnvPath); err == nil {
			defer f.Close()
			sc := bufio.NewScanner(f)
			for sc.Scan() {
				line := strings.TrimSpace(sc.Text())
				if line == "" || strings.HasPrefix(line, "#") {
					continue
				}
				line = strings.TrimPrefix(line, "export ")
				eq := strings.IndexByte(line, '=')
				if eq <= 0 {
					continue
				}
				k := strings.TrimSpace(line[:eq])
				v := strings.TrimSpace(line[eq+1:])
				if len(v) >= 2 && ((v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'')) {
					v = v[1 : len(v)-1]
				}
				fileVars[k] = v
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return cfg, fmt.Errorf("read %s: %w", dotEnvPath, err)
		}
	}

	resolve := func(keys ...string) string {
		for _, k := range keys {
			if v := strings.TrimSpace(fileVars[k]); v != "" {
				return v
			}
		}
		for _, k := range keys {
			if v := strings.TrimSpace(os.Getenv(k)); v != "" {
				return v
			}
		}
		return ""
	}

	cfg.APIKey = resolve("GEMINI_API_KEY", "GOOGLE_API_KEY")
	if m := resolve("HACHIMI_LIVE_MODEL"); m != "" {
		cfg.Model = CanonicalLiveModel(m)
	}
	if ws := resolve("HACHIMI_LIVE_WS_URL"); ws != "" {
		cfg.WSURL = ws
	}
	if rest := resolve("HACHIMI_LIVE_REST_URL"); rest != "" {
		cfg.RESTBaseURL = rest
	}
	if mode := strings.ToLower(resolve("HACHIMI_LIVE_MODE")); mode == string(LiveModeVoice) {
		cfg.Mode = LiveModeVoice
	}
	if voice := resolve("HACHIMI_LIVE_VOICE"); voice != "" {
		cfg.VoiceName = voice
	}
	cfg.ProxyURL = resolve("HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy")
	return cfg, nil
}

func DefaultLiveModelOptions() []ModelOption {
	return []ModelOption{
		{ID: "models/gemini-4-live", Label: "gemini-4-live"},
		{ID: "models/gemini-3.8-live", Label: "gemini-3.8-live"},
		{ID: "models/gemini-3.8-live-extended-thinking", Label: "gemini-3.8-live-extended-thinking"},
		{ID: "models/gemini-robotics-er-2-streaming-preview", Label: "gemini-robotics-er-2-streaming-preview"},
	}
}

func ListLiveModels(ctx context.Context, cfg LiveConfig) ([]ModelOption, error) {
	if strings.TrimSpace(cfg.APIKey) == "" {
		return DefaultLiveModelOptions(), nil
	}
	base := strings.TrimRight(cfg.RESTBaseURL, "/")
	if base == "" {
		base = DefaultLiveRESTURL
	}
	endpoint := fmt.Sprintf("%s/models?pageSize=200&key=%s", base, url.QueryEscape(cfg.APIKey))

	transport := &http.Transport{
		Proxy:               http.ProxyFromEnvironment,
		TLSHandshakeTimeout: 8 * time.Second,
	}
	if strings.TrimSpace(cfg.ProxyURL) != "" {
		if pu, err := url.Parse(cfg.ProxyURL); err == nil {
			transport.Proxy = http.ProxyURL(pu)
		}
	}
	client := &http.Client{Transport: transport, Timeout: 10 * time.Second}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("gemini models HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var payload struct {
		Models []struct {
			Name                       string   `json:"name"`
			DisplayName                string   `json:"displayName"`
			SupportedGenerationMethods []string `json:"supportedGenerationMethods"`
		} `json:"models"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, err
	}

	var out []ModelOption
	seen := make(map[string]bool)
	for _, m := range payload.Models {
		supportsBidi := false
		for _, method := range m.SupportedGenerationMethods {
			if method == "bidiGenerateContent" {
				supportsBidi = true
				break
			}
		}
		if !supportsBidi {
			continue
		}
		lower := strings.ToLower(m.Name)
		if strings.Contains(lower, "translate") || strings.Contains(lower, "transcribe") {
			continue
		}
		id := CanonicalLiveModel(m.Name)
		if seen[id] {
			continue
		}
		seen[id] = true
		label := strings.TrimPrefix(id, "models/")
		out = append(out, ModelOption{ID: id, Label: label})
	}
	if len(out) == 0 {
		return DefaultLiveModelOptions(), nil
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ID == DefaultLiveModel {
			return true
		}
		if out[j].ID == DefaultLiveModel {
			return false
		}
		return out[i].ID > out[j].ID
	})
	return out, nil
}
