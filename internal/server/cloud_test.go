package server

import (
	"context"
	"encoding/json"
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
)

func TestServerCloudLoginSyncLogoutAndDeepLink(t *testing.T) {
	mockCloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/oauth/token":
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"token":  "flm_tok_srv",
				"is_pro": true,
				"plan":   "pro",
				"user": map[string]interface{}{
					"id":    "u1",
					"email": "user@freellm.net",
				},
			})
		case "/api/v1/gateway/account":
			_ = json.NewEncoder(w).Encode(cloud.AccountState{Account: &cloud.CloudAccount{ID: "u1", IsPro: true, Plan: "pro"}})
		case "/api/v1/gateway/resources":
			_ = json.NewEncoder(w).Encode(cloud.SyncResponse{
				Providers: []cloud.CloudProvider{
					{
						CloudID:     "flm_c1",
						Name:        "groq-cloud",
						Source:      config.SourceFreeLLMCurated,
						GatewayType: "openai_chat",
						BaseURL:     "https://api.groq.com/openai/v1",
						APIKey:      "gsk_cloud",
						ModelIDs:    []string{"llama-3.3-70b-versatile"},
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

	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "gateway.db")
	cfgPath := filepath.Join(tmpDir, "config.toml")
	cfg := &config.Config{
		Host:            "127.0.0.1",
		Port:            "8399",
		DBPath:          dbPath,
		ActiveProviders: []string{"my-manual"},
		Providers: []config.ProviderConfig{
			{Name: "my-manual", Type: "openai_chat", Source: config.SourceManual, APIKey: "sk-manual", Models: []string{"gpt-4o"}},
		},
	}
	metricsMgr, err := metrics.InitMetrics(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer metricsMgr.Close()

	adapters := adapter.NewRegistry()
	rtr := router.NewRouter(cfg, mockCloud.Client(), metricsMgr, adapters)
	srv := NewServer(cfg, rtr, metricsMgr, mockCloud.Client(), adapters, cfgPath)
	srv.Cloud().SetBaseURL(mockCloud.URL)
	handler := srv.Routes()

	wLogin := httptest.NewRecorder()
	reqLogin := httptest.NewRequest(http.MethodPost, "/api/cloud/login", strings.NewReader(`{}`))
	reqLogin.RemoteAddr = "127.0.0.1:12345"
	handler.ServeHTTP(wLogin, reqLogin)
	if wLogin.Code != http.StatusOK {
		t.Fatalf("login failed: %d %s", wLogin.Code, wLogin.Body.String())
	}
	var loginRes struct {
		AuthURL string `json:"auth_url"`
	}
	_ = json.Unmarshal(wLogin.Body.Bytes(), &loginRes)
	parsedAuth, _ := url.Parse(loginRes.AuthURL)
	state := parsedAuth.Query().Get("state")

	// Login never mutates providers, including for Plus accounts.
	wCb := httptest.NewRecorder()
	reqCb := httptest.NewRequest(http.MethodGet, "/api/cloud/callback?code=c1&state="+url.QueryEscape(state), nil)
	reqCb.RemoteAddr = "127.0.0.1:12345"
	handler.ServeHTTP(wCb, reqCb)
	if wCb.Code != http.StatusOK {
		t.Fatalf("callback failed: %d %s", wCb.Code, wCb.Body.String())
	}
	if len(srv.GetConfig().Providers) != 1 || srv.Cloud().Status().AutoSync {
		t.Fatal("login silently modified configuration")
	}
	wSync := httptest.NewRecorder()
	reqSync := httptest.NewRequest("POST", "/api/cloud/sync", strings.NewReader(`{}`))
	reqSync.RemoteAddr = "127.0.0.1:12345"
	handler.ServeHTTP(wSync, reqSync)
	if wSync.Code != 200 || len(srv.GetConfig().Providers) != 2 {
		t.Fatalf("explicit sync failed: %d %s", wSync.Code, wSync.Body.String())
	}

	// Logout retains all imported providers.
	wOut := httptest.NewRecorder()
	reqOut := httptest.NewRequest(http.MethodPost, "/api/cloud/logout", nil)
	reqOut.RemoteAddr = "127.0.0.1:12345"
	handler.ServeHTTP(wOut, reqOut)
	if wOut.Code != http.StatusOK {
		t.Fatalf("logout failed: %d %s", wOut.Code, wOut.Body.String())
	}
	afterOut := srv.GetConfig()
	if len(afterOut.Providers) != 2 || afterOut.Providers[0].Name != "my-manual" {
		t.Fatalf("expected all providers to remain, got %+v", afterOut.Providers)
	}

	if err := srv.EnqueueDeepLink("lapwing://v1/import?name=DeepSeek&provider_type=openai_chat&base_url=https://api.deepseek.com/v1&models=deepseek-chat"); err != nil {
		t.Fatal(err)
	}
	wConfirm := httptest.NewRecorder()
	reqConfirm := httptest.NewRequest(http.MethodPost, "/api/cloud/deeplink/confirm", strings.NewReader(`{"id":"`+srv.pendingDeepLink.ID+`","api_key":"sk-ds-123"}`))
	reqConfirm.RemoteAddr = "127.0.0.1:12345"
	handler.ServeHTTP(wConfirm, reqConfirm)
	if wConfirm.Code != http.StatusOK {
		t.Fatalf("deeplink confirm failed: %d %s", wConfirm.Code, wConfirm.Body.String())
	}
	if len(srv.GetConfig().Providers) != 3 {
		t.Fatalf("expected DeepSeek imported via deep link, got %+v", srv.GetConfig().Providers)
	}
}

func TestDirectImportWithoutLoginKeepsSecretsPrivate(t *testing.T) {
	cfg := &config.Config{Host: "127.0.0.1", Port: "8399", Providers: []config.ProviderConfig{{Name: "Groq", Type: "openai_chat", APIKey: "existing-secret", BaseURL: "https://original.example"}}}
	srv := NewServer(cfg, nil, nil, nil, nil, filepath.Join(t.TempDir(), "config.toml"))
	if err := srv.EnqueueDeepLink("lapwing://v1/import?name=Groq&base_url=https://new.example/v1&api_key=import-secret"); err != nil {
		t.Fatal(err)
	}
	id := srv.pendingDeepLink.ID
	w := httptest.NewRecorder()
	srv.handleAPIDeepLinkPending(w, httptest.NewRequest("GET", "/", nil))
	if strings.Contains(w.Body.String(), "import-secret") || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("secret exposed")
	}
	confirm := func(id string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		srv.handleAPIDeepLinkConfirm(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"id":"`+id+`"}`)))
		return w
	}
	if w := confirm("stale"); w.Code != 409 {
		t.Fatalf("stale confirmation: %d", w.Code)
	}
	if w := confirm(id); w.Code != 200 {
		t.Fatalf("confirm failed: %d %s", w.Code, w.Body.String())
	}
	ps := srv.GetConfig().Providers
	if len(ps) != 2 || ps[0].APIKey != "existing-secret" || ps[0].BaseURL != "https://original.example" || ps[1].APIKey != "import-secret" || ps[1].Name != "Groq (2)" || ps[1].Source != config.SourceImported {
		t.Fatal("import changed existing provider or lost incoming key")
	}
	if w := confirm(id); w.Code != 404 {
		t.Fatal("import replay accepted")
	}
	// Metadata-only imports must never borrow an existing provider's credentials.
	if err := srv.EnqueueDeepLink("lapwing://v1/import?name=Groq&base_url=https://third.example"); err != nil {
		t.Fatal(err)
	}
	if w := confirm(srv.pendingDeepLink.ID); w.Code != 200 {
		t.Fatal("metadata import failed")
	}
	ps = srv.GetConfig().Providers
	if ps[2].APIKey != "" {
		t.Fatal("existing credentials reused")
	}
	cleaned, _ := cloud.ClearCloudProviders(srv.GetConfig())
	if len(cleaned.Providers) != 3 {
		t.Fatal("logout removed manual imports")
	}
}

func TestFreeAccountResourceImportAndExpiryPreserveLocalConfig(t *testing.T) {
	var pro bool
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/oauth/token":
			_ = json.NewEncoder(w).Encode(map[string]any{"token": "fixture", "account": cloud.CloudAccount{ID: "user", Plan: "free"}})
		case "/api/v1/gateway/account":
			_ = json.NewEncoder(w).Encode(cloud.AccountState{Account: &cloud.CloudAccount{ID: "user", IsPro: pro}, CatalogClaimed: true})
		case "/api/v1/gateway/resources":
			if r.Method == "GET" {
				_ = json.NewEncoder(w).Encode(cloud.ResourcePreview{Kind: "vault", Providers: []cloud.ResourceSummary{{ID: "key", Name: "Work", BaseURL: "https://api.example/v1"}}})
				return
			}
			var body struct {
				Kind string `json:"kind"`
				Mode string `json:"mode"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body.Mode == "update" && !pro {
				w.WriteHeader(403)
				return
			}
			_ = json.NewEncoder(w).Encode(cloud.SyncResponse{CatalogVersion: "2026-11-22", Providers: []cloud.CloudProvider{{CloudID: "vault:key", Name: "Work", Source: config.SourceFreeLLMVault, GatewayType: "openai_chat", BaseURL: "https://api.example/v1", APIKey: "private-test-key"}}})
		case "/api/v1/auth/device-logout":
			_ = json.NewEncoder(w).Encode(map[string]bool{"ok": true})
		default:
			w.WriteHeader(404)
		}
	}))
	defer mock.Close()
	srv := NewServer(&config.Config{Host: "127.0.0.1", Port: "8399"}, nil, nil, mock.Client(), nil, filepath.Join(t.TempDir(), "config.toml"))
	srv.Cloud().SetBaseURL(mock.URL)
	loginURL, err := srv.Cloud().StartLogin("8399")
	if err != nil {
		t.Fatal(err)
	}
	parsed, _ := url.Parse(loginURL)
	if _, err := srv.Cloud().HandleCallback(context.Background(), "code", parsed.Query().Get("state")); err != nil {
		t.Fatal(err)
	}
	call := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.RemoteAddr = "127.0.0.1:12345"
		w := httptest.NewRecorder()
		srv.Routes().ServeHTTP(w, req)
		return w
	}
	if w := call("GET", "/api/cloud/resources?kind=vault", ""); w.Code != 200 || strings.Contains(w.Body.String(), "private-test-key") {
		t.Fatal("preview exposed credentials or failed")
	}
	if w := call("POST", "/api/cloud/resources", `{"kind":"vault","ids":["key"]}`); w.Code != 200 || strings.Contains(w.Body.String(), "private-test-key") {
		t.Fatalf("free import failed: %s", w.Body.String())
	}
	if len(srv.GetConfig().Providers) != 1 || srv.GetConfig().Providers[0].APIKey != "private-test-key" {
		t.Fatal("vault key not imported")
	}
	if w := call("POST", "/api/cloud/preferences", `{"auto_sync":true}`); w.Code != 402 {
		t.Fatal("free auto sync allowed")
	}
	if w := call("POST", "/api/cloud/sync", `{}`); w.Code != 402 {
		t.Fatal("free directory update allowed")
	}
	if len(srv.GetConfig().Providers) != 1 {
		t.Fatal("paywall deleted configuration")
	}
	pro = true
	if w := call("POST", "/api/cloud/preferences", `{"auto_sync":true}`); w.Code != 200 || !srv.Cloud().Status().AutoSync {
		t.Fatal("upgrade requires re-login")
	}
	pro = false
	if w := call("GET", "/api/cloud/account", ""); w.Code != 200 || srv.Cloud().Status().AutoSync {
		t.Fatal("expiry did not disable auto sync")
	}
	if w := call("POST", "/api/cloud/logout", `{}`); w.Code != 200 {
		t.Fatal("logout failed")
	}
	if len(srv.GetConfig().Providers) != 1 || srv.GetConfig().Providers[0].APIKey != "private-test-key" {
		t.Fatal("logout removed local key")
	}
}

func TestCloudCallbackAccessDeniedNilCloudAndVaultBatching(t *testing.T) {
	var vaultBatches [][]string
	summaries := make([]cloud.ResourceSummary, 0, 150)
	provs := make([]config.ProviderConfig, 0, 150)
	for i := 0; i < 150; i++ {
		id := "id-" + string(rune('a'+i/26)) + string(rune('a'+i%26))
		summaries = append(summaries, cloud.ResourceSummary{ID: id, Name: "vault-" + id, BaseURL: "https://api.example/v1"})
		provs = append(provs, config.ProviderConfig{
			Name:    "vault-" + id,
			Type:    "openai_chat",
			Source:  config.SourceFreeLLMVault,
			CloudID: "u1:vault:" + id,
			BaseURL: "https://api.example/v1",
			APIKey:  "k",
			Models:  []string{"m1"},
		})
	}
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/oauth/token":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"token":   "pro-tok",
				"is_pro":  true,
				"plan":    "pro",
				"account": cloud.CloudAccount{ID: "u1", IsPro: true, Plan: "pro"},
			})
		case "/api/v1/gateway/account":
			_ = json.NewEncoder(w).Encode(cloud.AccountState{Account: &cloud.CloudAccount{ID: "u1", IsPro: true, Plan: "pro"}})
		case "/api/v1/gateway/resources":
			if r.Method == http.MethodGet {
				_ = json.NewEncoder(w).Encode(cloud.ResourcePreview{Kind: "vault", Providers: summaries})
				return
			}
			var body struct {
				Kind string   `json:"kind"`
				Mode string   `json:"mode"`
				IDs  []string `json:"ids"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body.Kind == "vault" {
				vaultBatches = append(vaultBatches, body.IDs)
				_ = json.NewEncoder(w).Encode(cloud.SyncResponse{CatalogVersion: "2026-11-22"})
				return
			}
			_ = json.NewEncoder(w).Encode(cloud.SyncResponse{CatalogVersion: "2026-11-22"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mock.Close()

	srv := NewServer(&config.Config{Host: "127.0.0.1", Port: "8399", Providers: provs}, nil, nil, mock.Client(), nil, filepath.Join(t.TempDir(), "config.toml"))
	srv.Cloud().SetBaseURL(mock.URL)
	handler := srv.Routes()

	// Denied OAuth callback clears pending state instead of reporting invalid state.
	loginURL, err := srv.Cloud().StartLogin("8399")
	if err != nil {
		t.Fatal(err)
	}
	parsed, _ := url.Parse(loginURL)
	state := parsed.Query().Get("state")

	wDenied := httptest.NewRecorder()
	reqDenied := httptest.NewRequest(http.MethodGet, "/api/cloud/callback?error=access_denied&state="+url.QueryEscape(state), nil)
	reqDenied.RemoteAddr = "127.0.0.1:12345"
	handler.ServeHTTP(wDenied, reqDenied)
	if wDenied.Code != http.StatusBadRequest || !strings.Contains(wDenied.Body.String(), "cancelled") {
		t.Fatalf("expected 400 cancelled callback handling, got %d: %s", wDenied.Code, wDenied.Body.String())
	}

	// State must have been discarded so replay fails.
	wReplay := httptest.NewRecorder()
	reqReplay := httptest.NewRequest(http.MethodGet, "/api/cloud/callback?code=c1&state="+url.QueryEscape(state), nil)
	reqReplay.RemoteAddr = "127.0.0.1:12345"
	handler.ServeHTTP(wReplay, reqReplay)
	if wReplay.Code == http.StatusOK {
		t.Fatalf("expected discarded state replay to fail, got 200")
	}

	// Syncing 150 vault IDs must split into 100 + 50 batches.
	loginURL2, err := srv.Cloud().StartLogin("8399")
	if err != nil {
		t.Fatal(err)
	}
	parsed2, _ := url.Parse(loginURL2)
	if _, err := srv.Cloud().HandleCallback(context.Background(), "c2", parsed2.Query().Get("state")); err != nil {
		t.Fatal(err)
	}
	wSync := httptest.NewRecorder()
	reqSync := httptest.NewRequest(http.MethodPost, "/api/cloud/sync", strings.NewReader(`{}`))
	reqSync.RemoteAddr = "127.0.0.1:12345"
	handler.ServeHTTP(wSync, reqSync)
	if wSync.Code != http.StatusOK {
		t.Fatalf("sync failed: %d %s", wSync.Code, wSync.Body.String())
	}
	if len(vaultBatches) != 2 || len(vaultBatches[0]) != 100 || len(vaultBatches[1]) != 50 {
		t.Fatalf("expected 2 vault batches [100, 50], got %+v", vaultBatches)
	}

	// Nil s.cloud returns 500 without panicking.
	nilSrv := NewServer(&config.Config{Host: "127.0.0.1", Port: "8399"}, nil, nil, nil, nil, "")
	nilSrv.cloud = nil
	nilHandler := nilSrv.Routes()
	for _, tc := range []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/api/cloud/account", ""},
		{http.MethodGet, "/api/cloud/resources?kind=vault", ""},
		{http.MethodPost, "/api/cloud/preferences", `{"auto_sync":true}`},
	} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		req.RemoteAddr = "127.0.0.1:12345"
		nilHandler.ServeHTTP(w, req)
		if w.Code != http.StatusInternalServerError {
			t.Fatalf("expected 500 for nil cloud on %s %s, got %d", tc.method, tc.path, w.Code)
		}
	}
}

func TestShouldRunCloudAutoSyncDailyInterval(t *testing.T) {
	now := time.Date(2026, 12, 5, 14, 0, 0, 0, time.UTC)

	if shouldRunCloudAutoSync(cloud.Session{LoggedIn: false, AutoSync: true}, time.Time{}, now) {
		t.Fatal("expected logged-out session not to sync")
	}
	if shouldRunCloudAutoSync(cloud.Session{LoggedIn: true, AutoSync: false}, time.Time{}, now) {
		t.Fatal("expected disabled auto_sync not to sync")
	}
	if !shouldRunCloudAutoSync(cloud.Session{LoggedIn: true, AutoSync: true, LastSyncAt: 0}, time.Time{}, now) {
		t.Fatal("expected never-synced session to sync")
	}
	// Synced 23h59m ago: must wait full 24h (persisted across restarts).
	if shouldRunCloudAutoSync(cloud.Session{
		LoggedIn:   true,
		AutoSync:   true,
		LastSyncAt: now.Add(-(24*time.Hour - time.Minute)).Unix(),
	}, time.Time{}, now) {
		t.Fatal("expected session synced <24h ago not to sync")
	}
	// Synced 24h01m ago: due to sync.
	if !shouldRunCloudAutoSync(cloud.Session{
		LoggedIn:   true,
		AutoSync:   true,
		LastSyncAt: now.Add(-(24*time.Hour + time.Minute)).Unix(),
	}, time.Time{}, now) {
		t.Fatal("expected session synced >24h ago to sync")
	}
	// Recent failed attempt within 1h backoff window: must not hammer server.
	if shouldRunCloudAutoSync(cloud.Session{
		LoggedIn:   true,
		AutoSync:   true,
		LastSyncAt: now.Add(-48 * time.Hour).Unix(),
	}, now.Add(-30*time.Minute), now) {
		t.Fatal("expected 1h backoff after failed sync attempt")
	}
	// Failed attempt >1h ago: allowed to retry.
	if !shouldRunCloudAutoSync(cloud.Session{
		LoggedIn:   true,
		AutoSync:   true,
		LastSyncAt: now.Add(-48 * time.Hour).Unix(),
	}, now.Add(-61*time.Minute), now) {
		t.Fatal("expected retry after 1h backoff elapsed")
	}
}
