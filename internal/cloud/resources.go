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
	Account            *CloudAccount `json:"account"`
	CatalogClaimed     bool          `json:"catalog_claimed"`
	CatalogVersion     string        `json:"catalog_version"`
	ClaimedAt          string        `json:"claimed_at"`
	VaultFreeLimit     int           `json:"vault_free_limit,omitempty"`
	VaultImportedCount int           `json:"vault_imported_count,omitempty"`
}
type ResourceSummary struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	BaseURL      string `json:"base_url"`
	ModelCount   *int   `json:"model_count,omitempty"`
	DiffStatus   string `json:"diff_status,omitempty"`
	LocalName    string `json:"local_name,omitempty"`
	LocalBaseURL string `json:"local_base_url,omitempty"`
}
type ResourcePreview struct {
	Kind                string            `json:"kind"`
	CatalogVersion      string            `json:"catalog_version"`
	LocalCatalogVersion string            `json:"local_catalog_version,omitempty"`
	CatalogClaimed      bool              `json:"catalog_claimed"`
	LocalOnlyCount      int               `json:"local_only_count,omitempty"`
	VaultFreeLimit      int               `json:"vault_free_limit,omitempty"`
	VaultImportedIDs    []string          `json:"vault_imported_ids,omitempty"`
	Providers           []ResourceSummary `json:"providers"`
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
		return "", 0, ErrProRequired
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
func (m *Manager) PreviewResources(ctx context.Context, kind string) (*ResourcePreview, error) {
	if kind != "catalog" && kind != "vault" {
		return nil, fmt.Errorf("invalid resource kind")
	}
	var result ResourcePreview
	if _, _, err := m.resourceRequest(ctx, "GET", "/api/v1/gateway/resources?kind="+kind, nil, &result); err != nil {
		return nil, err
	}
	return &result, nil
}
func (m *Manager) ImportResources(ctx context.Context, kind, mode string, ids []string) (*SyncResponse, error) {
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
		if normalizeCloudSource(cp.Source) == config.SourceFreeLLMCurated {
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
