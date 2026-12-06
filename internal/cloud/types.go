package cloud

import (
	"errors"
	"strings"

	"github.com/open-free-llm-api/lapwing/internal/config"
)

const (
	DefaultBaseURL          = "https://freellm.net"
	DeepLinkScheme          = "lapwing"
	catalogAPIVersionHeader = "X-Lapwing-Catalog-API"
	catalogAPIVersion       = "2"
)

var (
	ErrNotLoggedIn    = errors.New("not logged in to FreeLLM.net")
	ErrProRequired    = errors.New("FreeLLM Pro subscription is required for cloud sync")
	ErrSessionRevoked = errors.New("FreeLLM.net session expired or revoked")
	ErrInvalidState   = errors.New("invalid or expired OAuth state")
	ErrInvalidLink    = errors.New("invalid lapwing:// deep link")
)

type CatalogSyncMeta struct {
	CatalogVersion           string   `json:"catalog_version,omitempty"`
	LastCatalogSyncAt        string   `json:"last_catalog_sync_at,omitempty"`
	CanFreeSync              *bool    `json:"can_free_sync,omitempty"`
	HasCatalogChanges        *bool    `json:"has_catalog_changes,omitempty"`
	AddedProvidersCount      int      `json:"added_providers_count,omitempty"`
	AddedModelsCount         int      `json:"added_models_count,omitempty"`
	DeprecatedModelsCount    int      `json:"deprecated_models_count,omitempty"`
	DeprecatedProvidersCount int      `json:"deprecated_providers_count,omitempty"`
	FreeCatalogSlugs         []string `json:"free_catalog_slugs,omitempty"`
	FreeProviderCount        int      `json:"free_provider_count,omitempty"`
	PlusProviderCount        int      `json:"plus_provider_count,omitempty"`
	TotalProviderCount       int      `json:"total_provider_count,omitempty"`
	TotalModelCount          int      `json:"total_model_count,omitempty"`
	VaultRequiresPlus        *bool    `json:"vault_requires_plus,omitempty"`
}

type ProRequiredError struct {
	Code                     string   `json:"code,omitempty"`
	Message                  string   `json:"error,omitempty"`
	Reason                   string   `json:"reason,omitempty"`
	CatalogVersion           string   `json:"catalog_version,omitempty"`
	LastCatalogSyncAt        string   `json:"last_catalog_sync_at,omitempty"`
	CanFreeSync              *bool    `json:"can_free_sync,omitempty"`
	HasCatalogChanges        *bool    `json:"has_catalog_changes,omitempty"`
	AddedProvidersCount      int      `json:"added_providers_count,omitempty"`
	AddedModelsCount         int      `json:"added_models_count,omitempty"`
	DeprecatedModelsCount    int      `json:"deprecated_models_count,omitempty"`
	DeprecatedProvidersCount int      `json:"deprecated_providers_count,omitempty"`
	FreeCatalogSlugs         []string `json:"free_catalog_slugs,omitempty"`
	FreeProviderCount        int      `json:"free_provider_count,omitempty"`
	PlusProviderCount        int      `json:"plus_provider_count,omitempty"`
	TotalProviderCount       int      `json:"total_provider_count,omitempty"`
	TotalModelCount          int      `json:"total_model_count,omitempty"`
	VaultRequiresPlus        *bool    `json:"vault_requires_plus,omitempty"`
	VaultFreeLimit           int      `json:"vault_free_limit,omitempty"`
	VaultImportedIDs         []string `json:"vault_imported_ids,omitempty"`
}

func (e *ProRequiredError) Error() string {
	if e != nil && strings.TrimSpace(e.Message) != "" {
		return strings.TrimSpace(e.Message)
	}
	return ErrProRequired.Error()
}

func (e *ProRequiredError) Unwrap() error {
	return ErrProRequired
}

func (e *ProRequiredError) SyncMeta() CatalogSyncMeta {
	if e == nil {
		return CatalogSyncMeta{}
	}
	return CatalogSyncMeta{
		CatalogVersion:           e.CatalogVersion,
		LastCatalogSyncAt:        e.LastCatalogSyncAt,
		CanFreeSync:              e.CanFreeSync,
		HasCatalogChanges:        e.HasCatalogChanges,
		AddedProvidersCount:      e.AddedProvidersCount,
		AddedModelsCount:         e.AddedModelsCount,
		DeprecatedModelsCount:    e.DeprecatedModelsCount,
		DeprecatedProvidersCount: e.DeprecatedProvidersCount,
		FreeCatalogSlugs:         e.FreeCatalogSlugs,
		FreeProviderCount:        e.FreeProviderCount,
		PlusProviderCount:        e.PlusProviderCount,
		TotalProviderCount:       e.TotalProviderCount,
		TotalModelCount:          e.TotalModelCount,
		VaultRequiresPlus:        e.VaultRequiresPlus,
	}
}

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
	CloudID            string            `json:"cloud_id"`
	Slug               string            `json:"slug"`
	Name               string            `json:"name"`
	DisplayName        string            `json:"display_name,omitempty"`
	Source             string            `json:"source,omitempty"` // "freellm_vault" | "freellm_curated"
	GatewayType        string            `json:"gateway_type"`
	Type               string            `json:"type,omitempty"`
	BaseURL            string            `json:"base_url,omitempty"`
	APIKey             string            `json:"api_key,omitempty"`
	Enabled            *bool             `json:"enabled,omitempty"`
	QuotaSpec          *config.QuotaSpec `json:"quota_spec,omitempty"`
	Models             []CloudModel      `json:"models,omitempty"`
	ModelIDs           []string          `json:"model_ids,omitempty"`
	DeprecatedModelIDs []string          `json:"deprecated_model_ids,omitempty"`
	ProviderDeprecated bool              `json:"provider_deprecated,omitempty"`
}

type SyncResponse struct {
	CatalogVersion           string          `json:"catalog_version,omitempty"`
	SyncedAt                 int64           `json:"synced_at,omitempty"`
	NotModified              bool            `json:"not_modified,omitempty"`
	AddedProvidersCount      int             `json:"added_providers_count,omitempty"`
	AddedModelsCount         int             `json:"added_models_count,omitempty"`
	DeprecatedModelsCount    int             `json:"deprecated_models_count,omitempty"`
	DeprecatedProvidersCount int             `json:"deprecated_providers_count,omitempty"`
	Account                  *CloudAccount   `json:"account,omitempty"`
	User                     *CloudAccount   `json:"user,omitempty"`
	Providers                []CloudProvider `json:"providers"`
}

type SyncResult struct {
	Success                  bool   `json:"success"`
	NotModified              bool   `json:"not_modified,omitempty"`
	AddedCount               int    `json:"added_count"`
	UpdatedCount             int    `json:"updated_count"`
	CuratedCount             int    `json:"curated_count"`
	VaultCount               int    `json:"vault_count"`
	AddedModelsCount         int    `json:"added_models_count,omitempty"`
	DeprecatedModelsCount    int    `json:"deprecated_models_count,omitempty"`
	DeprecatedProvidersCount int    `json:"deprecated_providers_count,omitempty"`
	SyncedAt                 int64  `json:"synced_at"`
	Message                  string `json:"message,omitempty"`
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
