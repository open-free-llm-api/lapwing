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
				ModelStatus: map[string]config.ModelHealth{
					"gemini-3.8-flash": {Available: true},
					"gemini-4-carbon":  {Available: true},
				},
			},
			{
				Name:   "aistudio",
				Type:   "google_ai_studio",
				Models: []string{"gemini-3.8-flash"},
				ModelStatus: map[string]config.ModelHealth{
					"gemini-3.8-flash": {Available: true},
				},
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

func TestRouterSkipsKeylessCuratedProviders(t *testing.T) {
	cfg := &config.Config{
		DefaultModel:    "shared-model",
		ActiveProviders: []string{"freellm-nvidia-nim", "freellm-openrouter", "local-ollama"},
		Providers: []config.ProviderConfig{
			{
				Name:    "freellm-nvidia-nim",
				Source:  config.SourceFreeLLMCurated,
				Type:    "openai_chat",
				BaseURL: "https://integrate.api.nvidia.com/v1",
				APIKey:  "",
				Models:  []string{"shared-model", "nim-only"},
			},
			{
				Name:    "freellm-openrouter",
				Source:  config.SourceFreeLLMCurated,
				Type:    "openai_chat",
				BaseURL: "https://openrouter.ai/api/v1",
				APIKey:  "sk-or-configured",
				Models:  []string{"shared-model"},
				ModelStatus: map[string]config.ModelHealth{
					"shared-model": {Available: true},
				},
			},
			{
				Name:    "local-ollama",
				Source:  config.SourceManual,
				Type:    "openai_chat",
				BaseURL: "http://127.0.0.1:11434/v1",
				APIKey:  "",
				Models:  []string{"local-llama"},
			},
		},
		Routes: []config.RouteConfig{
			{
				ID:       "coding",
				Strategy: config.RouteStrategyPriority,
				Targets: []config.RouteTarget{
					{Provider: "freellm-nvidia-nim", Model: "shared-model"},
					{Provider: "freellm-openrouter", Model: "shared-model"},
				},
			},
		},
	}

	r := NewRouter(cfg, nil, nil, adapter.NewRegistry())

	// Direct model resolution must skip keyless curated provider and pick keyed provider.
	cands, err := r.ResolveRoute("shared-model", true)
	if err != nil {
		t.Fatalf("ResolveRoute(shared-model) failed: %v", err)
	}
	if len(cands) != 1 || cands[0].Name != "freellm-openrouter" {
		t.Fatalf("expected only freellm-openrouter, got %+v", cands)
	}

	// Auto routing must skip keyless curated provider.
	autoCands, autoModel, err := r.ResolveRouteWithAffinityKey("auto", false, "sess-keyless")
	if err != nil {
		t.Fatalf("ResolveRoute(auto) failed: %v", err)
	}
	if len(autoCands) == 0 || autoCands[0].Name == "freellm-nvidia-nim" {
		t.Fatalf("auto routing picked keyless curated provider: cands=%+v model=%q", autoCands, autoModel)
	}

	// Named route must skip keyless curated target and fall through to keyed target.
	routeCands, _, err := r.resolveExecutionCandidates(cfg, "coding", false, "sess-keyless")
	if err != nil {
		t.Fatalf("resolveExecutionCandidates(coding) failed: %v", err)
	}
	if len(routeCands) != 1 || routeCands[0].Provider.Name != "freellm-openrouter" {
		t.Fatalf("expected named route to skip keyless curated target, got %+v", routeCands)
	}

	// Local manual provider without an API key (e.g. Ollama) must remain routable.
	localCands, err := r.ResolveRoute("local-llama", true)
	if err != nil || len(localCands) != 1 || localCands[0].Name != "local-ollama" {
		t.Fatalf("expected manual keyless local provider to remain routable, got cands=%+v err=%v", localCands, err)
	}

	// Once the curated provider gets an API key, it becomes eligible first.
	cfg.Providers[0].APIKey = "nvapi-live-key"
	r.UpdateConfig(cfg)
	candsAfter, err := r.ResolveRoute("shared-model", true)
	if err != nil {
		t.Fatalf("ResolveRoute after keying failed: %v", err)
	}
	if len(candsAfter) != 2 || candsAfter[0].Name != "freellm-nvidia-nim" {
		t.Fatalf("expected keyed freellm-nvidia-nim first, got %+v", candsAfter)
	}
}

func TestUnknownModelFallbackUsesAutoPoolWithoutHardcodedGemini(t *testing.T) {
	cfg := &config.Config{
		DefaultModel:    "auto",
		AutoFallback:    config.BoolPtr(true),
		ActiveProviders: []string{"nim", "openrouter"},
		Providers: []config.ProviderConfig{
			{
				Name:    "nim",
				Type:    "openai_chat",
				BaseURL: "https://integrate.api.nvidia.com/v1",
				APIKey:  "nvapi-test",
				Models:  []string{"meta/llama-3.3-70b-instruct"},
				ModelStatus: map[string]config.ModelHealth{
					"meta/llama-3.3-70b-instruct": {Available: true},
				},
			},
			{
				Name:    "openrouter",
				Type:    "openai_chat",
				BaseURL: "https://openrouter.ai/api/v1",
				APIKey:  "sk-or-test",
				Models:  []string{"deepseek/deepseek-chat:free"},
				ModelStatus: map[string]config.ModelHealth{
					"deepseek/deepseek-chat:free": {Available: true},
				},
			},
		},
	}

	if got := cfg.EffectiveFallbackModel(); got != "" {
		t.Fatalf("expected EffectiveFallbackModel() to be empty under auto mode, got %q", got)
	}

	r := NewRouter(cfg, nil, nil, adapter.NewRegistry())
	// Put nim's model in 429 cooldown so the auto pool must prefer healthy openrouter.
	r.pool.markFailure("nim", "meta/llama-3.3-70b-instruct", errors.New("HTTP 429 Too Many Requests"))

	cands, chosenModel, err := r.ResolveRouteWithAffinityKey("claude-sonnet-5-5", false, "sess-unknown")
	if err != nil {
		t.Fatalf("unknown model fallback failed: %v", err)
	}
	if len(cands) == 0 || cands[0].Name != "openrouter" || chosenModel != "deepseek/deepseek-chat:free" {
		t.Fatalf("expected unknown model to fall back via auto pool to healthy openrouter/deepseek, got cands=%+v model=%q", cands, chosenModel)
	}

	// Legacy explicit fallback_model continues to work for backward compatibility.
	cfg.FallbackModel = "meta/llama-3.3-70b-instruct"
	r.UpdateConfig(cfg)
	if got := cfg.EffectiveFallbackModel(); got != "meta/llama-3.3-70b-instruct" {
		t.Fatalf("expected legacy FallbackModel honored, got %q", got)
	}
	fbCands, fbModel, err := r.ResolveRouteWithAffinityKey("claude-sonnet-5-5", false, "sess-legacy")
	if err != nil {
		t.Fatalf("legacy fallback_model resolution failed: %v", err)
	}
	if len(fbCands) == 0 || fbCands[0].Name != "nim" || fbModel != "meta/llama-3.3-70b-instruct" {
		t.Fatalf("expected legacy fallback_model to select nim/llama, got cands=%+v model=%q", fbCands, fbModel)
	}
}

func TestAutoPoolStrictlyExcludesUntestedModels(t *testing.T) {
	// 1. All models untested -> auto routing must refuse and PreviewAutoPool/CountVerifiedAutoPool must be empty.
	cfgUntested := &config.Config{
		DefaultModel:    "auto",
		AutoFallback:    config.BoolPtr(true),
		ActiveProviders: []string{"p1", "p2"},
		Providers: []config.ProviderConfig{
			{Name: "p1", Type: "openai_chat", APIKey: "sk-1", Models: []string{"untested-a"}},
			{Name: "p2", Type: "openai_chat", APIKey: "sk-2", Models: []string{"untested-b"}},
		},
	}
	if provs, mdls := CountVerifiedAutoPool(cfgUntested); provs != 0 || mdls != 0 {
		t.Fatalf("expected 0 verified pool providers/models, got (%d, %d)", provs, mdls)
	}
	r := NewRouter(cfgUntested, nil, nil, adapter.NewRegistry())
	if preview := r.PreviewAutoPool(); len(preview) != 0 {
		t.Fatalf("expected empty auto pool preview when all models are untested, got %+v", preview)
	}
	if _, _, err := r.ResolveRouteWithAffinityKey("auto", false, "sess-untested"); err == nil || !strings.Contains(strings.ToLower(err.Error()), "verified") {
		t.Fatalf("expected auto routing to reject untested models with verified error, got err=%v", err)
	}

	// 2. Only verified models enter auto pool; untested and failed models are excluded even via sticky affinity.
	cfgMixed := &config.Config{
		DefaultModel:    "auto",
		AutoFallback:    config.BoolPtr(true),
		ActiveProviders: []string{"p1", "p2"},
		Providers: []config.ProviderConfig{
			{
				Name:   "p1",
				Type:   "openai_chat",
				APIKey: "sk-1",
				Models: []string{"untested-a"},
			},
			{
				Name:   "p2",
				Type:   "openai_chat",
				APIKey: "sk-2",
				Models: []string{"untested-b", "failed-b", "verified-b"},
				ModelStatus: map[string]config.ModelHealth{
					"failed-b":   {Available: false, Error: "HTTP 404"},
					"verified-b": {Available: true, LatencyMs: 120},
				},
			},
		},
	}
	if provs, mdls := CountVerifiedAutoPool(cfgMixed); provs != 1 || mdls != 1 {
		t.Fatalf("expected (1, 1) verified pool counts, got (%d, %d)", provs, mdls)
	}
	r.UpdateConfig(cfgMixed)
	r.recordAffinity("sess-mixed", "p1", "untested-a")
	cands, chosen, err := r.ResolveRouteWithAffinityKey("auto", false, "sess-mixed")
	if err != nil {
		t.Fatalf("auto routing with verified model failed: %v", err)
	}
	if len(cands) != 1 || cands[0].Name != "p2" || chosen != "verified-b" {
		t.Fatalf("expected auto to pick only p2/verified-b and ignore untested affinity, got cands=%+v model=%q", cands, chosen)
	}

	// 3. Auto failover on 429 must never fall back to untested models on same or other providers.
	if alt := r.getInProviderFallbackModel(cfgMixed.Providers[1], "verified-b", true); alt != "" {
		t.Fatalf("expected verified-only in-provider fallback to skip untested/failed models, got %q", alt)
	}
	if rem := r.getFallbackCandidates(cfgMixed, map[string]bool{"p2": true}, true); len(rem) != 0 {
		t.Fatalf("expected verified-only cross-provider fallback to exclude untested p1, got %+v", rem)
	}

	// 4. Shared model across p1 (untested) and p2 (verified) must NOT leak untested p1 into auto candidates,
	// and non-chat image/computer-use models must stay excluded even if marked Available=true.
	cfgShared := &config.Config{
		DefaultModel:    "auto",
		AutoFallback:    config.BoolPtr(true),
		ActiveProviders: []string{"p1", "p2"},
		Providers: []config.ProviderConfig{
			{
				Name:   "p1",
				Type:   "openai_chat",
				APIKey: "sk-1",
				Models: []string{"shared-chat", "Qwen/Qwen-Image", "gemini-2.5-computer-use-preview"},
				ModelStatus: map[string]config.ModelHealth{
					"Qwen/Qwen-Image":                 {Available: true},
					"gemini-2.5-computer-use-preview": {Available: true},
				},
			},
			{
				Name:   "p2",
				Type:   "openai_chat",
				APIKey: "sk-2",
				Models: []string{"shared-chat"},
				ModelStatus: map[string]config.ModelHealth{
					"shared-chat": {Available: true, LatencyMs: 80},
				},
			},
		},
	}
	if provs, mdls := CountVerifiedAutoPool(cfgShared); provs != 1 || mdls != 1 {
		t.Fatalf("expected only p2/shared-chat in verified auto pool (excluding image/computer-use/untested), got (%d, %d)", provs, mdls)
	}
	r.UpdateConfig(cfgShared)
	sharedCands, sharedModel, err := r.ResolveRouteWithAffinityKey("auto", false, "sess-shared")
	if err != nil {
		t.Fatalf("auto routing for shared model failed: %v", err)
	}
	if sharedModel != "shared-chat" || len(sharedCands) != 1 || sharedCands[0].Name != "p2" {
		t.Fatalf("expected auto candidates=[p2] only (must not leak untested p1), got cands=%+v model=%q", sharedCands, sharedModel)
	}
}
