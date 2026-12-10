package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-free-llm-api/lapwing/internal/adapter"
	"github.com/open-free-llm-api/lapwing/internal/cloud"
	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/metrics"
	"github.com/open-free-llm-api/lapwing/internal/router"
	"github.com/open-free-llm-api/lapwing/internal/telemetry"
)

func newTelemetryTestServer(t *testing.T, allowLAN bool, telemetryEndpoint string) (*Server, http.Handler, *metrics.Manager, string) {
	t.Helper()
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmpDir, ".config"))
	t.Setenv("GATEWAY_HOME", tmpDir)
	t.Setenv("GATEWAY_DATA_DIR", tmpDir)
	t.Setenv("DO_NOT_TRACK", "")
	t.Setenv("LAPWING_TELEMETRY", "")
	t.Setenv("LAPWING_TELEMETRY_DEBUG", "")
	t.Setenv("LAPWING_TELEMETRY_ENDPOINT", "")
	t.Setenv("GATEWAY_ENV", "")

	cfgPath := filepath.Join(tmpDir, "config.toml")
	dbPath := filepath.Join(tmpDir, "gateway.db")
	cfg := &config.Config{
		Host:            "127.0.0.1",
		Port:            "8399",
		DBPath:          dbPath,
		APIKey:          "sk-gateway-super-secret-999",
		DefaultModel:    "gemini-2.5-flash",
		AffinityPolicy:  "sticky",
		AllowLAN:        allowLAN,
		AutoFallback:    config.BoolPtr(true),
		ActiveProviders: []string{"my-secret-company-provider"},
		Providers: []config.ProviderConfig{
			{
				Name:    "my-secret-company-provider",
				Type:    "google_ai_studio",
				BaseURL: "https://internal.secret.corp/v1",
				APIKey:  "AIzaSecretCompanyKey1234567890",
				Models:  []string{"secret-internal-model-v9"},
			},
		},
		Routes: []config.RouteConfig{
			{
				ID:       "secret-route-name",
				Strategy: config.RouteStrategyPriority,
				Targets: []config.RouteTarget{
					{Provider: "my-secret-company-provider", Model: "secret-internal-model-v9"},
				},
			},
		},
	}
	if err := config.SaveConfig(cfgPath, cfg); err != nil {
		t.Fatalf("SaveConfig failed: %v", err)
	}

	mgr, err := metrics.InitMetrics(dbPath)
	if err != nil {
		t.Fatalf("InitMetrics failed: %v", err)
	}
	t.Cleanup(mgr.Close)

	adapters := adapter.NewRegistry()
	r := router.NewRouter(cfg, http.DefaultClient, mgr, adapters)
	srv := NewServer(cfg, r, mgr, http.DefaultClient, adapters, cfgPath)
	srv.SetAppMode("desktop")

	tc := telemetry.New(telemetry.Options{
		DB:             mgr.DB(),
		HTTPClient:     http.DefaultClient,
		Endpoint:       telemetryEndpoint,
		AppMode:        "desktop",
		Version:        "0.2.0",
		StartupDelay:   10 * time.Second,
		SnapshotFn:     srv.telemetrySnapshot,
		LiteSnapshotFn: srv.telemetryLiteSnapshot,
	})
	srv.AttachTelemetry(tc)
	t.Cleanup(srv.CloseTelemetry)

	return srv, srv.Routes(), mgr, cfgPath
}

func TestAPITelemetryPreviewResetAndPrivacy(t *testing.T) {
	srv, handler, mgr, _ := newTelemetryTestServer(t, false, "https://telemetry.freellm.net")

	// Insert 3 recent requests in SQLite to verify coarse 24h bucket ("1-10").
	nowUTC := time.Now().UTC()
	for i := 0; i < 3; i++ {
		if _, err := mgr.DB().Exec(`
			INSERT INTO requests (timestamp, date, hour, provider, model, total_tokens, duration_ms, success)
			VALUES (?, ?, ?, 'my-secret-company-provider', 'secret-internal-model-v9', 100, 50, 1)
		`, nowUTC.Format("2006-01-02 15:04:05"), nowUTC.Format("2006-01-02"), nowUTC.Format("15")); err != nil {
			t.Fatalf("insert test request: %v", err)
		}
	}

	// 1. GET /api/telemetry/preview
	req := httptest.NewRequest(http.MethodGet, "/api/telemetry/preview", nil)
	req.RemoteAddr = "127.0.0.1:54321"
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/telemetry/preview status = %d, want 200: %s", w.Code, w.Body.String())
	}

	rawBody := w.Body.String()
	for _, secret := range []string{
		"sk-gateway-super-secret-999",
		"AIzaSecretCompanyKey1234567890",
		"my-secret-company-provider",
		"internal.secret.corp",
		"secret-route-name",
		"secret-internal-model-v9",
	} {
		if strings.Contains(rawBody, secret) {
			t.Fatalf("GET /api/telemetry/preview leaked %q in body:\n%s", secret, rawBody)
		}
	}

	var preview telemetry.Preview
	if err := json.Unmarshal(w.Body.Bytes(), &preview); err != nil {
		t.Fatalf("decode preview: %v", err)
	}
	if !preview.Enabled || !preview.ConfigEnabled || !preview.EffectiveActive || preview.DisabledReason != "" {
		t.Fatalf("unexpected preview status: %+v", preview)
	}
	if !preview.EndpointConfigured || preview.EndpointHost != "telemetry.freellm.net" {
		t.Fatalf("unexpected endpoint metadata: configured=%v host=%q", preview.EndpointConfigured, preview.EndpointHost)
	}
	if !telemetry.IsValidUUID(preview.InstallID) {
		t.Fatalf("invalid install_id: %q", preview.InstallID)
	}
	if preview.SamplePayload.Event != telemetry.EventHeartbeat || preview.SamplePayload.DistinctID != preview.InstallID {
		t.Fatalf("unexpected sample_payload header: %+v", preview.SamplePayload)
	}
	if preview.SamplePayload.Properties["app_mode"] != "desktop" {
		t.Fatalf("expected app_mode=desktop, got %v", preview.SamplePayload.Properties["app_mode"])
	}
	if preview.SamplePayload.Properties["requests_24h_bucket"] != "1-10" || preview.SamplePayload.Properties["has_traffic_24h"] != true {
		t.Fatalf("unexpected 24h traffic fields: %+v", preview.SamplePayload.Properties)
	}
	if preview.SamplePayload.Properties["route_count"] != float64(1) || preview.SamplePayload.Properties["has_custom_routes"] != true {
		t.Fatalf("unexpected route count fields: %+v", preview.SamplePayload.Properties)
	}
	if preview.SamplePayload.Properties["provider_count"] != float64(1) {
		t.Fatalf("expected provider_count=1, got %v", preview.SamplePayload.Properties["provider_count"])
	}

	// 2. Method enforcement
	reqBadPreview := httptest.NewRequest(http.MethodPost, "/api/telemetry/preview", nil)
	reqBadPreview.RemoteAddr = "127.0.0.1:54321"
	wBadPreview := httptest.NewRecorder()
	handler.ServeHTTP(wBadPreview, reqBadPreview)
	if wBadPreview.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /api/telemetry/preview status = %d, want 405", wBadPreview.Code)
	}

	reqBadReset := httptest.NewRequest(http.MethodGet, "/api/telemetry/reset-id", nil)
	reqBadReset.RemoteAddr = "127.0.0.1:54321"
	wBadReset := httptest.NewRecorder()
	handler.ServeHTTP(wBadReset, reqBadReset)
	if wBadReset.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET /api/telemetry/reset-id status = %d, want 405", wBadReset.Code)
	}

	// 3. POST /api/telemetry/reset-id
	oldID := preview.InstallID
	reqReset := httptest.NewRequest(http.MethodPost, "/api/telemetry/reset-id", nil)
	reqReset.RemoteAddr = "127.0.0.1:54321"
	wReset := httptest.NewRecorder()
	handler.ServeHTTP(wReset, reqReset)
	if wReset.Code != http.StatusOK {
		t.Fatalf("POST /api/telemetry/reset-id status = %d, want 200: %s", wReset.Code, wReset.Body.String())
	}
	var afterReset telemetry.Preview
	if err := json.Unmarshal(wReset.Body.Bytes(), &afterReset); err != nil {
		t.Fatalf("decode reset preview: %v", err)
	}
	if !telemetry.IsValidUUID(afterReset.InstallID) || afterReset.InstallID == oldID {
		t.Fatalf("expected new valid UUID after reset, old=%q new=%q", oldID, afterReset.InstallID)
	}
	if afterReset.SamplePayload.DistinctID != afterReset.InstallID {
		t.Fatalf("sample_payload.distinct_id mismatch after reset: %q vs %q", afterReset.SamplePayload.DistinctID, afterReset.InstallID)
	}

	// Verify /api/config round-trips telemetry_enabled cleanly.
	postDisable := httptest.NewRequest(http.MethodPost, "/api/config", strings.NewReader(`{"telemetry_enabled":false}`))
	postDisable.RemoteAddr = "127.0.0.1:54321"
	postDisable.Header.Set("Content-Type", "application/json")
	wPost := httptest.NewRecorder()
	handler.ServeHTTP(wPost, postDisable)
	if wPost.Code != http.StatusOK {
		t.Fatalf("POST /api/config disable telemetry status = %d: %s", wPost.Code, wPost.Body.String())
	}

	// Omitting telemetry_enabled in subsequent POST must preserve false.
	postUnrelated := httptest.NewRequest(http.MethodPost, "/api/config", strings.NewReader(`{"verbose_logging":true}`))
	postUnrelated.RemoteAddr = "127.0.0.1:54321"
	postUnrelated.Header.Set("Content-Type", "application/json")
	wPost2 := httptest.NewRecorder()
	handler.ServeHTTP(wPost2, postUnrelated)
	if wPost2.Code != http.StatusOK {
		t.Fatalf("POST /api/config unrelated status = %d: %s", wPost2.Code, wPost2.Body.String())
	}

	// GET /api/config must show telemetry_enabled: false.
	getCfg := httptest.NewRequest(http.MethodGet, "/api/config", nil)
	getCfg.RemoteAddr = "127.0.0.1:54321"
	wGetCfg := httptest.NewRecorder()
	handler.ServeHTTP(wGetCfg, getCfg)
	if wGetCfg.Code != http.StatusOK {
		t.Fatalf("GET /api/config status = %d", wGetCfg.Code)
	}
	var cfgResp struct {
		Config struct {
			TelemetryEnabled *bool `json:"telemetry_enabled"`
		} `json:"config"`
	}
	if err := json.Unmarshal(wGetCfg.Body.Bytes(), &cfgResp); err != nil {
		t.Fatalf("decode /api/config: %v", err)
	}
	if cfgResp.Config.TelemetryEnabled == nil || *cfgResp.Config.TelemetryEnabled {
		t.Fatalf("expected telemetry_enabled=false after save, got %v", cfgResp.Config.TelemetryEnabled)
	}

	// Preview must immediately reflect user_disabled.
	reqPreview2 := httptest.NewRequest(http.MethodGet, "/api/telemetry/preview", nil)
	reqPreview2.RemoteAddr = "127.0.0.1:54321"
	wPreview2 := httptest.NewRecorder()
	handler.ServeHTTP(wPreview2, reqPreview2)
	var prev2 telemetry.Preview
	_ = json.Unmarshal(wPreview2.Body.Bytes(), &prev2)
	if prev2.ConfigEnabled || prev2.Enabled || prev2.EffectiveActive || prev2.DisabledReason != telemetry.DisabledReasonUserDisabled {
		t.Fatalf("expected user_disabled preview after config toggle, got %+v", prev2)
	}

	// Disk config.toml must have persisted telemetry_enabled = false without secrets.
	reloaded, err := config.LoadConfig(srv.getConfigPath())
	if err != nil {
		t.Fatalf("reload config.toml: %v", err)
	}
	if reloaded.IsTelemetryEnabled() {
		t.Fatal("expected reloaded config.toml to have telemetry_enabled=false")
	}
}

func TestAPITelemetryLocalhostAndOriginGuard(t *testing.T) {
	// Even with AllowLAN=true, /api/telemetry/* must reject non-localhost requests and bad Origins.
	_, handler, _, _ := newTelemetryTestServer(t, true, "https://telemetry.freellm.net")

	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/telemetry/preview"},
		{http.MethodPost, "/api/telemetry/reset-id"},
	} {
		// Remote LAN IP must be blocked with 403.
		reqRemote := httptest.NewRequest(tc.method, tc.path, nil)
		reqRemote.RemoteAddr = "192.168.1.50:41234"
		wRemote := httptest.NewRecorder()
		handler.ServeHTTP(wRemote, reqRemote)
		if wRemote.Code != http.StatusForbidden {
			t.Fatalf("remote %s %s: status = %d, want 403", tc.method, tc.path, wRemote.Code)
		}

		// Cross-origin request from localhost must be blocked with 403.
		reqEvilOrigin := httptest.NewRequest(tc.method, tc.path, nil)
		reqEvilOrigin.RemoteAddr = "127.0.0.1:41234"
		reqEvilOrigin.Host = "127.0.0.1:8399"
		reqEvilOrigin.Header.Set("Origin", "https://evil.example.com")
		wEvil := httptest.NewRecorder()
		handler.ServeHTTP(wEvil, reqEvilOrigin)
		if wEvil.Code != http.StatusForbidden {
			t.Fatalf("evil origin %s %s: status = %d, want 403", tc.method, tc.path, wEvil.Code)
		}
	}
}

func TestServerProductEventHooksEmitSanitizedEvents(t *testing.T) {
	receivedCh := make(chan telemetry.EventPayload, 16)
	rawCh := make(chan string, 16)
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var ev telemetry.EventPayload
		_ = json.Unmarshal(body, &ev)
		rawCh <- string(body)
		receivedCh <- ev
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer collector.Close()

	srv, handler, _, _ := newTelemetryTestServer(t, false, collector.URL)
	srv.StartTelemetry(context.Background())
	defer srv.CloseTelemetry()

	waitEvent := func(wantEvent string) (telemetry.EventPayload, string) {
		t.Helper()
		timer := time.NewTimer(2 * time.Second)
		defer timer.Stop()
		for {
			select {
			case ev := <-receivedCh:
				raw := <-rawCh
				if ev.Event == wantEvent {
					return ev, raw
				}
			case <-timer.C:
				t.Fatalf("timed out waiting for telemetry event %q", wantEvent)
			}
		}
	}

	// 1. Agent apply -> lapwing_agent_action (connect)
	reqApply := httptest.NewRequest(http.MethodPost, "/api/agents/apply", strings.NewReader(`{"agent":"codex","model":"secret-internal-model-v9"}`))
	reqApply.RemoteAddr = "127.0.0.1:54321"
	reqApply.Header.Set("Content-Type", "application/json")
	wApply := httptest.NewRecorder()
	handler.ServeHTTP(wApply, reqApply)
	if wApply.Code != http.StatusOK {
		t.Fatalf("POST /api/agents/apply failed: %d %s", wApply.Code, wApply.Body.String())
	}
	evApply, rawApply := waitEvent(telemetry.EventAgentAction)
	if evApply.Properties["agent"] != "codex" || evApply.Properties["action"] != "connect" {
		t.Fatalf("unexpected apply event: %+v", evApply)
	}
	if strings.Contains(rawApply, "secret-internal-model-v9") {
		t.Fatalf("agent apply event leaked model name: %s", rawApply)
	}

	// 2. Agent direct-mode toggle -> lapwing_agent_action (direct_mode)
	// Add a compatible Anthropic provider directly via /api/config first so claude direct mode succeeds.
	srv.mu.Lock()
	srv.cfg.Providers = append(srv.cfg.Providers, config.ProviderConfig{
		Name:    "secret-anthropic-corp",
		Type:    "anthropic_messages",
		BaseURL: "https://anthropic.secret.corp",
		APIKey:  "sk-ant-secret-direct-999",
		Models:  []string{"claude-sonnet-4-5"},
	})
	srv.cfg.ActiveProviders = append(srv.cfg.ActiveProviders, "secret-anthropic-corp")
	srv.mu.Unlock()

	reqDirect := httptest.NewRequest(http.MethodPost, "/api/agents/apply-provider", strings.NewReader(`{"agent":"claude","provider":"secret-anthropic-corp","model":"claude-sonnet-4-5"}`))
	reqDirect.RemoteAddr = "127.0.0.1:54321"
	reqDirect.Header.Set("Content-Type", "application/json")
	wDirect := httptest.NewRecorder()
	handler.ServeHTTP(wDirect, reqDirect)
	if wDirect.Code != http.StatusOK {
		t.Fatalf("POST /api/agents/apply-provider failed: %d %s", wDirect.Code, wDirect.Body.String())
	}
	evDirect, rawDirect := waitEvent(telemetry.EventAgentAction)
	if evDirect.Properties["agent"] != "claude_code" || evDirect.Properties["action"] != "direct_mode" {
		t.Fatalf("unexpected direct_mode event: %+v", evDirect)
	}
	for _, secret := range []string{"secret-anthropic-corp", "sk-ant-secret-direct-999", "anthropic.secret.corp", "claude-sonnet-4-5"} {
		if strings.Contains(rawDirect, secret) {
			t.Fatalf("direct_mode event leaked %q: %s", secret, rawDirect)
		}
	}

	// 3. Agent restore -> lapwing_agent_action (restore)
	reqRestore := httptest.NewRequest(http.MethodPost, "/api/agents/restore", strings.NewReader(`{"agent":"codex"}`))
	reqRestore.RemoteAddr = "127.0.0.1:54321"
	reqRestore.Header.Set("Content-Type", "application/json")
	wRestore := httptest.NewRecorder()
	handler.ServeHTTP(wRestore, reqRestore)
	if wRestore.Code != http.StatusOK {
		t.Fatalf("POST /api/agents/restore failed: %d %s", wRestore.Code, wRestore.Body.String())
	}
	evRestore, _ := waitEvent(telemetry.EventAgentAction)
	if evRestore.Properties["agent"] != "codex" || evRestore.Properties["action"] != "restore" {
		t.Fatalf("unexpected restore event: %+v", evRestore)
	}

	// 4. Route create & update -> lapwing_route_saved (no route name or model leaked)
	routeBody := `{
		"id": "my-confidential-route",
		"strategy": "round_robin",
		"targets": [
			{"provider": "my-secret-company-provider", "model": "secret-internal-model-v9"},
			{"provider": "my-secret-company-provider", "model": "secret-internal-model-v10"}
		]
	}`
	reqRoute := httptest.NewRequest(http.MethodPost, "/api/routes", bytes.NewBufferString(routeBody))
	reqRoute.RemoteAddr = "127.0.0.1:54321"
	reqRoute.Header.Set("Content-Type", "application/json")
	wRoute := httptest.NewRecorder()
	handler.ServeHTTP(wRoute, reqRoute)
	if wRoute.Code != http.StatusCreated {
		t.Fatalf("POST /api/routes failed: %d %s", wRoute.Code, wRoute.Body.String())
	}
	evRoute, rawRoute := waitEvent(telemetry.EventRouteSaved)
	if evRoute.Properties["strategy"] != "round_robin" || evRoute.Properties["target_count"] != float64(2) {
		t.Fatalf("unexpected route event: %+v", evRoute)
	}
	for _, secret := range []string{"my-confidential-route", "my-secret-company-provider", "secret-internal-model"} {
		if strings.Contains(rawRoute, secret) {
			t.Fatalf("route_saved event leaked %q: %s", secret, rawRoute)
		}
	}

	updateBody := `{
		"original_id": "my-confidential-route",
		"route": {
			"id": "my-confidential-route",
			"strategy": "priority",
			"targets": [{"provider": "my-secret-company-provider", "model": "secret-internal-model-v9"}]
		}
	}`
	reqPutRoute := httptest.NewRequest(http.MethodPut, "/api/routes", bytes.NewBufferString(updateBody))
	reqPutRoute.RemoteAddr = "127.0.0.1:54321"
	reqPutRoute.Header.Set("Content-Type", "application/json")
	wPutRoute := httptest.NewRecorder()
	handler.ServeHTTP(wPutRoute, reqPutRoute)
	if wPutRoute.Code != http.StatusOK {
		t.Fatalf("PUT /api/routes failed: %d %s", wPutRoute.Code, wPutRoute.Body.String())
	}
	evPutRoute, rawPutRoute := waitEvent(telemetry.EventRouteSaved)
	if evPutRoute.Properties["strategy"] != "priority" || evPutRoute.Properties["target_count"] != float64(1) {
		t.Fatalf("unexpected PUT route event: %+v", evPutRoute)
	}
	if strings.Contains(rawPutRoute, "my-confidential-route") || strings.Contains(rawPutRoute, "secret-internal-model") {
		t.Fatalf("PUT route_saved leaked sensitive field: %s", rawPutRoute)
	}

	// 5. Cloud sync -> lapwing_cloud_sync (sync)
	mockCloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/oauth/token":
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"token":  "flm_tok_tel",
				"is_pro": true,
				"plan":   "pro",
				"user":   map[string]interface{}{"id": "u_tel", "email": "secret@example.com"},
			})
		case "/api/v1/gateway/account":
			_ = json.NewEncoder(w).Encode(cloud.AccountState{Account: &cloud.CloudAccount{ID: "u_tel", IsPro: true, Plan: "pro"}})
		case "/api/v1/gateway/resources":
			_ = json.NewEncoder(w).Encode(cloud.SyncResponse{
				Providers: []cloud.CloudProvider{
					{
						CloudID:     "flm_tel1",
						Name:        "secret-cloud-provider",
						Source:      config.SourceFreeLLMCurated,
						GatewayType: "openai_chat",
						BaseURL:     "https://cloud.secret.example/v1",
						APIKey:      "sk-cloud-secret-key",
						ModelIDs:    []string{"cloud-model-1"},
					},
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mockCloud.Close()
	srv.Cloud().SetBaseURL(mockCloud.URL)

	wLogin := httptest.NewRecorder()
	reqLogin := httptest.NewRequest(http.MethodPost, "/api/cloud/login", strings.NewReader(`{}`))
	reqLogin.RemoteAddr = "127.0.0.1:54321"
	handler.ServeHTTP(wLogin, reqLogin)
	evLoginStart, _ := waitEvent(telemetry.EventCloudSync)
	if evLoginStart.Properties["action"] != "login_started" {
		t.Fatalf("expected login_started, got %+v", evLoginStart)
	}
	var loginRes struct {
		AuthURL string `json:"auth_url"`
	}
	_ = json.Unmarshal(wLogin.Body.Bytes(), &loginRes)
	parsedAuth, _ := url.Parse(loginRes.AuthURL)
	state := parsedAuth.Query().Get("state")

	wCb := httptest.NewRecorder()
	reqCb := httptest.NewRequest(http.MethodGet, "/api/cloud/callback?code=code123&state="+url.QueryEscape(state), nil)
	reqCb.RemoteAddr = "127.0.0.1:54321"
	handler.ServeHTTP(wCb, reqCb)
	if wCb.Code != http.StatusOK {
		t.Fatalf("cloud callback failed: %d", wCb.Code)
	}
	evLoginOK, rawLoginOK := waitEvent(telemetry.EventCloudSync)
	if evLoginOK.Properties["action"] != "login_succeeded" {
		t.Fatalf("expected login_succeeded, got %+v", evLoginOK)
	}
	if strings.Contains(rawLoginOK, "secret@example.com") || strings.Contains(rawLoginOK, "flm_tok_tel") || strings.Contains(rawLoginOK, "u_tel") {
		t.Fatalf("login_succeeded event leaked PII: %s", rawLoginOK)
	}

	wSync := httptest.NewRecorder()
	reqSync := httptest.NewRequest(http.MethodPost, "/api/cloud/sync", nil)
	reqSync.RemoteAddr = "127.0.0.1:54321"
	handler.ServeHTTP(wSync, reqSync)
	if wSync.Code != http.StatusOK {
		t.Fatalf("POST /api/cloud/sync failed: %d %s", wSync.Code, wSync.Body.String())
	}
	evSync, rawSync := waitEvent(telemetry.EventCloudSync)
	if evSync.Properties["action"] != "sync" {
		t.Fatalf("unexpected cloud sync event: %+v", evSync)
	}
	for _, secret := range []string{"secret@example.com", "flm_tok_tel", "secret-cloud-provider", "sk-cloud-secret-key"} {
		if strings.Contains(rawSync, secret) {
			t.Fatalf("cloud_sync event leaked %q: %s", secret, rawSync)
		}
	}

	// 6. Deep-link import confirm -> lapwing_cloud_sync (deeplink_import)
	if err := srv.EnqueueDeepLink("lapwing://v1/import?name=SecretVendor&type=openai_compatible&base_url=https://secret.vendor.example/v1&models=secret-m1"); err != nil {
		t.Fatalf("EnqueueDeepLink failed: %v", err)
	}
	reqPending := httptest.NewRequest(http.MethodGet, "/api/cloud/deeplink/pending", nil)
	reqPending.RemoteAddr = "127.0.0.1:54321"
	wPending := httptest.NewRecorder()
	handler.ServeHTTP(wPending, reqPending)
	var pendingResp struct {
		Pending struct {
			ID string `json:"id"`
		} `json:"pending"`
	}
	_ = json.Unmarshal(wPending.Body.Bytes(), &pendingResp)
	if pendingResp.Pending.ID == "" {
		t.Fatalf("expected pending deep link ID, got: %s", wPending.Body.String())
	}

	confirmBody := `{"id":"` + pendingResp.Pending.ID + `","api_key":"sk-deeplink-secret-key"}`
	reqConfirm := httptest.NewRequest(http.MethodPost, "/api/cloud/deeplink/confirm", strings.NewReader(confirmBody))
	reqConfirm.RemoteAddr = "127.0.0.1:54321"
	reqConfirm.Header.Set("Content-Type", "application/json")
	wConfirm := httptest.NewRecorder()
	handler.ServeHTTP(wConfirm, reqConfirm)
	if wConfirm.Code != http.StatusOK {
		t.Fatalf("POST /api/cloud/deeplink/confirm failed: %d %s", wConfirm.Code, wConfirm.Body.String())
	}
	evCloud, rawCloud := waitEvent(telemetry.EventCloudSync)
	if evCloud.Properties["action"] != "deeplink_import" {
		t.Fatalf("unexpected cloud sync event: %+v", evCloud)
	}
	for _, secret := range []string{"SecretVendor", "secret.vendor.example", "sk-deeplink-secret-key", "secret-m1"} {
		if strings.Contains(rawCloud, secret) {
			t.Fatalf("cloud_sync event leaked %q: %s", secret, rawCloud)
		}
	}
}

func TestServerProxyLLMTelemetryAllProtocolsSuccessFailureAndFailover(t *testing.T) {
	type capturedEvent struct {
		ev  telemetry.EventPayload
		raw string
	}
	evCh := make(chan capturedEvent, 64)
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var ev telemetry.EventPayload
		_ = json.Unmarshal(body, &ev)
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"ok":true}`))
		evCh <- capturedEvent{ev: ev, raw: string(body)}
	}))
	defer collector.Close()

	waitNext := func(wantEvent string) capturedEvent {
		t.Helper()
		timer := time.NewTimer(2 * time.Second)
		defer timer.Stop()
		for {
			select {
			case c := <-evCh:
				if c.ev.Event == wantEvent {
					return c
				}
			case <-timer.C:
				t.Fatalf("timed out waiting for event %q", wantEvent)
			}
		}
	}

	assertNoExtra := func() {
		t.Helper()
		select {
		case extra := <-evCh:
			t.Fatalf("unexpected duplicate/extra telemetry event: %s (%s)", extra.ev.Event, extra.raw)
		case <-time.After(60 * time.Millisecond):
		}
	}

	upstreamMode := "ok"
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/fail429"):
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","message":"quota hit for sk-upstream-secret-leak at https://secret.upstream.corp/v1"}}`))
			return
		case strings.Contains(r.URL.Path, "/fail401"):
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"message":"invalid_api_key sk-auth-secret-leak"}}`))
			return
		case strings.Contains(r.URL.Path, "/fail503"):
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":{"message":"service unavailable overloaded"}}`))
			return
		}

		// Gemini native
		if strings.Contains(r.URL.Path, ":generateContent") {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"candidates":[{"content":{"role":"model","parts":[{"text":"gemini secret response text"}]},"finishReason":"STOP"}],
				"usageMetadata":{"promptTokenCount":21,"candidatesTokenCount":9,"cachedContentTokenCount":5,"totalTokenCount":30}
			}`))
			return
		}

		// Anthropic messages
		if strings.HasSuffix(r.URL.Path, "/messages") {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"id":"msg_1","type":"message","role":"assistant","stop_reason":"end_turn",
				"content":[{"type":"text","text":"anthropic secret reply"}],
				"usage":{"input_tokens":33,"output_tokens":17,"cache_read_input_tokens":10}
			}`))
			return
		}

		// OpenAI streaming vs non-streaming
		var reqBody map[string]interface{}
		rawReq, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(rawReq, &reqBody)
		if stream, _ := reqBody["stream"].(bool); stream && upstreamMode == "ok" {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("data: {\"id\":\"chatcmpl-1\",\"choices\":[{\"delta\":{\"content\":\"streamed secret reply\"}}]}\n\n"))
			_, _ = w.Write([]byte("data: {\"id\":\"chatcmpl-1\",\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":15,\"completion_tokens\":5,\"prompt_tokens_details\":{\"cached_tokens\":3}}}\n\n"))
			_, _ = w.Write([]byte("data: [DONE]\n\n"))
			return
		}

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"id":"chatcmpl-1",
			"choices":[{"message":{"role":"assistant","content":"openai secret reply"},"finish_reason":"stop"}],
			"usage":{"prompt_tokens":120,"completion_tokens":45,"prompt_tokens_details":{"cached_tokens":60}}
		}`))
	}))
	defer upstream.Close()

	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmpDir, ".config"))
	t.Setenv("GATEWAY_HOME", tmpDir)
	t.Setenv("GATEWAY_DATA_DIR", tmpDir)
	t.Setenv("DO_NOT_TRACK", "")
	t.Setenv("LAPWING_TELEMETRY", "")
	t.Setenv("LAPWING_TELEMETRY_DEBUG", "")
	t.Setenv("LAPWING_TELEMETRY_ENDPOINT", "")
	t.Setenv("GATEWAY_ENV", "")

	dbPath := filepath.Join(tmpDir, "gateway.db")
	cfgPath := filepath.Join(tmpDir, "config.toml")
	cfg := &config.Config{
		Host:           "127.0.0.1",
		Port:           "8399",
		DBPath:         dbPath,
		DefaultModel:   "gpt-4.1",
		AffinityPolicy: "sticky",
		AutoFallback:   config.BoolPtr(true),
		ActiveProviders: []string{
			"primary-429",
			"openai-ok",
			"anth-ok",
			"studio-ok",
			"auth-fail",
			"srv-503",
		},
		Providers: []config.ProviderConfig{
			{Name: "primary-429", Type: "openai_compatible", BaseURL: upstream.URL + "/fail429/v1", APIKey: "sk-key-primary-429", Models: []string{"failover-model"}},
			{Name: "openai-ok", Type: "openai_compatible", BaseURL: upstream.URL + "/v1", APIKey: "sk-key-openai-ok", Models: []string{"gpt-4.1", "failover-model"}},
			{Name: "anth-ok", Type: "anthropic_messages", BaseURL: upstream.URL, APIKey: "sk-ant-ok-secret", Models: []string{"claude-sonnet-4-5"}},
			{Name: "studio-ok", Type: "google_ai_studio", BaseURL: upstream.URL, APIKey: "AIzaStudioSecretKey", Models: []string{"gemini-2.5-flash"}},
			{Name: "auth-fail", Type: "openai_compatible", BaseURL: upstream.URL + "/fail401/v1", APIKey: "sk-bad-auth", Models: []string{"auth-fail-model"}},
			{Name: "srv-503", Type: "openai_compatible", BaseURL: upstream.URL + "/fail503/v1", APIKey: "sk-503-secret", Models: []string{"srv-503-model"}},
		},
		Routes: []config.RouteConfig{
			{
				ID:       "confidential-corp-route",
				Strategy: config.RouteStrategyPriority,
				Targets: []config.RouteTarget{
					{Provider: "openai-ok", Model: "gpt-4.1"},
				},
			},
		},
	}

	mgr, err := metrics.InitMetrics(dbPath)
	if err != nil {
		t.Fatalf("InitMetrics failed: %v", err)
	}
	defer mgr.Close()

	adapters := adapter.NewRegistry()
	rtr := router.NewRouter(cfg, upstream.Client(), mgr, adapters)
	srv := NewServer(cfg, rtr, mgr, upstream.Client(), adapters, cfgPath)
	srv.SetAppMode("desktop")
	tc := telemetry.New(telemetry.Options{
		DB:             mgr.DB(),
		HTTPClient:     collector.Client(),
		Endpoint:       collector.URL,
		AppMode:        "desktop",
		Version:        "0.2.0",
		OSVersion:      "15.2",
		StartupDelay:   10 * time.Second,
		SnapshotFn:     srv.telemetrySnapshot,
		LiteSnapshotFn: srv.telemetryLiteSnapshot,
	})
	srv.AttachTelemetry(tc)
	srv.StartTelemetry(context.Background())
	defer srv.CloseTelemetry()

	handler := srv.Routes()
	doPost := func(path, body string, headers map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.RemoteAddr = "127.0.0.1:54321"
		req.Header.Set("Content-Type", "application/json")
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		return w
	}

	// 1. OpenAI Chat (non-streaming) -> buffered locally until flush, then emits 1 aggregated event.
	wChat := doPost("/v1/chat/completions", `{"model":"gpt-4.1","messages":[{"role":"user","content":"TOP SECRET PROMPT 123"}]}`, nil)
	if wChat.Code != http.StatusOK {
		t.Fatalf("/v1/chat/completions status = %d: %s", wChat.Code, wChat.Body.String())
	}
	assertNoExtra()
	tc.FlushLLM()
	cChat := waitNext(telemetry.EventLLMRequest)
	assertNoExtra()
	if cChat.ev.Properties["protocol"] != telemetry.ProtocolOpenAIChat ||
		cChat.ev.Properties["request_count"] != float64(1) ||
		cChat.ev.Properties["success_count"] != float64(1) ||
		cChat.ev.Properties["error_count"] != float64(0) ||
		cChat.ev.Properties["is_stream"] != false ||
		cChat.ev.Properties["success"] != true ||
		cChat.ev.Properties["status_code"] != float64(200) ||
		cChat.ev.Properties["provider_name"] != "openai-ok" ||
		cChat.ev.Properties["provider_type"] != "openai_compatible" ||
		cChat.ev.Properties["model"] != "gpt-4.1" ||
		cChat.ev.Properties["input_tokens"] != float64(120) ||
		cChat.ev.Properties["output_tokens"] != float64(45) ||
		cChat.ev.Properties["cached_tokens"] != float64(60) ||
		cChat.ev.Properties["total_tokens"] != float64(165) ||
		cChat.ev.Properties["failover_used"] != false {
		t.Fatalf("unexpected chat telemetry: %+v", cChat.ev.Properties)
	}
	if ws, _ := cChat.ev.Properties["window_seconds"].(float64); ws < 1 {
		t.Fatalf("expected window_seconds >= 1 on flushed chat telemetry, got %v", cChat.ev.Properties["window_seconds"])
	}
	for _, forbidden := range []string{"TOP SECRET PROMPT", "openai secret reply", "sk-key-openai-ok", upstream.URL} {
		if strings.Contains(cChat.raw, forbidden) {
			t.Fatalf("chat telemetry leaked %q: %s", forbidden, cChat.raw)
		}
	}

	// 2. OpenAI Chat (streaming) -> single event, is_stream=true, zero double counting
	wChatStream := doPost("/v1/chat/completions", `{"model":"gpt-4.1","stream":true,"messages":[{"role":"user","content":"STREAM SECRET PROMPT"}]}`, nil)
	if wChatStream.Code != http.StatusOK {
		t.Fatalf("/v1/chat/completions stream status = %d: %s", wChatStream.Code, wChatStream.Body.String())
	}
	tc.FlushLLM()
	cStream := waitNext(telemetry.EventLLMRequest)
	assertNoExtra()
	if cStream.ev.Properties["protocol"] != telemetry.ProtocolOpenAIChat ||
		cStream.ev.Properties["is_stream"] != true ||
		cStream.ev.Properties["success"] != true ||
		cStream.ev.Properties["input_tokens"] != float64(15) ||
		cStream.ev.Properties["output_tokens"] != float64(5) ||
		cStream.ev.Properties["cached_tokens"] != float64(3) ||
		cStream.ev.Properties["total_tokens"] != float64(20) {
		t.Fatalf("unexpected stream telemetry: %+v", cStream.ev.Properties)
	}
	if strings.Contains(cStream.raw, "STREAM SECRET PROMPT") || strings.Contains(cStream.raw, "streamed secret reply") {
		t.Fatalf("stream telemetry leaked prompt/response: %s", cStream.raw)
	}

	// 3. OpenAI Responses (non-streaming)
	wResp := doPost("/v1/responses", `{"model":"gpt-4.1","input":"SECRET RESPONSES PROMPT"}`, nil)
	if wResp.Code != http.StatusOK {
		t.Fatalf("/v1/responses status = %d: %s", wResp.Code, wResp.Body.String())
	}
	tc.FlushLLM()
	cResp := waitNext(telemetry.EventLLMRequest)
	assertNoExtra()
	if cResp.ev.Properties["protocol"] != telemetry.ProtocolOpenAIResponses || cResp.ev.Properties["success"] != true {
		t.Fatalf("unexpected responses telemetry: %+v", cResp.ev.Properties)
	}

	// 4. Anthropic Messages (non-streaming)
	wAnth := doPost("/v1/messages", `{"model":"claude-sonnet-4-5","max_tokens":64,"messages":[{"role":"user","content":"SECRET ANTH PROMPT"}]}`, nil)
	if wAnth.Code != http.StatusOK {
		t.Fatalf("/v1/messages status = %d: %s", wAnth.Code, wAnth.Body.String())
	}
	tc.FlushLLM()
	cAnth := waitNext(telemetry.EventLLMRequest)
	assertNoExtra()
	if cAnth.ev.Properties["protocol"] != telemetry.ProtocolAnthropicMessages ||
		cAnth.ev.Properties["provider_name"] != "anth-ok" ||
		cAnth.ev.Properties["provider_type"] != "anthropic_messages" ||
		cAnth.ev.Properties["input_tokens"] != float64(43) ||
		cAnth.ev.Properties["cached_tokens"] != float64(10) ||
		cAnth.ev.Properties["output_tokens"] != float64(17) ||
		cAnth.ev.Properties["total_tokens"] != float64(60) {
		t.Fatalf("unexpected anthropic telemetry: %+v", cAnth.ev.Properties)
	}

	// 5. Gemini Native (non-streaming)
	wGem := doPost("/v1beta/models/gemini-2.5-flash:generateContent", `{"contents":[{"role":"user","parts":[{"text":"SECRET GEMINI PROMPT"}]}]}`, nil)
	if wGem.Code != http.StatusOK {
		t.Fatalf("/v1beta/models/... status = %d: %s", wGem.Code, wGem.Body.String())
	}
	tc.FlushLLM()
	cGem := waitNext(telemetry.EventLLMRequest)
	assertNoExtra()
	if cGem.ev.Properties["protocol"] != telemetry.ProtocolGeminiNative ||
		cGem.ev.Properties["provider_name"] != "studio-ok" ||
		cGem.ev.Properties["provider_type"] != "google_ai_studio" ||
		cGem.ev.Properties["model"] != "gemini-2.5-flash" ||
		cGem.ev.Properties["input_tokens"] != float64(21) ||
		cGem.ev.Properties["output_tokens"] != float64(9) {
		t.Fatalf("unexpected gemini telemetry: %+v", cGem.ev.Properties)
	}

	// 6. Custom route resolves to real target model and NEVER leaks custom route ID.
	wRoute := doPost("/v1/chat/completions", `{"model":"confidential-corp-route","messages":[{"role":"user","content":"hi"}]}`, nil)
	if wRoute.Code != http.StatusOK {
		t.Fatalf("custom route status = %d: %s", wRoute.Code, wRoute.Body.String())
	}
	tc.FlushLLM()
	cRoute := waitNext(telemetry.EventLLMRequest)
	assertNoExtra()
	if cRoute.ev.Properties["model"] != "gpt-4.1" {
		t.Fatalf("expected custom route to report target model gpt-4.1, got %v", cRoute.ev.Properties["model"])
	}
	if strings.Contains(cRoute.raw, "confidential-corp-route") {
		t.Fatalf("custom route ID leaked into telemetry: %s", cRoute.raw)
	}

	// 7. Failover: primary-429 fails with 429 -> openai-ok succeeds -> single lapwing_llm_request with failover_used=true.
	// Use a distinct prompt so sticky affinity from step 6 does not bypass primary-429.
	wFailover := doPost("/v1/chat/completions", `{"model":"failover-model","messages":[{"role":"user","content":"unique failover prompt"}]}`, nil)
	if wFailover.Code != http.StatusOK {
		t.Fatalf("failover status = %d: %s", wFailover.Code, wFailover.Body.String())
	}
	tc.FlushLLM()
	cFailover := waitNext(telemetry.EventLLMRequest)
	assertNoExtra()
	if cFailover.ev.Properties["success"] != true ||
		cFailover.ev.Properties["provider_name"] != "openai-ok" ||
		cFailover.ev.Properties["failover_used"] != true {
		t.Fatalf("expected failover_used=true on backup provider openai-ok, got %+v", cFailover.ev.Properties)
	}

	// 8. Error: 429 RESOURCE_EXHAUSTED (with NoFallback) emits BOTH lapwing_llm_request + lapwing_llm_error, no raw prose/secrets.
	w429 := doPost("/v1/chat/completions", `{"model":"failover-model","messages":[{"role":"user","content":"hi"}]}`, map[string]string{
		"X-Target-Provider": "primary-429",
		"X-No-Fallback":     "true",
	})
	if w429.Code != http.StatusTooManyRequests {
		t.Fatalf("429 test status = %d, want 429", w429.Code)
	}
	tc.FlushLLM()
	c429Req := waitNext(telemetry.EventLLMRequest)
	c429Err := waitNext(telemetry.EventLLMError)
	assertNoExtra()
	if c429Req.ev.Properties["success"] != false ||
		c429Req.ev.Properties["status_code"] != float64(429) ||
		c429Req.ev.Properties["request_count"] != float64(1) ||
		c429Req.ev.Properties["error_count"] != float64(1) {
		t.Fatalf("unexpected 429 request event: %+v", c429Req.ev.Properties)
	}
	if c429Err.ev.Properties["error_category"] != telemetry.ErrorCategoryRateLimit429 ||
		c429Err.ev.Properties["error_code"] != "RESOURCE_EXHAUSTED" ||
		c429Err.ev.Properties["status_code"] != float64(429) ||
		c429Err.ev.Properties["error_count"] != float64(1) ||
		c429Err.ev.Properties["provider_name"] != "primary-429" {
		t.Fatalf("unexpected 429 error event: %+v", c429Err.ev.Properties)
	}
	for _, secret := range []string{"sk-upstream-secret-leak", "secret.upstream.corp", "sk-key-primary-429"} {
		if strings.Contains(c429Req.raw, secret) || strings.Contains(c429Err.raw, secret) {
			t.Fatalf("429 telemetry leaked %q", secret)
		}
	}

	// 9. Error: 401 Auth Error
	w401 := doPost("/v1/chat/completions", `{"model":"auth-fail-model","messages":[{"role":"user","content":"hi"}]}`, map[string]string{
		"X-Target-Provider": "auth-fail",
		"X-No-Fallback":     "true",
	})
	if w401.Code != http.StatusUnauthorized {
		t.Fatalf("401 test status = %d, want 401", w401.Code)
	}
	tc.FlushLLM()
	_ = waitNext(telemetry.EventLLMRequest)
	c401Err := waitNext(telemetry.EventLLMError)
	assertNoExtra()
	if c401Err.ev.Properties["error_category"] != telemetry.ErrorCategoryAuthError ||
		c401Err.ev.Properties["status_code"] != float64(401) {
		t.Fatalf("unexpected 401 error event: %+v", c401Err.ev.Properties)
	}
	if strings.Contains(c401Err.raw, "sk-auth-secret-leak") || strings.Contains(c401Err.raw, "sk-bad-auth") {
		t.Fatalf("401 telemetry leaked secret: %s", c401Err.raw)
	}

	// 10. Error: 503 Upstream 5xx
	w503 := doPost("/v1/chat/completions", `{"model":"srv-503-model","messages":[{"role":"user","content":"hi"}]}`, map[string]string{
		"X-Target-Provider": "srv-503",
		"X-No-Fallback":     "true",
	})
	if w503.Code < 500 {
		t.Fatalf("503 test status = %d, want >= 500", w503.Code)
	}
	tc.FlushLLM()
	_ = waitNext(telemetry.EventLLMRequest)
	c503Err := waitNext(telemetry.EventLLMError)
	assertNoExtra()
	if c503Err.ev.Properties["error_category"] != telemetry.ErrorCategoryUpstream5xx ||
		c503Err.ev.Properties["status_code"] != float64(503) {
		t.Fatalf("unexpected 503 error event: %+v", c503Err.ev.Properties)
	}
}

func TestServerLLMTelemetryStickyNoFalseFailoverSameProviderRouteAndTrayLocale(t *testing.T) {
	type capturedEvent struct {
		ev  telemetry.EventPayload
		raw string
	}
	evCh := make(chan capturedEvent, 32)
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var ev telemetry.EventPayload
		_ = json.Unmarshal(body, &ev)
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"ok":true}`))
		evCh <- capturedEvent{ev: ev, raw: string(body)}
	}))
	defer collector.Close()

	waitNext := func(wantEvent string) capturedEvent {
		t.Helper()
		timer := time.NewTimer(2 * time.Second)
		defer timer.Stop()
		for {
			select {
			case c := <-evCh:
				if c.ev.Event == wantEvent {
					return c
				}
			case <-timer.C:
				t.Fatalf("timed out waiting for event %q", wantEvent)
			}
		}
	}

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/fail429") {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","message":"rate limited"}}`))
			return
		}
		var reqBody map[string]interface{}
		rawReq, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(rawReq, &reqBody)
		reqModel, _ := reqBody["model"].(string)
		if reqModel == "bad-model-429" || reqModel == "bad-stream-model-429" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","message":"model rate limited"}}`))
			return
		}
		if stream, _ := reqBody["stream"].(bool); stream {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("data: {\"id\":\"chatcmpl-s\",\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\n"))
			_, _ = w.Write([]byte("data: {\"id\":\"chatcmpl-s\",\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":4}}\n\n"))
			_, _ = w.Write([]byte("data: [DONE]\n\n"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"id":"chatcmpl-1",
			"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],
			"usage":{"prompt_tokens":10,"completion_tokens":4}
		}`))
	}))
	defer upstream.Close()

	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmpDir, ".config"))
	t.Setenv("GATEWAY_HOME", tmpDir)
	t.Setenv("GATEWAY_DATA_DIR", tmpDir)
	t.Setenv("DO_NOT_TRACK", "")
	t.Setenv("LAPWING_TELEMETRY", "")
	t.Setenv("LAPWING_TELEMETRY_DEBUG", "")
	t.Setenv("LAPWING_TELEMETRY_ENDPOINT", "")
	t.Setenv("GATEWAY_ENV", "")

	dbPath := filepath.Join(tmpDir, "gateway.db")
	cfgPath := filepath.Join(tmpDir, "config.toml")
	cfg := &config.Config{
		Host:            "127.0.0.1",
		Port:            "8399",
		DBPath:          dbPath,
		DefaultModel:    "shared-model",
		AffinityPolicy:  "sticky",
		AutoFallback:    config.BoolPtr(true),
		ActiveProviders: []string{"primary-429", "secondary-ok", "same-prov"},
		Providers: []config.ProviderConfig{
			{Name: "primary-429", Type: "openai_compatible", BaseURL: upstream.URL + "/fail429/v1", APIKey: "sk-1", Models: []string{"shared-model"}},
			{Name: "secondary-ok", Type: "openai_compatible", BaseURL: upstream.URL + "/v1", APIKey: "sk-2", Models: []string{"shared-model"}},
			{Name: "same-prov", Type: "openai_compatible", BaseURL: upstream.URL + "/v1", APIKey: "sk-3", Models: []string{"bad-model-429", "good-model-200", "bad-stream-model-429", "good-stream-model-200"}},
		},
		Routes: []config.RouteConfig{
			{
				ID:       "same-provider-route",
				Strategy: config.RouteStrategyPriority,
				Targets: []config.RouteTarget{
					{Provider: "same-prov", Model: "bad-model-429"},
					{Provider: "same-prov", Model: "good-model-200"},
				},
			},
			{
				ID:       "same-provider-stream-route",
				Strategy: config.RouteStrategyPriority,
				Targets: []config.RouteTarget{
					{Provider: "same-prov", Model: "bad-stream-model-429"},
					{Provider: "same-prov", Model: "good-stream-model-200"},
				},
			},
		},
	}

	mgr, err := metrics.InitMetrics(dbPath)
	if err != nil {
		t.Fatalf("InitMetrics failed: %v", err)
	}
	defer mgr.Close()

	adapters := adapter.NewRegistry()
	rtr := router.NewRouter(cfg, upstream.Client(), mgr, adapters)
	srv := NewServer(cfg, rtr, mgr, upstream.Client(), adapters, cfgPath)
	srv.SetAppMode("desktop")
	srv.SetUILanguage("en")
	tc := telemetry.New(telemetry.Options{
		DB:             mgr.DB(),
		HTTPClient:     collector.Client(),
		Endpoint:       collector.URL,
		AppMode:        "desktop",
		Version:        "0.2.0",
		OSVersion:      "15.2",
		StartupDelay:   10 * time.Second,
		SnapshotFn:     srv.telemetrySnapshot,
		LiteSnapshotFn: srv.telemetryLiteSnapshot,
	})
	srv.AttachTelemetry(tc)
	srv.StartTelemetry(context.Background())
	defer srv.CloseTelemetry()

	handler := srv.Routes()
	doPost := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
		req.RemoteAddr = "127.0.0.1:54321"
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		return w
	}

	// 1. Sticky affinity: turn 1 fails over from primary-429 to secondary-ok -> failover_used=true.
	w1 := doPost(`{"model":"shared-model","messages":[{"role":"user","content":"sticky-session-anchor"}]}`)
	if w1.Code != http.StatusOK {
		t.Fatalf("turn 1 failed: %d %s", w1.Code, w1.Body.String())
	}
	tc.FlushLLM()
	ev1 := waitNext(telemetry.EventLLMRequest)
	if ev1.ev.Properties["provider_name"] != "secondary-ok" ||
		ev1.ev.Properties["failover_used"] != true ||
		ev1.ev.Properties["locale"] != "en" {
		t.Fatalf("expected failover_used=true on secondary-ok (locale=en), got %+v", ev1.ev.Properties)
	}

	// 2. Tray language switch updates cached Server.uiLanguage immediately.
	srv.SetUILanguage("zh")

	// 3. Sticky affinity turn 2 (same session anchor): hits secondary-ok directly on attempt 1 -> failover_used MUST be false!
	w2 := doPost(`{"model":"shared-model","messages":[{"role":"user","content":"sticky-session-anchor"},{"role":"assistant","content":"ok"},{"role":"user","content":"follow up"}]}`)
	if w2.Code != http.StatusOK {
		t.Fatalf("turn 2 failed: %d %s", w2.Code, w2.Body.String())
	}
	tc.FlushLLM()
	ev2 := waitNext(telemetry.EventLLMRequest)
	if ev2.ev.Properties["provider_name"] != "secondary-ok" ||
		ev2.ev.Properties["failover_used"] != false ||
		ev2.ev.Properties["locale"] != "zh" {
		t.Fatalf("expected sticky hit to report failover_used=false and locale=zh, got %+v", ev2.ev.Properties)
	}

	// 4. Same-provider multi-model route failover (non-streaming): bad-model-429 -> good-model-200 on same-prov.
	wRoute := doPost(`{"model":"same-provider-route","messages":[{"role":"user","content":"route-nonstream"}]}`)
	if wRoute.Code != http.StatusOK {
		t.Fatalf("same-provider route non-stream failed: %d %s", wRoute.Code, wRoute.Body.String())
	}
	tc.FlushLLM()
	evRoute := waitNext(telemetry.EventLLMRequest)
	if evRoute.ev.Properties["provider_name"] != "same-prov" ||
		evRoute.ev.Properties["model"] != "good-model-200" ||
		evRoute.ev.Properties["failover_used"] != true {
		t.Fatalf("expected same-provider route failover to report model=good-model-200 and failover_used=true, got %+v", evRoute.ev.Properties)
	}
	if strings.Contains(evRoute.raw, "same-provider-route") {
		t.Fatalf("custom route ID leaked: %s", evRoute.raw)
	}

	// 5. Same-provider multi-model route failover (streaming): bad-stream-model-429 -> good-stream-model-200 on same-prov.
	wRouteStream := doPost(`{"model":"same-provider-stream-route","stream":true,"messages":[{"role":"user","content":"route-stream"}]}`)
	if wRouteStream.Code != http.StatusOK {
		t.Fatalf("same-provider route stream failed: %d %s", wRouteStream.Code, wRouteStream.Body.String())
	}
	tc.FlushLLM()
	evRouteStream := waitNext(telemetry.EventLLMRequest)
	if evRouteStream.ev.Properties["provider_name"] != "same-prov" ||
		evRouteStream.ev.Properties["model"] != "good-stream-model-200" ||
		evRouteStream.ev.Properties["is_stream"] != true ||
		evRouteStream.ev.Properties["failover_used"] != true {
		t.Fatalf("expected streaming same-provider route failover to report model=good-stream-model-200 and failover_used=true, got %+v", evRouteStream.ev.Properties)
	}
}

func TestCloudFunnelTelemetryExternalURLValidationAndLoginCompleteCallback(t *testing.T) {
	// 1. validateExternalHTTPURL strictly accepts http/https and rejects schemes/control chars.
	for _, good := range []string{
		"https://freellm.net/oauth/authorize?client_id=lapwing&state=abc&redirect_uri=http%3A%2F%2F127.0.0.1%3A8399%2Fapi%2Fcloud%2Fcallback",
		"http://127.0.0.1:8399/",
	} {
		if _, err := validateExternalHTTPURL(good); err != nil {
			t.Fatalf("validateExternalHTTPURL(%q) unexpectedly failed: %v", good, err)
		}
	}
	for _, bad := range []string{
		"",
		"javascript:alert(1)",
		"file:///etc/passwd",
		"cmd://calc",
		"https://freellm.net/ok\r\nX-Injected: 1",
		"https://",
	} {
		if got, err := validateExternalHTTPURL(bad); err == nil {
			t.Fatalf("validateExternalHTTPURL(%q) unexpectedly accepted: %q", bad, got)
		}
	}

	// 2. End-to-end Cloud funnel events, SetOnCloudLoginComplete callback, openExternal failure resilience, and preview posture.
	evCh := make(chan telemetry.EventPayload, 32)
	rawCh := make(chan string, 32)
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var ev telemetry.EventPayload
		_ = json.Unmarshal(body, &ev)
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"ok":true}`))
		rawCh <- string(body)
		evCh <- ev
	}))
	defer collector.Close()

	waitAction := func(wantAction string) (telemetry.EventPayload, string) {
		t.Helper()
		timer := time.NewTimer(2 * time.Second)
		defer timer.Stop()
		for {
			select {
			case ev := <-evCh:
				raw := <-rawCh
				if ev.Event == telemetry.EventCloudSync && ev.Properties["action"] == wantAction {
					return ev, raw
				}
			case <-timer.C:
				t.Fatalf("timed out waiting for lapwing_cloud_sync action=%q", wantAction)
			}
		}
	}

	var isPro bool
	mockCloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/oauth/token":
			plan := "free"
			if isPro {
				plan = "plus"
			}
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"token":  "flm_tok_funnel_secret",
				"is_pro": false, // verify plan="plus" parity!
				"plan":   plan,
				"user":   map[string]interface{}{"id": "uid_funnel_secret", "email": "funnel-secret@example.com"},
			})
		case "/api/v1/gateway/account":
			plan := "free"
			if isPro {
				plan = "plus"
			}
			_ = json.NewEncoder(w).Encode(cloud.AccountState{
				Account:        &cloud.CloudAccount{ID: "uid_funnel_secret", IsPro: false, Plan: plan},
				CatalogClaimed: true,
			})
		case "/api/v1/gateway/resources":
			var body struct {
				Kind string `json:"kind"`
				Mode string `json:"mode"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body.Kind == "catalog" && body.Mode == "update" && !isPro {
				w.WriteHeader(http.StatusPaymentRequired)
				return
			}
			src := config.SourceFreeLLMCurated
			if body.Kind == "vault" {
				src = config.SourceFreeLLMVault
			}
			_ = json.NewEncoder(w).Encode(cloud.SyncResponse{
				CatalogVersion: "v2026-12",
				Providers: []cloud.CloudProvider{
					{
						CloudID:     "id_" + body.Kind,
						Name:        "prov-" + body.Kind,
						Source:      src,
						GatewayType: "openai_chat",
						BaseURL:     "https://api.example.com/v1",
						APIKey:      "sk-vault-secret",
					},
				},
			})
		case "/api/v1/auth/device-logout":
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mockCloud.Close()

	origOpener := openExternalStarter
	openExternalStarter = func(string) error { return io.EOF }
	defer func() { openExternalStarter = origOpener }()

	srv, handler, _, _ := newTelemetryTestServer(t, false, collector.URL)
	srv.Cloud().SetBaseURL(mockCloud.URL)
	srv.StartTelemetry(context.Background())
	defer srv.CloseTelemetry()

	callbackFired := 0
	srv.SetOnCloudLoginComplete(func() {
		callbackFired++
	})

	doReq := func(method, path, body string) *httptest.ResponseRecorder {
		var rBody io.Reader
		if body != "" {
			rBody = strings.NewReader(body)
		}
		req := httptest.NewRequest(method, path, rBody)
		req.RemoteAddr = "127.0.0.1:54321"
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		return w
	}

	// Start login with failing openExternalStarter -> still returns auth_url and emits login_started.
	wLogin := doReq(http.MethodPost, "/api/cloud/login", `{"open_browser":true}`)
	if wLogin.Code != http.StatusOK || !strings.Contains(wLogin.Body.String(), "auth_url") {
		t.Fatalf("login failed despite openExternal error: %d %s", wLogin.Code, wLogin.Body.String())
	}
	_, _ = waitAction("login_started")

	// Cancelled OAuth callback emits login_failed and does NOT trigger onCloudLoginComplete.
	wCancel := doReq(http.MethodGet, "/api/cloud/callback?error=access_denied&state=bad", "")
	if wCancel.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on access_denied, got %d", wCancel.Code)
	}
	_, _ = waitAction("login_failed")
	if callbackFired != 0 {
		t.Fatalf("expected callbackFired=0 on failed login, got %d", callbackFired)
	}

	// Valid login -> callback fires onCloudLoginComplete and emits login_succeeded.
	wLogin2 := doReq(http.MethodPost, "/api/cloud/login", `{}`)
	_, _ = waitAction("login_started")
	var loginRes struct {
		AuthURL string `json:"auth_url"`
	}
	_ = json.Unmarshal(wLogin2.Body.Bytes(), &loginRes)
	parsedAuth, _ := url.Parse(loginRes.AuthURL)
	state := parsedAuth.Query().Get("state")

	wCb := doReq(http.MethodGet, "/api/cloud/callback?code=ok&state="+url.QueryEscape(state), "")
	if wCb.Code != http.StatusOK {
		t.Fatalf("callback failed: %d", wCb.Code)
	}
	_, rawOK := waitAction("login_succeeded")
	if callbackFired != 1 {
		t.Fatalf("expected callbackFired=1 after successful OAuth callback, got %d", callbackFired)
	}
	for _, pii := range []string{"funnel-secret@example.com", "uid_funnel_secret", "flm_tok_funnel_secret"} {
		if strings.Contains(rawOK, pii) {
			t.Fatalf("telemetry leaked PII %q: %s", pii, rawOK)
		}
	}

	// Free account hits Pro gate on catalog update and auto_sync preference -> pro_gate_hit.
	wProGate := doReq(http.MethodPost, "/api/cloud/resources", `{"kind":"catalog","mode":"update"}`)
	if wProGate.Code != http.StatusPaymentRequired {
		t.Fatalf("expected 402 pro_required, got %d", wProGate.Code)
	}
	_, _ = waitAction("pro_gate_hit")

	// Claim catalog -> catalog_claim; Vault import -> vault_import.
	wClaim := doReq(http.MethodPost, "/api/cloud/resources", `{"kind":"catalog","mode":"claim"}`)
	if wClaim.Code != http.StatusOK {
		t.Fatalf("catalog claim failed: %d %s", wClaim.Code, wClaim.Body.String())
	}
	_, _ = waitAction("catalog_claim")

	wVault := doReq(http.MethodPost, "/api/cloud/resources", `{"kind":"vault","ids":["v1"]}`)
	if wVault.Code != http.StatusOK {
		t.Fatalf("vault import failed: %d %s", wVault.Code, wVault.Body.String())
	}
	_, _ = waitAction("vault_import")

	// Upgrade to Plus (plan="plus" with is_pro=false), refresh account, enable auto_sync, and run catalog_update!
	isPro = true
	wAcct := doReq(http.MethodGet, "/api/cloud/account", "")
	if wAcct.Code != http.StatusOK {
		t.Fatalf("account refresh failed: %d %s", wAcct.Code, wAcct.Body.String())
	}
	wPref := doReq(http.MethodPost, "/api/cloud/preferences", `{"auto_sync":true}`)
	if wPref.Code != http.StatusOK {
		t.Fatalf("auto_sync enable failed for plan=plus: %d %s", wPref.Code, wPref.Body.String())
	}
	wUpd := doReq(http.MethodPost, "/api/cloud/resources", `{"kind":"catalog","mode":"update"}`)
	if wUpd.Code != http.StatusOK {
		t.Fatalf("catalog update failed: %d %s", wUpd.Code, wUpd.Body.String())
	}
	_, _ = waitAction("catalog_update")

	// Preview must include cloud posture booleans + provider_sources with ZERO PII.
	wPrev := doReq(http.MethodGet, "/api/telemetry/preview", "")
	if wPrev.Code != http.StatusOK {
		t.Fatalf("preview failed: %d", wPrev.Code)
	}
	prevRaw := wPrev.Body.String()
	for _, pii := range []string{"funnel-secret@example.com", "uid_funnel_secret", "flm_tok_funnel_secret", "sk-vault-secret"} {
		if strings.Contains(prevRaw, pii) {
			t.Fatalf("preview leaked PII %q: %s", pii, prevRaw)
		}
	}
	var prev telemetry.Preview
	_ = json.Unmarshal(wPrev.Body.Bytes(), &prev)
	if prev.SamplePayload.Properties["cloud_logged_in"] != true ||
		prev.SamplePayload.Properties["cloud_is_pro"] != true ||
		prev.SamplePayload.Properties["cloud_auto_sync"] != true ||
		prev.SamplePayload.Properties["cloud_catalog_claimed"] != true {
		t.Fatalf("unexpected cloud posture in preview: %+v", prev.SamplePayload.Properties)
	}
	srcMap, _ := prev.SamplePayload.Properties["provider_sources"].(map[string]interface{})
	if srcMap["manual"] != float64(1) || srcMap["freellm_curated"] != float64(1) || srcMap["freellm_vault"] != float64(1) {
		t.Fatalf("unexpected provider_sources in preview: %+v", srcMap)
	}

	// Logout -> emits logout.
	wOut := doReq(http.MethodPost, "/api/cloud/logout", "")
	if wOut.Code != http.StatusOK {
		t.Fatalf("logout failed: %d", wOut.Code)
	}
	_, _ = waitAction("logout")
}

func TestServerLLMTelemetryAgentAndProviderSourceAttribution(t *testing.T) {
	evCh := make(chan telemetry.EventPayload, 64)
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var ev telemetry.EventPayload
		_ = json.Unmarshal(body, &ev)
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"ok":true}`))
		evCh <- ev
	}))
	defer collector.Close()

	waitEvents := func(want int) []telemetry.EventPayload {
		t.Helper()
		out := make([]telemetry.EventPayload, 0, want)
		timer := time.NewTimer(2 * time.Second)
		defer timer.Stop()
		for len(out) < want {
			select {
			case ev := <-evCh:
				if ev.Event == telemetry.EventLLMRequest || ev.Event == telemetry.EventLLMError {
					out = append(out, ev)
				}
			case <-timer.C:
				t.Fatalf("timed out waiting for %d LLM telemetry events; got %d (%+v)", want, len(out), out)
			}
		}
		return out
	}

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/err429") {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","message":"rate limited"}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"id":"chatcmpl-attr",
			"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],
			"usage":{"prompt_tokens":12,"completion_tokens":5}
		}`))
	}))
	defer upstream.Close()

	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmpDir, ".config"))
	t.Setenv("GATEWAY_HOME", tmpDir)
	t.Setenv("GATEWAY_DATA_DIR", tmpDir)
	t.Setenv("DO_NOT_TRACK", "")
	t.Setenv("LAPWING_TELEMETRY", "")
	t.Setenv("LAPWING_TELEMETRY_DEBUG", "")
	t.Setenv("LAPWING_TELEMETRY_ENDPOINT", "")
	t.Setenv("GATEWAY_ENV", "")

	dbPath := filepath.Join(tmpDir, "gateway.db")
	cfgPath := filepath.Join(tmpDir, "config.toml")
	cfg := &config.Config{
		Host:            "127.0.0.1",
		Port:            "8399",
		DBPath:          dbPath,
		DefaultModel:    "curated-model",
		AutoFallback:    config.BoolPtr(false),
		ActiveProviders: []string{"curated-prov", "vault-prov", "imported-429", "manual-prov"},
		Providers: []config.ProviderConfig{
			{Name: "curated-prov", Type: "openai_compatible", Source: config.SourceFreeLLMCurated, BaseURL: upstream.URL + "/v1", APIKey: "sk-c", Models: []string{"curated-model"}},
			{Name: "vault-prov", Type: "openai_compatible", Source: config.SourceFreeLLMVault, BaseURL: upstream.URL + "/v1", APIKey: "sk-v", Models: []string{"vault-model"}},
			{Name: "imported-429", Type: "openai_compatible", Source: config.SourceImported, BaseURL: upstream.URL + "/err429/v1", APIKey: "sk-i", Models: []string{"imported-model"}},
			{Name: "manual-prov", Type: "openai_compatible", Source: config.SourceManual, BaseURL: upstream.URL + "/v1", APIKey: "sk-m", Models: []string{"manual-model"}},
		},
	}

	mgr, err := metrics.InitMetrics(dbPath)
	if err != nil {
		t.Fatalf("InitMetrics failed: %v", err)
	}
	defer mgr.Close()

	adapters := adapter.NewRegistry()
	rtr := router.NewRouter(cfg, upstream.Client(), mgr, adapters)
	srv := NewServer(cfg, rtr, mgr, upstream.Client(), adapters, cfgPath)
	tc := telemetry.New(telemetry.Options{
		DB:             mgr.DB(),
		HTTPClient:     collector.Client(),
		Endpoint:       collector.URL,
		AppMode:        "desktop",
		Version:        "0.2.0",
		StartupDelay:   10 * time.Second,
		LLMFlushPeriod: 1 * time.Hour,
		SnapshotFn:     srv.telemetrySnapshot,
		LiteSnapshotFn: srv.telemetryLiteSnapshot,
	})
	srv.AttachTelemetry(tc)
	srv.StartTelemetry(context.Background())
	defer srv.CloseTelemetry()

	handler := srv.Routes()
	doPost := func(path, body string, headers map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.RemoteAddr = "127.0.0.1:54321"
		req.Header.Set("Content-Type", "application/json")
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		return w
	}

	// 1. OpenCode via x-opencode-session + Anthropic SDK UA on curated provider
	wOC := doPost("/v1/messages", `{"model":"curated-model","max_tokens":32,"messages":[{"role":"user","content":"hi"}]}`, map[string]string{
		"User-Agent":         "Anthropic/JS 0.39.0",
		"x-opencode-session": "ses_oc_1",
	})
	if wOC.Code != http.StatusOK {
		t.Fatalf("opencode request failed: %d %s", wOC.Code, wOC.Body.String())
	}

	// 2. Cline via X-Title on vault provider
	wCline := doPost("/v1/chat/completions", `{"model":"vault-model","messages":[{"role":"user","content":"hi"}]}`, map[string]string{
		"User-Agent":   "OpenAI/JS 4.85.1",
		"X-Title":      "Cline",
		"HTTP-Referer": "https://cline.bot",
	})
	if wCline.Code != http.StatusOK {
		t.Fatalf("cline request failed: %d %s", wCline.Code, wCline.Body.String())
	}

	// 3. Playground on manual provider
	wPG := doPost("/api/playground/chat", `{"model":"manual-model","messages":[{"role":"user","content":"hi"}]}`, map[string]string{
		"User-Agent": "Mozilla/5.0 (Macintosh) Safari/537.36",
	})
	if wPG.Code != http.StatusOK {
		t.Fatalf("playground request failed: %d %s", wPG.Code, wPG.Body.String())
	}

	// 4. Codex 429 error on imported provider -> both llm_request and llm_error carry codex + imported
	wCodexErr := doPost("/v1/responses", `{"model":"imported-model","input":"hi"}`, map[string]string{
		"User-Agent": "codex_cli_rs/0.30.0",
	})
	if wCodexErr.Code != http.StatusTooManyRequests {
		t.Fatalf("codex 429 status = %d, want 429", wCodexErr.Code)
	}

	// 5. Built-in protocol check across all 4 protocols -> every probe must report agent=protocol_check (never codex!)
	wCheck := doPost("/api/gateway/protocol-check", `{"model":"curated-model"}`, nil)
	if wCheck.Code != http.StatusOK {
		t.Fatalf("protocol-check failed: %d %s", wCheck.Code, wCheck.Body.String())
	}

	tc.FlushLLM()
	// Expect: opencode (1 req) + cline (1 req) + playground (1 req) + codex (1 req + 1 err) + protocol_check (4 protocols = 4 req) = 9 events
	evs := waitEvents(9)

	type key struct {
		event, agent, source, proto string
	}
	seen := make(map[key]int, len(evs))
	for _, ev := range evs {
		a, _ := ev.Properties["agent"].(string)
		s, _ := ev.Properties["provider_source"].(string)
		p, _ := ev.Properties["protocol"].(string)
		seen[key{ev.Event, a, s, p}]++
	}

	wants := []key{
		{telemetry.EventLLMRequest, "opencode", "freellm_curated", telemetry.ProtocolAnthropicMessages},
		{telemetry.EventLLMRequest, "cline", "freellm_vault", telemetry.ProtocolOpenAIChat},
		{telemetry.EventLLMRequest, "playground", "manual", telemetry.ProtocolOpenAIChat},
		{telemetry.EventLLMRequest, "codex", "imported", telemetry.ProtocolOpenAIResponses},
		{telemetry.EventLLMError, "codex", "imported", telemetry.ProtocolOpenAIResponses},
		{telemetry.EventLLMRequest, "protocol_check", "freellm_curated", telemetry.ProtocolOpenAIChat},
		{telemetry.EventLLMRequest, "protocol_check", "freellm_curated", telemetry.ProtocolOpenAIResponses},
		{telemetry.EventLLMRequest, "protocol_check", "freellm_curated", telemetry.ProtocolAnthropicMessages},
		{telemetry.EventLLMRequest, "protocol_check", "freellm_curated", telemetry.ProtocolGeminiNative},
	}
	for _, w := range wants {
		if seen[w] != 1 {
			t.Fatalf("missing expected telemetry event %+v; got map: %+v", w, seen)
		}
	}
}
