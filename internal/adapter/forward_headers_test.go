package adapter

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/model"
)

func TestSanitizeForwardUserAgent(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "claude cli", in: "claude-cli/2.0.1 (external, cli)", want: "claude-cli/2.0.1 (external, cli)"},
		{name: "trimmed cli", in: "  codex_cli_rs/0.1.0  ", want: "codex_cli_rs/0.1.0"},
		{name: "max length 512", in: strings.Repeat("a", 512), want: strings.Repeat("a", 512)},
		{name: "empty", in: "", want: ""},
		{name: "whitespace only", in: "   \t  ", want: ""},
		{name: "too long 513", in: strings.Repeat("a", 513), want: ""},
		{name: "control newline", in: "cli/1.0\nEvil: 1", want: ""},
		{name: "control cr", in: "cli/1.0\rEvil: 1", want: ""},
		{name: "control tab", in: "cli/1.0\t1", want: ""},
		{name: "control nul", in: "cli/1.0\x00", want: ""},
		{name: "control del", in: "cli/1.0\x7f", want: ""},
		{name: "browser mozilla", in: "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7)", want: ""},
		{name: "browser mozilla uppercase", in: "MOZILLA/5.0", want: ""},
		{name: "browser applewebkit", in: "App/1.0 AppleWebKit/537.36", want: ""},
		{name: "browser chrome", in: "App/1.0 Chrome/120.0.0.0", want: ""},
		{name: "browser safari", in: "App/1.0 Safari/605.1.15", want: ""},
		{name: "browser firefox", in: "App/1.0 Firefox/121.0", want: ""},
		{name: "browser edg", in: "App/1.0 Edg/120.0.0.0", want: ""},
		{name: "browser webkit", in: "App/1.0 WebKit/537.36", want: ""},
		{name: "browser trident", in: "App/1.0 Trident/7.0", want: ""},
		{name: "go http client", in: "Go-http-client/1.1", want: ""},
		{name: "self proxy", in: "github.com/open-free-llm-api/lapwing/1.0", want: ""},
		{name: "wails webview", in: "Wails/2.9.0", want: ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := sanitizeForwardUserAgent(tc.in); got != tc.want {
				t.Fatalf("sanitizeForwardUserAgent(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestSanitizeAnthropicBeta(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "multi value join and dedup",
			in:   " prompt-caching-2024-07-31 , interleaved-thinking-2025-05-14 , prompt-caching-2024-07-31 , ",
			want: "prompt-caching-2024-07-31,interleaved-thinking-2025-05-14",
		},
		{
			name: "skip invalid whitespace and control tokens",
			in:   "good-beta-1, bad beta, bad\tbeta, bad\nbeta, bad\x7fbeta, good-beta-2",
			want: "good-beta-1,good-beta-2",
		},
		{
			name: "all invalid",
			in:   " , bad token , bad\x01token ",
			want: "",
		},
		{
			name: "exact 1024 accepted",
			in:   strings.Repeat("b", 1024),
			want: strings.Repeat("b", 1024),
		},
		{
			name: "exceeds 1024 rejected",
			in:   strings.Repeat("b", 1025),
			want: "",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := sanitizeAnthropicBeta(tc.in); got != tc.want {
				t.Fatalf("sanitizeAnthropicBeta(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestWithForwardHeaders_UnchangedWhenEmpty(t *testing.T) {
	type ctxKey struct{}
	base := context.WithValue(context.Background(), ctxKey{}, "marker")
	got := WithForwardHeaders(base, ForwardHeaders{
		UserAgent:     "Mozilla/5.0 Chrome/120.0.0.0",
		AnthropicBeta: "bad token, , bad\nvalue",
	})
	if got != base {
		t.Fatalf("expected context to be returned unchanged when sanitized headers are empty")
	}
}

func TestAdaptersForwardHeaders(t *testing.T) {
	type capturedReq struct {
		ua   string
		beta string
	}

	var mu sync.Mutex
	var captured []capturedReq

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		captured = append(captured, capturedReq{
			ua:   r.Header.Get("User-Agent"),
			beta: r.Header.Get("anthropic-beta"),
		})
		mu.Unlock()

		path := r.URL.Path
		bodyBytes, _ := io.ReadAll(r.Body)
		isStream := strings.Contains(string(bodyBytes), `"stream":true`) || strings.Contains(path, "streamGenerateContent")

		w.WriteHeader(http.StatusOK)
		switch {
		case strings.HasSuffix(path, "/chat/completions"):
			if isStream {
				_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"))
			} else {
				_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`))
			}
		case strings.HasSuffix(path, "/responses"):
			if isStream {
				_, _ = w.Write([]byte("event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"ok\"}]}]}}\n\n"))
			} else {
				_, _ = w.Write([]byte(`{"id":"resp_1","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}]}`))
			}
		case strings.HasSuffix(path, "/messages"):
			if isStream {
				_, _ = w.Write([]byte("event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":1}}}\n\nevent: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":1}}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"))
			} else {
				_, _ = w.Write([]byte(`{"stop_reason":"end_turn","content":[{"type":"text","text":"ok"}]}`))
			}
		default:
			if isStream {
				_, _ = w.Write([]byte("data: {\"candidates\":[{\"finishReason\":\"STOP\",\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"ok\"}]}}]}\n\n"))
			} else {
				_, _ = w.Write([]byte(`{"candidates":[{"finishReason":"STOP","content":{"role":"model","parts":[{"text":"ok"}]}}]}`))
			}
		}
	}))
	defer srv.Close()

	client := srv.Client()
	req := model.CodexRequest{
		Messages: []model.ChatMessage{{Role: "user", Content: "hi"}},
	}

	adapters := []struct {
		name        string
		adp         UpstreamAdapter
		prov        config.ProviderConfig
		targetModel string
		expectBeta  bool
	}{
		{
			name:        "OpenAICompatibleAdapter",
			adp:         &OpenAICompatibleAdapter{},
			prov:        config.ProviderConfig{Name: "oai", Type: "openai_compatible", BaseURL: srv.URL + "/v1", APIKey: "sk-test"},
			targetModel: "gpt-4.1",
			expectBeta:  false,
		},
		{
			name:        "OpenAIResponsesAdapter",
			adp:         &OpenAIResponsesAdapter{},
			prov:        config.ProviderConfig{Name: "resp", Type: "openai_responses", BaseURL: srv.URL + "/v1", APIKey: "sk-test"},
			targetModel: "gpt-5",
			expectBeta:  false,
		},
		{
			name:        "AnthropicMessagesAdapter",
			adp:         &AnthropicMessagesAdapter{},
			prov:        config.ProviderConfig{Name: "anth", Type: "anthropic_messages", BaseURL: srv.URL, APIKey: "sk-anth"},
			targetModel: "claude-sonnet-4-5",
			expectBeta:  true,
		},
		{
			name:        "GoogleAIStudioAdapter",
			adp:         &GoogleAIStudioAdapter{},
			prov:        config.ProviderConfig{Name: "studio", Type: "google_ai_studio", BaseURL: srv.URL, APIKey: "AIzaTest"},
			targetModel: "gemini-2.5-flash",
			expectBeta:  false,
		},
		{
			name:        "GCPVertexAIAdapter",
			adp:         &GCPVertexAIAdapter{},
			prov:        config.ProviderConfig{Name: "gcp", Type: "gcp_vertex_ai", BaseURL: srv.URL, APIKey: "AIzaVertexTest", Location: "global"},
			targetModel: "gemini-2.5-flash",
			expectBeta:  false,
		},
	}

	cliUA := "claude-cli/2.0.1 (external, cli)"
	betaHdr := "prompt-caching-2024-07-31, interleaved-thinking-2025-05-14"
	wantBeta := "prompt-caching-2024-07-31,interleaved-thinking-2025-05-14"
	browserUA := "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 Chrome/120.0.0.0 Safari/537.36"

	for _, tc := range adapters {
		t.Run(tc.name, func(t *testing.T) {
			cliCtx := WithForwardHeaders(context.Background(), ForwardHeaders{
				UserAgent:     cliUA,
				AnthropicBeta: betaHdr,
			})

			mu.Lock()
			captured = nil
			mu.Unlock()

			if _, err := tc.adp.Execute(cliCtx, client, tc.prov, tc.targetModel, req); err != nil {
				t.Fatalf("Execute(cli) error: %v", err)
			}
			if _, err := tc.adp.ExecuteStream(cliCtx, client, tc.prov, tc.targetModel, req, nil); err != nil {
				t.Fatalf("ExecuteStream(cli) error: %v", err)
			}

			mu.Lock()
			cliCalls := append([]capturedReq(nil), captured...)
			captured = nil
			mu.Unlock()

			if len(cliCalls) != 2 {
				t.Fatalf("expected 2 CLI upstream calls (Execute + ExecuteStream), got %d", len(cliCalls))
			}
			for i, call := range cliCalls {
				if call.ua != cliUA {
					t.Fatalf("call %d User-Agent = %q, want %q", i, call.ua, cliUA)
				}
				if tc.expectBeta {
					if call.beta != wantBeta {
						t.Fatalf("call %d anthropic-beta = %q, want %q", i, call.beta, wantBeta)
					}
				} else if call.beta != "" {
					t.Fatalf("call %d unexpectedly forwarded anthropic-beta = %q", i, call.beta)
				}
			}

			browserCtx := WithForwardHeaders(context.Background(), ForwardHeaders{
				UserAgent:     browserUA,
				AnthropicBeta: betaHdr,
			})
			if _, err := tc.adp.Execute(browserCtx, client, tc.prov, tc.targetModel, req); err != nil {
				t.Fatalf("Execute(browser) error: %v", err)
			}
			if _, err := tc.adp.ExecuteStream(browserCtx, client, tc.prov, tc.targetModel, req, nil); err != nil {
				t.Fatalf("ExecuteStream(browser) error: %v", err)
			}

			mu.Lock()
			browserCalls := append([]capturedReq(nil), captured...)
			mu.Unlock()

			if len(browserCalls) != 2 {
				t.Fatalf("expected 2 browser upstream calls, got %d", len(browserCalls))
			}
			for i, call := range browserCalls {
				if call.ua == browserUA || (call.ua != "" && !strings.HasPrefix(call.ua, "Go-http-client/")) {
					t.Fatalf("call %d leaked stripped browser User-Agent: %q", i, call.ua)
				}
			}
		})
	}
}

func TestSanitizeOpenCodeSession(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "valid session", in: "  ses_abc123-XYZ.1:2  ", want: "ses_abc123-XYZ.1:2"},
		{name: "empty", in: "   ", want: ""},
		{name: "too long", in: strings.Repeat("a", 129), want: ""},
		{name: "space rejected", in: "ses bad", want: ""},
		{name: "newline rejected", in: "ses_ok\r\nX-Evil: 1", want: ""},
		{name: "slash rejected", in: "ses/123", want: ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := sanitizeOpenCodeSession(tc.in); got != tc.want {
				t.Fatalf("sanitizeOpenCodeSession(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestNeedsOpenCodeSessionHeader(t *testing.T) {
	tests := []struct {
		raw  string
		want bool
	}{
		{"https://opencode.ai/zen/go/v1/chat/completions", true},
		{"https://opencode.ai/zen/go/v1/models", true},
		{"https://opencode.ai/inference/go/openai/v1/chat/completions", true},
		{"https://opencode.ai/inference/go/anthropic/v1/messages", true},
		{"https://api.opencode.ai/zen/go/v1/chat/completions", true},
		{"https://opencode.ai/zen/v1/chat/completions", false},
		{"https://opencode.ai/zen/golden/v1/chat/completions", false},
		{"https://opencode.ai/inference/openai/v1/chat/completions", false},
		{"https://evil-opencode.ai/zen/go/v1/chat/completions", false},
		{"https://api.openai.com/v1/chat/completions", false},
	}
	for _, tc := range tests {
		u, err := url.Parse(tc.raw)
		if err != nil {
			t.Fatalf("url.Parse(%q) error: %v", tc.raw, err)
		}
		if got := NeedsOpenCodeSessionHeader(u); got != tc.want {
			t.Fatalf("NeedsOpenCodeSessionHeader(%q) = %v, want %v", tc.raw, got, tc.want)
		}
	}
}

func TestApplyOpenCodeGoHeaders(t *testing.T) {
	// 1. Non-Go endpoint (OpenCode Zen) receives no x-opencode-session even if client sent one.
	zenReq, _ := http.NewRequest("POST", "https://opencode.ai/zen/v1/chat/completions", nil)
	ctxWithSess := WithForwardHeaders(context.Background(), ForwardHeaders{OpenCodeSession: "ses_client_42"})
	ApplyOpenCodeGoHeaders(ctxWithSess, zenReq)
	if got := zenReq.Header.Get("x-opencode-session"); got != "" {
		t.Fatalf("OpenCode Zen should not receive x-opencode-session, got %q", got)
	}

	// 2. OpenCode Go preserves sanitized client x-opencode-session header.
	goReq1, _ := http.NewRequest("POST", "https://opencode.ai/zen/go/v1/chat/completions", nil)
	ApplyOpenCodeGoHeaders(ctxWithSess, goReq1)
	if got := goReq1.Header.Get("x-opencode-session"); got != "ses_client_42" {
		t.Fatalf("OpenCode Go forwarded session = %q, want %q", got, "ses_client_42")
	}

	// 3. OpenCode Go auto-generates ses_lapwing_* when client omits the header.
	goReq2, _ := http.NewRequest("POST", "https://opencode.ai/zen/go/v1/chat/completions", nil)
	ApplyOpenCodeGoHeaders(context.Background(), goReq2)
	gotGen := goReq2.Header.Get("x-opencode-session")
	if !strings.HasPrefix(gotGen, "ses_lapwing_") || len(gotGen) <= len("ses_lapwing_") {
		t.Fatalf("OpenCode Go auto-generated session = %q, want prefix ses_lapwing_<hex>", gotGen)
	}
}
