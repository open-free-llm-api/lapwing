package adapter

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/open-free-llm-api/lapwing/internal/model"
)

func TestAnthropicWebSearchPassthroughOnlyForOfficialHost(t *testing.T) {
	req := model.CodexRequest{
		Messages: []model.ChatMessage{{Role: "user", Content: "latest news"}},
		Tools: []model.OpenAITool{
			{Type: "web_search"},
			{Type: "web_search_preview"},
		},
	}

	official := buildAnthropicUpstreamPayloadWithBaseURL("https://api.anthropic.com", "claude-sonnet-4-5", req, true)
	tools, ok := official["tools"].([]map[string]interface{})
	if !ok || len(tools) != 1 {
		t.Fatalf("expected 1 deduplicated web_search tool for official Anthropic, got %#v", official["tools"])
	}
	if tools[0]["type"] != "web_search_20250305" || tools[0]["name"] != "web_search" {
		t.Fatalf("unexpected Anthropic web_search tool payload: %#v", tools[0])
	}

	thirdParty := buildAnthropicUpstreamPayloadWithBaseURL("https://api.deepseek.com/anthropic", "deepseek-chat", req, true)
	if _, exists := thirdParty["tools"]; exists {
		t.Fatalf("expected web_search stripped for third-party Anthropic-compatible host, got %#v", thirdParty["tools"])
	}

	// Custom function named "web_search" before built-in web_search must not produce duplicate tool names.
	dupReq := model.CodexRequest{
		Messages: []model.ChatMessage{{Role: "user", Content: "search"}},
		Tools: []model.OpenAITool{
			{Type: "function", Function: model.OpenAIFunction{Name: "web_search"}},
			{Type: "web_search"},
		},
	}
	dupPayload := buildAnthropicUpstreamPayloadWithBaseURL("https://api.anthropic.com", "claude-sonnet-4-5", dupReq, false)
	dupTools, ok := dupPayload["tools"].([]map[string]interface{})
	if !ok || len(dupTools) != 1 {
		t.Fatalf("expected deduplicated single web_search tool regardless of order, got %#v", dupPayload["tools"])
	}
}

func TestOpenAICompatibleGroqGPTOSSBrowserSearchMapping(t *testing.T) {
	req := model.CodexRequest{
		Messages:   []model.ChatMessage{{Role: "user", Content: "latest AI news"}},
		Tools:      []model.OpenAITool{{Type: "web_search"}},
		ToolChoice: json.RawMessage(`"auto"`),
	}

	groqPayload, _ := buildOpenAIChatPayloadWithTarget("groq", "https://api.groq.com/openai/v1", "openai/gpt-oss-120b", req, true)
	tools, ok := groqPayload["tools"].([]map[string]interface{})
	if !ok || len(tools) != 1 || tools[0]["type"] != "browser_search" {
		t.Fatalf("expected Groq gpt-oss browser_search tool, got %#v", groqPayload["tools"])
	}
	if groqPayload["tool_choice"] != "auto" {
		t.Fatalf("expected auto tool_choice forwarded for Groq browser_search, got %#v", groqPayload["tool_choice"])
	}

	// Structured output is incompatible with Groq browser_search -> must omit tools.
	reqRF := req
	reqRF.ResponseFormat = json.RawMessage(`{"type":"json_object"}`)
	groqRF, _ := buildOpenAIChatPayloadWithTarget("groq", "https://api.groq.com/openai/v1", "openai/gpt-oss-120b", reqRF, true)
	if _, hasTools := groqRF["tools"]; hasTools {
		t.Fatalf("expected browser_search omitted when response_format is set, got %#v", groqRF["tools"])
	}

	// Explicit tool_choice="none" must suppress browser_search injection.
	reqNone := req
	reqNone.ToolChoice = json.RawMessage(`"none"`)
	groqNone, _ := buildOpenAIChatPayloadWithTarget("groq", "https://api.groq.com/openai/v1", "openai/gpt-oss-120b", reqNone, true)
	if _, hasTools := groqNone["tools"]; hasTools {
		t.Fatalf("expected browser_search omitted when tool_choice is none, got %#v", groqNone["tools"])
	}

	// Non-Groq host with gpt-oss model name must NOT emit Groq-specific browser_search.
	otherPayload, _ := buildOpenAIChatPayloadWithTarget("openrouter", "https://openrouter.ai/api/v1", "openai/gpt-oss-120b", req, true)
	if _, hasTools := otherPayload["tools"]; hasTools {
		t.Fatalf("expected web_search stripped for non-Groq OpenAI-compatible host, got %#v", otherPayload["tools"])
	}
}

func TestStreamCommitRescueHoldsLeadingReasoningUntilContent(t *testing.T) {
	var emitted []model.StreamChunk
	stream := NewStreamCommitRescue(nil, true, func(chunk model.StreamChunk) error {
		emitted = append(emitted, chunk)
		return nil
	})

	if err := stream.OnChunk(model.StreamChunk{ReasoningText: "step 1. ", ProviderUsed: "p1", InputTokens: 50}); err != nil {
		t.Fatal(err)
	}
	if err := stream.OnChunk(model.StreamChunk{ReasoningText: "step 2.", ProviderUsed: "p1"}); err != nil {
		t.Fatal(err)
	}
	if stream.EmittedPayload() || len(emitted) != 0 {
		t.Fatalf("expected leading reasoning to stay buffered before content, emitted=%+v", emitted)
	}

	// First real text flushes buffered reasoning first, then text.
	if err := stream.OnChunk(model.StreamChunk{Text: "Final answer", ProviderUsed: "p1"}); err != nil {
		t.Fatal(err)
	}
	if !stream.EmittedPayload() || len(emitted) != 2 {
		t.Fatalf("expected 2 chunks (reasoning then text), got %+v", emitted)
	}
	if emitted[0].ReasoningText != "step 1. step 2." || emitted[0].InputTokens != 50 {
		t.Fatalf("unexpected flushed reasoning chunk: %+v", emitted[0])
	}
	if emitted[1].Text != "Final answer" {
		t.Fatalf("unexpected text chunk: %+v", emitted[1])
	}
}

func TestStreamCommitRescueDropsReasoningOnDeadToolDialect(t *testing.T) {
	tools := []model.OpenAITool{{Type: "function", Function: model.OpenAIFunction{Name: "read_file"}}}
	var emitted []model.StreamChunk
	stream := NewStreamCommitRescue(tools, true, func(chunk model.StreamChunk) error {
		emitted = append(emitted, chunk)
		return nil
	})

	_ = stream.OnChunk(model.StreamChunk{ReasoningText: "thinking about reading file", ProviderUsed: "p1"})
	_ = stream.OnChunk(model.StreamChunk{Text: "<tool_call>{broken json", ProviderUsed: "p1"})

	if stream.EmittedPayload() || len(emitted) != 0 {
		t.Fatalf("expected nothing emitted yet, got %+v", emitted)
	}
	_, deadTurn, err := stream.Finish(nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if !deadTurn {
		t.Fatalf("expected deadTurn=true when broken dialect follows held reasoning")
	}
	if len(emitted) != 0 {
		t.Fatalf("expected zero chunks emitted on deadTurn failover, got %+v", emitted)
	}
}

func TestStreamCommitRescueSafetyValveAndReasoningOnlyFinish(t *testing.T) {
	t.Run("safety valve flushes after max hold duration", func(t *testing.T) {
		now := time.Now()
		var emitted []model.StreamChunk
		stream := NewStreamCommitRescue(nil, true, func(chunk model.StreamChunk) error {
			emitted = append(emitted, chunk)
			return nil
		})
		stream.now = func() time.Time { return now }
		stream.maxReasoningHold = 5 * time.Second

		_ = stream.OnChunk(model.StreamChunk{ReasoningText: "early thought", ProviderUsed: "p1"})
		if len(emitted) != 0 {
			t.Fatalf("expected held before timeout")
		}
		now = now.Add(6 * time.Second)
		_ = stream.OnChunk(model.StreamChunk{ReasoningText: " late thought", ProviderUsed: "p1"})
		if len(emitted) != 1 || emitted[0].ReasoningText != "early thought late thought" {
			t.Fatalf("expected safety valve flush, got %+v", emitted)
		}
	})

	t.Run("reasoning-only completed stream flushes on Finish", func(t *testing.T) {
		var emitted []model.StreamChunk
		stream := NewStreamCommitRescue(nil, true, func(chunk model.StreamChunk) error {
			emitted = append(emitted, chunk)
			return nil
		})
		_ = stream.OnChunk(model.StreamChunk{ReasoningText: "only reasoning", ProviderUsed: "p1"})
		if len(emitted) != 0 {
			t.Fatalf("expected held until Finish")
		}
		if _, dead, err := stream.Finish(nil, true); err != nil || dead {
			t.Fatalf("unexpected Finish result: dead=%v err=%v", dead, err)
		}
		if len(emitted) != 1 || emitted[0].ReasoningText != "only reasoning" {
			t.Fatalf("expected reasoning flushed on clean Finish, got %+v", emitted)
		}
	})

	t.Run("mixed reasoning and text chunk without hold preserves reasoning", func(t *testing.T) {
		tools := []model.OpenAITool{{Type: "function", Function: model.OpenAIFunction{Name: "read_file"}}}
		var emitted []model.StreamChunk
		stream := NewToolCallRescueStream(tools, func(chunk model.StreamChunk) error {
			emitted = append(emitted, chunk)
			return nil
		})
		if err := stream.OnChunk(model.StreamChunk{ReasoningText: "quick thought", Text: "hello world", ProviderUsed: "p1"}); err != nil {
			t.Fatal(err)
		}
		if len(emitted) != 2 || emitted[0].ReasoningText != "quick thought" || emitted[1].Text != "hello world" {
			t.Fatalf("expected reasoning followed by text without dropping reasoning, got %+v", emitted)
		}
	})
}
