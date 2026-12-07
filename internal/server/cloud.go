package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/open-free-llm-api/lapwing/internal/cloud"
	"github.com/open-free-llm-api/lapwing/internal/config"
)

func (s *Server) Cloud() *cloud.Manager {
	return s.cloud
}

// EnqueueDeepLink parses a lapwing:// URL and queues it for explicit user confirmation in the UI.
func (s *Server) EnqueueDeepLink(rawURL string) error {
	req, err := cloud.ParseDeepLink(rawURL)
	if err != nil {
		return err
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	req.ID = hex.EncodeToString(nonce[:])
	s.deepLinkMu.Lock()
	s.pendingDeepLink = req
	s.deepLinkMu.Unlock()
	return nil
}

func (s *Server) applyCloudConfigChange(nextCfg *config.Config) error {
	// Never persist or route providers missing required credentials as active.
	nextCfg.SanitizeActiveProviders()
	if s.metrics != nil && s.metrics.DB() != nil {
		if err := config.SaveSecretsAndProvidersToDB(s.metrics.DB(), nextCfg.DBPath, nextCfg, true); err != nil {
			return err
		}
	}
	if err := config.SaveConfig(s.getConfigPath(), nextCfg); err != nil {
		return err
	}

	s.mu.Lock()
	s.cfg = nextCfg.Clone()
	if s.router != nil {
		s.router.UpdateConfig(s.cfg)
	}
	cfgSnapshot := s.cfg.Clone()
	s.mu.Unlock()

	s.syncConfiguredAgents(cfgSnapshot)
	return nil
}

func (s *Server) performCloudSync(ctx context.Context) (cloud.SyncResult, error) {
	if s.cloud == nil {
		return cloud.SyncResult{}, errors.New("cloud manager not initialized")
	}
	s.cloudSyncMu.Lock()
	defer s.cloudSyncMu.Unlock()

	state, err := s.cloud.RefreshAccount(ctx)
	if err != nil {
		return cloud.SyncResult{}, err
	}
	if !s.cloud.Status().IsPro {
		return cloud.SyncResult{}, proRequiredErrorFromAccountState(state)
	}
	// Update the public directory and only Vault entries previously selected by this account.
	catalog, err := s.cloud.ImportResources(ctx, "catalog", "update", nil)
	if err != nil {
		return cloud.SyncResult{}, err
	}
	if err := cloud.ValidateCatalogSyncShrinkage(s.GetConfig(), catalog.Providers); err != nil {
		log.Printf("[Cloud] %v", err)
		return cloud.SyncResult{}, err
	}
	uid := s.cloud.Status().UserID
	var ids []string
	for _, p := range s.GetConfig().Providers {
		prefix := uid + ":vault:"
		if p.EffectiveSource() == config.SourceFreeLLMVault && strings.HasPrefix(p.CloudID, prefix) {
			ids = append(ids, strings.TrimPrefix(p.CloudID, prefix))
		}
	}
	if len(ids) > 0 {
		preview, err := s.cloud.PreviewResources(ctx, "vault")
		if err != nil {
			return cloud.SyncResult{}, err
		}
		available := map[string]bool{}
		for _, p := range preview.Providers {
			available[p.ID] = true
		}
		var selected []string
		for _, id := range ids {
			if available[id] {
				selected = append(selected, id)
			}
		}
		const maxBatch = 100
		for start := 0; start < len(selected); start += maxBatch {
			end := start + maxBatch
			if end > len(selected) {
				end = len(selected)
			}
			vault, err := s.cloud.ImportResources(ctx, "vault", "", selected[start:end])
			if err != nil {
				return cloud.SyncResult{}, err
			}
			catalog.Providers = append(catalog.Providers, vault.Providers...)
		}
	}

	s.configWriteMu.Lock()
	defer s.configWriteMu.Unlock()
	if curUID := s.cloud.Status().UserID; curUID == "" || curUID != uid {
		return cloud.SyncResult{}, cloud.ErrSessionRevoked
	}
	next, result := cloud.UpsertImportedProviders(s.GetConfig(), catalog.Providers, uid)
	if err := s.applyCloudConfigChange(next); err != nil {
		return cloud.SyncResult{}, err
	}
	s.cloud.MarkImported(catalog.CatalogVersion, true)
	result.NotModified = catalog.NotModified
	result.SyncedAt = s.cloud.Status().LastSyncAt
	return result, nil
}

func (s *Server) handleAPICloudStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}
	if s.cloud == nil {
		_ = json.NewEncoder(w).Encode(cloud.Session{})
		return
	}
	_ = json.NewEncoder(w).Encode(s.cloud.Status())
}

func (s *Server) handleAPICloudLogin(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}
	if s.cloud == nil {
		writeJSONError(w, http.StatusInternalServerError, "cloud manager not initialized")
		return
	}
	s.mu.RLock()
	port := s.listenPort
	s.mu.RUnlock()
	if port == "" {
		port = config.DefaultPort
	}
	authURL, err := s.cloud.StartLogin(port)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	var req struct {
		OpenBrowser bool `json:"open_browser"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	if req.OpenBrowser {
		if err := openExternalStarter(authURL); err != nil {
			log.Printf("[Cloud] failed to open external browser for OAuth login: %v", err)
		}
	}
	s.trackCloudSync("login_started")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"success":  true,
		"auth_url": authURL,
	})
}

func (s *Server) handleAPICloudCallback(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}
	if s.cloud == nil {
		http.Error(w, "cloud manager not initialized", http.StatusInternalServerError)
		return
	}
	q := r.URL.Query()
	code := q.Get("code")
	state := q.Get("state")
	if oauthErr := strings.TrimSpace(q.Get("error")); oauthErr != "" {
		s.cloud.DiscardPendingAuth(state)
		s.trackCloudSync("login_failed")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusBadRequest)
		msg := "FreeLLM.net authorization was cancelled. Close this window and try again."
		if oauthErr != "access_denied" {
			msg = "FreeLLM.net returned an error: " + html.EscapeString(oauthErr)
		}
		fmt.Fprintf(w, `<!doctype html><html><body style="font-family:sans-serif;text-align:center;padding:60px"><h2>FreeLLM.net Not Authorized</h2><p>%s</p></body></html>`, msg)
		return
	}

	_, err := s.cloud.HandleCallback(r.Context(), code, state)
	if err != nil {
		s.trackCloudSync("login_failed")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprintf(w, `<!doctype html><html><body style="font-family:sans-serif;text-align:center;padding:60px"><h2>FreeLLM.net Authorization Failed</h2><p>%s</p></body></html>`, html.EscapeString(err.Error()))
		return
	}

	s.trackCloudSync("login_succeeded")
	s.mu.RLock()
	onLoginComplete := s.onCloudLoginComplete
	s.mu.RUnlock()
	if onLoginComplete != nil {
		onLoginComplete()
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(`<!doctype html><html><body style="font-family:sans-serif;text-align:center;padding:60px"><h2>Sign-In Successful</h2><p>Connected to FreeLLM.net. You can return to Lapwing.</p><script>setTimeout(function(){window.close()},1200);</script></body></html>`))
}

func (s *Server) handleAPICloudSync(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}
	res, err := s.performCloudSync(r.Context())
	if err != nil {
		code := "sync_failed"
		status := http.StatusBadGateway
		switch {
		case errors.Is(err, cloud.ErrNotLoggedIn):
			code = "not_logged_in"
			status = http.StatusUnauthorized
		case errors.Is(err, cloud.ErrProRequired):
			code = "pro_required"
			status = http.StatusPaymentRequired
			s.trackCloudSync("pro_gate_hit")
		case errors.Is(err, cloud.ErrSessionRevoked):
			code = "session_revoked"
			status = http.StatusUnauthorized
		}
		writeCloudErrorPayload(w, status, code, err, true)
		return
	}
	s.trackCloudSync("sync")
	_ = json.NewEncoder(w).Encode(res)
}

func (s *Server) handleAPICloudLogout(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}
	s.configWriteMu.Lock()
	defer s.configWriteMu.Unlock()
	wasLoggedIn := s.cloud != nil && s.cloud.Status().LoggedIn
	if s.cloud != nil {
		s.cloud.Logout(r.Context())
	}
	if wasLoggedIn {
		s.trackCloudSync("logout")
	}

	_ = json.NewEncoder(w).Encode(map[string]any{"success": true})
}

func (s *Server) handleAPIDeepLinkPending(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}
	s.deepLinkMu.Lock()
	pending := s.pendingDeepLink
	s.deepLinkMu.Unlock()
	if pending == nil {
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"pending": nil})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]interface{}{"pending": pending})
}

func (s *Server) handleAPIDeepLinkDismiss(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}
	s.deepLinkMu.Lock()
	s.pendingDeepLink = nil
	s.deepLinkMu.Unlock()
	_ = json.NewEncoder(w).Encode(map[string]interface{}{"success": true})
}

func (s *Server) handleAPIDeepLinkConfirm(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}

	var req struct {
		ID     string `json:"id"`
		APIKey string `json:"api_key"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)

	s.configWriteMu.Lock()
	defer s.configWriteMu.Unlock()

	s.deepLinkMu.Lock()
	pending := s.pendingDeepLink
	s.deepLinkMu.Unlock()
	if pending == nil {
		writeJSONError(w, http.StatusNotFound, "no pending deep link import")
		return
	}

	curCfg := s.GetConfig()
	var nextCfg *config.Config
	var importedName string

	if req.ID == "" || req.ID != pending.ID {
		writeJSONError(w, http.StatusConflict, "import changed; review the current import")
		return
	}
	nextCfg = curCfg.Clone()
	if nextCfg == nil {
		nextCfg = &config.Config{}
	}
	name := strings.TrimSpace(pending.Name)
	// Never replace an existing provider or reuse its credentials for a new endpoint.
	baseName := name
	for suffix := 2; ; suffix++ {
		found := false
		for _, p := range nextCfg.Providers {
			if strings.EqualFold(p.Name, name) {
				found = true
				break
			}
		}
		if !found {
			break
		}
		name = fmt.Sprintf("%s (%d)", baseName, suffix)
	}
	apiKey := strings.TrimSpace(req.APIKey)
	if apiKey == "" {
		apiKey = pending.APIKey
	}

	newProv := config.ProviderConfig{
		Name:     name,
		Label:    pending.Label,
		Type:     pending.ProviderType,
		Source:   config.SourceImported,
		AuthType: "api_key",
		BaseURL:  pending.BaseURL,
		APIKey:   apiKey,
		Models:   pending.Models,
	}
	nextCfg.Providers = append(nextCfg.Providers, newProv)
	if newProv.HasRequiredCredentials() && nextCfg.ActiveProviders != nil {
		hasActive := false
		for _, a := range nextCfg.ActiveProviders {
			if strings.EqualFold(a, name) {
				hasActive = true
				break
			}
		}
		if !hasActive {
			nextCfg.ActiveProviders = append(nextCfg.ActiveProviders, name)
		}
	}
	importedName = name

	if err := s.applyCloudConfigChange(nextCfg); err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}

	s.deepLinkMu.Lock()
	if s.pendingDeepLink == pending {
		s.pendingDeepLink = nil
	}
	s.deepLinkMu.Unlock()

	s.trackCloudSync("deeplink_import")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"success": true,
		"name":    importedName,
	})
}

func proRequiredErrorFromAccountState(state *cloud.AccountState) error {
	if state == nil {
		return cloud.ErrProRequired
	}
	return &cloud.ProRequiredError{
		Code:                     "pro_required",
		Message:                  cloud.ErrProRequired.Error(),
		CatalogVersion:           state.CatalogVersion,
		LastCatalogSyncAt:        state.LastCatalogSyncAt,
		CanFreeSync:              state.CanFreeSync,
		HasCatalogChanges:        state.HasCatalogChanges,
		AddedProvidersCount:      state.AddedProvidersCount,
		AddedModelsCount:         state.AddedModelsCount,
		DeprecatedModelsCount:    state.DeprecatedModelsCount,
		DeprecatedProvidersCount: state.DeprecatedProvidersCount,
		FreeCatalogSlugs:         state.FreeCatalogSlugs,
		FreeProviderCount:        state.FreeProviderCount,
		PlusProviderCount:        state.PlusProviderCount,
		TotalProviderCount:       state.TotalProviderCount,
		TotalModelCount:          state.TotalModelCount,
		VaultRequiresPlus:        state.VaultRequiresPlus,
		VaultFreeLimit:           state.VaultFreeLimit,
		VaultImportedIDs:         state.VaultImportedIDs,
	}
}

func writeCloudErrorPayload(w http.ResponseWriter, status int, code string, err error, includeSuccess bool) {
	payload := map[string]any{
		"error": err.Error(),
		"code":  code,
	}
	if includeSuccess {
		payload["success"] = false
	}
	var proErr *cloud.ProRequiredError
	if errors.As(err, &proErr) && proErr != nil {
		if proErr.Reason != "" {
			payload["reason"] = proErr.Reason
		}
		if proErr.CatalogVersion != "" {
			payload["catalog_version"] = proErr.CatalogVersion
		}
		if proErr.LastCatalogSyncAt != "" {
			payload["last_catalog_sync_at"] = proErr.LastCatalogSyncAt
		}
		if proErr.CanFreeSync != nil {
			payload["can_free_sync"] = *proErr.CanFreeSync
		}
		if proErr.HasCatalogChanges != nil {
			payload["has_catalog_changes"] = *proErr.HasCatalogChanges
		}
		if proErr.AddedProvidersCount > 0 {
			payload["added_providers_count"] = proErr.AddedProvidersCount
		}
		if proErr.AddedModelsCount > 0 {
			payload["added_models_count"] = proErr.AddedModelsCount
		}
		if proErr.DeprecatedModelsCount > 0 {
			payload["deprecated_models_count"] = proErr.DeprecatedModelsCount
		}
		if proErr.DeprecatedProvidersCount > 0 {
			payload["deprecated_providers_count"] = proErr.DeprecatedProvidersCount
		}
		if len(proErr.FreeCatalogSlugs) > 0 {
			payload["free_catalog_slugs"] = proErr.FreeCatalogSlugs
		}
		if proErr.FreeProviderCount > 0 {
			payload["free_provider_count"] = proErr.FreeProviderCount
		}
		if proErr.PlusProviderCount > 0 {
			payload["plus_provider_count"] = proErr.PlusProviderCount
		}
		if proErr.TotalProviderCount > 0 {
			payload["total_provider_count"] = proErr.TotalProviderCount
		}
		if proErr.TotalModelCount > 0 {
			payload["total_model_count"] = proErr.TotalModelCount
		}
		if proErr.VaultRequiresPlus != nil {
			payload["vault_requires_plus"] = *proErr.VaultRequiresPlus
		}
		if proErr.VaultFreeLimit > 0 {
			payload["vault_free_limit"] = proErr.VaultFreeLimit
		}
		if len(proErr.VaultImportedIDs) > 0 {
			payload["vault_imported_ids"] = proErr.VaultImportedIDs
		}
	}
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func cloudAPIError(w http.ResponseWriter, err error) {
	status, code := http.StatusBadGateway, "cloud_failed"
	switch {
	case errors.Is(err, cloud.ErrProRequired):
		status, code = http.StatusPaymentRequired, "pro_required"
	case errors.Is(err, cloud.ErrNotLoggedIn), errors.Is(err, cloud.ErrSessionRevoked):
		status, code = http.StatusUnauthorized, "not_logged_in"
	}
	writeCloudErrorPayload(w, status, code, err, false)
}
func (s *Server) handleAPICloudAccount(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet {
		writeJSONError(w, 405, "Method Not Allowed")
		return
	}
	if s.cloud == nil {
		writeJSONError(w, http.StatusInternalServerError, "cloud manager not initialized")
		return
	}
	state, err := s.cloud.RefreshAccount(r.Context())
	if err != nil {
		cloudAPIError(w, err)
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"session": s.cloud.Status(), "account_state": state})
}
func (s *Server) handleAPICloudResources(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		writeJSONError(w, 405, "Method Not Allowed")
		return
	}
	if s.cloud == nil {
		writeJSONError(w, http.StatusInternalServerError, "cloud manager not initialized")
		return
	}
	if r.Method == http.MethodGet {
		kind := r.URL.Query().Get("kind")
		restoreParam := strings.TrimSpace(r.URL.Query().Get("restore"))
		restore := restoreParam == "1" || strings.EqualFold(restoreParam, "true")
		st := s.cloud.Status()
		var (
			preview *cloud.ResourcePreview
			err     error
		)
		if !st.LoggedIn && kind == "catalog" && !restore {
			preview, err = s.cloud.FetchPublicCatalog(r.Context())
		} else {
			preview, err = s.cloud.PreviewResourcesWithOptions(r.Context(), kind, restore)
		}
		if err != nil {
			if errors.Is(err, cloud.ErrProRequired) {
				s.trackCloudSync("pro_gate_hit")
			}
			cloudAPIError(w, err)
			return
		}
		st = s.cloud.Status()
		cloud.AnnotateResourcePreview(preview, s.GetConfig(), st.UserID, st.CatalogVersion)
		_ = json.NewEncoder(w).Encode(preview)
		return
	}
	var body struct {
		Kind string   `json:"kind"`
		Mode string   `json:"mode"`
		IDs  []string `json:"ids"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&body) != nil {
		writeJSONError(w, 400, "Invalid request")
		return
	}
	if (body.Kind != "vault" && body.Kind != "catalog") ||
		(body.Kind == "vault" && (len(body.IDs) == 0 || len(body.IDs) > 100)) ||
		(body.Kind == "catalog" && body.Mode != "claim" && body.Mode != "update" && body.Mode != "restore") {
		writeJSONError(w, 400, "Invalid selection")
		return
	}
	expectedUID := s.cloud.Status().UserID
	payload, err := s.cloud.ImportResources(r.Context(), body.Kind, body.Mode, body.IDs)
	if err != nil {
		if errors.Is(err, cloud.ErrProRequired) {
			s.trackCloudSync("pro_gate_hit")
		}
		cloudAPIError(w, err)
		return
	}

	s.configWriteMu.Lock()
	defer s.configWriteMu.Unlock()
	if curUID := s.cloud.Status().UserID; curUID == "" || curUID != expectedUID {
		cloudAPIError(w, cloud.ErrSessionRevoked)
		return
	}
	providersToImport := payload.Providers
	if body.Kind == "catalog" && len(body.IDs) > 0 {
		selectedSet := make(map[string]bool, len(body.IDs))
		for _, id := range body.IDs {
			selectedSet[id] = true
		}
		filtered := make([]cloud.CloudProvider, 0, len(body.IDs))
		for _, p := range payload.Providers {
			if selectedSet[p.CloudID] || selectedSet[p.Slug] || selectedSet[p.Name] {
				filtered = append(filtered, p)
			}
		}
		providersToImport = filtered
	}
	next, result := cloud.UpsertImportedProviders(s.GetConfig(), providersToImport, expectedUID)
	if err := s.applyCloudConfigChange(next); err != nil {
		cloudAPIError(w, err)
		return
	}
	version := ""
	if body.Kind == "catalog" {
		version = payload.CatalogVersion
	}
	s.cloud.MarkImported(version, body.Kind == "catalog" && (body.Mode == "claim" || body.Mode == "update"))
	result.NotModified = payload.NotModified
	result.SyncedAt = s.cloud.Status().LastSyncAt
	switch {
	case body.Kind == "vault":
		s.trackCloudSync("vault_import")
	case body.Kind == "catalog" && body.Mode == "claim":
		s.trackCloudSync("catalog_claim")
	case body.Kind == "catalog" && body.Mode == "update":
		s.trackCloudSync("catalog_update")
	case body.Kind == "catalog" && body.Mode == "restore":
		s.trackCloudSync("catalog_restore")
	default:
		s.trackCloudSync("sync")
	}
	_ = json.NewEncoder(w).Encode(result)
}
func (s *Server) handleAPICloudPreferences(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		writeJSONError(w, 405, "Method Not Allowed")
		return
	}
	if s.cloud == nil {
		writeJSONError(w, http.StatusInternalServerError, "cloud manager not initialized")
		return
	}
	var body struct {
		AutoSync bool `json:"auto_sync"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body) != nil {
		writeJSONError(w, 400, "Invalid request")
		return
	}
	if body.AutoSync {
		if _, err := s.cloud.RefreshAccount(r.Context()); err != nil {
			if errors.Is(err, cloud.ErrProRequired) {
				s.trackCloudSync("pro_gate_hit")
			}
			cloudAPIError(w, err)
			return
		}
	}
	if err := s.cloud.SetAutoSync(body.AutoSync); err != nil {
		if errors.Is(err, cloud.ErrProRequired) {
			s.trackCloudSync("pro_gate_hit")
		}
		cloudAPIError(w, err)
		return
	}
	_ = json.NewEncoder(w).Encode(s.cloud.Status())
}

const (
	cloudAutoSyncInterval   = 24 * time.Hour
	cloudAutoSyncRetryDelay = time.Hour
)

func shouldRunCloudAutoSync(session cloud.Session, lastFailedAttempt, now time.Time) bool {
	if !session.LoggedIn || !session.AutoSync {
		return false
	}
	if session.LastSyncAt > 0 {
		if now.Sub(time.Unix(session.LastSyncAt, 0)) < cloudAutoSyncInterval {
			return false
		}
	}
	if !lastFailedAttempt.IsZero() && now.Sub(lastFailedAttempt) < cloudAutoSyncRetryDelay {
		return false
	}
	return true
}

// RunCloudAutoSync is owned by the gateway lifecycle, not a browser tab.
// It syncs at most once every 24 hours after the last successful sync (persisted across restarts)
// to avoid fixed-clock traffic spikes, and backs off for 1 hour after transient errors.
func (s *Server) RunCloudAutoSync(ctx context.Context) {
	if s.cloud == nil {
		return
	}
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	var lastFailedAttempt time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			now := time.Now()
			if !shouldRunCloudAutoSync(s.cloud.Status(), lastFailedAttempt, now) {
				continue
			}
			if _, err := s.performCloudSync(ctx); err != nil {
				lastFailedAttempt = now
			} else {
				lastFailedAttempt = time.Time{}
			}
		}
	}
}
