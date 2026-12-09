package telemetry

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"regexp"
	"strings"
)

const (
	ProtocolOpenAIChat        = "openai_chat"
	ProtocolOpenAIResponses   = "openai_responses"
	ProtocolAnthropicMessages = "anthropic_messages"
	ProtocolGeminiNative      = "gemini_native"
	ProtocolUnknown           = "unknown"
)

const (
	ErrorCategoryRateLimit429  = "rate_limit_429"
	ErrorCategoryAuthError     = "auth_error"
	ErrorCategoryQuotaExceeded = "quota_exceeded"
	ErrorCategoryTimeout       = "timeout"
	ErrorCategoryUpstream5xx   = "upstream_5xx"
	ErrorCategoryBadRequest4xx = "bad_request_4xx"
	ErrorCategoryNetworkError  = "network_error"
	ErrorCategoryProtocolError = "protocol_error"
	ErrorCategoryNoProvider    = "no_provider"
	ErrorCategoryCanceled      = "canceled"
	ErrorCategoryUnknown       = "unknown"
)

const (
	maxStatusCode   = 599
	maxSingleTokens = 100000000
	maxTotalTokens  = 200000000
	maxDurationMs   = 86400000
)

var allowedProtocols = map[string]struct{}{
	ProtocolOpenAIChat:        {},
	ProtocolOpenAIResponses:   {},
	ProtocolAnthropicMessages: {},
	ProtocolGeminiNative:      {},
	ProtocolUnknown:           {},
}

var allowedErrorCategories = map[string]struct{}{
	ErrorCategoryRateLimit429:  {},
	ErrorCategoryAuthError:     {},
	ErrorCategoryQuotaExceeded: {},
	ErrorCategoryTimeout:       {},
	ErrorCategoryUpstream5xx:   {},
	ErrorCategoryBadRequest4xx: {},
	ErrorCategoryNetworkError:  {},
	ErrorCategoryProtocolError: {},
	ErrorCategoryNoProvider:    {},
	ErrorCategoryCanceled:      {},
	ErrorCategoryUnknown:       {},
}

// LLMRequestEvent describes privacy-safe model usage, latency, and error metadata
// for a single proxied LLM inference request.
type LLMRequestEvent struct {
	ProviderName   string
	ProviderType   string
	ProviderSource string
	Agent          string
	Model          string
	Protocol       string
	IsStream       bool
	Success        bool
	StatusCode     int
	InputTokens    int
	OutputTokens   int
	CachedTokens   int
	TotalTokens    int
	DurationMs     int64
	TTFTMs         int64
	ErrorCategory  string
	ErrorCode      string
	FailoverUsed   bool
}

// NormalizeProtocol maps protocol names to the strict 5-value enum.
func NormalizeProtocol(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if _, ok := allowedProtocols[s]; ok {
		return s
	}
	return ProtocolUnknown
}

// NormalizeClientAgent maps a gateway-detected client display name (as stored on
// model.CodexRequest.Client, e.g. "Claude Code", "Codex", "Cline", "playground")
// to the canonical telemetry agent enum. Built-in managed agents share the exact
// IDs used by lapwing_agent_action, while additional recognized clients (Cursor,
// Playground, Protocol Check, and popular third-party AI tools) map to stable
// snake_case IDs. Unrecognized clients collapse to "unknown" so the agent
// dimension is always present without leaking raw User-Agent strings.
func NormalizeClientAgent(raw string) string {
	if id := NormalizeAgentID(raw); id != "" {
		return id
	}
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "cursor":
		return "cursor"
	case "playground":
		return "playground"
	case "protocol_check", "lapwing-check", "lapwing_check":
		return "protocol_check"
	case "cline":
		return "cline"
	case "roo_code", "roo-code", "roo code", "roocode":
		return "roo_code"
	case "kilo_code", "kilo-code", "kilo code", "kilocode":
		return "kilo_code"
	case "cherry_studio", "cherry-studio", "cherry studio", "cherrystudio":
		return "cherry_studio"
	case "zed":
		return "zed"
	case "aider":
		return "aider"
	case "continue", "continue.dev":
		return "continue"
	case "windsurf", "codeium":
		return "windsurf"
	case "trae":
		return "trae"
	case "gemini_cli", "gemini-cli", "gemini cli", "geminicli":
		return "gemini_cli"
	case "qwen_code", "qwen-code", "qwen code", "qwencode":
		return "qwen_code"
	case "kimi_code", "kimi-code", "kimi code", "kimi-cli", "kimicli":
		return "kimi_code"
	case "goose":
		return "goose"
	case "crush":
		return "crush"
	case "claude_desktop", "claude-desktop", "claude desktop":
		return "claude_desktop"
	case "open_webui", "open-webui", "open webui", "openwebui":
		return "open_webui"
	case "lobechat", "lobe-chat", "lobe chat":
		return "lobechat"
	case "chatbox":
		return "chatbox"
	default:
		return "unknown"
	}
}

// NormalizeErrorCategory maps an error category to the strict 11-value enum.
func NormalizeErrorCategory(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if _, ok := allowedErrorCategories[s]; ok {
		return s
	}
	return ErrorCategoryUnknown
}

var (
	secretSKPrefixRe = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])sk-`)
	secretBearerRe   = regexp.MustCompile(`(?i)\bbearer\s+`)
	emailPatternRe   = regexp.MustCompile(`\S+@\S+\.\S+`)
)

func containsSecretPattern(s string) bool {
	lower := strings.ToLower(s)
	return secretSKPrefixRe.MatchString(s) ||
		strings.Contains(s, "AIza") ||
		strings.Contains(lower, "ya29.") ||
		strings.Contains(lower, "ghp_") ||
		strings.Contains(lower, "gho_") ||
		strings.Contains(lower, "ghu_") ||
		strings.Contains(lower, "ghs_") ||
		strings.Contains(lower, "ghr_") ||
		strings.Contains(lower, "phc_") ||
		strings.Contains(lower, "phx_") ||
		secretBearerRe.MatchString(s)
}

// SanitizeProviderName cleans a provider display/config name (<= 64 bytes),
// rejecting URLs, emails, API-key-like tokens, and control characters.
func SanitizeProviderName(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	lower := strings.ToLower(trimmed)
	if strings.Contains(lower, "://") ||
		strings.Contains(trimmed, "@") ||
		containsSecretPattern(trimmed) {
		return ""
	}
	var b strings.Builder
	b.Grow(min(len(trimmed), 64))
	lastSpace := false
	for _, r := range trimmed {
		if r == ' ' || r == '\t' || r == '\r' || r == '\n' {
			if b.Len() > 0 && !lastSpace && b.Len()+1 <= 64 {
				b.WriteByte(' ')
				lastSpace = true
			}
			continue
		}
		if r < 0x20 || r == 0x7f {
			continue
		}
		runeStr := string(r)
		if b.Len()+len(runeStr) > 64 {
			break
		}
		b.WriteString(runeStr)
		lastSpace = false
	}
	return strings.TrimSpace(b.String())
}

// SanitizeModel cleans a model identifier (<= 100 chars), stripping query strings/fragments
// and rejecting URLs, filesystem paths, emails, API-key-like tokens, and control chars.
// Permits '@' for official Vertex AI versioned model IDs (e.g. claude-3-5-sonnet-v2@20241022).
func SanitizeModel(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	lower := strings.ToLower(trimmed)
	if strings.Contains(lower, "://") ||
		strings.HasPrefix(trimmed, "/") ||
		strings.Contains(trimmed, "..") ||
		strings.Contains(trimmed, `\`) ||
		emailPatternRe.MatchString(trimmed) ||
		containsSecretPattern(trimmed) {
		return ""
	}
	if idx := strings.IndexAny(trimmed, "?#"); idx >= 0 {
		trimmed = strings.TrimSpace(trimmed[:idx])
	}
	if trimmed == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(min(len(trimmed), 100))
	for i := 0; i < len(trimmed) && b.Len() < 100; i++ {
		c := trimmed[i]
		if (c >= '0' && c <= '9') ||
			(c >= 'a' && c <= 'z') ||
			(c >= 'A' && c <= 'Z') ||
			c == '.' || c == '-' || c == '_' || c == ':' || c == '/' || c == '+' || c == '@' {
			b.WriteByte(c)
		}
	}
	res := strings.Trim(b.String(), "/")
	if res == "" || emailPatternRe.MatchString(res) || containsSecretPattern(res) {
		return ""
	}
	return res
}

// SanitizeErrorCode enforces strict safe error-code syntax ([A-Za-z0-9._:-], 1..64 chars).
// Any raw prose, URLs, paths, or key-like tokens are rejected completely.
func SanitizeErrorCode(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > 64 {
		return ""
	}
	if containsSecretPattern(trimmed) {
		return ""
	}
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		valid := (c >= '0' && c <= '9') ||
			(c >= 'a' && c <= 'z') ||
			(c >= 'A' && c <= 'Z') ||
			c == '.' || c == '_' || c == ':' || c == '-'
		if !valid {
			return ""
		}
	}
	return trimmed
}

func clampInt(v, minVal, maxVal int) int {
	if v < minVal {
		return minVal
	}
	if v > maxVal {
		return maxVal
	}
	return v
}

func clampInt64ToInt(v int64, minVal, maxVal int) int {
	if v < int64(minVal) {
		return minVal
	}
	if v > int64(maxVal) {
		return maxVal
	}
	return int(v)
}

var explicitHTTPStatusRe = regexp.MustCompile(`(?i)\b(?:http(?:\s+status)?|status(?:\s+code)?|err(?:or)?)\s*[:=]?\s*([45]\d\d)\b|\b([45]\d\d)\s+(?:bad request|unauthorized|forbidden|not found|request timeout|unprocessable|too many requests|internal server error|bad gateway|service unavailable|gateway timeout)`)

// ClassifyLLMError maps a proxy/upstream error into a strict error_category enum,
// a safe fixed error_code token (never raw upstream prose), and a normalized HTTP status code.
func ClassifyLLMError(ctxErr, err error, statusCode int) (category string, code string, normalizedStatus int) {
	if err == nil {
		return ErrorCategoryUnknown, "unknown", clampInt(statusCode, 0, maxStatusCode)
	}

	raw := err.Error()
	lower := strings.ToLower(raw)

	// Detect whether err explicitly carried an upstream 4xx/5xx HTTP status (vs default 502 fallback).
	explicitHTTP := 0
	if m := explicitHTTPStatusRe.FindStringSubmatch(raw); len(m) >= 3 {
		digits := m[1]
		if digits == "" {
			digits = m[2]
		}
		if len(digits) == 3 {
			explicitHTTP = int(digits[0]-'0')*100 + int(digits[1]-'0')*10 + int(digits[2]-'0')
		}
	}
	if explicitHTTP == 0 && statusCode >= 400 && statusCode <= 599 && statusCode != http.StatusBadGateway {
		explicitHTTP = statusCode
	}

	// 1. Canceled
	if errors.Is(err, context.Canceled) || errors.Is(ctxErr, context.Canceled) || strings.Contains(lower, "context canceled") {
		if explicitHTTP == 0 {
			return ErrorCategoryCanceled, "context_canceled", 0
		}
		return ErrorCategoryCanceled, "context_canceled", clampInt(explicitHTTP, 0, maxStatusCode)
	}

	// 2. Timeout
	var netErr net.Error
	isTimeout := errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(ctxErr, context.DeadlineExceeded) ||
		(errors.As(err, &netErr) && netErr.Timeout()) ||
		explicitHTTP == http.StatusGatewayTimeout ||
		explicitHTTP == http.StatusRequestTimeout ||
		strings.Contains(lower, "deadline exceeded") ||
		strings.Contains(lower, "client.timeout") ||
		strings.Contains(lower, "i/o timeout") ||
		strings.Contains(lower, "timed out")
	if isTimeout {
		st := explicitHTTP
		if st == 0 {
			st = http.StatusGatewayTimeout
		}
		return ErrorCategoryTimeout, "deadline_exceeded", clampInt(st, 0, maxStatusCode)
	}

	// 3. No provider / unavailable route
	if strings.Contains(lower, "no active provider") ||
		strings.Contains(lower, "no available provider") ||
		(strings.Contains(lower, "target provider") && strings.Contains(lower, "not found")) ||
		strings.Contains(lower, "has no enabled target models") ||
		strings.Contains(lower, "has no available active targets") {
		code := "no_provider_available"
		if strings.Contains(lower, "target models") || strings.Contains(lower, "active targets") {
			code = "route_unavailable"
		}
		st := explicitHTTP
		if st == 0 {
			st = http.StatusServiceUnavailable
		}
		return ErrorCategoryNoProvider, code, clampInt(st, 0, maxStatusCode)
	}

	// 4. Quota exceeded (distinct from transient 429 rate limits when billing/insufficient_quota is signaled)
	if strings.Contains(lower, "insufficient_quota") ||
		strings.Contains(lower, "quota_exceeded") ||
		strings.Contains(lower, "billing_hard_limit") ||
		(strings.Contains(lower, "quota") && explicitHTTP != http.StatusTooManyRequests &&
			!strings.Contains(lower, "resource_exhausted") &&
			!strings.Contains(lower, "rate limit") &&
			!strings.Contains(lower, "rate_limit") &&
			!strings.Contains(lower, "too many requests")) {
		st := explicitHTTP
		if st == 0 {
			st = http.StatusTooManyRequests
		}
		ec := "quota_exceeded"
		if strings.Contains(lower, "insufficient_quota") {
			ec = "insufficient_quota"
		}
		return ErrorCategoryQuotaExceeded, ec, clampInt(st, 0, maxStatusCode)
	}

	// 5. Rate limit (429)
	if explicitHTTP == http.StatusTooManyRequests ||
		strings.Contains(lower, "resource_exhausted") ||
		strings.Contains(lower, "rate_limit") ||
		strings.Contains(lower, "rate limit") ||
		strings.Contains(lower, "too many requests") {
		ec := "rate_limit_exceeded"
		if strings.Contains(lower, "resource_exhausted") {
			ec = "RESOURCE_EXHAUSTED"
		}
		return ErrorCategoryRateLimit429, ec, http.StatusTooManyRequests
	}

	// 6. Auth error (401 / 403)
	if explicitHTTP == http.StatusUnauthorized ||
		explicitHTTP == http.StatusForbidden ||
		strings.Contains(lower, "invalid_api_key") ||
		strings.Contains(lower, "api key not valid") ||
		strings.Contains(lower, "permission_denied") ||
		strings.Contains(lower, "authentication_error") ||
		strings.Contains(lower, "unauthorized") {
		st := explicitHTTP
		if st == 0 {
			st = http.StatusUnauthorized
		}
		ec := "invalid_api_key"
		if st == http.StatusForbidden || strings.Contains(lower, "permission_denied") {
			ec = "permission_denied"
		}
		return ErrorCategoryAuthError, ec, clampInt(st, 0, maxStatusCode)
	}

	// 7. Bad request 4xx
	if (explicitHTTP >= 400 && explicitHTTP <= 499) ||
		strings.Contains(lower, "context_length") ||
		strings.Contains(lower, "exceeds the maximum") ||
		strings.Contains(lower, "too many tokens") ||
		strings.Contains(lower, "token count exceeds") ||
		strings.Contains(lower, "content_filter") ||
		strings.Contains(lower, "blocked prompt") ||
		strings.Contains(lower, "invalid_argument") ||
		strings.Contains(lower, "model_not_found") {
		st := explicitHTTP
		if st == 0 {
			st = http.StatusBadRequest
		}
		ec := fmt.Sprintf("http_%d", st)
		switch {
		case strings.Contains(lower, "context_length") || strings.Contains(lower, "exceeds the maximum") || strings.Contains(lower, "too many tokens") || strings.Contains(lower, "token count exceeds"):
			ec = "context_length_exceeded"
		case strings.Contains(lower, "content_filter") || strings.Contains(lower, "blocked prompt"):
			ec = "content_filter"
		case strings.Contains(lower, "model_not_found") || st == http.StatusNotFound:
			ec = "model_not_found"
		case strings.Contains(lower, "invalid_argument"):
			ec = "invalid_request"
		}
		return ErrorCategoryBadRequest4xx, ec, clampInt(st, 0, maxStatusCode)
	}

	// 8. Upstream 5xx (explicit HTTP 5xx or overloaded/service unavailable)
	if (explicitHTTP >= 500 && explicitHTTP <= 599) ||
		strings.Contains(lower, "overloaded") ||
		strings.Contains(lower, "internal server error") ||
		strings.Contains(lower, "service unavailable") ||
		strings.Contains(lower, "bad gateway") {
		st := explicitHTTP
		if st == 0 {
			if strings.Contains(lower, "service unavailable") || strings.Contains(lower, "overloaded") {
				st = http.StatusServiceUnavailable
			} else if strings.Contains(lower, "internal server error") {
				st = http.StatusInternalServerError
			} else {
				st = http.StatusBadGateway
			}
		}
		ec := fmt.Sprintf("http_%d", st)
		if strings.Contains(lower, "overloaded") {
			ec = "overloaded"
		}
		return ErrorCategoryUpstream5xx, ec, clampInt(st, 0, maxStatusCode)
	}

	// 9. Network / transport errors
	if strings.Contains(lower, "connection refused") ||
		strings.Contains(lower, "connection reset") ||
		strings.Contains(lower, "dial tcp") ||
		strings.Contains(lower, "no such host") ||
		strings.Contains(lower, "tls:") ||
		strings.Contains(lower, "x509:") ||
		strings.Contains(lower, "broken pipe") ||
		strings.Contains(lower, "proxyconnect") ||
		strings.Contains(lower, "network is unreachable") ||
		strings.Contains(lower, "unexpected eof") ||
		strings.HasSuffix(lower, ": eof") ||
		lower == "eof" {
		ec := "network_error"
		switch {
		case strings.Contains(lower, "connection refused"):
			ec = "connection_refused"
		case strings.Contains(lower, "no such host"):
			ec = "dns_error"
		case strings.Contains(lower, "tls:") || strings.Contains(lower, "x509:"):
			ec = "tls_error"
		case strings.Contains(lower, "eof"):
			ec = "eof"
		}
		st := clampInt(statusCode, 0, maxStatusCode)
		if st == 0 {
			st = http.StatusBadGateway
		}
		return ErrorCategoryNetworkError, ec, st
	}

	// 10. Protocol / decode errors
	if strings.Contains(lower, "unmarshal") ||
		strings.Contains(lower, "invalid json") ||
		strings.Contains(lower, "unexpected end of json") ||
		strings.Contains(lower, "empty response") ||
		strings.Contains(lower, "malformed") ||
		strings.Contains(lower, "decode") {
		ec := "protocol_error"
		if strings.Contains(lower, "empty response") {
			ec = "empty_response"
		}
		st := clampInt(statusCode, 0, maxStatusCode)
		if st == 0 {
			st = http.StatusBadGateway
		}
		return ErrorCategoryProtocolError, ec, st
	}

	// 11. Fallback
	if statusCode >= 500 && statusCode <= 599 {
		return ErrorCategoryUpstream5xx, fmt.Sprintf("http_%d", statusCode), clampInt(statusCode, 0, maxStatusCode)
	}
	return ErrorCategoryUnknown, "unknown", clampInt(statusCode, 0, maxStatusCode)
}
