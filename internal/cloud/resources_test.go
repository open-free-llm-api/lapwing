package cloud

import (
	"context"
	"encoding/json"
	"github.com/open-free-llm-api/lapwing/internal/config"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestAccountRefreshPersistsPreferencesAndExpiry(t *testing.T) {
	var pro atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture" {
			w.WriteHeader(401)
			return
		}
		_ = json.NewEncoder(w).Encode(AccountState{Account: &CloudAccount{ID: "user", IsPro: pro.Load()}, CatalogClaimed: true, CatalogVersion: "snapshot-v1"})
	}))
	defer srv.Close()
	db := openTestDB(t)
	m := NewManager(db, srv.Client())
	m.SetBaseURL(srv.URL)
	m.session = Session{LoggedIn: true, Token: "fixture", UserID: "user"}
	if _, err := m.RefreshAccount(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := m.SetAutoSync(true); err != ErrProRequired {
		t.Fatal("free account enabled auto sync")
	}
	pro.Store(true)
	if _, err := m.RefreshAccount(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := m.SetAutoSync(true); err != nil {
		t.Fatal(err)
	}
	reloaded := NewManager(db, srv.Client())
	if !reloaded.Status().AutoSync || !reloaded.Status().CatalogClaimed {
		t.Fatal("preferences not persisted")
	}
	m.MarkImported("local-v2", false)
	pro.Store(false)
	if _, err := m.RefreshAccount(context.Background()); err != nil {
		t.Fatal(err)
	}
	if m.Status().AutoSync || m.Status().IsPro || m.Status().CatalogVersion != "local-v2" {
		t.Fatal("expiry must stop sync but preserve imported version")
	}
	m.Logout(context.Background())
	fresh := NewManager(db, srv.Client())
	if fresh.Status().CatalogVersion != "local-v2" || fresh.Status().LoggedIn {
		t.Fatal("logout erased directory date")
	}

}
func TestUpsertResourcesPreservesUnrelatedProvidersAndKeys(t *testing.T) {
	on := true
	original := &config.Config{Providers: []config.ProviderConfig{{Name: "manual", APIKey: "manual-key", Source: config.SourceManual}}, ActiveProviders: []string{"manual"}}
	catalog := CloudProvider{CloudID: "curated:groq", Name: "groq", Source: config.SourceFreeLLMCurated, GatewayType: "openai_chat", BaseURL: "https://api.groq.com/v1", ModelIDs: []string{"v1"}}
	vault := CloudProvider{CloudID: "vault:key1", Name: "vault", Source: config.SourceFreeLLMVault, GatewayType: "openai_chat", BaseURL: "https://api.groq.com/v1", APIKey: "first-key", Enabled: &on}
	next, _ := UpsertImportedProviders(original, []CloudProvider{catalog, vault}, "a")
	next.Providers[1].APIKey = "locally-added-key"
	catalog.ModelIDs = []string{"v2"}
	next, _ = UpsertImportedProviders(next, []CloudProvider{catalog}, "a")
	if len(next.Providers) != 3 || next.Providers[0].APIKey != "manual-key" || next.Providers[1].APIKey != "locally-added-key" || next.Providers[2].APIKey != "first-key" {
		t.Fatal("partial import erased unrelated configuration")
	}
	if len(next.ActiveProviders) != 2 {
		t.Fatal("catalog auto-activated")
	}
	vault.APIKey = "rotated-key"
	next, _ = UpsertImportedProviders(next, []CloudProvider{vault}, "a")
	if len(next.Providers) != 3 || next.Providers[2].APIKey != "rotated-key" {
		t.Fatal("reimport not idempotent")
	}
	next.Providers[2].BaseURL = "https://user-edited.example/v1"
	vault.APIKey = "private-refresh"
	next, _ = UpsertImportedProviders(next, []CloudProvider{vault}, "a")
	if next.Providers[2].APIKey != "rotated-key" {
		t.Fatal("refreshed credentials sent to locally changed destination")
	}
	next, _ = UpsertImportedProviders(next, []CloudProvider{vault}, "b")
	if len(next.Providers) != 4 || next.Providers[2].CloudID == next.Providers[3].CloudID {
		t.Fatal("accounts share vault identity")
	}

	// Omitted model_count in Vault resource summary must remain nil / omitted on JSON re-encode
	raw := []byte(`{"kind":"vault","providers":[{"id":"v1","name":"groq","base_url":"https://api.groq.com/openai/v1"}]}`)
	var preview ResourcePreview
	if err := json.Unmarshal(raw, &preview); err != nil {
		t.Fatal(err)
	}
	if len(preview.Providers) != 1 || preview.Providers[0].ModelCount != nil {
		t.Fatalf("expected nil ModelCount when omitted, got %+v", preview.Providers)
	}
	encoded, _ := json.Marshal(preview)
	if strings.Contains(string(encoded), "model_count") {
		t.Fatalf("expected omitted model_count not serialized as 0, got %s", string(encoded))
	}
}

func TestUpsertPreservesLocalModelsAndPreviewDiffAndShrinkageGuard(t *testing.T) {
	cfg := &config.Config{
		Providers: []config.ProviderConfig{
			{Name: "Groq", Source: config.SourceFreeLLMCurated, CloudID: "curated:groq", Type: "openai_chat", BaseURL: "https://api.groq.com/v1", Models: []string{"local-fetched-1", "local-fetched-2"}},
			{Name: "CustomOR", Source: config.SourceFreeLLMCurated, CloudID: "curated:openrouter", Type: "openai_chat", BaseURL: "https://my-proxy.example/v1", Models: []string{"m-local"}},
			{Name: "RemovedUpstream", Source: config.SourceFreeLLMCurated, CloudID: "curated:old", Type: "openai_chat", BaseURL: "https://old.example/v1", Models: []string{"m-old"}},
			{Name: "Nvidia", Source: config.SourceFreeLLMCurated, CloudID: "curated:nvidia", Type: "openai_chat", BaseURL: "https://nvidia.example/v1"},
		},
	}

	// Updating an existing curated provider must keep locally fetched Models untouched;
	// adding a brand new provider starts with an empty Models slice so the user fetches locally.
	next, _ := UpsertImportedProviders(cfg, []CloudProvider{
		{CloudID: "curated:groq", Name: "Groq", Source: config.SourceFreeLLMCurated, GatewayType: "openai_chat", BaseURL: "https://api.groq.com/v1", ModelIDs: []string{"cloud-v2"}},
		{CloudID: "curated:mistral", Name: "Mistral", Source: config.SourceFreeLLMCurated, GatewayType: "openai_chat", BaseURL: "https://api.mistral.ai/v1", ModelIDs: []string{"mistral-small"}},
	}, "u1")
	if len(next.Providers[0].Models) != 2 || next.Providers[0].Models[0] != "local-fetched-1" {
		t.Fatalf("expected existing local Models preserved, got %+v", next.Providers[0].Models)
	}
	if len(next.Providers[4].Models) != 0 {
		t.Fatalf("expected newly imported cloud provider Models to start empty, got %+v", next.Providers[4].Models)
	}

	// Preview diff annotation marks existing, custom (edited URL), new, and local_only_count.
	preview := &ResourcePreview{
		Kind:           "catalog",
		CatalogVersion: "2026-12-05",
		Providers: []ResourceSummary{
			{ID: "groq", Name: "Groq", BaseURL: "https://api.groq.com/v1"},
			{ID: "openrouter", Name: "OpenRouter", BaseURL: "https://openrouter.ai/api/v1"},
			{ID: "mistral", Name: "Mistral", BaseURL: "https://api.mistral.ai/v1"},
		},
	}
	AnnotateResourcePreview(preview, cfg, "u1", "2026-12-04")
	if preview.LocalCatalogVersion != "2026-12-04" || preview.LocalOnlyCount != 2 {
		t.Fatalf("unexpected preview metadata: %+v", preview)
	}
	if preview.Providers[0].DiffStatus != "existing" || preview.Providers[1].DiffStatus != "custom" || preview.Providers[2].DiffStatus != "new" {
		t.Fatalf("unexpected diff statuses: %+v", preview.Providers)
	}

	// Shrinkage circuit breaker blocks empty or <50% catalog responses.
	if err := ValidateCatalogSyncShrinkage(cfg, nil); err == nil {
		t.Fatal("expected empty catalog payload to be rejected")
	}
	if err := ValidateCatalogSyncShrinkage(cfg, []CloudProvider{
		{CloudID: "curated:groq", Source: config.SourceFreeLLMCurated},
	}); err == nil {
		t.Fatal("expected >50% catalog shrinkage (4 -> 1) to be rejected")
	}
	if err := ValidateCatalogSyncShrinkage(cfg, []CloudProvider{
		{CloudID: "curated:groq", Source: config.SourceFreeLLMCurated},
		{CloudID: "curated:openrouter", Source: config.SourceFreeLLMCurated},
		{CloudID: "curated:nvidia", Source: config.SourceFreeLLMCurated},
	}); err != nil {
		t.Fatalf("expected normal catalog update (4 -> 3) to pass, got %v", err)
	}
}

type stubRoundTripper struct {
	fn func(*http.Request) (*http.Response, error)
}

func (s stubRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	return s.fn(r)
}

func TestRefreshAccountIsProPlanParityAndActionableErrors(t *testing.T) {
	for _, tc := range []struct {
		name    string
		isPro   bool
		plan    string
		wantPro bool
	}{
		{"pro flag true", true, "free", true},
		{"plan pro with flag false", false, "pro", true},
		{"plan Plus mixed case with flag false", false, "Plus", true},
		{"plan lifetime with flag false", false, "lifetime", true},
		{"plan free with flag false", false, "free", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_ = json.NewEncoder(w).Encode(AccountState{
					Account:        &CloudAccount{ID: "u1", IsPro: tc.isPro, Plan: tc.plan},
					CatalogClaimed: true,
				})
			}))
			defer srv.Close()

			m := NewManager(openTestDB(t), srv.Client())
			m.SetBaseURL(srv.URL)
			m.session = Session{LoggedIn: true, Token: "secret-tok-123", UserID: "u1", AutoSync: true}

			state, err := m.RefreshAccount(context.Background())
			if err != nil {
				t.Fatalf("RefreshAccount failed: %v", err)
			}
			if state.Account.IsPro != tc.wantPro || m.Status().IsPro != tc.wantPro {
				t.Fatalf("IsPro mismatch for (%v, %q): account=%v session=%v want=%v", tc.isPro, tc.plan, state.Account.IsPro, m.Status().IsPro, tc.wantPro)
			}
			if !tc.wantPro && m.Status().AutoSync {
				t.Fatal("expected AutoSync disabled for non-Pro account")
			}
		})
	}

	// Timeout error produces actionable message without leaking secret token or internal URL.
	timeoutClient := &http.Client{
		Transport: stubRoundTripper{fn: func(r *http.Request) (*http.Response, error) {
			return nil, context.DeadlineExceeded
		}},
	}
	mTimeout := NewManager(openTestDB(t), timeoutClient)
	mTimeout.SetBaseURL("https://secret-cloud.internal")
	mTimeout.session = Session{LoggedIn: true, Token: "secret-bearer-token-999", UserID: "u1"}
	_, err := mTimeout.RefreshAccount(context.Background())
	if err == nil || !strings.Contains(err.Error(), "timed out") || !strings.Contains(err.Error(), "proxy") {
		t.Fatalf("expected actionable timeout error, got: %v", err)
	}
	if strings.Contains(err.Error(), "secret-bearer-token-999") || strings.Contains(err.Error(), "secret-cloud.internal") {
		t.Fatalf("timeout error leaked secret/URL: %v", err)
	}

	// Network/connection error produces actionable message without leaking secret token or internal URL.
	netClient := &http.Client{
		Transport: stubRoundTripper{fn: func(r *http.Request) (*http.Response, error) {
			return nil, http.ErrHandlerTimeout
		}},
	}
	mNet := NewManager(openTestDB(t), netClient)
	mNet.SetBaseURL("https://secret-cloud.internal")
	mNet.session = Session{LoggedIn: true, Token: "secret-bearer-token-999", UserID: "u1"}
	_, err = mNet.RefreshAccount(context.Background())
	if err == nil || !strings.Contains(err.Error(), "FreeLLM.net") || !strings.Contains(err.Error(), "proxy") {
		t.Fatalf("expected actionable network error, got: %v", err)
	}
	if strings.Contains(err.Error(), "secret-bearer-token-999") || strings.Contains(err.Error(), "secret-cloud.internal") {
		t.Fatalf("network error leaked secret/URL: %v", err)
	}
}
