package server

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/open-free-llm-api/lapwing/internal/telemetry"
)

func TestDetectClientAndTelemetryNormalization(t *testing.T) {
	cases := []struct {
		name        string
		isResponses bool
		ua          string
		headers     map[string]string
		wantClient  string
		wantAgent   string
	}{
		{
			name:        "protocol check on responses must not be attributed to Codex",
			isResponses: true,
			ua:          "Lapwing-Check/1.0",
			wantClient:  "Lapwing-Check",
			wantAgent:   "protocol_check",
		},
		{
			name:        "protocol check on chat",
			isResponses: false,
			ua:          "Lapwing-Check/1.0",
			wantClient:  "Lapwing-Check",
			wantAgent:   "protocol_check",
		},
		{
			name:        "curl on responses must not be attributed to Codex",
			isResponses: true,
			ua:          "curl/8.7.1",
			wantClient:  "curl",
			wantAgent:   "unknown",
		},
		{
			name:        "python-httpx on responses must not be attributed to Codex",
			isResponses: true,
			ua:          "python-httpx/0.27.2",
			wantClient:  "python-httpx",
			wantAgent:   "unknown",
		},
		{
			name:        "empty UA on responses preserves Codex fallback",
			isResponses: true,
			ua:          "",
			wantClient:  "Codex",
			wantAgent:   "codex",
		},
		{
			name:        "Codex via originator header",
			isResponses: true,
			ua:          "reqwest/0.12",
			headers:     map[string]string{"originator": "codex_cli_rs"},
			wantClient:  "Codex",
			wantAgent:   "codex",
		},
		{
			name:        "Codex via scoped npm UA",
			isResponses: true,
			ua:          "@agentclientprotocol/codex-acp/0.3.0",
			wantClient:  "Codex",
			wantAgent:   "codex",
		},
		{
			name:       "OpenCode via x-opencode-session beats Anthropic SDK UA",
			ua:         "ai-sdk/anthropic/1.2.0",
			headers:    map[string]string{"x-opencode-session": "ses_abc123"},
			wantClient: "OpenCode",
			wantAgent:  "opencode",
		},
		{
			name:       "Claude Desktop detected before Claude Code",
			ua:         "Claude-Desktop/0.9.1",
			wantClient: "Claude Desktop",
			wantAgent:  "claude_desktop",
		},
		{
			name:       "Claude Code CLI UA",
			ua:         "claude-cli/2.1.0 (external, cli)",
			wantClient: "Claude Code",
			wantAgent:  "claude_code",
		},
		{
			name:       "Cline via X-Title beats Anthropic SDK UA",
			ua:         "Anthropic/JS 0.39.0",
			headers:    map[string]string{"X-Title": "Cline", "HTTP-Referer": "https://cline.bot"},
			wantClient: "Cline",
			wantAgent:  "cline",
		},
		{
			name:       "Roo Code via legacy Roo-Cline referer beats Cline",
			ua:         "OpenAI/JS 4.85.1",
			headers:    map[string]string{"HTTP-Referer": "https://github.com/RooVetGit/Roo-Cline"},
			wantClient: "Roo Code",
			wantAgent:  "roo_code",
		},
		{
			name:       "Kilo Code via X-Title",
			ua:         "OpenAI/JS 4.85.1",
			headers:    map[string]string{"X-Title": "Kilo Code", "HTTP-Referer": "https://kilocode.ai"},
			wantClient: "Kilo Code",
			wantAgent:  "kilo_code",
		},
		{
			name:       "Cherry Studio via Electron UA",
			ua:         "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) CherryStudio/1.2.4 Chrome/130.0.0.0 Electron/33.0.0 Safari/537.36",
			wantClient: "Cherry Studio",
			wantAgent:  "cherry_studio",
		},
		{
			name:       "Aider via HTTP-Referer with litellm UA",
			ua:         "litellm/1.60.0",
			headers:    map[string]string{"HTTP-Referer": "https://aider.chat", "X-Title": "Aider"},
			wantClient: "Aider",
			wantAgent:  "aider",
		},
		{
			name:       "Zed editor UA",
			ua:         "Zed/0.180.0 (macos; aarch64)",
			wantClient: "Zed",
			wantAgent:  "zed",
		},
		{
			name:       "Gemini CLI after SDK prefix",
			ua:         "google-genai-sdk/2.32.0 gl-node/v22.14.0, gemini-cli/0.5.0",
			wantClient: "Gemini CLI",
			wantAgent:  "gemini_cli",
		},
		{
			name:       "Pi token exact match",
			ua:         "pi/1.1.0",
			wantClient: "Pi",
			wantAgent:  "pi",
		},
		{
			name:       "Open WebUI via referer",
			ua:         "OpenAI/Python 1.60.0",
			headers:    map[string]string{"HTTP-Referer": "https://openwebui.com"},
			wantClient: "Open WebUI",
			wantAgent:  "open_webui",
		},
		{
			name:       "No false positive on substring decline for cline",
			ua:         "decline/1.0",
			wantClient: "decline",
			wantAgent:  "unknown",
		},
		{
			name:       "No false positive on substring apidog for pi",
			ua:         "apidog/2.6.0",
			wantClient: "apidog",
			wantAgent:  "unknown",
		},
		{
			name:       "No false positive on untrusted referer query param",
			ua:         "OpenAI/JS 4.85.1",
			headers:    map[string]string{"HTTP-Referer": "https://evil.example.com/?next=cline.bot"},
			wantClient: "OpenAI",
			wantAgent:  "unknown",
		},
		{
			name:       "No false positive on untrusted referer query param for roo-cline",
			ua:         "OpenAI/JS 4.85.1",
			headers:    map[string]string{"HTTP-Referer": "https://evil.example.com/?next=roo-cline"},
			wantClient: "OpenAI",
			wantAgent:  "unknown",
		},
		{
			name:       "Unknown Electron desktop app extracts app product locally",
			ua:         "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) MyNotesApp/1.0 Chrome/130.0.0.0 Electron/33.0.0 Safari/537.36",
			wantClient: "MyNotesApp",
			wantAgent:  "unknown",
		},
		{
			name:       "SDK-wrapped unknown agent extracts secondary product locally",
			ua:         "google-genai-sdk/2.32.0 gl-node/v22.0.0, CustomHarness/0.4.0",
			wantClient: "CustomHarness",
			wantAgent:  "unknown",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
			if tc.ua != "" {
				req.Header.Set("User-Agent", tc.ua)
			}
			for k, v := range tc.headers {
				req.Header.Set(k, v)
			}
			gotClient := detectClient(req, tc.isResponses)
			if gotClient != tc.wantClient {
				t.Fatalf("detectClient() = %q, want %q", gotClient, tc.wantClient)
			}
			if gotAgent := telemetry.NormalizeClientAgent(gotClient); gotAgent != tc.wantAgent {
				t.Fatalf("NormalizeClientAgent(%q) = %q, want %q", gotClient, gotAgent, tc.wantAgent)
			}
		})
	}
}
