package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/open-free-llm-api/lapwing/internal/adapter"
	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/metrics"
	"github.com/open-free-llm-api/lapwing/internal/model"
	"github.com/open-free-llm-api/lapwing/internal/router"
	"github.com/open-free-llm-api/lapwing/internal/server"
)

func extractFirstResponseText(res model.ResponsesResponse) string {
	for _, out := range res.Output {
		for _, c := range out.Content {
			if c.Text != "" {
				return c.Text
			}
		}
	}
	return ""
}

func setupTestServer() (*httptest.Server, *metrics.Manager) {
	cfg, err := config.LoadConfig("config.toml")
	if err != nil {
		panic(err)
	}
	metricsMgr, _ := metrics.InitMetrics(cfg.DBPath)
	_ = config.LoadSecretsAndProvidersFromDB(metricsMgr.DB(), cfg)
	cfg.APIKey = "" // Allow unauthenticated test requests by default.

	proxyFunc := http.ProxyFromEnvironment
	if cfg.ProxyURL != "" {
		if pURL, err := url.Parse(cfg.ProxyURL); err == nil {
			proxyFunc = http.ProxyURL(pURL)
		}
	}

	httpClient := &http.Client{
		Transport: &http.Transport{
			Proxy:             proxyFunc,
			DisableKeepAlives: true,
		},
		Timeout: 120 * time.Second,
	}

	adapters := adapter.NewRegistry()
	smartRouter := router.NewRouter(cfg, httpClient, metricsMgr, adapters)
	srv := server.NewServer(cfg, smartRouter, nil, httpClient, adapters, "")
	srv.AttachMetrics(metricsMgr)

	return httptest.NewServer(srv.Routes()), metricsMgr
}

func TestSmartRouting_GCP(t *testing.T) {
	ts, _ := setupTestServer()
	defer ts.Close()

	payload := map[string]interface{}{
		"model": "gemini-4-argon",
		"input": "Tell me your name in one sentence.",
	}
	bodyBytes, _ := json.Marshal(payload)

	resp, err := http.Post(ts.URL+"/v1/responses", "application/json", bytes.NewReader(bodyBytes))
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer resp.Body.Close()

	respBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("unexpected status %d: %s", resp.StatusCode, string(respBytes))
	}

	var res model.ResponsesResponse
	_ = json.Unmarshal(respBytes, &res)

	replyText := extractFirstResponseText(res)
	if replyText == "" {
		t.Fatalf("empty reply: %s", string(respBytes))
	}
	t.Logf("GCP routing succeeded: model=%s reply=%s", res.Model, replyText)
}

func TestSmartRouting_AIStudio(t *testing.T) {
	ts, _ := setupTestServer()
	defer ts.Close()

	payload := map[string]interface{}{
		"model": "gemini-2.5-flash",
		"input": "Hello, introduce yourself in one sentence.",
	}
	bodyBytes, _ := json.Marshal(payload)

	resp, err := http.Post(ts.URL+"/v1/responses", "application/json", bytes.NewReader(bodyBytes))
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer resp.Body.Close()

	respBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Logf("AI Studio temporarily unavailable or rate-limited (HTTP %d): %s", resp.StatusCode, string(respBytes))
		return
	}

	var res model.ResponsesResponse
	_ = json.Unmarshal(respBytes, &res)

	replyText := extractFirstResponseText(res)
	if replyText == "" {
		t.Fatalf("empty reply: %s", string(respBytes))
	}
	t.Logf("AI Studio routing succeeded: model=%s reply=%s", res.Model, replyText)
}

func TestToolCalling_FunctionCall(t *testing.T) {
	ts, _ := setupTestServer()
	defer ts.Close()

	payload := map[string]interface{}{
		"model": "gemini-4-carbon",
		"messages": []map[string]interface{}{
			{"role": "user", "content": "What is the weather in Beijing today?"},
		},
		"tools": []map[string]interface{}{
			{
				"type": "function",
				"function": map[string]interface{}{
					"name":        "get_current_weather",
					"description": "Get the current weather for a given city",
					"parameters": map[string]interface{}{
						"type": "object",
						"properties": map[string]interface{}{
							"location": map[string]string{
								"type":        "string",
								"description": "City or province, e.g. Beijing",
							},
						},
						"required": []string{"location"},
					},
				},
			},
		},
	}
	bodyBytes, _ := json.Marshal(payload)

	resp, err := http.Post(ts.URL+"/v1/chat/completions", "application/json", bytes.NewReader(bodyBytes))
	if err != nil {
		t.Fatalf("tool call request failed: %v", err)
	}
	defer resp.Body.Close()

	respBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("unexpected status %d: %s", resp.StatusCode, string(respBytes))
	}

	var chatRes struct {
		Choices []struct {
			Message struct {
				Content   string                 `json:"content"`
				ToolCalls []model.OpenAIToolCall `json:"tool_calls"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
	}
	_ = json.Unmarshal(respBytes, &chatRes)

	if len(chatRes.Choices) == 0 || len(chatRes.Choices[0].Message.ToolCalls) == 0 {
		t.Fatalf("expected tool call in response: %s", string(respBytes))
	}

	tc := chatRes.Choices[0].Message.ToolCalls[0]
	t.Logf("tool call succeeded: tool=%s args=%s finish_reason=%s",
		tc.Function.Name, tc.Function.Arguments, chatRes.Choices[0].FinishReason)

	if tc.Function.Name != "get_current_weather" {
		t.Fatalf("unexpected tool name: %s", tc.Function.Name)
	}
}

func TestModelsAggregation(t *testing.T) {
	ts, _ := setupTestServer()
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/v1/models")
	if err != nil {
		t.Fatalf("failed to fetch models: %v", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	var res struct {
		Object string `json:"object"`
		Data   []struct {
			ID          string `json:"id"`
			Description string `json:"description"`
		} `json:"data"`
	}
	_ = json.Unmarshal(body, &res)

	if len(res.Data) == 0 {
		t.Fatalf("empty model list: %s", string(body))
	}

	hasGCP := false
	hasAIStudio := false
	for _, m := range res.Data {
		if m.ID == "gemini-4-carbon" {
			hasGCP = true
		}
		if m.ID == "gemini-2.5-flash" {
			hasAIStudio = true
		}
	}

	if !hasGCP || !hasAIStudio {
		t.Fatalf("failed to aggregate models from both enabled providers: %s", string(body))
	}

	t.Logf("aggregated %d models across providers", len(res.Data))
	for i, m := range res.Data {
		t.Logf("[%d] ID: %-25s | Description: %s", i+1, m.ID, m.Description)
	}
}

func TestProvider_OpenRouter(t *testing.T) {
	ts, _ := setupTestServer()
	defer ts.Close()

	payload := map[string]interface{}{
		"model": "nvidia/nemotron-3.5-super-vl:free",
		"input": "Tell me your name in one sentence.",
	}
	bodyBytes, _ := json.Marshal(payload)

	resp, err := http.Post(ts.URL+"/v1/responses", "application/json", bytes.NewReader(bodyBytes))
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer resp.Body.Close()

	respBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("OpenRouter call failed (HTTP %d): %s", resp.StatusCode, string(respBytes))
	}

	var res model.ResponsesResponse
	_ = json.Unmarshal(respBytes, &res)

	replyText := extractFirstResponseText(res)
	if replyText == "" {
		t.Fatalf("empty reply: %s", string(respBytes))
	}
	t.Logf("OpenRouter routing succeeded: model=%s reply=%s tokens(in=%d, out=%d, total=%d)",
		res.Model, replyText, res.Usage.InputTokens, res.Usage.OutputTokens, res.Usage.TotalTokens)
}

func TestProvider_NVIDIA(t *testing.T) {
	ts, _ := setupTestServer()
	defer ts.Close()

	payload := map[string]interface{}{
		"model": "nvidia/nemotron-3.5-lightning-30b-a3b",
		"input": "Tell me your name in one sentence.",
	}
	bodyBytes, _ := json.Marshal(payload)

	resp, err := http.Post(ts.URL+"/v1/responses", "application/json", bytes.NewReader(bodyBytes))
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer resp.Body.Close()

	respBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("NVIDIA NIM call failed (HTTP %d): %s", resp.StatusCode, string(respBytes))
	}

	var res model.ResponsesResponse
	_ = json.Unmarshal(respBytes, &res)

	textReply := extractFirstResponseText(res)
	if textReply == "" {
		t.Fatalf("empty reply: %s", string(respBytes))
	}
	t.Logf("NVIDIA NIM routing succeeded: model=%s reply=%s tokens(in=%d, out=%d, total=%d)",
		res.Model, textReply, res.Usage.InputTokens, res.Usage.OutputTokens, res.Usage.TotalTokens)
}

func TestDashboardStats(t *testing.T) {
	ts, metricsMgr := setupTestServer()
	defer ts.Close()

	respHtml, err := http.Get(ts.URL + "/")
	if err != nil {
		t.Fatalf("failed to request dashboard home: %v", err)
	}
	defer respHtml.Body.Close()
	if respHtml.StatusCode != http.StatusOK {
		t.Fatalf("unexpected dashboard home status: %d", respHtml.StatusCode)
	}

	metricsMgr.Record("aistudio", "gemini-2.5-flash", 120, 25, 96, 120*time.Millisecond, nil)
	time.Sleep(250 * time.Millisecond) // Wait for batched flush (200ms ticker).

	respStats, err := http.Get(ts.URL + "/api/stats")
	if err != nil {
		t.Fatalf("failed to request stats API: %v", err)
	}
	defer respStats.Body.Close()

	bodyBytes, _ := io.ReadAll(respStats.Body)
	var data model.DashboardData
	if err := json.Unmarshal(bodyBytes, &data); err != nil {
		t.Fatalf("failed to parse stats response: %v", err)
	}

	if len(data.Providers) == 0 {
		t.Fatalf("expected non-empty provider list")
	}

	if data.CachedTokens < 96 {
		t.Fatalf("expected cached tokens >= 96, got %d", data.CachedTokens)
	}

	t.Logf("dashboard stats succeeded: requests=%d tokens=%d cached=%d (%.1f%%) providers=%d hourly=%d",
		data.TotalRequests, data.TotalTokens, data.CachedTokens, data.CacheHitRate, len(data.Providers), len(data.HourlyStats))
}

func TestGatewayAPIKeyAuth(t *testing.T) {
	t.Setenv("GATEWAY_DATA_DIR", t.TempDir())
	cfg, err := config.LoadConfig("config.toml")
	if err != nil {
		t.Fatalf("failed to load config: %v", err)
	}
	cfg.DBPath = ":memory:"

	httpClient := &http.Client{Timeout: 10 * time.Second}
	metricsMgr, _ := metrics.InitMetrics(cfg.DBPath)
	defer metricsMgr.Close()
	adapters := adapter.NewRegistry()
	smartRouter := router.NewRouter(cfg, httpClient, metricsMgr, adapters)

	// Open mode (empty APIKey) allows arbitrary bearer placeholders.
	cfg.APIKey = ""
	srvPass := server.NewServer(cfg, smartRouter, nil, httpClient, adapters, "")
	srvPass.AttachMetrics(metricsMgr)
	tsPass := httptest.NewServer(srvPass.Routes())
	defer tsPass.Close()

	reqPass, _ := http.NewRequest("GET", tsPass.URL+"/v1/models", nil)
	reqPass.Header.Set("Authorization", "Bearer sk-any-placeholder-123")
	respPass, err := http.DefaultClient.Do(reqPass)
	if err != nil || respPass.StatusCode != http.StatusOK {
		t.Fatalf("open mode should accept any API key, got status: %v", respPass.StatusCode)
	}
	respPass.Body.Close()

	// Enforced mode rejects wrong keys with 401 and accepts the configured key.
	cfg.APIKey = "sk-custom-secret-key"
	srvAuth := server.NewServer(cfg, smartRouter, metricsMgr, httpClient, adapters, "")
	tsAuth := httptest.NewServer(srvAuth.Routes())
	defer tsAuth.Close()

	reqWrong, _ := http.NewRequest("GET", tsAuth.URL+"/v1/models", nil)
	reqWrong.Header.Set("Authorization", "Bearer sk-wrong-token")
	respWrong, _ := http.DefaultClient.Do(reqWrong)
	if respWrong.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong key should return 401, got: %d", respWrong.StatusCode)
	}
	respWrong.Body.Close()

	reqRight, _ := http.NewRequest("GET", tsAuth.URL+"/v1/models", nil)
	reqRight.Header.Set("Authorization", "Bearer sk-custom-secret-key")
	respRight, _ := http.DefaultClient.Do(reqRight)
	if respRight.StatusCode != http.StatusOK {
		t.Fatalf("valid key should return 200, got: %d", respRight.StatusCode)
	}
	respRight.Body.Close()

	t.Logf("gateway API key auth test passed")
}

func TestCodexResponses_ToolCalling_FlatFormat(t *testing.T) {
	ts, _ := setupTestServer()
	defer ts.Close()

	payload := map[string]interface{}{
		"model": "gemini-4-carbon",
		"input": "Please check the current weather in Beijing.",
		"tools": []map[string]interface{}{
			{
				"type":        "function",
				"name":        "get_weather",
				"description": "Get the weather for a given city",
				"parameters": map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"city": map[string]string{"type": "string"},
					},
					"required": []string{"city"},
				},
			},
			{
				"type":        "function",
				"name":        "tools/execute_command",
				"description": "Execute a terminal command",
				"parameters": map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"cmd": map[string]string{"type": "string"},
					},
				},
			},
		},
	}

	bodyBytes, _ := json.Marshal(payload)
	resp, err := http.Post(ts.URL+"/v1/responses", "application/json", bytes.NewReader(bodyBytes))
	if err != nil {
		t.Fatalf("POST /v1/responses failed: %v", err)
	}
	defer resp.Body.Close()

	respBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("flat tools call failed, HTTP %d: %s", resp.StatusCode, string(respBytes))
	}

	var res model.ResponsesResponse
	if err := json.Unmarshal(respBytes, &res); err != nil {
		t.Fatalf("failed to parse response: %v", err)
	}

	t.Logf("flat tools test passed: status=%s outputs=%d", res.Status, len(res.Output))
}

func TestCodexResponses_SSEStreaming(t *testing.T) {
	ts, _ := setupTestServer()
	defer ts.Close()

	payload := map[string]interface{}{
		"model":  "gemini-3.8-flash",
		"input":  "Say 'stream-ok'",
		"stream": true,
	}

	bodyBytes, _ := json.Marshal(payload)
	req, _ := http.NewRequest("POST", ts.URL+"/v1/responses", bytes.NewReader(bodyBytes))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("stream request failed: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("unexpected stream status: %d", resp.StatusCode)
	}

	contentType := resp.Header.Get("Content-Type")
	if !strings.Contains(contentType, "text/event-stream") {
		t.Fatalf("expected Content-Type text/event-stream, got: %s", contentType)
	}

	bodyText, _ := io.ReadAll(resp.Body)
	textStr := string(bodyText)

	if !strings.Contains(textStr, "event: response.created") {
		t.Fatalf("SSE stream missing response.created event: %s", textStr)
	}
	if !strings.Contains(textStr, "event: response.completed") {
		t.Fatalf("SSE stream missing response.completed event: %s", textStr)
	}

	t.Logf("Codex Responses SSE streaming test passed")
}

func TestCodexResponses_RealWorldPayloads(t *testing.T) {
	ts, _ := setupTestServer()
	defer ts.Close()

	payload := map[string]interface{}{
		"model": "gpt-6-astra",
		"input": []map[string]interface{}{
			{
				"role":    "system",
				"content": "You are a coding assistant.",
			},
			{
				"role":    "user",
				"content": "Ping test, say 'pong'.",
			},
		},
		"tools": []map[string]interface{}{
			{
				"type":        "function",
				"name":        "edit_file",
				"description": "Edits a file",
				"parameters": map[string]interface{}{
					"type":                 "object",
					"additionalProperties": false,
					"properties": map[string]interface{}{
						"items": map[string]interface{}{
							"type": "array",
							"items": map[string]interface{}{
								"type":                 "object",
								"additionalProperties": false,
								"properties": map[string]interface{}{
									"target": map[string]interface{}{
										"type": "string",
									},
								},
							},
						},
					},
				},
			},
		},
	}

	bodyBytes, _ := json.Marshal(payload)
	req, _ := http.NewRequest("POST", ts.URL+"/v1/responses", bytes.NewReader(bodyBytes))
	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	defer resp.Body.Close()

	respBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("request failed, status=%d body=%s", resp.StatusCode, string(respBytes))
	}

	var res model.ResponsesResponse
	if err := json.Unmarshal(respBytes, &res); err != nil {
		t.Fatalf("failed to unmarshal Responses payload: %v", err)
	}

	if res.Status != "completed" {
		t.Fatalf("expected status completed, got: %s", res.Status)
	}
	t.Logf("real-world Codex payload test passed: status=%s", res.Status)
}
