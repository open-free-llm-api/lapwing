package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-free-llm-api/lapwing/internal/adapter"
	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/metrics"
	"github.com/open-free-llm-api/lapwing/internal/router"
)

func TestVertexModelProbeUsesSavedCredentialsAndProject(t *testing.T) {
	for _, tc := range []struct{ name, field, path string }{
		{"saved", "", "/projects/saved/locations/global/"},
		{"edited", `,"project_id":"edited"`, "/projects/edited/locations/global/"},
		{"express", `,"project_id":""`, "/v1/publishers/google/"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &config.Config{Providers: []config.ProviderConfig{{Name: "gcp", Type: "gcp_vertex_ai", ProjectID: "saved", APIKey: "test-secret"}}}
			calls := 0
			client := &http.Client{Transport: responseTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				deadline, ok := r.Context().Deadline()
				if !ok || time.Until(deadline) < 9*time.Second || time.Until(deadline) > 10*time.Second {
					t.Error("model probe must use a 10-second timeout")
				}
				if !strings.Contains(r.URL.Path, tc.path) || !strings.HasSuffix(r.URL.Path, "gemini-4-argon:generateContent") {
					t.Errorf("unexpected path: %s", r.URL.Path)
				}
				if r.URL.Query().Get("key") != "test-secret" || r.URL.Query().Get("alt") != "" {
					t.Error("unexpected credentials or streaming parameter")
				}
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"candidates":[{"content":{"parts":[{"text":"pong"}]},"finishReason":"STOP"}]}`))}, nil
			})}
			s := NewServer(cfg, router.NewRouter(cfg, client, nil, adapter.NewRegistry()), nil, client, adapter.NewRegistry(), "")
			w := httptest.NewRecorder()
			s.handleAPIModelTest(w, httptest.NewRequest("POST", "/api/models/test", strings.NewReader(`{"provider":"gcp","type":"gcp_vertex_ai","api_key":"••••","model":"gemini-4-argon"`+tc.field+`}`)))
			if calls != 1 || !strings.Contains(w.Body.String(), `"status":"healthy"`) {
				t.Fatalf("calls=%d response=%s", calls, w.Body.String())
			}
		})
	}
}

func TestModelProbeUsesMinimalCostTokensAcrossProtocols(t *testing.T) {
	cfg := &config.Config{
		Providers: []config.ProviderConfig{
			{Name: "gcp", Type: "gcp_vertex_ai", ProjectID: "saved", APIKey: "test-secret", Models: []string{"gemini-4-argon"}},
			{Name: "studio", Type: "google_ai_studio", APIKey: "test-secret", Models: []string{"gemini-2.5-pro"}},
			{Name: "openrouter", Type: "openai_compatible", BaseURL: "https://openrouter.example/v1", APIKey: "sk-or", Models: []string{"deepseek/deepseek-r1", "openai/o3-mini"}},
			{Name: "anth", Type: "anthropic", BaseURL: "https://anthropic.example", APIKey: "sk-ant", Models: []string{"claude-sonnet-4-5"}},
			{Name: "oai-resp", Type: "openai_responses", BaseURL: "https://oai.example/v1", APIKey: "sk-oai", Models: []string{"gpt-5-codex"}},
		},
	}
	var captured []struct {
		url  string
		body map[string]interface{}
	}
	client := &http.Client{Transport: responseTransport(func(r *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(r.Body)
		var parsed map[string]interface{}
		_ = json.Unmarshal(raw, &parsed)
		captured = append(captured, struct {
			url  string
			body map[string]interface{}
		}{url: r.URL.String(), body: parsed})

		var respJSON string
		switch {
		case strings.Contains(r.Host, "openrouter.example"):
			respJSON = `{"choices":[{"message":{"role":"assistant","content":"p"},"finish_reason":"length"}]}`
		case strings.Contains(r.Host, "anthropic.example"):
			respJSON = `{"id":"msg_1","type":"message","role":"assistant","stop_reason":"max_tokens","content":[{"type":"text","text":"p"}],"usage":{"input_tokens":4,"output_tokens":4}}`
		case strings.Contains(r.Host, "oai.example"):
			respJSON = `{"id":"resp_1","status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[{"type":"message","content":[{"type":"output_text","text":"p"}]}]}`
		default:
			respJSON = `{"candidates":[{"content":{"parts":[{"text":"p"}]},"finishReason":"MAX_TOKENS"}]}`
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(respJSON))}, nil
	})}
	registry := adapter.NewRegistry()
	s := NewServer(cfg, router.NewRouter(cfg, client, nil, registry), nil, client, registry, "")
	handler := s.Routes()

	cases := []struct {
		provider string
		model    string
		check    func(t *testing.T, body map[string]interface{})
	}{
		{
			provider: "gcp",
			model:    "gemini-4-argon",
			check: func(t *testing.T, body map[string]interface{}) {
				gc := body["generationConfig"].(map[string]interface{})
				if gc["maxOutputTokens"] != float64(16) {
					t.Fatalf("gcp expected maxOutputTokens=16, got %v", gc["maxOutputTokens"])
				}
				tc := gc["thinkingConfig"].(map[string]interface{})
				if tc["thinkingLevel"] != "LOW" {
					t.Fatalf("gcp expected thinkingLevel=LOW, got %v", tc)
				}
			},
		},
		{
			provider: "studio",
			model:    "gemini-2.5-pro",
			check: func(t *testing.T, body map[string]interface{}) {
				gc := body["generationConfig"].(map[string]interface{})
				if gc["maxOutputTokens"] != float64(16) {
					t.Fatalf("studio expected maxOutputTokens=16, got %v", gc["maxOutputTokens"])
				}
				tc := gc["thinkingConfig"].(map[string]interface{})
				if tc["thinkingBudget"] != float64(128) {
					t.Fatalf("studio expected thinkingBudget=128, got %v", tc)
				}
			},
		},
		{
			provider: "openrouter",
			model:    "deepseek/deepseek-r1",
			check: func(t *testing.T, body map[string]interface{}) {
				if body["max_tokens"] != float64(4) {
					t.Fatalf("openrouter chat expected max_tokens=4, got %v", body["max_tokens"])
				}
			},
		},
		{
			provider: "openrouter",
			model:    "openai/o3-mini",
			check: func(t *testing.T, body map[string]interface{}) {
				if body["max_completion_tokens"] != float64(16) || body["reasoning_effort"] != "low" {
					t.Fatalf("openrouter o3 expected max_completion_tokens=16 & reasoning_effort=low, got %+v", body)
				}
				if _, hasMaxTok := body["max_tokens"]; hasMaxTok {
					t.Fatalf("openrouter o3 must omit max_tokens, got %+v", body)
				}
				if _, hasTemp := body["temperature"]; hasTemp {
					t.Fatalf("openrouter o3 must omit temperature, got %+v", body)
				}
			},
		},
		{
			provider: "anth",
			model:    "claude-sonnet-4-5",
			check: func(t *testing.T, body map[string]interface{}) {
				if body["max_tokens"] != float64(4) {
					t.Fatalf("anthropic expected max_tokens=4, got %v", body["max_tokens"])
				}
				if _, hasThinking := body["thinking"]; hasThinking {
					t.Fatalf("anthropic probe must not enable extended thinking: %+v", body)
				}
			},
		},
		{
			provider: "oai-resp",
			model:    "gpt-5-codex",
			check: func(t *testing.T, body map[string]interface{}) {
				if body["max_output_tokens"] != float64(16) {
					t.Fatalf("responses expected max_output_tokens=16, got %v", body["max_output_tokens"])
				}
				rMap, _ := body["reasoning"].(map[string]interface{})
				if rMap["effort"] != "low" {
					t.Fatalf("responses expected reasoning.effort=low, got %+v", body["reasoning"])
				}
			},
		},
	}

	for i, tc := range cases {
		w := httptest.NewRecorder()
		reqBody := `{"provider":"` + tc.provider + `","model":"` + tc.model + `"}`
		r := httptest.NewRequest("POST", "/api/models/test", strings.NewReader(reqBody))
		r.RemoteAddr = "127.0.0.1:54321"
		handler.ServeHTTP(w, r)
		if w.Code != 200 || !strings.Contains(w.Body.String(), `"status":"healthy"`) {
			t.Fatalf("%s/%s probe failed: code=%d body=%s", tc.provider, tc.model, w.Code, w.Body.String())
		}
		tc.check(t, captured[i].body)
	}
	if cfg.Providers[0].ProjectID != "saved" {
		t.Fatal("probe changed live provider config")
	}
}

func TestVertexCredentialsJSONConfigMaskingSecretAndModelProbe(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("GATEWAY_DATA_DIR", tmpDir)

	dbPath := filepath.Join(tmpDir, "gateway.db")
	mgr, err := metrics.InitMetrics(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	savedCreds := `{"type":"authorized_user","client_id":"cid-saved","client_secret":"csec-saved","refresh_token":"rtok-saved","quota_project_id":"quota-saved"}`
	cfg := &config.Config{
		Port:            "8088",
		ActiveProviders: []string{"gcp"},
		Providers: []config.ProviderConfig{
			{
				Name:            "gcp",
				Type:            "gcp_vertex_ai",
				AuthType:        "credentials_json",
				ProjectID:       "saved-proj",
				Location:        "us-central1",
				CredentialsJSON: savedCreds,
				Models:          []string{"gemini-2.5-flash"},
			},
		},
	}

	var seenUpstreamURL, seenAuth string
	client := &http.Client{Transport: responseTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "oauth2.googleapis.com" {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"access_token":"ya29.probe-tok","expires_in":3600}`)),
			}, nil
		}
		seenUpstreamURL = r.URL.String()
		seenAuth = r.Header.Get("Authorization")
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(`{"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":"pong"}]}}]}`)),
		}, nil
	})}

	s := NewServer(cfg, router.NewRouter(cfg, client, mgr, adapter.NewRegistry()), mgr, client, adapter.NewRegistry(), "")
	handler := s.Routes()

	wGet := httptest.NewRecorder()
	reqGetCfg := httptest.NewRequest("GET", "/api/config", nil)
	reqGetCfg.RemoteAddr = "127.0.0.1:54321"
	handler.ServeHTTP(wGet, reqGetCfg)
	if wGet.Code != http.StatusOK || strings.Contains(wGet.Body.String(), "rtok-saved") || !strings.Contains(wGet.Body.String(), `"credentials_json":"••••••••"`) {
		t.Fatalf("expected masked credentials_json in GET /api/config, got %d: %s", wGet.Code, wGet.Body.String())
	}

	wSec := httptest.NewRecorder()
	reqSec := httptest.NewRequest("POST", "/api/providers/secret", strings.NewReader(`{"provider":"gcp"}`))
	reqSec.RemoteAddr = "127.0.0.1:54321"
	handler.ServeHTTP(wSec, reqSec)
	if wSec.Code != http.StatusOK {
		t.Fatalf("POST /api/providers/secret failed: %d %s", wSec.Code, wSec.Body.String())
	}
	var secResp map[string]string
	if err := json.Unmarshal(wSec.Body.Bytes(), &secResp); err != nil {
		t.Fatal(err)
	}
	if secResp["credentials_json"] != savedCreds {
		t.Fatalf("expected credentials_json from /api/providers/secret, got %+v", secResp)
	}

	wTest := httptest.NewRecorder()
	reqTestProbe := httptest.NewRequest("POST", "/api/models/test", strings.NewReader(`{"provider":"gcp","type":"gcp_vertex_ai","auth_type":"credentials_json","credentials_json":"••••••••","model":"gemini-2.5-flash"}`))
	reqTestProbe.RemoteAddr = "127.0.0.1:54321"
	handler.ServeHTTP(wTest, reqTestProbe)
	if wTest.Code != http.StatusOK || !strings.Contains(wTest.Body.String(), `"status":"healthy"`) {
		t.Fatalf("expected healthy probe, got %d: %s", wTest.Code, wTest.Body.String())
	}
	if seenAuth != "Bearer ya29.probe-tok" || !strings.Contains(seenUpstreamURL, "us-central1-aiplatform.googleapis.com/v1/projects/saved-proj/locations/us-central1/") {
		t.Fatalf("unexpected upstream request url=%s auth=%s", seenUpstreamURL, seenAuth)
	}

	wSSRF := httptest.NewRecorder()
	reqSSRF := httptest.NewRequest("POST", "/api/models/test", strings.NewReader(`{"provider":"gcp","type":"gcp_vertex_ai","base_url":"https://evil.example.com","credentials_json":"••••••••","model":"gemini-2.5-flash"}`))
	reqSSRF.RemoteAddr = "127.0.0.1:54321"
	handler.ServeHTTP(wSSRF, reqSSRF)
	if wSSRF.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 SSRF rejection, got %d: %s", wSSRF.Code, wSSRF.Body.String())
	}

	savePayload, _ := json.Marshal(map[string]interface{}{
		"providers": []map[string]interface{}{
			{
				"name":             "gcp",
				"type":             "gcp_vertex_ai",
				"auth_type":        "credentials_json",
				"project_id":       "saved-proj",
				"location":         "eu",
				"api_key":          "",
				"credentials_json": "••••••••",
				"models":           []string{"gemini-2.5-flash"},
			},
		},
	})
	wSave := httptest.NewRecorder()
	reqSave := httptest.NewRequest("POST", "/api/config", strings.NewReader(string(savePayload)))
	reqSave.RemoteAddr = "127.0.0.1:54321"
	handler.ServeHTTP(wSave, reqSave)
	if wSave.Code != http.StatusOK {
		t.Fatalf("POST /api/config failed: %d %s", wSave.Code, wSave.Body.String())
	}
	liveCfg := s.GetConfig()
	if liveCfg.Providers[0].CredentialsJSON != savedCreds || liveCfg.Providers[0].Location != "eu" {
		t.Fatalf("POST /api/config did not preserve credentials_json or update location: %+v", liveCfg.Providers[0])
	}
}

func TestGCPLocalADCDiscoveryAndImport(t *testing.T) {
	mgr, err := metrics.InitMetrics(filepath.Join(t.TempDir(), "metrics.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	cfg := &config.Config{Host: "0.0.0.0", AllowLAN: true}
	client := &http.Client{}
	s := NewServer(cfg, router.NewRouter(cfg, client, mgr, adapter.NewRegistry()), mgr, client, adapter.NewRegistry(), "")
	handler := s.Routes()

	emptyDir := t.TempDir()
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", "")
	t.Setenv("CLOUDSDK_CONFIG", emptyDir)

	// 1. Not found when no local ADC file exists.
	wEmpty := httptest.NewRecorder()
	reqEmpty := httptest.NewRequest("GET", "/api/providers/gcp-local-adc", nil)
	reqEmpty.RemoteAddr = "127.0.0.1:54321"
	handler.ServeHTTP(wEmpty, reqEmpty)
	if wEmpty.Code != http.StatusOK || !strings.Contains(wEmpty.Body.String(), `"found":false`) {
		t.Fatalf("expected found:false, got %d: %s", wEmpty.Code, wEmpty.Body.String())
	}

	// 2. Write valid ADC file + gcloud config_default fallback project.
	adcJSON := `{"type":"authorized_user","client_id":"cid","client_secret":"csec-secret","refresh_token":"rtok-secret"}`
	if err := os.WriteFile(filepath.Join(emptyDir, "application_default_credentials.json"), []byte(adcJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(emptyDir, "configurations"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(emptyDir, "configurations", "config_default"), []byte("[core]\nproject = detected-gcp-proj\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 3. GET returns metadata without leaking secrets.
	wGet := httptest.NewRecorder()
	reqGet := httptest.NewRequest("GET", "/api/providers/gcp-local-adc", nil)
	reqGet.RemoteAddr = "127.0.0.1:54321"
	handler.ServeHTTP(wGet, reqGet)
	if wGet.Code != http.StatusOK || !strings.Contains(wGet.Body.String(), `"found":true`) || !strings.Contains(wGet.Body.String(), `"detected-gcp-proj"`) {
		t.Fatalf("expected found:true and detected project, got %d: %s", wGet.Code, wGet.Body.String())
	}
	if strings.Contains(wGet.Body.String(), "rtok-secret") || strings.Contains(wGet.Body.String(), "csec-secret") {
		t.Fatalf("GET discovery must never leak secret material: %s", wGet.Body.String())
	}

	// 4. POST from non-localhost LAN client is blocked (403).
	wLAN := httptest.NewRecorder()
	reqLAN := httptest.NewRequest("POST", "/api/providers/gcp-local-adc", nil)
	reqLAN.RemoteAddr = "192.168.1.88:54321"
	handler.ServeHTTP(wLAN, reqLAN)
	if wLAN.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for LAN access to local ADC, got %d: %s", wLAN.Code, wLAN.Body.String())
	}

	// 5. POST from localhost returns raw credentials_json and project_id.
	wPost := httptest.NewRecorder()
	reqPost := httptest.NewRequest("POST", "/api/providers/gcp-local-adc", nil)
	reqPost.RemoteAddr = "127.0.0.1:54321"
	handler.ServeHTTP(wPost, reqPost)
	if wPost.Code != http.StatusOK || !strings.Contains(wPost.Body.String(), "rtok-secret") || !strings.Contains(wPost.Body.String(), "detected-gcp-proj") {
		t.Fatalf("expected credentials_json and project_id on localhost POST, got %d: %s", wPost.Code, wPost.Body.String())
	}
}

func TestProviderAndModelProbePersistStatusToSQLite(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "gateway.db")
	metricsMgr, err := metrics.InitMetrics(dbPath)
	if err != nil {
		t.Fatalf("InitMetrics failed: %v", err)
	}
	defer metricsMgr.Close()

	cfg := &config.Config{
		DBPath:          dbPath,
		ActiveProviders: []string{"google-gemini"},
		Providers: []config.ProviderConfig{
			{
				Name:   "google-gemini",
				Type:   "google_ai_studio",
				APIKey: "AIzaDemoSecret",
				Models: []string{"gemini-2.5-flash", "gemini-2.5-pro"},
			},
		},
	}
	if err := config.SaveSecretsAndProvidersToDB(metricsMgr.DB(), dbPath, cfg, false); err != nil {
		t.Fatalf("seed sqlite failed: %v", err)
	}

	client := &http.Client{Transport: responseTransport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: 200,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(`{"candidates":[{"content":{"parts":[{"text":"pong"}]},"finishReason":"STOP"}]}`)),
		}, nil
	})}
	registry := adapter.NewRegistry()
	s := NewServer(cfg, router.NewRouter(cfg, client, metricsMgr, registry), nil, client, registry, "")
	s.AttachMetrics(metricsMgr)

	// 1. /api/providers/test persists probed model status and updated_at to memory + SQLite.
	wProv := httptest.NewRecorder()
	s.handleAPIProviderTest(wProv, httptest.NewRequest("POST", "/api/providers/test", strings.NewReader(`{"provider":"google-gemini"}`)))
	if wProv.Code != http.StatusOK {
		t.Fatalf("provider test failed: %d %s", wProv.Code, wProv.Body.String())
	}
	var provResp struct {
		Model     string `json:"model"`
		Status    string `json:"status"`
		UpdatedAt int64  `json:"updated_at"`
	}
	if err := json.Unmarshal(wProv.Body.Bytes(), &provResp); err != nil {
		t.Fatalf("decode provider test response: %v", err)
	}
	if provResp.Status != "healthy" || provResp.Model == "" || provResp.UpdatedAt <= 0 {
		t.Fatalf("expected healthy persisted response, got %+v", provResp)
	}

	reloaded := &config.Config{DBPath: dbPath}
	if err := config.LoadSecretsAndProvidersFromDB(metricsMgr.DB(), reloaded); err != nil {
		t.Fatalf("reload sqlite failed: %v", err)
	}
	st, ok := reloaded.Providers[0].ModelStatus[provResp.Model]
	if !ok || !st.Available || st.UpdatedAt <= 0 {
		t.Fatalf("expected provider test status persisted in SQLite for %s, got %+v", provResp.Model, reloaded.Providers[0].ModelStatus)
	}

	// 2. /api/models/test without persist does NOT overwrite saved ModelStatus.
	wNoPersist := httptest.NewRecorder()
	s.handleAPIModelTest(wNoPersist, httptest.NewRequest("POST", "/api/models/test", strings.NewReader(`{"provider":"google-gemini","type":"google_ai_studio","model":"gemini-2.5-pro"}`)))
	if wNoPersist.Code != http.StatusOK {
		t.Fatalf("model test failed: %d %s", wNoPersist.Code, wNoPersist.Body.String())
	}
	if _, exists := s.GetConfig().Providers[0].ModelStatus["gemini-2.5-pro"]; exists {
		t.Fatalf("expected model test without persist=true not to mutate saved ModelStatus")
	}

	// 3. /api/models/test with persist=true saves status and updated_at to SQLite.
	wPersist := httptest.NewRecorder()
	s.handleAPIModelTest(wPersist, httptest.NewRequest("POST", "/api/models/test", strings.NewReader(`{"provider":"google-gemini","type":"google_ai_studio","model":"gemini-2.5-pro","persist":true}`)))
	if wPersist.Code != http.StatusOK {
		t.Fatalf("persisted model test failed: %d %s", wPersist.Code, wPersist.Body.String())
	}
	reloaded2 := &config.Config{DBPath: dbPath}
	if err := config.LoadSecretsAndProvidersFromDB(metricsMgr.DB(), reloaded2); err != nil {
		t.Fatalf("reload sqlite #2 failed: %v", err)
	}
	st2, ok := reloaded2.Providers[0].ModelStatus["gemini-2.5-pro"]
	if !ok || !st2.Available || st2.UpdatedAt <= 0 {
		t.Fatalf("expected persisted model test status in SQLite, got %+v", reloaded2.Providers[0].ModelStatus)
	}
}

func TestProviderTestFallsBackOnModel404AndPrefersVerified(t *testing.T) {
	cfg := &config.Config{
		ActiveProviders: []string{"nvidia-nim"},
		Providers: []config.ProviderConfig{
			{
				Name:    "nvidia-nim",
				Type:    "openai_chat",
				BaseURL: "https://nim.example/v1",
				APIKey:  "nvapi-test",
				Models:  []string{"retired/old-model", "minimaxai/minimax-m2", "moonshotai/kimi"},
			},
		},
	}

	var tried []string
	client := &http.Client{Transport: responseTransport(func(r *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		m, _ := body["model"].(string)
		tried = append(tried, m)
		if m == "retired/old-model" {
			return &http.Response{
				StatusCode: http.StatusNotFound,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader("404 page not found")),
			}, nil
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(`{"choices":[{"message":{"role":"assistant","content":"pong"}}]}`)),
		}, nil
	})}
	registry := adapter.NewRegistry()
	s := NewServer(cfg, router.NewRouter(cfg, client, nil, registry), nil, client, registry, "")

	// 1. First test hits 404 on retired/old-model, marks it unavailable, and auto-advances to minimaxai/minimax-m2.
	w1 := httptest.NewRecorder()
	s.handleAPIProviderTest(w1, httptest.NewRequest("POST", "/api/providers/test", strings.NewReader(`{"provider":"nvidia-nim"}`)))
	if w1.Code != http.StatusOK || !strings.Contains(w1.Body.String(), `"status":"healthy"`) || !strings.Contains(w1.Body.String(), `"model":"minimaxai/minimax-m2"`) {
		t.Fatalf("expected 404 fallback to healthy second model, got %d: %s", w1.Code, w1.Body.String())
	}
	if len(tried) != 2 || tried[0] != "retired/old-model" || tried[1] != "minimaxai/minimax-m2" {
		t.Fatalf("unexpected probe sequence: %v", tried)
	}
	if s.GetConfig().Providers[0].ModelStatus["retired/old-model"].Available {
		t.Fatalf("expected 404 model marked unavailable")
	}

	// 2. Second test immediately prefers already-verified minimaxai/minimax-m2 in 1 call.
	tried = nil
	w2 := httptest.NewRecorder()
	s.handleAPIProviderTest(w2, httptest.NewRequest("POST", "/api/providers/test", strings.NewReader(`{"provider":"nvidia-nim"}`)))
	if len(tried) != 1 || tried[0] != "minimaxai/minimax-m2" {
		t.Fatalf("expected verified model preferred on next test, got %v", tried)
	}
}

func TestProviderAutoDisabledWhenZeroAvailableModelsAfterProbeOrStatusSave(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "gateway.db")
	metricsMgr, err := metrics.InitMetrics(dbPath)
	if err != nil {
		t.Fatalf("InitMetrics failed: %v", err)
	}
	defer metricsMgr.Close()

	cfg := &config.Config{
		DBPath:          dbPath,
		ActiveProviders: []string{"modelscope", "backup"},
		Providers: []config.ProviderConfig{
			{
				Name:    "modelscope",
				Type:    "openai_chat",
				BaseURL: "https://api-inference.modelscope.cn/v1",
				APIKey:  "ms-demo-key",
				Models:  []string{"chat-a", "chat-b", "Qwen/Qwen-Image"},
			},
			{
				Name:    "backup",
				Type:    "openai_chat",
				BaseURL: "https://backup.example/v1",
				APIKey:  "bk-demo-key",
				Models:  []string{"good-model"},
			},
		},
	}
	if err := config.SaveSecretsAndProvidersToDB(metricsMgr.DB(), dbPath, cfg, false); err != nil {
		t.Fatalf("seed sqlite failed: %v", err)
	}

	client := &http.Client{Transport: responseTransport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusForbidden,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"email verification required"}}`)),
		}, nil
	})}
	registry := adapter.NewRegistry()
	s := NewServer(cfg, router.NewRouter(cfg, client, metricsMgr, registry), nil, client, registry, "")
	s.AttachMetrics(metricsMgr)

	// 1. Failing the first chat model while chat-b is still untested must NOT disable modelscope yet.
	w1 := httptest.NewRecorder()
	s.handleAPIModelTest(w1, httptest.NewRequest("POST", "/api/models/test", strings.NewReader(`{"provider":"modelscope","type":"openai_chat","model":"chat-a","persist":true}`)))
	if w1.Code != http.StatusOK || !strings.Contains(w1.Body.String(), `"provider_disabled":false`) {
		t.Fatalf("expected provider_disabled=false while chat-b untested, got %d: %s", w1.Code, w1.Body.String())
	}
	if len(s.GetConfig().ActiveProviders) != 2 {
		t.Fatalf("expected modelscope to stay active before all chat models tested, got %v", s.GetConfig().ActiveProviders)
	}

	// 2. Failing the final chat model (chat-b) leaves 0 available chat models (Qwen/Qwen-Image is non-chat) -> auto-disable modelscope!
	w2 := httptest.NewRecorder()
	s.handleAPIModelTest(w2, httptest.NewRequest("POST", "/api/models/test", strings.NewReader(`{"provider":"modelscope","type":"openai_chat","model":"chat-b","persist":true}`)))
	if w2.Code != http.StatusOK || !strings.Contains(w2.Body.String(), `"provider_disabled":true`) {
		t.Fatalf("expected provider_disabled=true once all chat models failed, got %d: %s", w2.Code, w2.Body.String())
	}
	if got := strings.Join(s.GetConfig().ActiveProviders, ","); got != "backup" {
		t.Fatalf("expected ActiveProviders=[backup] after auto-disable, got %v", s.GetConfig().ActiveProviders)
	}

	reloaded := &config.Config{DBPath: dbPath}
	if err := config.LoadSecretsAndProvidersFromDB(metricsMgr.DB(), reloaded); err != nil {
		t.Fatalf("reload sqlite failed: %v", err)
	}
	if got := strings.Join(reloaded.ActiveProviders, ","); got != "backup" {
		t.Fatalf("expected auto-disabled ActiveProviders=[backup] persisted to SQLite, got %v", reloaded.ActiveProviders)
	}

	// 3. Marking all models unavailable via /api/providers/models/status also auto-disables backup.
	wSave := httptest.NewRecorder()
	s.handleAPIProviderModelsStatus(wSave, httptest.NewRequest("POST", "/api/providers/models/status", strings.NewReader(`{"provider":"backup","models":["good-model"],"model_status":{"good-model":{"available":false,"error":"HTTP 403"}}}`)))
	if wSave.Code != http.StatusOK || !strings.Contains(wSave.Body.String(), `"provider_disabled":true`) {
		t.Fatalf("expected models-status save to auto-disable backup, got %d: %s", wSave.Code, wSave.Body.String())
	}
	if len(s.GetConfig().ActiveProviders) != 0 {
		t.Fatalf("expected empty ActiveProviders after backup disabled, got %v", s.GetConfig().ActiveProviders)
	}

	// 4. Saving models-status with an omitted model clears its stale available=false entry so toggling a model back on persists.
	wReenable := httptest.NewRecorder()
	s.handleAPIProviderModelsStatus(wReenable, httptest.NewRequest("POST", "/api/providers/models/status", strings.NewReader(`{"provider":"backup","models":["good-model"],"model_status":{}}`)))
	if wReenable.Code != http.StatusOK {
		t.Fatalf("expected models-status clear to succeed, got %d: %s", wReenable.Code, wReenable.Body.String())
	}
	if _, stillFailed := s.GetConfig().Providers[1].ModelStatus["good-model"]; stillFailed {
		t.Fatalf("expected omitted model to be cleared from ModelStatus, got %+v", s.GetConfig().Providers[1].ModelStatus)
	}
}

func TestDeferAutoDisablePreventsPrematureMidBatchDeactivation(t *testing.T) {
	cfg := &config.Config{
		ActiveProviders: []string{"batch-prov"},
		Providers: []config.ProviderConfig{
			{
				Name:    "batch-prov",
				Type:    "openai_chat",
				BaseURL: "https://batch.example/v1",
				APIKey:  "sk-batch",
				Models:  []string{"bad-1", "good-2"},
				// Both models previously failed in an earlier probe.
				ModelStatus: map[string]config.ModelHealth{
					"bad-1":  {Available: false, Error: "old 403"},
					"good-2": {Available: false, Error: "old 403"},
				},
			},
		},
	}

	client := &http.Client{Transport: responseTransport(func(r *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(r.Body)
		if strings.Contains(string(raw), "bad-1") {
			return &http.Response{
				StatusCode: http.StatusNotFound,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"error":"model not found"}`)),
			}, nil
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(`{"choices":[{"message":{"role":"assistant","content":"pong"}}]}`)),
		}, nil
	})}
	registry := adapter.NewRegistry()
	s := NewServer(cfg, router.NewRouter(cfg, client, nil, registry), nil, client, registry, "")

	// Mid-batch probe with defer_auto_disable=true must NOT disable batch-prov when bad-1 fails before good-2 is probed.
	w1 := httptest.NewRecorder()
	s.handleAPIModelTest(w1, httptest.NewRequest("POST", "/api/models/test", strings.NewReader(`{"provider":"batch-prov","type":"openai_chat","model":"bad-1","persist":true,"defer_auto_disable":true}`)))
	if w1.Code != http.StatusOK || !strings.Contains(w1.Body.String(), `"provider_disabled":false`) {
		t.Fatalf("expected defer_auto_disable to keep batch-prov active mid-batch, got %d: %s", w1.Code, w1.Body.String())
	}
	if len(s.GetConfig().ActiveProviders) != 1 || s.GetConfig().ActiveProviders[0] != "batch-prov" {
		t.Fatalf("expected batch-prov still active mid-batch, got %v", s.GetConfig().ActiveProviders)
	}

	// Next model in batch passes -> provider remains active with good-2 verified.
	w2 := httptest.NewRecorder()
	s.handleAPIModelTest(w2, httptest.NewRequest("POST", "/api/models/test", strings.NewReader(`{"provider":"batch-prov","type":"openai_chat","model":"good-2","persist":true,"defer_auto_disable":true}`)))
	if w2.Code != http.StatusOK || !strings.Contains(w2.Body.String(), `"status":"healthy"`) {
		t.Fatalf("expected good-2 healthy, got %d: %s", w2.Code, w2.Body.String())
	}
	if len(s.GetConfig().ActiveProviders) != 1 || !s.GetConfig().Providers[0].ModelStatus["good-2"].Available {
		t.Fatalf("expected batch-prov active with good-2 verified, got active=%v status=%+v", s.GetConfig().ActiveProviders, s.GetConfig().Providers[0].ModelStatus)
	}
}
