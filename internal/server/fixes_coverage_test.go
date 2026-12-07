package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/open-free-llm-api/lapwing/internal/adapter"
	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/metrics"
	"github.com/open-free-llm-api/lapwing/internal/model"
	"github.com/open-free-llm-api/lapwing/internal/router"
	"github.com/open-free-llm-api/lapwing/web"
)

func newLocalReq(method, target string, body io.Reader) *http.Request {
	req := httptest.NewRequest(method, target, body)
	req.RemoteAddr = "127.0.0.1:54321"
	return req
}

func TestStrictLocalhostDashboardAndAdminAPI(t *testing.T) {
	cfg := &config.Config{
		Host:            "0.0.0.0",
		Port:            "8088",
		AllowLAN:        true,
		APIKey:          "sk-gw-lan",
		DefaultModel:    "m1",
		ActiveProviders: []string{"p1"},
		Providers: []config.ProviderConfig{
			{Name: "p1", Type: "openai_compatible", BaseURL: "https://mock.local/v1", APIKey: "k", Models: []string{"m1"}},
		},
	}
	client := &http.Client{Transport: responseTransport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: 200,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(`{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)),
		}, nil
	})}
	s := NewServer(cfg, router.NewRouter(cfg, client, nil, adapter.NewRegistry()), nil, client, adapter.NewRegistry(), "")
	handler := s.Routes()

	// 1. Even with AllowLAN=true and valid API key, remote LAN IPs and httptest default IP are blocked from Dashboard & /api/*
	blockedPaths := []struct {
		method string
		path   string
	}{
		{"GET", "/"},
		{"GET", "/dashboard"},
		{"GET", "/assets/index.js"},
		{"GET", "/providers"},
		{"GET", "/api/health"},
		{"GET", "/api/config"},
		{"GET", "/api/stats"},
		{"GET", "/api/models"},
		{"POST", "/api/playground/chat"},
		{"POST", "/api/open-external"},
	}
	for _, remote := range []string{"192.168.1.50:12345", "192.0.2.1:1234"} {
		for _, bp := range blockedPaths {
			w := httptest.NewRecorder()
			req := httptest.NewRequest(bp.method, bp.path, strings.NewReader(`{}`))
			req.RemoteAddr = remote
			req.Header.Set("Authorization", "Bearer sk-gw-lan")
			handler.ServeHTTP(w, req)
			if w.Code != http.StatusForbidden {
				t.Fatalf("expected 403 for remote=%s %s %s, got %d: %s", remote, bp.method, bp.path, w.Code, w.Body.String())
			}
			if !strings.Contains(w.Body.String(), "dashboard and admin API are restricted to localhost") {
				t.Fatalf("unexpected 403 body for %s %s: %s", bp.method, bp.path, w.Body.String())
			}
		}
	}

	// 2. Proxy inference/model endpoints ARE allowed over LAN when listenAllowLAN=true (with API key auth)
	for _, tc := range []struct {
		method string
		path   string
		body   string
	}{
		{"GET", "/v1/models", ""},
		{"GET", "/models", ""},
		{"POST", "/v1/chat/completions", `{"model":"m1","messages":[{"role":"user","content":"hi"}]}`},
	} {
		wUnauth := httptest.NewRecorder()
		reqUnauth := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		reqUnauth.RemoteAddr = "192.168.1.50:12345"
		handler.ServeHTTP(wUnauth, reqUnauth)
		if wUnauth.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 without key for LAN %s %s, got %d", tc.method, tc.path, wUnauth.Code)
		}

		wAuth := httptest.NewRecorder()
		reqAuth := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		reqAuth.RemoteAddr = "192.168.1.50:12345"
		reqAuth.Header.Set("Authorization", "Bearer sk-gw-lan")
		handler.ServeHTTP(wAuth, reqAuth)
		if wAuth.Code != http.StatusOK {
			t.Fatalf("expected 200 with key for LAN %s %s, got %d: %s", tc.method, tc.path, wAuth.Code, wAuth.Body.String())
		}
	}

	// 3. When listenAllowLAN=false (even if unsaved cfg.AllowLAN=true), real LAN IP is blocked on /v1/* too
	cfgNoLAN := &config.Config{Host: "127.0.0.1", Port: "8088", AllowLAN: false}
	sNoLAN := NewServer(cfgNoLAN, router.NewRouter(cfgNoLAN, client, nil, adapter.NewRegistry()), nil, client, adapter.NewRegistry(), "")
	// Mutate sNoLAN.cfg.AllowLAN=true (unsaved/before restart) -> runtime gating must still follow sNoLAN.listenAllowLAN (false)
	sNoLAN.mu.Lock()
	sNoLAN.cfg.AllowLAN = true
	sNoLAN.mu.Unlock()
	wLANDisabled := httptest.NewRecorder()
	reqLANDisabled := httptest.NewRequest("GET", "/v1/models", nil)
	reqLANDisabled.RemoteAddr = "192.168.1.50:12345"
	sNoLAN.Routes().ServeHTTP(wLANDisabled, reqLANDisabled)
	if wLANDisabled.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on /v1/models when listenAllowLAN=false, got %d", wLANDisabled.Code)
	}

	// 4. Localhost (127.0.0.1 and ::1) accesses Dashboard & /api/health cleanly
	for _, localAddr := range []string{"127.0.0.1:54321", "[::1]:54321"} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest("GET", "/api/health", nil)
		req.RemoteAddr = localAddr
		handler.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200 for local=%s /api/health, got %d: %s", localAddr, w.Code, w.Body.String())
		}
	}
}

func TestEmbeddedDistFSReadUsesForwardSlashes(t *testing.T) {
	// Change cwd to an empty temp dir so physical web/dist is not found and embedded web.GetDistFS() branch runs
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })
	if err := os.Chdir(t.TempDir()); err != nil {
		t.Fatal(err)
	}

	cfg := &config.Config{Host: "127.0.0.1", Port: "8088"}
	s := NewServer(cfg, router.NewRouter(cfg, http.DefaultClient, nil, adapter.NewRegistry()), nil, http.DefaultClient, nil, "")
	handler := s.Routes()

	wRoot := httptest.NewRecorder()
	handler.ServeHTTP(wRoot, newLocalReq("GET", "/", nil))
	if wRoot.Code != http.StatusOK || !strings.Contains(wRoot.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("expected 200 text/html for embedded /, got %d %s", wRoot.Code, wRoot.Header().Get("Content-Type"))
	}

	var jsAssetPath string
	if entries, err := fs.ReadDir(web.GetDistFS(), "assets"); err == nil {
		for _, entry := range entries {
			if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".js") {
				jsAssetPath = "/assets/" + entry.Name()
				break
			}
		}
	}
	if jsAssetPath == "" {
		t.Fatalf("expected at least one embedded .js asset under web/dist/assets")
	}

	wJS := httptest.NewRecorder()
	handler.ServeHTTP(wJS, newLocalReq("GET", jsAssetPath, nil))
	if wJS.Code != http.StatusOK || !strings.Contains(wJS.Header().Get("Content-Type"), "javascript") {
		t.Fatalf("expected 200 javascript for embedded %s, got %d %s", jsAssetPath, wJS.Code, wJS.Header().Get("Content-Type"))
	}

	wSPA := httptest.NewRecorder()
	handler.ServeHTTP(wSPA, newLocalReq("GET", "/agents/overview", nil))
	if wSPA.Code != http.StatusOK || !strings.Contains(wSPA.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("expected 200 SPA fallback from embedded FS, got %d", wSPA.Code)
	}
}

func TestAdminMethodEnforcementConfigStateAndOpenExternal(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("GATEWAY_DATA_DIR", tmpDir)
	explicitCfgPath := filepath.Join(tmpDir, "custom-gateway.toml")
	_ = os.WriteFile(explicitCfgPath, []byte("host = \"0.0.0.0\"\nport = \"8088\"\nallow_lan = true\ndefault_model = \"m1\"\n"), 0o600)

	cfg, err := config.LoadConfig(explicitCfgPath)
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := metrics.InitMetrics(filepath.Join(tmpDir, "gateway.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	s := NewServer(cfg, router.NewRouter(cfg, http.DefaultClient, mgr, adapter.NewRegistry()), mgr, http.DefaultClient, adapter.NewRegistry(), explicitCfgPath)
	handler := s.Routes()

	// 1. POST enforcement on state-mutating endpoints
	postOnlyPaths := []string{
		"/api/gateway/reload",
		"/api/gateway/toggle",
		"/api/gateway/stop",
		"/api/agents/restore",
		"/api/agents/test",
		"/api/agents/launch-terminal",
		"/api/providers/test",
		"/api/open-external",
	}
	for _, p := range postOnlyPaths {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, newLocalReq("GET", p, nil))
		if w.Code != http.StatusMethodNotAllowed {
			t.Fatalf("expected 405 on GET %s, got %d: %s", p, w.Code, w.Body.String())
		}
	}

	// 2. GET /api/health & GET /api/config report listening state + platform + version
	wHealth := httptest.NewRecorder()
	handler.ServeHTTP(wHealth, newLocalReq("GET", "/api/health", nil))
	var healthMap map[string]interface{}
	_ = json.Unmarshal(wHealth.Body.Bytes(), &healthMap)
	if healthMap["listen_port"] != "8088" || healthMap["listen_allow_lan"] != true || healthMap["pending_restart"] != false || healthMap["host_os"] != runtime.GOOS || healthMap["host_arch"] != runtime.GOARCH || healthMap["version"] == "" {
		t.Fatalf("unexpected /api/health payload: %+v", healthMap)
	}

	// 3. POST /api/config with allow_lan=false resets Host="0.0.0.0" -> "127.0.0.1" and writes to explicitCfgPath
	wSave := httptest.NewRecorder()
	handler.ServeHTTP(wSave, newLocalReq("POST", "/api/config", strings.NewReader(`{"allow_lan":false,"port":"9099"}`)))
	if wSave.Code != http.StatusOK || !strings.Contains(wSave.Body.String(), `"restart_required":true`) {
		t.Fatalf("expected 200 & restart_required:true, got %d: %s", wSave.Code, wSave.Body.String())
	}
	reloaded, err := config.LoadConfig(explicitCfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.AllowLAN || reloaded.Host != "127.0.0.1" || reloaded.Port != "9099" {
		t.Fatalf("expected Host reset to 127.0.0.1, AllowLAN=false, Port=9099 in %s, got %+v", explicitCfgPath, reloaded)
	}

	// Reload from explicitCfgPath reports restart_required=true since listening state is still 8088 / AllowLAN=true
	wReload := httptest.NewRecorder()
	handler.ServeHTTP(wReload, newLocalReq("POST", "/api/gateway/reload", nil))
	if wReload.Code != http.StatusOK || !strings.Contains(wReload.Body.String(), `"restart_required":true`) {
		t.Fatalf("expected reload restart_required:true, got %d: %s", wReload.Code, wReload.Body.String())
	}

	// 4. SyncLaunchAtLogin error is surfaced instead of swallowed
	origSync := syncLaunchAtLoginFn
	t.Cleanup(func() { syncLaunchAtLoginFn = origSync })
	syncLaunchAtLoginFn = func(bool) error { return errors.New("launchd denied") }
	wSyncErr := httptest.NewRecorder()
	handler.ServeHTTP(wSyncErr, newLocalReq("POST", "/api/config", strings.NewReader(`{"launch_at_login":false}`)))
	if wSyncErr.Code != http.StatusInternalServerError || !strings.Contains(wSyncErr.Body.String(), "launchd denied") {
		t.Fatalf("expected 500 surfacing SyncLaunchAtLogin error, got %d: %s", wSyncErr.Code, wSyncErr.Body.String())
	}

	// 5. POST /api/open-external validates scheme and launches asynchronously via hook
	var openedURL string
	origOpen := openExternalStarter
	t.Cleanup(func() { openExternalStarter = origOpen })
	openExternalStarter = func(u string) error { openedURL = u; return nil }

	for _, bad := range []string{`{"url":"file:///etc/passwd"}`, `{"url":"javascript:alert(1)"}`, `{"url":""}`} {
		wBad := httptest.NewRecorder()
		handler.ServeHTTP(wBad, newLocalReq("POST", "/api/open-external", strings.NewReader(bad)))
		if wBad.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for bad external url %s, got %d", bad, wBad.Code)
		}
	}
	wGood := httptest.NewRecorder()
	handler.ServeHTTP(wGood, newLocalReq("POST", "/api/open-external", strings.NewReader(`{"url":"https://example.com/docs"}`)))
	if wGood.Code != http.StatusOK || openedURL != "https://example.com/docs" {
		t.Fatalf("expected 200 & openedURL=https://example.com/docs, got %d %q", wGood.Code, openedURL)
	}

	// 6. CORS Allow-Headers includes X-No-Fallback & X-Test
	wOpt := httptest.NewRecorder()
	handler.ServeHTTP(wOpt, newLocalReq("OPTIONS", "/v1/chat/completions", nil))
	allowHdrs := wOpt.Header().Get("Access-Control-Allow-Headers")
	if !strings.Contains(allowHdrs, "X-No-Fallback") || !strings.Contains(allowHdrs, "X-Test") {
		t.Fatalf("expected X-No-Fallback & X-Test in CORS headers, got %q", allowHdrs)
	}
}

func TestAPIContractsRedactionProbeSkipAndErrorClassification(t *testing.T) {
	cfg := &config.Config{
		Host:            "127.0.0.1",
		Port:            "8088",
		ActiveProviders: []string{"studio-custom", "prov-test"},
		Providers: []config.ProviderConfig{
			{Name: "studio-custom", Type: "google_ai_studio", BaseURL: "https://custom-studio.example.com", APIKey: "AIzaSecretStudioKey99"},
			{
				Name:    "prov-test",
				Type:    "openai_compatible",
				BaseURL: "https://mock.test/v1",
				APIKey:  "sk-prov-secret",
				Models:  []string{"imagen-3.0-generate-002", "disabled-chat", "gpt-4.1"},
				ModelStatus: map[string]config.ModelHealth{
					"disabled-chat": {Available: false},
				},
			},
		},
	}

	var testedModel string
	var fetchedStudioURL string
	client := &http.Client{Transport: responseTransport(func(r *http.Request) (*http.Response, error) {
		if strings.Contains(r.URL.Host, "custom-studio.example.com") {
			fetchedStudioURL = r.URL.String()
			return nil, errors.New("connect failed to " + r.URL.String())
		}
		b, _ := io.ReadAll(r.Body)
		var payload map[string]interface{}
		_ = json.Unmarshal(b, &payload)
		testedModel, _ = payload["model"].(string)
		return &http.Response{
			StatusCode: 200,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(`{"choices":[{"message":{"role":"assistant","content":"pong"},"finish_reason":"stop"}]}`)),
		}, nil
	})}

	// 1. Empty /v1/models returns "data": [] (never null)
	emptyCfg := &config.Config{Host: "127.0.0.1", Port: "8088"}
	sEmpty := NewServer(emptyCfg, router.NewRouter(emptyCfg, client, nil, adapter.NewRegistry()), nil, client, adapter.NewRegistry(), "")
	wModels := httptest.NewRecorder()
	sEmpty.Routes().ServeHTTP(wModels, newLocalReq("GET", "/v1/models", nil))
	if !strings.Contains(wModels.Body.String(), `"data":[]`) {
		t.Fatalf("expected empty models list as data:[], got %s", wModels.Body.String())
	}

	s := NewServer(cfg, router.NewRouter(cfg, client, nil, adapter.NewRegistry()), nil, client, adapter.NewRegistry(), "")
	handler := s.Routes()

	// 2. OpenAI JSON errors on /v1/responses and /v1/chat/completions 400/405
	for _, ep := range []string{"/v1/responses", "/v1/chat/completions"} {
		w405 := httptest.NewRecorder()
		handler.ServeHTTP(w405, newLocalReq("GET", ep, nil))
		var e405 map[string]map[string]interface{}
		if w405.Code != http.StatusMethodNotAllowed || json.Unmarshal(w405.Body.Bytes(), &e405) != nil || e405["error"]["code"] != "method_not_allowed" {
			t.Fatalf("expected OpenAI JSON 405 on %s, got %d: %s", ep, w405.Code, w405.Body.String())
		}
		w400 := httptest.NewRecorder()
		handler.ServeHTTP(w400, newLocalReq("POST", ep, strings.NewReader("{bad json")))
		var e400 map[string]map[string]interface{}
		if w400.Code != http.StatusBadRequest || json.Unmarshal(w400.Body.Bytes(), &e400) != nil || e400["error"]["code"] != "invalid_json" {
			t.Fatalf("expected OpenAI JSON 400 on %s, got %d: %s", ep, w400.Code, w400.Body.String())
		}
	}

	// 3. handleAPIFetchModels respects custom google_ai_studio base_url and redacts ?key=
	wStudio := httptest.NewRecorder()
	handler.ServeHTTP(wStudio, newLocalReq("POST", "/api/providers/fetch-models", strings.NewReader(`{"name":"studio-custom","type":"google_ai_studio"}`)))
	if !strings.HasPrefix(fetchedStudioURL, "https://custom-studio.example.com/v1beta/models") {
		t.Fatalf("expected custom google_ai_studio base_url, got %q", fetchedStudioURL)
	}
	if strings.Contains(wStudio.Body.String(), "AIzaSecretStudioKey99") {
		t.Fatalf("fetch-models leaked API key in error response: %s", wStudio.Body.String())
	}

	// 4. handleAPIProviderTest picks first available chat model (skipping imagen & disabled-chat)
	wProvTest := httptest.NewRecorder()
	handler.ServeHTTP(wProvTest, newLocalReq("POST", "/api/providers/test", strings.NewReader(`{"provider":"prov-test"}`)))
	if wProvTest.Code != http.StatusOK || testedModel != "gpt-4.1" {
		t.Fatalf("expected provider test to pick gpt-4.1, got code=%d model=%q body=%s", wProvTest.Code, testedModel, wProvTest.Body.String())
	}

	// 5. handleAPIModelTest skips image_gen / tts / computer_use
	for _, nonChat := range []string{"imagen-3.0-generate-002", "gemini-2.5-flash-tts", "gemini-2.5-computer-use-preview"} {
		wSkip := httptest.NewRecorder()
		handler.ServeHTTP(wSkip, newLocalReq("POST", "/api/models/test", strings.NewReader(`{"provider":"prov-test","model":"`+nonChat+`"}`)))
		if wSkip.Code != http.StatusOK || !strings.Contains(wSkip.Body.String(), `"status":"skipped"`) {
			t.Fatalf("expected model %s to be skipped, got %d: %s", nonChat, wSkip.Code, wSkip.Body.String())
		}
	}

	// 6. IPv6 proxy host in handleAPIProxyTest does not fail with "missing port in address"
	wIPv6 := httptest.NewRecorder()
	handler.ServeHTTP(wIPv6, newLocalReq("POST", "/api/proxy/test", strings.NewReader(`{"proxy_url":"http://[::1]"}`)))
	if strings.Contains(wIPv6.Body.String(), "missing port in address") {
		t.Fatalf("IPv6 proxy_url failed port join: %s", wIPv6.Body.String())
	}

	// 7. classifyUpstreamError does not false-positive on IDs containing 429/401/403
	for _, msg := range []string{"upstream error request_id=429001", "call_40123 failed", "context 4038 tokens"} {
		code, _, _ := classifyUpstreamError(errors.New(msg))
		if code != http.StatusBadGateway {
			t.Fatalf("expected 502 for non-status number %q, got %d", msg, code)
		}
	}
}

type blockingStreamAdapter struct {
	delay         time.Duration
	chunkToEmit   *model.StreamChunk
	finalResult   *model.ModelResult
	capturedReqFn func(model.CodexRequest)
}

func (b *blockingStreamAdapter) Execute(ctx context.Context, _ *http.Client, _ config.ProviderConfig, _ string, req model.CodexRequest) (*model.ModelResult, error) {
	if b.capturedReqFn != nil {
		b.capturedReqFn(req)
	}
	return b.finalResult, nil
}

func (b *blockingStreamAdapter) ExecuteStream(ctx context.Context, _ *http.Client, _ config.ProviderConfig, _ string, req model.CodexRequest, onChunk func(model.StreamChunk) error) (*model.ModelResult, error) {
	if b.capturedReqFn != nil {
		b.capturedReqFn(req)
	}
	if b.chunkToEmit != nil && onChunk != nil {
		if err := onChunk(*b.chunkToEmit); err != nil {
			return nil, err
		}
	}
	if b.delay > 0 {
		select {
		case <-time.After(b.delay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return b.finalResult, nil
}

func TestAnthropicAndChatStreamEdgeCasesAndHeaders(t *testing.T) {
	origInterval := anthropicKeepAliveInterval
	anthropicKeepAliveInterval = 20 * time.Millisecond
	t.Cleanup(func() { anthropicKeepAliveInterval = origInterval })

	var lastReq model.CodexRequest
	var sawPing atomic.Bool
	mockAdp := &blockingStreamAdapter{
		delay: 65 * time.Millisecond,
		chunkToEmit: &model.StreamChunk{
			ReasoningText: "thinking hard...",
		},
		finalResult: &model.ModelResult{
			ProviderUsed:  "mock",
			ReasoningText: "thinking hard...",
			ToolCalls: []model.OpenAIToolCall{
				{
					ID:   "toolu_unstreamed_1",
					Type: "function",
					Function: model.OpenAIFunctionCallDesc{
						Name:      "bash",
						Arguments: "ls -la", // non-object JSON -> wrapped into {"input":"ls -la"}
					},
				},
			},
			FinishReason: "tool_calls",
		},
		capturedReqFn: func(req model.CodexRequest) {
			lastReq = req
		},
	}

	cfg := &config.Config{
		Host:            "127.0.0.1",
		Port:            "8088",
		ActiveProviders: []string{"mock"},
		Providers: []config.ProviderConfig{
			{Name: "mock", Type: "mock_stream", Models: []string{"claude-sonnet-4-5", "gpt-4.1"}},
		},
	}
	adapters := map[string]adapter.UpstreamAdapter{"mock_stream": mockAdp}
	s := NewServer(cfg, router.NewRouter(cfg, http.DefaultClient, nil, adapters), nil, http.DefaultClient, adapters, "")
	handler := s.Routes()

	// 1. Anthropic stream: keep-alive ping during thinking pause + fallback res.ToolCalls when nextBlockIdx > 0 + wrap non-object args
	wAnth := httptest.NewRecorder()
	reqAnth := newLocalReq("POST", "/v1/messages", strings.NewReader(`{"model":"claude-sonnet-4-5","stream":true,"messages":[{"role":"user","content":"hi"}]}`))
	reqAnth.Header.Set("X-No-Fallback", "true")
	reqAnth.Header.Set("X-Target-Provider", "auto")
	handler.ServeHTTP(wAnth, reqAnth)
	body := wAnth.Body.String()
	if strings.Contains(body, "event: ping") {
		sawPing.Store(true)
	}
	if !sawPing.Load() {
		t.Fatalf("expected SSE ping event during thinking pause, got:\n%s", body)
	}
	if !strings.Contains(body, `"id":"toolu_unstreamed_1"`) || !strings.Contains(body, `"stop_reason":"tool_use"`) {
		t.Fatalf("expected unstreamed res.ToolCalls emitted after thinking block, got:\n%s", body)
	}
	if !strings.Contains(body, `\"input\":\"ls -la\"`) {
		t.Fatalf("expected non-object tool args wrapped as {\"input\":...}, got:\n%s", body)
	}
	if !lastReq.NoFallback || lastReq.TargetProvider != "" {
		t.Fatalf("expected NoFallback=true & normalized TargetProvider='', got NoFallback=%v TargetProvider=%q", lastReq.NoFallback, lastReq.TargetProvider)
	}

	// 2. Chat stream: emits un-streamed res.ToolCalls before finish_reason="tool_calls"
	mockAdp.delay = 0
	mockAdp.chunkToEmit = &model.StreamChunk{Text: "Checking..."}
	wChat := httptest.NewRecorder()
	reqChat := newLocalReq("POST", "/v1/chat/completions", strings.NewReader(`{"model":"gpt-4.1","stream":true,"messages":[{"role":"user","content":"hi"}]}`))
	reqChat.Header.Set("X-Target-Provider", "auto")
	handler.ServeHTTP(wChat, reqChat)
	chatBody := wChat.Body.String()
	if !strings.Contains(chatBody, `"id":"toolu_unstreamed_1"`) || !strings.Contains(chatBody, `"finish_reason":"tool_calls"`) {
		t.Fatalf("expected unstreamed tool_calls emitted before finish_reason=tool_calls, got:\n%s", chatBody)
	}
	if lastReq.TargetProvider != "" {
		t.Fatalf("expected X-Target-Provider=auto normalized to empty, got %q", lastReq.TargetProvider)
	}
}

func TestAdminOriginBlocksCrossPortLocalhostAndLANRequiresKey(t *testing.T) {
	cfg := &config.Config{
		Host:            "0.0.0.0",
		Port:            "8399",
		AllowLAN:        true,
		APIKey:          "", // intentionally empty to verify LAN auth requirement
		DefaultModel:    "m1",
		ActiveProviders: []string{"p1"},
		Providers: []config.ProviderConfig{
			{Name: "p1", Type: "openai_compatible", BaseURL: "https://mock.local/v1", APIKey: "secret-k", Models: []string{"m1"}},
		},
	}
	s := NewServer(cfg, router.NewRouter(cfg, http.DefaultClient, nil, adapter.NewRegistry()), nil, http.DefaultClient, adapter.NewRegistry(), "")
	handler := s.Routes()

	// 1. Cross-port localhost Origin (e.g. http://localhost:4321) must be blocked from reading /api/config
	wCross := httptest.NewRecorder()
	reqCross := httptest.NewRequest("GET", "/api/config", nil)
	reqCross.RemoteAddr = "127.0.0.1:54321"
	reqCross.Host = "127.0.0.1:8399"
	reqCross.Header.Set("Origin", "http://localhost:4321")
	handler.ServeHTTP(wCross, reqCross)
	if wCross.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-port localhost origin on /api/config, got %d: %s", wCross.Code, wCross.Body.String())
	}
	if got := wCross.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Fatalf("expected no Access-Control-Allow-Origin for blocked origin, got %q", got)
	}

	// 2. Same-port localhost Origin (http://localhost:8399) is allowed on /api/config
	wSame := httptest.NewRecorder()
	reqSame := httptest.NewRequest("GET", "/api/config", nil)
	reqSame.RemoteAddr = "127.0.0.1:54321"
	reqSame.Host = "127.0.0.1:8399"
	reqSame.Header.Set("Origin", "http://localhost:8399")
	handler.ServeHTTP(wSame, reqSame)
	if wSame.Code != http.StatusOK {
		t.Fatalf("expected 200 for same-port localhost origin on /api/config, got %d: %s", wSame.Code, wSame.Body.String())
	}

	// 3. When AllowLAN=true and MasterKey is empty, LAN requests to /v1/models must be rejected with 401
	wLAN := httptest.NewRecorder()
	reqLAN := httptest.NewRequest("GET", "/v1/models", nil)
	reqLAN.RemoteAddr = "192.168.1.50:12345"
	handler.ServeHTTP(wLAN, reqLAN)
	if wLAN.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated LAN /v1/models when MasterKey is empty, got %d: %s", wLAN.Code, wLAN.Body.String())
	}

	// 4. Loopback /v1/models remains allowed when MasterKey is empty
	wLocal := httptest.NewRecorder()
	reqLocal := httptest.NewRequest("GET", "/v1/models", nil)
	reqLocal.RemoteAddr = "127.0.0.1:12345"
	handler.ServeHTTP(wLocal, reqLocal)
	if wLocal.Code != http.StatusOK {
		t.Fatalf("expected 200 for loopback /v1/models when MasterKey is empty, got %d: %s", wLocal.Code, wLocal.Body.String())
	}

	// 5. Preflight OPTIONS with matching Origin and non-allowlisted Host must be blocked (DNS rebinding guard)
	wRebind := httptest.NewRecorder()
	reqRebind := httptest.NewRequest(http.MethodOptions, "/api/config", nil)
	reqRebind.RemoteAddr = "127.0.0.1:54321"
	reqRebind.Host = "evil.example:8399"
	reqRebind.Header.Set("Origin", "http://evil.example:8399")
	handler.ServeHTTP(wRebind, reqRebind)
	if wRebind.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for rebinding OPTIONS preflight, got %d: %s", wRebind.Code, wRebind.Body.String())
	}
	if got := wRebind.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Fatalf("expected empty Access-Control-Allow-Origin for rebinding preflight, got %q", got)
	}
}
