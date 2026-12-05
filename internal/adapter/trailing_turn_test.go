package adapter

import (
	"encoding/json"
	"github.com/open-free-llm-api/lapwing/internal/model"
	"strings"
	"testing"
)

func TestBuildGeminiRequest_TrailingTurnSafety(t *testing.T) {
	req1 := model.CodexRequest{
		Messages: []model.ChatMessage{
			{Role: "user", Content: "hi"},
			{Role: "assistant", Content: "I am ready"},
		},
	}
	g1 := BuildGeminiRequest(req1)
	if len(g1.Contents) == 0 {
		t.Fatal("g1 contents empty")
	}
	lastTurn1 := g1.Contents[len(g1.Contents)-1]
	if lastTurn1.Role != "user" {
		t.Fatalf("req1 last role should be user, got: %s", lastTurn1.Role)
	}

	req2 := model.CodexRequest{
		Input: json.RawMessage(`[
			{"type": "message", "role": "user", "content": [{"type": "input_text", "text": "run test"}]},
			{"type": "function_call", "call_id": "call_1", "name": "run", "arguments": "{}"},
			{"type": "function_call_output", "call_id": "call_1", "output": "ok"}
		]`),
	}
	g2 := BuildGeminiRequest(req2)
	lastTurn2 := g2.Contents[len(g2.Contents)-1]
	if lastTurn2.Role != "user" {
		t.Fatalf("req2 last role should be user, got: %s", lastTurn2.Role)
	}
	for i, c := range g2.Contents {
		for j, p := range c.Parts {
			if p.FunctionResponse != nil {
				if i == 0 || g2.Contents[i-1].Role != "model" {
					t.Fatalf("orphan FunctionResponse at contents[%d].parts[%d]", i, j)
				}
				hasFC := false
				for _, prevP := range g2.Contents[i-1].Parts {
					if prevP.FunctionCall != nil {
						hasFC = true
						break
					}
				}
				if !hasFC {
					t.Fatalf("FunctionResponse without preceding FunctionCall at contents[%d].parts[%d]", i, j)
				}
			}
		}
	}

	req3 := model.CodexRequest{
		Input: json.RawMessage(`[
			{"type": "message", "role": "user", "content": [{"type": "input_text", "text": "run test"}]},
			{"type": "function_call", "call_id": "call_99", "name": "run", "arguments": "{}"}
		]`),
	}
	g3 := BuildGeminiRequest(req3)
	lastTurn3 := g3.Contents[len(g3.Contents)-1]
	if lastTurn3.Role != "user" {
		t.Fatalf("req3 last role should be user, got: %s", lastTurn3.Role)
	}
	hasText3 := false
	for _, p := range lastTurn3.Parts {
		if strings.TrimSpace(p.Text) != "" {
			hasText3 = true
		}
	}
	if !hasText3 {
		t.Fatalf("req3 last user turn must contain valid text")
	}

	// Keep functionResponse and subsequent user text in separate user turns to avoid Vertex AI 400.
	rememberGeminiCallWithOrigin("call_pi_interrupted", model.GeminiPart{
		ThoughtSignature: "sig_pi_test",
		FunctionCall:     &model.GeminiFunctionCall{ID: "call_pi_interrupted", Name: "bash"},
	}, "gcp", "gemini-3.8-flash")
	req4 := model.CodexRequest{
		Messages: []model.ChatMessage{
			{Role: "user", Content: "start"},
			{
				Role: "assistant",
				ToolCalls: []model.OpenAIToolCall{{
					ID:       "call_pi_interrupted",
					Type:     "function",
					Function: model.OpenAIFunctionCallDesc{Name: "bash", Arguments: `{"command":"ls"}`},
				}},
			},
			{Role: "tool", ToolCallID: "call_pi_interrupted", Content: "ok"},
			{Role: "user", Content: "hi"},
			{Role: "user", Content: "again"},
		},
	}
	g4, _ := BuildGeminiRequestForProvider(req4, "gemini-3.8-flash", true, "gcp")
	if len(g4.Contents) != 4 {
		t.Fatalf("expected 4 contents (user -> model(fc) -> user(fr) -> user(text)), got %d: %+v", len(g4.Contents), g4.Contents)
	}
	if g4.Contents[2].Role != "user" || !hasFunctionResponsePart(g4.Contents[2].Parts) || len(g4.Contents[2].Parts) != 1 {
		t.Fatalf("contents[2] should be pure functionResponse user turn, got: %+v", g4.Contents[2])
	}
	if g4.Contents[3].Role != "user" || hasFunctionResponsePart(g4.Contents[3].Parts) || len(g4.Contents[3].Parts) != 2 {
		t.Fatalf("contents[3] should be merged pure text user turn with 2 parts, got: %+v", g4.Contents[3])
	}
}
