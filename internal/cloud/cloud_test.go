package cloud

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/open-free-llm-api/lapwing/internal/config"
	_ "modernc.org/sqlite"
)

func openTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestParseDeepLink(t *testing.T) {
	req, err := ParseDeepLink("lapwing://v1/import?name=Groq&provider_type=openai_chat&base_url=https://api.groq.com/openai/v1&models=llama-3.3-70b-versatile,qwen-qwq")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if req.Name != "Groq" || req.ProviderType != "openai_chat" || req.BaseURL != "https://api.groq.com/openai/v1" || len(req.Models) != 2 {
		t.Fatalf("unexpected parsed deep link: %+v", req)
	}
	for _, param := range []string{"api_key", "apiKey"} {
		parsed, err := ParseDeepLink("lapwing://v1/import?name=Groq&" + param + "=fixture%2Bkey%26secret")
		if err != nil || parsed.APIKey != "fixture+key&secret" || !parsed.HasAPIKey {
			t.Fatal("key import failed")
		}
		data, _ := json.Marshal(parsed)
		if strings.Contains(string(data), "fixture") || strings.Contains(string(data), "raw_url") {
			t.Fatal("pending response leaks key")
		}
	}
	for _, link := range []string{
		"lapwing://v1/import?token=imp_once_123",
		"lapwing://v1/import?name=Groq&base_url=https://user:secret@example.com",
		"lapwing://v1/import?name=Groq&base_url=https://example.com?key=secret",
		"lapwing://v1/import?name=Groq&api_key=%zzsecret",
	} {
		_, err := ParseDeepLink(link)
		if err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatal("invalid link accepted or error leaked secret")
		}
	}
	// Reject non-http base_url
	if _, err := ParseDeepLink("lapwing://v1/import?name=Groq&base_url=file:///etc/passwd"); err == nil {
		t.Fatal("expected file:// base_url to be rejected")
	}
}

func TestMergeAndClearCloudProvidersPreservesManual(t *testing.T) {
	cur := &config.Config{
		ActiveProviders: []string{"openai", "local-custom"},
		Providers: []config.ProviderConfig{
			{Name: "openai", Type: "openai_chat", APIKey: "sk-manual-1", Models: []string{"gpt-4o"}},
			{Name: "local-custom", Type: "anthropic", Source: config.SourceManual, APIKey: "sk-ant-1", Models: []string{"claude-3-7-sonnet"}},
		},
	}

	cloudProvs := []CloudProvider{
		{
			CloudID:     "flm_1",
			Name:        "openai", // collides with manual "openai"
			DisplayName: "OpenAI (Vault)",
			Source:      config.SourceFreeLLMVault,
			GatewayType: "openai_chat",
			BaseURL:     "https://api.openai.com/v1",
			APIKey:      "sk-vault-1",
			ModelIDs:    []string{"gpt-4o-mini"},
		},
		{
			CloudID:     "flm_2",
			Name:        "groq-free",
			Source:      config.SourceFreeLLMCurated,
			GatewayType: "openai_chat",
			BaseURL:     "https://api.groq.com/openai/v1",
			APIKey:      "gsk-curated",
			Models: []CloudModel{
				{
					ID: "llama-3.3-70b-versatile",
					QuotaSpec: &config.QuotaSpec{
						QuotaType: "recurring",
						Scope:     "per_model",
						RPM:       30,
						RPD:       1000,
					},
				},
			},
		},
	}

	merged, res := MergeCloudProviders(cur, cloudProvs)
	if res.AddedCount != 2 || res.VaultCount != 1 || res.CuratedCount != 1 {
		t.Fatalf("unexpected sync result: %+v", res)
	}
	if len(merged.Providers) != 4 {
		t.Fatalf("expected 4 providers after merge, got %d", len(merged.Providers))
	}
	if merged.Providers[0].APIKey != "sk-manual-1" || merged.Providers[2].Name != "openai (FreeLLM)" {
		t.Fatalf("expected manual provider untouched and colliding cloud provider renamed, got %+v", merged.Providers)
	}

	// Now logout/clear: must remove only freellm_* and keep all manual providers
	cleaned, clearRes := ClearCloudProviders(merged)
	if clearRes.ClearedVault != 1 || clearRes.ClearedCurated != 1 || clearRes.RetainedManual != 2 {
		t.Fatalf("unexpected clear result: %+v", clearRes)
	}
	if len(cleaned.Providers) != 2 || cleaned.Providers[0].Name != "openai" || cleaned.Providers[1].Name != "local-custom" {
		t.Fatalf("expected only manual providers to remain, got %+v", cleaned.Providers)
	}
	if len(cleaned.ActiveProviders) != 2 {
		t.Fatalf("expected manual active providers preserved, got %v", cleaned.ActiveProviders)
	}
}

func TestCloudOAuthAndSyncFlow(t *testing.T) {
	db := openTestDB(t)
	var revokeCalled bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/oauth/token":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["redirect_uri"] != "http://127.0.0.1:8399/api/cloud/callback" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"token":  "flm_test_token",
				"is_pro": true,
				"plan":   "pro",
				"user": map[string]interface{}{
					"id":    "usr_1",
					"email": "dev@freellm.net",
					"name":  "Tester",
				},
			})
		case "/api/v1/gateway/sync":
			if r.Header.Get("Authorization") != "Bearer flm_test_token" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("ETag", `"v1"`)
			_ = json.NewEncoder(w).Encode(SyncResponse{
				CatalogVersion: "2026.11.21",
				Providers: []CloudProvider{
					{
						CloudID:     "flm_groq",
						Name:        "groq",
						Source:      config.SourceFreeLLMCurated,
						GatewayType: "openai_chat",
						BaseURL:     "https://api.groq.com/openai/v1",
						APIKey:      "gsk_123",
						ModelIDs:    []string{"llama-3.3-70b-versatile"},
					},
				},
			})
		case "/api/v1/auth/device-logout":
			revokeCalled = true
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	mgr := NewManager(db, srv.Client())
	mgr.SetBaseURL(srv.URL)

	authURL, err := mgr.StartLogin("8399")
	if err != nil {
		t.Fatal(err)
	}
	parsed, _ := url.Parse(authURL)
	state := parsed.Query().Get("state")
	if state == "" || parsed.Query().Get("code_challenge_method") != "S256" {
		t.Fatalf("invalid auth URL: %s", authURL)
	}

	sess, err := mgr.HandleCallback(context.Background(), "auth_code_1", state)
	if err != nil {
		t.Fatalf("HandleCallback failed: %v", err)
	}
	if !sess.LoggedIn || !sess.IsPro || sess.Email != "dev@freellm.net" {
		t.Fatalf("unexpected session: %+v", sess)
	}

	// Reload from SQLite to verify persistence
	mgr2 := NewManager(db, srv.Client())
	mgr2.SetBaseURL(srv.URL)
	if st := mgr2.Status(); !st.LoggedIn || !st.IsPro {
		t.Fatalf("expected persisted session in SQLite, got %+v", st)
	}

	syncResp, notMod, err := mgr2.FetchSync(context.Background())
	if err != nil || notMod || len(syncResp.Providers) != 1 {
		t.Fatalf("unexpected FetchSync result: resp=%+v notMod=%v err=%v", syncResp, notMod, err)
	}

	mgr2.Logout(context.Background())
	if !revokeCalled {
		t.Fatal("expected device-logout endpoint to be called")
	}
	if st := mgr2.Status(); st.LoggedIn {
		t.Fatal("expected session cleared after Logout")
	}
	if _, _, err := mgr2.FetchSync(context.Background()); !errors.Is(err, ErrNotLoggedIn) {
		t.Fatalf("expected ErrNotLoggedIn after Logout, got %v", err)
	}
}

func TestDiscardPendingAuth(t *testing.T) {
	db := openTestDB(t)
	mgr := NewManager(db, http.DefaultClient)
	authURL, err := mgr.StartLogin("8399")
	if err != nil {
		t.Fatal(err)
	}
	parsed, _ := url.Parse(authURL)
	state := parsed.Query().Get("state")
	mgr.DiscardPendingAuth(state)
	if _, err := mgr.HandleCallback(context.Background(), "code_1", state); err == nil {
		t.Fatal("expected HandleCallback to fail after DiscardPendingAuth")
	}
}

func TestLogoutCancelsInFlightCallbackAndRevokesLateToken(t *testing.T) {
	db := openTestDB(t)
	tokenStarted := make(chan struct{})
	releaseToken := make(chan struct{})
	revokedCh := make(chan string, 2)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/oauth/token":
			close(tokenStarted)
			<-releaseToken
			_ = json.NewEncoder(w).Encode(map[string]any{
				"token": "late_token_123",
				"user":  map[string]any{"id": "u1", "email": "u1@freellm.net"},
			})
		case "/api/v1/auth/device-logout":
			revokedCh <- r.Header.Get("Authorization")
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	mgr := NewManager(db, srv.Client())
	mgr.SetBaseURL(srv.URL)
	authURL, err := mgr.StartLogin("8399")
	if err != nil {
		t.Fatal(err)
	}
	parsed, _ := url.Parse(authURL)
	state := parsed.Query().Get("state")

	errCh := make(chan error, 1)
	go func() {
		_, cbErr := mgr.HandleCallback(context.Background(), "code_late", state)
		errCh <- cbErr
	}()

	<-tokenStarted
	mgr.Logout(context.Background())
	close(releaseToken)

	if cbErr := <-errCh; !errors.Is(cbErr, ErrSessionRevoked) {
		t.Fatalf("expected ErrSessionRevoked for callback after Logout, got %v", cbErr)
	}
	if st := mgr.Status(); st.LoggedIn {
		t.Fatalf("expected logged out status after Logout, got %+v", st)
	}
	if reloaded := NewManager(db, srv.Client()).Status(); reloaded.LoggedIn {
		t.Fatalf("expected DB session to remain logged out after restart, got %+v", reloaded)
	}
	select {
	case authHdr := <-revokedCh:
		if authHdr != "Bearer late_token_123" {
			t.Fatalf("expected late token revocation, got Authorization=%q", authHdr)
		}
	default:
		t.Fatal("expected /api/v1/auth/device-logout to be called for late token")
	}
}

func TestAccountSwitchPreventsStaleRefreshOverwrite(t *testing.T) {
	db := openTestDB(t)
	headersSent := make(chan struct{})
	releaseBody := make(chan struct{})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/oauth/token":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["code"] == "code_a" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"token":  "tok_a",
					"is_pro": true,
					"plan":   "pro",
					"user":   map[string]any{"id": "user_a", "email": "a@freellm.net", "is_pro": true, "plan": "pro"},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"token":  "tok_b",
				"is_pro": false,
				"plan":   "free",
				"user":   map[string]any{"id": "user_b", "email": "b@freellm.net", "is_pro": false, "plan": "free"},
			})
		case "/api/v1/gateway/account":
			if r.Header.Get("Authorization") == "Bearer tok_a" {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				if fl, ok := w.(http.Flusher); ok {
					fl.Flush()
				}
				close(headersSent)
				<-releaseBody
				_ = json.NewEncoder(w).Encode(AccountState{
					Account:        &CloudAccount{ID: "user_a", IsPro: true, Plan: "pro"},
					CatalogClaimed: true,
				})
				return
			}
			_ = json.NewEncoder(w).Encode(AccountState{
				Account:        &CloudAccount{ID: "user_b", IsPro: false, Plan: "free"},
				CatalogClaimed: false,
			})
		case "/api/v1/auth/device-logout":
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	mgr := NewManager(db, srv.Client())
	mgr.SetBaseURL(srv.URL)

	login := func(code string) {
		u, err := mgr.StartLogin("8399")
		if err != nil {
			t.Fatal(err)
		}
		p, _ := url.Parse(u)
		if _, err := mgr.HandleCallback(context.Background(), code, p.Query().Get("state")); err != nil {
			t.Fatal(err)
		}
	}

	login("code_a")
	refreshErrCh := make(chan error, 1)
	go func() {
		_, err := mgr.RefreshAccount(context.Background())
		refreshErrCh <- err
	}()

	<-headersSent
	// Switch from Account A (Pro) to Account B (Free) while Account A's response body is delayed.
	mgr.Logout(context.Background())
	login("code_b")
	close(releaseBody)

	if err := <-refreshErrCh; !errors.Is(err, ErrSessionRevoked) {
		t.Fatalf("expected stale RefreshAccount to return ErrSessionRevoked, got %v", err)
	}
	st := mgr.Status()
	if !st.LoggedIn || st.UserID != "user_b" || st.IsPro || st.CatalogClaimed {
		t.Fatalf("stale Account A response corrupted Account B session: %+v", st)
	}
}

func TestFetchSyncProRequiredMetadataAndDeprecatedWireContract(t *testing.T) {
	var gotSyncAPIVersion string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/gateway/sync" {
			gotSyncAPIVersion = r.Header.Get(catalogAPIVersionHeader)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error":                      "FreeLLM Plus is required to sync new model updates and unlock all curated providers.",
				"code":                       "pro_required",
				"reason":                     "catalog_update_requires_plus",
				"has_catalog_changes":        true,
				"added_providers_count":      2,
				"added_models_count":         5,
				"deprecated_models_count":    1,
				"deprecated_providers_count": 1,
				"free_catalog_slugs":         []string{"nvidia-nim", "openrouter"},
				"free_provider_count":        2,
				"plus_provider_count":        17,
				"vault_free_limit":           5,
				"vault_imported_ids":         []string{"k1", "k2"},
			})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	mgr := NewManager(openTestDB(t), srv.Client())
	mgr.SetBaseURL(srv.URL)
	mgr.session = Session{LoggedIn: true, Token: "tok-sync", UserID: "u1", IsPro: true, Plan: "pro"}

	_, _, err := mgr.FetchSync(context.Background())
	if gotSyncAPIVersion != "2" {
		t.Fatalf("expected %s=2 on FetchSync, got %q", catalogAPIVersionHeader, gotSyncAPIVersion)
	}
	if !errors.Is(err, ErrProRequired) {
		t.Fatalf("expected ErrProRequired, got %v", err)
	}
	var proErr *ProRequiredError
	if !errors.As(err, &proErr) {
		t.Fatalf("expected *ProRequiredError, got %T", err)
	}
	if proErr.Reason != "catalog_update_requires_plus" || proErr.VaultFreeLimit != 5 || len(proErr.VaultImportedIDs) != 2 {
		t.Fatalf("expected reason=catalog_update_requires_plus + vault_free_limit=5, got %+v", proErr)
	}
	meta := proErr.SyncMeta()
	if meta.HasCatalogChanges == nil || !*meta.HasCatalogChanges ||
		meta.AddedProvidersCount != 2 || meta.AddedModelsCount != 5 || meta.DeprecatedModelsCount != 1 || meta.DeprecatedProvidersCount != 1 ||
		len(meta.FreeCatalogSlugs) != 2 || meta.FreeProviderCount != 2 || meta.PlusProviderCount != 17 ||
		meta.VaultRequiresPlus != nil {
		t.Fatalf("unexpected ProRequiredError SyncMeta: %+v", meta)
	}
	if mgr.Status().IsPro {
		t.Fatal("expected session downgraded to free after 403 FetchSync")
	}

	// Verify CloudProvider deprecated fields & SyncResponse not_modified wire serialization.
	raw := `{"catalog_version":"2026-12-07","not_modified":true,"providers":[{"cloud_id":"curated:nvidia-nim","slug":"nvidia-nim","name":"NVIDIA NIM","source":"freellm_curated","gateway_type":"openai_chat","base_url":"https://integrate.api.nvidia.com/v1","model_ids":["m-new"],"deprecated_model_ids":["m-old"],"provider_deprecated":true}]}`
	var decoded SyncResponse
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
		t.Fatalf("unmarshal SyncResponse failed: %v", err)
	}
	if !decoded.NotModified || len(decoded.Providers) != 1 || !decoded.Providers[0].ProviderDeprecated || len(decoded.Providers[0].DeprecatedModelIDs) != 1 || decoded.Providers[0].DeprecatedModelIDs[0] != "m-old" {
		t.Fatalf("unexpected decoded SyncResponse: %+v", decoded)
	}
}
