package adapter

import (
	"context"
	"net/http"
	"strings"
	"unicode"
)

type forwardHeadersKey struct{}

// ForwardHeaders carries sanitized client headers eligible for safe outbound passthrough.
type ForwardHeaders struct {
	UserAgent     string
	AnthropicBeta string
}

// WithForwardHeaders attaches sanitized forward headers to ctx.
// If both headers are empty after sanitization, ctx is returned unchanged.
func WithForwardHeaders(ctx context.Context, h ForwardHeaders) context.Context {
	sanitized := ForwardHeaders{
		UserAgent:     sanitizeForwardUserAgent(h.UserAgent),
		AnthropicBeta: sanitizeAnthropicBeta(h.AnthropicBeta),
	}
	if sanitized.UserAgent == "" && sanitized.AnthropicBeta == "" {
		return ctx
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, forwardHeadersKey{}, sanitized)
}

func forwardHeadersFromContext(ctx context.Context) (ForwardHeaders, bool) {
	if ctx == nil {
		return ForwardHeaders{}, false
	}
	h, ok := ctx.Value(forwardHeadersKey{}).(ForwardHeaders)
	return h, ok
}

func sanitizeForwardUserAgent(ua string) string {
	ua = strings.TrimSpace(ua)
	if ua == "" || len(ua) > 512 {
		return ""
	}
	for _, r := range ua {
		if r < 0x20 || r == 0x7f {
			return ""
		}
	}
	lower := strings.ToLower(ua)
	if strings.HasPrefix(lower, "mozilla/") ||
		strings.Contains(lower, "applewebkit/") ||
		strings.Contains(lower, "chrome/") ||
		strings.Contains(lower, "safari/") ||
		strings.Contains(lower, "firefox/") ||
		strings.Contains(lower, "edg/") ||
		strings.Contains(lower, "webkit/") ||
		strings.Contains(lower, "trident/") ||
		strings.Contains(lower, "go-http-client") ||
		strings.Contains(lower, "lapwing") ||
		strings.Contains(lower, "wails") {
		return ""
	}
	return ua
}

func sanitizeAnthropicBeta(raw string) string {
	parts := strings.Split(raw, ",")
	seen := make(map[string]struct{}, len(parts))
	cleaned := make([]string, 0, len(parts))
	for _, part := range parts {
		token := strings.TrimSpace(part)
		if token == "" {
			continue
		}
		invalid := false
		for _, r := range token {
			if unicode.IsSpace(r) || r < 0x20 || r == 0x7f {
				invalid = true
				break
			}
		}
		if invalid {
			continue
		}
		if _, exists := seen[token]; exists {
			continue
		}
		seen[token] = struct{}{}
		cleaned = append(cleaned, token)
	}
	if len(cleaned) == 0 {
		return ""
	}
	joined := strings.Join(cleaned, ",")
	if len(joined) > 1024 {
		return ""
	}
	return joined
}

func applyForwardUserAgent(ctx context.Context, req *http.Request) {
	if req == nil {
		return
	}
	if h, ok := forwardHeadersFromContext(ctx); ok && h.UserAgent != "" {
		req.Header.Set("User-Agent", h.UserAgent)
	}
}

func applyForwardAnthropicBeta(ctx context.Context, req *http.Request) {
	if req == nil {
		return
	}
	if h, ok := forwardHeadersFromContext(ctx); ok && h.AnthropicBeta != "" {
		req.Header.Set("anthropic-beta", h.AnthropicBeta)
	}
}
