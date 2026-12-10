package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/open-free-llm-api/lapwing/internal/adapter"
	"github.com/open-free-llm-api/lapwing/internal/agent"
	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/metrics"
	"github.com/open-free-llm-api/lapwing/internal/router"
)

func TestModelsStateSyncExcludesDisabledAndFailedProvidersFromAvailableEntry(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "gateway.db")
	cfgPath := filepath.Join(tmpDir, "config.toml")

	cfg := &config.Config{
		Host:            "127.0.0.1",
		Port:            "8399",
		DBPath:          dbPath,
		DefaultModel:    "shared-model",
		ActiveProviders: []string{"prov-active-ok", "prov-active-fail"},
		Providers: []config.ProviderConfig{
			{
				Name:    "prov-active-ok",
				Type:    "openai_chat",
				BaseURL: "https://ok.example.com/v1",
				APIKey:  "sk-ok",
				Models:  []string{"shared-model", "only-disabled-on-active"},
				ModelStatus: map[string]config.ModelHealth{
					"shared-model":            {Available: true, LatencyMs: 420},
					"only-disabled-on-active": {Available: false, LatencyMs: 90, Error: "404"},
				},
			},
			{
				Name:    "prov-active-fail",
				Type:    "openai_chat",
				BaseURL: "https://fail.example.com/v1",
				APIKey:  "sk-fail",
				Models:  []string{"shared-model"},
				ModelStatus: map[string]config.ModelHealth{
					"shared-model": {Available: false, LatencyMs: 35, Error: "quota exceeded"},
				},
			},
			{
				Name:    "prov-disabled",
				Type:    "openai_chat",
				BaseURL: "https://disabled.example.com/v1",
				APIKey:  "sk-disabled",
				Models:  []string{"shared-model", "only-on-disabled"},
				ModelStatus: map[string]config.ModelHealth{
					"shared-model":     {Available: true, LatencyMs: 12},
					"only-on-disabled": {Available: true, LatencyMs: 18},
				},
			},
		},
	}

	mgr, err := metrics.InitMetrics(dbPath)
	if err != nil {
		t.Fatalf("InitMetrics failed: %v", err)
	}
	defer mgr.Close()

	rtr := router.NewRouter(cfg, http.DefaultClient, mgr, adapter.NewRegistry())
	srv := NewServer(cfg, rtr, mgr, http.DefaultClient, adapter.NewRegistry(), cfgPath)
	h := srv.Routes()

	// 1. Default /v1/models omits disabled providers AND disabled models on active providers.
	wDef := httptest.NewRecorder()
	h.ServeHTTP(wDef, newLocalReq(http.MethodGet, "/v1/models", nil))
	if wDef.Code != http.StatusOK {
		t.Fatalf("GET /v1/models status=%d body=%s", wDef.Code, wDef.Body.String())
	}
	var defResp struct {
		Data []map[string]interface{} `json:"data"`
	}
	if err := json.Unmarshal(wDef.Body.Bytes(), &defResp); err != nil {
		t.Fatalf("decode /v1/models: %v", err)
	}
	for _, m := range defResp.Data {
		id, _ := m["id"].(string)
		if id == "only-disabled-on-active" || id == "only-on-disabled" {
			t.Fatalf("disabled model %q must not appear in default /v1/models", id)
		}
	}

	// 2. /api/models?all=true isolates providers and latency for available models.
	wAll := httptest.NewRecorder()
	h.ServeHTTP(wAll, newLocalReq(http.MethodGet, "/api/models?all=true", nil))
	if wAll.Code != http.StatusOK {
		t.Fatalf("GET /api/models?all=true status=%d body=%s", wAll.Code, wAll.Body.String())
	}
	var allResp struct {
		Data []struct {
			ID                   string   `json:"id"`
			Available            bool     `json:"available"`
			Providers            []string `json:"providers"`
			AvailableProviders   []string `json:"available_providers"`
			UnavailableProviders []string `json:"unavailable_providers"`
			LatencyMs            int64    `json:"latency_ms"`
		} `json:"data"`
	}
	if err := json.Unmarshal(wAll.Body.Bytes(), &allResp); err != nil {
		t.Fatalf("decode /api/models?all=true: %v", err)
	}

	byID := make(map[string]int)
	for i, item := range allResp.Data {
		byID[item.ID] = i
	}

	sharedIdx, ok := byID["shared-model"]
	if !ok {
		t.Fatalf("expected shared-model in /api/models?all=true")
	}
	shared := allResp.Data[sharedIdx]
	if !shared.Available {
		t.Fatalf("expected shared-model available=true")
	}
	if len(shared.Providers) != 1 || shared.Providers[0] != "prov-active-ok" {
		t.Fatalf("expected shared-model providers=[prov-active-ok] without disabled/failed leaks, got %v", shared.Providers)
	}
	if shared.LatencyMs != 420 {
		t.Fatalf("expected shared-model latency_ms=420 (not polluted by disabled/failed providers), got %d", shared.LatencyMs)
	}
	if len(shared.UnavailableProviders) != 2 {
		t.Fatalf("expected 2 unavailable providers for shared-model, got %v", shared.UnavailableProviders)
	}

	offIdx, ok := byID["only-on-disabled"]
	if !ok {
		t.Fatalf("expected only-on-disabled in /api/models?all=true")
	}
	off := allResp.Data[offIdx]
	if off.Available {
		t.Fatalf("expected only-on-disabled available=false")
	}
	if len(off.Providers) != 1 || off.Providers[0] != "prov-disabled" {
		t.Fatalf("expected offline model to retain owning provider for offline tab filtering, got %v", off.Providers)
	}
}

func TestTargetProviderRejectsDisabledProviderAndDisabledModel(t *testing.T) {
	upstreamCalled := false
	client := &http.Client{
		Transport: responseTransport(func(r *http.Request) (*http.Response, error) {
			upstreamCalled = true
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"choices":[{"message":{"role":"assistant","content":"ok"}}]}`)),
			}, nil
		}),
	}

	cfg := &config.Config{
		Host:            "127.0.0.1",
		Port:            "8399",
		DefaultModel:    "good-model",
		ActiveProviders: []string{"active-prov"},
		Providers: []config.ProviderConfig{
			{
				Name:    "active-prov",
				Type:    "openai_chat",
				BaseURL: "https://active.example.com/v1",
				APIKey:  "sk-active",
				Models:  []string{"good-model", "disabled-model"},
				ModelStatus: map[string]config.ModelHealth{
					"good-model":     {Available: true},
					"disabled-model": {Available: false, Error: "disabled"},
				},
			},
			{
				Name:    "disabled-prov",
				Type:    "openai_chat",
				BaseURL: "https://disabled.example.com/v1",
				APIKey:  "sk-disabled",
				Models:  []string{"good-model"},
			},
		},
	}

	rtr := router.NewRouter(cfg, client, nil, adapter.NewRegistry())
	srv := NewServer(cfg, rtr, nil, client, adapter.NewRegistry(), "")
	h := srv.Routes()

	// 1. Explicit X-Gateway-Provider pointing to disabled provider must fail without calling upstream.
	w1 := httptest.NewRecorder()
	req1 := newLocalReq(http.MethodPost, "/v1/chat/completions", bytes.NewBufferString(`{"model":"good-model","messages":[{"role":"user","content":"hi"}]}`))
	req1.Header.Set("X-Gateway-Provider", "disabled-prov")
	h.ServeHTTP(w1, req1)
	if w1.Code == http.StatusOK || upstreamCalled {
		t.Fatalf("expected disabled target provider to be rejected without upstream call; status=%d called=%v body=%s", w1.Code, upstreamCalled, w1.Body.String())
	}

	// 2. Explicit <provider>/<disabled-model> must also be rejected without calling upstream.
	w2 := httptest.NewRecorder()
	req2 := newLocalReq(http.MethodPost, "/v1/chat/completions", bytes.NewBufferString(`{"model":"active-prov/disabled-model","messages":[{"role":"user","content":"hi"}]}`))
	h.ServeHTTP(w2, req2)
	if w2.Code == http.StatusOK || upstreamCalled {
		t.Fatalf("expected disabled model on target provider to be rejected without upstream call; status=%d called=%v body=%s", w2.Code, upstreamCalled, w2.Body.String())
	}
}

func TestManualProbeSyncsMetricsHealthAndDirectApplyRejectsDisabledProvider(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmpDir, ".config"))
	t.Setenv("GATEWAY_DATA_DIR", tmpDir)

	dbPath := filepath.Join(tmpDir, "gateway.db")
	cfgPath := filepath.Join(tmpDir, "config.toml")

	mockClient := &http.Client{
		Transport: responseTransport(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"choices":[{"message":{"role":"assistant","content":"pong"}}]}`)),
			}, nil
		}),
	}

	cfg := &config.Config{
		Host:            "127.0.0.1",
		Port:            "8399",
		DBPath:          dbPath,
		DefaultModel:    "gpt-test",
		ActiveProviders: []string{"active-openai"},
		Providers: []config.ProviderConfig{
			{
				Name:    "active-openai",
				Type:    "openai_chat",
				BaseURL: "https://api.example.com/v1",
				APIKey:  "sk-live",
				Models:  []string{"gpt-test"},
			},
			{
				Name:    "disabled-openai",
				Type:    "openai_chat",
				BaseURL: "https://disabled.example.com/v1",
				APIKey:  "sk-disabled",
				Models:  []string{"gpt-test"},
			},
		},
	}

	mgr, err := metrics.InitMetrics(dbPath)
	if err != nil {
		t.Fatalf("InitMetrics failed: %v", err)
	}
	defer mgr.Close()

	rtr := router.NewRouter(cfg, mockClient, mgr, adapter.NewRegistry())
	srv := NewServer(cfg, rtr, mgr, mockClient, adapter.NewRegistry(), cfgPath)
	h := srv.Routes()

	// 1. Persisted model probe updates /api/stats provider health immediately.
	wProbe := httptest.NewRecorder()
	h.ServeHTTP(wProbe, newLocalReq(http.MethodPost, "/api/models/test", strings.NewReader(`{"provider":"active-openai","model":"gpt-test","persist":true}`)))
	if wProbe.Code != http.StatusOK {
		t.Fatalf("POST /api/models/test failed: %d %s", wProbe.Code, wProbe.Body.String())
	}

	wStats := httptest.NewRecorder()
	h.ServeHTTP(wStats, newLocalReq(http.MethodGet, "/api/stats", nil))
	if wStats.Code != http.StatusOK {
		t.Fatalf("GET /api/stats failed: %d %s", wStats.Code, wStats.Body.String())
	}
	var statsResp struct {
		Providers []struct {
			Name   string `json:"name"`
			Status string `json:"status"`
			Active bool   `json:"active"`
		} `json:"providers"`
	}
	if err := json.Unmarshal(wStats.Body.Bytes(), &statsResp); err != nil {
		t.Fatalf("decode /api/stats: %v", err)
	}
	foundHealthy := false
	for _, p := range statsResp.Providers {
		if p.Name == "active-openai" && p.Status == "healthy" && p.Active {
			foundHealthy = true
		}
	}
	if !foundHealthy {
		t.Fatalf("expected /api/stats to reflect healthy status after manual probe, got: %+v", statsResp.Providers)
	}

	// 2. Direct provider apply rejects disabled providers, accepts enabled providers, and ListAgents reports status=configured.
	wBad := httptest.NewRecorder()
	h.ServeHTTP(wBad, newLocalReq(http.MethodPost, "/api/agents/apply-provider", strings.NewReader(`{"agent":"opencode","provider":"disabled-openai","model":"gpt-test"}`)))
	if wBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for disabled provider direct apply, got %d: %s", wBad.Code, wBad.Body.String())
	}

	wGood := httptest.NewRecorder()
	h.ServeHTTP(wGood, newLocalReq(http.MethodPost, "/api/agents/apply-provider", strings.NewReader(`{"agent":"opencode","provider":"active-openai","model":"gpt-test"}`)))
	if wGood.Code != http.StatusOK {
		t.Fatalf("expected 200 for active provider direct apply, got %d: %s", wGood.Code, wGood.Body.String())
	}
	agents, err := agent.ListAgents("http://127.0.0.1:8399")
	if err != nil {
		t.Fatalf("ListAgents failed: %v", err)
	}
	for _, ag := range agents {
		if ag.ID == "opencode" {
			if ag.ActiveMode != "direct_provider" || ag.Status != "configured" {
				t.Fatalf("expected opencode in direct_provider mode to have status=configured, got %+v", ag)
			}
		}
	}
}
