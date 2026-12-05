package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/open-free-llm-api/lapwing/internal/adapter"
	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/router"
)

func TestNormalizeProxyPath(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"/v1/v1/chat/completions", "/v1/chat/completions"},
		{"/v1/v1/v1/messages", "/v1/messages"},
		{"/v1/v1/models", "/v1/models"},
		{"/v1/v1/models/gpt-4o", "/v1/models/gpt-4o"},
		{"/v1/v1/responses/", "/v1/responses"},
		{"/v1/v1/messages/count_tokens/", "/v1/messages/count_tokens"},
		{"/v1/chat/completions/", "/v1/chat/completions"},
		{"/chat/completions/", "/chat/completions"},
		{"/v1/v1beta/models", "/v1/v1beta/models"},
		{"/v1/v1x/models", "/v1/v1x/models"},
		{"/v1beta/models", "/v1beta/models"},
		{"/api/models", "/api/models"},
	}
	for _, tc := range cases {
		if got := normalizeProxyPath(tc.in); got != tc.want {
			t.Errorf("normalizeProxyPath(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestDoubledV1AndTrailingSlashRouting(t *testing.T) {
	cfg := &config.Config{
		Host:            "127.0.0.1",
		Port:            "8399",
		ActiveProviders: []string{"mock"},
		Providers: []config.ProviderConfig{
			{Name: "mock", Type: "openai_chat", Models: []string{"gpt-4o"}},
		},
	}
	adps := adapter.NewRegistry()
	r := router.NewRouter(cfg, http.DefaultClient, nil, adps)
	srv := NewServer(cfg, r, nil, http.DefaultClient, adps, "")
	handler := srv.Routes()

	for _, path := range []string{"/v1/v1/models", "/v1/v1/v1/models", "/models"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Host = "127.0.0.1:8399"
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("GET %s returned %d: %s", path, w.Code, w.Body.String())
		}
		if !strings.Contains(w.Body.String(), `"gpt-4o"`) {
			t.Fatalf("GET %s did not return model list: %s", path, w.Body.String())
		}
	}

	// Verify /v1/v1/messages/ matches Anthropic handler (invalid JSON -> 400, not 404).
	req := httptest.NewRequest(http.MethodPost, "/v1/v1/messages/", strings.NewReader("{bad"))
	req.Host = "127.0.0.1:8399"
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("POST /v1/v1/messages/ returned %d (expected 400 from handler, not 404): %s", w.Code, w.Body.String())
	}

	// Verify /v1/v1beta/models is NOT collapsed to /v1beta/models.
	reqBeta := httptest.NewRequest(http.MethodGet, "/v1/v1beta/models", nil)
	reqBeta.Host = "127.0.0.1:8399"
	wBeta := httptest.NewRecorder()
	handler.ServeHTTP(wBeta, reqBeta)
	if wBeta.Code != http.StatusNotFound {
		t.Fatalf("GET /v1/v1beta/models returned %d, want 404", wBeta.Code)
	}
}
