package adapter

import (
	"context"
	"encoding/json"
	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/model"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
)

func TestResponsesToolHistory(t *testing.T) {
	rememberGeminiCall("call_1", model.GeminiPart{
		ThoughtSignature: "test_sig_123",
		FunctionCall:     &model.GeminiFunctionCall{ID: "call_1", Name: "read_file"},
	})
	var req model.CodexRequest
	err := json.Unmarshal([]byte(`{"instructions":"Follow rules","input":[{"role":"user","content":"read"},{"type":"function_call","call_id":"call_1","name":"read_file","arguments":"{}"},{"type":"function_call_output","call_id":"call_1","output":"contents"}]}`), &req)
	if err != nil {
		t.Fatal(err)
	}
	msgs := RequestMessages(req)
	if len(msgs) != 4 || msgs[3].ToolCallID != "call_1" || msgs[3].Content != "contents" {
		t.Fatalf("lost history: %+v", msgs)
	}
	g := BuildGeminiRequest(req)
	if g.SystemInstruction == nil || g.SystemInstruction.Parts[0].Text != "Follow rules" {
		t.Fatal("lost instructions")
	}
	if g.Contents[2].Parts[0].FunctionResponse.Name != "read_file" {
		t.Fatal("wrong function name")
	}
}

func TestLargeGeminiChunk(t *testing.T) {
	text := strings.Repeat("x", 100000)
	body := `data: {"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":"` + text + `"}]}}]}` + "\n\n"
	res, err := ParseGeminiSSEStream(strings.NewReader(body), "test", nil)
	if err != nil || res.Text != text {
		t.Fatalf("large chunk: %v", err)
	}
}

func TestImageConversion(t *testing.T) {
	var req model.CodexRequest
	if err := json.Unmarshal([]byte(`{"input":[{"role":"user","content":[{"type":"input_text","text":"describe"},{"type":"input_image","image_url":"data:image/png;base64,YQ=="}]}]}`), &req); err != nil {
		t.Fatal(err)
	}
	g := BuildGeminiRequest(req)
	if len(g.Contents[0].Parts) != 2 || g.Contents[0].Parts[1].InlineData["data"] != "YQ==" {
		t.Fatalf("image lost: %+v", g)
	}
	data, err := json.Marshal(RequestMessages(req))
	if err != nil || !strings.Contains(string(data), `"image_url"`) || strings.Contains(string(data), `"input_image"`) {
		t.Fatalf("chat image: %s %v", data, err)
	}
}
func TestToolIndexNotInHistory(t *testing.T) {
	data, _ := json.Marshal(model.OpenAIToolCall{Index: 3, ID: "call"})
	if strings.Contains(string(data), "index") {
		t.Fatal(string(data))
	}
}

func TestFlatInputItemsWithImage(t *testing.T) {
	var req model.CodexRequest
	rawJSON := `{"input":[{"type":"input_text","text":"look at this"},{"type":"input_image","image_url":{"url":"data:image/webp;base64,QUJD"}}]}`
	if err := json.Unmarshal([]byte(rawJSON), &req); err != nil {
		t.Fatal(err)
	}
	msgs := RequestMessages(req)
	if len(msgs) != 2 {
		t.Fatalf("expected 2 messages, got %d", len(msgs))
	}
	g := BuildGeminiRequest(req)
	if len(g.Contents) != 1 {
		t.Fatalf("expected 1 merged user turn, got %d", len(g.Contents))
	}
	parts := g.Contents[0].Parts
	if len(parts) != 2 {
		t.Fatalf("expected 2 parts (text + inline image), got %d", len(parts))
	}
	if parts[1].InlineData["mimeType"] != "image/webp" || parts[1].InlineData["data"] != "QUJD" {
		t.Fatalf("unexpected inline image: %+v", parts[1].InlineData)
	}
}

func TestMissingSignatureFallback(t *testing.T) {
	req := model.CodexRequest{
		Messages: []model.ChatMessage{
			{Role: "user", Content: "run command"},
			{
				Role: "assistant",
				ToolCalls: []model.OpenAIToolCall{
					{
						ID:   "call_legacy_without_sig",
						Type: "function",
						Function: model.OpenAIFunctionCallDesc{
							Name:      "exec_command",
							Arguments: `{"cmd":"pwd"}`,
						},
					},
				},
			},
			{
				Role:       "tool",
				ToolCallID: "call_legacy_without_sig",
				Content:    "/workspace",
			},
			{Role: "user", Content: "continue"},
		},
	}
	g := BuildGeminiRequest(req)
	for _, c := range g.Contents {
		for _, p := range c.Parts {
			if p.FunctionCall != nil && p.ThoughtSignature == "" {
				t.Fatalf("found functionCall without thoughtSignature! This causes GCP 400: %+v", p)
			}
		}
	}
}

func TestThinkingBudgetMapping(t *testing.T) {
	req20 := model.CodexRequest{Model: "gemini-2.0-flash-thinking-exp", ReasoningEffort: "low"}
	g20 := BuildGeminiRequest(req20)
	tc20, ok := g20.GenerationConfig["thinkingConfig"].(map[string]interface{})
	if !ok || tc20["thinkingBudget"] != 1024 {
		t.Fatalf("expected low thinkingBudget 1024, got: %+v", tc20)
	}

	reqModern := model.CodexRequest{Model: "gemini-4-hydrogen", ReasoningEffort: "medium"}
	gModern := BuildGeminiRequest(reqModern)
	tcModern, ok := gModern.GenerationConfig["thinkingConfig"].(map[string]interface{})
	if !ok || tcModern["thinkingLevel"] != "MEDIUM" {
		t.Fatalf("expected medium thinkingLevel MEDIUM, got: %+v", tcModern)
	}

	reqNone := model.CodexRequest{Model: "gemini-4-hydrogen", Reasoning: json.RawMessage(`{"effort":"none"}`)}
	gNone := BuildGeminiRequest(reqNone)
	if _, exists := gNone.GenerationConfig["thinkingConfig"]; exists {
		t.Fatalf("expected no thinkingConfig for none effort, got: %+v", gNone.GenerationConfig["thinkingConfig"])
	}
}

func TestResponseFormatAndSchemaMapping(t *testing.T) {
	reqObj := model.CodexRequest{ResponseFormat: json.RawMessage(`{"type":"json_object"}`)}
	gObj := BuildGeminiRequest(reqObj)
	if gObj.GenerationConfig["responseMimeType"] != "application/json" {
		t.Fatalf("expected application/json, got: %v", gObj.GenerationConfig["responseMimeType"])
	}

	schemaJSON := `{"type":"json_schema","json_schema":{"name":"user_schema","schema":{"type":"object","properties":{"name":{"type":"string"}},"required":["name"]}}}`
	reqSchema := model.CodexRequest{ResponseFormat: json.RawMessage(schemaJSON)}
	gSchema := BuildGeminiRequest(reqSchema)
	if gSchema.GenerationConfig["responseMimeType"] != "application/json" {
		t.Fatalf("expected application/json, got: %v", gSchema.GenerationConfig["responseMimeType"])
	}
	schema, ok := gSchema.GenerationConfig["responseSchema"].(map[string]interface{})
	if !ok || schema["type"] != "object" {
		t.Fatalf("expected responseSchema object, got: %+v", gSchema.GenerationConfig["responseSchema"])
	}
}

func TestStopSequencesMapping(t *testing.T) {
	req := model.CodexRequest{
		Stop:          json.RawMessage(`["\n\n","###"]`),
		StopSequences: []string{"END"},
	}
	g := BuildGeminiRequest(req)
	seqs, ok := g.GenerationConfig["stopSequences"].([]string)
	if !ok || len(seqs) != 3 {
		t.Fatalf("expected 3 stop sequences, got: %+v", seqs)
	}
}

func TestInputFilePDFMapping(t *testing.T) {
	rawJSON := `{"input":[{"type":"input_file","file_data":"data:application/pdf;base64,JVBERi0xLjQ="}]}`
	var req model.CodexRequest
	if err := json.Unmarshal([]byte(rawJSON), &req); err != nil {
		t.Fatal(err)
	}
	g := BuildGeminiRequest(req)
	if len(g.Contents) != 1 || len(g.Contents[0].Parts) != 1 {
		t.Fatalf("expected 1 part, got: %+v", g.Contents)
	}
	part := g.Contents[0].Parts[0]
	if part.InlineData["mimeType"] != "application/pdf" || part.InlineData["data"] != "JVBERi0xLjQ=" {
		t.Fatalf("unexpected pdf inlineData: %+v", part.InlineData)
	}
}

func TestReasoningTokensUsage(t *testing.T) {
	rawResp := `{
		"candidates": [{"finishReason":"STOP","content":{"parts":[{"text":"answer"}]}}],
		"usageMetadata": {
			"promptTokenCount": 100,
			"candidatesTokenCount": 50,
			"thoughtsTokenCount": 30
		}
	}`
	res, err := ParseGeminiResponse([]byte(rawResp), "test")
	if err != nil {
		t.Fatal(err)
	}
	if res.ReasoningTokens != 30 {
		t.Fatalf("expected 30 reasoning tokens, got: %d", res.ReasoningTokens)
	}
	if res.FinishReason != "stop" {
		t.Fatalf("expected stop finish reason, got: %s", res.FinishReason)
	}
}

func TestBuildGeminiRequest_GoogleSearchToolsNeverEmpty(t *testing.T) {
	req := model.CodexRequest{
		Messages: []model.ChatMessage{{Role: "user", Content: "search something"}},
		Tools: []model.OpenAITool{
			{Type: "function", Function: model.OpenAIFunction{Name: "exec", Description: "run"}},
			{Type: "web_search"},
		},
	}
	g := BuildGeminiRequest(req)
	if len(g.Tools) != 2 {
		t.Fatalf("expected 2 tools, got: %d", len(g.Tools))
	}
	b, err := json.Marshal(g.Tools)
	if err != nil {
		t.Fatal(err)
	}
	str := string(b)
	for _, tool := range g.Tools {
		tb, _ := json.Marshal(tool)
		if string(tb) == "{}" {
			t.Fatalf("tool element must never serialize as empty object {}: %s", string(tb))
		}
	}
	if !strings.Contains(str, `"googleSearch":{}`) {
		t.Fatalf("expected googleSearch:{}, got: %s", str)
	}
}

func TestParallelToolCallsPreserveWithoutSignature(t *testing.T) {
	rememberGeminiCall("call_p1", model.GeminiPart{
		ThoughtSignature: "sig_first",
		FunctionCall:     &model.GeminiFunctionCall{ID: "g_id_1", Name: "read_file"},
	})
	rememberGeminiCall("call_p2", model.GeminiPart{
		ThoughtSignature: "", // Second parallel call has no separate thoughtSignature.
		FunctionCall:     &model.GeminiFunctionCall{ID: "g_id_2", Name: "list_dir"},
	})

	req := model.CodexRequest{
		Input: json.RawMessage(`[
			{"type":"message","role":"user","content":"inspect"},
			{"type":"function_call","call_id":"call_p1","name":"read_file","arguments":"{\"path\":\"a\"}"},
			{"type":"function_call","call_id":"call_p2","name":"list_dir","arguments":"{\"path\":\".\"}"},
			{"type":"function_call_output","call_id":"call_p1","output":"content_a"},
			{"type":"function_call_output","call_id":"call_p2","output":"file_b"}
		]`),
	}

	g, _ := BuildGeminiRequestWithOptions(req, "gemini-4-carbon", true)
	if len(g.Contents) != 3 {
		t.Fatalf("expected 3 turns (user, model, user), got %d: %+v", len(g.Contents), g.Contents)
	}
	modelParts := g.Contents[1].Parts
	if len(modelParts) != 2 || modelParts[0].FunctionCall == nil || modelParts[1].FunctionCall == nil {
		t.Fatalf("parallel functionCalls must both be preserved as FunctionCall, got: %+v", modelParts)
	}
	if modelParts[0].FunctionCall.ID != "" || modelParts[1].FunctionCall.ID != "" {
		t.Fatalf("expected stripCallIDs=true to clear FunctionCall.ID for GCP v1")
	}
	userRespParts := g.Contents[2].Parts
	if len(userRespParts) != 2 || userRespParts[0].FunctionResponse == nil || userRespParts[1].FunctionResponse == nil {
		t.Fatalf("parallel functionResponses must both be preserved, got: %+v", userRespParts)
	}
	if userRespParts[0].FunctionResponse.ID != "" || userRespParts[1].FunctionResponse.ID != "" {
		t.Fatalf("expected stripCallIDs=true to clear FunctionResponse.ID for GCP v1")
	}
}

func TestInterruptedToolCallFallback(t *testing.T) {
	rememberGeminiCall("call_esc", model.GeminiPart{
		ThoughtSignature: "sig_esc",
		FunctionCall:     &model.GeminiFunctionCall{ID: "g_esc", Name: "exec_command"},
	})
	req := model.CodexRequest{
		Input: json.RawMessage(`[
			{"type":"message","role":"user","content":"run tests"},
			{"type":"function_call","call_id":"call_esc","name":"exec_command","arguments":"{\"cmd\":\"go test\"}"},
			{"type":"message","role":"user","content":"stop, do something else"}
		]`),
	}
	g, _ := BuildGeminiRequestWithOptions(req, "gemini-4-carbon", false)
	for _, c := range g.Contents {
		for _, p := range c.Parts {
			if p.FunctionCall != nil {
				t.Fatalf("interrupted/unanswered functionCall must be downgraded to text to avoid 400: %+v", p)
			}
		}
	}
}

func TestThinkingConfigByTargetModelAndIncludeThoughts(t *testing.T) {
	req25 := model.CodexRequest{Model: "auto", ReasoningEffort: "medium"}
	g25, _ := BuildGeminiRequestWithOptions(req25, "gemini-2.5-flash", false)
	tc25, ok := g25.GenerationConfig["thinkingConfig"].(map[string]interface{})
	if !ok || tc25["thinkingBudget"] != 4096 || tc25["includeThoughts"] != true {
		t.Fatalf("expected gemini-2.5-flash thinkingBudget=4096 & includeThoughts=true, got: %+v", tc25)
	}
	if _, hasLevel := tc25["thinkingLevel"]; hasLevel {
		t.Fatalf("gemini-2.5-flash must not receive thinkingLevel")
	}

	req4 := model.CodexRequest{Model: "auto", ReasoningEffort: "high"}
	g4, _ := BuildGeminiRequestWithOptions(req4, "gemini-4-carbon", false)
	tc4, ok := g4.GenerationConfig["thinkingConfig"].(map[string]interface{})
	if !ok || tc4["thinkingLevel"] != "HIGH" || tc4["includeThoughts"] != true {
		t.Fatalf("expected gemini-4-carbon thinkingLevel=HIGH & includeThoughts=true, got: %+v", tc4)
	}

	req15 := model.CodexRequest{Model: "gemini-1.5-pro", ReasoningEffort: "low"}
	g15, _ := BuildGeminiRequestWithOptions(req15, "gemini-1.5-pro", false)
	if _, exists := g15.GenerationConfig["thinkingConfig"]; exists {
		t.Fatalf("gemini-1.5-pro must not receive thinkingConfig")
	}
}

func TestCleanGeminiSchemaAdvanced(t *testing.T) {
	raw := map[string]interface{}{
		"$schema": "http://json-schema.org/draft-07/schema#",
		"$defs": map[string]interface{}{
			"Item": map[string]interface{}{
				"type":                 "object",
				"additionalProperties": false,
				"properties": map[string]interface{}{
					"kind": map[string]interface{}{"const": "file"},
				},
			},
		},
		"type": "object",
		"properties": map[string]interface{}{
			"path": map[string]interface{}{
				"type":   []interface{}{"string", "null"},
				"format": "uri",
			},
			"count": map[string]interface{}{
				"anyOf": []interface{}{
					map[string]interface{}{"type": "integer"},
					map[string]interface{}{"type": "null"},
				},
			},
			"item": map[string]interface{}{
				"$ref": "#/$defs/Item",
			},
		},
	}

	cleaned := cleanGeminiSchema(raw).(map[string]interface{})
	if _, hasDefs := cleaned["$defs"]; hasDefs {
		t.Fatalf("$defs must be stripped")
	}
	props := cleaned["properties"].(map[string]interface{})

	pathProp := props["path"].(map[string]interface{})
	if pathProp["type"] != "string" || pathProp["nullable"] != true {
		t.Fatalf("expected type array [string, null] converted to string + nullable, got: %+v", pathProp)
	}
	if _, hasFormat := pathProp["format"]; hasFormat {
		t.Fatalf("unsupported format 'uri' must be stripped")
	}

	countProp := props["count"].(map[string]interface{})
	if countProp["type"] != "integer" || countProp["nullable"] != true {
		t.Fatalf("expected anyOf [integer, null] collapsed to integer + nullable, got: %+v", countProp)
	}

	itemProp := props["item"].(map[string]interface{})
	itemKind := itemProp["properties"].(map[string]interface{})["kind"].(map[string]interface{})
	if _, hasConst := itemKind["const"]; hasConst || itemKind["enum"] == nil {
		t.Fatalf("expected $ref expanded and const converted to enum, got: %+v", itemProp)
	}
}

func TestResponsesTextFormatAndCustomTool(t *testing.T) {
	req := model.CodexRequest{
		Text: json.RawMessage(`{"format":{"type":"json_schema","name":"out","schema":{"type":"object","properties":{"ok":{"type":"boolean"}}}}}`),
		Tools: []model.OpenAITool{
			{Type: "custom", Function: model.OpenAIFunction{Name: "apply_patch", Description: "Apply patch"}},
			{Type: "function", Function: model.OpenAIFunction{Name: "mcp/read_file"}},
		},
		Input: json.RawMessage(`[
			{"type":"message","role":"user","content":"edit"},
			{"type":"function_call","call_id":"call_img","name":"view_image","arguments":"{}"},
			{"type":"function_call_output","call_id":"call_img","output":[{"type":"input_text","text":"see image"},{"type":"input_image","image_url":"data:image/png;base64,YQ=="}]}
		]`),
	}
	rememberGeminiCall("call_img", model.GeminiPart{
		ThoughtSignature: "sig_img",
		FunctionCall:     &model.GeminiFunctionCall{ID: "g_img", Name: "view_image"},
	})

	g, nameMap := BuildGeminiRequestWithOptions(req, "gemini-4-carbon", false)
	if g.GenerationConfig["responseMimeType"] != "application/json" || g.GenerationConfig["responseSchema"] == nil {
		t.Fatalf("expected text.format mapped to responseMimeType/responseSchema, got: %+v", g.GenerationConfig)
	}
	decls := g.Tools[0].FunctionDeclarations
	if len(decls) != 2 || decls[0].Parameters == nil || decls[0].Parameters["properties"] == nil {
		t.Fatalf("expected custom tool synthesized with input parameter schema, got: %+v", decls)
	}
	if nameMap["mcp_read_file"] != "mcp/read_file" {
		t.Fatalf("expected sanitized name mapping preserved, got: %+v", nameMap)
	}
	lastParts := g.Contents[len(g.Contents)-1].Parts
	if len(lastParts) != 2 || lastParts[0].FunctionResponse == nil || lastParts[1].InlineData["data"] != "YQ==" {
		t.Fatalf("expected functionResponse + inlineData in tool output turn, got: %+v", lastParts)
	}
}

func TestGeminiTokenAccountingAndErrorFinishReason(t *testing.T) {
	rawResp := `{
		"candidates": [{"finishReason":"STOP","content":{"parts":[{"text":"ok"}]}}],
		"usageMetadata": {
			"promptTokenCount": 100,
			"candidatesTokenCount": 20,
			"thoughtsTokenCount": 80
		}
	}`
	res, err := ParseGeminiResponse([]byte(rawResp), "test")
	if err != nil {
		t.Fatal(err)
	}
	if res.OutputTokens != 100 || res.ReasoningTokens != 80 {
		t.Fatalf("expected OutputTokens=100 (20+80) >= ReasoningTokens=80, got OutputTokens=%d ReasoningTokens=%d", res.OutputTokens, res.ReasoningTokens)
	}

	malformedResp := `{"candidates":[{"finishReason":"MALFORMED_FUNCTION_CALL","content":{"parts":[]}}]}`
	if _, err := ParseGeminiResponse([]byte(malformedResp), "test"); err == nil {
		t.Fatalf("expected error on MALFORMED_FUNCTION_CALL in non-stream response")
	}
}

func TestCleanGeminiSchemaPreservesParameterNames(t *testing.T) {
	raw := map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"strict": map[string]interface{}{
				"type":    "boolean",
				"default": false,
			},
			"default": map[string]interface{}{
				"type": "string",
			},
			"definitions": map[string]interface{}{
				"type": "string",
			},
		},
		"required": []string{"strict", "default", "definitions"},
	}
	cleaned := cleanGeminiSchema(raw).(map[string]interface{})
	props := cleaned["properties"].(map[string]interface{})
	for _, key := range []string{"strict", "default", "definitions"} {
		if _, ok := props[key]; !ok {
			t.Fatalf("parameter %q in properties was stripped by schema cleaner", key)
		}
	}
	strictProp := props["strict"].(map[string]interface{})
	if _, hasDefault := strictProp["default"]; hasDefault {
		t.Fatalf("meta-keyword 'default' inside parameter schema should still be stripped")
	}
}

func TestToolChoiceIgnoredWithoutTools(t *testing.T) {
	req := model.CodexRequest{
		Messages:   []model.ChatMessage{{Role: "user", Content: "hi"}},
		ToolChoice: json.RawMessage(`"auto"`),
	}
	g := BuildGeminiRequest(req)
	if g.ToolConfig != nil {
		t.Fatalf("toolConfig must not be set when no functionDeclarations exist: %+v", g.ToolConfig)
	}
}

func TestOrphanToolResultAndCrossProviderIsolation(t *testing.T) {
	rememberGeminiCallWithProvider("call_gcp_1", model.GeminiPart{
		ThoughtSignature: "sig_gcp",
		FunctionCall:     &model.GeminiFunctionCall{ID: "g1", Name: "read_file"},
	}, "gcp")

	orphanReq := model.CodexRequest{
		Messages: []model.ChatMessage{
			{Role: "tool", ToolCallID: "call_gcp_1", Content: "file body"},
			{Role: "user", Content: "next"},
		},
	}
	gOrphan, _ := BuildGeminiRequestForProvider(orphanReq, "gemini-4-carbon", true, "gcp")
	for _, c := range gOrphan.Contents {
		for _, p := range c.Parts {
			if p.FunctionResponse != nil {
				t.Fatalf("orphan tool message must not produce FunctionResponse: %+v", p)
			}
		}
	}

	crossReq := model.CodexRequest{
		Messages: []model.ChatMessage{
			{Role: "user", Content: "read"},
			{Role: "assistant", ToolCalls: []model.OpenAIToolCall{{ID: "call_gcp_1", Type: "function", Function: model.OpenAIFunctionCallDesc{Name: "read_file", Arguments: "{}"}}}},
			{Role: "tool", ToolCallID: "call_gcp_1", Content: "ok"},
		},
	}
	gCross, _ := BuildGeminiRequestForProvider(crossReq, "gemini-2.5-flash", false, "aistudio")
	for _, c := range gCross.Contents {
		for _, p := range c.Parts {
			if p.FunctionCall != nil || p.FunctionResponse != nil {
				t.Fatalf("cross-provider signature must be downgraded to text, got: %+v", p)
			}
		}
	}
}

func TestChatCompletionsMultimodalFileAndAudio(t *testing.T) {
	raw := `{
		"model": "gemini-4-carbon",
		"messages": [{
			"role": "user",
			"content": [
				{"type": "text", "text": "inspect"},
				{"type": "file", "file": {"filename": "doc.pdf", "file_data": "gs://bucket/doc.pdf"}},
				{"type": "input_audio", "input_audio": {"data": "UklGRg==", "format": "wav"}}
			]
		}]
	}`
	var req model.CodexRequest
	if err := json.Unmarshal([]byte(raw), &req); err != nil {
		t.Fatal(err)
	}
	g := BuildGeminiRequest(req)
	parts := g.Contents[0].Parts
	if len(parts) != 3 {
		t.Fatalf("expected 3 parts, got %d: %+v", len(parts), parts)
	}
	if parts[1].FileData["mimeType"] != "application/pdf" || parts[1].FileData["fileUri"] != "gs://bucket/doc.pdf" {
		t.Fatalf("unexpected fileData: %+v", parts[1].FileData)
	}
	if parts[2].InlineData["mimeType"] != "audio/wav" || parts[2].InlineData["data"] != "UklGRg==" {
		t.Fatalf("unexpected audio inlineData: %+v", parts[2].InlineData)
	}
}

func TestThinkingConfigEdgeCases(t *testing.T) {
	g25Pro, _ := BuildGeminiRequestWithOptions(model.CodexRequest{Model: "gemini-2.5-pro", ReasoningEffort: "none"}, "gemini-2.5-pro", false)
	tc25 := g25Pro.GenerationConfig["thinkingConfig"].(map[string]interface{})
	if tc25["thinkingBudget"] == 0 {
		t.Fatalf("gemini-2.5-pro must not receive thinkingBudget=0")
	}

	gGemma, _ := BuildGeminiRequestWithOptions(model.CodexRequest{Model: "gemma-3-27b-it", ReasoningEffort: "medium"}, "gemma-3-27b-it", false)
	if _, exists := gGemma.GenerationConfig["thinkingConfig"]; exists {
		t.Fatalf("gemma model must not receive thinkingConfig")
	}
}

func TestGeminiSafetyAndPromptFeedback(t *testing.T) {
	safetyResp := `{"candidates":[{"finishReason":"SAFETY","content":{"parts":[{"text":"partial"}]}}]}`
	res, err := ParseGeminiResponse([]byte(safetyResp), "gcp")
	if err != nil {
		t.Fatalf("SAFETY should map to content_filter, got err: %v", err)
	}
	if res.FinishReason != "content_filter" {
		t.Fatalf("expected content_filter, got %s", res.FinishReason)
	}

	blockedResp := `{"promptFeedback":{"blockReason":"SAFETY"}}`
	if _, err := ParseGeminiResponse([]byte(blockedResp), "gcp"); err == nil || !strings.Contains(err.Error(), "blocked prompt") {
		t.Fatalf("expected blocked prompt error, got: %v", err)
	}
}

func TestFirstTurnModelAndTrailingDanglingToolCall(t *testing.T) {
	g1 := BuildGeminiRequest(model.CodexRequest{
		Messages: []model.ChatMessage{
			{Role: "system", Content: "sys"},
			{Role: "assistant", Content: "welcome"},
			{Role: "user", Content: "hi"},
		},
	})
	if len(g1.Contents) != 3 || g1.Contents[0].Role != "user" || g1.Contents[1].Role != "model" {
		t.Fatalf("expected leading user turn prepended when len==2, got: %+v", g1.Contents)
	}

	rememberGeminiCallWithOrigin("call_dangling_end", model.GeminiPart{
		ThoughtSignature: "sig_dangling",
		FunctionCall:     &model.GeminiFunctionCall{ID: "g_d", Name: "read_file"},
	}, "gcp", "gemini-4-carbon")
	g2, _ := BuildGeminiRequestForProvider(model.CodexRequest{
		Model: "gemini-4-carbon",
		Messages: []model.ChatMessage{
			{Role: "user", Content: "read"},
			{Role: "assistant", ToolCalls: []model.OpenAIToolCall{{ID: "call_dangling_end", Type: "function", Function: model.OpenAIFunctionCallDesc{Name: "read_file", Arguments: "{}"}}}},
		},
	}, "gemini-4-carbon", true, "gcp")
	for _, c := range g2.Contents {
		for _, p := range c.Parts {
			if p.FunctionCall != nil {
				t.Fatalf("trailing dangling tool_call must be downgraded to text: %+v", p)
			}
		}
	}

	g3, _ := BuildGeminiRequestForProvider(model.CodexRequest{
		Model: "gemini-2.5-pro",
		Messages: []model.ChatMessage{
			{Role: "user", Content: "read"},
			{Role: "assistant", ToolCalls: []model.OpenAIToolCall{{ID: "call_dangling_end", Type: "function", Function: model.OpenAIFunctionCallDesc{Name: "read_file", Arguments: "{}"}}}},
			{Role: "tool", ToolCallID: "call_dangling_end", Content: "ok"},
		},
	}, "gemini-2.5-pro", true, "gcp")
	for _, c := range g3.Contents {
		for _, p := range c.Parts {
			if p.FunctionCall != nil {
				t.Fatalf("same-provider cross-model signature must not be replayed: %+v", p)
			}
		}
	}
}

func TestCleanGeminiSchemaDictObjectNotEmpty(t *testing.T) {
	raw := map[string]interface{}{
		"type":                 "object",
		"additionalProperties": map[string]interface{}{"type": "integer"},
		"required":             []string{"non_existent_field"},
	}
	cleaned := cleanGeminiSchema(raw).(map[string]interface{})
	props, ok := cleaned["properties"].(map[string]interface{})
	if !ok || len(props) == 0 {
		t.Fatalf("object schema without properties must get fallback property to avoid GCP 400: %+v", cleaned)
	}
	valProp := props["_value"].(map[string]interface{})
	if valProp["type"] != "integer" {
		t.Fatalf("expected _value type integer from additionalProperties, got: %+v", valProp)
	}
	if _, hasDanglingReq := cleaned["required"]; hasDanglingReq {
		t.Fatalf("dangling required field not in properties must be pruned: %+v", cleaned)
	}

	gZero := BuildGeminiRequest(model.CodexRequest{
		Messages: []model.ChatMessage{{Role: "user", Content: "ping"}},
		Tools: []model.OpenAITool{{
			Type: "function",
			Function: model.OpenAIFunction{
				Name:       "get_time",
				Parameters: map[string]interface{}{"type": "object", "properties": map[string]interface{}{}},
			},
		}},
	})
	if gZero.Tools[0].FunctionDeclarations[0].Parameters != nil {
		t.Fatalf("zero-arg function should omit parameters instead of injecting dummy _value: %+v", gZero.Tools[0].FunctionDeclarations[0].Parameters)
	}

	gMin, _ := BuildGeminiRequestWithOptions(model.CodexRequest{Model: "gemini-4-carbon", ReasoningEffort: "minimal"}, "gemini-4-carbon", false)
	tcMin := gMin.GenerationConfig["thinkingConfig"].(map[string]interface{})
	if tcMin["thinkingLevel"] != "LOW" {
		t.Fatalf("expected LOW thinkingLevel for non-flash gemini-4-carbon minimal effort, got: %+v", tcMin)
	}

	rememberGeminiCallWithOrigin("call_reused", model.GeminiPart{
		ThoughtSignature: "sig_r",
		FunctionCall:     &model.GeminiFunctionCall{ID: "g_r", Name: "exec"},
	}, "gcp", "gemini-4-carbon")
	gReused, _ := BuildGeminiRequestForProvider(model.CodexRequest{
		Model: "gemini-4-carbon",
		Messages: []model.ChatMessage{
			{Role: "user", Content: "t1"},
			{Role: "assistant", ToolCalls: []model.OpenAIToolCall{{ID: "call_reused", Type: "function", Function: model.OpenAIFunctionCallDesc{Name: "exec", Arguments: "{}"}}}},
			{Role: "tool", ToolCallID: "call_reused", Content: "done"},
			{Role: "user", Content: "t2"},
			{Role: "assistant", ToolCalls: []model.OpenAIToolCall{{ID: "call_reused", Type: "function", Function: model.OpenAIFunctionCallDesc{Name: "exec", Arguments: "{}"}}}},
		},
	}, "gemini-4-carbon", true, "gcp")
	fcCount := 0
	for _, c := range gReused.Contents {
		for _, p := range c.Parts {
			if p.FunctionCall != nil {
				fcCount++
			}
		}
	}
	if fcCount != 1 {
		t.Fatalf("expected only turn-1 paired call kept as FunctionCall (1), got %d: %+v", fcCount, gReused.Contents)
	}
}

func TestOpenAIResponsesAdapterConversionAndStream(t *testing.T) {
	var capturedNonStream map[string]interface{}
	client := &http.Client{Transport: reviewTransport(func(r *http.Request) (*http.Response, error) {
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &capturedNonStream)
		respJSON := `{
			"id": "resp_1",
			"status": "completed",
			"output": [
				{"type": "reasoning", "summary": [{"type": "summary_text", "text": "thinking step"}]},
				{"type": "message", "role": "assistant", "content": [{"type": "output_text", "text": "answer text"}]},
				{"type": "custom_tool_call", "call_id": "call_patch", "name": "apply_patch", "input": "*** Begin Patch"}
			],
			"usage": {
				"input_tokens": 120,
				"output_tokens": 45,
				"input_tokens_details": {"cached_tokens": 80},
				"output_tokens_details": {"reasoning_tokens": 15}
			}
		}`
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(respJSON)), Header: make(http.Header)}, nil
	})}

	req := model.CodexRequest{
		Model:               "gpt-5",
		Client:              "codex",
		TargetProvider:      "openai-resp",
		NoFallback:          true,
		MaxCompletionTokens: 512,
		ReasoningEffort:     "high",
		ResponseFormat:      json.RawMessage(`{"type":"json_object"}`),
		ToolChoice:          json.RawMessage(`{"type":"function","function":{"name":"read_file"}}`),
		Messages: []model.ChatMessage{
			{Role: "user", Content: "check file"},
			{Role: "assistant", ToolCalls: []model.OpenAIToolCall{{ID: "c1", Type: "function", Function: model.OpenAIFunctionCallDesc{Name: "read_file", Arguments: `{"path":"a.go"}`}}}},
			{Role: "tool", ToolCallID: "c1", Content: "package main"},
		},
		Tools: []model.OpenAITool{
			{Type: "function", Function: model.OpenAIFunction{Name: "read_file", Description: "Read file", Parameters: map[string]interface{}{"type": "object", "properties": map[string]interface{}{"path": map[string]interface{}{"type": "string"}}}}},
			{Type: "custom", Function: model.OpenAIFunction{Name: "apply_patch", Description: "Apply patch"}, Format: &model.OpenAICustomToolFormat{Type: "grammar", Syntax: "lark", Definition: "start: patch"}},
		},
	}

	adp := &OpenAIResponsesAdapter{}
	res, err := adp.Execute(context.Background(), client, config.ProviderConfig{Name: "openai-resp", BaseURL: "https://api.openai.com/v1"}, "gpt-5", req)
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}

	for _, forbidden := range []string{"client", "target_provider", "no_fallback", "messages", "max_tokens", "max_completion_tokens", "response_format"} {
		if _, exists := capturedNonStream[forbidden]; exists {
			t.Fatalf("leaked forbidden field %q to Responses API upstream: %+v", forbidden, capturedNonStream)
		}
	}
	if capturedNonStream["max_output_tokens"] != float64(512) {
		t.Fatalf("expected max_output_tokens=512, got %v", capturedNonStream["max_output_tokens"])
	}

	toolsSent, ok := capturedNonStream["tools"].([]interface{})
	if !ok || len(toolsSent) != 2 {
		t.Fatalf("expected 2 tools, got %+v", capturedNonStream["tools"])
	}
	t0 := toolsSent[0].(map[string]interface{})
	if t0["name"] != "read_file" || t0["function"] != nil {
		t.Fatalf("expected flat Responses tool format without nested function object, got %+v", t0)
	}
	t1 := toolsSent[1].(map[string]interface{})
	t1Fmt, _ := t1["format"].(map[string]interface{})
	if t1["type"] != "custom" || t1Fmt == nil || t1Fmt["syntax"] != "lark" || t1Fmt["definition"] != "start: patch" {
		t.Fatalf("expected custom tool format grammar preserved on Responses upstream payload, got %+v", t1)
	}
	tcSent := capturedNonStream["tool_choice"].(map[string]interface{})
	if tcSent["name"] != "read_file" || tcSent["function"] != nil {
		t.Fatalf("expected flat tool_choice {type:function,name:read_file}, got %+v", tcSent)
	}

	inputItems, ok := capturedNonStream["input"].([]interface{})
	if !ok || len(inputItems) != 3 {
		t.Fatalf("expected 3 converted input items, got %+v", capturedNonStream["input"])
	}

	if res.CachedTokens != 80 || res.ReasoningTokens != 15 || res.ReasoningText != "thinking step" || res.Text != "answer text" {
		t.Fatalf("unexpected non-stream result: %+v", res)
	}
	if len(res.ToolCalls) != 1 || res.ToolCalls[0].Function.Name != "apply_patch" || !strings.Contains(res.ToolCalls[0].Function.Arguments, "*** Begin Patch") {
		t.Fatalf("unexpected custom_tool_call conversion: %+v", res.ToolCalls)
	}

	sseBody := strings.Join([]string{
		`event: response.reasoning_summary_text.delta`,
		`data: {"type":"response.reasoning_summary_text.delta","delta":"step 1"}`,
		``,
		`event: response.output_item.added`,
		`data: {"type":"response.output_item.added","item":{"id":"fc_1","call_id":"call_read_1","type":"function_call","name":"read_file","arguments":""}}`,
		``,
		`event: response.function_call_arguments.delta`,
		`data: {"type":"response.function_call_arguments.delta","item_id":"fc_1","delta":"{\"path\":"}`,
		``,
		`event: response.function_call_arguments.delta`,
		`data: {"type":"response.function_call_arguments.delta","item_id":"fc_1","delta":"\"main.go\"}"}`,
		``,
		`event: response.output_item.done`,
		`data: {"type":"response.output_item.done","item":{"id":"fc_1","call_id":"call_read_1","type":"function_call","name":"read_file","arguments":"{\"path\":\"main.go\"}"}}`,
		``,
		`event: response.output_text.delta`,
		`data: {"type":"response.output_text.delta","delta":"Done!"}`,
		``,
		`event: response.completed`,
		`data: {"type":"response.completed","response":{"status":"completed","usage":{"input_tokens":50,"output_tokens":20,"input_tokens_details":{"cached_tokens":30},"output_tokens_details":{"reasoning_tokens":8}}}}`,
		``,
	}, "\n")

	streamClient := &http.Client{Transport: reviewTransport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(sseBody)), Header: make(http.Header)}, nil
	})}

	var streamedText strings.Builder
	var streamedCalls int
	sRes, err := adp.ExecuteStream(context.Background(), streamClient, config.ProviderConfig{Name: "openai-resp"}, "gpt-5", model.CodexRequest{Input: json.RawMessage(`"go"`)}, func(chunk model.StreamChunk) error {
		streamedText.WriteString(chunk.Text)
		streamedCalls += len(chunk.ToolCalls)
		return nil
	})
	if err != nil {
		t.Fatalf("ExecuteStream failed: %v", err)
	}
	if streamedText.String() != "Done!" || sRes.Text != "Done!" {
		t.Fatalf("function call arguments leaked into text! got streamed=%q final=%q", streamedText.String(), sRes.Text)
	}
	if sRes.ReasoningText != "step 1" || streamedCalls != 1 || len(sRes.ToolCalls) != 1 || sRes.ToolCalls[0].Function.Arguments != `{"path":"main.go"}` {
		t.Fatalf("unexpected stream tool/reasoning result: %+v", sRes)
	}
	if sRes.CachedTokens != 30 || sRes.ReasoningTokens != 8 || sRes.FinishReason != "tool_calls" {
		t.Fatalf("unexpected stream usage/finish_reason: %+v", sRes)
	}
}

func TestOpenAICompatibleAdapterCrossProtocolFixes(t *testing.T) {
	pNoTools := buildOpenAIChatPayload("deepseek-chat", model.CodexRequest{
		MaxCompletionTokens: 1024,
		Tools:               []model.OpenAITool{{Type: "web_search"}},
		ToolChoice:          json.RawMessage(`"auto"`),
		Text:                json.RawMessage(`{"format":{"type":"json_schema","name":"math_resp","strict":true,"schema":{"type":"object","properties":{"ans":{"type":"number"}}}}}`),
		Messages:            []model.ChatMessage{{Role: "user", Content: "1+1"}},
	}, true)

	if _, hasTC := pNoTools["tool_choice"]; hasTC {
		t.Fatalf("tool_choice must be omitted when validTools is empty: %+v", pNoTools)
	}
	if pNoTools["max_completion_tokens"] != 1024 {
		t.Fatalf("expected max_completion_tokens=1024, got %v", pNoTools["max_completion_tokens"])
	}
	so, ok := pNoTools["stream_options"].(map[string]interface{})
	if !ok || so["include_usage"] != true {
		t.Fatalf("expected stream_options.include_usage=true, got %+v", pNoTools["stream_options"])
	}
	rf, ok := pNoTools["response_format"].(map[string]interface{})
	if !ok || rf["type"] != "json_schema" {
		t.Fatalf("expected response_format converted from text.format, got %+v", pNoTools["response_format"])
	}

	pCustom := buildOpenAIChatPayload("gpt-4o", model.CodexRequest{
		Tools:      []model.OpenAITool{{Type: "custom", Function: model.OpenAIFunction{Name: "apply_patch"}}},
		ToolChoice: json.RawMessage(`{"type":"auto"}`),
		Messages:   []model.ChatMessage{{Role: "user", Content: "patch"}},
	}, false)
	validTools := pCustom["tools"].([]model.OpenAITool)
	if validTools[0].Function.Parameters == nil {
		t.Fatalf("custom tool should synthesize input schema in OpenAICompatibleAdapter")
	}
	if pCustom["tool_choice"] != "auto" {
		t.Fatalf("expected normalized string tool_choice 'auto', got %+v", pCustom["tool_choice"])
	}

	fileMsg := model.ChatMessage{
		Role: "user",
		Parts: []map[string]interface{}{
			{"type": "input_file", "filename": "doc.pdf", "file_data": "data:application/pdf;base64,JVBERi0xLjQK"},
		},
	}
	rawMsg, err := json.Marshal(fileMsg)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawMsg), "[Attached File:") {
		t.Fatalf("base64 input_file should not be dumped into text prompt: %s", string(rawMsg))
	}
	if !strings.Contains(string(rawMsg), `"type":"file"`) || !strings.Contains(string(rawMsg), `"filename":"doc.pdf"`) {
		t.Fatalf("expected standard OpenAI file content block, got: %s", string(rawMsg))
	}

	toolMsg := model.ChatMessage{
		Role:       "tool",
		ToolCallID: "c1",
		Content:    "screenshot captured",
		Parts:      []map[string]interface{}{{"type": "input_image", "image_url": "data:image/png;base64,iVBOR"}},
	}
	rawTool, _ := json.Marshal(toolMsg)
	if !strings.Contains(string(rawTool), `"content":"screenshot captured"`) {
		t.Fatalf("tool message must preserve string content for OpenAI Chat compatibility, got: %s", string(rawTool))
	}

	adp := &OpenAICompatibleAdapter{}
	cfClient := &http.Client{Transport: reviewTransport(func(r *http.Request) (*http.Response, error) {
		sse := `data: {"choices":[{"delta":{"content":"partial"},"finish_reason":"content_filter"}]}` + "\n\ndata: [DONE]\n\n"
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(sse)), Header: make(http.Header)}, nil
	})}
	cfRes, err := adp.ExecuteStream(context.Background(), cfClient, config.ProviderConfig{Name: "openrouter"}, "gpt-4o", model.CodexRequest{Messages: []model.ChatMessage{{Role: "user", Content: "hi"}}}, nil)
	if err != nil || cfRes.FinishReason != "content_filter" {
		t.Fatalf("expected content_filter finish_reason without error, got res=%+v err=%v", cfRes, err)
	}
}

func TestCleanGeminiSchemaArrayItemsAndAllOf(t *testing.T) {
	rawSchema := map[string]interface{}{
		"allOf": []interface{}{
			map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"tags": map[string]interface{}{"type": "array"},
				},
				"required": []interface{}{"tags"},
			},
			map[string]interface{}{
				"properties": map[string]interface{}{
					"limit": map[string]interface{}{"type": "integer"},
				},
			},
		},
		"if":                    map[string]interface{}{"properties": map[string]interface{}{"limit": map[string]interface{}{"const": 0}}},
		"then":                  map[string]interface{}{},
		"not":                   map[string]interface{}{"type": "null"},
		"unevaluatedProperties": false,
		"dependentRequired":     map[string]interface{}{"limit": []interface{}{"tags"}},
	}

	cleaned := cleanGeminiSchema(rawSchema).(map[string]interface{})
	for _, forbidden := range []string{"allOf", "if", "then", "not", "unevaluatedProperties", "dependentRequired"} {
		if _, exists := cleaned[forbidden]; exists {
			t.Fatalf("unsupported keyword %q was not stripped: %+v", forbidden, cleaned)
		}
	}
	props, ok := cleaned["properties"].(map[string]interface{})
	if !ok || props["tags"] == nil || props["limit"] == nil {
		t.Fatalf("expected merged allOf properties (tags, limit), got: %+v", cleaned)
	}
	tagsMap := props["tags"].(map[string]interface{})
	if tagsMap["items"] == nil {
		t.Fatalf("bare array schema must receive default items to avoid GCP Vertex 400: %+v", tagsMap)
	}
}

func TestMediaDownloadSSRFGuard(t *testing.T) {
	var hits atomic.Int32
	localSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write([]byte("PNGDATA"))
	}))
	defer localSrv.Close()

	blockedURLs := []string{
		localSrv.URL + "/secret.png",
		strings.Replace(localSrv.URL, "127.0.0.1", "localhost", 1) + "/secret.png",
		strings.Replace(localSrv.URL, "127.0.0.1", "localhost.", 1) + "/secret.png",
		strings.Replace(localSrv.URL, "127.0.0.1", "[::ffff:127.0.0.1]", 1) + "/secret.png",
		"http://metadata.google.internal./computeMetadata/v1/",
		"http://169.254.169.254/latest/meta-data/iam/security-credentials/",
		"http://10.0.0.1/internal.png",
		"http://[::1]:8080/loopback.png",
		"file:///etc/passwd",
	}
	for _, u := range blockedURLs {
		part := downloadURLAsInlineData(u)
		if part == nil || part.InlineData != nil || !strings.Contains(part.Text, "[Remote Media:") {
			t.Fatalf("expected SSRF guard to block %s and degrade to text placeholder, got %+v", u, part)
		}
	}
	if hits.Load() != 0 {
		t.Fatalf("SSRF guard failed: local httptest server was hit %d times!", hits.Load())
	}

	if !isSafePublicMediaIP(netip.MustParseAddr("8.8.8.8")) {
		t.Fatal("expected public IP 8.8.8.8 to be allowed")
	}
	if !isSafePublicMediaIP(netip.MustParseAddr("198.18.0.15")) {
		t.Fatal("expected Clash/Surge TUN Fake-IP 198.18.0.15 to be allowed")
	}
	for _, unsafeIP := range []string{"127.0.0.1", "169.254.169.254", "100.64.0.1", "192.168.1.1", "172.16.0.1", "::1", "fe80::1", "fc00::1"} {
		if isSafePublicMediaIP(netip.MustParseAddr(unsafeIP)) {
			t.Fatalf("expected unsafe IP %s to be blocked", unsafeIP)
		}
	}
}

func TestOpenAICompatThoughtSignatureAndParallelCustomTools(t *testing.T) {
	adp := &OpenAICompatibleAdapter{}

	streamClient := &http.Client{Transport: reviewTransport(func(r *http.Request) (*http.Response, error) {
		sse := strings.Join([]string{
			`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_oai_sig_1","type":"function","function":{"name":"apply_patch","arguments":"{\"input\":"},"extra_content":{"google":{"thought_signature":"sig_from_oai_stream"}}}]}}]}`,
			`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"*** Begin Patch\"}"}}]},"finish_reason":"tool_calls"}]}`,
			`data: [DONE]`,
		}, "\n\n") + "\n\n"
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(sse)), Header: make(http.Header)}, nil
	})}

	res, err := adp.ExecuteStream(context.Background(), streamClient, config.ProviderConfig{Name: "openrouter"}, "gemini-3.1-pro", model.CodexRequest{
		Messages: []model.ChatMessage{{Role: "user", Content: "patch it"}},
	}, nil)
	if err != nil || len(res.ToolCalls) != 1 {
		t.Fatalf("ExecuteStream failed: res=%+v err=%v", res, err)
	}
	if saved := recalledGeminiCall("call_oai_sig_1"); saved.ThoughtSignature != "sig_from_oai_stream" {
		t.Fatalf("expected thought_signature persisted from OpenAI-compat stream, got %+v", saved)
	}

	var followUpReq model.CodexRequest
	rawReq := `{
		"model": "gemini-3.1-pro",
		"input": [
			{"role": "user", "content": "patch two files"},
			{"type": "custom_tool_call", "call_id": "call_oai_sig_1", "name": "apply_patch", "input": "*** Begin Patch\n*** End Patch"},
			{"type": "custom_tool_call", "call_id": "call_oai_sig_2", "name": "apply_patch", "input": "*** Begin Patch 2\n*** End Patch"},
			{"type": "custom_tool_call_output", "call_id": "call_oai_sig_1", "output": "Applied 1"},
			{"type": "custom_tool_call_output", "call_id": "call_oai_sig_2", "output": "Applied 2"}
		],
		"tools": [
			{
				"type": "custom",
				"name": "apply_patch",
				"description": "Apply file patches",
				"format": {
					"type": "grammar",
					"syntax": "lark",
					"definition": "start: begin_patch hunk+ end_patch"
				}
			}
		]
	}`
	if err := json.Unmarshal([]byte(rawReq), &followUpReq); err != nil {
		t.Fatal(err)
	}

	payload := buildOpenAIChatPayload("gemini-3.1-pro", followUpReq, false)
	payloadBytes, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	payloadStr := string(payloadBytes)
	if !strings.Contains(payloadStr, `"thought_signature":"sig_from_oai_stream"`) {
		t.Fatalf("expected recalled thought_signature re-attached on Gemini OpenAI-compat payload: %s", payloadStr)
	}
	if !strings.Contains(payloadStr, "start: begin_patch hunk+ end_patch") {
		t.Fatalf("expected custom tool Lark grammar injected into parameter schema description: %s", payloadStr)
	}

	msgs := payload["messages"].([]model.ChatMessage)
	if len(msgs) != 4 || len(msgs[1].ToolCalls) != 2 {
		t.Fatalf("expected consecutive custom_tool_call items merged into 1 assistant message with 2 tool_calls, got len=%d msgs=%+v", len(msgs), msgs)
	}

	// Non-Gemini models must neither inject nor forward Google extra_content.
	nonGemPayload, _ := json.Marshal(buildOpenAIChatPayload("gpt-4o", followUpReq, false))
	if strings.Contains(string(nonGemPayload), "thought_signature") {
		t.Fatalf("non-Gemini target should not receive Google extra_content: %s", string(nonGemPayload))
	}
	echoedReq := model.CodexRequest{
		Messages: []model.ChatMessage{
			{Role: "user", Content: "hi"},
			{
				Role: "assistant",
				ToolCalls: []model.OpenAIToolCall{{
					ID:           "call_echo_1",
					Type:         "function",
					Function:     model.OpenAIFunctionCallDesc{Name: "read_file", Arguments: `{}`},
					ExtraContent: map[string]interface{}{"google": map[string]interface{}{"thought_signature": "sig_echo"}},
				}},
			},
			{Role: "tool", ToolCallID: "call_echo_1", Content: "ok"},
		},
	}
	echoedNonGem, _ := json.Marshal(buildOpenAIChatPayload("gpt-4o", echoedReq, false))
	if strings.Contains(string(echoedNonGem), "extra_content") || strings.Contains(string(echoedNonGem), "thought_signature") {
		t.Fatalf("non-Gemini target must strip client-echoed extra_content: %s", string(echoedNonGem))
	}
}
