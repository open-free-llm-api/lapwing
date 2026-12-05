package adapter

import (
	"testing"

	"github.com/open-free-llm-api/lapwing/internal/model"
)

func TestBuildAnthropicUpstreamPayloadFlattensTopLevelCombinators(t *testing.T) {
	req := model.CodexRequest{
		Model: "claude-sonnet-4-5",
		Messages: []model.ChatMessage{
			{Role: "user", Content: "hi"},
		},
		Tools: []model.OpenAITool{
			{
				Type: "function",
				Function: model.OpenAIFunction{
					Name: "search_or_fetch",
					Parameters: map[string]interface{}{
						"oneOf": []interface{}{
							map[string]interface{}{
								"type": "object",
								"properties": map[string]interface{}{
									"query": map[string]interface{}{"type": "string"},
								},
								"required": []interface{}{"query"},
							},
							map[string]interface{}{
								"type": "object",
								"properties": map[string]interface{}{
									"url": map[string]interface{}{"type": "string"},
								},
								"required": []interface{}{"url"},
							},
						},
					},
				},
			},
			{
				Type: "function",
				Function: model.OpenAIFunction{
					Name: "merged_all",
					Parameters: map[string]interface{}{
						"allOf": []interface{}{
							map[string]interface{}{
								"properties": map[string]interface{}{
									"a": map[string]interface{}{"type": "string"},
								},
								"required": []interface{}{"a"},
							},
							map[string]interface{}{
								"properties": map[string]interface{}{
									"b": map[string]interface{}{"type": "integer"},
								},
								"required": []interface{}{"b"},
							},
						},
					},
				},
			},
		},
	}

	payload := buildAnthropicUpstreamPayload("claude-sonnet-4-5", req, false)
	tools, ok := payload["tools"].([]map[string]interface{})
	if !ok || len(tools) != 2 {
		t.Fatalf("expected 2 tools, got %#v", payload["tools"])
	}

	s0 := tools[0]["input_schema"].(map[string]interface{})
	for _, forbidden := range []string{"oneOf", "anyOf", "allOf"} {
		if _, exists := s0[forbidden]; exists {
			t.Fatalf("top-level %s must be removed from Anthropic input_schema: %#v", forbidden, s0)
		}
	}
	if s0["type"] != "object" {
		t.Fatalf("expected type=object, got %#v", s0["type"])
	}
	props0 := s0["properties"].(map[string]interface{})
	if props0["query"] == nil || props0["url"] == nil {
		t.Fatalf("expected merged oneOf properties query+url, got %#v", props0)
	}
	if _, hasReq := s0["required"]; hasReq {
		t.Fatalf("oneOf branches must not force combined required fields, got %#v", s0["required"])
	}

	s1 := tools[1]["input_schema"].(map[string]interface{})
	if _, exists := s1["allOf"]; exists {
		t.Fatalf("top-level allOf must be removed: %#v", s1)
	}
	props1 := s1["properties"].(map[string]interface{})
	if props1["a"] == nil || props1["b"] == nil {
		t.Fatalf("expected merged allOf properties a+b, got %#v", props1)
	}
	req1, _ := s1["required"].([]string)
	if len(req1) != 2 {
		t.Fatalf("expected allOf required [a b], got %#v", s1["required"])
	}
}
