package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/open-free-llm-api/lapwing/internal/adapter"
	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/router"
)

func TestGeminiGenerateContentAuthAndEndpoints(t *testing.T) {
	cfg := &config.Config{
		APIKey:          "sk-gw-gemini-secret",
		DefaultModel:    "gemini-2.5-pro",
		ActiveProviders: []string{"gcp"},
		Providers: []config.ProviderConfig{
			{
				Name:      "gcp",
				Type:      "gcp_vertex_ai",
				ProjectID: "proj-1",
				APIKey:    "AQ.gcp-secret",
				Models:    []string{"gemini-2.5-pro"},
			},
		},
	}

	var lastUpstreamPath string
	var lastUpstreamBody map[string]interface{}
	client := &http.Client{Transport: responseTransport(func(r *http.Request) (*http.Response, error) {
		lastUpstreamPath = r.URL.Path
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &lastUpstreamBody)

		if strings.Contains(r.URL.String(), "streamGenerateContent") {
			sse := "data: " + `{"candidates":[{"content":{"role":"model","parts":[{"thought":true,"text":"Thinking step."}]}}]}` + "\n\n" +
				"data: " + `{"candidates":[{"content":{"role":"model","parts":[{"text":"Hello "},{"functionCall":{"id":"call_1","name":"get_weather","args":{"city":"Tokyo"}},"thoughtSignature":"sig_stream_1"}]}}]}` + "\n\n" +
				"data: " + `{"candidates":[{"finishReason":"STOP","content":{"role":"model","parts":[]}}],"usageMetadata":{"promptTokenCount":20,"candidatesTokenCount":12,"thoughtsTokenCount":5,"cachedContentTokenCount":8}}` + "\n\n"
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(sse)), Header: make(http.Header)}, nil
		}

		respJSON := `{"candidates":[{"finishReason":"STOP","content":{"role":"model","parts":[{"thought":true,"text":"Reason plan"},{"text":"Final answer"},{"functionCall":{"id":"fc_99","name":"read_file","args":{"path":"main.go"}},"thoughtSignature":"sig_nonstream_99"}]}}],"usageMetadata":{"promptTokenCount":30,"candidatesTokenCount":15,"thoughtsTokenCount":7,"cachedContentTokenCount":10}}`
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(respJSON)), Header: make(http.Header)}, nil
	})}

	srv := NewServer(cfg, router.NewRouter(cfg, client, nil, adapter.NewRegistry()), nil, client, nil, "")
	handler := srv.Routes()

	payload := `{"systemInstruction":{"parts":[{"text":"Be concise."}]},"contents":[{"role":"user","parts":[{"text":"Hello"}]}]}`

	// 1. Missing or invalid auth returns 401 Gemini error
	wNoAuth := httptest.NewRecorder()
	reqNoAuth := httptest.NewRequest("POST", "/v1beta/models/gemini-2.5-pro:generateContent", strings.NewReader(payload))
	handler.ServeHTTP(wNoAuth, reqNoAuth)
	if wNoAuth.Code != http.StatusUnauthorized || !strings.Contains(wNoAuth.Body.String(), `"UNAUTHENTICATED"`) {
		t.Fatalf("expected 401 UNAUTHENTICATED without key, got %d: %s", wNoAuth.Code, wNoAuth.Body.String())
	}

	wBadQuery := httptest.NewRecorder()
	reqBadQuery := httptest.NewRequest("POST", "/v1beta/models/gemini-2.5-pro:generateContent?key=wrong", strings.NewReader(payload))
	handler.ServeHTTP(wBadQuery, reqBadQuery)
	if wBadQuery.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for wrong ?key=, got %d", wBadQuery.Code)
	}

	// 2. Valid x-goog-api-key header on /v1beta/models/models/gemini-2.5-pro:generateContent (strips models/ prefix)
	wHeader := httptest.NewRecorder()
	reqHeader := httptest.NewRequest("POST", "/v1beta/models/models/gemini-2.5-pro:generateContent", strings.NewReader(payload))
	reqHeader.Header.Set("x-goog-api-key", "sk-gw-gemini-secret")
	reqHeader.Header.Set("User-Agent", "antigravity-cli/1.0")
	handler.ServeHTTP(wHeader, reqHeader)
	if wHeader.Code != http.StatusOK {
		t.Fatalf("expected 200 with x-goog-api-key, got %d: %s", wHeader.Code, wHeader.Body.String())
	}
	if wHeader.Header().Get("X-Provider") != "gcp" || wHeader.Header().Get("X-Gateway-Upstream") != "gcp" {
		t.Fatalf("expected X-Provider and X-Gateway-Upstream headers, got %q / %q", wHeader.Header().Get("X-Provider"), wHeader.Header().Get("X-Gateway-Upstream"))
	}
	if !strings.Contains(lastUpstreamPath, "/models/gemini-2.5-pro:") {
		t.Fatalf("expected models/ prefix stripped for upstream path, got %q", lastUpstreamPath)
	}

	var genResp map[string]interface{}
	if err := json.Unmarshal(wHeader.Body.Bytes(), &genResp); err != nil {
		t.Fatalf("invalid JSON response: %v", err)
	}
	cands := genResp["candidates"].([]interface{})
	cand0 := cands[0].(map[string]interface{})
	if cand0["finishReason"] != "STOP" {
		t.Fatalf("expected finishReason STOP, got %v", cand0["finishReason"])
	}
	parts := cand0["content"].(map[string]interface{})["parts"].([]interface{})
	if len(parts) != 3 {
		t.Fatalf("expected 3 parts (thought + text + functionCall), got %d: %s", len(parts), wHeader.Body.String())
	}
	if parts[0].(map[string]interface{})["thought"] != true || parts[0].(map[string]interface{})["text"] != "Reason plan" {
		t.Fatalf("unexpected thought part: %+v", parts[0])
	}
	if parts[1].(map[string]interface{})["text"] != "Final answer" {
		t.Fatalf("unexpected text part: %+v", parts[1])
	}
	fcPart := parts[2].(map[string]interface{})
	if fcPart["thoughtSignature"] != "sig_nonstream_99" {
		t.Fatalf("expected thoughtSignature preserved on functionCall part, got %+v", fcPart)
	}
	if fc := fcPart["functionCall"].(map[string]interface{}); fc["name"] != "read_file" {
		t.Fatalf("unexpected functionCall: %+v", fc)
	}
	usage := genResp["usageMetadata"].(map[string]interface{})
	if int(usage["promptTokenCount"].(float64)) != 30 ||
		int(usage["candidatesTokenCount"].(float64)) != 15 ||
		int(usage["thoughtsTokenCount"].(float64)) != 7 ||
		int(usage["cachedContentTokenCount"].(float64)) != 10 ||
		int(usage["totalTokenCount"].(float64)) != 52 {
		t.Fatalf("unexpected usageMetadata: %+v", usage)
	}

	// 3. Valid ?key= query param + /v1/models/{model}:generateContent delegation
	wQueryV1 := httptest.NewRecorder()
	reqQueryV1 := httptest.NewRequest("POST", "/v1/models/gemini-2.5-pro:generateContent?key=sk-gw-gemini-secret", strings.NewReader(payload))
	handler.ServeHTTP(wQueryV1, reqQueryV1)
	if wQueryV1.Code != http.StatusOK {
		t.Fatalf("expected 200 on /v1/models/...:generateContent?key=..., got %d: %s", wQueryV1.Code, wQueryV1.Body.String())
	}

	// 4. Streaming :streamGenerateContent?alt=sse
	wStream := httptest.NewRecorder()
	reqStream := httptest.NewRequest("POST", "/v1beta/models/gemini-2.5-pro:streamGenerateContent?alt=sse&key=sk-gw-gemini-secret", strings.NewReader(payload))
	handler.ServeHTTP(wStream, reqStream)
	if wStream.Code != http.StatusOK {
		t.Fatalf("expected 200 on streamGenerateContent?alt=sse, got %d: %s", wStream.Code, wStream.Body.String())
	}
	if ct := wStream.Header().Get("Content-Type"); !strings.Contains(ct, "text/event-stream") {
		t.Fatalf("expected text/event-stream content-type, got %q", ct)
	}
	streamOut := wStream.Body.String()
	for _, want := range []string{
		`"thought":true`,
		`"text":"Thinking step."`,
		`"text":"Hello "`,
		`"name":"get_weather"`,
		`"thoughtSignature":"sig_stream_1"`,
		`"finishReason":"STOP"`,
		`"promptTokenCount":20`,
		`"candidatesTokenCount":12`,
		`"thoughtsTokenCount":5`,
		`"cachedContentTokenCount":8`,
	} {
		if !strings.Contains(streamOut, want) {
			t.Fatalf("stream output missing %s:\n%s", want, streamOut)
		}
	}

	// 5. Streaming :streamGenerateContent without ?alt=sse returns JSON array stream
	wJSONStream := httptest.NewRecorder()
	reqJSONStream := httptest.NewRequest("POST", "/v1/models/gemini-2.5-pro:streamGenerateContent?key=sk-gw-gemini-secret", strings.NewReader(payload))
	handler.ServeHTTP(wJSONStream, reqJSONStream)
	if wJSONStream.Code != http.StatusOK {
		t.Fatalf("expected 200 on JSON array stream, got %d: %s", wJSONStream.Code, wJSONStream.Body.String())
	}
	var jsonChunks []map[string]interface{}
	if err := json.Unmarshal(wJSONStream.Body.Bytes(), &jsonChunks); err != nil || len(jsonChunks) == 0 {
		t.Fatalf("expected valid JSON array stream, err=%v body=%s", err, wJSONStream.Body.String())
	}

	// 6. :countTokens on both /v1beta and /v1
	countBody := `{
		"systemInstruction": {"parts": [{"text": "You are helpful."}]},
		"contents": [
			{"role": "user", "parts": [{"text": "Count these tokens please"}, {"inlineData": {"mimeType": "image/png", "data": "AAAA"}}]}
		],
		"tools": [{"functionDeclarations": [{"name": "search", "description": "web search", "parameters": {"type": "object", "properties": {"q": {"type": "string"}}}}]}]
	}`
	wCount := httptest.NewRecorder()
	reqCount := httptest.NewRequest("POST", "/v1beta/models/gemini-2.5-pro:countTokens", strings.NewReader(countBody))
	reqCount.Header.Set("x-goog-api-key", "sk-gw-gemini-secret")
	handler.ServeHTTP(wCount, reqCount)
	if wCount.Code != http.StatusOK {
		t.Fatalf("expected 200 on :countTokens, got %d: %s", wCount.Code, wCount.Body.String())
	}
	var countResp struct {
		TotalTokens int `json:"totalTokens"`
	}
	if err := json.Unmarshal(wCount.Body.Bytes(), &countResp); err != nil || countResp.TotalTokens < 1600 {
		t.Fatalf("unexpected countTokens response: %s (err=%v)", wCount.Body.String(), err)
	}
}

func TestGeminiGenerateCrossProtocolToOpenAIAndConversions(t *testing.T) {
	cfg := &config.Config{
		DefaultModel:    "gpt-4o",
		ActiveProviders: []string{"openai"},
		Providers: []config.ProviderConfig{
			{
				Name:    "openai",
				Type:    "openai_chat",
				BaseURL: "https://api.openai.com/v1",
				APIKey:  "sk-oai-test",
				Models:  []string{"gpt-4o"},
			},
		},
	}

	var capturedPayload map[string]interface{}
	client := &http.Client{Transport: responseTransport(func(r *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &capturedPayload)

		oaiResp := `{
			"id": "chatcmpl-123",
			"object": "chat.completion",
			"choices": [{
				"index": 0,
				"message": {
					"role": "assistant",
					"content": "Checked weather.",
					"reasoning_content": "Need to verify units",
					"tool_calls": [{
						"id": "call_oai_1",
						"type": "function",
						"function": {"name": "get_weather", "arguments": "{\"city\":\"Paris\"}"}
					}]
				},
				"finish_reason": "length"
			}],
			"usage": {
				"prompt_tokens": 40,
				"completion_tokens": 18,
				"total_tokens": 58,
				"prompt_tokens_details": {"cached_tokens": 5},
				"completion_tokens_details": {"reasoning_tokens": 6}
			}
		}`
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(oaiResp)), Header: make(http.Header)}, nil
	})}

	srv := NewServer(cfg, router.NewRouter(cfg, client, nil, adapter.NewRegistry()), nil, client, nil, "")
	handler := srv.Routes()

	// Send snake_case + camelCase rich Gemini request (system_instruction, inline_data, file_data, function_call, function_response, tool_config, generation_config)
	reqBody := `{
		"system_instruction": {"parts": [{"text": "System prompt"}]},
		"contents": [
			{"role": "user", "parts": [
				{"text": "Look at this"},
				{"inline_data": {"mime_type": "image/png", "data": "iVBORw0KGgo="}},
				{"file_data": {"mime_type": "application/pdf", "file_uri": "gs://bucket/doc.pdf"}}
			]},
			{"role": "model", "parts": [
				{"thought": true, "text": "hidden thought"},
				{"function_call": {"name": "lookup", "args": {"id": 42}}}
			]},
			{"role": "user", "parts": [
				{"function_response": {"name": "lookup", "response": {"result": "found"}}}
			]}
		],
		"tools": [{"function_declarations": [{"name": "get_weather", "description": "Weather", "parameters": {"type": "object", "properties": {"city": {"type": "string"}}}}]}],
		"tool_config": {"function_calling_config": {"mode": "ANY", "allowed_function_names": ["get_weather"]}},
		"generation_config": {
			"temperature": 0.25,
			"top_p": 0.9,
			"max_output_tokens": 512,
			"stop_sequences": ["DONE"],
			"thinking_config": {"thinking_budget": 4096}
		}
	}`

	w := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/v1beta/models/gpt-4o:generateContent", strings.NewReader(reqBody))
	handler.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 for cross-protocol Gemini -> OpenAI, got %d: %s", w.Code, w.Body.String())
	}

	// Verify converted OpenAI upstream payload
	if capturedPayload["model"] != "gpt-4o" {
		t.Fatalf("expected model gpt-4o, got %v", capturedPayload["model"])
	}
	if int(capturedPayload["max_tokens"].(float64)) != 512 && capturedPayload["max_completion_tokens"] == nil {
		t.Fatalf("expected maxOutputTokens mapped to max_tokens/max_completion_tokens: %+v", capturedPayload)
	}
	if capturedPayload["temperature"] != 0.25 || capturedPayload["top_p"] != 0.9 {
		t.Fatalf("unexpected temperature/top_p: %+v", capturedPayload)
	}
	if capturedPayload["reasoning_effort"] != "medium" {
		t.Fatalf("expected thinkingBudget=4096 -> reasoning_effort=medium, got %v", capturedPayload["reasoning_effort"])
	}
	tcObj, ok := capturedPayload["tool_choice"].(map[string]interface{})
	if !ok || tcObj["type"] != "function" {
		t.Fatalf("expected specific tool_choice from allowed_function_names, got %+v", capturedPayload["tool_choice"])
	}
	msgs := capturedPayload["messages"].([]interface{})
	if len(msgs) != 4 {
		t.Fatalf("expected 4 messages (system + user(media) + assistant(tool_call) + tool(result)), got %d: %+v", len(msgs), msgs)
	}
	if msgs[0].(map[string]interface{})["role"] != "system" || msgs[0].(map[string]interface{})["content"] != "System prompt" {
		t.Fatalf("unexpected system message: %+v", msgs[0])
	}
	userContent, ok := msgs[1].(map[string]interface{})["content"].([]interface{})
	if !ok || len(userContent) != 3 {
		t.Fatalf("expected 3 multimodal parts in user message, got %+v", msgs[1])
	}
	assistantTC := msgs[2].(map[string]interface{})["tool_calls"].([]interface{})[0].(map[string]interface{})
	toolMsg := msgs[3].(map[string]interface{})
	if toolMsg["role"] != "tool" || toolMsg["tool_call_id"] != assistantTC["id"] || toolMsg["content"] != "found" {
		t.Fatalf("expected functionResponse paired to functionCall id %v, got %+v", assistantTC["id"], toolMsg)
	}
	if stops, ok := capturedPayload["stop"].([]interface{}); !ok || len(stops) != 1 || stops[0] != "DONE" {
		t.Fatalf("expected stopSequences=[DONE] mapped to stop, got %+v", capturedPayload["stop"])
	}

	// Verify Gemini response mapped from OpenAI response
	var respMap map[string]interface{}
	_ = json.Unmarshal(w.Body.Bytes(), &respMap)
	cand0 := respMap["candidates"].([]interface{})[0].(map[string]interface{})
	if cand0["finishReason"] != "MAX_TOKENS" {
		t.Fatalf("expected finish_reason=length -> MAX_TOKENS, got %v", cand0["finishReason"])
	}
	parts := cand0["content"].(map[string]interface{})["parts"].([]interface{})
	if len(parts) != 3 || parts[0].(map[string]interface{})["thought"] != true || parts[1].(map[string]interface{})["text"] != "Checked weather." {
		t.Fatalf("unexpected Gemini response parts from OpenAI: %+v", parts)
	}
	usage := respMap["usageMetadata"].(map[string]interface{})
	if int(usage["promptTokenCount"].(float64)) != 40 ||
		int(usage["candidatesTokenCount"].(float64)) != 12 ||
		int(usage["thoughtsTokenCount"].(float64)) != 6 ||
		int(usage["cachedContentTokenCount"].(float64)) != 5 {
		t.Fatalf("unexpected usageMetadata from OpenAI: %+v", usage)
	}
}
