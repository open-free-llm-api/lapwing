package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/open-free-llm-api/lapwing/internal/adapter"
	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/router"
)

func TestRoutesCRUDAndModelsExposure(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	cfg := &config.Config{
		Host:            "127.0.0.1",
		Port:            "8399",
		DefaultModel:    "gemini-2.5-flash",
		ActiveProviders: []string{"openrouter", "groq"},
		Providers: []config.ProviderConfig{
			{
				Name:   "openrouter",
				Type:   "openai_chat",
				Models: []string{"claude-sonnet-4-6", "qwen/qwen3-coder:free", "untested-model"},
				ModelStatus: map[string]config.ModelHealth{
					"claude-sonnet-4-6":     {Available: true},
					"qwen/qwen3-coder:free": {Available: true},
				},
			},
			{
				Name:   "groq",
				Type:   "openai_chat",
				Models: []string{"llama-3.3-70b"},
				ModelStatus: map[string]config.ModelHealth{
					"llama-3.3-70b": {Available: true},
				},
			},
		},
	}
	if err := config.SaveConfig(cfgPath, cfg); err != nil {
		t.Fatalf("save initial config: %v", err)
	}

	client := &http.Client{}
	s := NewServer(cfg, router.NewRouter(cfg, client, nil, adapter.NewRegistry()), nil, client, adapter.NewRegistry(), cfgPath)
	h := s.Routes()

	// 1. GET /api/routes always includes built-in auto first.
	w := httptest.NewRecorder()
	h.ServeHTTP(w, newLocalReq(http.MethodGet, "/api/routes", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/routes status=%d body=%s", w.Code, w.Body.String())
	}
	var listResp struct {
		Routes []RouteStatusItem `json:"routes"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("decode GET /api/routes: %v", err)
	}
	if len(listResp.Routes) != 1 || listResp.Routes[0].ID != "auto" || !listResp.Routes[0].Builtin {
		t.Fatalf("expected built-in auto route first, got %+v", listResp.Routes)
	}
	if len(listResp.Routes[0].Targets) != 2 || listResp.Routes[0].PoolProviders != 2 || listResp.Routes[0].PoolModels != 3 {
		t.Fatalf("expected auto route to expose live ranked targets (2) and pool counts (2 providers, 3 models), got %+v", listResp.Routes[0])
	}

	// 2. POST /api/routes creates custom route + override route.
	body, _ := json.Marshal(config.RouteConfig{
		ID:          "coding",
		Description: "Coding chain",
		Strategy:    config.RouteStrategyPriority,
		Enabled:     config.BoolPtr(true),
		Targets: []config.RouteTarget{
			{Provider: "openrouter", Model: "qwen/qwen3-coder:free", Enabled: config.BoolPtr(true)},
			{Provider: "", Model: "llama-3.3-70b", Enabled: config.BoolPtr(true)},
		},
	})
	w = httptest.NewRecorder()
	h.ServeHTTP(w, newLocalReq(http.MethodPost, "/api/routes", bytes.NewReader(body)))
	if w.Code != http.StatusCreated {
		t.Fatalf("POST /api/routes status=%d body=%s", w.Code, w.Body.String())
	}

	// Duplicate ID must return 409.
	wDup := httptest.NewRecorder()
	h.ServeHTTP(wDup, newLocalReq(http.MethodPost, "/api/routes", bytes.NewReader(body)))
	if wDup.Code != http.StatusConflict {
		t.Fatalf("expected 409 on duplicate route, got %d", wDup.Code)
	}

	// Create route overriding existing real model claude-sonnet-4-6.
	overrideBody, _ := json.Marshal(config.RouteConfig{
		ID:       "claude-sonnet-4-6",
		Strategy: config.RouteStrategyRoundRobin,
		Enabled:  config.BoolPtr(true),
		Targets: []config.RouteTarget{
			{Provider: "groq", Model: "llama-3.3-70b", Enabled: config.BoolPtr(true)},
		},
	})
	wOvr := httptest.NewRecorder()
	h.ServeHTTP(wOvr, newLocalReq(http.MethodPost, "/api/routes", bytes.NewReader(overrideBody)))
	if wOvr.Code != http.StatusCreated {
		t.Fatalf("POST override route status=%d body=%s", wOvr.Code, wOvr.Body.String())
	}

	// 3. GET /v1/models lists auto + custom routes at top and deduplicates overridden real model.
	wMod := httptest.NewRecorder()
	h.ServeHTTP(wMod, newLocalReq(http.MethodGet, "/v1/models", nil))
	if wMod.Code != http.StatusOK {
		t.Fatalf("GET /v1/models status=%d", wMod.Code)
	}
	var modResp struct {
		Data []map[string]interface{} `json:"data"`
	}
	if err := json.Unmarshal(wMod.Body.Bytes(), &modResp); err != nil {
		t.Fatalf("decode /v1/models: %v", err)
	}
	claudeCount := 0
	foundCoding := false
	foundAuto := false
	for _, m := range modResp.Data {
		id, _ := m["id"].(string)
		if id == "auto" {
			foundAuto = true
		}
		if id == "coding" {
			foundCoding = true
			if m["is_route"] != true {
				t.Fatalf("expected coding to have is_route=true")
			}
		}
		if id == "claude-sonnet-4-6" {
			claudeCount++
			if m["overrides_model"] != true || m["is_route"] != true {
				t.Fatalf("expected claude-sonnet-4-6 to be marked as overriding route, got %+v", m)
			}
		}
	}
	if !foundAuto || !foundCoding || claudeCount != 1 {
		t.Fatalf("unexpected /v1/models: foundAuto=%v foundCoding=%v claudeCount=%d", foundAuto, foundCoding, claudeCount)
	}

	// 4. DELETE auto must be rejected; DELETE coding succeeds.
	wDelAuto := httptest.NewRecorder()
	h.ServeHTTP(wDelAuto, newLocalReq(http.MethodDelete, "/api/routes?id=auto", nil))
	if wDelAuto.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 deleting auto, got %d", wDelAuto.Code)
	}

	wDel := httptest.NewRecorder()
	h.ServeHTTP(wDel, newLocalReq(http.MethodDelete, "/api/routes?id=coding", nil))
	if wDel.Code != http.StatusOK {
		t.Fatalf("expected 200 deleting coding, got %d: %s", wDel.Code, wDel.Body.String())
	}

	// 5. Saving /api/config without "routes" preserves existing routes.
	cfgPatch, _ := json.Marshal(map[string]interface{}{"verbose_logging": true})
	wCfg := httptest.NewRecorder()
	h.ServeHTTP(wCfg, newLocalReq(http.MethodPost, "/api/config", bytes.NewReader(cfgPatch)))
	if wCfg.Code != http.StatusOK {
		t.Fatalf("POST /api/config status=%d body=%s", wCfg.Code, wCfg.Body.String())
	}
	if _, ok := s.GetConfig().FindRoute("claude-sonnet-4-6"); !ok {
		t.Fatalf("expected existing route claude-sonnet-4-6 to survive /api/config update without routes field")
	}

	// 6. Reloading from TOML disk preserves routes.
	reloaded, err := config.LoadConfig(cfgPath)
	if err != nil {
		t.Fatalf("reload config from disk: %v", err)
	}
	if _, ok := reloaded.FindRoute("claude-sonnet-4-6"); !ok {
		t.Fatalf("expected route claude-sonnet-4-6 to persist in TOML config")
	}
}
