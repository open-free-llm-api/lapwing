package cloud

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/open-free-llm-api/lapwing/internal/config"
)

func isProPlan(isPro bool, plan string) bool {
	if isPro {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(plan)) {
	case "pro", "plus", "lifetime":
		return true
	default:
		return false
	}
}

func classifyCloudTransportError(ctx context.Context, err error) error {
	if errors.Is(err, context.Canceled) || (ctx != nil && errors.Is(ctx.Err(), context.Canceled)) {
		return fmt.Errorf("cloud request canceled")
	}
	var netErr net.Error
	if errors.Is(err, context.DeadlineExceeded) || (ctx != nil && errors.Is(ctx.Err(), context.DeadlineExceeded)) || (errors.As(err, &netErr) && netErr.Timeout()) {
		return fmt.Errorf("cloud request timed out; check your network or proxy settings")
	}
	return fmt.Errorf("unable to reach FreeLLM.net; check your network or proxy settings")
}

type AccountState struct {
	Account                  *CloudAccount `json:"account"`
	CatalogClaimed           bool          `json:"catalog_claimed"`
	CatalogVersion           string        `json:"catalog_version,omitempty"`
	ClaimedAt                string        `json:"claimed_at,omitempty"`
	LastCatalogSyncAt        string        `json:"last_catalog_sync_at,omitempty"`
	CanFreeSync              *bool         `json:"can_free_sync,omitempty"`
	HasCatalogChanges        *bool         `json:"has_catalog_changes,omitempty"`
	AddedProvidersCount      int           `json:"added_providers_count,omitempty"`
	AddedModelsCount         int           `json:"added_models_count,omitempty"`
	DeprecatedModelsCount    int           `json:"deprecated_models_count,omitempty"`
	DeprecatedProvidersCount int           `json:"deprecated_providers_count,omitempty"`
	FreeCatalogSlugs         []string      `json:"free_catalog_slugs,omitempty"`
	FreeProviderCount        int           `json:"free_provider_count,omitempty"`
	PlusProviderCount        int           `json:"plus_provider_count,omitempty"`
	TotalProviderCount       int           `json:"total_provider_count,omitempty"`
	TotalModelCount          int           `json:"total_model_count,omitempty"`
	VaultRequiresPlus        *bool         `json:"vault_requires_plus,omitempty"`
	VaultFreeLimit           int           `json:"vault_free_limit,omitempty"`
	VaultImportedCount       int           `json:"vault_imported_count,omitempty"`
	VaultImportedIDs         []string      `json:"vault_imported_ids,omitempty"`
}

func (a AccountState) SyncMeta() CatalogSyncMeta {
	return CatalogSyncMeta{
		CatalogVersion:           a.CatalogVersion,
		LastCatalogSyncAt:        a.LastCatalogSyncAt,
		CanFreeSync:              a.CanFreeSync,
		HasCatalogChanges:        a.HasCatalogChanges,
		AddedProvidersCount:      a.AddedProvidersCount,
		AddedModelsCount:         a.AddedModelsCount,
		DeprecatedModelsCount:    a.DeprecatedModelsCount,
		DeprecatedProvidersCount: a.DeprecatedProvidersCount,
		FreeCatalogSlugs:         a.FreeCatalogSlugs,
		FreeProviderCount:        a.FreeProviderCount,
		PlusProviderCount:        a.PlusProviderCount,
		TotalProviderCount:       a.TotalProviderCount,
		TotalModelCount:          a.TotalModelCount,
		VaultRequiresPlus:        a.VaultRequiresPlus,
	}
}

type ResourceSummary struct {
	ID                 string   `json:"id"`
	Slug               string   `json:"slug,omitempty"`
	Name               string   `json:"name"`
	BaseURL            string   `json:"base_url,omitempty"`
	ModelCount         *int     `json:"model_count,omitempty"`
	FreeEligible       *bool    `json:"free_eligible,omitempty"`
	Models             []string `json:"models,omitempty"`
	AddedModels        []string `json:"added_models,omitempty"`
	DeprecatedModels   []string `json:"deprecated_models,omitempty"`
	ProviderDeprecated bool     `json:"provider_deprecated,omitempty"`
	DiffStatus         string   `json:"diff_status,omitempty"`
	LocalName          string   `json:"local_name,omitempty"`
	LocalBaseURL       string   `json:"local_base_url,omitempty"`
}

type ResourcePreview struct {
	Kind                     string            `json:"kind"`
	CatalogVersion           string            `json:"catalog_version,omitempty"`
	LocalCatalogVersion      string            `json:"local_catalog_version,omitempty"`
	CatalogClaimed           bool              `json:"catalog_claimed"`
	LastCatalogSyncAt        string            `json:"last_catalog_sync_at,omitempty"`
	CanFreeSync              *bool             `json:"can_free_sync,omitempty"`
	HasCatalogChanges        *bool             `json:"has_catalog_changes,omitempty"`
	AddedProvidersCount      int               `json:"added_providers_count,omitempty"`
	AddedModelsCount         int               `json:"added_models_count,omitempty"`
	DeprecatedModelsCount    int               `json:"deprecated_models_count,omitempty"`
	DeprecatedProvidersCount int               `json:"deprecated_providers_count,omitempty"`
	FreeCatalogSlugs         []string          `json:"free_catalog_slugs,omitempty"`
	FreeProviderCount        int               `json:"free_provider_count,omitempty"`
	PlusProviderCount        int               `json:"plus_provider_count,omitempty"`
	TotalProviderCount       int               `json:"total_provider_count,omitempty"`
	TotalModelCount          int               `json:"total_model_count,omitempty"`
	VaultRequiresPlus        *bool             `json:"vault_requires_plus,omitempty"`
	LocalOnlyCount           int               `json:"local_only_count,omitempty"`
	VaultFreeLimit           int               `json:"vault_free_limit,omitempty"`
	VaultImportedIDs         []string          `json:"vault_imported_ids,omitempty"`
	Providers                []ResourceSummary `json:"providers"`
}

func (p ResourcePreview) SyncMeta() CatalogSyncMeta {
	return CatalogSyncMeta{
		CatalogVersion:           p.CatalogVersion,
		LastCatalogSyncAt:        p.LastCatalogSyncAt,
		CanFreeSync:              p.CanFreeSync,
		HasCatalogChanges:        p.HasCatalogChanges,
		AddedProvidersCount:      p.AddedProvidersCount,
		AddedModelsCount:         p.AddedModelsCount,
		DeprecatedModelsCount:    p.DeprecatedModelsCount,
		DeprecatedProvidersCount: p.DeprecatedProvidersCount,
		FreeCatalogSlugs:         p.FreeCatalogSlugs,
		FreeProviderCount:        p.FreeProviderCount,
		PlusProviderCount:        p.PlusProviderCount,
		TotalProviderCount:       p.TotalProviderCount,
		TotalModelCount:          p.TotalModelCount,
		VaultRequiresPlus:        p.VaultRequiresPlus,
	}
}

// parseProRequiredError extracts only allowlisted structured metadata from a
// 402/403 JSON response without ever surfacing raw upstream error bodies.
func parseProRequiredError(body io.Reader) error {
	proErr := &ProRequiredError{Code: "pro_required"}
	if body == nil {
		return proErr
	}
	raw, err := io.ReadAll(io.LimitReader(body, (64<<10)+1))
	if err != nil || len(raw) == 0 || len(raw) > 64<<10 {
		return proErr
	}
	var parsed ProRequiredError
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return proErr
	}
	parsed.Code = strings.TrimSpace(parsed.Code)
	if parsed.Code == "" {
		parsed.Code = "pro_required"
	}
	parsed.Reason = strings.TrimSpace(parsed.Reason)
	parsed.Message = strings.TrimSpace(parsed.Message)
	if runes := []rune(parsed.Message); len(runes) > 512 {
		parsed.Message = string(runes[:512])
	}
	parsed.CatalogVersion = strings.TrimSpace(parsed.CatalogVersion)
	parsed.LastCatalogSyncAt = strings.TrimSpace(parsed.LastCatalogSyncAt)
	if len(parsed.FreeCatalogSlugs) > 0 {
		cleaned := make([]string, 0, len(parsed.FreeCatalogSlugs))
		for _, slug := range parsed.FreeCatalogSlugs {
			if s := strings.TrimSpace(slug); s != "" {
				cleaned = append(cleaned, s)
			}
		}
		parsed.FreeCatalogSlugs = cleaned
	}
	return &parsed
}

// resourceRequest never returns upstream error bodies, which can contain credentials.
func (m *Manager) resourceRequest(ctx context.Context, method, path string, body any, result any) (string, uint64, error) {
	m.mu.Lock()
	sess, reqEpoch, base, client := m.session, m.authEpoch, m.baseURL, m.httpClient
	m.mu.Unlock()
	if !sess.LoggedIn || sess.Token == "" {
		return "", 0, ErrNotLoggedIn
	}
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			return "", 0, err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, base+path, &buf)
	if err != nil {
		return "", 0, fmt.Errorf("invalid cloud endpoint")
	}
	req.Header.Set("Authorization", "Bearer "+sess.Token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(catalogAPIVersionHeader, catalogAPIVersion)
	resp, err := client.Do(req)
	if err != nil {
		return "", 0, classifyCloudTransportError(ctx, err)
	}
	defer resp.Body.Close()
	m.mu.Lock()
	current := m.session.Token == sess.Token && m.authEpoch == reqEpoch
	m.mu.Unlock()
	if !current {
		return "", 0, ErrSessionRevoked
	}
	if resp.StatusCode == 401 {
		m.clearLocalSessionIfMatch(sess.Token, reqEpoch)
		return "", 0, ErrSessionRevoked
	}
	if resp.StatusCode == 402 || resp.StatusCode == 403 {
		return "", 0, parseProRequiredError(resp.Body)
	}
	if resp.StatusCode != 200 {
		return "", 0, fmt.Errorf("cloud request failed (HTTP %d)", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, (8<<20)+1))
	if err != nil || len(data) > 8<<20 {
		return "", 0, fmt.Errorf("invalid cloud response")
	}
	if err := json.Unmarshal(data, result); err != nil {
		return "", 0, fmt.Errorf("invalid cloud response")
	}
	return sess.Token, reqEpoch, nil
}
func (m *Manager) RefreshAccount(ctx context.Context) (*AccountState, error) {
	var result AccountState
	reqToken, reqEpoch, err := m.resourceRequest(ctx, "GET", "/api/v1/gateway/account", nil, &result)
	if err != nil {
		return nil, err
	}
	if result.Account == nil {
		return nil, fmt.Errorf("missing cloud account")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.session.LoggedIn || m.session.Token != reqToken || m.authEpoch != reqEpoch {
		return nil, ErrSessionRevoked
	}
	a := result.Account
	effectivePro := isProPlan(a.IsPro, a.Plan)
	a.IsPro = effectivePro
	m.session.IsPro = effectivePro
	m.session.Plan = a.Plan
	m.session.PlanExpiresAt = a.PlanExpiresAt
	m.session.CatalogClaimed = result.CatalogClaimed
	if !effectivePro {
		m.session.AutoSync = false
	}
	if m.db != nil {
		if err := saveSessionToDB(m.db, m.session); err != nil {
			return nil, err
		}
	}
	return &result, nil
}
// FetchPublicCatalog fetches the unauthenticated public curated catalog summary from FreeLLM.net.
// Never requires a logged-in session and never returns raw upstream error bodies.
func (m *Manager) FetchPublicCatalog(ctx context.Context) (*ResourcePreview, error) {
	m.mu.Lock()
	base, client := m.baseURL, m.httpClient
	m.mu.Unlock()
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	reqCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, base+"/api/v1/gateway/public-catalog", nil)
	if err != nil {
		return nil, fmt.Errorf("invalid cloud endpoint")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set(catalogAPIVersionHeader, catalogAPIVersion)
	resp, err := client.Do(req)
	if err != nil {
		return nil, classifyCloudTransportError(reqCtx, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("cloud request failed (HTTP %d)", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, (8<<20)+1))
	if err != nil || len(data) > 8<<20 {
		return nil, fmt.Errorf("invalid cloud response")
	}
	var result ResourcePreview
	if err := json.Unmarshal(data, &result); err != nil {
		return nil, fmt.Errorf("invalid cloud response")
	}
	result.Kind = "catalog"
	if result.Providers == nil {
		result.Providers = []ResourceSummary{}
	}
	for i := range result.Providers {
		if result.Providers[i].FreeEligible != nil && !*result.Providers[i].FreeEligible {
			result.Providers[i].Slug = ""
			result.Providers[i].BaseURL = ""
			result.Providers[i].Models = nil
			result.Providers[i].AddedModels = nil
			result.Providers[i].DeprecatedModels = nil
		}
	}
	return &result, nil
}

func (m *Manager) PreviewResources(ctx context.Context, kind string) (*ResourcePreview, error) {
	return m.PreviewResourcesWithOptions(ctx, kind, false)
}
func (m *Manager) PreviewResourcesWithOptions(ctx context.Context, kind string, restore bool) (*ResourcePreview, error) {
	if kind != "catalog" && kind != "vault" {
		return nil, fmt.Errorf("invalid resource kind")
	}
	path := "/api/v1/gateway/resources?kind=" + kind
	if restore {
		path += "&restore=1"
	}
	var result ResourcePreview
	if _, _, err := m.resourceRequest(ctx, "GET", path, nil, &result); err != nil {
		return nil, err
	}
	return &result, nil
}
func (m *Manager) ImportResources(ctx context.Context, kind, mode string, ids []string) (*SyncResponse, error) {
	if kind != "catalog" && kind != "vault" {
		return nil, fmt.Errorf("invalid resource kind")
	}
	if kind == "catalog" && mode != "claim" && mode != "update" && mode != "restore" {
		return nil, fmt.Errorf("invalid catalog mode")
	}
	var result SyncResponse
	if _, _, err := m.resourceRequest(ctx, "POST", "/api/v1/gateway/resources", map[string]any{"kind": kind, "mode": mode, "ids": ids}, &result); err != nil {
		return nil, err
	}
	return &result, nil
}
func (m *Manager) SetAutoSync(enabled bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.session.LoggedIn {
		return ErrNotLoggedIn
	}
	if enabled && !m.session.IsPro {
		return ErrProRequired
	}
	previous := m.session.AutoSync
	m.session.AutoSync = enabled
	if m.db != nil {
		if err := saveSessionToDB(m.db, m.session); err != nil {
			m.session.AutoSync = previous
			return err
		}
	}
	return nil
}
func (m *Manager) MarkImported(version string, claimed bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.session.LoggedIn {
		return
	}
	if version != "" {
		m.session.CatalogVersion = version
		m.catalogVersion = version
		if m.db != nil {
			_ = saveCatalogVersion(m.db, version)
		}
	}
	if claimed {
		m.session.CatalogClaimed = true
	}
	m.session.LastSyncAt = time.Now().Unix()
	if m.db != nil {
		_ = saveSessionToDB(m.db, m.session)
	}
}

// AnnotateResourcePreview diffs cloud preview entries against local providers without mutating config.
func AnnotateResourcePreview(preview *ResourcePreview, curCfg *config.Config, uid, localCatalogVersion string) {
	if preview == nil {
		return
	}
	if preview.Kind == "catalog" && localCatalogVersion != "" {
		preview.LocalCatalogVersion = localCatalogVersion
	}
	if curCfg == nil {
		for i := range preview.Providers {
			preview.Providers[i].DiffStatus = "new"
		}
		return
	}

	expectedSource := config.SourceFreeLLMCurated
	if preview.Kind == "vault" {
		expectedSource = config.SourceFreeLLMVault
	}

	var localEntries []config.ProviderConfig
	for _, p := range curCfg.Providers {
		if p.EffectiveSource() != expectedSource {
			continue
		}
		if expectedSource == config.SourceFreeLLMVault && uid != "" && !strings.HasPrefix(p.CloudID, uid+":") {
			continue
		}
		localEntries = append(localEntries, p)
	}

	matchedLocal := make([]bool, len(localEntries))
	matchProvider := func(summaryID string) int {
		sid := strings.TrimSpace(summaryID)
		if sid == "" {
			return -1
		}
		for i, p := range localEntries {
			cid := strings.TrimSpace(p.CloudID)
			if expectedSource == config.SourceFreeLLMVault {
				if cid == uid+":"+sid || cid == uid+":vault:"+sid || strings.TrimPrefix(cid, uid+":") == sid {
					return i
				}
			} else {
				if cid == sid || cid == "curated:"+sid || strings.TrimPrefix(cid, "curated:") == sid {
					return i
				}
			}
		}
		return -1
	}

	for i := range preview.Providers {
		item := &preview.Providers[i]
		idx := matchProvider(item.ID)
		if idx < 0 && item.Slug != "" {
			idx = matchProvider(item.Slug)
		}
		if idx < 0 {
			item.DiffStatus = "new"
			continue
		}
		matchedLocal[idx] = true
		local := localEntries[idx]
		item.LocalName = local.Name
		cloudURL := strings.TrimRight(strings.TrimSpace(item.BaseURL), "/")
		localURL := strings.TrimRight(strings.TrimSpace(local.BaseURL), "/")
		if cloudURL != "" && localURL != "" && !strings.EqualFold(cloudURL, localURL) {
			item.DiffStatus = "custom"
			item.LocalBaseURL = local.BaseURL
		} else {
			item.DiffStatus = "existing"
		}
	}

	localOnly := 0
	for _, matched := range matchedLocal {
		if !matched {
			localOnly++
		}
	}
	preview.LocalOnlyCount = localOnly
}

// ValidateCatalogSyncShrinkage rejects empty or drastically shrunk catalog payloads during auto-sync
// so a transient cloud bug cannot wipe or degrade local synced state.
func ValidateCatalogSyncShrinkage(curCfg *config.Config, incoming []CloudProvider) error {
	if curCfg == nil {
		return nil
	}
	localCurated := 0
	for _, p := range curCfg.Providers {
		if p.EffectiveSource() == config.SourceFreeLLMCurated {
			localCurated++
		}
	}
	if localCurated == 0 {
		return nil
	}
	incomingCurated := 0
	for _, cp := range incoming {
		if normalizeCloudSource(cp.Source) == config.SourceFreeLLMCurated && !cp.ProviderDeprecated {
			incomingCurated++
		}
	}
	if incomingCurated == 0 {
		return fmt.Errorf("cloud catalog returned 0 providers (local has %d); sync skipped to protect local config", localCurated)
	}
	if localCurated >= 4 && incomingCurated*2 < localCurated {
		return fmt.Errorf("cloud catalog shrank unexpectedly (%d -> %d); auto-sync skipped to protect local config", localCurated, incomingCurated)
	}
	return nil
}
