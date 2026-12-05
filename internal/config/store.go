package config

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/pelletier/go-toml/v2"
)

const MaxDBBackups = 10

var backupSeq uint64

type providerSettingsPayload struct {
	Label           string                 `json:"label,omitempty"`
	Source          string                 `json:"source,omitempty"`
	CloudID         string                 `json:"cloud_id,omitempty"`
	AuthType        string                 `json:"auth_type,omitempty"`
	BaseURL         string                 `json:"base_url,omitempty"`
	ProjectID       string                 `json:"project_id,omitempty"`
	Location        string                 `json:"location,omitempty"`
	APIKey          string                 `json:"api_key,omitempty"`
	CredentialsJSON string                 `json:"credentials_json,omitempty"`
	Models          []string               `json:"models"`
	ModelStatus     map[string]ModelHealth `json:"model_status,omitempty"`
	QuotaSpec       *QuotaSpec             `json:"quota_spec,omitempty"`
	ModelQuotas     map[string]QuotaSpec   `json:"model_quotas,omitempty"`
}

func initStoreSchema(db *sql.DB) error {
	if db == nil {
		return nil
	}
	schema := `
	CREATE TABLE IF NOT EXISTS providers (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL,
		provider_type TEXT NOT NULL,
		enabled INTEGER NOT NULL DEFAULT 1,
		sort_order INTEGER NOT NULL DEFAULT 0,
		settings_config TEXT NOT NULL,
		updated_at INTEGER NOT NULL
	);
	CREATE TABLE IF NOT EXISTS gateway_secrets (
		key TEXT PRIMARY KEY,
		value TEXT NOT NULL,
		updated_at INTEGER NOT NULL
	);
	`
	_, err := db.Exec(schema)
	return err
}

// SyncStoreOnBoot reconciles the two-tier store on startup: SQLite is the SSOT for
// providers, API keys, and active_providers, while config.toml holds non-sensitive device settings.
// On first upgrade, legacy providers and secrets in config.toml are migrated to SQLite and scrubbed.
func SyncStoreOnBoot(db *sql.DB, dbPath, configPath string, cfg *Config) error {
	if db == nil || cfg == nil {
		return nil
	}
	if err := initStoreSchema(db); err != nil {
		return fmt.Errorf("init credential store schema: %w", err)
	}

	var migrated string
	_ = db.QueryRow(`SELECT value FROM gateway_secrets WHERE key = 'providers_migrated'`).Scan(&migrated)

	if migrated == "1" {
		if err := LoadSecretsAndProvidersFromDB(db, cfg); err != nil {
			return err
		}
		if configPath != "" && fileHasLegacySecrets(configPath) {
			_ = backupLegacyConfigOnce(dbPath, configPath)
			_ = SaveConfig(configPath, cfg)
		}
		return nil
	}

	if err := SaveSecretsAndProvidersToDB(db, dbPath, cfg, true); err != nil {
		return fmt.Errorf("migrate provider credentials to SQLite: %w", err)
	}

	if configPath != "" && fileHasLegacySecrets(configPath) {
		_ = backupLegacyConfigOnce(dbPath, configPath)
		_ = SaveConfig(configPath, cfg)
	}
	return nil
}

func fileHasLegacySecrets(path string) bool {
	b, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var rawMap map[string]interface{}
	if err := toml.Unmarshal(b, &rawMap); err == nil {
		if provs, ok := rawMap["providers"].([]interface{}); ok && len(provs) > 0 {
			return true
		}
		if v, ok := rawMap["api_key"].(string); ok && strings.TrimSpace(v) != "" {
			return true
		}
		if v, ok := rawMap["credentials_json"].(string); ok && strings.TrimSpace(v) != "" {
			return true
		}
		return false
	}
	s := string(b)
	return strings.Contains(s, "[[providers]]")
}

func backupLegacyConfigOnce(dbPath, configPath string) error {
	b, err := os.ReadFile(configPath)
	if err != nil || len(b) == 0 {
		return err
	}
	backupsDir := GetBackupsDir(dbPath)
	if backupsDir == "" {
		return nil
	}
	_ = os.MkdirAll(backupsDir, 0700)
	bakPath := filepath.Join(backupsDir, "config.pre-sqlite.toml.bak")
	if _, err := os.Stat(bakPath); os.IsNotExist(err) {
		return os.WriteFile(bakPath, b, 0600)
	}
	return nil
}

func GetBackupsDir(dbPath string) string {
	if dbPath == "" || dbPath == ":memory:" || strings.HasPrefix(dbPath, "file::memory:") {
		return ""
	}
	return filepath.Join(filepath.Dir(dbPath), "backups")
}

// SaveSecretsAndProvidersToDB atomically persists providers, active_providers, and the gateway API key to SQLite.
func SaveSecretsAndProvidersToDB(db *sql.DB, dbPath string, cfg *Config, createBackup bool) error {
	if db == nil || cfg == nil {
		return nil
	}
	if err := initStoreSchema(db); err != nil {
		return err
	}

	now := time.Now().Unix()
	activeSet := make(map[string]bool, len(cfg.ActiveProviders))
	for _, name := range cfg.ActiveProviders {
		activeSet[name] = true
	}

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.Exec(`DELETE FROM providers`); err != nil {
		return err
	}

	stmt, err := tx.Prepare(`INSERT INTO providers (id, name, provider_type, enabled, sort_order, settings_config, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	seenIDs := make(map[string]bool, len(cfg.Providers))
	for i, p := range cfg.Providers {
		id := strings.ToLower(strings.TrimSpace(p.Name))
		if id == "" {
			id = fmt.Sprintf("provider_%d", i)
		}
		if seenIDs[id] {
			continue
		}
		seenIDs[id] = true
		enabled := 0
		if activeSet[p.Name] {
			enabled = 1
		}
		payload := providerSettingsPayload{
			Label:           p.Label,
			Source:          p.EffectiveSource(),
			CloudID:         p.CloudID,
			AuthType:        p.AuthType,
			BaseURL:         p.BaseURL,
			ProjectID:       p.ProjectID,
			Location:        p.Location,
			APIKey:          p.APIKey,
			CredentialsJSON: p.CredentialsJSON,
			Models:          p.Models,
			ModelStatus:     p.ModelStatus,
			QuotaSpec:       p.QuotaSpec,
			ModelQuotas:     p.ModelQuotas,
		}
		if payload.Models == nil {
			payload.Models = []string{}
		}
		settingsJSON, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		if _, err := stmt.Exec(id, p.Name, p.Type, enabled, i, string(settingsJSON), now); err != nil {
			return err
		}
	}

	activeJSON, _ := json.Marshal(cfg.ActiveProviders)
	secrets := map[string]string{
		"providers_migrated": "1",
		"gateway_api_key":    cfg.APIKey,
		"active_providers":   string(activeJSON),
	}
	for k, v := range secrets {
		if _, err := tx.Exec(`INSERT INTO gateway_secrets (key, value, updated_at) VALUES (?, ?, ?)
			ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`, k, v, now); err != nil {
			return err
		}
	}

	if err := tx.Commit(); err != nil {
		return err
	}

	if dbPath != "" && dbPath != ":memory:" {
		_ = os.Chmod(dbPath, 0600)
	}
	if createBackup {
		_ = CreateConfigSnapshotBackup(dbPath, cfg)
	}
	return nil
}

func LoadSecretsAndProvidersFromDB(db *sql.DB, cfg *Config) error {
	if db == nil || cfg == nil {
		return nil
	}
	if err := initStoreSchema(db); err != nil {
		return err
	}

	if os.Getenv("GATEWAY_API_KEY") == "" {
		var gwKey string
		if err := db.QueryRow(`SELECT value FROM gateway_secrets WHERE key = 'gateway_api_key'`).Scan(&gwKey); err == nil {
			cfg.APIKey = gwKey
		}
	}

	rows, err := db.Query(`SELECT name, provider_type, enabled, settings_config FROM providers ORDER BY sort_order ASC`)
	if err != nil {
		return err
	}
	defer rows.Close()

	var providers []ProviderConfig
	var enabledFallback []string
	providerExists := make(map[string]bool)

	for rows.Next() {
		var name, pType, settingsRaw string
		var enabled int
		if err := rows.Scan(&name, &pType, &enabled, &settingsRaw); err != nil {
			continue
		}
		var payload providerSettingsPayload
		_ = json.Unmarshal([]byte(settingsRaw), &payload)
		p := ProviderConfig{
			Name:            name,
			Label:           payload.Label,
			Source:          payload.Source,
			CloudID:         payload.CloudID,
			Type:            pType,
			AuthType:        payload.AuthType,
			BaseURL:         payload.BaseURL,
			ProjectID:       payload.ProjectID,
			Location:        payload.Location,
			APIKey:          payload.APIKey,
			CredentialsJSON: payload.CredentialsJSON,
			Models:          payload.Models,
			ModelStatus:     payload.ModelStatus,
			QuotaSpec:       payload.QuotaSpec,
			ModelQuotas:     payload.ModelQuotas,
		}
		providers = append(providers, p)
		providerExists[name] = true
		if enabled == 1 {
			enabledFallback = append(enabledFallback, name)
		}
	}
	cfg.Providers = providers

	var activeRaw string
	if err := db.QueryRow(`SELECT value FROM gateway_secrets WHERE key = 'active_providers'`).Scan(&activeRaw); err == nil && activeRaw != "" {
		var savedActive []string
		if json.Unmarshal([]byte(activeRaw), &savedActive) == nil {
			// Preserve configured routing order while filtering out removed providers.
			filtered := make([]string, 0, len(savedActive))
			for _, a := range savedActive {
				if providerExists[a] {
					filtered = append(filtered, a)
				}
			}
			cfg.ActiveProviders = filtered
			return nil
		}
	}
	cfg.ActiveProviders = enabledFallback
	return nil
}

type configSnapshotBackup struct {
	SavedAt         int64            `json:"saved_at"`
	APIKey          string           `json:"api_key,omitempty"`
	ActiveProviders []string         `json:"active_providers"`
	Providers       []ProviderConfig `json:"providers"`
	DefaultModel    string           `json:"default_model,omitempty"`
	AffinityPolicy  string           `json:"affinity_policy,omitempty"`
	ProxyURL        string           `json:"proxy_url,omitempty"`
	Host            string           `json:"host,omitempty"`
	Port            string           `json:"port,omitempty"`
	AllowLAN        bool             `json:"allow_lan"`
}

// CreateConfigSnapshotBackup writes an atomic JSON snapshot of providers/config to backups/
// instead of copying the large requests table via VACUUM INTO, retaining the latest MaxDBBackups snapshots.
func CreateConfigSnapshotBackup(dbPath string, cfg *Config) error {
	backupsDir := GetBackupsDir(dbPath)
	if cfg == nil || backupsDir == "" {
		return nil
	}
	if err := os.MkdirAll(backupsDir, 0700); err != nil {
		return err
	}
	_ = os.Chmod(backupsDir, 0700)

	cp := cfg.Clone()
	snap := configSnapshotBackup{
		SavedAt:         time.Now().Unix(),
		APIKey:          cp.APIKey,
		ActiveProviders: cp.ActiveProviders,
		Providers:       cp.Providers,
		DefaultModel:    cp.DefaultModel,
		AffinityPolicy:  cp.AffinityPolicy,
		ProxyURL:        cp.ProxyURL,
		Host:            cp.Host,
		Port:            cp.Port,
		AllowLAN:        cp.AllowLAN,
	}
	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return err
	}

	seq := atomic.AddUint64(&backupSeq, 1)
	ts := time.Now().Format("20060102-150405")
	backupFile := filepath.Join(backupsDir, fmt.Sprintf("providers-%s-%04d.json", ts, seq%10000))
	if err := writeFileAtomic(backupFile, data, 0600); err != nil {
		return err
	}

	entries, err := os.ReadDir(backupsDir)
	if err != nil {
		return nil
	}
	var snaps []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasPrefix(e.Name(), "providers-") && strings.HasSuffix(e.Name(), ".json") {
			snaps = append(snaps, filepath.Join(backupsDir, e.Name()))
		}
	}
	sort.Strings(snaps)
	if len(snaps) > MaxDBBackups {
		for _, old := range snaps[:len(snaps)-MaxDBBackups] {
			_ = os.Remove(old)
		}
	}
	return nil
}

// CreateDBBackup creates an online SQLite backup via VACUUM INTO and retains the latest MaxDBBackups copies.
func CreateDBBackup(db *sql.DB, dbPath string) error {
	backupsDir := GetBackupsDir(dbPath)
	if db == nil || backupsDir == "" {
		return nil
	}
	if err := os.MkdirAll(backupsDir, 0700); err != nil {
		return err
	}
	_ = os.Chmod(backupsDir, 0700)

	seq := atomic.AddUint64(&backupSeq, 1)
	ts := time.Now().Format("20060102-150405")
	backupFile := filepath.Join(backupsDir, fmt.Sprintf("gateway-%s-%04d.db", ts, seq%10000))
	_ = os.Remove(backupFile)

	escaped := strings.ReplaceAll(backupFile, "'", "''")
	if _, err := db.Exec(fmt.Sprintf("VACUUM INTO '%s'", escaped)); err != nil {
		return err
	}
	_ = os.Chmod(backupFile, 0600)

	entries, err := os.ReadDir(backupsDir)
	if err != nil {
		return nil
	}
	var snaps []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasPrefix(e.Name(), "gateway-") && strings.HasSuffix(e.Name(), ".db") {
			snaps = append(snaps, filepath.Join(backupsDir, e.Name()))
		}
	}
	sort.Strings(snaps)
	if len(snaps) > MaxDBBackups {
		for _, old := range snaps[:len(snaps)-MaxDBBackups] {
			_ = os.Remove(old)
		}
	}
	return nil
}
