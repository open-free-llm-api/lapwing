package cloud

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/open-free-llm-api/lapwing/internal/config"
)

// ParseDeepLink parses and validates a lapwing:// URL for safe user-confirmed import.
// Supported forms:
//
//	lapwing://v1/import?name=Groq&provider_type=openai_chat&base_url=https://api.groq.com/openai/v1&models=llama-3.3-70b-versatile
//	Optional api_key (or apiKey) is kept in memory until explicit user confirmation.
func ParseDeepLink(rawURL string) (*DeepLinkImportRequest, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return nil, fmt.Errorf("%w: empty URL", ErrInvalidLink)
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return nil, fmt.Errorf("%w: malformed URL", ErrInvalidLink)
	}
	if !strings.EqualFold(u.Scheme, DeepLinkScheme) {
		return nil, fmt.Errorf("%w: unsupported scheme", ErrInvalidLink)
	}

	route := strings.Trim(strings.ToLower(u.Host+u.Path), "/")
	if route != "v1/import" && route != "import" {
		return nil, fmt.Errorf("%w: unsupported route", ErrInvalidLink)
	}

	q, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return nil, fmt.Errorf("%w: malformed parameters", ErrInvalidLink)
	}
	for _, values := range q {
		if len(values) != 1 {
			return nil, fmt.Errorf("%w: duplicate parameters", ErrInvalidLink)
		}
	}
	if q.Get("token") != "" || q.Get("credentials_json") != "" {
		return nil, fmt.Errorf("%w: unsupported import parameters", ErrInvalidLink)
	}
	apiKey := strings.TrimSpace(q.Get("api_key"))
	if apiKey == "" {
		apiKey = strings.TrimSpace(q.Get("apiKey"))
	}
	if len(trimmed) > 65536 || len(apiKey) > 8192 {
		return nil, fmt.Errorf("%w: import too large", ErrInvalidLink)
	}

	name := strings.TrimSpace(q.Get("name"))
	if name == "" {
		return nil, fmt.Errorf("%w: missing provider name", ErrInvalidLink)
	}

	provType := strings.TrimSpace(q.Get("provider_type"))
	if provType == "" {
		provType = strings.TrimSpace(q.Get("type"))
	}
	if provType == "" {
		provType = "openai_chat"
	}

	baseURL := strings.TrimSpace(q.Get("base_url"))
	if baseURL != "" {
		bu, parseErr := url.Parse(baseURL)
		if parseErr != nil || bu.Host == "" || bu.User != nil || bu.RawQuery != "" || bu.Fragment != "" || (!strings.EqualFold(bu.Scheme, "http") && !strings.EqualFold(bu.Scheme, "https")) {
			return nil, fmt.Errorf("%w: base_url must be HTTP(S) without credentials, query or fragment", ErrInvalidLink)
		}
	}

	var models []string
	seen := make(map[string]bool)
	for _, rawM := range strings.Split(q.Get("models"), ",") {
		m := strings.TrimSpace(rawM)
		if m != "" && !seen[m] {
			seen[m] = true
			models = append(models, m)
		}
	}

	return &DeepLinkImportRequest{
		APIKey:       apiKey,
		HasAPIKey:    apiKey != "",
		Action:       "import",
		Name:         name,
		Label:        strings.TrimSpace(q.Get("label")),
		ProviderType: provType,
		BaseURL:      baseURL,
		Models:       models,
		Source:       config.SourceImported,
	}, nil
}
