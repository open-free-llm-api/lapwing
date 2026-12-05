package router

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/open-free-llm-api/lapwing/internal/adapter"
	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/model"
)

type routeTestAdapter struct {
	fn func(prov config.ProviderConfig, modelName string) (*model.ModelResult, error)
}

func (a *routeTestAdapter) Execute(_ context.Context, _ *http.Client, prov config.ProviderConfig, modelName string, _ model.CodexRequest) (*model.ModelResult, error) {
	return a.fn(prov, modelName)
}

func (a *routeTestAdapter) ExecuteStream(_ context.Context, _ *http.Client, prov config.ProviderConfig, modelName string, _ model.CodexRequest, _ func(model.StreamChunk) error) (*model.ModelResult, error) {
	return a.fn(prov, modelName)
}

func TestCustomRoutePriorityFailoverAndPerTargetDisable(t *testing.T) {
	var calls []string
	adp := &routeTestAdapter{
		fn: func(prov config.ProviderConfig, modelName string) (*model.ModelResult, error) {
			calls = append(calls, prov.Name+"/"+modelName)
			if prov.Name == "p1" {
				return nil, fmt.Errorf("HTTP 429 Too Many Requests")
			}
			return &model.ModelResult{Text: "ok from " + prov.Name + "/" + modelName}, nil
		},
	}

	cfg := &config.Config{
		DefaultModel:    "fallback-x",
		ActiveProviders: []string{"p1", "p2", "p3"},
		AutoFallback:    config.BoolPtr(true),
		Providers: []config.ProviderConfig{
			{Name: "p1", Type: "mock", Models: []string{"m1", "m1-alt"}},
			{Name: "p2", Type: "mock", Models: []string{"m2"}},
			{Name: "p3", Type: "mock", Models: []string{"m3"}},
		},
		Routes: []config.RouteConfig{
			{
				ID:       "coding",
				Strategy: config.RouteStrategyPriority,
				Enabled:  config.BoolPtr(true),
				Targets: []config.RouteTarget{
					{Provider: "p1", Model: "m1", Enabled: config.BoolPtr(true)},
					{Provider: "p2", Model: "m2", Enabled: config.BoolPtr(false)}, // paused target should be skipped
					{Provider: "p3", Model: "m3", Enabled: config.BoolPtr(true)},
				},
			},
		},
	}

	r := NewRouter(cfg, &http.Client{}, nil, map[string]adapter.UpstreamAdapter{"mock": adp})
	res, err := r.ExecuteWithRouting(context.Background(), "coding", model.CodexRequest{Model: "coding"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Text != "ok from p3/m3" {
		t.Fatalf("expected p3/m3, got %q", res.Text)
	}
	// p1/m1 fails -> skips p1/m1-alt (strict chain) & skips paused p2/m2 -> lands on p3/m3.
	if strings.Join(calls, ",") != "p1/m1,p3/m3" {
		t.Fatalf("unexpected call sequence: %v", calls)
	}
}

func TestCustomRouteRoundRobinDistribution(t *testing.T) {
	var hits []string
	adp := &routeTestAdapter{
		fn: func(prov config.ProviderConfig, modelName string) (*model.ModelResult, error) {
			hits = append(hits, prov.Name+"/"+modelName)
			return &model.ModelResult{Text: "ok"}, nil
		},
	}

	cfg := &config.Config{
		ActiveProviders: []string{"p1", "p2"},
		Providers: []config.ProviderConfig{
			{Name: "p1", Type: "mock", Models: []string{"m1"}},
			{Name: "p2", Type: "mock", Models: []string{"m2"}},
		},
		Routes: []config.RouteConfig{
			{
				ID:       "fast",
				Strategy: config.RouteStrategyRoundRobin,
				Enabled:  config.BoolPtr(true),
				Targets: []config.RouteTarget{
					{Provider: "p1", Model: "m1", Enabled: config.BoolPtr(true)},
					{Provider: "p2", Model: "m2", Enabled: config.BoolPtr(true)},
				},
			},
		},
	}

	r := NewRouter(cfg, &http.Client{}, nil, map[string]adapter.UpstreamAdapter{"mock": adp})
	for i := 0; i < 4; i++ {
		if _, err := r.ExecuteWithRouting(context.Background(), "fast", model.CodexRequest{Model: "fast"}); err != nil {
			t.Fatalf("call %d failed: %v", i, err)
		}
	}
	expected := "p1/m1,p2/m2,p1/m1,p2/m2"
	if strings.Join(hits, ",") != expected {
		t.Fatalf("expected round-robin %s, got %s", expected, strings.Join(hits, ","))
	}
}

func TestCustomRouteStrictRefusalWhenAllTargetsDisabled(t *testing.T) {
	called := false
	adp := &routeTestAdapter{
		fn: func(prov config.ProviderConfig, modelName string) (*model.ModelResult, error) {
			called = true
			return &model.ModelResult{Text: "should not run"}, nil
		},
	}

	cfg := &config.Config{
		DefaultModel:    "fallback-model",
		ActiveProviders: []string{"p1"},
		AutoFallback:    config.BoolPtr(true),
		Providers: []config.ProviderConfig{
			{Name: "p1", Type: "mock", Models: []string{"fallback-model", "m1"}},
		},
		Routes: []config.RouteConfig{
			{
				ID:       "strict-route",
				Strategy: config.RouteStrategyPriority,
				Enabled:  config.BoolPtr(true),
				Targets: []config.RouteTarget{
					{Provider: "p1", Model: "m1", Enabled: config.BoolPtr(false)},
				},
			},
		},
	}

	r := NewRouter(cfg, &http.Client{}, nil, map[string]adapter.UpstreamAdapter{"mock": adp})
	_, err := r.ExecuteWithRouting(context.Background(), "strict-route", model.CodexRequest{Model: "strict-route"})
	if err == nil {
		t.Fatal("expected error when all route targets are disabled")
	}
	if called {
		t.Fatal("expected strict refusal without silently falling back to global models")
	}
}

func TestCustomRouteOverridesRealModelAndSupportsSlashID(t *testing.T) {
	var called string
	adp := &routeTestAdapter{
		fn: func(prov config.ProviderConfig, modelName string) (*model.ModelResult, error) {
			called = prov.Name + "/" + modelName
			return &model.ModelResult{Text: "ok"}, nil
		},
	}

	cfg := &config.Config{
		ActiveProviders: []string{"anthropic", "openrouter"},
		Providers: []config.ProviderConfig{
			{Name: "anthropic", Type: "mock", Models: []string{"claude-sonnet-4-6"}},
			{Name: "openrouter", Type: "mock", Models: []string{"qwen/qwen3-coder:free"}},
		},
		Routes: []config.RouteConfig{
			{
				ID:       "claude-sonnet-4-6",
				Strategy: config.RouteStrategyPriority,
				Enabled:  config.BoolPtr(true),
				Targets: []config.RouteTarget{
					{Provider: "", Model: "qwen/qwen3-coder:free", Enabled: config.BoolPtr(true)},
				},
			},
			{
				ID:       "team/coding",
				Strategy: config.RouteStrategyPriority,
				Enabled:  config.BoolPtr(true),
				Targets: []config.RouteTarget{
					{Provider: "openrouter", Model: "qwen/qwen3-coder:free", Enabled: config.BoolPtr(true)},
				},
			},
		},
	}

	r := NewRouter(cfg, &http.Client{}, nil, map[string]adapter.UpstreamAdapter{"mock": adp})

	if _, err := r.ExecuteWithRouting(context.Background(), "claude-sonnet-4-6", model.CodexRequest{Model: "claude-sonnet-4-6"}); err != nil {
		t.Fatalf("override route failed: %v", err)
	}
	if called != "openrouter/qwen/qwen3-coder:free" {
		t.Fatalf("expected override to openrouter/qwen/qwen3-coder:free, got %q", called)
	}

	called = ""
	if _, err := r.ExecuteWithRouting(context.Background(), "team/coding", model.CodexRequest{Model: "team/coding"}); err != nil {
		t.Fatalf("slash route failed: %v", err)
	}
	if called != "openrouter/qwen/qwen3-coder:free" {
		t.Fatalf("expected slash route to openrouter/qwen/qwen3-coder:free, got %q", called)
	}
}

func TestAutoRouteManualChainMode(t *testing.T) {
	var called string
	adp := &routeTestAdapter{
		fn: func(prov config.ProviderConfig, modelName string) (*model.ModelResult, error) {
			called = prov.Name + "/" + modelName
			return &model.ModelResult{Text: "ok"}, nil
		},
	}

	cfg := &config.Config{
		DefaultModel:    "m1",
		ActiveProviders: []string{"p1", "p2"},
		Providers: []config.ProviderConfig{
			{Name: "p1", Type: "mock", Models: []string{"m1"}},
			{Name: "p2", Type: "mock", Models: []string{"m2"}},
		},
		Routes: []config.RouteConfig{
			{
				ID:       "auto",
				Strategy: config.RouteStrategyPriority,
				Enabled:  config.BoolPtr(true),
				Targets: []config.RouteTarget{
					{Provider: "p2", Model: "m2", Enabled: config.BoolPtr(true)},
				},
			},
		},
	}

	r := NewRouter(cfg, &http.Client{}, nil, map[string]adapter.UpstreamAdapter{"mock": adp})
	if _, err := r.ExecuteWithRouting(context.Background(), "auto", model.CodexRequest{Model: "auto"}); err != nil {
		t.Fatalf("auto manual route failed: %v", err)
	}
	if called != "p2/m2" {
		t.Fatalf("expected auto manual chain to pick p2/m2, got %q", called)
	}
}
