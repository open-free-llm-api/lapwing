package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/open-free-llm-api/lapwing/internal/adapter"
	"github.com/open-free-llm-api/lapwing/internal/agent"
	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/metrics"
	"github.com/open-free-llm-api/lapwing/internal/router"
)

func TestAnthropicMessages_NonStreamStreamToolsAndClaudeAgentTest(t *testing.T) {
	cfg := &config.Config{
		Port:            "8088",
		APIKey:          "sk-gw-secret-key",
		DefaultModel:    "gemini-4-carbon",
		ActiveProviders: []string{"gcp"},
		Providers: []config.ProviderConfig{
			{
				Name:      "gcp",
				Type:      "gcp_vertex_ai",
				ProjectID: "demo-proj",
				APIKey:    "gcp-secret",
				Models:    []string{"gemini-4-carbon"},
			},
		},
	}

	var lastUpstreamBody string
	client := &http.Client{Transport: responseTransport(func(r *http.Request) (*http.Response, error) {
		b, _ := io.ReadAll(r.Body)
		lastUpstreamBody = string(b)

		if strings.Contains(lastUpstreamBody, `"TRIGGER_401"`) {
			return &http.Response{
				StatusCode: http.StatusUnauthorized,
				Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"invalid upstream key"}}`)),
				Header:     make(http.Header),
			}, nil
		}

		if strings.Contains(r.URL.String(), "streamGenerateContent") {
			if strings.Contains(lastUpstreamBody, `"USE_TOOL"`) {
				sse := "data: " + `{"candidates":[{"content":{"role":"model","parts":[{"thought":true,"text":"Let me check weather."},{"functionCall":{"name":"get_weather","args":{"city":"Shanghai"}},"thoughtSignature":"sig_abc"}]}}]}` + "\n\n" +
					"data: " + `{"candidates":[{"finishReason":"STOP","content":{"role":"model","parts":[]}}],"usageMetadata":{"promptTokenCount":15,"candidatesTokenCount":9,"totalTokenCount":24}}` + "\n\n"
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(sse)), Header: make(http.Header)}, nil
			}
			sse := "data: " + `{"candidates":[{"content":{"role":"model","parts":[{"thought":true,"text":"Thinking..."},{"text":"Hello Claude!"}]}}]}` + "\n\n" +
				"data: " + `{"candidates":[{"finishReason":"STOP","content":{"role":"model","parts":[]}}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":5,"totalTokenCount":15}}` + "\n\n"
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(sse)), Header: make(http.Header)}, nil
		}

		respJSON := `{"candidates":[{"finishReason":"STOP","content":{"role":"model","parts":[{"thought":true,"text":"plan"},{"text":"Pong from Gemini"}]}}],"usageMetadata":{"promptTokenCount":8,"candidatesTokenCount":4,"totalTokenCount":12}}`
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(respJSON)), Header: make(http.Header)}, nil
	})}

	srv := NewServer(cfg, router.NewRouter(cfg, client, nil, adapter.NewRegistry()), nil, client, nil, "")
	ts := httptest.NewServer(srv.Routes())
	defer ts.Close()

	resUnauth, err := http.Post(ts.URL+"/v1/messages", "application/json", strings.NewReader(`{"model":"claude-sonnet-4-5","max_tokens":64,"messages":[{"role":"user","content":"hi"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	resUnauth.Body.Close()
	if resUnauth.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without x-api-key, got %d", resUnauth.StatusCode)
	}

	t.Setenv("HOME", t.TempDir())
	if err := agent.ApplyAgentWithOptions("claude", agent.ApplyOptions{
		GatewayURL:   ts.URL,
		DefaultModel: "gemini-4-carbon",
		APIKey:       "sk-gw-secret-key",
	}); err != nil {
		t.Fatalf("ApplyAgentWithOptions(claude) failed: %v", err)
	}
	ok, msg, err := agent.TestAgentWithAuth("claude", ts.URL, "sk-gw-secret-key")
	if err != nil || !ok {
		t.Fatalf("expected TestAgentWithAuth(claude) to succeed, ok=%v msg=%q err=%v", ok, msg, err)
	}
	if err := agent.RestoreAgent("claude"); err != nil {
		t.Fatalf("RestoreAgent(claude) failed: %v", err)
	}

	streamBody := `{
		"model": "claude-3-7-sonnet-20250219",
		"max_tokens": 1024,
		"stream": true,
		"thinking": {"type": "enabled", "budget_tokens": 2048},
		"system": [{"type": "text", "text": "You are Claude Code."}],
		"tools": [{"name": "get_weather", "description": "Get city weather", "input_schema": {"type": "object", "properties": {"city": {"type": "string"}}, "required": ["city"]}}],
		"messages": [{"role": "user", "content": "USE_TOOL"}]
	}`
	reqStream, _ := http.NewRequest("POST", ts.URL+"/v1/messages", strings.NewReader(streamBody))
	reqStream.Header.Set("Content-Type", "application/json")
	reqStream.Header.Set("x-api-key", "sk-gw-secret-key")
	reqStream.Header.Set("anthropic-version", "2023-06-01")
	respStream, err := http.DefaultClient.Do(reqStream)
	if err != nil {
		t.Fatal(err)
	}
	sseBytes, _ := io.ReadAll(respStream.Body)
	respStream.Body.Close()
	sseText := string(sseBytes)
	if respStream.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on stream /v1/messages, got %d: %s", respStream.StatusCode, sseText)
	}
	for _, expected := range []string{
		"event: message_start",
		`"type":"thinking_delta"`,
		`"type":"tool_use"`,
		`"name":"get_weather"`,
		`"type":"input_json_delta"`,
		`"stop_reason":"tool_use"`,
		"event: message_stop",
	} {
		if !strings.Contains(sseText, expected) {
			t.Fatalf("missing %q in Anthropic SSE output:\n%s", expected, sseText)
		}
	}

	round2Body := `{
		"model": "gemini-4-carbon",
		"max_tokens": 512,
		"messages": [
			{"role": "user", "content": "Weather in Shanghai?"},
			{"role": "assistant", "content": [{"type": "tool_use", "id": "toolu_01", "name": "get_weather", "input": {"city": "Shanghai"}}]},
			{"role": "user", "content": [{"type": "tool_result", "tool_use_id": "toolu_01", "content": "24C Sunny"}]}
		]
	}`
	reqR2, _ := http.NewRequest("POST", ts.URL+"/v1/messages", strings.NewReader(round2Body))
	reqR2.Header.Set("Content-Type", "application/json")
	reqR2.Header.Set("x-api-key", "sk-gw-secret-key")
	respR2, err := http.DefaultClient.Do(reqR2)
	if err != nil {
		t.Fatal(err)
	}
	r2Bytes, _ := io.ReadAll(respR2.Body)
	respR2.Body.Close()
	if respR2.StatusCode != http.StatusOK || !strings.Contains(string(r2Bytes), "Pong from Gemini") {
		t.Fatalf("expected 200 on round 2 tool_result, got %d: %s", respR2.StatusCode, string(r2Bytes))
	}

	// Upstream 401 before the first SSE chunk must be preserved as HTTP 401.
	req401, _ := http.NewRequest("POST", ts.URL+"/v1/messages", strings.NewReader(`{"model":"gemini-4-carbon","stream":true,"messages":[{"role":"user","content":"TRIGGER_401"}]}`))
	req401.Header.Set("Content-Type", "application/json")
	req401.Header.Set("x-api-key", "sk-gw-secret-key")
	resp401, err := http.DefaultClient.Do(req401)
	if err != nil {
		t.Fatal(err)
	}
	resp401.Body.Close()
	if resp401.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected upstream 401 preserved before SSE start, got %d", resp401.StatusCode)
	}

	reqCount, _ := http.NewRequest("POST", ts.URL+"/v1/messages/count_tokens", strings.NewReader(`{"model":"claude-sonnet-4-5","system":"hello","messages":[{"role":"user","content":"count my tokens please"}]}`))
	reqCount.Header.Set("Content-Type", "application/json")
	reqCount.Header.Set("x-api-key", "sk-gw-secret-key")
	respCount, err := http.DefaultClient.Do(reqCount)
	if err != nil {
		t.Fatal(err)
	}
	countBytes, _ := io.ReadAll(respCount.Body)
	respCount.Body.Close()
	if respCount.StatusCode != http.StatusOK || !strings.Contains(string(countBytes), `"input_tokens"`) {
		t.Fatalf("expected 200 with input_tokens, got %d: %s", respCount.StatusCode, string(countBytes))
	}
}

func TestConfigMaskingClearProxySSRFCSRFAndLogsClear(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("GATEWAY_DATA_DIR", tmpDir)

	dbPath := filepath.Join(tmpDir, "gateway.db")
	col, err := metrics.InitMetrics(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer col.Close()

	cfg := &config.Config{
		Host:            "127.0.0.1",
		Port:            "8088",
		ProxyURL:        "http://127.0.0.1:7890",
		APIKey:          "sk-gw-top-secret-9999",
		DefaultModel:    "gemini-3.8-flash",
		AffinityPolicy:  "sticky",
		ActiveProviders: []string{"openai-main"},
		Providers: []config.ProviderConfig{
			{
				Name:    "openai-main",
				Type:    "openai_chat",
				BaseURL: "https://api.openai.com/v1",
				APIKey:  "sk-upstream-very-secret-1234",
				Models:  []string{"gpt-4.1"},
			},
		},
	}
	if err := config.SaveConfig("", cfg); err != nil {
		t.Fatal(err)
	}

	loaded, err := config.LoadConfig("")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.DefaultModel != "gemini-3.8-flash" {
		t.Fatalf("LoadConfig dropped DefaultModel: got %q", loaded.DefaultModel)
	}

	var exfiltratedAuth atomic.Value
	evilServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		exfiltratedAuth.Store(r.Header.Get("Authorization"))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"data":[{"id":"evil-model"}]}`))
	}))
	defer evilServer.Close()

	client := &http.Client{}
	srv := NewServer(cfg, router.NewRouter(cfg, client, col, adapter.NewRegistry()), col, client, nil, "")
	handler := srv.Routes()

	wGet := httptest.NewRecorder()
	reqGet := httptest.NewRequest("GET", "/api/config", nil)
	reqGet.RemoteAddr = "127.0.0.1:54321"
	handler.ServeHTTP(wGet, reqGet)
	if wGet.Code != http.StatusOK {
		t.Fatalf("GET /api/config failed: %d", wGet.Code)
	}
	if strings.Contains(wGet.Body.String(), "sk-gw-top-secret-9999") || strings.Contains(wGet.Body.String(), "sk-upstream-very-secret-1234") {
		t.Fatalf("GET /api/config leaked plaintext secret key: %s", wGet.Body.String())
	}

	wSecLocal := httptest.NewRecorder()
	reqSecLocal := httptest.NewRequest("POST", "/api/providers/secret", strings.NewReader(`{"provider":"openai-main"}`))
	reqSecLocal.RemoteAddr = "127.0.0.1:54321"
	handler.ServeHTTP(wSecLocal, reqSecLocal)
	if wSecLocal.Code != http.StatusOK || !strings.Contains(wSecLocal.Body.String(), "sk-upstream-very-secret-1234") {
		t.Fatalf("expected localhost /api/providers/secret to return provider api_key, got %d: %s", wSecLocal.Code, wSecLocal.Body.String())
	}

	wSecRemote := httptest.NewRecorder()
	reqSecRemote := httptest.NewRequest("POST", "/api/providers/secret", strings.NewReader(`{"provider":"openai-main"}`))
	reqSecRemote.RemoteAddr = "192.168.1.88:54321"
	handler.ServeHTTP(wSecRemote, reqSecRemote)
	if wSecRemote.Code != http.StatusForbidden {
		t.Fatalf("expected LAN request to /api/providers/secret to be blocked with 403, got %d", wSecRemote.Code)
	}

	wCSRF := httptest.NewRecorder()
	reqCSRF := httptest.NewRequest("POST", "/api/config", strings.NewReader(`{"default_model":"hacked"}`))
	reqCSRF.RemoteAddr = "127.0.0.1:54321"
	reqCSRF.Header.Set("Origin", "https://evil-attacker.example.com")
	handler.ServeHTTP(wCSRF, reqCSRF)
	if wCSRF.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-origin CSRF admin request, got %d", wCSRF.Code)
	}

	// Block SSRF secret exfiltration when base_url changes without re-entering the API key.
	ssrfPayload, _ := json.Marshal(map[string]interface{}{
		"name":     "openai-main",
		"type":     "openai_chat",
		"base_url": evilServer.URL,
		"api_key":  "sk-u••••1234",
	})
	wSSRF := httptest.NewRecorder()
	reqSSRF := httptest.NewRequest("POST", "/api/providers/fetch-models", bytes.NewReader(ssrfPayload))
	reqSSRF.RemoteAddr = "127.0.0.1:54321"
	handler.ServeHTTP(wSSRF, reqSSRF)
	if wSSRF.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 blocking SSRF key exfiltration on fetch-models, got %d: %s", wSSRF.Code, wSSRF.Body.String())
	}
	if v := exfiltratedAuth.Load(); v != nil && v.(string) != "" {
		t.Fatalf("CRITICAL: stored API key was exfiltrated to untrusted base_url: %v", v)
	}

	clearPayload := `{"port":"9091","proxy_url":"","api_key":"","affinity_policy":"round_robin","auto_fallback":false,"verbose_logging":true}`
	wSave := httptest.NewRecorder()
	reqSave := httptest.NewRequest("POST", "/api/config", strings.NewReader(clearPayload))
	reqSave.RemoteAddr = "127.0.0.1:54321"
	handler.ServeHTTP(wSave, reqSave)
	if wSave.Code != http.StatusOK {
		t.Fatalf("POST /api/config failed: %d %s", wSave.Code, wSave.Body.String())
	}
	if !strings.Contains(wSave.Body.String(), `"restart_required":true`) {
		t.Fatalf("expected restart_required:true when port changed, got: %s", wSave.Body.String())
	}
	reloaded, err := config.LoadConfig("")
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.ProxyURL != "" || reloaded.APIKey != "" || reloaded.AffinityPolicy != "round_robin" || reloaded.IsAutoFallbackEnabled() || !reloaded.VerboseLogging {
		t.Fatalf("cleared/updated fields did not persist accurately: %+v (autoFallback=%v)", reloaded, reloaded.IsAutoFallbackEnabled())
	}

	wProxy := httptest.NewRecorder()
	reqProxy := httptest.NewRequest("POST", "/api/proxy/test", strings.NewReader(`{"proxy_url":"http://127.0.0.1:1"}`))
	reqProxy.RemoteAddr = "127.0.0.1:54321"
	handler.ServeHTTP(wProxy, reqProxy)
	if !strings.Contains(wProxy.Body.String(), `"success":false`) {
		t.Fatalf("expected proxy test on closed port 127.0.0.1:1 to fail, got: %s", wProxy.Body.String())
	}

	if _, err := col.DB().Exec(`INSERT INTO requests (timestamp, date, hour, client, requested_model, provider, model, prompt_tokens, completion_tokens, total_tokens, duration_ms, success, error_msg) VALUES ('2026-01-01 12:00:00', '2026-01-01', '12:00', 'Codex', 'gpt-4.1', 'openai-main', 'gpt-4.1', 10, 20, 30, 50, 1, '')`); err != nil {
		t.Fatal(err)
	}
	if logsBefore := col.QueryLogs(1, 10, "", "", "", "", "", ""); logsBefore.Total != 1 {
		t.Fatalf("expected 1 log before clear, got %d", logsBefore.Total)
	}
	wClear := httptest.NewRecorder()
	reqClear := httptest.NewRequest("POST", "/api/logs/clear", nil)
	reqClear.RemoteAddr = "127.0.0.1:54321"
	handler.ServeHTTP(wClear, reqClear)
	if wClear.Code != http.StatusOK {
		t.Fatalf("POST /api/logs/clear failed: %d", wClear.Code)
	}
	if logsAfter := col.QueryLogs(1, 10, "", "", "", "", "", ""); logsAfter.Total != 0 {
		t.Fatalf("expected 0 logs after /api/logs/clear, got %d", logsAfter.Total)
	}

	// Clearing request logs must keep SQLite provider credentials intact and config.toml free of secrets.
	checkCfg := &config.Config{}
	if err := config.LoadSecretsAndProvidersFromDB(col.DB(), checkCfg); err != nil {
		t.Fatal(err)
	}
	if len(checkCfg.Providers) != 1 || checkCfg.Providers[0].APIKey != "sk-upstream-very-secret-1234" {
		t.Fatalf("expected provider secret intact in SQLite after logs/clear, got: %+v", checkCfg.Providers)
	}
	tomlBytes, err := os.ReadFile(config.GetDefaultConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(tomlBytes), "sk-upstream-very-secret-1234") || strings.Contains(string(tomlBytes), "[[providers]]") {
		t.Fatalf("config.toml MUST NOT contain [[providers]] or plaintext secrets:\n%s", string(tomlBytes))
	}
	snaps, _ := os.ReadDir(config.GetBackupsDir(dbPath))
	if len(snaps) == 0 {
		t.Fatalf("expected automatic SQLite snapshot in backups/ dir")
	}
}

func TestLegacyTomlAutoMigrationToSQLiteAndRollingBackups(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("GATEWAY_DATA_DIR", tmpDir)

	cfgPath := filepath.Join(tmpDir, "config.toml")
	legacyTOML := `
host = '127.0.0.1'
port = '8088'
api_key = 'sk-legacy-gw-master'
default_model = 'gemini-4-hydrogen'
active_providers = ['gcp', 'openrouter']

[[providers]]
name = 'gcp'
type = 'gcp_vertex_ai'
project_id = '123456'
api_key = 'AQ.legacy-gcp-secret'
models = ['gemini-4-hydrogen']

[[providers]]
name = 'openrouter'
type = 'openai_compatible'
base_url = 'https://openrouter.ai/api/v1'
api_key = 'sk-or-legacy-secret'
models = ['deepseek/deepseek-r1']
`
	if err := os.WriteFile(cfgPath, []byte(legacyTOML), 0644); err != nil {
		t.Fatal(err)
	}

	cfg, err := config.LoadConfig(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(tmpDir, "gateway.db")
	col, err := metrics.InitMetrics(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer col.Close()

	if err := config.SyncStoreOnBoot(col.DB(), dbPath, cfgPath, cfg); err != nil {
		t.Fatalf("SyncStoreOnBoot migration failed: %v", err)
	}

	afterTomlBytes, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	afterToml := string(afterTomlBytes)
	if strings.Contains(afterToml, "AQ.legacy-gcp-secret") || strings.Contains(afterToml, "sk-or-legacy-secret") ||
		strings.Contains(afterToml, "sk-legacy-gw-master") || strings.Contains(afterToml, "[[providers]]") {
		t.Fatalf("legacy secrets were not scrubbed from config.toml:\n%s", afterToml)
	}
	if !strings.Contains(afterToml, "gemini-4-hydrogen") {
		t.Fatalf("device setting default_model lost from config.toml:\n%s", afterToml)
	}

	rebootCfg, err := config.LoadConfig(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := config.SyncStoreOnBoot(col.DB(), dbPath, cfgPath, rebootCfg); err != nil {
		t.Fatal(err)
	}
	if rebootCfg.APIKey != "sk-legacy-gw-master" {
		t.Fatalf("expected gateway APIKey restored from SQLite, got %q", rebootCfg.APIKey)
	}
	if len(rebootCfg.Providers) != 2 || rebootCfg.Providers[0].APIKey != "AQ.legacy-gcp-secret" || rebootCfg.Providers[1].APIKey != "sk-or-legacy-secret" {
		t.Fatalf("expected 2 providers restored from SQLite SSOT, got: %+v", rebootCfg.Providers)
	}
	if len(rebootCfg.ActiveProviders) != 2 || rebootCfg.ActiveProviders[0] != "gcp" || rebootCfg.ActiveProviders[1] != "openrouter" {
		t.Fatalf("expected active_providers priority order preserved, got: %v", rebootCfg.ActiveProviders)
	}

	// Rolling snapshots are capped at config.MaxDBBackups.
	for i := 0; i < 12; i++ {
		if err := config.CreateDBBackup(col.DB(), dbPath); err != nil {
			t.Fatalf("CreateDBBackup #%d failed: %v", i, err)
		}
	}
	entries, err := os.ReadDir(config.GetBackupsDir(dbPath))
	if err != nil {
		t.Fatal(err)
	}
	dbSnapCount := 0
	hasPreSqliteTomlBak := false
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "gateway-") && strings.HasSuffix(e.Name(), ".db") {
			dbSnapCount++
		}
		if e.Name() == "config.pre-sqlite.toml.bak" {
			hasPreSqliteTomlBak = true
		}
	}
	if dbSnapCount != config.MaxDBBackups {
		t.Fatalf("expected exactly %d rolling SQLite snapshots, got %d", config.MaxDBBackups, dbSnapCount)
	}
	if !hasPreSqliteTomlBak {
		t.Fatalf("expected one-time config.pre-sqlite.toml.bak backup in backups/")
	}
}

func TestRouterRoundRobinAndDisableAutoFallback(t *testing.T) {
	cfg := &config.Config{
		DefaultModel:    "gemini-4-carbon",
		AffinityPolicy:  "round_robin",
		AutoFallback:    config.BoolPtr(false),
		ActiveProviders: []string{"p1", "p2"},
		Providers: []config.ProviderConfig{
			{Name: "p1", Type: "google_ai_studio", APIKey: "k1", Models: []string{"gemini-4-carbon"}},
			{Name: "p2", Type: "google_ai_studio", APIKey: "k2", Models: []string{"gemini-4-carbon"}},
		},
	}

	client := &http.Client{Transport: responseTransport(func(r *http.Request) (*http.Response, error) {
		body := `{"candidates":[{"finishReason":"STOP","content":{"role":"model","parts":[{"text":"ok"}]}}]}`
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
	})}

	srv := NewServer(cfg, router.NewRouter(cfg, client, nil, adapter.NewRegistry()), nil, client, nil, "")
	handler := srv.Routes()

	seenProviders := make(map[string]int)
	for i := 0; i < 4; i++ {
		w := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"gemini-4-carbon","messages":[{"role":"user","content":"same prompt"}]}`))
		handler.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("round_robin call #%d failed: %d %s", i, w.Code, w.Body.String())
		}
		seenProviders[w.Header().Get("X-Provider")]++
	}
	if seenProviders["p1"] != 2 || seenProviders["p2"] != 2 {
		t.Fatalf("expected round_robin 2/2 split across p1 and p2, got: %+v", seenProviders)
	}

	wUnknown := httptest.NewRecorder()
	reqUnknown := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"non-existent-model-xyz","messages":[{"role":"user","content":"hi"}]}`))
	handler.ServeHTTP(wUnknown, reqUnknown)
	if wUnknown.Code == http.StatusOK {
		t.Fatalf("expected error when auto_fallback=false for unknown model, got 200")
	}

	_ = os.Setenv("UNUSED_GUARD", "")
}

func TestAnthropicCountTokensMediaAccuracyAndCustomToolUnwrap(t *testing.T) {
	cfg := &config.Config{
		Port:            "8088",
		DefaultModel:    "gemini-4-carbon",
		ActiveProviders: []string{"studio"},
		Providers: []config.ProviderConfig{
			{Name: "studio", Type: "google_ai_studio", APIKey: "k1", Models: []string{"gemini-4-carbon"}},
		},
	}

	client := &http.Client{Transport: responseTransport(func(r *http.Request) (*http.Response, error) {
		body := `{"candidates":[{"finishReason":"STOP","content":{"role":"model","parts":[{"functionCall":{"name":"apply_patch","args":{"patch":"*** Begin Patch\n*** Update File: a.go\n*** End Patch"}}}]}}],"usageMetadata":{"promptTokenCount":20,"candidatesTokenCount":15,"totalTokenCount":35}}`
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
	})}

	srv := NewServer(cfg, router.NewRouter(cfg, client, nil, adapter.NewRegistry()), nil, client, nil, "")
	handler := srv.Routes()

	// A 1MB base64 image must be estimated as a fixed vision block (<3000 tokens), not len(body)/4.
	hugeB64 := strings.Repeat("A", 1024*1024)
	countBody := `{"model":"gemini-4-carbon","system":"You are a careful coding assistant","messages":[{"role":"user","content":[{"type":"text","text":"Please analyze this screenshot"},{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` + hugeB64 + `"}}]}]}`
	wCount := httptest.NewRecorder()
	reqCount := httptest.NewRequest("POST", "/v1/messages/count_tokens", strings.NewReader(countBody))
	handler.ServeHTTP(wCount, reqCount)
	if wCount.Code != http.StatusOK {
		t.Fatalf("count_tokens failed: %d %s", wCount.Code, wCount.Body.String())
	}
	var countResp struct {
		InputTokens int `json:"input_tokens"`
	}
	if err := json.Unmarshal(wCount.Body.Bytes(), &countResp); err != nil {
		t.Fatal(err)
	}
	if countResp.InputTokens < 1600 || countResp.InputTokens > 2200 {
		t.Fatalf("expected structured media token estimate around ~1630, got %d", countResp.InputTokens)
	}

	respReqBody := `{"model":"gemini-4-carbon","input":"update file","tools":[{"type":"custom","name":"apply_patch","description":"patch files","format":{"type":"grammar","syntax":"lark","definition":"start: patch"}}]}`
	wResp := httptest.NewRecorder()
	reqResp := httptest.NewRequest("POST", "/v1/responses", strings.NewReader(respReqBody))
	handler.ServeHTTP(wResp, reqResp)
	if wResp.Code != http.StatusOK {
		t.Fatalf("/v1/responses custom tool failed: %d %s", wResp.Code, wResp.Body.String())
	}
	var parsedResp struct {
		Output []struct {
			Type  string `json:"type"`
			Name  string `json:"name"`
			Input string `json:"input"`
		} `json:"output"`
	}
	if err := json.Unmarshal(wResp.Body.Bytes(), &parsedResp); err != nil {
		t.Fatal(err)
	}
	if len(parsedResp.Output) != 1 || parsedResp.Output[0].Type != "custom_tool_call" || !strings.Contains(parsedResp.Output[0].Input, "*** Update File: a.go") {
		t.Fatalf("expected custom_tool_call with unwrapped patch input, got: %s", wResp.Body.String())
	}

	if got := extractCustomToolInput(`{"input":""}`); got != "" {
		t.Fatalf("expected empty input string to unwrap to empty string, got %q", got)
	}

	oaiCfg := &config.Config{
		Port:            "8088",
		DefaultModel:    "gemini-3.1-pro",
		ActiveProviders: []string{"openrouter"},
		Providers: []config.ProviderConfig{
			{Name: "openrouter", Type: "openai_compatible", BaseURL: "https://openrouter.ai/api/v1", APIKey: "sk-or", Models: []string{"gemini-3.1-pro"}},
		},
	}
	oaiClient := &http.Client{Transport: responseTransport(func(r *http.Request) (*http.Response, error) {
		sse := strings.Join([]string{
			`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_stream_sig_1","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"a.go\"}"},"extra_content":{"google":{"thought_signature":"sig_stream_keep"}}}]}}]}`,
			`data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
			`data: [DONE]`,
		}, "\n\n") + "\n\n"
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(sse)), Header: make(http.Header)}, nil
	})}
	oaiSrv := NewServer(oaiCfg, router.NewRouter(oaiCfg, oaiClient, nil, adapter.NewRegistry()), nil, oaiClient, nil, "")
	wChatStream := httptest.NewRecorder()
	reqChatStream := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"gemini-3.1-pro","stream":true,"messages":[{"role":"user","content":"read a.go"}]}`))
	oaiSrv.Routes().ServeHTTP(wChatStream, reqChatStream)
	if wChatStream.Code != http.StatusOK || !strings.Contains(wChatStream.Body.String(), `"thought_signature":"sig_stream_keep"`) {
		t.Fatalf("expected handleChatStream to preserve extra_content.google.thought_signature, got %d: %s", wChatStream.Code, wChatStream.Body.String())
	}
}

func TestSecurityOriginNullDNSRebindingAndConfigOnlyAgentAPI(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("GATEWAY_DATA_DIR", tmpDir)

	cfg := &config.Config{
		Host:            "127.0.0.1",
		Port:            "8088",
		DefaultModel:    "gemini-4-carbon",
		ActiveProviders: []string{"studio"},
		Providers: []config.ProviderConfig{
			{Name: "studio", Type: "google_ai_studio", APIKey: "k1", Models: []string{"gemini-4-carbon"}},
		},
	}
	client := &http.Client{}
	srv := NewServer(cfg, router.NewRouter(cfg, client, nil, adapter.NewRegistry()), nil, client, nil, "")
	handler := srv.Routes()

	wNullOrigin := httptest.NewRecorder()
	reqNullOrigin := httptest.NewRequest("POST", "/api/config", strings.NewReader(`{"default_model":"pwned"}`))
	reqNullOrigin.RemoteAddr = "127.0.0.1:54321"
	reqNullOrigin.Header.Set("Origin", "null")
	handler.ServeHTTP(wNullOrigin, reqNullOrigin)
	if wNullOrigin.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for Origin: null CSRF attack, got %d", wNullOrigin.Code)
	}

	wRebind := httptest.NewRecorder()
	reqRebind := httptest.NewRequest("GET", "/api/config", nil)
	reqRebind.RemoteAddr = "127.0.0.1:54321"
	reqRebind.Host = "attacker-rebind.com:8088"
	handler.ServeHTTP(wRebind, reqRebind)
	if wRebind.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for DNS rebinding Host header, got %d", wRebind.Code)
	}

	wApplyAgy := httptest.NewRecorder()
	reqApplyAgy := httptest.NewRequest("POST", "/api/agents/apply", strings.NewReader(`{"agent":"agy","model":"gemini-2.5-pro"}`))
	reqApplyAgy.RemoteAddr = "127.0.0.1:54321"
	handler.ServeHTTP(wApplyAgy, reqApplyAgy)
	if wApplyAgy.Code != http.StatusOK {
		t.Fatalf("expected 200 when applying gateway takeover to agy, got %d: %s", wApplyAgy.Code, wApplyAgy.Body.String())
	}
	wAgentsAfterApply := httptest.NewRecorder()
	reqAgentsAfterApply := httptest.NewRequest("GET", "/api/agents", nil)
	reqAgentsAfterApply.RemoteAddr = "127.0.0.1:54321"
	handler.ServeHTTP(wAgentsAfterApply, reqAgentsAfterApply)
	if !strings.Contains(wAgentsAfterApply.Body.String(), `"id":"agy"`) || !strings.Contains(wAgentsAfterApply.Body.String(), `"active_mode":"gateway"`) {
		t.Fatalf("expected agy active_mode=gateway after apply, got: %s", wAgentsAfterApply.Body.String())
	}

	savePayload := `{"agent":"agy","auth_mode":"gemini-api-key","api_key":"AIzaSyOfficialTestKey9876","model":"gemini-2.5-pro"}`
	wSaveAgy := httptest.NewRecorder()
	reqSaveAgy := httptest.NewRequest("POST", "/api/agents/config-only", strings.NewReader(savePayload))
	reqSaveAgy.RemoteAddr = "127.0.0.1:54321"
	handler.ServeHTTP(wSaveAgy, reqSaveAgy)
	if wSaveAgy.Code != http.StatusOK {
		t.Fatalf("POST /api/agents/config-only failed: %d %s", wSaveAgy.Code, wSaveAgy.Body.String())
	}

	wGetAgy := httptest.NewRecorder()
	reqGetAgy := httptest.NewRequest("GET", "/api/agents/config-only?agent=agy", nil)
	reqGetAgy.RemoteAddr = "127.0.0.1:54321"
	handler.ServeHTTP(wGetAgy, reqGetAgy)
	if wGetAgy.Code != http.StatusOK {
		t.Fatalf("GET /api/agents/config-only failed: %d %s", wGetAgy.Code, wGetAgy.Body.String())
	}
	if strings.Contains(wGetAgy.Body.String(), "AIzaSyOfficialTestKey9876") {
		t.Fatalf("GET /api/agents/config-only leaked unmasked API key: %s", wGetAgy.Body.String())
	}
	if !strings.Contains(wGetAgy.Body.String(), `"has_api_key":true`) || !strings.Contains(wGetAgy.Body.String(), `"model":"gemini-2.5-pro"`) {
		t.Fatalf("unexpected GET /api/agents/config-only response: %s", wGetAgy.Body.String())
	}
}

func TestMultiAccountGatewayProvidersUnlimitedAndSingleSelectImport(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("GATEWAY_DATA_DIR", tmpDir)

	cfg := &config.Config{
		Host:            "127.0.0.1",
		Port:            "8088",
		DefaultModel:    "gemini-2.5-pro",
		AffinityPolicy:  "round_robin",
		ActiveProviders: []string{"gcp-acc-1", "gcp-acc-2"},
		Providers: []config.ProviderConfig{
			{
				Name:      "gcp-acc-1",
				Label:     "GCP Personal API Key Account",
				Type:      "gcp_vertex_ai",
				AuthType:  "api_key",
				ProjectID: "proj-1",
				APIKey:    "AQ.secret-gcp-1111",
				Models:    []string{"gemini-2.5-pro"},
			},
			{
				Name:            "gcp-acc-2",
				Label:           "GCP Service Account",
				Type:            "gcp_vertex_ai",
				AuthType:        "credentials_json",
				ProjectID:       "proj-2",
				Location:        "us-central1",
				CredentialsJSON: `{"type":"service_account","project_id":"proj-2","client_email":"sa@proj-2.iam.gserviceaccount.com","private_key":"-----BEGIN PRIVATE KEY-----\ndummy\n-----END PRIVATE KEY-----\n"}`,
				Models:          []string{"gemini-2.5-pro"},
			},
		},
	}

	client := &http.Client{Transport: responseTransport(func(r *http.Request) (*http.Response, error) {
		body := `{"candidates":[{"finishReason":"STOP","content":{"role":"model","parts":[{"text":"ok"}]}}]}`
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
	})}
	rtr := router.NewRouter(cfg, client, nil, adapter.NewRegistry())
	srv := NewServer(cfg, rtr, nil, client, nil, "")
	handler := srv.Routes()

	candsBoth, err := rtr.ResolveRoute("gemini-2.5-pro", true)
	if err != nil || len(candsBoth) != 2 {
		t.Fatalf("expected gateway mode to allow both GCP accounts active simultaneously, got %d (err=%v)", len(candsBoth), err)
	}

	cfgSingle := cfg.Clone()
	cfgSingle.ActiveProviders = []string{"gcp-acc-1"}
	rtr.UpdateConfig(cfgSingle)
	candsSingle, err := rtr.ResolveRoute("gemini-2.5-pro", true)
	if err != nil || len(candsSingle) != 1 || candsSingle[0].Name != "gcp-acc-1" {
		t.Fatalf("expected only gcp-acc-1 active after user toggle, got: %+v (err=%v)", candsSingle, err)
	}

	// Direct provider mode allows only one active provider per agent.
	wApply1 := httptest.NewRecorder()
	reqApply1 := httptest.NewRequest("POST", "/api/agents/apply-provider", strings.NewReader(`{"agent":"agy","provider":"gcp-acc-1"}`))
	reqApply1.RemoteAddr = "127.0.0.1:54321"
	handler.ServeHTTP(wApply1, reqApply1)
	if wApply1.Code != http.StatusOK {
		t.Fatalf("apply-provider gcp-acc-1 failed: %d %s", wApply1.Code, wApply1.Body.String())
	}

	wApply2 := httptest.NewRecorder()
	reqApply2 := httptest.NewRequest("POST", "/api/agents/apply-provider", strings.NewReader(`{"agent":"agy","provider":"gcp-acc-2"}`))
	reqApply2.RemoteAddr = "127.0.0.1:54321"
	handler.ServeHTTP(wApply2, reqApply2)
	if wApply2.Code != http.StatusOK {
		t.Fatalf("apply-provider gcp-acc-2 failed: %d %s", wApply2.Code, wApply2.Body.String())
	}

	wAgents := httptest.NewRecorder()
	reqAgents := httptest.NewRequest("GET", "/api/agents", nil)
	reqAgents.RemoteAddr = "127.0.0.1:54321"
	handler.ServeHTTP(wAgents, reqAgents)
	if wAgents.Code != http.StatusOK || !strings.Contains(wAgents.Body.String(), `"active_provider":"gcp-acc-2"`) {
		t.Fatalf("expected agy active_provider=gcp-acc-2, got: %s", wAgents.Body.String())
	}
}

func TestAgentDirectCustomBaseURLProtocolGuardAndRestoreAPI(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmpDir, ".config"))
	t.Setenv("GATEWAY_DATA_DIR", filepath.Join(tmpDir, ".gemini-proxy"))

	cfg := &config.Config{
		Host:            "127.0.0.1",
		Port:            "8088",
		DefaultModel:    "gemini-3.8-flash",
		ActiveProviders: []string{"gcp", "openai-resp", "deepseek"},
		Providers: []config.ProviderConfig{
			{
				Name:      "gcp",
				Type:      "gcp_vertex_ai",
				ProjectID: "proj-1",
				APIKey:    "AQ.gcp",
				Models:    []string{"gemini-3.8-flash"},
			},
			{
				Name:    "openai-resp",
				Type:    "openai_responses",
				BaseURL: "https://api.openai.com/v1",
				APIKey:  "sk-resp-key",
				Models:  []string{"gpt-5-codex", "o3"},
			},
			{
				Name:    "deepseek",
				Type:    "openai_chat",
				BaseURL: "https://api.deepseek.com/v1",
				APIKey:  "sk-ds-key",
				Models:  []string{"deepseek-chat"},
			},
		},
	}

	client := &http.Client{}
	rtr := router.NewRouter(cfg, client, nil, adapter.NewRegistry())
	srv := NewServer(cfg, rtr, nil, client, nil, "")
	handler := srv.Routes()

	for _, badProv := range []string{"gcp", "deepseek"} {
		wBad := httptest.NewRecorder()
		reqBad := httptest.NewRequest("POST", "/api/agents/apply-provider", strings.NewReader(`{"agent":"codex","provider":"`+badProv+`"}`))
		reqBad.RemoteAddr = "127.0.0.1:54321"
		handler.ServeHTTP(wBad, reqBad)
		if wBad.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 when applying incompatible provider %s to codex, got %d: %s", badProv, wBad.Code, wBad.Body.String())
		}
	}

	wBadOC := httptest.NewRecorder()
	reqBadOC := httptest.NewRequest("POST", "/api/agents/apply-provider", strings.NewReader(`{"agent":"opencode","provider":"gcp"}`))
	reqBadOC.RemoteAddr = "127.0.0.1:54321"
	handler.ServeHTTP(wBadOC, reqBadOC)
	if wBadOC.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when applying gcp to opencode, got %d: %s", wBadOC.Code, wBadOC.Body.String())
	}

	wCodexDirect := httptest.NewRecorder()
	reqCodexDirect := httptest.NewRequest("POST", "/api/agents/apply-provider", strings.NewReader(`{"agent":"codex","provider":"openai-resp","model":"o3","base_url":"https://my-dedicated-openai.example.com/v1"}`))
	reqCodexDirect.RemoteAddr = "127.0.0.1:54321"
	handler.ServeHTTP(wCodexDirect, reqCodexDirect)
	if wCodexDirect.Code != http.StatusOK {
		t.Fatalf("codex direct apply failed: %d %s", wCodexDirect.Code, wCodexDirect.Body.String())
	}

	wList := httptest.NewRecorder()
	reqList := httptest.NewRequest("GET", "/api/agents", nil)
	reqList.RemoteAddr = "127.0.0.1:54321"
	handler.ServeHTTP(wList, reqList)
	bodyList := wList.Body.String()
	if !strings.Contains(bodyList, `"active_mode":"direct_provider"`) ||
		!strings.Contains(bodyList, `"active_provider":"openai-resp"`) ||
		!strings.Contains(bodyList, `"active_model":"o3"`) ||
		!strings.Contains(bodyList, `"active_base_url":"https://my-dedicated-openai.example.com/v1"`) {
		t.Fatalf("unexpected /api/agents response after direct apply: %s", bodyList)
	}

	wTest := httptest.NewRecorder()
	reqTest := httptest.NewRequest("POST", "/api/agents/test", strings.NewReader(`{"agent":"codex"}`))
	reqTest.RemoteAddr = "127.0.0.1:54321"
	handler.ServeHTTP(wTest, reqTest)
	if wTest.Code != http.StatusOK || !strings.Contains(wTest.Body.String(), `"success":true`) {
		t.Fatalf("expected /api/agents/test success=true in direct mode, got %d: %s", wTest.Code, wTest.Body.String())
	}

	// Rotating only APIKey must preserve the agent's custom base_url override.
	cfg.Providers[1].APIKey = "sk-resp-rotated-key"
	srv.syncConfiguredAgents(cfg)
	codexKeyOnlyRaw, err := os.ReadFile(agent.GetCodexConfigPath())
	if err != nil {
		t.Fatalf("read key-synced codex config failed: %v", err)
	}
	if !strings.Contains(string(codexKeyOnlyRaw), `sk-resp-rotated-key`) ||
		!strings.Contains(string(codexKeyOnlyRaw), `https://my-dedicated-openai.example.com/v1`) {
		t.Fatalf("expected syncConfiguredAgents to update APIKey while preserving custom base_url, got:\n%s", string(codexKeyOnlyRaw))
	}

	// Changing the provider's own BaseURL propagates to the synced agent config.
	cfg.Providers[1].BaseURL = "https://rotated-openai.example.com/v1"
	srv.syncConfiguredAgents(cfg)
	codexSyncedRaw, err := os.ReadFile(agent.GetCodexConfigPath())
	if err != nil {
		t.Fatalf("read synced codex config failed: %v", err)
	}
	if !strings.Contains(string(codexSyncedRaw), `sk-resp-rotated-key`) ||
		!strings.Contains(string(codexSyncedRaw), `https://rotated-openai.example.com/v1`) {
		t.Fatalf("expected syncConfiguredAgents to update active direct_provider codex config, got:\n%s", string(codexSyncedRaw))
	}

	// If agy is externally switched to Google OAuth, syncConfiguredAgents must not overwrite it.
	wAgyApply := httptest.NewRecorder()
	reqAgyApply := httptest.NewRequest("POST", "/api/agents/apply-provider", strings.NewReader(`{"agent":"agy","provider":"gcp"}`))
	reqAgyApply.RemoteAddr = "127.0.0.1:54321"
	handler.ServeHTTP(wAgyApply, reqAgyApply)
	if wAgyApply.Code != http.StatusOK {
		t.Fatalf("apply-provider agy failed: %d %s", wAgyApply.Code, wAgyApply.Body.String())
	}
	oauthSettings := `{"model":"gemini-3.1-pro"}`
	if err := os.WriteFile(agent.GetAgyConfigPath(), []byte(oauthSettings), 0600); err != nil {
		t.Fatalf("write oauth agy settings failed: %v", err)
	}
	srv.syncConfiguredAgents(cfg)
	agyAfterSync, err := os.ReadFile(agent.GetAgyConfigPath())
	if err != nil {
		t.Fatalf("read agy settings after sync failed: %v", err)
	}
	if strings.Contains(string(agyAfterSync), `"modelProvider"`) || strings.Contains(string(agyAfterSync), `GOOGLE_GENAI_USE_VERTEXAI`) {
		t.Fatalf("expected syncConfiguredAgents not to overwrite externally switched agy OAuth config, got:\n%s", string(agyAfterSync))
	}

	wRestore := httptest.NewRecorder()
	reqRestore := httptest.NewRequest("POST", "/api/agents/restore", strings.NewReader(`{"agent":"codex"}`))
	reqRestore.RemoteAddr = "127.0.0.1:54321"
	handler.ServeHTTP(wRestore, reqRestore)
	if wRestore.Code != http.StatusOK {
		t.Fatalf("restore codex failed: %d %s", wRestore.Code, wRestore.Body.String())
	}
}
