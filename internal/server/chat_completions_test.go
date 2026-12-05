package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-free-llm-api/lapwing/internal/adapter"
	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/metrics"
	"github.com/open-free-llm-api/lapwing/internal/model"
	"github.com/open-free-llm-api/lapwing/internal/router"
)

func TestChatCompletions_GCPAndAIStudio(t *testing.T) {
	cfg := &config.Config{
		ActiveProviders: []string{"gcp", "aistudio"},
		Providers: []config.ProviderConfig{
			{Name: "gcp", Type: "gcp_vertex_ai", ProjectID: "proj-1", APIKey: "gcp-key", Models: []string{"gemini-4-carbon"}},
			{Name: "aistudio", Type: "google_ai_studio", APIKey: "studio-key", Models: []string{"gemini-2.5-flash"}},
		},
	}

	var seenURL string
	var seenBody map[string]interface{}
	client := &http.Client{Transport: responseTransport(func(r *http.Request) (*http.Response, error) {
		seenURL = r.URL.String()
		rawBody, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(rawBody, &seenBody)

		if strings.Contains(seenURL, "streamGenerateContent") {
			sse := "data: " + `{"candidates":[{"content":{"parts":[{"thought":true,"text":"plan"},{"text":"hello"}]}}]}` + "\n\n" +
				"data: " + `{"candidates":[{"finishReason":"STOP","content":{"parts":[]}}],"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":3,"thoughtsTokenCount":2}}` + "\n\n"
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(sse)), Header: make(http.Header)}, nil
		}

		respJSON := `{"candidates":[{"finishReason":"SAFETY","content":{"parts":[{"text":"partial"}]}}],"usageMetadata":{"promptTokenCount":4,"candidatesTokenCount":2}}`
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(respJSON)), Header: make(http.Header)}, nil
	})}

	s := NewServer(cfg, router.NewRouter(cfg, client, nil, adapter.NewRegistry()), nil, client, nil, "")
	handler := s.Routes()

	w1 := httptest.NewRecorder()
	req1 := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"gemini-4-carbon","messages":[{"role":"system","content":"be brief"},{"role":"user","content":"hi"}],"stream":false}`))
	req1.Header.Set("X-Gateway-Provider", "gcp")
	handler.ServeHTTP(w1, req1)
	if w1.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w1.Code, w1.Body.String())
	}
	if w1.Header().Get("X-Provider") != "gcp" || w1.Header().Get("X-Gateway-Upstream") != "gcp" {
		t.Fatalf("expected X-Provider and X-Gateway-Upstream headers set to gcp")
	}
	if si, ok := seenBody["systemInstruction"].(map[string]interface{}); ok {
		if _, hasRole := si["role"]; hasRole {
			t.Fatalf("systemInstruction must not serialize empty role field: %+v", si)
		}
	}
	var res1 map[string]interface{}
	_ = json.Unmarshal(w1.Body.Bytes(), &res1)
	choice0 := res1["choices"].([]interface{})[0].(map[string]interface{})
	if choice0["finish_reason"] != "content_filter" {
		t.Fatalf("expected finish_reason content_filter, got %v", choice0["finish_reason"])
	}

	w2 := httptest.NewRecorder()
	req2 := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"gemini-2.5-flash","messages":[{"role":"user","content":"hi"}],"stream":true}`))
	req2.Header.Set("X-Gateway-Provider", "aistudio")
	handler.ServeHTTP(w2, req2)
	if w2.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w2.Code, w2.Body.String())
	}
	bodyStr := w2.Body.String()
	if !strings.Contains(bodyStr, `"reasoning_content":"plan"`) || !strings.Contains(bodyStr, `"content":"hello"`) || !strings.Contains(bodyStr, `data: [DONE]`) {
		t.Fatalf("unexpected stream output: %s", bodyStr)
	}
}

func TestChatCompletions_StreamPreservesUpstreamErrorStatus(t *testing.T) {
	cfg := &config.Config{
		ActiveProviders: []string{"gcp"},
		Providers: []config.ProviderConfig{
			{Name: "gcp", Type: "gcp_vertex_ai", ProjectID: "proj-1", APIKey: "bad-key", Models: []string{"gemini-4-carbon"}},
		},
	}
	client := &http.Client{Transport: responseTransport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: 401,
			Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"API key not valid"}}`)),
			Header:     make(http.Header),
		}, nil
	})}
	s := NewServer(cfg, router.NewRouter(cfg, client, nil, adapter.NewRegistry()), nil, client, nil, "")
	w := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"gemini-4-carbon","messages":[{"role":"user","content":"hi"}],"stream":true}`))
	s.Routes().ServeHTTP(w, req)

	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected HTTP 401 when upstream fails before first chunk, got %d: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"invalid_api_key"`) {
		t.Fatalf("expected invalid_api_key error payload, got: %s", w.Body.String())
	}
}

func TestChatCompletions_AutoStreamHeadersBlockedPromptAndPlaygroundAuth(t *testing.T) {
	cfg := &config.Config{
		APIKey:          "sk-gateway-secret",
		ActiveProviders: []string{"gcp", "aistudio"},
		Providers: []config.ProviderConfig{
			{Name: "gcp", Type: "gcp_vertex_ai", ProjectID: "proj-1", APIKey: "gcp-key", Models: []string{"gemini-4-carbon"}},
			{Name: "aistudio", Type: "google_ai_studio", APIKey: "studio-key", Models: []string{"gemini-2.5-flash"}},
		},
	}

	calls := 0
	client := &http.Client{Transport: responseTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if strings.Contains(r.URL.String(), "streamGenerateContent") {
			sse := "data: " + `{"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":"ok"}]}}]}` + "\n\n"
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(sse)), Header: make(http.Header)}, nil
		}
		// promptFeedback.blockReason must not trigger fallback retries.
		return &http.Response{
			StatusCode: 200,
			Body:       io.NopCloser(strings.NewReader(`{"promptFeedback":{"blockReason":"SAFETY"}}`)),
			Header:     make(http.Header),
		}, nil
	})}

	s := NewServer(cfg, router.NewRouter(cfg, client, nil, adapter.NewRegistry()), nil, client, nil, "")
	handler := s.Routes()

	w1 := httptest.NewRecorder()
	req1 := httptest.NewRequest("POST", "/api/playground/chat", strings.NewReader(`{"model":"gemini-4-carbon","messages":[{"role":"user","content":"hi"}],"stream":true}`))
	req1.RemoteAddr = "127.0.0.1:54321"
	handler.ServeHTTP(w1, req1)
	if w1.Code != http.StatusOK {
		t.Fatalf("playground chat should bypass gateway api_key auth, got %d: %s", w1.Code, w1.Body.String())
	}
	if w1.Header().Get("X-Provider") != "gcp" || w1.Header().Get("X-Gateway-Upstream") != "gcp" {
		t.Fatalf("expected X-Provider and X-Gateway-Upstream on auto stream, got %q / %q", w1.Header().Get("X-Provider"), w1.Header().Get("X-Gateway-Upstream"))
	}

	w2 := httptest.NewRecorder()
	req2 := httptest.NewRequest("POST", "/api/playground/responses", strings.NewReader(`{"model":"gemini-4-carbon","input":"hi","stream":true}`))
	req2.RemoteAddr = "127.0.0.1:54321"
	handler.ServeHTTP(w2, req2)
	if w2.Code != http.StatusOK {
		t.Fatalf("playground responses should bypass gateway api_key auth, got %d: %s", w2.Code, w2.Body.String())
	}
	if w2.Header().Get("X-Provider") != "gcp" || w2.Header().Get("X-Gateway-Upstream") != "gcp" {
		t.Fatalf("expected X-Provider and X-Gateway-Upstream on responses stream, got %q / %q", w2.Header().Get("X-Provider"), w2.Header().Get("X-Gateway-Upstream"))
	}

	calls = 0
	w3 := httptest.NewRecorder()
	req3 := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"gemini-4-carbon","messages":[{"role":"user","content":"bad"}],"stream":false}`))
	req3.Header.Set("Authorization", "Bearer sk-gateway-secret")
	handler.ServeHTTP(w3, req3)
	if w3.Code != http.StatusBadRequest || !strings.Contains(w3.Body.String(), `"content_filter"`) {
		t.Fatalf("expected 400 content_filter, got %d: %s", w3.Code, w3.Body.String())
	}
	if calls != 1 {
		t.Fatalf("blocked prompt must not trigger fallback retries, expected 1 upstream call, got %d", calls)
	}
}

func TestPlaygroundChatRecordsMetricsVisibleInTodayLogs(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "playground_logs.db")
	mgr, err := metrics.InitMetrics(dbPath)
	if err != nil {
		t.Fatalf("InitMetrics failed: %v", err)
	}
	defer mgr.Close()

	cfg := &config.Config{
		DBPath:          dbPath,
		ActiveProviders: []string{"nvidia-nim-v2"},
		Providers: []config.ProviderConfig{
			{
				Name:    "nvidia-nim-v2",
				Type:    "openai_chat",
				BaseURL: "https://integrate.api.nvidia.com/v1",
				APIKey:  "nvapi-test",
				Models:  []string{"nvidia/ising-calibration-1.5-31b"},
			},
		},
	}

	client := &http.Client{Transport: responseTransport(func(r *http.Request) (*http.Response, error) {
		sse := strings.Join([]string{
			`data: {"id":"cmpl-1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"content":"hi"}}]}`,
			`data: {"id":"cmpl-1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":12,"completion_tokens":4,"total_tokens":16}}`,
			`data: [DONE]`,
			"",
		}, "\n\n")
		h := make(http.Header)
		h.Set("Content-Type", "text/event-stream")
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(sse)), Header: h}, nil
	})}

	s := NewServer(cfg, router.NewRouter(cfg, client, mgr, adapter.NewRegistry()), mgr, client, adapter.NewRegistry(), "")
	handler := s.Routes()

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/playground/chat", strings.NewReader(`{"model":"nvidia/ising-calibration-1.5-31b","messages":[{"role":"user","content":"hi"}],"stream":true}`))
	req.RemoteAddr = "127.0.0.1:54321"
	req.Header.Set("X-Gateway-Provider", "nvidia-nim-v2")
	handler.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 from playground chat, got %d: %s", w.Code, w.Body.String())
	}

	// Wait for the 200ms batch flusher to commit into SQLite.
	var logsRes model.LogsQueryResult
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		lw := httptest.NewRecorder()
		lreq := httptest.NewRequest(http.MethodGet, "/api/logs?page=1&page_size=20&time_range=today", nil)
		lreq.RemoteAddr = "127.0.0.1:54321"
		handler.ServeHTTP(lw, lreq)
		if lw.Code != http.StatusOK {
			t.Fatalf("GET /api/logs failed: %d %s", lw.Code, lw.Body.String())
		}
		_ = json.Unmarshal(lw.Body.Bytes(), &logsRes)
		if logsRes.Total > 0 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if logsRes.Total != 1 || len(logsRes.Items) != 1 {
		t.Fatalf("expected 1 playground log in today's logs, got total=%d items=%+v", logsRes.Total, logsRes.Items)
	}
	item := logsRes.Items[0]
	if item.Client != "playground" || item.Provider != "nvidia-nim-v2" || item.Source != "gateway" {
		t.Fatalf("unexpected playground log item: %+v", item)
	}

	aw := httptest.NewRecorder()
	areq := httptest.NewRequest(http.MethodGet, "/api/logs/analytics?time_range=today", nil)
	areq.RemoteAddr = "127.0.0.1:54321"
	handler.ServeHTTP(aw, areq)
	if aw.Code != http.StatusOK {
		t.Fatalf("GET /api/logs/analytics failed: %d %s", aw.Code, aw.Body.String())
	}
	var an model.LogsAnalyticsResult
	if err := json.Unmarshal(aw.Body.Bytes(), &an); err != nil {
		t.Fatalf("unmarshal analytics: %v", err)
	}
	if len(an.Providers) != 1 || an.Providers[0].Provider != "nvidia-nim-v2" {
		t.Fatalf("expected playground provider rollup for nvidia-nim-v2, got %+v", an.Providers)
	}
}
