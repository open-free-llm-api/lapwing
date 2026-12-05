package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/open-free-llm-api/lapwing/internal/adapter"
	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/metrics"
	"github.com/open-free-llm-api/lapwing/internal/router"
)

func postJSONLocal(t *testing.T, handler http.Handler, path string, body interface{}) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal body failed: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(raw))
	req.RemoteAddr = "127.0.0.1:54321"
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	return w
}

func TestBackupEndpointsMethodAndLocalhostGuard(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)

	cfg := &config.Config{
		Host:   "127.0.0.1",
		Port:   "8399",
		DBPath: filepath.Join(tmpDir, "gateway.db"),
	}
	srv := NewServer(cfg, router.NewRouter(cfg, http.DefaultClient, nil, adapter.NewRegistry()), nil, http.DefaultClient, nil, filepath.Join(tmpDir, "config.toml"))
	handler := srv.Routes()

	endpoints := []string{"/api/backup/export", "/api/backup/preview", "/api/backup/import"}
	for _, ep := range endpoints {
		// GET rejected 405
		reqGet := httptest.NewRequest(http.MethodGet, ep, nil)
		reqGet.RemoteAddr = "127.0.0.1:54321"
		wGet := httptest.NewRecorder()
		handler.ServeHTTP(wGet, reqGet)
		if wGet.Code != http.StatusMethodNotAllowed {
			t.Fatalf("%s GET: expected 405, got %d (%s)", ep, wGet.Code, wGet.Body.String())
		}

		// LAN rejected 403
		reqLAN := httptest.NewRequest(http.MethodPost, ep, strings.NewReader(`{}`))
		reqLAN.RemoteAddr = "192.168.1.50:54321"
		reqLAN.Header.Set("Content-Type", "application/json")
		wLAN := httptest.NewRecorder()
		handler.ServeHTTP(wLAN, reqLAN)
		if wLAN.Code != http.StatusForbidden {
			t.Fatalf("%s LAN: expected 403, got %d (%s)", ep, wLAN.Code, wLAN.Body.String())
		}
	}
}

func TestBackupPreviewErrorCodes(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)

	cfg := &config.Config{
		Host:   "127.0.0.1",
		Port:   "8399",
		APIKey: "gw-secret",
		DBPath: filepath.Join(tmpDir, "gateway.db"),
		Providers: []config.ProviderConfig{
			{Name: "openai", Type: "openai_compatible", APIKey: "sk-123456", Models: []string{"gpt-5"}},
		},
	}
	srv := NewServer(cfg, router.NewRouter(cfg, http.DefaultClient, nil, adapter.NewRegistry()), nil, http.DefaultClient, nil, filepath.Join(tmpDir, "config.toml"))
	handler := srv.Routes()

	// Short passphrase rejected when include_secrets=true
	wBadExport := postJSONLocal(t, handler, "/api/backup/export", map[string]interface{}{
		"passphrase":      "ab",
		"include_secrets": true,
	})
	if wBadExport.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for short passphrase, got %d", wBadExport.Code)
	}

	// Export valid encrypted backup
	wExport := postJSONLocal(t, handler, "/api/backup/export", map[string]interface{}{
		"passphrase":      "secret-pass",
		"include_secrets": true,
	})
	if wExport.Code != http.StatusOK {
		t.Fatalf("export failed: %d %s", wExport.Code, wExport.Body.String())
	}
	var exportRes struct {
		Content string `json:"content"`
	}
	if err := json.Unmarshal(wExport.Body.Bytes(), &exportRes); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name       string
		content    string
		passphrase string
		wantCode   string
	}{
		{"missing passphrase", exportRes.Content, "", "passphrase_required"},
		{"wrong passphrase", exportRes.Content, "wrong-pass", "invalid_passphrase"},
		{"invalid backup", `{"format":"wrong","version":1}`, "", "invalid_backup"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := postJSONLocal(t, handler, "/api/backup/preview", map[string]interface{}{
				"content":    tc.content,
				"passphrase": tc.passphrase,
			})
			if w.Code != http.StatusBadRequest {
				t.Fatalf("expected 400, got %d (%s)", w.Code, w.Body.String())
			}
			var errRes struct {
				Error string `json:"error"`
				Code  string `json:"code"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &errRes); err != nil {
				t.Fatal(err)
			}
			if errRes.Code != tc.wantCode {
				t.Fatalf("got error code %q, want %q", errRes.Code, tc.wantCode)
			}
		})
	}
}

func TestBackupEndToEndExportAndImportIntoFreshServer(t *testing.T) {
	srcDir := t.TempDir()
	dstDir := t.TempDir()
	t.Setenv("HOME", dstDir)
	t.Setenv("GATEWAY_API_KEY", "")

	// 1. Source server with providers & secrets
	srcDBPath := filepath.Join(srcDir, "gateway.db")
	srcMgr, err := metrics.InitMetrics(srcDBPath)
	if err != nil {
		t.Fatalf("src InitMetrics failed: %v", err)
	}
	defer srcMgr.Close()

	srcCfg := &config.Config{
		Host:            "127.0.0.1",
		Port:            "8399",
		ProxyURL:        "http://127.0.0.1:7890",
		DBPath:          srcDBPath,
		APIKey:          "gw-key-from-source",
		DefaultModel:    "gemini-4-carbon",
		ActiveProviders: []string{"openai", "gcp"},
		AffinityPolicy:  "sticky",
		AutoFallback:    config.BoolPtr(true),
		MinimizeToTray:  config.BoolPtr(true),
		Providers: []config.ProviderConfig{
			{
				Name:     "openai",
				Label:    "OpenAI Primary",
				Type:     "openai_compatible",
				AuthType: "api_key",
				BaseURL:  "https://api.openai.com/v1",
				APIKey:   "sk-source-openai-secret",
				Models:   []string{"gpt-5", "gpt-5-mini"},
			},
			{
				Name:            "gcp",
				Label:           "Vertex Prod",
				Type:            "gcp_vertex_ai",
				AuthType:        "credentials_json",
				ProjectID:       "prod-proj",
				Location:        "us-central1",
				CredentialsJSON: `{"type":"service_account","private_key":"pem-data"}`,
				Models:          []string{"gemini-4-carbon"},
			},
		},
	}
	srcCfgPath := filepath.Join(srcDir, "config.toml")
	srcSrv := NewServer(srcCfg, router.NewRouter(srcCfg, http.DefaultClient, srcMgr, adapter.NewRegistry()), srcMgr, http.DefaultClient, nil, srcCfgPath)
	srcHandler := srcSrv.Routes()

	wExp := postJSONLocal(t, srcHandler, "/api/backup/export", map[string]interface{}{
		"passphrase":      "migrate-2026!",
		"include_secrets": true,
	})
	if wExp.Code != http.StatusOK {
		t.Fatalf("export failed: %d %s", wExp.Code, wExp.Body.String())
	}
	var expRes struct {
		Filename       string `json:"filename"`
		Content        string `json:"content"`
		Encrypted      bool   `json:"encrypted"`
		IncludeSecrets bool   `json:"include_secrets"`
		ProviderCount  int    `json:"provider_count"`
	}
	if err := json.Unmarshal(wExp.Body.Bytes(), &expRes); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(expRes.Filename, "lapwing-backup-") || !strings.HasSuffix(expRes.Filename, ".lapwing-backup") {
		t.Fatalf("unexpected backup filename: %q", expRes.Filename)
	}
	if !expRes.Encrypted || !expRes.IncludeSecrets || expRes.ProviderCount != 2 {
		t.Fatalf("unexpected export response: %+v", expRes)
	}

	// 2. Fresh destination server with its own port & proxy
	dstDBPath := filepath.Join(dstDir, "gateway.db")
	dstMgr, err := metrics.InitMetrics(dstDBPath)
	if err != nil {
		t.Fatalf("dst InitMetrics failed: %v", err)
	}
	defer dstMgr.Close()

	dstCfgPath := filepath.Join(dstDir, "config.toml")
	dstCfg := &config.Config{
		Host:            "127.0.0.1",
		Port:            "9400",
		ProxyURL:        "http://127.0.0.1:9999",
		DBPath:          dstDBPath,
		DefaultModel:    "old-model",
		ActiveProviders: []string{},
		AffinityPolicy:  "sticky",
		AutoFallback:    config.BoolPtr(true),
		MinimizeToTray:  config.BoolPtr(true),
		Providers:       []config.ProviderConfig{},
	}
	dstClient := &http.Client{Transport: config.NewDynamicTransport(dstCfg.ProxyURL)}
	dstSrv := NewServer(dstCfg, router.NewRouter(dstCfg, dstClient, dstMgr, adapter.NewRegistry()), dstMgr, dstClient, nil, dstCfgPath)
	dstHandler := dstSrv.Routes()

	// Preview on destination server
	wPrev := postJSONLocal(t, dstHandler, "/api/backup/preview", map[string]interface{}{
		"content":    expRes.Content,
		"passphrase": "migrate-2026!",
	})
	if wPrev.Code != http.StatusOK {
		t.Fatalf("preview failed: %d %s", wPrev.Code, wPrev.Body.String())
	}
	var prevRes struct {
		Valid           bool     `json:"valid"`
		Encrypted       bool     `json:"encrypted"`
		IncludeSecrets  bool     `json:"include_secrets"`
		ProviderCount   int      `json:"provider_count"`
		DefaultModel    string   `json:"default_model"`
		ActiveProviders []string `json:"active_providers"`
		Providers       []struct {
			Name        string `json:"name"`
			Label       string `json:"label"`
			Type        string `json:"type"`
			ModelsCount int    `json:"models_count"`
			HasSecret   bool   `json:"has_secret"`
		} `json:"providers"`
	}
	if err := json.Unmarshal(wPrev.Body.Bytes(), &prevRes); err != nil {
		t.Fatal(err)
	}
	if !prevRes.Valid || !prevRes.Encrypted || !prevRes.IncludeSecrets || prevRes.ProviderCount != 2 {
		t.Fatalf("unexpected preview response: %+v", prevRes)
	}
	if prevRes.DefaultModel != "gemini-4-carbon" || len(prevRes.Providers) != 2 || !prevRes.Providers[0].HasSecret || !prevRes.Providers[1].HasSecret {
		t.Fatalf("unexpected preview providers/model: %+v", prevRes)
	}

	// Import into fresh destination server (keep local device settings)
	wImp := postJSONLocal(t, dstHandler, "/api/backup/import", map[string]interface{}{
		"content":               expRes.Content,
		"passphrase":            "migrate-2026!",
		"mode":                  "replace",
		"apply_device_settings": false,
	})
	if wImp.Code != http.StatusOK {
		t.Fatalf("import failed: %d %s", wImp.Code, wImp.Body.String())
	}
	var impRes struct {
		Success         bool   `json:"success"`
		ProviderCount   int    `json:"provider_count"`
		RestartRequired bool   `json:"restart_required"`
		Message         string `json:"message"`
	}
	if err := json.Unmarshal(wImp.Body.Bytes(), &impRes); err != nil {
		t.Fatal(err)
	}
	if !impRes.Success || impRes.ProviderCount != 2 || impRes.RestartRequired {
		t.Fatalf("unexpected import response: %+v", impRes)
	}

	// Verify in-memory config restored providers & secrets without overwriting device port/proxy
	gotCfg := dstSrv.GetConfig()
	if gotCfg.Port != "9400" || gotCfg.ProxyURL != "http://127.0.0.1:9999" {
		t.Fatalf("local device settings were overwritten: port=%q proxy=%q", gotCfg.Port, gotCfg.ProxyURL)
	}
	if gotCfg.APIKey != "gw-key-from-source" || gotCfg.DefaultModel != "gemini-4-carbon" {
		t.Fatalf("gateway key or default model not restored: %+v", gotCfg)
	}
	if len(gotCfg.Providers) != 2 || gotCfg.Providers[0].APIKey != "sk-source-openai-secret" || gotCfg.Providers[1].CredentialsJSON != `{"type":"service_account","private_key":"pem-data"}` {
		t.Fatalf("providers or secrets not restored in memory: %+v", gotCfg.Providers)
	}

	// Verify SQLite SSOT persisted providers & secrets
	reloaded := &config.Config{}
	if err := config.LoadSecretsAndProvidersFromDB(dstMgr.DB(), reloaded); err != nil {
		t.Fatalf("LoadSecretsAndProvidersFromDB failed: %v", err)
	}
	if reloaded.APIKey != "gw-key-from-source" || len(reloaded.Providers) != 2 {
		t.Fatalf("SQLite SSOT did not persist backup: %+v", reloaded)
	}
	if reloaded.Providers[0].APIKey != "sk-source-openai-secret" || reloaded.Providers[1].CredentialsJSON != `{"type":"service_account","private_key":"pem-data"}` {
		t.Fatalf("SQLite SSOT lost provider secrets: %+v", reloaded.Providers)
	}

	// Verify config.toml saved and backups snapshot created
	if _, err := os.Stat(dstCfgPath); err != nil {
		t.Fatalf("expected config.toml written at %s: %v", dstCfgPath, err)
	}
	entries, err := os.ReadDir(config.GetBackupsDir(dstDBPath))
	if err != nil || len(entries) == 0 {
		t.Fatalf("expected snapshot backups created in %s (err=%v, len=%d)", config.GetBackupsDir(dstDBPath), err, len(entries))
	}

	// Also verify applying device settings triggers restart_required when port changes
	wImpDev := postJSONLocal(t, dstHandler, "/api/backup/import", map[string]interface{}{
		"content":               expRes.Content,
		"passphrase":            "migrate-2026!",
		"mode":                  "merge",
		"apply_device_settings": true,
	})
	if wImpDev.Code != http.StatusOK {
		t.Fatalf("import with device settings failed: %d %s", wImpDev.Code, wImpDev.Body.String())
	}
	var impDevRes struct {
		RestartRequired bool `json:"restart_required"`
	}
	if err := json.Unmarshal(wImpDev.Body.Bytes(), &impDevRes); err != nil {
		t.Fatal(err)
	}
	if !impDevRes.RestartRequired {
		t.Fatal("expected restart_required=true when imported Port (8399) != listenPort (9400)")
	}
	if dstSrv.GetConfig().Port != "8399" || dstSrv.GetConfig().ProxyURL != "http://127.0.0.1:7890" {
		t.Fatalf("expected device settings updated, got port=%q proxy=%q", dstSrv.GetConfig().Port, dstSrv.GetConfig().ProxyURL)
	}
}
