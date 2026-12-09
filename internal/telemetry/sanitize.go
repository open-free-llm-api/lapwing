package telemetry

import (
	"net"
	"net/url"
	"os"
	"runtime"
	"sort"
	"strings"
)

const (
	EventAppStart    = "lapwing_app_start"
	EventHeartbeat   = "lapwing_heartbeat"
	EventAgentAction = "lapwing_agent_action"
	EventRouteSaved  = "lapwing_route_saved"
	EventCloudSync   = "lapwing_cloud_sync"
	EventLLMRequest  = "lapwing_llm_request"
	EventLLMError    = "lapwing_llm_error"
)

const (
	DisabledReasonNone         = ""
	DisabledReasonEnvDisabled  = "env_disabled"
	DisabledReasonUserDisabled = "user_disabled"
	DisabledReasonDevBuild     = "dev_build"
	DisabledReasonNoEndpoint   = "no_endpoint"
)

var allowedEvents = map[string]struct{}{
	EventAppStart:    {},
	EventHeartbeat:   {},
	EventAgentAction: {},
	EventRouteSaved:  {},
	EventCloudSync:   {},
	EventLLMRequest:  {},
	EventLLMError:    {},
}

// allowedPropertyKeys is the strict client-side property allowlist (49 keys),
// transparently forwarded by the schema-agnostic telemetry proxy.
var allowedPropertyKeys = map[string]struct{}{
	"app_mode":              {},
	"version":               {},
	"os":                    {},
	"os_version":            {},
	"arch":                  {},
	"locale":                {},
	"agents":                {},
	"direct_mode_agents":    {},
	"provider_types":        {},
	"provider_sources":      {},
	"provider_count":        {},
	"route_count":           {},
	"has_custom_routes":     {},
	"affinity_policy":       {},
	"allow_lan":             {},
	"auto_fallback":         {},
	"has_traffic_24h":       {},
	"requests_24h_bucket":   {},
	"cloud_logged_in":       {},
	"cloud_is_pro":          {},
	"cloud_auto_sync":       {},
	"cloud_catalog_claimed": {},
	"agent":                 {},
	"action":                {},
	"strategy":              {},
	"target_count":          {},
	"provider_name":         {},
	"provider_type":         {},
	"provider_source":       {},
	"model":                 {},
	"protocol":              {},
	"is_stream":             {},
	"success":               {},
	"status_code":           {},
	"input_tokens":          {},
	"output_tokens":         {},
	"cached_tokens":         {},
	"total_tokens":          {},
	"duration_ms":           {},
	"ttft_ms":               {},
	"error_category":        {},
	"error_code":            {},
	"failover_used":         {},
	"request_count":         {},
	"success_count":         {},
	"error_count":           {},
	"stream_count":          {},
	"failover_count":        {},
	"window_seconds":        {},
}

var allowedRequests24hBuckets = map[string]struct{}{
	"0":        {},
	"1-10":     {},
	"11-100":   {},
	"101-1000": {},
	"1000+":    {},
}

// IsAllowedEvent reports whether name is in the strict telemetry event allowlist.
func IsAllowedEvent(name string) bool {
	_, ok := allowedEvents[name]
	return ok
}

// IsEnvDisabled reports whether DO_NOT_TRACK or LAPWING_TELEMETRY disables telemetry.
func IsEnvDisabled() bool {
	dnt := strings.ToLower(strings.TrimSpace(os.Getenv("DO_NOT_TRACK")))
	if dnt == "1" || dnt == "true" {
		return true
	}
	lt := strings.ToLower(strings.TrimSpace(os.Getenv("LAPWING_TELEMETRY")))
	if lt == "0" || lt == "false" || lt == "off" {
		return true
	}
	return false
}

// IsDebugMode reports whether LAPWING_TELEMETRY_DEBUG enables local payload logging without HTTP transmission.
func IsDebugMode() bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv("LAPWING_TELEMETRY_DEBUG")))
	return v == "1" || v == "true"
}

// IsDevEnvironment reports whether GATEWAY_ENV indicates a local development run.
func IsDevEnvironment() bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv("GATEWAY_ENV")))
	return v == "development" || v == "dev"
}

// IsDevVersion reports whether a version string represents a development/nightly build.
func IsDevVersion(v string) bool {
	s := strings.ToLower(strings.TrimSpace(v))
	s = strings.TrimPrefix(s, "v")
	if s == "" || strings.HasPrefix(s, "dev") {
		return true
	}
	if dash := strings.IndexByte(s, '-'); dash >= 0 {
		pre := s[dash+1:]
		if plus := strings.IndexByte(pre, '+'); plus >= 0 {
			pre = pre[:plus]
		}
		for _, part := range strings.Split(pre, ".") {
			if part == "dev" || part == "nightly" || strings.HasPrefix(part, "dev") {
				return true
			}
		}
	}
	return false
}

// NormalizeAppMode returns "desktop" or "cli".
func NormalizeAppMode(raw string) string {
	if strings.EqualFold(strings.TrimSpace(raw), "desktop") {
		return "desktop"
	}
	return "cli"
}

// NormalizeLocale returns "zh" or "en".
func NormalizeLocale(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if strings.HasPrefix(s, "zh") {
		return "zh"
	}
	return "en"
}

// NormalizeAgentID maps internal or alias agent identifiers to canonical built-in telemetry enums.
// Unknown or custom identifiers return "" and are dropped.
func NormalizeAgentID(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "claude", "claude_code", "claude-code", "claudecode", "claude code":
		return "claude_code"
	case "codex":
		return "codex"
	case "opencode", "open-code":
		return "opencode"
	case "pi", "pi-agent", "pi-coding-agent", "pi_agent":
		return "pi"
	case "agy", "antigravity", "antigravity-cli", "antigravity cli":
		return "antigravity"
	case "hermes", "hermes-agent", "hermes agent":
		return "hermes"
	case "openclaw", "open-claw":
		return "openclaw"
	default:
		return ""
	}
}

// NormalizeProviderType maps provider type aliases to canonical built-in enums.
// Unknown or custom provider types return "" and are dropped.
func NormalizeProviderType(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "gcp_vertex_ai", "vertex_ai", "gcp":
		return "gcp_vertex_ai"
	case "google_ai_studio", "ai_studio":
		return "google_ai_studio"
	case "anthropic_messages", "anthropic", "anthropic_compatible":
		return "anthropic_messages"
	case "openai_responses", "responses":
		return "openai_responses"
	case "openai_compatible", "openai_chat", "openrouter", "nvidia":
		return "openai_compatible"
	default:
		return ""
	}
}

// NormalizeAffinityPolicy maps routing affinity policies to a strict enum.
func NormalizeAffinityPolicy(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "sticky":
		return "sticky"
	case "round_robin":
		return "round_robin"
	case "lowest_latency":
		return "lowest_latency"
	case "priority":
		return "priority"
	default:
		return "other"
	}
}

// NormalizeRouteStrategy maps route strategies to a strict enum.
func NormalizeRouteStrategy(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "priority":
		return "priority"
	case "round_robin":
		return "round_robin"
	case "auto_pool":
		return "auto_pool"
	default:
		return "other"
	}
}

// NormalizeAgentAction maps agent lifecycle actions to a strict enum.
func NormalizeAgentAction(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "connect", "apply":
		return "connect"
	case "disconnect":
		return "disconnect"
	case "restore":
		return "restore"
	case "direct_mode", "direct", "apply_provider", "config_only":
		return "direct_mode"
	default:
		return ""
	}
}

// NormalizeProviderSource maps provider source strings to strict built-in source enums.
// Unknown values return "" and are dropped.
func NormalizeProviderSource(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "manual":
		return "manual"
	case "imported":
		return "imported"
	case "freellm_vault":
		return "freellm_vault"
	case "freellm_curated":
		return "freellm_curated"
	default:
		return ""
	}
}

// NormalizeCloudAction maps cloud sync / funnel actions to a strict enum.
func NormalizeCloudAction(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "login_started":
		return "login_started"
	case "login_succeeded":
		return "login_succeeded"
	case "login_failed":
		return "login_failed"
	case "vault_import":
		return "vault_import"
	case "catalog_claim":
		return "catalog_claim"
	case "catalog_update":
		return "catalog_update"
	case "catalog_restore":
		return "catalog_restore"
	case "sync":
		return "sync"
	case "pro_gate_hit":
		return "pro_gate_hit"
	case "deeplink_import":
		return "deeplink_import"
	case "logout":
		return "logout"
	default:
		return ""
	}
}

// BucketRequests24h converts a raw 24-hour request count into a coarse privacy-preserving bucket.
func BucketRequests24h(count int) string {
	switch {
	case count <= 0:
		return "0"
	case count <= 10:
		return "1-10"
	case count <= 100:
		return "11-100"
	case count <= 1000:
		return "101-1000"
	default:
		return "1000+"
	}
}

// SanitizeVersion strips leading 'v' and keeps only safe SemVer characters.
func SanitizeVersion(raw string) string {
	s := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(raw), "v"), "V")
	if s == "" {
		return "0.1.0"
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s) && b.Len() < 32; i++ {
		c := s[i]
		if (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '.' || c == '-' || c == '+' {
			b.WriteByte(c)
		}
	}
	if b.Len() == 0 {
		return "0.1.0"
	}
	return b.String()
}

// SanitizeOSVersion cleans an OS version or Linux distro release string, bounding it to 64 chars
// and rejecting URLs, file paths, emails, or control characters.
func SanitizeOSVersion(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	lower := strings.ToLower(trimmed)
	if strings.Contains(lower, "://") ||
		strings.HasPrefix(trimmed, "/") ||
		strings.ContainsAny(trimmed, `\@`) ||
		strings.Contains(trimmed, "..") {
		return ""
	}
	var b strings.Builder
	b.Grow(min(len(trimmed), 64))
	lastSpace := false
	for i := 0; i < len(trimmed) && b.Len() < 64; i++ {
		c := trimmed[i]
		switch {
		case (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') ||
			c == '.' || c == '-' || c == '_' || c == '+' || c == '(' || c == ')' || c == '/':
			b.WriteByte(c)
			lastSpace = false
		case c == ' ' || c == '\t' || c == '\r' || c == '\n':
			if b.Len() > 0 && !lastSpace {
				b.WriteByte(' ')
				lastSpace = true
			}
		}
	}
	return strings.TrimSpace(b.String())
}

func sanitizeAgentsSlice(in []string) []string {
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, raw := range in {
		id := NormalizeAgentID(raw)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

func sanitizeProviderTypesMap(in map[string]int) map[string]int {
	out := make(map[string]int)
	for rawType, count := range in {
		if count <= 0 {
			continue
		}
		canonical := NormalizeProviderType(rawType)
		if canonical == "" {
			continue
		}
		out[canonical] += count
	}
	return out
}

func sanitizeProviderSourcesMap(in map[string]int) map[string]int {
	out := make(map[string]int)
	for rawSource, count := range in {
		if count <= 0 {
			continue
		}
		canonical := NormalizeProviderSource(rawSource)
		if canonical == "" {
			continue
		}
		out[canonical] += count
	}
	return out
}

func sanitizePlatformToken(raw, fallback string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return fallback
	}
	var b strings.Builder
	for i := 0; i < len(s) && b.Len() < 16; i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' {
			b.WriteByte(c)
		}
	}
	if b.Len() == 0 {
		return fallback
	}
	return b.String()
}

// SanitizeProperties enforces the strict property key & value allowlist so sensitive or unknown fields can never be emitted.
func SanitizeProperties(event string, in map[string]interface{}) map[string]interface{} {
	out := make(map[string]interface{}, len(in))
	for k, v := range in {
		if _, allowed := allowedPropertyKeys[k]; !allowed {
			continue
		}
		switch k {
		case "app_mode":
			if s, ok := v.(string); ok {
				out[k] = NormalizeAppMode(s)
			}
		case "version":
			if s, ok := v.(string); ok {
				out[k] = SanitizeVersion(s)
			}
		case "os":
			if s, ok := v.(string); ok {
				out[k] = sanitizePlatformToken(s, runtime.GOOS)
			}
		case "os_version":
			if s, ok := v.(string); ok {
				if clean := SanitizeOSVersion(s); clean != "" {
					out[k] = clean
				}
			}
		case "arch":
			if s, ok := v.(string); ok {
				out[k] = sanitizePlatformToken(s, runtime.GOARCH)
			}
		case "locale":
			if s, ok := v.(string); ok {
				out[k] = NormalizeLocale(s)
			}
		case "agents", "direct_mode_agents":
			if sl, ok := v.([]string); ok {
				out[k] = sanitizeAgentsSlice(sl)
			}
		case "provider_types":
			if mp, ok := v.(map[string]int); ok {
				out[k] = sanitizeProviderTypesMap(mp)
			}
		case "provider_sources":
			if mp, ok := v.(map[string]int); ok {
				out[k] = sanitizeProviderSourcesMap(mp)
			}
		case "provider_count", "route_count", "target_count":
			if n, ok := v.(int); ok {
				if n < 0 {
					n = 0
				}
				out[k] = n
			}
		case "has_custom_routes", "allow_lan", "auto_fallback", "has_traffic_24h",
			"cloud_logged_in", "cloud_is_pro", "cloud_auto_sync", "cloud_catalog_claimed":
			if b, ok := v.(bool); ok {
				out[k] = b
			}
		case "affinity_policy":
			if s, ok := v.(string); ok {
				out[k] = NormalizeAffinityPolicy(s)
			}
		case "requests_24h_bucket":
			if s, ok := v.(string); ok {
				if _, valid := allowedRequests24hBuckets[s]; valid {
					out[k] = s
				} else {
					out[k] = "0"
				}
			}
		case "agent":
			if s, ok := v.(string); ok {
				switch event {
				case EventAgentAction:
					if id := NormalizeAgentID(s); id != "" {
						out[k] = id
					}
				case EventLLMRequest, EventLLMError:
					out[k] = NormalizeClientAgent(s)
				}
			}
		case "action":
			if s, ok := v.(string); ok {
				var norm string
				switch event {
				case EventAgentAction:
					norm = NormalizeAgentAction(s)
				case EventCloudSync:
					norm = NormalizeCloudAction(s)
				}
				if norm != "" {
					out[k] = norm
				}
			}
		case "strategy":
			if s, ok := v.(string); ok {
				out[k] = NormalizeRouteStrategy(s)
			}
		case "provider_name":
			if event == EventLLMRequest || event == EventLLMError {
				if s, ok := v.(string); ok {
					if clean := SanitizeProviderName(s); clean != "" {
						out[k] = clean
					}
				}
			}
		case "provider_type":
			if event == EventLLMRequest || event == EventLLMError {
				if s, ok := v.(string); ok {
					if canonical := NormalizeProviderType(s); canonical != "" {
						out[k] = canonical
					}
				}
			}
		case "provider_source":
			if event == EventLLMRequest || event == EventLLMError {
				if s, ok := v.(string); ok {
					if canonical := NormalizeProviderSource(s); canonical != "" {
						out[k] = canonical
					}
				}
			}
		case "model":
			if event == EventLLMRequest || event == EventLLMError {
				if s, ok := v.(string); ok {
					if clean := SanitizeModel(s); clean != "" {
						out[k] = clean
					}
				}
			}
		case "protocol":
			if event == EventLLMRequest || event == EventLLMError {
				if s, ok := v.(string); ok {
					out[k] = NormalizeProtocol(s)
				}
			}
		case "is_stream", "success", "failover_used":
			if event == EventLLMRequest || event == EventLLMError {
				if b, ok := v.(bool); ok {
					out[k] = b
				}
			}
		case "status_code":
			if event == EventLLMRequest || event == EventLLMError {
				if n, ok := asInt(v); ok {
					out[k] = clampInt(n, 0, maxStatusCode)
				}
			}
		case "input_tokens", "output_tokens", "cached_tokens":
			if event == EventLLMRequest {
				if n, ok := asInt(v); ok {
					out[k] = clampInt(n, 0, maxSingleTokens)
				}
			}
		case "total_tokens":
			if event == EventLLMRequest {
				if n, ok := asInt(v); ok {
					out[k] = clampInt(n, 0, maxTotalTokens)
				}
			}
		case "duration_ms", "ttft_ms":
			if event == EventLLMRequest || event == EventLLMError {
				if n, ok := asInt64(v); ok {
					out[k] = clampInt64ToInt(n, 0, maxDurationMs)
				}
			}
		case "error_category":
			if event == EventLLMRequest || event == EventLLMError {
				if s, ok := v.(string); ok {
					out[k] = NormalizeErrorCategory(s)
				}
			}
		case "error_code":
			if event == EventLLMRequest || event == EventLLMError {
				if s, ok := v.(string); ok {
					if clean := SanitizeErrorCode(s); clean != "" {
						out[k] = clean
					}
				}
			}
		case "request_count", "success_count", "stream_count":
			if event == EventLLMRequest {
				if n, ok := asInt(v); ok {
					out[k] = clampInt(n, 0, maxAggregateCount)
				}
			}
		case "error_count", "failover_count":
			if event == EventLLMRequest || event == EventLLMError {
				if n, ok := asInt(v); ok {
					out[k] = clampInt(n, 0, maxAggregateCount)
				}
			}
		case "window_seconds":
			if event == EventLLMRequest || event == EventLLMError {
				if n, ok := asInt(v); ok {
					out[k] = clampInt(n, 1, maxWindowSeconds)
				}
			}
		}
	}
	return out
}

func asInt(v interface{}) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case int32:
		return int(n), true
	default:
		return 0, false
	}
}

func asInt64(v interface{}) (int64, bool) {
	switch n := v.(type) {
	case int64:
		return n, true
	case int:
		return int64(n), true
	case int32:
		return int64(n), true
	default:
		return 0, false
	}
}

func isLoopbackHost(host string) bool {
	h := strings.Trim(strings.ToLower(strings.TrimSpace(host)), "[]")
	if h == "localhost" || h == "127.0.0.1" || h == "::1" {
		return true
	}
	if ip := net.ParseIP(h); ip != nil && ip.IsLoopback() {
		return true
	}
	return false
}

func isLoopbackURL(rawURL string) bool {
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	return isLoopbackHost(u.Hostname())
}

// ValidateEndpoint validates a telemetry proxy base URL and returns the full POST /v1/events URL and host.
// HTTPS is allowed for any valid host; HTTP is restricted to loopback addresses for local dev/testing.
func ValidateEndpoint(raw string) (postURL string, host string, ok bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.ContainsAny(trimmed, " \t\r\n") {
		return "", "", false
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" || u.Hostname() == "" {
		return "", "", false
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", "", false
	}
	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "https":
	case "http":
		if !isLoopbackHost(u.Hostname()) {
			return "", "", false
		}
	default:
		return "", "", false
	}

	basePath := strings.TrimRight(u.Path, "/")
	if !strings.HasSuffix(basePath, "/v1/events") {
		basePath += "/v1/events"
	}
	normalized := &url.URL{
		Scheme: scheme,
		Host:   u.Host,
		Path:   basePath,
	}
	return normalized.String(), u.Host, true
}
