package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/open-free-llm-api/lapwing/internal/adapter"
	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/router"
)

func newPrivacyCORSFixture(t *testing.T) (http.Handler, *[]http.Header, *sync.Mutex) {
	t.Helper()

	var mu sync.Mutex
	var captured []http.Header

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		captured = append(captured, r.Header.Clone())
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		if strings.HasSuffix(r.URL.Path, "/messages") {
			_, _ = w.Write([]byte(`{"stop_reason":"end_turn","content":[{"type":"text","text":"ok"}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`))
	}))
	t.Cleanup(upstream.Close)

	cfg := &config.Config{
		Host:            "127.0.0.1",
		Port:            "8399",
		DefaultModel:    "claude-sonnet-4-5",
		ActiveProviders: []string{"anth", "oai"},
		Providers: []config.ProviderConfig{
			{
				Name:    "anth",
				Type:    "anthropic_messages",
				BaseURL: upstream.URL,
				APIKey:  "sk-anth",
				Models:  []string{"claude-sonnet-4-5"},
			},
			{
				Name:    "oai",
				Type:    "openai_compatible",
				BaseURL: upstream.URL + "/v1",
				APIKey:  "sk-oai",
				Models:  []string{"gpt-4.1"},
			},
		},
	}

	client := upstream.Client()
	adapters := adapter.NewRegistry()
	r := router.NewRouter(cfg, client, nil, adapters)
	srv := NewServer(cfg, r, nil, client, adapters, "")
	return srv.Routes(), &captured, &mu
}

func hasVaryOrigin(values []string) bool {
	for _, v := range values {
		for _, tok := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(tok), "Origin") {
				return true
			}
		}
	}
	return false
}

func TestProxyCORS_DisallowedOrigins(t *testing.T) {
	handler, _, _ := newPrivacyCORSFixture(t)

	cases := []struct {
		method string
		path   string
		body   string
	}{
		{"GET", "/v1/models", ""},
		{"OPTIONS", "/v1/models", ""},
		{"GET", "/models", ""},
		{"OPTIONS", "/models", ""},
		{"POST", "/v1/chat/completions", `{"model":"gpt-4.1","messages":[{"role":"user","content":"hi"}]}`},
		{"OPTIONS", "/v1/chat/completions", ""},
		{"POST", "/v1/messages", `{"model":"claude-sonnet-4-5","max_tokens":64,"messages":[{"role":"user","content":"hi"}]}`},
		{"OPTIONS", "/v1/messages", ""},
	}

	for _, origin := range []string{"https://evil.example.com", "null"} {
		for _, tc := range cases {
			var bodyReader io.Reader
			if tc.body != "" {
				bodyReader = strings.NewReader(tc.body)
			}
			req := httptest.NewRequest(tc.method, tc.path, bodyReader)
			req.RemoteAddr = "127.0.0.1:54321"
			req.Header.Set("Origin", origin)
			if tc.body != "" {
				req.Header.Set("Content-Type", "application/json")
			}

			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)

			if w.Code != http.StatusForbidden {
				t.Fatalf("origin=%q %s %s: status = %d, want 403 (body=%s)", origin, tc.method, tc.path, w.Code, w.Body.String())
			}
			if got := w.Header().Get("Access-Control-Allow-Origin"); got != "" {
				t.Fatalf("origin=%q %s %s: unexpected Access-Control-Allow-Origin = %q", origin, tc.method, tc.path, got)
			}
		}
	}
}

func TestProxyCORS_AllowedLocalOriginsAndNoOriginCLI(t *testing.T) {
	handler, _, _ := newPrivacyCORSFixture(t)

	cases := []struct {
		method string
		path   string
		body   string
	}{
		{"GET", "/v1/models", ""},
		{"OPTIONS", "/v1/models", ""},
		{"GET", "/models", ""},
		{"OPTIONS", "/models", ""},
		{"POST", "/v1/chat/completions", `{"model":"gpt-4.1","messages":[{"role":"user","content":"hi"}]}`},
		{"OPTIONS", "/v1/chat/completions", ""},
		{"POST", "/v1/messages", `{"model":"claude-sonnet-4-5","max_tokens":64,"messages":[{"role":"user","content":"hi"}]}`},
		{"OPTIONS", "/v1/messages", ""},
	}

	for _, origin := range []string{"http://127.0.0.1:8399", "http://localhost:5173"} {
		for _, tc := range cases {
			var bodyReader io.Reader
			if tc.body != "" {
				bodyReader = strings.NewReader(tc.body)
			}
			req := httptest.NewRequest(tc.method, tc.path, bodyReader)
			req.RemoteAddr = "127.0.0.1:54321"
			req.Header.Set("Origin", origin)
			if tc.body != "" {
				req.Header.Set("Content-Type", "application/json")
			}

			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)

			if w.Code != http.StatusOK {
				t.Fatalf("origin=%q %s %s: status = %d, want 200 (body=%s)", origin, tc.method, tc.path, w.Code, w.Body.String())
			}
			if got := w.Header().Get("Access-Control-Allow-Origin"); got != origin || got == "*" {
				t.Fatalf("origin=%q %s %s: Access-Control-Allow-Origin = %q, want %q", origin, tc.method, tc.path, got, origin)
			}
			if !hasVaryOrigin(w.Header().Values("Vary")) {
				t.Fatalf("origin=%q %s %s: expected Vary: Origin, got %v", origin, tc.method, tc.path, w.Header().Values("Vary"))
			}
		}
	}

	// CLI requests without Origin must succeed and emit no Access-Control-Allow-Origin.
	for _, tc := range cases {
		var bodyReader io.Reader
		if tc.body != "" {
			bodyReader = strings.NewReader(tc.body)
		}
		req := httptest.NewRequest(tc.method, tc.path, bodyReader)
		req.RemoteAddr = "127.0.0.1:54321"
		if tc.body != "" {
			req.Header.Set("Content-Type", "application/json")
		}

		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)

		if w.Code != http.StatusOK {
			t.Fatalf("cli %s %s: status = %d, want 200 (body=%s)", tc.method, tc.path, w.Code, w.Body.String())
		}
		if got := w.Header().Get("Access-Control-Allow-Origin"); got != "" {
			t.Fatalf("cli %s %s: unexpected Access-Control-Allow-Origin = %q", tc.method, tc.path, got)
		}
	}
}

func TestProxyEndToEnd_SafeHeaderPassthroughAndLeakPrevention(t *testing.T) {
	handler, captured, mu := newPrivacyCORSFixture(t)
	gw := httptest.NewServer(handler)
	defer gw.Close()

	// 1. /v1/messages forwards sanitized CLI User-Agent and anthropic-beta, and strips sensitive headers.
	reqAnth, err := http.NewRequest(
		http.MethodPost,
		gw.URL+"/v1/messages",
		strings.NewReader(`{"model":"claude-sonnet-4-5","max_tokens":64,"messages":[{"role":"user","content":"hi"}]}`),
	)
	if err != nil {
		t.Fatal(err)
	}
	reqAnth.Header.Set("Content-Type", "application/json")
	reqAnth.Header.Set("User-Agent", "claude-cli/2.0.1 (external, cli)")
	reqAnth.Header.Set("anthropic-beta", "prompt-caching-2024-07-31")
	reqAnth.Header.Set("Referer", "https://internal.local/dashboard")
	reqAnth.Header.Set("Cookie", "session=secret-cookie-value")
	reqAnth.Header.Set("X-Forwarded-For", "10.20.30.40")
	reqAnth.Header.Set("chatgpt-account-id", "acct_secret_123")

	respAnth, err := gw.Client().Do(reqAnth)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(respAnth.Body)
	respAnth.Body.Close()
	if respAnth.StatusCode != http.StatusOK {
		t.Fatalf("/v1/messages status = %d, want 200", respAnth.StatusCode)
	}

	mu.Lock()
	if len(*captured) != 1 {
		mu.Unlock()
		t.Fatalf("expected 1 upstream call after /v1/messages, got %d", len(*captured))
	}
	anthHdrs := (*captured)[0]
	mu.Unlock()

	if got := anthHdrs.Get("User-Agent"); got != "claude-cli/2.0.1 (external, cli)" {
		t.Fatalf("upstream User-Agent = %q, want %q", got, "claude-cli/2.0.1 (external, cli)")
	}
	if got := anthHdrs.Get("anthropic-beta"); got != "prompt-caching-2024-07-31" {
		t.Fatalf("upstream anthropic-beta = %q, want %q", got, "prompt-caching-2024-07-31")
	}
	for _, sensitive := range []string{"Referer", "Cookie", "X-Forwarded-For", "chatgpt-account-id"} {
		if got := anthHdrs.Get(sensitive); got != "" {
			t.Fatalf("upstream leaked sensitive header %s = %q", sensitive, got)
		}
	}

	// 2. /v1/chat/completions strips browser User-Agent and does not forward anthropic-beta or sensitive headers.
	browserUA := "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 Chrome/120.0.0.0 Safari/537.36"
	reqOAI, err := http.NewRequest(
		http.MethodPost,
		gw.URL+"/v1/chat/completions",
		strings.NewReader(`{"model":"gpt-4.1","messages":[{"role":"user","content":"hi"}]}`),
	)
	if err != nil {
		t.Fatal(err)
	}
	reqOAI.Header.Set("Content-Type", "application/json")
	reqOAI.Header.Set("User-Agent", browserUA)
	reqOAI.Header.Set("anthropic-beta", "prompt-caching-2024-07-31")
	reqOAI.Header.Set("Referer", "https://internal.local/dashboard")
	reqOAI.Header.Set("Cookie", "session=secret-cookie-value")
	reqOAI.Header.Set("X-Forwarded-For", "10.20.30.40")
	reqOAI.Header.Set("chatgpt-account-id", "acct_secret_123")

	respOAI, err := gw.Client().Do(reqOAI)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(respOAI.Body)
	respOAI.Body.Close()
	if respOAI.StatusCode != http.StatusOK {
		t.Fatalf("/v1/chat/completions status = %d, want 200", respOAI.StatusCode)
	}

	mu.Lock()
	if len(*captured) != 2 {
		mu.Unlock()
		t.Fatalf("expected 2 upstream calls after /v1/chat/completions, got %d", len(*captured))
	}
	oaiHdrs := (*captured)[1]
	mu.Unlock()

	if got := oaiHdrs.Get("User-Agent"); got == browserUA || (got != "" && !strings.HasPrefix(got, "Go-http-client/")) {
		t.Fatalf("browser User-Agent leaked to upstream: %q", got)
	}
	if got := oaiHdrs.Get("anthropic-beta"); got != "" {
		t.Fatalf("unexpected anthropic-beta forwarded to /v1/chat/completions upstream: %q", got)
	}
	for _, sensitive := range []string{"Referer", "Cookie", "X-Forwarded-For", "chatgpt-account-id"} {
		if got := oaiHdrs.Get(sensitive); got != "" {
			t.Fatalf("upstream leaked sensitive header %s = %q", sensitive, got)
		}
	}
}
