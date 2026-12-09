package server

import (
	"net/http"
	"net/url"
	"strings"
)

// httpLibraryProducts lists lowercase User-Agent product names belonging to
// generic HTTP libraries, runtimes, and vendor SDKs rather than end-user AI
// clients. When a request starts with one of these tokens, detectClient scans
// any subsequent product tokens (outside parenthetical comments) before falling
// back to the library name.
var httpLibraryProducts = map[string]struct{}{
	"curl": {}, "wget": {}, "httpie": {}, "postmanruntime": {}, "insomnia": {},
	"bun": {}, "node": {}, "deno": {}, "node-fetch": {}, "undici": {}, "axios": {}, "got": {}, "ky": {},
	"python": {}, "python-httpx": {}, "httpx": {}, "python-requests": {}, "requests": {},
	"python-urllib": {}, "urllib3": {}, "aiohttp": {},
	"go-http-client": {}, "go-resty": {}, "resty": {}, "okhttp": {}, "java": {}, "java-http-client": {},
	"apache-httpclient": {}, "reactor-netty": {}, "ruby": {}, "faraday": {}, "rest-client": {},
	"guzzlehttp": {}, "dart": {}, "reqwest": {}, "libcurl": {},
	"openai": {}, "asyncopenai": {}, "anthropic": {}, "asyncanthropic": {}, "ai-sdk": {},
	"google-genai-sdk": {}, "gl-node": {}, "gl-python": {}, "gl-go": {}, "litellm": {},
}

// browserEngineProducts lists lowercase User-Agent tokens emitted by browser or
// Electron engines so Electron desktop apps (e.g. CherryStudio/1.x) can be
// distinguished from generic browser engines.
var browserEngineProducts = map[string]struct{}{
	"mozilla": {}, "applewebkit": {}, "khtml": {}, "gecko": {}, "like": {},
	"chrome": {}, "chromium": {}, "headlesschrome": {}, "safari": {}, "version": {}, "mobile": {},
	"firefox": {}, "electron": {}, "edg": {}, "edge": {}, "edga": {}, "edgios": {},
	"opr": {}, "opera": {}, "crios": {}, "fxios": {}, "yabrowser": {}, "samsungbrowser": {},
	"ucbrowser": {}, "qqbrowser": {}, "mqqbrowser": {}, "vivaldi": {}, "brave": {},
	"trident": {}, "presto": {}, "duckduckgo": {}, "qtwebengine": {}, "wv": {},
}

func detectClient(r *http.Request, isResponses bool) string {
	if r == nil {
		if isResponses {
			return "Codex"
		}
		return "OpenAI Client"
	}

	rawUA := strings.TrimSpace(r.UserAgent())
	ua := strings.ToLower(rawUA)
	title := strings.ToLower(strings.TrimSpace(r.Header.Get("X-Title")))
	referer := strings.ToLower(strings.TrimSpace(r.Header.Get("HTTP-Referer")))
	rawProducts, lowerProducts := extractUAProducts(rawUA)

	// 1. Built-in Lapwing protocol check probe — match first so /v1/responses
	// probes are never misattributed to Codex.
	if strings.HasPrefix(ua, "lapwing-check") {
		return "Lapwing-Check"
	}

	// 2. Built-in managed agents (headers + high-confidence UA patterns).
	// Check OpenCode before generic "anthropic" so OpenCode requests carrying
	// x-opencode-session or an Anthropic SDK UA stay attributed to OpenCode.
	if strings.TrimSpace(r.Header.Get("x-opencode-session")) != "" ||
		strings.Contains(ua, "opencode") || titleHas(title, "opencode") {
		return "OpenCode"
	}
	if strings.TrimSpace(r.Header.Get("X-Codex-Version")) != "" ||
		strings.Contains(strings.ToLower(r.Header.Get("originator")), "codex") ||
		strings.Contains(ua, "codex") {
		return "Codex"
	}
	if strings.Contains(ua, "claude-desktop") || strings.Contains(ua, "claude desktop") ||
		titleHas(title, "claude desktop") {
		return "Claude Desktop"
	}
	if strings.Contains(ua, "claude") {
		return "Claude Code"
	}
	if strings.Contains(ua, "openclaw") || titleHas(title, "openclaw") {
		return "OpenClaw"
	}
	if strings.Contains(ua, "hermes") || titleHas(title, "hermes") {
		return "Hermes Agent"
	}
	if strings.Contains(ua, "pi-coding-agent") || hasProductToken(lowerProducts, "pi") {
		return "Pi"
	}
	if strings.Contains(ua, "antigravity") || hasProductToken(lowerProducts, "agy") {
		return "Antigravity CLI"
	}
	if strings.Contains(ua, "cursor") || titleHas(title, "cursor") {
		return "Cursor"
	}

	// 3. Common third-party AI coding agents & desktop clients (via UA tokens,
	// X-Title, or HTTP-Referer). Checked before generic "anthropic" SDK and
	// /v1/responses fallback so third-party tools using vendor SDKs keep their
	// own identity.
	// Check Roo Code before Cline because Roo Code's legacy referer contains "roo-cline".
	if containsAny(ua, "roo-code", "roo code", "roocode", "roo-cline") ||
		containsAny(title, "roo code", "roo-code", "roocode", "roo cline") ||
		refererHasHost(referer, "roocode.com") ||
		refererHasHostPath(referer, "github.com", "roo-cline") {
		return "Roo Code"
	}
	if containsAny(ua, "kilo-code", "kilo code", "kilocode") ||
		containsAny(title, "kilo code", "kilo-code", "kilocode") ||
		refererHasHost(referer, "kilocode.ai") {
		return "Kilo Code"
	}
	if hasProductToken(lowerProducts, "cline") || titleHas(title, "cline") ||
		refererHasHost(referer, "cline.bot") {
		return "Cline"
	}
	if containsAny(ua, "cherrystudio", "cherry-studio", "cherry studio") ||
		containsAny(title, "cherry studio", "cherrystudio", "cherry-studio") ||
		refererHasHost(referer, "cherry-ai.com") {
		return "Cherry Studio"
	}
	if hasProductToken(lowerProducts, "zed") || titleHas(title, "zed") ||
		refererHasHost(referer, "zed.dev") {
		return "Zed"
	}
	if hasProductToken(lowerProducts, "aider") || titleHas(title, "aider") ||
		refererHasHost(referer, "aider.chat") {
		return "Aider"
	}
	if hasProductToken(lowerProducts, "continue") || titleHas(title, "continue") ||
		refererHasHost(referer, "continue.dev") {
		return "Continue"
	}
	if containsAny(ua, "windsurf", "codeium") ||
		containsAny(title, "windsurf", "codeium") ||
		refererHasHost(referer, "codeium.com", "windsurf.com") {
		return "Windsurf"
	}
	if hasProductToken(lowerProducts, "trae") || titleHas(title, "trae") ||
		refererHasHost(referer, "trae.ai") {
		return "Trae"
	}
	if containsAny(ua, "geminicli", "gemini-cli", "gemini cli") ||
		containsAny(title, "gemini cli", "gemini-cli", "geminicli") {
		return "Gemini CLI"
	}
	if containsAny(ua, "qwencode", "qwen-code", "qwen code") ||
		containsAny(title, "qwen code", "qwen-code", "qwencode") {
		return "Qwen Code"
	}
	if containsAny(ua, "kimicli", "kimi-cli", "kimi-code", "kimi code") ||
		containsAny(title, "kimi code", "kimi-code", "kimi cli", "kimi-cli") {
		return "Kimi Code"
	}
	if hasProductToken(lowerProducts, "goose") || titleHas(title, "goose") {
		return "Goose"
	}
	if hasProductToken(lowerProducts, "crush") || titleHas(title, "crush") {
		return "Crush"
	}
	if containsAny(ua, "open-webui", "open webui", "openwebui") ||
		containsAny(title, "open webui", "open-webui", "openwebui") ||
		refererHasHost(referer, "openwebui.com") {
		return "Open WebUI"
	}
	if containsAny(ua, "lobechat", "lobe-chat", "lobe chat") ||
		containsAny(title, "lobechat", "lobe-chat", "lobe chat") ||
		refererHasHost(referer, "lobehub.com") {
		return "LobeChat"
	}
	if strings.Contains(ua, "chatbox") || strings.Contains(title, "chatbox") ||
		refererHasHost(referer, "chatboxai.app") {
		return "Chatbox"
	}

	// 4. Generic Anthropic SDK fallback (after third-party clients).
	if strings.Contains(ua, "anthropic") {
		return "Claude Code"
	}

	// 5. Responses API empty-UA fallback. Non-empty unrecognized UAs (e.g. curl,
	// python-httpx, Go-http-client) fall through instead of inflating Codex.
	if isResponses && rawUA == "" {
		return "Codex"
	}

	// 6. Local-log fallback: inspect non-browser / post-SDK product tokens so
	// Electron apps and SDK-wrapped clients surface a meaningful name locally.
	if len(rawProducts) > 0 {
		firstLower := lowerProducts[0]
		if firstLower == "mozilla" && strings.HasPrefix(ua, "mozilla/") {
			for i := 1; i < len(rawProducts); i++ {
				if _, isEngine := browserEngineProducts[lowerProducts[i]]; isEngine {
					continue
				}
				if looksLikeProductName(rawProducts[i]) {
					return rawProducts[i]
				}
			}
		} else if _, isLib := httpLibraryProducts[firstLower]; isLib {
			for i := 1; i < len(rawProducts); i++ {
				if _, isSubLib := httpLibraryProducts[lowerProducts[i]]; isSubLib {
					continue
				}
				if _, isEngine := browserEngineProducts[lowerProducts[i]]; isEngine {
					continue
				}
				if looksLikeProductName(rawProducts[i]) {
					return rawProducts[i]
				}
			}
		}
		parts := strings.Split(rawUA, "/")
		name := strings.TrimSpace(parts[0])
		if len(name) > 0 && len(name) <= 20 {
			return name
		}
	}

	return "OpenAI Client"
}

// extractUAProducts extracts product names (portion before '/') outside of
// parenthetical User-Agent comments, returning both original-case and lowercase
// slices.
func extractUAProducts(ua string) (raw []string, lower []string) {
	if ua == "" {
		return nil, nil
	}
	var b strings.Builder
	b.Grow(len(ua))
	depth := 0
	for _, r := range ua {
		switch {
		case r == '(':
			depth++
			b.WriteByte(' ')
		case r == ')' && depth > 0:
			depth--
			b.WriteByte(' ')
		case depth == 0:
			b.WriteRune(r)
		}
	}
	tokens := strings.FieldsFunc(b.String(), func(r rune) bool {
		return r == ' ' || r == '\t' || r == ',' || r == ';'
	})
	raw = make([]string, 0, len(tokens))
	lower = make([]string, 0, len(tokens))
	for _, tok := range tokens {
		name, _, _ := strings.Cut(tok, "/")
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		raw = append(raw, name)
		lower = append(lower, strings.ToLower(name))
	}
	return raw, lower
}

func hasProductToken(lowerProducts []string, target string) bool {
	for _, p := range lowerProducts {
		if p == target || strings.HasPrefix(p, target+"-") || strings.HasPrefix(p, target+"_") {
			return true
		}
	}
	return false
}

func titleHas(title, target string) bool {
	if title == "" {
		return false
	}
	return title == target ||
		strings.HasPrefix(title, target+" ") ||
		strings.HasPrefix(title, target+"-") ||
		strings.HasPrefix(title, target+"/")
}

func containsAny(s string, subs ...string) bool {
	if s == "" {
		return false
	}
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

func looksLikeProductName(s string) bool {
	if len(s) == 0 || len(s) > 20 {
		return false
	}
	first := s[0]
	if !((first >= 'a' && first <= 'z') || (first >= 'A' && first <= 'Z')) {
		return false
	}
	if (first == 'v' || first == 'V') && len(s) >= 2 && s[1] >= '0' && s[1] <= '9' {
		return false
	}
	return true
}

func refererHasHostPath(referer, host, pathSub string) bool {
	if referer == "" || !refererHasHost(referer, host) {
		return false
	}
	u, err := url.Parse(referer)
	if err != nil {
		return false
	}
	return strings.Contains(strings.ToLower(u.Path), pathSub)
}

func refererHasHost(referer string, hosts ...string) bool {
	if referer == "" {
		return false
	}
	u, err := url.Parse(referer)
	if err != nil {
		return false
	}
	h := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if h == "" {
		return false
	}
	for _, want := range hosts {
		if h == want || strings.HasSuffix(h, "."+want) {
			return true
		}
	}
	return false
}
