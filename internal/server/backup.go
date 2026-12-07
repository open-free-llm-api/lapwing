package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/open-free-llm-api/lapwing/internal/config"
)

const maxBackupRequestBytes int64 = 8 << 20

type backupExportRequest struct {
	Passphrase     string `json:"passphrase"`
	IncludeSecrets bool   `json:"include_secrets"`
}

type backupPreviewRequest struct {
	Content    string `json:"content"`
	Passphrase string `json:"passphrase"`
}

type backupImportRequest struct {
	Content             string `json:"content"`
	Passphrase          string `json:"passphrase"`
	Mode                string `json:"mode"`
	ApplyDeviceSettings bool   `json:"apply_device_settings"`
}

type backupPreviewProvider struct {
	Name        string `json:"name"`
	Label       string `json:"label,omitempty"`
	Type        string `json:"type"`
	ModelsCount int    `json:"models_count"`
	HasSecret   bool   `json:"has_secret"`
}

func prepareBackupRequest(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return nil, false
	}
	if !isLocalRequest(r) {
		writeJSONError(w, http.StatusForbidden, "dashboard and admin API are restricted to localhost")
		return nil, false
	}
	bodyBytes, err := readBoundedBody(w, r, maxBackupRequestBytes)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "Failed to read request body: "+err.Error())
		return nil, false
	}
	return bodyBytes, true
}

func writeBackupCodeError(w http.ResponseWriter, status int, err error) {
	code := "invalid_backup"
	switch {
	case errors.Is(err, config.ErrPassphraseRequired):
		code = "passphrase_required"
	case errors.Is(err, config.ErrWrongPassphrase):
		code = "invalid_passphrase"
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"error": err.Error(),
		"code":  code,
	})
}

func (s *Server) handleAPIBackupExport(w http.ResponseWriter, r *http.Request) {
	bodyBytes, ok := prepareBackupRequest(w, r)
	if !ok {
		return
	}

	var req backupExportRequest
	if err := json.Unmarshal(bodyBytes, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "Invalid JSON: "+err.Error())
		return
	}

	curCfg := s.GetConfig()
	if curCfg != nil && s.metrics != nil && !curCfg.SetupCompleted {
		// Stamp the backup with the live setup state so a restored install
		// is recognised as an existing user, not a new one.
		if data := s.metrics.GetDashboardData(curCfg); data.SetupActivity != nil && (data.SetupActivity.ClientSucceeded || data.SetupActivity.PlaygroundSucceeded) {
			stamped := curCfg.Clone()
			stamped.SetupCompleted = true
			curCfg = stamped
		}
	}
	rawBytes, env, err := config.ExportEncryptedBackup(curCfg, req.Passphrase, req.IncludeSecrets)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	providerCount := 0
	if curCfg != nil {
		providerCount = len(curCfg.Providers)
	}
	filename := fmt.Sprintf("lapwing-backup-%s.lapwing-backup", time.Now().Format("20060102-150405"))
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"filename":        filename,
		"content":         string(rawBytes),
		"encrypted":       env.Encrypted,
		"include_secrets": env.IncludeSecrets,
		"provider_count":  providerCount,
	})
}

func (s *Server) handleAPIBackupPreview(w http.ResponseWriter, r *http.Request) {
	bodyBytes, ok := prepareBackupRequest(w, r)
	if !ok {
		return
	}

	var req backupPreviewRequest
	if err := json.Unmarshal(bodyBytes, &req); err != nil {
		writeBackupCodeError(w, http.StatusBadRequest, fmt.Errorf("%w: invalid JSON: %v", config.ErrInvalidBackup, err))
		return
	}
	if strings.TrimSpace(req.Content) == "" {
		writeBackupCodeError(w, http.StatusBadRequest, fmt.Errorf("%w: backup content is required", config.ErrInvalidBackup))
		return
	}

	env, payload, err := config.ParseAndDecryptBackup([]byte(req.Content), req.Passphrase)
	if err != nil {
		writeBackupCodeError(w, http.StatusBadRequest, err)
		return
	}

	providers := make([]backupPreviewProvider, 0, len(payload.Providers))
	for _, p := range payload.Providers {
		hasSecret := strings.TrimSpace(p.APIKey) != "" || strings.TrimSpace(p.CredentialsJSON) != ""
		providers = append(providers, backupPreviewProvider{
			Name:        p.Name,
			Label:       p.Label,
			Type:        p.Type,
			ModelsCount: len(p.Models),
			HasSecret:   hasSecret,
		})
	}

	activeProviders := payload.ActiveProviders
	if activeProviders == nil {
		activeProviders = []string{}
	}

	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"valid":            true,
		"encrypted":        env.Encrypted,
		"include_secrets":  env.IncludeSecrets,
		"created_at":       env.CreatedAt,
		"provider_count":   len(payload.Providers),
		"default_model":    payload.DefaultModel,
		"active_providers": activeProviders,
		"providers":        providers,
	})
}

func (s *Server) handleAPIBackupImport(w http.ResponseWriter, r *http.Request) {
	bodyBytes, ok := prepareBackupRequest(w, r)
	if !ok {
		return
	}

	var req backupImportRequest
	if err := json.Unmarshal(bodyBytes, &req); err != nil {
		writeBackupCodeError(w, http.StatusBadRequest, fmt.Errorf("%w: invalid JSON: %v", config.ErrInvalidBackup, err))
		return
	}
	if strings.TrimSpace(req.Content) == "" {
		writeBackupCodeError(w, http.StatusBadRequest, fmt.Errorf("%w: backup content is required", config.ErrInvalidBackup))
		return
	}

	env, payload, err := config.ParseAndDecryptBackup([]byte(req.Content), req.Passphrase)
	if err != nil {
		writeBackupCodeError(w, http.StatusBadRequest, err)
		return
	}

	s.configWriteMu.Lock()
	curCfg := s.GetConfig()
	newCfg, err := config.MergeImportedConfig(curCfg, payload, req.Mode, req.ApplyDeviceSettings)
	if err != nil {
		s.configWriteMu.Unlock()
		writeBackupCodeError(w, http.StatusBadRequest, err)
		return
	}
	if strings.EqualFold(strings.TrimSpace(req.Mode), "replace") && env.IncludeSecrets {
		newCfg.APIKey = payload.APIKey
	}
	// Never keep providers without required credentials enabled after restore
	// (e.g. backups exported without secrets or legacy unconfigured presets).
	newCfg.SanitizeActiveProviders()

	if curCfg != nil {
		_ = config.CreateConfigSnapshotBackup(curCfg.DBPath, curCfg)
	}
	dbUpdated := false
	if s.metrics != nil && s.metrics.DB() != nil {
		if err := config.SaveSecretsAndProvidersToDB(s.metrics.DB(), newCfg.DBPath, newCfg, true); err != nil {
			s.configWriteMu.Unlock()
			writeJSONError(w, http.StatusInternalServerError, "Failed to save credentials to SQLite: "+err.Error())
			return
		}
		dbUpdated = true
	}
	if err := config.SaveConfig(s.getConfigPath(), newCfg); err != nil {
		if dbUpdated && curCfg != nil && s.metrics != nil && s.metrics.DB() != nil {
			_ = config.SaveSecretsAndProvidersToDB(s.metrics.DB(), curCfg.DBPath, curCfg, false)
		}
		s.configWriteMu.Unlock()
		writeJSONError(w, http.StatusInternalServerError, "Failed to save device config: "+err.Error())
		return
	}

	proxyChanged := curCfg == nil || curCfg.ProxyURL != newCfg.ProxyURL

	s.mu.Lock()
	s.cfg = newCfg.Clone()
	if proxyChanged {
		s.applyHotTransport(newCfg.ProxyURL)
	}
	if s.router != nil {
		s.router.UpdateConfig(s.cfg)
	}
	listenPort := s.listenPort
	listenAllowLAN := s.listenAllowLAN
	cfgSnapshot := s.cfg.Clone()
	s.mu.Unlock()
	s.configWriteMu.Unlock()

	s.syncConfiguredAgents(cfgSnapshot)

	newListenLAN := newCfg.AllowLAN || newCfg.Host == "0.0.0.0"
	restartRequired := (listenPort != "" && newCfg.Port != listenPort) || (newListenLAN != listenAllowLAN)
	msg := "Configuration imported and applied"
	if restartRequired {
		msg = "Configuration imported (port or LAN bind changes take effect after gateway restart)"
	}

	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"success":          true,
		"provider_count":   len(newCfg.Providers),
		"restart_required": restartRequired,
		"message":          msg,
	})
}
