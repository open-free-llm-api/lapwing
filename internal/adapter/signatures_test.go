package adapter

import (
	"encoding/json"
	"github.com/open-free-llm-api/lapwing/internal/model"
	"strings"
	"testing"
)

func init() {
	// Tests run without DB — in-memory only mode.
	InitSignatureStore(nil)
}

func TestGeminiSignatureRoundTrip(t *testing.T) {
	raw := `{"candidates":[{"finishReason":"STOP","content":{"parts":[{"thoughtSignature":"opaque+/==","functionCall":{"id":"google-1","name":"read_file","args":{"path":"a"}}}]}}]}`
	for _, stream := range []bool{false, true} {
		var res *model.ModelResult
		var err error
		if stream {
			res, err = ParseGeminiSSEStream(strings.NewReader("data: "+raw+"\n\n"), "test", nil)
		} else {
			res, err = ParseGeminiResponse([]byte(raw), "test")
		}
		if err != nil {
			t.Fatal(err)
		}
		tc := res.ToolCalls[0]
		for _, responses := range []bool{false, true} {
			req := model.CodexRequest{}
			if responses {
				req.Input, _ = json.Marshal([]map[string]interface{}{{"role": "user", "content": "read a"}, {"type": "function_call", "call_id": tc.ID, "name": tc.Function.Name, "arguments": tc.Function.Arguments}, {"type": "function_call_output", "call_id": tc.ID, "output": "contents"}})
			} else {
				data, _ := json.Marshal([]model.ChatMessage{{Role: "user", Content: "read a"}, {Role: "assistant", ToolCalls: []model.OpenAIToolCall{tc}}, {Role: "tool", ToolCallID: tc.ID, Content: "contents"}})
				if err := json.Unmarshal(data, &req.Messages); err != nil {
					t.Fatal(err)
				}
			}
			body, _ := json.Marshal(BuildGeminiRequest(req))
			var out map[string]interface{}
			_ = json.Unmarshal(body, &out)
			contents := out["contents"].([]interface{})
			part := contents[1].(map[string]interface{})["parts"].([]interface{})[0].(map[string]interface{})
			if part["thoughtSignature"] != "opaque+/==" {
				t.Fatalf("signature lost stream=%v responses=%v: %s", stream, responses, body)
			}
			if part["functionCall"].(map[string]interface{})["id"] != "google-1" {
				t.Fatalf("call ID lost: %s", body)
			}
			response := contents[2].(map[string]interface{})["parts"].([]interface{})[0].(map[string]interface{})["functionResponse"].(map[string]interface{})
			if response["id"] != "google-1" {
				t.Fatalf("response ID lost: %s", body)
			}
		}
	}
}

func TestGeminiSignaturesStayWithCalls(t *testing.T) {
	raw := `{"candidates":[{"finishReason":"STOP","content":{"parts":[{"thoughtSignature":"first","functionCall":{"name":"one","args":{}}},{"functionCall":{"name":"two","args":{}}}]}}]}`
	res, err := ParseGeminiResponse([]byte(raw), "test")
	if err != nil {
		t.Fatal(err)
	}
	req := BuildGeminiRequest(model.CodexRequest{Messages: []model.ChatMessage{
		{Role: "user", Content: "run"},
		{Role: "assistant", ToolCalls: res.ToolCalls},
		{Role: "tool", ToolCallID: res.ToolCalls[0].ID, Content: "r1"},
		{Role: "tool", ToolCallID: res.ToolCalls[1].ID, Content: "r2"},
	}})
	parts := req.Contents[1].Parts
	if len(parts) != 2 || parts[0].ThoughtSignature != "first" || parts[1].ThoughtSignature != "" {
		t.Fatalf("signature moved between calls: %+v", parts)
	}
}
