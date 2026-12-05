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

func TestAnthropicCachedTokensNotDoubleCountedAndThinkingSignature(t *testing.T) {
	cfg := &config.Config{
		DefaultModel:    "gemini-4-carbon",
		ActiveProviders: []string{"gcp"},
		Providers: []config.ProviderConfig{
			{Name: "gcp", Type: "gcp_vertex_ai", ProjectID: "proj-1", APIKey: "k1", Models: []string{"gemini-4-carbon"}},
		},
	}

	client := &http.Client{Transport: responseTransport(func(r *http.Request) (*http.Response, error) {
		if strings.Contains(r.URL.String(), "streamGenerateContent") {
			sse := "data: " + `{"candidates":[{"content":{"role":"model","parts":[{"thought":true,"text":"deep thought"},{"text":"hello"}]}}],"usageMetadata":{"promptTokenCount":1000,"cachedContentTokenCount":800,"candidatesTokenCount":0}}` + "\n\n" +
				"data: " + `{"candidates":[{"finishReason":"STOP","content":{"role":"model","parts":[]}}],"usageMetadata":{"promptTokenCount":1000,"cachedContentTokenCount":800,"candidatesTokenCount":40,"thoughtsTokenCount":10}}` + "\n\n"
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(sse)), Header: make(http.Header)}, nil
		}
		resp := `{"candidates":[{"finishReason":"STOP","content":{"role":"model","parts":[{"thought":true,"text":"plan"},{"text":"answer"}]}}],"usageMetadata":{"promptTokenCount":1000,"cachedContentTokenCount":800,"candidatesTokenCount":30,"thoughtsTokenCount":20}}`
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(resp)), Header: make(http.Header)}, nil
	})}

	srv := NewServer(cfg, router.NewRouter(cfg, client, nil, adapter.NewRegistry()), nil, client, nil, "")
	handler := srv.Routes()

	// Non-streaming: input_tokens must exclude cached tokens (1000 - 800 = 200), and thinking blocks require a signature.
	wNonStream := httptest.NewRecorder()
	handler.ServeHTTP(wNonStream, httptest.NewRequest("POST", "/v1/messages", strings.NewReader(`{"model":"gemini-4-carbon","max_tokens":256,"messages":[{"role":"user","content":"hi"}]}`)))
	if wNonStream.Code != http.StatusOK {
		t.Fatalf("unexpected status %d: %s", wNonStream.Code, wNonStream.Body.String())
	}
	var msgResp struct {
		Content []map[string]interface{} `json:"content"`
		Usage   struct {
			InputTokens          int `json:"input_tokens"`
			OutputTokens         int `json:"output_tokens"`
			CacheReadInputTokens int `json:"cache_read_input_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(wNonStream.Body.Bytes(), &msgResp); err != nil {
		t.Fatal(err)
	}
	if msgResp.Usage.InputTokens != 200 || msgResp.Usage.CacheReadInputTokens != 800 || msgResp.Usage.OutputTokens != 50 {
		t.Fatalf("expected uncached input_tokens=200 & cache_read=800 & output=50, got: %+v", msgResp.Usage)
	}
	sig, _ := msgResp.Content[0]["signature"].(string)
	if msgResp.Content[0]["type"] != "thinking" || sig == "" {
		t.Fatalf("expected non-empty signature on thinking block, got: %+v", msgResp.Content[0])
	}

	// Streaming: neither message_start nor message_delta may double-count cached tokens, and signature_delta must be emitted.
	wStream := httptest.NewRecorder()
	handler.ServeHTTP(wStream, httptest.NewRequest("POST", "/v1/messages", strings.NewReader(`{"model":"gemini-4-carbon","stream":true,"max_tokens":256,"messages":[{"role":"user","content":"hi"}]}`)))
	sseBody := wStream.Body.String()
	if !strings.Contains(sseBody, `"type":"signature_delta"`) {
		t.Fatalf("expected signature_delta in Anthropic stream:\n%s", sseBody)
	}
	if strings.Contains(sseBody, `"input_tokens":1000`) {
		t.Fatalf("cached tokens were double-counted in stream input_tokens:\n%s", sseBody)
	}
	if !strings.Contains(sseBody, `"input_tokens":200`) || !strings.Contains(sseBody, `"cache_read_input_tokens":800`) {
		t.Fatalf("expected input_tokens:200 and cache_read_input_tokens:800 in stream:\n%s", sseBody)
	}
}

func TestAnthropicMultimodalToolResultAndPlainTextDocument(t *testing.T) {
	cfg := &config.Config{
		DefaultModel:    "gemini-4-carbon",
		ActiveProviders: []string{"studio"},
		Providers: []config.ProviderConfig{
			{Name: "studio", Type: "google_ai_studio", APIKey: "k1", Models: []string{"gemini-4-carbon"}},
		},
	}

	var capturedGeminiReq map[string]interface{}
	client := &http.Client{Transport: responseTransport(func(r *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &capturedGeminiReq)
		// Round 1 returns a signed tool call so round 2 can pair a native FunctionResponse.
		if strings.Contains(string(raw), `"TRIGGER_TOOL"`) {
			resp := `{"candidates":[{"finishReason":"STOP","content":{"role":"model","parts":[{"functionCall":{"name":"take_screenshot","args":{}},"thoughtSignature":"sig_shot_1"}]}}]}`
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(resp)), Header: make(http.Header)}, nil
		}
		resp := `{"candidates":[{"finishReason":"STOP","content":{"role":"model","parts":[{"text":"saw screenshot and doc"}]}}]}`
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(resp)), Header: make(http.Header)}, nil
	})}

	srv := NewServer(cfg, router.NewRouter(cfg, client, nil, adapter.NewRegistry()), nil, client, nil, "")
	handler := srv.Routes()

	w1 := httptest.NewRecorder()
	handler.ServeHTTP(w1, httptest.NewRequest("POST", "/v1/messages", strings.NewReader(`{
		"model":"gemini-4-carbon",
		"max_tokens":256,
		"tools":[{"name":"take_screenshot","input_schema":{"type":"object","properties":{}}}],
		"messages":[{"role":"user","content":"TRIGGER_TOOL"}]
	}`)))
	var r1 struct {
		Content []struct {
			Type string `json:"type"`
			ID   string `json:"id"`
		} `json:"content"`
	}
	if err := json.Unmarshal(w1.Body.Bytes(), &r1); err != nil || len(r1.Content) == 0 {
		t.Fatalf("round 1 failed: %s", w1.Body.String())
	}
	toolID := r1.Content[0].ID

	round2 := `{
		"model":"gemini-4-carbon",
		"max_tokens":256,
		"messages":[
			{"role":"user","content":[{"type":"document","title":"readme.txt","source":{"type":"text","media_type":"text/plain","data":"PLAIN_DOC_BODY"}}]},
			{"role":"assistant","content":[{"type":"thinking","thinking":"interrupted thought","signature":"sig"}]},
			{"role":"user","content":"take screenshot"},
			{"role":"assistant","content":[{"type":"tool_use","id":"` + toolID + `","name":"take_screenshot","input":{}}]},
			{"role":"user","content":[{
				"type":"tool_result",
				"tool_use_id":"` + toolID + `",
				"content":[
					{"type":"text","text":"Screenshot captured"},
					{"type":"image","source":{"type":"base64","media_type":"image/png","data":"iVBORw0KGgo="}}
				]
			}]}
		]
	}`
	w2 := httptest.NewRecorder()
	handler.ServeHTTP(w2, httptest.NewRequest("POST", "/v1/messages", strings.NewReader(round2)))
	if w2.Code != http.StatusOK {
		t.Fatalf("round 2 failed (%d): %s", w2.Code, w2.Body.String())
	}

	rawSentBytes, _ := json.Marshal(capturedGeminiReq)
	rawSent := string(rawSentBytes)
	if !strings.Contains(rawSent, "PLAIN_DOC_BODY") {
		t.Fatalf("plain-text Anthropic document block was dropped: %s", rawSent)
	}
	// Images must be sent as inlineData rather than JSON-encoded inside FunctionResponse.response.result.
	if strings.Contains(rawSent, `"media_type":"image/png"`) {
		t.Fatalf("tool_result base64 image was dumped as raw JSON string into text result: %s", rawSent)
	}
	if !strings.Contains(rawSent, `"inlineData":{"data":"iVBORw0KGgo=","mimeType":"image/png"}`) {
		t.Fatalf("expected tool_result image converted to Gemini inlineData, got: %s", rawSent)
	}
}

func TestResponsesStreamInterleavedMessageToolAndReasoningOrder(t *testing.T) {
	// Interleaved stream: Reasoning 1 -> Text 1 -> ToolCall 1 -> Reasoning 2 -> Text 2.
	streamBody := strings.Join([]string{
		`data: {"candidates":[{"content":{"parts":[{"thought":true,"text":"thought-1"}]}}]}`,
		`data: {"candidates":[{"content":{"parts":[{"text":"preamble text"}]}}]}`,
		`data: {"candidates":[{"content":{"parts":[{"functionCall":{"name":"read_file","args":{"path":"a.go"}}}]}}]}`,
		`data: {"candidates":[{"content":{"parts":[{"thought":true,"text":"thought-2"}]}}]}`,
		`data: {"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":"final answer"}]}}]}`,
	}, "\n\n") + "\n\n"

	cfg := &config.Config{
		ActiveProviders: []string{"studio"},
		Providers:       []config.ProviderConfig{{Name: "studio", Type: "google_ai_studio", APIKey: "k", Models: []string{"gemini-4-carbon"}}},
	}
	client := &http.Client{Transport: responseTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(streamBody)), Header: make(http.Header)}, nil
	})}
	srv := NewServer(cfg, router.NewRouter(cfg, client, nil, adapter.NewRegistry()), nil, client, nil, "")
	w := httptest.NewRecorder()
	srv.Routes().ServeHTTP(w, httptest.NewRequest("POST", "/v1/responses", strings.NewReader(`{"model":"gemini-4-carbon","input":"go","stream":true}`)))

	openItemID := ""
	seenIDs := map[string]bool{}
	var completedOut []interface{}

	for _, line := range strings.Split(w.Body.String(), "\n") {
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var ev map[string]interface{}
		if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &ev); err != nil {
			t.Fatal(err)
		}
		switch ev["type"] {
		case "response.output_item.added":
			if openItemID != "" {
				t.Fatalf("opened new item while previous item %q was not yet closed!\n%s", openItemID, w.Body.String())
			}
			it := ev["item"].(map[string]interface{})
			id := it["id"].(string)
			if seenIDs[id] {
				t.Fatalf("duplicate output item id %q!\n%s", id, w.Body.String())
			}
			seenIDs[id] = true
			openItemID = id
		case "response.output_item.done":
			it := ev["item"].(map[string]interface{})
			id := it["id"].(string)
			if id != openItemID {
				t.Fatalf("closed item %q did not match currently open item %q", id, openItemID)
			}
			openItemID = ""
		case "response.completed":
			completedOut = ev["response"].(map[string]interface{})["output"].([]interface{})
		}
	}

	if len(completedOut) != 5 {
		t.Fatalf("expected 5 sequential output items, got %d: %+v", len(completedOut), completedOut)
	}
	r2Summary := completedOut[3].(map[string]interface{})["summary"].([]interface{})[0].(map[string]interface{})["text"].(string)
	if r2Summary != "thought-2" {
		t.Fatalf("expected second reasoning item text 'thought-2' without duplicating first, got %q", r2Summary)
	}
}

func TestExplicitStreamFalseNotOverriddenByAcceptHeader(t *testing.T) {
	cfg := &config.Config{
		ActiveProviders: []string{"studio"},
		Providers:       []config.ProviderConfig{{Name: "studio", Type: "google_ai_studio", APIKey: "k", Models: []string{"gemini-4-carbon"}}},
	}
	client := &http.Client{Transport: responseTransport(func(r *http.Request) (*http.Response, error) {
		if strings.Contains(r.URL.String(), "streamGenerateContent") {
			sse := `data: {"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":"sse-ok"}]}}]}` + "\n\n"
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(sse)), Header: make(http.Header)}, nil
		}
		body := `{"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":"json-ok"}]}}]}`
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
	})}
	srv := NewServer(cfg, router.NewRouter(cfg, client, nil, adapter.NewRegistry()), nil, client, nil, "")
	handler := srv.Routes()

	// Explicit stream:false must return JSON even when Accept includes text/event-stream.
	for _, path := range []string{"/v1/responses", "/v1/chat/completions"} {
		w := httptest.NewRecorder()
		payload := `{"model":"gemini-4-carbon","input":"hi","messages":[{"role":"user","content":"hi"}],"stream":false}`
		req := httptest.NewRequest("POST", path, strings.NewReader(payload))
		req.Header.Set("Accept", "application/json, text/event-stream")
		handler.ServeHTTP(w, req)
		if ct := w.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
			t.Fatalf("%s with stream:false returned Content-Type %q instead of application/json", path, ct)
		}
	}

	// Omitted stream with mixed Accept defaults to JSON.
	wMixed := httptest.NewRecorder()
	reqMixed := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"gemini-4-carbon","messages":[{"role":"user","content":"hi"}]}`))
	reqMixed.Header.Set("Accept", "application/json, text/event-stream")
	handler.ServeHTTP(wMixed, reqMixed)
	if ct := wMixed.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
		t.Fatalf("mixed Accept without stream:true should return JSON, got %q", ct)
	}

	// Omitted stream with explicit Accept: text/event-stream streams SSE.
	wPureSSE := httptest.NewRecorder()
	reqPureSSE := httptest.NewRequest("POST", "/v1/responses", strings.NewReader(`{"model":"gemini-4-carbon","input":"hi"}`))
	reqPureSSE.Header.Set("Accept", "text/event-stream")
	handler.ServeHTTP(wPureSSE, reqPureSSE)
	if ct := wPureSSE.Header().Get("Content-Type"); !strings.Contains(ct, "text/event-stream") {
		t.Fatalf("pure Accept: text/event-stream should stream SSE, got %q", ct)
	}
}

func TestServerAPIFetchModelsAnthropicErrorHandling(t *testing.T) {
	cfg := &config.Config{}

	// Upstream 5xx must return 502 instead of a fabricated 200 list.
	client500 := &http.Client{Transport: responseTransport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: 502,
			Body:       io.NopCloser(strings.NewReader("upstream cloudflare error")),
			Header:     make(http.Header),
		}, nil
	})}
	srv500 := NewServer(cfg, router.NewRouter(cfg, client500, nil, adapter.NewRegistry()), nil, client500, nil, "")
	handler500 := srv500.Routes()

	w500 := httptest.NewRecorder()
	req500 := httptest.NewRequest("POST", "/api/providers/fetch-models", strings.NewReader(`{"type":"anthropic","base_url":"https://api.anthropic.com","api_key":"sk-ant-test"}`))
	req500.RemoteAddr = "127.0.0.1:54321"
	handler500.ServeHTTP(w500, req500)
	if w500.Code != http.StatusBadGateway {
		t.Fatalf("expected HTTP 502 Bad Gateway on upstream error, got %d: %s", w500.Code, w500.Body.String())
	}

	// Upstream 404 must return 502 rather than falling back to a hardcoded Claude model list.
	client404 := &http.Client{Transport: responseTransport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: 404,
			Body:       io.NopCloser(strings.NewReader("not found")),
			Header:     make(http.Header),
		}, nil
	})}
	srv404 := NewServer(cfg, router.NewRouter(cfg, client404, nil, adapter.NewRegistry()), nil, client404, nil, "")
	handler404 := srv404.Routes()

	w404 := httptest.NewRecorder()
	req404 := httptest.NewRequest("POST", "/api/providers/fetch-models", strings.NewReader(`{"type":"anthropic","base_url":"https://api.anthropic.com","api_key":"sk-ant-test"}`))
	req404.RemoteAddr = "127.0.0.1:54321"
	handler404.ServeHTTP(w404, req404)
	if w404.Code != http.StatusBadGateway {
		t.Fatalf("expected HTTP 502 on 404 upstream error (no hardcoded fallback), got %d: %s", w404.Code, w404.Body.String())
	}
}

func TestResponsesStreamPreservesUnstreamedTextWithToolCalls(t *testing.T) {
	cfg := &config.Config{
		ActiveProviders: []string{"test_prov"},
		Providers: []config.ProviderConfig{
			{Name: "test_prov", Type: "openai_compatible", BaseURL: "http://upstream", APIKey: "k", Models: []string{"test-m"}},
		},
	}
	sse := strings.Join([]string{
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","function":{"name":"calc","arguments":"{\"x\":1}"}}]}}]}`,
		`data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
		`data: [DONE]`,
		``,
	}, "\n")

	client := &http.Client{Transport: responseTransport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(sse)), Header: make(http.Header)}, nil
	})}

	srv := NewServer(cfg, router.NewRouter(cfg, client, nil, adapter.NewRegistry()), nil, client, nil, "")
	handler := srv.Routes()

	w := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/v1/responses", strings.NewReader(`{"model":"test-m","input":"calculate it","stream":true}`))
	req.Header.Set("Accept", "text/event-stream")
	handler.ServeHTTP(w, req)

	body := w.Body.String()
	if !strings.Contains(body, `"type":"function_call"`) {
		t.Fatalf("expected function_call in responses stream output, got:\n%s", body)
	}
	if !strings.Contains(body, `"response.completed"`) {
		t.Fatalf("expected response.completed in stream output, got:\n%s", body)
	}
}
