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

type responseTransport func(*http.Request) (*http.Response, error)

func (f responseTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestResponsesToolFragmentsAndTruncation(t *testing.T) {
	for _, complete := range []bool{true, false} {
		body := "data: " + `{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1","function":{"name":"read","arguments":"{"}}]}}]}` + "\n\n" +
			"data: " + `{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"}"}}]}}]}` + "\n\n"
		if complete {
			body += "data: [DONE]\n\n"
		}
		cfg := &config.Config{ActiveProviders: []string{"test"}, Providers: []config.ProviderConfig{{Name: "test", Type: "openai_compatible", Models: []string{"test"}}}}
		client := &http.Client{Transport: responseTransport(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
		})}
		r := router.NewRouter(cfg, client, nil, adapter.NewRegistry())
		s := NewServer(cfg, r, nil, client, nil, "")
		w := httptest.NewRecorder()
		s.Routes().ServeHTTP(w, httptest.NewRequest("POST", "/v1/responses", strings.NewReader(`{"model":"test","input":"hello","stream":true}`)))
		calls := 0
		completed := false
		failed := false
		for _, line := range strings.Split(w.Body.String(), "\n") {
			if !strings.HasPrefix(line, "data: ") {
				continue
			}
			var e map[string]interface{}
			if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &e); err != nil {
				t.Fatal(err)
			}
			switch e["type"] {
			case "response.function_call_arguments.done":
				calls++
				if e["arguments"] != "{}" || e["item_id"] != "fc_c1" {
					t.Fatalf("bad call: %v", e)
				}
			case "response.completed":
				completed = true
			case "response.failed":
				failed = true
			}
		}
		if complete && (calls != 1 || !completed || failed) {
			t.Fatalf("complete: %s", w.Body.String())
		}
		if !complete && (calls != 0 || completed || !failed) {
			t.Fatalf("truncated: %s", w.Body.String())
		}
	}
}

func TestResponsesToolBeforeTextIndexes(t *testing.T) {
	body := "data: " + `{"candidates":[{"content":{"parts":[{"functionCall":{"name":"read","args":{}}}]}}]}` + "\n\n" +
		"data: " + `{"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":"done"}]}}]}` + "\n\n"
	cfg := &config.Config{ActiveProviders: []string{"test"}, Providers: []config.ProviderConfig{{Name: "test", Type: "google_ai_studio", Models: []string{"test"}}}}
	client := &http.Client{Transport: responseTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
	})}
	s := NewServer(cfg, router.NewRouter(cfg, client, nil, adapter.NewRegistry()), nil, client, nil, "")
	w := httptest.NewRecorder()
	s.Routes().ServeHTTP(w, httptest.NewRequest("POST", "/v1/responses", strings.NewReader(`{"model":"test","input":"hello","stream":true}`)))
	indexes := map[string]float64{}
	completed := false
	for _, line := range strings.Split(w.Body.String(), "\n") {
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var e map[string]interface{}
		if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &e); err != nil {
			t.Fatal(err)
		}
		if e["type"] == "response.output_item.added" {
			item := e["item"].(map[string]interface{})
			indexes[item["id"].(string)] = e["output_index"].(float64)
		}
		if id, ok := e["item_id"].(string); ok {
			if e["output_index"] != indexes[id] {
				t.Fatalf("index mismatch: %v", e)
			}
		}
		if e["type"] == "response.completed" {
			completed = true
			out := e["response"].(map[string]interface{})["output"].([]interface{})
			for i, item := range out {
				id := item.(map[string]interface{})["id"].(string)
				if indexes[id] != float64(i) {
					t.Fatalf("final index mismatch: %v", out)
				}
			}
		}
	}
	if !completed {
		t.Fatal(w.Body.String())
	}
}

func TestResponsesFallbackRedactsSecret(t *testing.T) {
	cfg := &config.Config{ActiveProviders: []string{"first", "second"}, Providers: []config.ProviderConfig{
		{Name: "first", Type: "openai_compatible", Models: []string{"test"}},
		{Name: "second", Type: "openai_compatible", Models: []string{"backup"}, APIKey: "private-key"},
	}}
	client := &http.Client{Transport: responseTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 400, Body: io.NopCloser(strings.NewReader("failure private-key")), Header: make(http.Header)}, nil
	})}
	s := NewServer(cfg, router.NewRouter(cfg, client, nil, adapter.NewRegistry()), nil, client, nil, "")
	w := httptest.NewRecorder()
	s.Routes().ServeHTTP(w, httptest.NewRequest("POST", "/v1/responses", strings.NewReader(`{"model":"test","input":"hello","stream":true}`)))
	if w.Code != http.StatusBadRequest || strings.Contains(w.Body.String(), "private-key") || !strings.Contains(w.Body.String(), "invalid_request") {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
}

func TestResponsesReasoningOutputAndIncomplete(t *testing.T) {
	streamBody := "data: " + `{"candidates":[{"content":{"parts":[{"thought":true,"text":"thinking deeply..."}]}}]}` + "\n\n" +
		"data: " + `{"candidates":[{"finishReason":"MAX_TOKENS","content":{"parts":[{"text":"final partial answer"}]}}]}` + "\n\n"
	cfg := &config.Config{ActiveProviders: []string{"test"}, Providers: []config.ProviderConfig{{Name: "test", Type: "google_ai_studio", Models: []string{"test"}}}}
	client := &http.Client{Transport: responseTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(streamBody)), Header: make(http.Header)}, nil
	})}
	s := NewServer(cfg, router.NewRouter(cfg, client, nil, adapter.NewRegistry()), nil, client, nil, "")
	w := httptest.NewRecorder()
	s.Routes().ServeHTTP(w, httptest.NewRequest("POST", "/v1/responses", strings.NewReader(`{"model":"test","input":"hello","stream":true}`)))

	hasReasoningDelta := false
	hasIncompleteEvent := false
	var finalOutputs []interface{}

	for _, line := range strings.Split(w.Body.String(), "\n") {
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var e map[string]interface{}
		if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &e); err != nil {
			continue
		}
		if e["type"] == "response.reasoning_summary_text.delta" {
			hasReasoningDelta = true
		}
		if e["type"] == "response.incomplete" {
			hasIncompleteEvent = true
			if respMap, ok := e["response"].(map[string]interface{}); ok {
				finalOutputs, _ = respMap["output"].([]interface{})
			}
		}
	}

	if !hasReasoningDelta {
		t.Fatalf("expected response.reasoning_summary_text.delta in stream: %s", w.Body.String())
	}
	if !hasIncompleteEvent {
		t.Fatalf("expected event: response.incomplete on MAX_TOKENS: %s", w.Body.String())
	}
	if len(finalOutputs) < 2 {
		t.Fatalf("expected both reasoning item and message item in finalOutputs, got %v", finalOutputs)
	}
	firstItem := finalOutputs[0].(map[string]interface{})
	if firstItem["type"] != "reasoning" {
		t.Fatalf("expected first item to be type: reasoning, got %v", firstItem["type"])
	}

	nonStreamBody := `{"candidates":[{"finishReason":"STOP","content":{"parts":[{"thought":true,"text":"solves it internally"},{"text":"42"}]}}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":5}}`
	client2 := &http.Client{Transport: responseTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(nonStreamBody)), Header: make(http.Header)}, nil
	})}
	s2 := NewServer(cfg, router.NewRouter(cfg, client2, nil, adapter.NewRegistry()), nil, client2, nil, "")
	w2 := httptest.NewRecorder()
	s2.Routes().ServeHTTP(w2, httptest.NewRequest("POST", "/v1/responses", strings.NewReader(`{"model":"test","input":"what is the meaning of life","stream":false}`)))

	var nonStreamResp map[string]interface{}
	if err := json.Unmarshal(w2.Body.Bytes(), &nonStreamResp); err != nil {
		t.Fatal(err)
	}
	outputs := nonStreamResp["output"].([]interface{})
	if len(outputs) < 2 {
		t.Fatalf("expected reasoning and message in non-streaming output, got %v", outputs)
	}
	if outputs[0].(map[string]interface{})["type"] != "reasoning" {
		t.Fatalf("expected first item to be reasoning, got %v", outputs[0])
	}
}

func TestResponsesStreamReasoningOrderAndOutputIndexes(t *testing.T) {
	streamBody := "data: " + `{"candidates":[{"content":{"parts":[{"thought":true,"text":"plan step 1"}]}}]}` + "\n\n" +
		"data: " + `{"candidates":[{"content":{"parts":[{"functionCall":{"name":"read","args":{}}}]}}]}` + "\n\n" +
		"data: " + `{"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":"all done"}]}}]}` + "\n\n"
	cfg := &config.Config{ActiveProviders: []string{"test"}, Providers: []config.ProviderConfig{{Name: "test", Type: "google_ai_studio", Models: []string{"test"}}}}
	client := &http.Client{Transport: responseTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(streamBody)), Header: make(http.Header)}, nil
	})}
	s := NewServer(cfg, router.NewRouter(cfg, client, nil, adapter.NewRegistry()), nil, client, nil, "")
	w := httptest.NewRecorder()
	s.Routes().ServeHTTP(w, httptest.NewRequest("POST", "/v1/responses", strings.NewReader(`{"model":"test","input":"hello","stream":true}`)))

	indexes := map[string]float64{}
	hasInProgressResp := false
	hasReasoningPartAdded := false
	completed := false
	for _, line := range strings.Split(w.Body.String(), "\n") {
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var e map[string]interface{}
		if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &e); err != nil {
			t.Fatal(err)
		}
		switch e["type"] {
		case "response.in_progress":
			if _, ok := e["response"].(map[string]interface{}); ok {
				hasInProgressResp = true
			}
		case "response.reasoning_summary_part.added":
			hasReasoningPartAdded = true
		case "response.output_item.added":
			item := e["item"].(map[string]interface{})
			indexes[item["id"].(string)] = e["output_index"].(float64)
		case "response.completed":
			completed = true
			out := e["response"].(map[string]interface{})["output"].([]interface{})
			if len(out) != 3 {
				t.Fatalf("expected 3 output items (reasoning, function_call, message), got %d", len(out))
			}
			for i, item := range out {
				id := item.(map[string]interface{})["id"].(string)
				if indexes[id] != float64(i) {
					t.Fatalf("output_index mismatch for item %s: streamed=%v final=%d", id, indexes[id], i)
				}
			}
		}
	}
	if !hasInProgressResp || !hasReasoningPartAdded || !completed {
		t.Fatalf("missing required SSE lifecycle events: in_progress=%v reasoning_part=%v completed=%v", hasInProgressResp, hasReasoningPartAdded, completed)
	}
}

func TestResponsesStreamEmptyOutputAndErrorCodes(t *testing.T) {
	emptyStream := "data: " + `{"candidates":[{"finishReason":"STOP","content":{"parts":[]}}]}` + "\n\n"
	cfg := &config.Config{ActiveProviders: []string{"test"}, Providers: []config.ProviderConfig{{Name: "test", Type: "google_ai_studio", Models: []string{"test"}}}}
	client := &http.Client{Transport: responseTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(emptyStream)), Header: make(http.Header)}, nil
	})}
	s := NewServer(cfg, router.NewRouter(cfg, client, nil, adapter.NewRegistry()), nil, client, nil, "")
	w := httptest.NewRecorder()
	s.Routes().ServeHTTP(w, httptest.NewRequest("POST", "/v1/responses", strings.NewReader(`{"model":"test","input":"hello","stream":true}`)))
	if strings.Contains(w.Body.String(), `"output":null`) {
		t.Fatalf("empty output must serialize as [], not null: %s", w.Body.String())
	}

	client429 := &http.Client{Transport: responseTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 429, Body: io.NopCloser(strings.NewReader(`{"error":{"message":"RESOURCE_EXHAUSTED"}}`)), Header: make(http.Header)}, nil
	})}
	s429 := NewServer(cfg, router.NewRouter(cfg, client429, nil, adapter.NewRegistry()), nil, client429, nil, "")

	wNonStream := httptest.NewRecorder()
	s429.Routes().ServeHTTP(wNonStream, httptest.NewRequest("POST", "/v1/responses", strings.NewReader(`{"model":"test","input":"hello","stream":false}`)))
	if wNonStream.Code != http.StatusTooManyRequests || !strings.Contains(wNonStream.Body.String(), `"rate_limit_exceeded"`) {
		t.Fatalf("expected HTTP 429 with rate_limit_exceeded, got %d: %s", wNonStream.Code, wNonStream.Body.String())
	}

	wStream := httptest.NewRecorder()
	s429.Routes().ServeHTTP(wStream, httptest.NewRequest("POST", "/v1/responses", strings.NewReader(`{"model":"test","input":"hello","stream":true}`)))
	if wStream.Code != http.StatusTooManyRequests || !strings.Contains(wStream.Body.String(), `"rate_limit_exceeded"`) {
		t.Fatalf("expected stream HTTP 429 with rate_limit_exceeded, got %d: %s", wStream.Code, wStream.Body.String())
	}
}

func TestResponsesCustomToolCall(t *testing.T) {
	nonStreamBody := `{"candidates":[{"finishReason":"STOP","content":{"parts":[{"functionCall":{"name":"apply_patch","args":{"input":"*** Begin Patch\n*** End Patch"}}}]}}]}`
	cfg := &config.Config{ActiveProviders: []string{"test"}, Providers: []config.ProviderConfig{{Name: "test", Type: "google_ai_studio", Models: []string{"test"}}}}
	client := &http.Client{Transport: responseTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(nonStreamBody)), Header: make(http.Header)}, nil
	})}
	s := NewServer(cfg, router.NewRouter(cfg, client, nil, adapter.NewRegistry()), nil, client, nil, "")
	w := httptest.NewRecorder()
	s.Routes().ServeHTTP(w, httptest.NewRequest("POST", "/v1/responses", strings.NewReader(`{"model":"test","input":"patch","tools":[{"type":"custom","name":"apply_patch"}],"stream":false}`)))
	if w.Code != http.StatusOK {
		t.Fatalf("unexpected status: %d %s", w.Code, w.Body.String())
	}
	var resp map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	out := resp["output"].([]interface{})
	if len(out) != 1 || out[0].(map[string]interface{})["type"] != "custom_tool_call" {
		t.Fatalf("expected custom_tool_call output, got: %+v", out)
	}
}
