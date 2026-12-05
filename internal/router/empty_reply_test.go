package router

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/open-free-llm-api/lapwing/internal/adapter"
	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/model"
)

type stubEmptyThenOKAdapter struct {
	calls []string
}

func (s *stubEmptyThenOKAdapter) Name() string { return "stub" }

func (s *stubEmptyThenOKAdapter) Execute(ctx context.Context, client *http.Client, prov config.ProviderConfig, targetModel string, req model.CodexRequest) (*model.ModelResult, error) {
	s.calls = append(s.calls, prov.Name)
	if prov.Name == "p1" {
		return &model.ModelResult{Text: "   ", FinishReason: "stop"}, nil
	}
	return &model.ModelResult{Text: "ok from p2", FinishReason: "stop"}, nil
}

func (s *stubEmptyThenOKAdapter) ExecuteStream(ctx context.Context, client *http.Client, prov config.ProviderConfig, targetModel string, req model.CodexRequest, onChunk func(chunk model.StreamChunk) error) (*model.ModelResult, error) {
	s.calls = append(s.calls, prov.Name)
	if prov.Name == "p1" {
		return &model.ModelResult{FinishReason: "stop"}, nil
	}
	if onChunk != nil {
		if err := onChunk(model.StreamChunk{Text: "ok stream"}); err != nil {
			return nil, err
		}
	}
	return &model.ModelResult{Text: "ok stream", FinishReason: "stop"}, nil
}

func TestEmptyReplyFailoverWithoutCooldown(t *testing.T) {
	cfg := &config.Config{
		ActiveProviders: []string{"p1", "p2"},
		Providers: []config.ProviderConfig{
			{Name: "p1", Type: "stub", Models: []string{"gemini-2.5-flash"}},
			{Name: "p2", Type: "stub", Models: []string{"gemini-2.5-flash"}},
		},
	}
	stub := &stubEmptyThenOKAdapter{}
	r := NewRouter(cfg, &http.Client{}, nil, map[string]adapter.UpstreamAdapter{
		"stub": stub,
	})

	res, err := r.ExecuteWithRouting(context.Background(), "gemini-2.5-flash", model.CodexRequest{Model: "gemini-2.5-flash"})
	if err != nil {
		t.Fatalf("ExecuteWithRouting failed: %v", err)
	}
	if res.ProviderUsed != "p2" || res.Text != "ok from p2" {
		t.Fatalf("expected failover to p2, got provider=%q text=%q", res.ProviderUsed, res.Text)
	}
	if cd := r.pool.cooldownRemaining("p1", "gemini-2.5-flash", time.Now()); cd != 0 {
		t.Fatalf("empty reply must not put p1 into cooldown, got %v", cd)
	}

	stub.calls = nil
	resStream, err := r.ExecuteStreamWithRouting(context.Background(), "gemini-2.5-flash", model.CodexRequest{Model: "gemini-2.5-flash"}, nil)
	if err != nil {
		t.Fatalf("ExecuteStreamWithRouting failed: %v", err)
	}
	if resStream.ProviderUsed != "p2" || resStream.Text != "ok stream" {
		t.Fatalf("expected stream failover to p2, got provider=%q text=%q", resStream.ProviderUsed, resStream.Text)
	}
	if cd := r.pool.cooldownRemaining("p1", "gemini-2.5-flash", time.Now()); cd != 0 {
		t.Fatalf("empty stream reply must not put p1 into cooldown, got %v", cd)
	}
}
