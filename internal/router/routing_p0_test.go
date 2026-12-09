package router

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/open-free-llm-api/lapwing/internal/adapter"
	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/model"
)

func TestExplicitSessionIDPinsSideQueryAndSubagent(t *testing.T) {
	cfg := &config.Config{
		ActiveProviders: []string{"p1", "p2"},
		AffinityPolicy:  "sticky",
		Providers: []config.ProviderConfig{
			{
				Name:   "p1",
				Type:   "openai_compatible",
				APIKey: "k1",
				Models: []string{"m1"},
				ModelStatus: map[string]config.ModelHealth{
					"m1": {Available: true, LatencyMs: 500},
				},
			},
			{
				Name:   "p2",
				Type:   "openai_compatible",
				APIKey: "k2",
				Models: []string{"m2"},
				ModelStatus: map[string]config.ModelHealth{
					"m2": {Available: true, LatencyMs: 100},
				},
			},
		},
	}

	r := NewRouter(cfg, http.DefaultClient, nil, adapter.NewRegistry())

	mainReq := model.CodexRequest{
		Client:    "Claude Code",
		SessionID: "sess-alpha",
		Model:     "auto",
		Messages: []model.ChatMessage{
			{Role: "system", Content: "Main coding agent system prompt with lots of context"},
			{Role: "user", Content: "Refactor internal/router/router.go"},
		},
	}
	mainKey, _ := computeAffinityKeys(mainReq)
	// Suppose the main session was pinned to p1/m1.
	r.recordAffinity(mainKey, "p1", "m1")

	// Side-query has completely different system/user messages, but shares SessionID.
	sideReq := model.CodexRequest{
		Client:    "Claude Code",
		SessionID: "sess-alpha",
		Model:     "auto",
		Messages: []model.ChatMessage{
			{Role: "system", Content: "Summarize this commit title concisely."},
			{Role: "user", Content: "diff --git a/foo.go b/foo.go"},
		},
	}
	sideKey, sideLead := computeAffinityKeys(sideReq)
	cands, chosenModel, err := r.resolveRouteWithOptions("auto", false, sideKey, routeOptions{leadAffinityKey: sideLead})
	if err != nil {
		t.Fatalf("resolve side-query failed: %v", err)
	}
	if cands[0].Name != "p1" || chosenModel != "m1" {
		t.Fatalf("expected side-query with same SessionID to stick to p1/m1, got %s/%s", cands[0].Name, chosenModel)
	}

	// Subagent with distinct SubagentID inherits parent session's p1/m1 on first turn.
	subReq := model.CodexRequest{
		Client:     "Claude Code",
		SessionID:  "sess-alpha",
		SubagentID: "agent-explore-1",
		Model:      "auto",
		Messages: []model.ChatMessage{
			{Role: "user", Content: "Search files in internal/"},
		},
	}
	subKey, subLead := computeAffinityKeys(subReq)
	if subKey == mainKey || subLead != mainKey {
		t.Fatalf("expected subagent key distinct from mainKey and lead==mainKey, got sub=%q lead=%q main=%q", subKey, subLead, mainKey)
	}
	subCands, subModel, err := r.resolveRouteWithOptions("auto", false, subKey, routeOptions{leadAffinityKey: subLead})
	if err != nil {
		t.Fatalf("resolve subagent failed: %v", err)
	}
	if subCands[0].Name != "p1" || subModel != "m1" {
		t.Fatalf("expected subagent to inherit parent session p1/m1, got %s/%s", subCands[0].Name, subModel)
	}
}

func TestWebSearchCapabilityRoutingBypassesNonSearchStickyWithoutClobberingMainSession(t *testing.T) {
	cfg := &config.Config{
		ActiveProviders: []string{"groq", "aistudio"},
		AffinityPolicy:  "sticky",
		Providers: []config.ProviderConfig{
			{
				Name:    "groq",
				Type:    "openai_compatible",
				BaseURL: "https://api.groq.com/openai/v1",
				APIKey:  "gsk-test",
				Models:  []string{"openai/gpt-oss-120b"},
				ModelStatus: map[string]config.ModelHealth{
					"openai/gpt-oss-120b": {Available: true, LatencyMs: 80},
				},
			},
			{
				Name:   "aistudio",
				Type:   "google_ai_studio",
				APIKey: "AIza-test",
				Models: []string{"gemini-2.5-flash"},
				ModelStatus: map[string]config.ModelHealth{
					"gemini-2.5-flash": {Available: true, LatencyMs: 900},
				},
			},
		},
	}

	client := &http.Client{
		Transport: mockRoundTripper(func(req *http.Request) (*http.Response, error) {
			if strings.Contains(req.URL.Host, "groq.com") {
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(`{"choices":[{"message":{"role":"assistant","content":"main chat reply"},"finish_reason":"stop"}]}`)),
				}, nil
			}
			// Google AI Studio Gemini native JSON response
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"candidates":[{"content":{"role":"model","parts":[{"text":"grounded search reply"}]},"finishReason":"STOP"}]}`)),
			}, nil
		}),
	}

	r := NewRouter(cfg, client, nil, adapter.NewRegistry())

	// 1. Main chat turn (no web_search): auto pool picks faster groq/gpt-oss-120b.
	res1, err := r.ExecuteWithRouting(context.Background(), "auto", model.CodexRequest{
		Client:    "Claude Code",
		SessionID: "sess-web-1",
		Model:     "auto",
		Messages:  []model.ChatMessage{{Role: "user", Content: "explain this function"}},
	})
	if err != nil {
		t.Fatalf("main chat failed: %v", err)
	}
	if res1.ProviderUsed != "groq" {
		t.Fatalf("expected faster groq for main chat, got %s", res1.ProviderUsed)
	}

	// 2. Claude Code WebSearch side-query (same SessionID, pure web_search tool):
	// must prefer search-capable aistudio/gemini-2.5-flash instead of groq.
	resSearch, err := r.ExecuteWithRouting(context.Background(), "auto", model.CodexRequest{
		Client:    "Claude Code",
		SessionID: "sess-web-1",
		Model:     "auto",
		Tools:     []model.OpenAITool{{Type: "web_search"}},
		Messages:  []model.ChatMessage{{Role: "user", Content: "search latest Go release"}},
	})
	if err != nil {
		t.Fatalf("web search turn failed: %v", err)
	}
	if resSearch.ProviderUsed != "aistudio" {
		t.Fatalf("expected web_search request routed to aistudio, got %s", resSearch.ProviderUsed)
	}

	// 3. Follow-up main chat turn must still stay pinned to groq (prompt cache preserved).
	res2, err := r.ExecuteWithRouting(context.Background(), "auto", model.CodexRequest{
		Client:    "Claude Code",
		SessionID: "sess-web-1",
		Model:     "auto",
		Messages:  []model.ChatMessage{{Role: "user", Content: "now write tests for it"}},
	})
	if err != nil {
		t.Fatalf("follow-up main chat failed: %v", err)
	}
	if res2.ProviderUsed != "groq" {
		t.Fatalf("expected main session to remain pinned to groq after search side-query, got %s", res2.ProviderUsed)
	}
}

func TestStreamMidReasoningInBandErrorFailsOverCleanly(t *testing.T) {
	// Reproduces Groq gpt-oss-120b emitting HTTP 200 SSE delta.reasoning followed by
	// an in-band {"error": {"message":"Tool choice is none, but model called a tool", ...}}.
	groqSSE := strings.Join([]string{
		`data: {"choices":[{"delta":{"reasoning":"Let me search news with web.run..."}}]}`,
		`data: {"error":{"message":"Tool choice is none, but model called a tool","type":"invalid_request_error","code":"tool_use_failed","failed_generation":"{\"name\": \"web.run\", \"source\": \"news\"}"}}`,
		"",
	}, "\n\n")
	backupSSE := strings.Join([]string{
		`data: {"choices":[{"delta":{"content":"Recovered answer from backup"},"finish_reason":"stop"}]}`,
		`data: [DONE]`,
		"",
	}, "\n\n")

	client := &http.Client{
		Transport: mockRoundTripper(func(req *http.Request) (*http.Response, error) {
			if strings.Contains(req.URL.Host, "groq.example") {
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
					Body:       io.NopCloser(strings.NewReader(groqSSE)),
				}, nil
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader(backupSSE)),
			}, nil
		}),
	}

	cfg := &config.Config{
		ActiveProviders: []string{"groq", "backup"},
		Providers: []config.ProviderConfig{
			{
				Name:    "groq",
				Type:    "openai_compatible",
				BaseURL: "https://groq.example/v1",
				APIKey:  "k1",
				Models:  []string{"openai/gpt-oss-120b"},
				ModelStatus: map[string]config.ModelHealth{
					"openai/gpt-oss-120b": {Available: true, LatencyMs: 50},
				},
			},
			{
				Name:    "backup",
				Type:    "openai_compatible",
				BaseURL: "https://backup.example/v1",
				APIKey:  "k2",
				Models:  []string{"deepseek-chat"},
				ModelStatus: map[string]config.ModelHealth{
					"deepseek-chat": {Available: true, LatencyMs: 400},
				},
			},
		},
	}

	r := NewRouter(cfg, client, nil, adapter.NewRegistry())
	var chunks []model.StreamChunk
	res, err := r.ExecuteStreamWithRouting(context.Background(), "auto", model.CodexRequest{
		Client:   "Claude Code",
		Model:    "auto",
		Stream:   true,
		Tools:    []model.OpenAITool{{Type: "function", Function: model.OpenAIFunction{Name: "read_file"}}},
		Messages: []model.ChatMessage{{Role: "user", Content: "check news"}},
	}, func(chunk model.StreamChunk) error {
		chunks = append(chunks, chunk)
		return nil
	})
	if err != nil {
		t.Fatalf("expected seamless failover after mid-reasoning in-band error, got err=%v", err)
	}
	if res.ProviderUsed != "backup" || !res.FailoverUsed {
		t.Fatalf("expected failover to backup, got provider=%s failover=%v", res.ProviderUsed, res.FailoverUsed)
	}
	for _, c := range chunks {
		if c.ProviderUsed == "groq" || strings.Contains(c.ReasoningText, "web.run") {
			t.Fatalf("leaked failed primary reasoning chunk to client: %+v", c)
		}
	}
	if res.Text != "Recovered answer from backup" {
		t.Fatalf("unexpected final text: %q", res.Text)
	}
}

func TestToolRejectionSoftBenchOnlyAffectsToolRequests(t *testing.T) {
	groqHits := 0
	backupHits := 0
	client := &http.Client{
		Transport: mockRoundTripper(func(req *http.Request) (*http.Response, error) {
			if strings.Contains(req.URL.Host, "p1.example") {
				groqHits++
				bodyBytes, _ := io.ReadAll(req.Body)
				if strings.Contains(string(bodyBytes), `"tools"`) {
					return &http.Response{
						StatusCode: http.StatusBadRequest,
						Header:     make(http.Header),
						Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"Tool choice is none, but model called a tool","code":"tool_use_failed"}}`)),
					}, nil
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(`{"choices":[{"message":{"role":"assistant","content":"plain ok"},"finish_reason":"stop"}]}`)),
				}, nil
			}
			backupHits++
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"choices":[{"message":{"role":"assistant","content":"backup ok"},"finish_reason":"stop"}]}`)),
			}, nil
		}),
	}

	cfg := &config.Config{
		ActiveProviders: []string{"p1", "p2"},
		AffinityPolicy:  "sticky",
		Providers: []config.ProviderConfig{
			{
				Name:    "p1",
				Type:    "openai_compatible",
				BaseURL: "https://p1.example/v1",
				APIKey:  "k1",
				Models:  []string{"m1"},
				ModelStatus: map[string]config.ModelHealth{
					"m1": {Available: true, LatencyMs: 50},
				},
			},
			{
				Name:    "p2",
				Type:    "openai_compatible",
				BaseURL: "https://p2.example/v1",
				APIKey:  "k2",
				Models:  []string{"m2"},
				ModelStatus: map[string]config.ModelHealth{
					"m2": {Available: true, LatencyMs: 500},
				},
			},
		},
	}

	r := NewRouter(cfg, client, nil, adapter.NewRegistry())
	tools := []model.OpenAITool{{Type: "function", Function: model.OpenAIFunction{Name: "read_file"}}}

	// 3 distinct tool requests rejected by p1 -> soft-benches p1/m1 for tool requests.
	for i := 0; i < toolRejectionLimit; i++ {
		res, err := r.ExecuteWithRouting(context.Background(), "auto", model.CodexRequest{
			Model:     "auto",
			SessionID: "tool-sess-" + string(rune('a'+i)),
			Tools:     tools,
			Messages:  []model.ChatMessage{{Role: "user", Content: "run tool"}},
		})
		if err != nil || res.ProviderUsed != "p2" {
			t.Fatalf("attempt %d: expected failover to p2, got res=%+v err=%v", i+1, res, err)
		}
	}

	beforeGroq := groqHits
	// 4th tool request (brand new session) must skip soft-benched p1 and go straight to p2.
	res4, err := r.ExecuteWithRouting(context.Background(), "auto", model.CodexRequest{
		Model:     "auto",
		SessionID: "tool-sess-fresh",
		Tools:     tools,
		Messages:  []model.ChatMessage{{Role: "user", Content: "run another tool"}},
	})
	if err != nil || res4.ProviderUsed != "p2" {
		t.Fatalf("expected direct routing to p2 after soft-bench, got res=%+v err=%v", res4, err)
	}
	if groqHits != beforeGroq {
		t.Fatalf("expected soft-benched p1 to be skipped on 4th tool request, groqHits jumped %d -> %d", beforeGroq, groqHits)
	}

	// Plain text request (no tools) must still use faster p1.
	resPlain, err := r.ExecuteWithRouting(context.Background(), "auto", model.CodexRequest{
		Model:     "auto",
		SessionID: "plain-sess",
		Messages:  []model.ChatMessage{{Role: "user", Content: "hello"}},
	})
	if err != nil || resPlain.ProviderUsed != "p1" {
		t.Fatalf("expected non-tool request to still use p1, got res=%+v err=%v", resPlain, err)
	}
	if backupHits == 0 {
		t.Fatalf("expected backup hits > 0")
	}
}

func TestInBandServerOutageNotMisclassifiedAsToolRejection(t *testing.T) {
	if isToolRejectionError(io.EOF, true) {
		t.Fatalf("EOF must not be classified as tool rejection")
	}
	overloaded := &mockErr{msg: `upstream error: {"message":"Service temporarily overloaded","type":"server_error"}`}
	if isToolRejectionError(overloaded, true) {
		t.Fatalf("in-band server_error/overloaded must not be classified as tool rejection")
	}
	groqToolErr := &mockErr{msg: `upstream error: {"message":"Tool choice is none, but model called a tool","type":"invalid_request_error","code":"tool_use_failed"}`}
	if !isToolRejectionError(groqToolErr, true) {
		t.Fatalf("Groq tool_use_failed must be classified as tool rejection")
	}
}

type mockErr struct{ msg string }

func (e *mockErr) Error() string { return e.msg }

