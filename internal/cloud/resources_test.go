package cloud

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/open-free-llm-api/lapwing/internal/config"
	"net/http"
	"net/http/httptest"
	"reflect"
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
		t.Fatalf("keyless catalog import must stay inactive while manual + keyed vault stay active, got %v", next.ActiveProviders)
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

func TestUpsertExplicitlyDisabledProviderStaysInactive(t *testing.T) {
	off := false
	base := &config.Config{}
	// Vault entries carry real account state: enabled:false is honored, and ActiveProviders
	// must be materialized as a non-nil empty slice (not nil, which means all active).
	disabled := CloudProvider{CloudID: "vault:off", Name: "off", Source: config.SourceFreeLLMVault, GatewayType: "openai_chat", BaseURL: "https://example.com/v1", APIKey: "k", ModelIDs: []string{"m"}, Enabled: &off}
	next, _ := UpsertImportedProviders(base, []CloudProvider{disabled}, "a")
	if len(next.Providers) != 1 {
		t.Fatal("disabled provider should still be imported")
	}
	if next.ActiveProviders == nil || len(next.ActiveProviders) != 0 {
		t.Fatalf("explicitly disabled vault provider must materialize non-nil empty ActiveProviders, got %#v", next.ActiveProviders)
	}
	// Keyless curated entries must stay inactive regardless of enabled flag, and preserve
	// existing implicitly-active providers when base.ActiveProviders == nil.
	on := true
	baseWithManual := &config.Config{
		ActiveProviders: nil,
		Providers: []config.ProviderConfig{
			{Name: "manual-ok", Source: config.SourceManual, Type: "openai_chat", BaseURL: "https://manual.example/v1", APIKey: "sk-manual"},
		},
	}
	stamped := CloudProvider{CloudID: "curated:stamped", Name: "stamped", Source: config.SourceFreeLLMCurated, GatewayType: "openai_chat", BaseURL: "https://example.com/v1", ModelIDs: []string{"m"}, Enabled: &on}
	next, _ = UpsertImportedProviders(baseWithManual, []CloudProvider{stamped}, "a")
	if next.ActiveProviders == nil || !reflect.DeepEqual(next.ActiveProviders, []string{"manual-ok"}) {
		t.Fatalf("expected ActiveProviders=[manual-ok] excluding keyless curated import, got %#v", next.ActiveProviders)
	}
	// Clearing an existing Vault provider's APIKey during sync must deactivate it.
	keyedVault := CloudProvider{CloudID: "vault:rot", Name: "rot", Source: config.SourceFreeLLMVault, GatewayType: "openai_chat", BaseURL: "https://example.com/v1", APIKey: "sk-1", ModelIDs: []string{"m"}, Enabled: &on}
	withVault, _ := UpsertImportedProviders(&config.Config{ActiveProviders: []string{}}, []CloudProvider{keyedVault}, "a")
	if !reflect.DeepEqual(withVault.ActiveProviders, []string{"rot"}) {
		t.Fatalf("expected keyed vault active initially, got %#v", withVault.ActiveProviders)
	}
	keyedVault.APIKey = ""
	clearedVault, _ := UpsertImportedProviders(withVault, []CloudProvider{keyedVault}, "a")
	if clearedVault.ActiveProviders == nil || len(clearedVault.ActiveProviders) != 0 {
		t.Fatalf("expected vault provider deactivated when sync clears its API key, got %#v", clearedVault.ActiveProviders)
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

	// Updating an existing curated provider preserves locally fetched Models AND additively appends new cloud models;
	// adding a brand new provider populates curated free models and tracks AddedModelsCount.
	next, syncRes := UpsertImportedProviders(cfg, []CloudProvider{
		{CloudID: "curated:groq", Name: "Groq", Source: config.SourceFreeLLMCurated, GatewayType: "openai_chat", BaseURL: "https://api.groq.com/v1", ModelIDs: []string{"cloud-v2"}},
		{CloudID: "curated:mistral", Name: "Mistral", Source: config.SourceFreeLLMCurated, GatewayType: "openai_chat", BaseURL: "https://api.mistral.ai/v1", ModelIDs: []string{"mistral-small"}},
	}, "u1")
	wantGroqModels := []string{"local-fetched-1", "local-fetched-2", "cloud-v2"}
	if !reflect.DeepEqual(next.Providers[0].Models, wantGroqModels) {
		t.Fatalf("expected existing local Models preserved plus new cloud model %v, got %+v", wantGroqModels, next.Providers[0].Models)
	}
	wantMistralModels := []string{"mistral-small"}
	if !reflect.DeepEqual(next.Providers[4].Models, wantMistralModels) {
		t.Fatalf("expected newly imported cloud provider Models populated %v, got %+v", wantMistralModels, next.Providers[4].Models)
	}
	if syncRes.AddedCount != 1 || syncRes.UpdatedCount != 1 || syncRes.AddedModelsCount != 2 {
		t.Fatalf("unexpected sync result counts: %+v", syncRes)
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
	// Tombstone ProviderDeprecated entries must not bypass the shrinkage circuit breaker.
	if err := ValidateCatalogSyncShrinkage(cfg, []CloudProvider{
		{CloudID: "curated:groq", Source: config.SourceFreeLLMCurated},
		{CloudID: "curated:openrouter", Source: config.SourceFreeLLMCurated, ProviderDeprecated: true},
		{CloudID: "curated:nvidia", Source: config.SourceFreeLLMCurated, ProviderDeprecated: true},
		{CloudID: "curated:old", Source: config.SourceFreeLLMCurated, ProviderDeprecated: true},
	}); err == nil {
		t.Fatal("expected shrinkage guard to reject payload where >50% of providers are deprecated tombstones")
	}
}

func TestUpsertModelLevelMergeDeprecationRecoveryAndManualIsolation(t *testing.T) {
	manualBefore := config.ProviderConfig{
		Name:        "MyManualGroq",
		Label:       "Manual Label",
		Type:        "openai_chat",
		Source:      config.SourceManual,
		CloudID:     "curated:groq", // Even with matching CloudID/BaseURL, manual must NEVER be touched!
		BaseURL:     "https://api.groq.com/v1",
		APIKey:      "sk-manual-secret",
		Models:      []string{"llama-3.1-8b-instant", "custom-manual-model"},
		ModelStatus: map[string]config.ModelHealth{"llama-3.1-8b-instant": {Available: true}},
		ModelQuotas: map[string]config.QuotaSpec{"llama-3.1-8b-instant": {RPM: 100}},
	}
	importedBefore := config.ProviderConfig{
		Name:        "MyDeepLinkImport",
		Label:       "Imported Label",
		Type:        "openai_chat",
		Source:      config.SourceImported,
		CloudID:     "curated:retired",
		BaseURL:     "https://retired.example/v1",
		APIKey:      "sk-imported-secret",
		Models:      []string{"old-retired-model"},
		ModelStatus: map[string]config.ModelHealth{"old-retired-model": {Available: true}},
	}
	cfg := &config.Config{
		ActiveProviders: []string{"MyManualGroq", "MyDeepLinkImport", "Groq", "RetiredCloud"},
		Providers: []config.ProviderConfig{
			manualBefore,
			importedBefore,
			{
				Name:    "Groq",
				Label:   "Groq Old",
				Type:    "openai_chat",
				Source:  config.SourceFreeLLMCurated,
				CloudID: "curated:groq",
				BaseURL: "https://api.groq.com/v1",
				APIKey:  "gsk-user-owned",
				Models:  []string{"user-custom-model", "Llama-3.1-8B-Instant", "reactivated-model", "user-disabled-model"},
				ModelStatus: map[string]config.ModelHealth{
					"reactivated-model":   {Available: false, Error: CloudDeprecatedErrorMessage, UpdatedAt: 100},
					"user-disabled-model": {Available: false, Error: "manually disabled by user", UpdatedAt: 100},
				},
				ModelQuotas: map[string]config.QuotaSpec{
					"user-custom-model": {RPM: 50},
				},
			},
			{
				Name:    "RetiredCloud",
				Label:   "Retired Cloud",
				Type:    "openai_chat",
				Source:  config.SourceFreeLLMCurated,
				CloudID: "curated:retired",
				BaseURL: "https://retired.example/v1",
				APIKey:  "sk-keep-user-key",
				Models:  []string{"old-retired-model"},
			},
		},
	}

	incoming := []CloudProvider{
		{
			CloudID:     "curated:groq",
			Name:        "Groq",
			DisplayName: "Groq Free",
			Source:      config.SourceFreeLLMCurated,
			GatewayType: "openai_chat",
			BaseURL:     "https://api.groq.com/v1",
			Models: []CloudModel{
				{ID: "reactivated-model", QuotaSpec: &config.QuotaSpec{RPM: 30}},
				{ID: "user-disabled-model"},
				{ID: "llama-3.3-70b-versatile", QuotaSpec: &config.QuotaSpec{RPM: 20, RPD: 1000}},
			},
			ModelIDs: []string{"USER-CUSTOM-MODEL", "qwen-qwq-32b"},
			DeprecatedModelIDs: []string{
				"llama-3.1-8b-instant", // Case-insensitive match against existing "Llama-3.1-8B-Instant"
				"never-had-this-model", // Must NOT be added to Models or ModelStatus
			},
		},
		{
			CloudID:            "curated:retired",
			Name:               "RetiredCloud",
			Source:             config.SourceFreeLLMCurated,
			ProviderDeprecated: true,
			DeprecatedModelIDs: []string{"old-retired-model", "unknown-retired"},
		},
		{
			CloudID:            "curated:never-existed-deprecated",
			Name:               "BrandNewDeprecated",
			Source:             config.SourceFreeLLMCurated,
			GatewayType:        "openai_chat",
			BaseURL:            "https://dead.example/v1",
			ProviderDeprecated: true,
			ModelIDs:           []string{"dead-model"},
		},
		{
			CloudID:            "curated:cerebras",
			Name:               "Cerebras",
			DisplayName:        "Cerebras Free",
			Source:             config.SourceFreeLLMCurated,
			GatewayType:        "openai_chat",
			BaseURL:            "https://api.cerebras.ai/v1",
			ModelIDs:           []string{"llama3.1-8b", "qwen-3-32b", "already-dead"},
			DeprecatedModelIDs: []string{"already-dead"},
		},
	}

	next, res := UpsertImportedProviders(cfg, incoming, "u1")

	// 1. Manual & imported providers MUST be 100% untouched.
	if !reflect.DeepEqual(next.Providers[0], manualBefore) {
		t.Fatalf("manual provider was modified!\ngot:  %+v\nwant: %+v", next.Providers[0], manualBefore)
	}
	if !reflect.DeepEqual(next.Providers[1], importedBefore) {
		t.Fatalf("imported provider was modified!\ngot:  %+v\nwant: %+v", next.Providers[1], importedBefore)
	}

	// 2. Existing cloud provider additive merge + recovery + deprecation.
	groq := next.Providers[2]
	wantGroqModels := []string{"user-custom-model", "Llama-3.1-8B-Instant", "reactivated-model", "user-disabled-model", "llama-3.3-70b-versatile", "qwen-qwq-32b"}
	if !reflect.DeepEqual(groq.Models, wantGroqModels) {
		t.Fatalf("groq models mismatch:\ngot:  %v\nwant: %v", groq.Models, wantGroqModels)
	}
	if groq.APIKey != "gsk-user-owned" {
		t.Fatalf("groq user APIKey was modified: %q", groq.APIKey)
	}
	// Deprecated model present on provider -> disabled under exact existing key.
	depSt, ok := groq.ModelStatus["Llama-3.1-8B-Instant"]
	if !ok || depSt.Available || !strings.HasPrefix(depSt.Error, CloudDeprecatedErrorPrefix) || depSt.UpdatedAt == 0 {
		t.Fatalf("expected Llama-3.1-8B-Instant disabled with cloud_deprecated prefix, got ok=%v st=%+v", ok, depSt)
	}
	// Deprecated model NOT present on provider -> must NOT pollute Models or ModelStatus.
	if _, polluted := groq.ModelStatus["never-had-this-model"]; polluted {
		t.Fatalf("unexpected pollution of ModelStatus with unknown deprecated model: %+v", groq.ModelStatus)
	}
	// Re-activated model -> stale cloud_deprecated status cleared.
	if _, stillDisabled := groq.ModelStatus["reactivated-model"]; stillDisabled {
		t.Fatalf("expected reactivated-model cloud_deprecated status cleared, got %+v", groq.ModelStatus["reactivated-model"])
	}
	// User-disabled model -> non-cloud disable preserved.
	if userSt, ok := groq.ModelStatus["user-disabled-model"]; !ok || userSt.Available || userSt.Error != "manually disabled by user" {
		t.Fatalf("expected non-cloud disabled status preserved, got ok=%v st=%+v", ok, userSt)
	}
	// Existing + incoming quotas merged.
	if groq.ModelQuotas["user-custom-model"].RPM != 50 || groq.ModelQuotas["llama-3.3-70b-versatile"].RPM != 20 {
		t.Fatalf("expected quotas merged losslessly, got %+v", groq.ModelQuotas)
	}

	// 3. Deprecated cloud provider deactivated non-destructively (keeps entry, key, label).
	retired := next.Providers[3]
	if retired.APIKey != "sk-keep-user-key" || retired.Label != "Retired Cloud" {
		t.Fatalf("deprecated provider entry/key/label damaged: %+v", retired)
	}
	if st, ok := retired.ModelStatus["old-retired-model"]; !ok || st.Available || !strings.HasPrefix(st.Error, CloudDeprecatedErrorPrefix) {
		t.Fatalf("expected old-retired-model disabled, got ok=%v st=%+v", ok, st)
	}
	// RetiredCloud is removed; the brand-new keyless Cerebras import stays inactive
	// until the user fills in an API key.
	wantActive := []string{"MyManualGroq", "MyDeepLinkImport", "Groq"}
	if !reflect.DeepEqual(next.ActiveProviders, wantActive) {
		t.Fatalf("expected RetiredCloud removed from ActiveProviders, got %v want %v", next.ActiveProviders, wantActive)
	}

	// 4. Brand-new already-deprecated provider NOT created; brand-new active provider created with active models only.
	if len(next.Providers) != 5 {
		t.Fatalf("expected 5 providers (brand-new deprecated skipped), got %d: %+v", len(next.Providers), next.Providers)
	}
	cerebras := next.Providers[4]
	wantCerebrasModels := []string{"llama3.1-8b", "qwen-3-32b"}
	if cerebras.Name != "Cerebras" || !reflect.DeepEqual(cerebras.Models, wantCerebrasModels) {
		t.Fatalf("unexpected new provider Cerebras: %+v", cerebras)
	}

	// 5. Verify counts: +1 provider (Cerebras), +4 models (2 on Groq + 2 on Cerebras), 2 deprecated models (1 Groq + 1 RetiredCloud), 1 deprecated provider.
	if res.AddedCount != 1 || res.UpdatedCount != 2 || res.AddedModelsCount != 4 || res.DeprecatedModelsCount != 2 || res.DeprecatedProvidersCount != 1 {
		t.Fatalf("unexpected SyncResult counts: %+v", res)
	}

	// 6. Re-running exact same sync is idempotent: 0 new models, 0 newly deprecated models, 0 newly deprecated providers.
	next2, res2 := UpsertImportedProviders(next, incoming, "u1")
	if res2.AddedCount != 0 || res2.AddedModelsCount != 0 || res2.DeprecatedModelsCount != 0 || res2.DeprecatedProvidersCount != 0 {
		t.Fatalf("expected idempotent re-sync with zero delta counts, got %+v", res2)
	}
	if !reflect.DeepEqual(next2.ActiveProviders, wantActive) {
		t.Fatalf("re-sync changed ActiveProviders: %v", next2.ActiveProviders)
	}
}

func TestUpsertDeprecatedProviderWithNilActiveProvidersAndEmptyActiveSlice(t *testing.T) {
	// Case 1: ActiveProviders == nil (all providers implicitly active) -> must materialize explicit slice excluding deprecated provider.
	cfgNil := &config.Config{
		ActiveProviders: nil,
		Providers: []config.ProviderConfig{
			{Name: "Manual", Source: config.SourceManual, Type: "openai_chat", BaseURL: "https://manual.example/v1"},
			{Name: "DeadCloud", Source: config.SourceFreeLLMCurated, CloudID: "curated:dead", Type: "openai_chat", BaseURL: "https://dead.example/v1", APIKey: "keep-me"},
		},
	}
	nextNil, resNil := UpsertImportedProviders(cfgNil, []CloudProvider{
		{CloudID: "curated:dead", Source: config.SourceFreeLLMCurated, ProviderDeprecated: true},
	}, "u1")
	if resNil.DeprecatedProvidersCount != 1 {
		t.Fatalf("expected DeprecatedProvidersCount=1, got %+v", resNil)
	}
	if nextNil.ActiveProviders == nil || !reflect.DeepEqual(nextNil.ActiveProviders, []string{"Manual"}) {
		t.Fatalf("expected ActiveProviders materialized to [Manual], got %#v", nextNil.ActiveProviders)
	}

	// Case 2: Only provider is deprecated -> ActiveProviders must become non-nil empty slice []string{} (not nil!).
	cfgOnly := &config.Config{
		ActiveProviders: []string{"DeadCloud"},
		Providers: []config.ProviderConfig{
			{Name: "DeadCloud", Source: config.SourceFreeLLMCurated, CloudID: "curated:dead", Type: "openai_chat", BaseURL: "https://dead.example/v1", APIKey: "keep-me"},
		},
	}
	nextOnly, resOnly := UpsertImportedProviders(cfgOnly, []CloudProvider{
		{CloudID: "curated:dead", Source: config.SourceFreeLLMCurated, ProviderDeprecated: true},
	}, "u1")
	if resOnly.DeprecatedProvidersCount != 1 {
		t.Fatalf("expected DeprecatedProvidersCount=1, got %+v", resOnly)
	}
	if nextOnly.ActiveProviders == nil || len(nextOnly.ActiveProviders) != 0 {
		t.Fatalf("expected non-nil empty ActiveProviders slice, got %#v", nextOnly.ActiveProviders)
	}
}

func TestPublicCatalogAndPreviewRestoreAndProRequiredMetadata(t *testing.T) {
	boolPtr := func(b bool) *bool { return &b }
	intPtr := func(n int) *int { return &n }

	var (
		gotPublicAuth    string
		gotPublicAPIVer  string
		gotAccountAPIVer string
		gotPreviewAPIVer string
		gotImportAPIVer  string
		gotRestoreQuery  string
		gotImportMode    string
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/gateway/account":
			gotAccountAPIVer = r.Header.Get(catalogAPIVersionHeader)
			_ = json.NewEncoder(w).Encode(AccountState{
				Account:           &CloudAccount{ID: "u1", IsPro: false, Plan: "free"},
				CatalogClaimed:    true,
				CatalogVersion:    "2026-12-07",
				FreeCatalogSlugs:  []string{"nvidia-nim", "openrouter"},
				FreeProviderCount: 2,
				PlusProviderCount: 17,
				VaultFreeLimit:    5,
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/gateway/public-catalog":
			gotPublicAuth = r.Header.Get("Authorization")
			gotPublicAPIVer = r.Header.Get(catalogAPIVersionHeader)
			providers := []ResourceSummary{
				{ID: "curated:nvidia-nim", Slug: "nvidia-nim", Name: "NVIDIA NIM", BaseURL: "https://integrate.api.nvidia.com/v1", ModelCount: intPtr(83), FreeEligible: boolPtr(true)},
				{ID: "curated:openrouter", Slug: "openrouter", Name: "OpenRouter", BaseURL: "https://openrouter.ai/api/v1", ModelCount: intPtr(60), FreeEligible: boolPtr(true)},
			}
			for i := 0; i < 17; i++ {
				slug := "plus-prov-" + string(rune('a'+i))
				providers = append(providers, ResourceSummary{
					ID:           "curated:" + slug,
					Name:         "Plus " + slug,
					ModelCount:   intPtr(10),
					FreeEligible: boolPtr(false),
				})
			}
			_ = json.NewEncoder(w).Encode(ResourcePreview{
				CatalogVersion:     "2026-12-07",
				FreeCatalogSlugs:   []string{"nvidia-nim", "openrouter"},
				FreeProviderCount:  2,
				PlusProviderCount:  17,
				TotalProviderCount: 19,
				TotalModelCount:    313,
				VaultFreeLimit:     5,
				Providers:          providers,
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/gateway/resources":
			gotPreviewAPIVer = r.Header.Get(catalogAPIVersionHeader)
			gotRestoreQuery = r.URL.Query().Get("restore")
			_ = json.NewEncoder(w).Encode(ResourcePreview{
				Kind:                     "catalog",
				CatalogVersion:           "2026-12-07",
				CatalogClaimed:           true,
				LastCatalogSyncAt:        "2026-11-22T00:00:00Z",
				CanFreeSync:              boolPtr(false),
				HasCatalogChanges:        boolPtr(true),
				AddedProvidersCount:      0,
				AddedModelsCount:         3,
				DeprecatedModelsCount:    2,
				DeprecatedProvidersCount: 0,
				FreeCatalogSlugs:         []string{"nvidia-nim", "openrouter"},
				FreeProviderCount:        2,
				PlusProviderCount:        17,
				VaultFreeLimit:           5,
				VaultImportedIDs:         []string{"k1", "k2", "k3", "k4", "k5"},
				Providers: []ResourceSummary{
					{
						ID:               "curated:nvidia-nim",
						Slug:             "nvidia-nim",
						Name:             "NVIDIA NIM",
						BaseURL:          "https://integrate.api.nvidia.com/v1",
						ModelCount:       intPtr(2),
						FreeEligible:     boolPtr(true),
						Models:           []string{"llama-3.3-70b", "qwen-3-32b"},
						AddedModels:      []string{"qwen-3-32b"},
						DeprecatedModels: []string{"llama-3.1-8b"},
					},
					{
						ID:           "curated:groq",
						Name:         "Groq",
						ModelCount:   intPtr(12),
						FreeEligible: boolPtr(false),
					},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/gateway/resources":
			gotImportAPIVer = r.Header.Get(catalogAPIVersionHeader)
			var body struct {
				Kind string   `json:"kind"`
				Mode string   `json:"mode"`
				IDs  []string `json:"ids"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			gotImportMode = body.Mode
			if body.Kind == "vault" {
				if len(body.IDs) == 1 && body.IDs[0] == "k6" {
					w.WriteHeader(http.StatusForbidden)
					_ = json.NewEncoder(w).Encode(map[string]any{
						"error":              "Free accounts can sync up to 5 Vault keys. Upgrade to Plus for unlimited Vault sync.",
						"code":               "pro_required",
						"vault_free_limit":   5,
						"vault_imported_ids": []string{"k1", "k2", "k3", "k4", "k5"},
					})
					return
				}
				_ = json.NewEncoder(w).Encode(SyncResponse{
					Providers: []CloudProvider{
						{CloudID: "vault:k1", Name: "Vault1", Source: config.SourceFreeLLMVault, GatewayType: "openai_chat", BaseURL: "https://api.groq.com/v1", APIKey: "sk-v1"},
					},
				})
				return
			}
			if body.Mode == "update" {
				w.WriteHeader(http.StatusForbidden)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"error":                   "Free accounts include one initial sync for NVIDIA NIM and OpenRouter. Upgrade to FreeLLM Plus to sync new model updates and unlock all curated providers.",
					"code":                    "pro_required",
					"reason":                  "catalog_update_requires_plus",
					"can_free_sync":           false,
					"has_catalog_changes":     true,
					"added_models_count":      3,
					"deprecated_models_count": 2,
					"free_catalog_slugs":      []string{"nvidia-nim", "openrouter"},
					"free_provider_count":     2,
					"plus_provider_count":     17,
				})
				return
			}
			if body.Mode == "claim" && len(body.IDs) == 1 && body.IDs[0] == "curated:groq" {
				w.WriteHeader(http.StatusForbidden)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"error":               "FreeLLM Plus is required to sync additional curated providers.",
					"code":                "pro_required",
					"reason":              "plus_provider_selected",
					"free_catalog_slugs":  []string{"nvidia-nim", "openrouter"},
					"free_provider_count": 2,
					"plus_provider_count": 17,
				})
				return
			}
			if body.Mode == "claim" {
				// Non-JSON 403 must never leak raw upstream text/secrets.
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte("raw upstream secret=sk-top-secret-leak"))
				return
			}
			_ = json.NewEncoder(w).Encode(SyncResponse{
				CatalogVersion: "2026-11-22",
				NotModified:    false,
				Providers: []CloudProvider{
					{CloudID: "curated:nvidia-nim", Slug: "nvidia-nim", Name: "NVIDIA NIM", Source: config.SourceFreeLLMCurated, GatewayType: "openai_chat", BaseURL: "https://integrate.api.nvidia.com/v1", ModelIDs: []string{"llama-3.3-70b"}},
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	// 1. FetchPublicCatalog works WITHOUT login and sends no Authorization header.
	m := NewManager(openTestDB(t), srv.Client())
	m.SetBaseURL(srv.URL)
	pub, err := m.FetchPublicCatalog(context.Background())
	if err != nil {
		t.Fatalf("FetchPublicCatalog failed: %v", err)
	}
	if gotPublicAuth != "" {
		t.Fatalf("expected no Authorization header on public catalog request, got %q", gotPublicAuth)
	}
	if gotPublicAPIVer != "2" {
		t.Fatalf("expected %s=2 on FetchPublicCatalog, got %q", catalogAPIVersionHeader, gotPublicAPIVer)
	}
	if pub.Kind != "catalog" || pub.FreeProviderCount != 2 || pub.PlusProviderCount != 17 || pub.TotalProviderCount != 19 || pub.TotalModelCount != 313 ||
		pub.VaultFreeLimit != 5 || pub.VaultRequiresPlus != nil || len(pub.Providers) != 19 {
		t.Fatalf("unexpected public catalog preview: %+v", pub)
	}
	if pub.Providers[0].FreeEligible == nil || !*pub.Providers[0].FreeEligible || pub.Providers[2].FreeEligible == nil || *pub.Providers[2].FreeEligible {
		t.Fatalf("unexpected free_eligible flags: p0=%+v p2=%+v", pub.Providers[0], pub.Providers[2])
	}
	// Verify Plus-only (free_eligible: false) summary strictly omits base_url, slug, models in JSON.
	rawPlus, err := json.Marshal(pub.Providers[2])
	if err != nil {
		t.Fatal(err)
	}
	var plusMap map[string]any
	if err := json.Unmarshal(rawPlus, &plusMap); err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"base_url", "slug", "models", "added_models", "deprecated_models"} {
		if _, exists := plusMap[forbidden]; exists {
			t.Fatalf("Plus-only public catalog summary leaked %q: %s", forbidden, string(rawPlus))
		}
	}

	// 2. Authenticated RefreshAccount + preview + restore=1 query param + model-level diff fields.
	m.session = Session{LoggedIn: true, Token: "tok-1", UserID: "u1"}
	if _, err := m.RefreshAccount(context.Background()); err != nil {
		t.Fatalf("RefreshAccount failed: %v", err)
	}
	if gotAccountAPIVer != "2" {
		t.Fatalf("expected %s=2 on RefreshAccount, got %q", catalogAPIVersionHeader, gotAccountAPIVer)
	}
	if _, err := m.PreviewResources(context.Background(), "catalog"); err != nil {
		t.Fatalf("PreviewResources failed: %v", err)
	}
	if gotPreviewAPIVer != "2" {
		t.Fatalf("expected %s=2 on PreviewResources, got %q", catalogAPIVersionHeader, gotPreviewAPIVer)
	}
	preview, err := m.PreviewResourcesWithOptions(context.Background(), "catalog", true)
	if err != nil {
		t.Fatalf("PreviewResourcesWithOptions failed: %v", err)
	}
	if gotPreviewAPIVer != "2" {
		t.Fatalf("expected %s=2 on PreviewResourcesWithOptions, got %q", catalogAPIVersionHeader, gotPreviewAPIVer)
	}
	if gotRestoreQuery != "1" {
		t.Fatalf("expected restore=1 query param, got %q", gotRestoreQuery)
	}
	if preview.FreeProviderCount != 2 || preview.PlusProviderCount != 17 || preview.CanFreeSync == nil || *preview.CanFreeSync || preview.HasCatalogChanges == nil || !*preview.HasCatalogChanges {
		t.Fatalf("unexpected preview metadata: %+v", preview)
	}
	if len(preview.Providers) != 2 || preview.Providers[0].Slug != "nvidia-nim" || len(preview.Providers[0].AddedModels) != 1 || len(preview.Providers[0].DeprecatedModels) != 1 ||
		preview.Providers[1].FreeEligible == nil || *preview.Providers[1].FreeEligible {
		t.Fatalf("unexpected preview provider model-level diff: %+v", preview.Providers)
	}

	// 3. 403 catalog_update_requires_plus -> ProRequiredError wrapping ErrProRequired with full diff metadata.
	_, err = m.ImportResources(context.Background(), "catalog", "update", nil)
	if !errors.Is(err, ErrProRequired) {
		t.Fatalf("expected errors.Is(err, ErrProRequired), got %v", err)
	}
	var proErr *ProRequiredError
	if !errors.As(err, &proErr) {
		t.Fatalf("expected errors.As(err, &ProRequiredError), got %T", err)
	}
	if proErr.Reason != "catalog_update_requires_plus" ||
		proErr.HasCatalogChanges == nil || !*proErr.HasCatalogChanges ||
		proErr.CanFreeSync == nil || *proErr.CanFreeSync ||
		proErr.AddedModelsCount != 3 || proErr.DeprecatedModelsCount != 2 ||
		len(proErr.FreeCatalogSlugs) != 2 || proErr.FreeProviderCount != 2 || proErr.PlusProviderCount != 17 {
		t.Fatalf("unexpected ProRequiredError metadata: %+v", proErr)
	}

	// 4. 403 plus_provider_selected -> ProRequiredError carries reason & counts.
	_, err = m.ImportResources(context.Background(), "catalog", "claim", []string{"curated:groq"})
	if !errors.Is(err, ErrProRequired) || !errors.As(err, &proErr) || proErr.Reason != "plus_provider_selected" {
		t.Fatalf("expected plus_provider_selected ProRequiredError, got %v", err)
	}

	// 5. Free Vault within 5-key limit succeeds; 6th key returns 403 ProRequiredError carrying vault_free_limit=5 & vault_imported_ids.
	vResp, err := m.ImportResources(context.Background(), "vault", "", []string{"k1"})
	if err != nil || len(vResp.Providers) != 1 {
		t.Fatalf("expected Vault import within 5-key free limit to succeed, got resp=%+v err=%v", vResp, err)
	}
	_, err = m.ImportResources(context.Background(), "vault", "", []string{"k6"})
	if !errors.Is(err, ErrProRequired) || !errors.As(err, &proErr) || proErr.VaultFreeLimit != 5 || len(proErr.VaultImportedIDs) != 5 {
		t.Fatalf("expected 5-key limit ProRequiredError on 6th Vault key, got err=%v proErr=%+v", err, proErr)
	}

	// 6. Non-JSON 403 must still match ErrProRequired and never leak raw body.
	_, err = m.ImportResources(context.Background(), "catalog", "claim", nil)
	if !errors.Is(err, ErrProRequired) {
		t.Fatalf("expected ErrProRequired for non-JSON 403, got %v", err)
	}
	if strings.Contains(err.Error(), "sk-top-secret-leak") {
		t.Fatalf("raw upstream error body leaked into error: %v", err)
	}

	// 7. mode: "restore" succeeds and sends mode="restore".
	resp, err := m.ImportResources(context.Background(), "catalog", "restore", nil)
	if err != nil {
		t.Fatalf("restore import failed: %v", err)
	}
	if gotImportMode != "restore" || len(resp.Providers) != 1 {
		t.Fatalf("unexpected restore response: mode=%q resp=%+v", gotImportMode, resp)
	}
	if gotImportAPIVer != "2" {
		t.Fatalf("expected %s=2 on ImportResources, got %q", catalogAPIVersionHeader, gotImportAPIVer)
	}

	// 8. Invalid catalog mode rejected locally before network call.
	if _, err := m.ImportResources(context.Background(), "catalog", "bogus", nil); err == nil {
		t.Fatal("expected invalid catalog mode to fail")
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
