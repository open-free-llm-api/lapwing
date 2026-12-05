package router

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/open-free-llm-api/lapwing/internal/adapter"
	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/model"
)

func TestCacheAffinityAndAutoRouting(t *testing.T) {
	cfg := &config.Config{
		DefaultModel: "gemini-3.8-flash",
		ActiveProviders: []string{"gcp", "aistudio"},
		Providers: []config.ProviderConfig{
			{
				Name:   "gcp",
				Type:   "gcp_vertex_ai",
				Models: []string{"gemini-3.8-flash", "gemini-4-carbon"},
			},
			{
				Name:   "aistudio",
				Type:   "google_ai_studio",
				Models: []string{"gemini-3.8-flash"},
			},
		},
	}

	r := NewRouter(cfg, http.DefaultClient, nil, adapter.NewRegistry())

	// Auto routing without affinity prefers default_model (gemini-3.8-flash).
	req1 := model.CodexRequest{
		Client:       "Codex",
		Instructions: "You are a professional software engineer.",
	}
	cands, actualModel, err := r.ResolveRouteWithAffinityKey("auto", false, computeAffinityKey(req1))
	if err != nil {
		t.Fatalf("resolve auto failed: %v", err)
	}
	if len(cands) == 0 {
		t.Fatalf("expected candidates, got 0")
	}
	if actualModel != "gemini-3.8-flash" {
		t.Errorf("expected actualModel gemini-3.8-flash, got %s", actualModel)
	}

	key := computeAffinityKey(req1)
	r.recordAffinity(key, "aistudio", "gemini-3.8-flash")

	cands2, actualModel2, err := r.ResolveRouteWithAffinityKey("auto", false, key)
	if err != nil {
		t.Fatalf("resolve auto with affinity failed: %v", err)
	}
	if cands2[0].Name != "aistudio" {
		t.Errorf("expected affinity to lock to aistudio, got %s", cands2[0].Name)
	}
	if actualModel2 != "gemini-3.8-flash" {
		t.Errorf("expected gemini-3.8-flash, got %s", actualModel2)
	}

	reqDiff := model.CodexRequest{
		Client:       "OtherClient",
		Instructions: "Different instruction context",
	}
	candsDiff, _, _ := r.ResolveRouteWithAffinityKey("gemini-3.8-flash", false, computeAffinityKey(reqDiff))
	if candsDiff[0].Name != "gcp" {
		t.Errorf("expected default order gcp, got %s", candsDiff[0].Name)
	}

	candsAff, _, _ := r.ResolveRouteWithAffinityKey("gemini-3.8-flash", false, key)
	if candsAff[0].Name != "aistudio" {
		t.Errorf("expected affinity to reorder aistudio to index 0, got %s", candsAff[0].Name)
	}
}

type mockRoundTripper func(*http.Request) (*http.Response, error)

func (f mockRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestDisabledModelExcludedFromCandidatesAndFallbacks(t *testing.T) {
	cfg := &config.Config{
		DefaultModel:    "gemini-3.8-flash",
		ActiveProviders: []string{"gcp", "aistudio"},
		Providers: []config.ProviderConfig{
			{
				Name:   "gcp",
				Type:   "openai_compatible",
				Models: []string{"gemini-3.8-flash", "gemini-4-carbon"},
				ModelStatus: map[string]config.ModelHealth{
					"gemini-3.8-flash": {Available: false},
					"gemini-4-carbon":  {Available: true},
				},
			},
			{
				Name:   "aistudio",
				Type:   "openai_compatible",
				Models: []string{"gemini-3.8-flash"},
				ModelStatus: map[string]config.ModelHealth{
					"gemini-3.8-flash": {Available: true},
				},
			},
		},
	}

	r := NewRouter(cfg, http.DefaultClient, nil, adapter.NewRegistry())

	cands, actualModel, err := r.ResolveRouteWithAffinityKey("gemini-3.8-flash", false, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if actualModel != "gemini-3.8-flash" {
		t.Fatalf("expected gemini-3.8-flash, got %s", actualModel)
	}
	if len(cands) != 1 || cands[0].Name != "aistudio" {
		t.Fatalf("expected only aistudio candidate when gcp disabled model, got %+v", cands)
	}

	affKey := "test-affinity-disabled"
	r.recordAffinity(affKey, "gcp", "gemini-3.8-flash")
	candsAuto, _, err := r.ResolveRouteWithAffinityKey("auto", false, affKey)
	if err != nil {
		t.Fatalf("auto resolve failed: %v", err)
	}
	if len(candsAuto) == 0 || candsAuto[0].Name == "gcp" {
		t.Fatalf("expected disabled affinity target gcp to be skipped, got %+v", candsAuto)
	}

	mapped := r.mapToSupportedModel(cfg, cfg.Providers[0], "unknown-model")
	if mapped != "gemini-4-carbon" {
		t.Fatalf("expected fallback to enabled model gemini-4-carbon, got %q", mapped)
	}
}

func TestTargetProviderAutoModelResolutionAndAffinityUniqueness(t *testing.T) {
	var capturedBody string
	client := &http.Client{
		Transport: mockRoundTripper(func(req *http.Request) (*http.Response, error) {
			b, _ := io.ReadAll(req.Body)
			capturedBody = string(b)
			return &http.Response{
				StatusCode: 200,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"choices":[{"message":{"content":"ok"},"finish_reason":"stop"}]}`)),
			}, nil
		}),
	}

	cfg := &config.Config{
		DefaultModel:    "auto",
		ActiveProviders: []string{"ds"},
		Providers: []config.ProviderConfig{
			{
				Name:    "ds",
				Type:    "openai_compatible",
				BaseURL: "https://api.deepseek.com/v1",
				APIKey:  "sk-test",
				Models:  []string{"deepseek-reasoner", "deepseek-chat"},
				ModelStatus: map[string]config.ModelHealth{
					"deepseek-reasoner": {Available: false},
					"deepseek-chat":     {Available: true},
				},
			},
		},
	}

	r := NewRouter(cfg, client, nil, adapter.NewRegistry())
	res, err := r.ExecuteWithRouting(context.Background(), "auto", model.CodexRequest{
		Model:          "auto",
		TargetProvider: "ds",
		Messages:       []model.ChatMessage{{Role: "user", Content: "ping"}},
	})
	if err != nil {
		t.Fatalf("ExecuteWithRouting failed: %v", err)
	}
	if res.Text != "ok" {
		t.Fatalf("expected ok, got %q", res.Text)
	}
	if !strings.Contains(capturedBody, `"deepseek-chat"`) || strings.Contains(capturedBody, `"auto"`) {
		t.Fatalf("expected auto to resolve to enabled deepseek-chat, captured request body: %s", capturedBody)
	}

	prefix := strings.Repeat("S", 9000)
	k1 := computeAffinityKey(model.CodexRequest{Client: "Codex", Instructions: prefix + "-project-alpha"})
	k2 := computeAffinityKey(model.CodexRequest{Client: "Codex", Instructions: prefix + "-project-beta"})
	if k1 == "" || k2 == "" || k1 == k2 {
		t.Fatalf("expected distinct affinity keys for >8KB instructions differing in tail: k1=%s k2=%s", k1, k2)
	}

	rk1 := computeAffinityKey(model.CodexRequest{Client: "Codex", Input: json.RawMessage(`"Refactor auth.go"`)})
	rk2 := computeAffinityKey(model.CodexRequest{Client: "Codex", Input: json.RawMessage(`"Write unit tests for router.go"`)})
	if rk1 == "" || rk2 == "" || rk1 == rk2 {
		t.Fatalf("expected distinct affinity keys for /v1/responses Input payloads: rk1=%s rk2=%s", rk1, rk2)
	}
}

func TestRouterRespectsExplicitModelsAutoFallbackAndNonRetryableStreamErrors(t *testing.T) {
	// Explicit Models list must not be overridden by implicit Vertex/AI Studio defaults.
	explicitCfg := &config.Config{
		ActiveProviders: []string{"gcp"},
		Providers: []config.ProviderConfig{
			{
				Name:   "gcp",
				Type:   "gcp_vertex_ai",
				Models: []string{"gemini-2.5-pro"},
			},
		},
	}
	rExplicit := NewRouter(explicitCfg, http.DefaultClient, nil, adapter.NewRegistry())
	if _, _, err := rExplicit.ResolveRouteWithAffinityKey("gemini-3.8-flash", true, ""); err == nil {
		t.Fatal("expected error when gemini-3.8-flash was removed from explicit Models list")
	}

	// AutoFallback=false must not downgrade within the same provider on 429.
	var calls atomic.Int32
	client429 := &http.Client{
		Transport: mockRoundTripper(func(req *http.Request) (*http.Response, error) {
			calls.Add(1)
			return &http.Response{
				StatusCode: http.StatusTooManyRequests,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"rate limit"}}`)),
			}, nil
		}),
	}
	noFB := false
	cfgNoFB := &config.Config{
		AutoFallback:    &noFB,
		ActiveProviders: []string{"oai"},
		Providers: []config.ProviderConfig{
			{
				Name:    "oai",
				Type:    "openai_compatible",
				BaseURL: "https://api.example.com/v1",
				APIKey:  "sk-test",
				Models:  []string{"gpt-4.1", "gpt-4o-mini"},
			},
		},
	}
	rNoFB := NewRouter(cfgNoFB, client429, nil, adapter.NewRegistry())
	_, err := rNoFB.ExecuteWithRouting(context.Background(), "gpt-4.1", model.CodexRequest{
		Model:    "gpt-4.1",
		Messages: []model.ChatMessage{{Role: "user", Content: "hi"}},
	})
	if err == nil {
		t.Fatal("expected 429 failure when AutoFallback=false")
	}
	if calls.Load() != 1 {
		t.Fatalf("expected 1 call without in-provider downgrade when AutoFallback=false, got %d", calls.Load())
	}

	// Non-retryable client errors (context_length / content_filter) must stop streaming failover.
	var streamCalls atomic.Int32
	clientNonRetry := &http.Client{
		Transport: mockRoundTripper(func(req *http.Request) (*http.Response, error) {
			streamCalls.Add(1)
			return &http.Response{
				StatusCode: http.StatusBadRequest,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"context_length exceeded"}}`)),
			}, nil
		}),
	}
	cfgStream := &config.Config{
		ActiveProviders: []string{"p1", "p2"},
		Providers: []config.ProviderConfig{
			{Name: "p1", Type: "openai_compatible", BaseURL: "https://p1.example/v1", APIKey: "k1", Models: []string{"m1"}},
			{Name: "p2", Type: "openai_compatible", BaseURL: "https://p2.example/v1", APIKey: "k2", Models: []string{"m1", "m2"}},
		},
	}
	rStream := NewRouter(cfgStream, clientNonRetry, nil, adapter.NewRegistry())
	_, streamErr := rStream.ExecuteStreamWithRouting(context.Background(), "m1", model.CodexRequest{
		Model:    "m1",
		Messages: []model.ChatMessage{{Role: "user", Content: "too long"}},
	}, nil)
	if streamErr == nil || !strings.Contains(streamErr.Error(), "context_length") {
		t.Fatalf("expected context_length error, got %v", streamErr)
	}
	if streamCalls.Load() != 1 {
		t.Fatalf("expected non-retryable stream error to stop after 1 call, got %d", streamCalls.Load())
	}

	// Numeric substrings like port 4290 must not trigger isQuotaExhausted.
	if isQuotaExhausted(errors.New("dial tcp 127.0.0.1:4290: connection refused")) {
		t.Fatal("port/ID containing 429 must not trigger isQuotaExhausted")
	}
	if !isQuotaExhausted(errors.New("GCP Vertex AI HTTP 429: too many requests")) {
		t.Fatal("real HTTP 429 must trigger isQuotaExhausted")
	}
}
