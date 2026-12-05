package cloud

import (
	"errors"

	"github.com/open-free-llm-api/lapwing/internal/config"
)

const (
	DefaultBaseURL = "https://freellm.net"
	DeepLinkScheme = "lapwing"
)

var (
	ErrNotLoggedIn    = errors.New("not logged in to FreeLLM.net")
	ErrProRequired    = errors.New("FreeLLM Pro subscription is required for cloud sync")
	ErrSessionRevoked = errors.New("FreeLLM.net session expired or revoked")
	ErrInvalidState   = errors.New("invalid or expired OAuth state")
	ErrInvalidLink    = errors.New("invalid lapwing:// deep link")
)

type Session struct {
	AutoSync       bool   `json:"auto_sync"`
	CatalogClaimed bool   `json:"catalog_claimed"`
	CatalogVersion string `json:"catalog_version,omitempty"`
	LoggedIn       bool   `json:"logged_in"`
	Token          string `json:"-"`
	UserID         string `json:"user_id,omitempty"`
	Email          string `json:"email,omitempty"`
	Name           string `json:"name,omitempty"`
	AvatarURL      string `json:"avatar_url,omitempty"`
	IsPro          bool   `json:"is_pro"`
	Plan           string `json:"plan,omitempty"`
	PlanExpiresAt  string `json:"plan_expires_at,omitempty"`
	LastSyncAt     int64  `json:"last_sync_at,omitempty"`
	ETag           string `json:"etag,omitempty"`
}

type CloudAccount struct {
	ID            string `json:"id"`
	UserID        string `json:"user_id"`
	Email         string `json:"email"`
	Name          string `json:"name"`
	AvatarURL     string `json:"avatar_url"`
	IsPro         bool   `json:"is_pro"`
	Plan          string `json:"plan"`
	PlanExpiresAt string `json:"plan_expires_at"`
}

type CloudModel struct {
	ID               string            `json:"id"`
	CanonicalID      string            `json:"canonical_id,omitempty"`
	ContextWindow    int               `json:"context_window,omitempty"`
	SupportsTools    *bool             `json:"supports_tools,omitempty"`
	SupportsVision   *bool             `json:"supports_vision,omitempty"`
	SupportsReason   *bool             `json:"supports_reasoning,omitempty"`
	DefaultMaxTokens int               `json:"default_max_tokens,omitempty"`
	QuotaSpec        *config.QuotaSpec `json:"quota_spec,omitempty"`
}

type CloudProvider struct {
	CloudID     string            `json:"cloud_id"`
	Slug        string            `json:"slug"`
	Name        string            `json:"name"`
	DisplayName string            `json:"display_name,omitempty"`
	Source      string            `json:"source,omitempty"` // "freellm_vault" | "freellm_curated"
	GatewayType string            `json:"gateway_type"`
	Type        string            `json:"type,omitempty"`
	BaseURL     string            `json:"base_url,omitempty"`
	APIKey      string            `json:"api_key,omitempty"`
	Enabled     *bool             `json:"enabled,omitempty"`
	QuotaSpec   *config.QuotaSpec `json:"quota_spec,omitempty"`
	Models      []CloudModel      `json:"models,omitempty"`
	ModelIDs    []string          `json:"model_ids,omitempty"`
}

type SyncResponse struct {
	CatalogVersion string          `json:"catalog_version,omitempty"`
	SyncedAt       int64           `json:"synced_at,omitempty"`
	Account        *CloudAccount   `json:"account,omitempty"`
	User           *CloudAccount   `json:"user,omitempty"`
	Providers      []CloudProvider `json:"providers"`
}

type SyncResult struct {
	Success      bool   `json:"success"`
	NotModified  bool   `json:"not_modified,omitempty"`
	AddedCount   int    `json:"added_count"`
	UpdatedCount int    `json:"updated_count"`
	CuratedCount int    `json:"curated_count"`
	VaultCount   int    `json:"vault_count"`
	SyncedAt     int64  `json:"synced_at"`
	Message      string `json:"message,omitempty"`
}

type ClearResult struct {
	Success        bool   `json:"success"`
	ClearedCurated int    `json:"cleared_curated"`
	ClearedVault   int    `json:"cleared_vault"`
	RetainedManual int    `json:"retained_manual"`
	Message        string `json:"message"`
}

type DeepLinkImportRequest struct {
	ID           string   `json:"id"`
	APIKey       string   `json:"-"`
	HasAPIKey    bool     `json:"has_api_key"`
	Action       string   `json:"action"`
	Name         string   `json:"name"`
	Label        string   `json:"label,omitempty"`
	ProviderType string   `json:"provider_type"`
	BaseURL      string   `json:"base_url,omitempty"`
	Models       []string `json:"models"`
	Source       string   `json:"source"`
}
