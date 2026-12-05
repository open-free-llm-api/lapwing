package router

import (
	"context"
	"net/http"
	"testing"

	"github.com/open-free-llm-api/lapwing/internal/adapter"
	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/model"
)

type stubRecordModelAdapter struct {
	seen []string
}

func (s *stubRecordModelAdapter) Name() string { return "stub" }

func (s *stubRecordModelAdapter) Execute(ctx context.Context, client *http.Client, prov config.ProviderConfig, targetModel string, req model.CodexRequest) (*model.ModelResult, error) {
	s.seen = append(s.seen, prov.Name+":"+targetModel)
	return &model.ModelResult{Text: "ok", FinishReason: "stop"}, nil
}

func (s *stubRecordModelAdapter) ExecuteStream(ctx context.Context, client *http.Client, prov config.ProviderConfig, targetModel string, req model.CodexRequest, onChunk func(chunk model.StreamChunk) error) (*model.ModelResult, error) {
	s.seen = append(s.seen, prov.Name+":"+targetModel)
	return &model.ModelResult{Text: "ok", FinishReason: "stop"}, nil
}

func TestSplitExplicitProviderModelRouting(t *testing.T) {
	cfg := &config.Config{
		ActiveProviders: []string{"gcp", "openrouter-v2"},
		Providers: []config.ProviderConfig{
			{Name: "gcp", Type: "stub", Models: []string{"gemini-3.8-flash"}},
			{Name: "openrouter-v2", Type: "stub", Models: []string{"gemini-3.8-flash", "google/gemini-2.5-flash"}},
		},
	}
	stub := &stubRecordModelAdapter{}
	r := NewRouter(cfg, &http.Client{}, nil, map[string]adapter.UpstreamAdapter{"stub": stub})

	// 1. Explicit provider prefix pins to openrouter-v2 even though gcp is P1
	res1, err := r.ExecuteWithRouting(context.Background(), "openrouter-v2/gemini-3.8-flash", model.CodexRequest{})
	if err != nil {
		t.Fatalf("explicit provider route failed: %v", err)
	}
	if res1.ProviderUsed != "openrouter-v2" || stub.seen[0] != "openrouter-v2:gemini-3.8-flash" {
		t.Fatalf("expected pinned openrouter-v2:gemini-3.8-flash, got provider=%q seen=%v", res1.ProviderUsed, stub.seen)
	}

	// 2. Explicit provider prefix + model that itself contains a slash
	stub.seen = nil
	res2, err := r.ExecuteWithRouting(context.Background(), "openrouter-v2/google/gemini-2.5-flash", model.CodexRequest{})
	if err != nil {
		t.Fatalf("explicit provider + slash model failed: %v", err)
	}
	if res2.ProviderUsed != "openrouter-v2" || stub.seen[0] != "openrouter-v2:google/gemini-2.5-flash" {
		t.Fatalf("expected pinned openrouter-v2:google/gemini-2.5-flash, got provider=%q seen=%v", res2.ProviderUsed, stub.seen)
	}

	// 3. Unprefixed model containing slash (google is not a provider) stays intact
	stub.seen = nil
	res3, err := r.ExecuteWithRouting(context.Background(), "google/gemini-2.5-flash", model.CodexRequest{})
	if err != nil {
		t.Fatalf("unprefixed slash model failed: %v", err)
	}
	if res3.ProviderUsed != "openrouter-v2" || stub.seen[0] != "openrouter-v2:google/gemini-2.5-flash" {
		t.Fatalf("expected normal route openrouter-v2:google/gemini-2.5-flash, got provider=%q seen=%v", res3.ProviderUsed, stub.seen)
	}
}
