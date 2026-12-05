package router

import (
	"context"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/open-free-llm-api/lapwing/internal/adapter"
	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/metrics"
	"github.com/open-free-llm-api/lapwing/internal/model"
)

func TestFallbackAttemptTracePersistedToSQLite(t *testing.T) {
	mgr, err := metrics.InitMetrics(filepath.Join(t.TempDir(), "attempts.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	client := &http.Client{
		Transport: mockRoundTripper(func(req *http.Request) (*http.Response, error) {
			switch {
			case strings.Contains(req.URL.Host, "p1.example"):
				return &http.Response{
					StatusCode: http.StatusTooManyRequests,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"rate limit hit with key sk-secret-123"}}`)),
				}, nil
			case strings.Contains(req.URL.Host, "p2.example"):
				return &http.Response{
					StatusCode: http.StatusBadGateway,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"bad gateway"}}`)),
				}, nil
			default:
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(`{"choices":[{"message":{"role":"assistant","content":"recovered"},"finish_reason":"stop"}]}`)),
				}, nil
			}
		}),
	}

	cfg := &config.Config{
		ActiveProviders: []string{"p1", "p2", "p3"},
		Providers: []config.ProviderConfig{
			{Name: "p1", Type: "openai_compatible", BaseURL: "https://p1.example/v1", APIKey: "sk-secret-123", Models: []string{"llama-3.3-70b"}},
			{Name: "p2", Type: "openai_compatible", BaseURL: "https://p2.example/v1", APIKey: "k2", Models: []string{"llama-3.3-70b"}},
			{Name: "p3", Type: "openai_compatible", BaseURL: "https://p3.example/v1", APIKey: "k3", Models: []string{"llama-3.3-70b"}},
		},
	}

	r := NewRouter(cfg, client, mgr, adapter.NewRegistry())
	res, err := r.ExecuteWithRouting(context.Background(), "llama-3.3-70b", model.CodexRequest{
		Client:   "Codex",
		Model:    "llama-3.3-70b",
		Messages: []model.ChatMessage{{Role: "user", Content: "hi"}},
	})
	if err != nil || res.ProviderUsed != "p3" {
		t.Fatalf("expected failover to p3, got res=%+v err=%v", res, err)
	}

	// Flush batched SQLite metrics by closing and reopening.
	mgr.Close()
	mgr2, err := metrics.InitMetrics(filepath.Join(filepath.Dir(mgr.DBPath()), "attempts.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer mgr2.Close()

	logs := mgr2.QueryLogs(1, 10, "", "p3", "", "", "all", "")
	if len(logs.Items) != 1 {
		t.Fatalf("expected 1 p3 log row, got %d", len(logs.Items))
	}
	attempts := logs.Items[0].Attempts
	if len(attempts) != 3 {
		t.Fatalf("expected 3 attempts recorded on terminal row, got %+v", attempts)
	}
	if attempts[0].Provider != "p1" || attempts[0].Outcome != "rate_limited" || attempts[0].StatusCode != 429 {
		t.Fatalf("unexpected attempt[0]: %+v", attempts[0])
	}
	if strings.Contains(attempts[0].ErrorSummary, "sk-secret-123") {
		t.Fatalf("secret leaked into attempt error summary: %s", attempts[0].ErrorSummary)
	}
	if attempts[1].Provider != "p2" || attempts[1].Outcome != "error" || attempts[1].StatusCode != 502 {
		t.Fatalf("unexpected attempt[1]: %+v", attempts[1])
	}
	if attempts[2].Provider != "p3" || attempts[2].Outcome != "ok" || attempts[2].StatusCode != 200 {
		t.Fatalf("unexpected attempt[2]: %+v", attempts[2])
	}
}

func TestRouterToolCallRescueAndDeadTurnFailover(t *testing.T) {
	tools := []model.OpenAITool{
		{Type: "function", Function: model.OpenAIFunction{Name: "read_file"}},
	}

	// Non-streaming: p1 emits broken tool dialect (dead turn), p2 emits valid Qwen XML tool call -> rescued.
	client := &http.Client{
		Transport: mockRoundTripper(func(req *http.Request) (*http.Response, error) {
			if strings.Contains(req.URL.Host, "p1.example") {
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(`{"choices":[{"message":{"role":"assistant","content":"<tool_call>{broken"},"finish_reason":"stop"}]}`)),
				}, nil
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"choices":[{"message":{"role":"assistant","content":"<tool_call>{\"name\":\"read_file\",\"arguments\":{\"path\":\"main.go\"}}</tool_call>"},"finish_reason":"stop"}]}`)),
			}, nil
		}),
	}

	cfg := &config.Config{
		ActiveProviders: []string{"p1", "p2"},
		Providers: []config.ProviderConfig{
			{Name: "p1", Type: "openai_compatible", BaseURL: "https://p1.example/v1", APIKey: "k1", Models: []string{"m1"}},
			{Name: "p2", Type: "openai_compatible", BaseURL: "https://p2.example/v1", APIKey: "k2", Models: []string{"m1"}},
		},
	}

	r := NewRouter(cfg, client, nil, adapter.NewRegistry())
	res, err := r.ExecuteWithRouting(context.Background(), "m1", model.CodexRequest{
		Model:    "m1",
		Tools:    tools,
		Messages: []model.ChatMessage{{Role: "user", Content: "inspect main.go"}},
	})
	if err != nil {
		t.Fatalf("ExecuteWithRouting failed: %v", err)
	}
	if res.ProviderUsed != "p2" || len(res.ToolCalls) != 1 || res.ToolCalls[0].Function.Name != "read_file" {
		t.Fatalf("expected failover to p2 with rescued read_file tool call, got %+v", res)
	}

	// Streaming: p1 emits fragmented <function=read_file>...</function> -> rescued into structured ToolCalls chunk.
	sseBody := strings.Join([]string{
		`data: {"choices":[{"delta":{"content":"<function=read_file>"}}]}`,
		`data: {"choices":[{"delta":{"content":"{\"path\":\"go.mod\"}"}}]}`,
		`data: {"choices":[{"delta":{"content":"</function>"}}]}`,
		`data: [DONE]`,
		"",
	}, "\n\n")
	streamClient := &http.Client{
		Transport: mockRoundTripper(func(req *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader(sseBody)),
			}, nil
		}),
	}
	rStream := NewRouter(cfg, streamClient, nil, adapter.NewRegistry())
	var gotCalls []model.OpenAIToolCall
	resStream, err := rStream.ExecuteStreamWithRouting(context.Background(), "m1", model.CodexRequest{
		Model:    "m1",
		Tools:    tools,
		Stream:   true,
		Messages: []model.ChatMessage{{Role: "user", Content: "read go.mod"}},
	}, func(chunk model.StreamChunk) error {
		gotCalls = append(gotCalls, chunk.ToolCalls...)
		return nil
	})
	if err != nil {
		t.Fatalf("ExecuteStreamWithRouting failed: %v", err)
	}
	if len(gotCalls) != 1 || gotCalls[0].Function.Name != "read_file" || resStream.FinishReason != "tool_calls" {
		t.Fatalf("expected rescued streaming tool call, got chunks=%+v res=%+v", gotCalls, resStream)
	}
}
