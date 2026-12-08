package config

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

func TestFileAPIKey(t *testing.T) {
	t.Setenv("GATEWAY_API_KEY", "")
	dst := &Config{}
	mergeConfig(dst, Config{APIKey: "test"})
	if dst.APIKey != "test" {
		t.Fatal("key dropped")
	}
}

func TestProviderConfigEffectiveAuthType(t *testing.T) {
	tests := []struct {
		name string
		prov ProviderConfig
		want string
	}{
		{"explicit credentials_json", ProviderConfig{AuthType: "CREDENTIALS_JSON", APIKey: "k"}, "credentials_json"},
		{"explicit api_key", ProviderConfig{AuthType: "api_key", CredentialsJSON: `{"type":"service_account"}`}, "api_key"},
		{"inferred credentials_json", ProviderConfig{CredentialsJSON: `{"type":"service_account"}`}, "credentials_json"},
		{"both present without auth_type", ProviderConfig{APIKey: "k", CredentialsJSON: `{"type":"service_account"}`}, "api_key"},
		{"empty defaults to api_key", ProviderConfig{}, "api_key"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.prov.EffectiveAuthType(); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestStoreRoundTripAndClonePreservesVertexAuthFields(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "gateway.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	creds := `{"type":"service_account","project_id":"demo-proj","client_email":"sa@demo-proj.iam.gserviceaccount.com","private_key":"pem"}`
	orig := &Config{
		Port:            "8088",
		ActiveProviders: []string{"gcp"},
		Providers: []ProviderConfig{
			{
				Name:            "gcp",
				Type:            "gcp_vertex_ai",
				AuthType:        "credentials_json",
				ProjectID:       "demo-proj",
				Location:        "us-central1",
				CredentialsJSON: creds,
				Models:          []string{"gemini-2.5-flash"},
			},
		},
	}

	cloned := orig.Clone()
	if cloned.Providers[0].AuthType != "credentials_json" ||
		cloned.Providers[0].CredentialsJSON != creds ||
		cloned.Providers[0].Location != "us-central1" {
		t.Fatalf("Clone dropped vertex fields: %+v", cloned.Providers[0])
	}
	cloned.Providers[0].Location = "eu"
	if orig.Providers[0].Location != "us-central1" {
		t.Fatal("Clone mutated original config")
	}

	if err := SaveSecretsAndProvidersToDB(db, dbPath, orig, false); err != nil {
		t.Fatalf("SaveSecretsAndProvidersToDB failed: %v", err)
	}

	loaded := &Config{}
	if err := LoadSecretsAndProvidersFromDB(db, loaded); err != nil {
		t.Fatalf("LoadSecretsAndProvidersFromDB failed: %v", err)
	}
	if len(loaded.Providers) != 1 {
		t.Fatalf("expected 1 provider, got %d", len(loaded.Providers))
	}
	got := loaded.Providers[0]
	if got.AuthType != "credentials_json" || got.CredentialsJSON != creds || got.Location != "us-central1" {
		t.Fatalf("DB roundtrip lost vertex fields: %+v", got)
	}

	legacyToml := filepath.Join(tmpDir, "legacy.toml")
	if err := os.WriteFile(legacyToml, []byte("credentials_json = 'secret'\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if !fileHasLegacySecrets(legacyToml) {
		t.Fatal("expected fileHasLegacySecrets to detect credentials_json =")
	}
}

func TestDefaultProxyURLEmptyAutoAndNoHardcodedProjectID(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HTTP_PROXY_URL", "")
	t.Setenv("GCP_PROJECT_ID", "")
	t.Setenv("GATEWAY_HOME", tmpDir)
	t.Setenv("GATEWAY_DATA_DIR", tmpDir)
	t.Setenv("GATEWAY_CONFIG", filepath.Join(tmpDir, "nonexistent.toml"))

	cfg, err := LoadConfig("")
	if err != nil {
		t.Fatalf("LoadConfig failed: %v", err)
	}
	if cfg.ProxyURL != "" {
		t.Fatalf("expected empty default ProxyURL (auto system/env/direct), got %q", cfg.ProxyURL)
	}
	for _, p := range cfg.Providers {
		if p.Name == "gcp" && p.ProjectID != "" {
			t.Fatalf("expected empty default ProjectID for gcp provider, got %q", p.ProjectID)
		}
	}

	// Explicit HTTP_PROXY_URL env override continues to work.
	t.Setenv("HTTP_PROXY_URL", "http://127.0.0.1:7890")
	cfgEnv, err := LoadConfig("")
	if err != nil {
		t.Fatalf("LoadConfig with HTTP_PROXY_URL failed: %v", err)
	}
	if cfgEnv.ProxyURL != "http://127.0.0.1:7890" {
		t.Fatalf("expected HTTP_PROXY_URL override preserved, got %q", cfgEnv.ProxyURL)
	}
}

func TestSaveConfigOmitsEmptyAPIKeyAndLegacySecretDetection(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("GATEWAY_DATA_DIR", tmpDir)
	cfgPath := filepath.Join(tmpDir, "config.toml")

	cfg := &Config{
		Host:         "127.0.0.1",
		Port:         "8088",
		ProxyURL:     "http://127.0.0.1:7890",
		APIKey:       "sk-secret-must-not-write",
		DefaultModel: "gemini-3.8-flash",
	}
	if err := SaveConfig(cfgPath, cfg); err != nil {
		t.Fatalf("SaveConfig failed: %v", err)
	}
	b, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	content := string(b)
	if strings.Contains(content, "api_key") {
		t.Fatalf("expected SaveConfig to omit empty api_key, got:\n%s", content)
	}
	if fileHasLegacySecrets(cfgPath) {
		t.Fatalf("saved clean config.toml should not trigger fileHasLegacySecrets:\n%s", content)
	}

	emptyKeyToml := filepath.Join(tmpDir, "empty_key.toml")
	if err := os.WriteFile(emptyKeyToml, []byte("host = '127.0.0.1'\napi_key = ''\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if fileHasLegacySecrets(emptyKeyToml) {
		t.Fatal("empty api_key = '' must not trigger fileHasLegacySecrets")
	}

	realKeyToml := filepath.Join(tmpDir, "real_key.toml")
	if err := os.WriteFile(realKeyToml, []byte("api_key = 'sk-real'\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if !fileHasLegacySecrets(realKeyToml) {
		t.Fatal("non-empty api_key must trigger fileHasLegacySecrets")
	}
}

func TestSaveSecretsUsesLightweightJSONSnapshotsMax10(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "gateway.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	cfg := &Config{
		Port:            "8088",
		APIKey:          "sk-gw-123",
		ActiveProviders: []string{"aistudio"},
		Providers: []ProviderConfig{
			{
				Name:   "aistudio",
				Type:   "google_ai_studio",
				APIKey: "sk-ai-456",
				Models: []string{"gemini-2.5-flash"},
			},
		},
	}

	for i := 0; i < 12; i++ {
		if err := SaveSecretsAndProvidersToDB(db, dbPath, cfg, true); err != nil {
			t.Fatalf("SaveSecretsAndProvidersToDB #%d failed: %v", i, err)
		}
	}

	backupsDir := GetBackupsDir(dbPath)
	entries, err := os.ReadDir(backupsDir)
	if err != nil {
		t.Fatalf("ReadDir backups failed: %v", err)
	}
	var jsonCount, dbCount int
	var latestPath string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "providers-") && strings.HasSuffix(e.Name(), ".json") {
			jsonCount++
			latestPath = filepath.Join(backupsDir, e.Name())
		}
		if strings.HasSuffix(e.Name(), ".db") {
			dbCount++
		}
	}
	if dbCount != 0 {
		t.Fatalf("expected 0 full-DB VACUUM INTO backups from SaveSecretsAndProvidersToDB, got %d", dbCount)
	}
	if jsonCount != MaxDBBackups {
		t.Fatalf("expected %d lightweight JSON snapshot backups, got %d", MaxDBBackups, jsonCount)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(latestPath)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0600 {
			t.Fatalf("expected 0600 perms on JSON backup, got %o", info.Mode().Perm())
		}
	}
	raw, err := os.ReadFile(latestPath)
	if err != nil {
		t.Fatal(err)
	}
	var snap configSnapshotBackup
	if err := json.Unmarshal(raw, &snap); err != nil {
		t.Fatalf("invalid JSON backup: %v", err)
	}
	if snap.APIKey != "sk-gw-123" || len(snap.Providers) != 1 || snap.Providers[0].APIKey != "sk-ai-456" {
		t.Fatalf("unexpected JSON backup contents: %+v", snap)
	}
}

func TestSaveUISettingsAtomicAndHomeDirFallback(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("GATEWAY_ENV", "")
	t.Setenv("GATEWAY_HOME", "")
	t.Setenv("GATEWAY_DATA_DIR", tmpDir)

	if err := SaveUISettings(UISettings{Language: "zh"}); err != nil {
		t.Fatalf("SaveUISettings failed: %v", err)
	}
	got := LoadUISettings()
	if got.Language != "zh" {
		t.Fatalf("expected zh, got %q", got.Language)
	}

	t.Setenv("HOME", "")
	t.Setenv("USERPROFILE", filepath.Join(tmpDir, "winprofile"))
	if h := getHomeDir(); h == "" {
		t.Fatal("expected getHomeDir to fall back to USERPROFILE when HOME is empty")
	}
}

func TestLaunchAtLoginEscapingAndLabelAlignment(t *testing.T) {
	tmpHome := t.TempDir()
	plistDir := filepath.Join(tmpHome, "Library", "LaunchAgents")
	if err := os.MkdirAll(plistDir, 0755); err != nil {
		t.Fatal(err)
	}

	exeWithSpecials := `/Applications/Lapwing & <Gateway>.app/Contents/MacOS/Lapwing`
	if err := syncDarwinLaunchAtLogin(tmpHome, exeWithSpecials, true); err != nil {
		t.Fatalf("syncDarwinLaunchAtLogin enable failed: %v", err)
	}
	plistPath := filepath.Join(plistDir, macLaunchAgentLabel+".plist")
	plistBytes, err := os.ReadFile(plistPath)
	if err != nil {
		t.Fatal(err)
	}
	plistStr := string(plistBytes)
	if !strings.Contains(plistStr, "<string>net.freellm.lapwing</string>") {
		t.Fatalf("plist Label not aligned with CFBundleIdentifier:\n%s", plistStr)
	}
	if !strings.Contains(plistStr, "Lapwing &amp; &lt;Gateway&gt;.app") {
		t.Fatalf("plist exe path not XML-escaped:\n%s", plistStr)
	}
	if err := syncDarwinLaunchAtLogin(tmpHome, exeWithSpecials, false); err != nil {
		t.Fatalf("syncDarwinLaunchAtLogin disable failed: %v", err)
	}
	if _, err := os.Stat(plistPath); !os.IsNotExist(err) {
		t.Fatal("expected plist to be removed when disabled")
	}

	xdgDir := filepath.Join(tmpHome, ".xdg")
	if err := syncLinuxLaunchAtLogin(tmpHome, xdgDir, "/opt/ai%gateway/bin", true); err != nil {
		t.Fatalf("syncLinuxLaunchAtLogin enable failed: %v", err)
	}
	desktopPath := filepath.Join(xdgDir, "autostart", "lapwing.desktop")
	desktopBytes, err := os.ReadFile(desktopPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(desktopBytes), `Exec="/opt/ai%%gateway/bin"`) {
		t.Fatalf("expected %% escaped as %%%% in Linux desktop entry, got:\n%s", string(desktopBytes))
	}
	if err := syncLinuxLaunchAtLogin(tmpHome, xdgDir, "/opt/ai%gateway/bin", false); err != nil {
		t.Fatalf("syncLinuxLaunchAtLogin disable failed: %v", err)
	}
	if _, err := os.Stat(desktopPath); !os.IsNotExist(err) {
		t.Fatal("expected desktop file removed when disabled")
	}
}

func TestLaunchAtLoginSkipsRewriteWhenUnchangedAndUpdatesOnMove(t *testing.T) {
	tmpHome := t.TempDir()
	past := time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC)

	// macOS LaunchAgent: second sync with same exe must be a no-op (same file & mtime).
	exe1 := `/Applications/Lapwing.app/Contents/MacOS/Lapwing`
	if err := syncDarwinLaunchAtLogin(tmpHome, exe1, true); err != nil {
		t.Fatalf("initial darwin sync failed: %v", err)
	}
	plistPath := filepath.Join(tmpHome, "Library", "LaunchAgents", macLaunchAgentLabel+".plist")
	if err := os.Chtimes(plistPath, past, past); err != nil {
		t.Fatalf("chtimes plist failed: %v", err)
	}
	beforeDarwin, err := os.Stat(plistPath)
	if err != nil {
		t.Fatalf("stat plist before failed: %v", err)
	}

	if err := syncDarwinLaunchAtLogin(tmpHome, exe1, true); err != nil {
		t.Fatalf("repeat darwin sync failed: %v", err)
	}
	afterDarwin, err := os.Stat(plistPath)
	if err != nil {
		t.Fatalf("stat plist after failed: %v", err)
	}
	if !os.SameFile(beforeDarwin, afterDarwin) || !afterDarwin.ModTime().Equal(past) {
		t.Fatalf("expected unchanged darwin plist not to be rewritten (sameFile=%v, modTime=%v vs %v)",
			os.SameFile(beforeDarwin, afterDarwin), afterDarwin.ModTime(), past)
	}

	// Moving app to a new path must update the plist.
	exe2 := `/Users/tester/Applications/Lapwing.app/Contents/MacOS/Lapwing`
	if err := syncDarwinLaunchAtLogin(tmpHome, exe2, true); err != nil {
		t.Fatalf("moved darwin sync failed: %v", err)
	}
	updatedPlist, err := os.ReadFile(plistPath)
	if err != nil {
		t.Fatalf("read updated plist failed: %v", err)
	}
	if !strings.Contains(string(updatedPlist), exe2) {
		t.Fatalf("expected updated plist to contain new exe %q, got:\n%s", exe2, string(updatedPlist))
	}

	// Linux XDG autostart: second sync with same exe must be a no-op (same file & mtime).
	xdgDir := filepath.Join(tmpHome, ".xdg")
	linuxExe1 := "/usr/local/bin/lapwing-desktop"
	if err := syncLinuxLaunchAtLogin(tmpHome, xdgDir, linuxExe1, true); err != nil {
		t.Fatalf("initial linux sync failed: %v", err)
	}
	desktopPath := filepath.Join(xdgDir, "autostart", "lapwing.desktop")
	if err := os.Chtimes(desktopPath, past, past); err != nil {
		t.Fatalf("chtimes desktop failed: %v", err)
	}
	beforeLinux, err := os.Stat(desktopPath)
	if err != nil {
		t.Fatalf("stat desktop before failed: %v", err)
	}

	if err := syncLinuxLaunchAtLogin(tmpHome, xdgDir, linuxExe1, true); err != nil {
		t.Fatalf("repeat linux sync failed: %v", err)
	}
	afterLinux, err := os.Stat(desktopPath)
	if err != nil {
		t.Fatalf("stat desktop after failed: %v", err)
	}
	if !os.SameFile(beforeLinux, afterLinux) || !afterLinux.ModTime().Equal(past) {
		t.Fatalf("expected unchanged linux desktop file not to be rewritten (sameFile=%v, modTime=%v vs %v)",
			os.SameFile(beforeLinux, afterLinux), afterLinux.ModTime(), past)
	}

	// Moving Linux binary must update the desktop entry.
	linuxExe2 := "/opt/lapwing/lapwing-desktop"
	if err := syncLinuxLaunchAtLogin(tmpHome, xdgDir, linuxExe2, true); err != nil {
		t.Fatalf("moved linux sync failed: %v", err)
	}
	updatedDesktop, err := os.ReadFile(desktopPath)
	if err != nil {
		t.Fatalf("read updated desktop failed: %v", err)
	}
	if !strings.Contains(string(updatedDesktop), linuxExe2) {
		t.Fatalf("expected updated desktop entry to contain new exe %q, got:\n%s", linuxExe2, string(updatedDesktop))
	}
}

func TestTelemetryEnabledDefaultsCloneSaveLoadAndBackup(t *testing.T) {
	var nilCfg *Config
	if !nilCfg.IsTelemetryEnabled() {
		t.Fatal("nil Config.IsTelemetryEnabled() must default to true")
	}
	emptyCfg := &Config{}
	if !emptyCfg.IsTelemetryEnabled() {
		t.Fatal("nil TelemetryEnabled field must default to true")
	}

	orig := &Config{
		Host:             "127.0.0.1",
		Port:             "8399",
		DefaultModel:     "auto",
		TelemetryEnabled: BoolPtr(false),
	}
	if orig.IsTelemetryEnabled() {
		t.Fatal("expected IsTelemetryEnabled() == false when explicitly disabled")
	}
	cloned := orig.Clone()
	if cloned.IsTelemetryEnabled() {
		t.Fatal("Clone() dropped TelemetryEnabled=false")
	}
	*cloned.TelemetryEnabled = true
	if orig.IsTelemetryEnabled() {
		t.Fatal("Clone() aliased TelemetryEnabled pointer with original config")
	}

	tmpDir := t.TempDir()
	t.Setenv("GATEWAY_HOME", tmpDir)
	t.Setenv("GATEWAY_DATA_DIR", tmpDir)
	cfgPath := filepath.Join(tmpDir, "config.toml")
	t.Setenv("GATEWAY_CONFIG", cfgPath)

	// Missing file defaults TelemetryEnabled to true.
	defaultLoaded, err := LoadConfig(cfgPath)
	if err != nil {
		t.Fatalf("LoadConfig default failed: %v", err)
	}
	if !defaultLoaded.IsTelemetryEnabled() {
		t.Fatal("expected LoadConfig default TelemetryEnabled to be true")
	}

	// Save false and reload -> must persist as false.
	defaultLoaded.TelemetryEnabled = BoolPtr(false)
	if err := SaveConfig(cfgPath, defaultLoaded); err != nil {
		t.Fatalf("SaveConfig(false) failed: %v", err)
	}
	reloadedFalse, err := LoadConfig(cfgPath)
	if err != nil {
		t.Fatalf("LoadConfig after false save failed: %v", err)
	}
	if reloadedFalse.IsTelemetryEnabled() {
		t.Fatal("expected reloaded TelemetryEnabled to be false")
	}

	// Backup round-trip in replace mode preserves TelemetryEnabled=false.
	rawBackup, _, err := ExportEncryptedBackup(reloadedFalse, "", false)
	if err != nil {
		t.Fatalf("ExportEncryptedBackup failed: %v", err)
	}
	_, payload, err := ParseAndDecryptBackup(rawBackup, "")
	if err != nil {
		t.Fatalf("ParseAndDecryptBackup failed: %v", err)
	}
	merged, err := MergeImportedConfig(&Config{TelemetryEnabled: BoolPtr(true)}, payload, "replace", false)
	if err != nil {
		t.Fatalf("MergeImportedConfig failed: %v", err)
	}
	if merged.IsTelemetryEnabled() {
		t.Fatal("expected backup replace to preserve TelemetryEnabled=false")
	}
}

func TestProviderHasRequiredCredentialsAndSanitizeActiveProviders(t *testing.T) {
	cases := []struct {
		name string
		prov ProviderConfig
		want bool
	}{
		{"empty gcp api_key", ProviderConfig{Name: "gcp", Type: "gcp_vertex_ai", AuthType: "api_key"}, false},
		{"empty gcp credentials_json", ProviderConfig{Name: "gcp", Type: "gcp_vertex_ai", AuthType: "credentials_json"}, false},
		{"gcp with api_key but credentials_json mode", ProviderConfig{Name: "gcp", Type: "gcp_vertex_ai", AuthType: "credentials_json", APIKey: "sk-1"}, false},
		{"gcp with credentials_json", ProviderConfig{Name: "gcp", Type: "gcp_vertex_ai", AuthType: "credentials_json", CredentialsJSON: `{"type":"service_account"}`}, true},
		{"gcp with api_key", ProviderConfig{Name: "gcp", Type: "gcp_vertex_ai", AuthType: "api_key", APIKey: "AIza-test"}, true},
		{"empty aistudio", ProviderConfig{Name: "aistudio", Type: "google_ai_studio"}, false},
		{"empty aistudio with localhost url still rejected", ProviderConfig{Name: "aistudio", Type: "google_ai_studio", BaseURL: "http://127.0.0.1:11434"}, false},
		{"keyed aistudio", ProviderConfig{Name: "aistudio", Type: "google_ai_studio", APIKey: "AIza-test"}, true},
		{"keyless remote openai", ProviderConfig{Name: "nim", Type: "openai_chat", Source: SourceFreeLLMCurated, BaseURL: "https://integrate.api.nvidia.com/v1"}, false},
		{"keyed remote openai", ProviderConfig{Name: "nim", Type: "openai_chat", Source: SourceFreeLLMCurated, BaseURL: "https://integrate.api.nvidia.com/v1", APIKey: "nvapi-123"}, true},
		{"local ollama 127.0.0.1 no auth", ProviderConfig{Name: "ollama", Type: "openai_chat", BaseURL: "http://127.0.0.1:11434/v1"}, true},
		{"local lmstudio localhost no auth", ProviderConfig{Name: "lmstudio", Type: "openai_chat", BaseURL: "http://localhost:1234/v1"}, true},
		{"local ipv6 loopback no auth", ProviderConfig{Name: "vllm", Type: "openai_chat", BaseURL: "http://[::1]:8000/v1"}, true},
		{"local dot-local mdns no auth", ProviderConfig{Name: "macmini", Type: "openai_chat", BaseURL: "http://studio.local:11434/v1"}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.prov.HasRequiredCredentials(); got != tc.want {
				t.Fatalf("HasRequiredCredentials() = %v, want %v (prov=%+v)", got, tc.want, tc.prov)
			}
		})
	}

	// Explicit ActiveProviders strips keyless entries while preserving keyed and local loopback providers.
	cfg := &Config{
		ActiveProviders: []string{"gcp", "aistudio", "nim-empty", "nim-keyed", "ollama"},
		Providers: []ProviderConfig{
			{Name: "gcp", Type: "gcp_vertex_ai"},
			{Name: "aistudio", Type: "google_ai_studio"},
			{Name: "nim-empty", Type: "openai_chat", Source: SourceFreeLLMCurated, BaseURL: "https://integrate.api.nvidia.com/v1"},
			{Name: "nim-keyed", Type: "openai_chat", Source: SourceFreeLLMCurated, BaseURL: "https://integrate.api.nvidia.com/v1", APIKey: "nvapi-ok"},
			{Name: "ollama", Type: "openai_chat", BaseURL: "http://127.0.0.1:11434/v1"},
		},
	}
	if !cfg.SanitizeActiveProviders() {
		t.Fatal("expected SanitizeActiveProviders to report changed=true")
	}
	if got := strings.Join(cfg.ActiveProviders, ","); got != "nim-keyed,ollama" {
		t.Fatalf("expected ActiveProviders=[nim-keyed ollama], got %v", cfg.ActiveProviders)
	}
	if cfg.SanitizeActiveProviders() {
		t.Fatal("second SanitizeActiveProviders should be idempotent (changed=false)")
	}

	// ActiveProviders == nil materializes an explicit slice excluding keyless providers.
	cfgNil := &Config{
		ActiveProviders: nil,
		Providers: []ProviderConfig{
			{Name: "gcp", Type: "gcp_vertex_ai"},
			{Name: "ok", Type: "openai_chat", BaseURL: "https://api.example.com/v1", APIKey: "sk-1"},
		},
	}
	if !cfgNil.SanitizeActiveProviders() {
		t.Fatal("expected nil ActiveProviders with unconfigured provider to materialize and report changed=true")
	}
	if cfgNil.ActiveProviders == nil || len(cfgNil.ActiveProviders) != 1 || cfgNil.ActiveProviders[0] != "ok" {
		t.Fatalf("expected ActiveProviders=[ok], got %#v", cfgNil.ActiveProviders)
	}
}

func TestLaunchAtLoginDefaultsTrueAndPreservesExplicitFalse(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("GATEWAY_DATA_DIR", tmpDir)
	cfgPath := filepath.Join(tmpDir, "config.toml")

	// Fresh config with no config.toml defaults launch_at_login to true.
	fresh, err := LoadConfig(cfgPath)
	if err != nil {
		t.Fatalf("LoadConfig failed: %v", err)
	}
	if !fresh.IsLaunchAtLoginEnabled() {
		t.Fatalf("expected fresh config LaunchAtLogin default to true, got false (%v)", fresh.LaunchAtLogin)
	}

	// Explicit false persists across SaveConfig -> LoadConfig and Clone.
	fresh.LaunchAtLogin = BoolPtr(false)
	cloned := fresh.Clone()
	if cloned.IsLaunchAtLoginEnabled() {
		t.Fatal("Clone() dropped LaunchAtLogin=false")
	}
	if err := SaveConfig(cfgPath, fresh); err != nil {
		t.Fatalf("SaveConfig failed: %v", err)
	}
	reloaded, err := LoadConfig(cfgPath)
	if err != nil {
		t.Fatalf("LoadConfig reload failed: %v", err)
	}
	if reloaded.IsLaunchAtLoginEnabled() {
		t.Fatalf("expected persisted launch_at_login=false to stay false after reload")
	}
}

func TestDeactivateProviderHandlesExplicitAndNilActiveProviders(t *testing.T) {
	cfg := &Config{
		ActiveProviders: []string{"p1", "p2"},
		Providers: []ProviderConfig{
			{Name: "p1", Type: "openai_chat", APIKey: "k1"},
			{Name: "p2", Type: "openai_chat", APIKey: "k2"},
		},
	}
	if !cfg.DeactivateProvider("P1") {
		t.Fatal("expected case-insensitive DeactivateProvider to report changed=true")
	}
	if got := strings.Join(cfg.ActiveProviders, ","); got != "p2" {
		t.Fatalf("expected ActiveProviders=[p2], got %v", cfg.ActiveProviders)
	}
	if cfg.DeactivateProvider("p1") {
		t.Fatal("second DeactivateProvider on already-disabled provider should return false")
	}

	cfgNil := &Config{
		ActiveProviders: nil,
		Providers: []ProviderConfig{
			{Name: "p1", Type: "openai_chat", APIKey: "k1"},
			{Name: "p2", Type: "openai_chat", APIKey: "k2"},
			{Name: "no-key", Type: "openai_chat"},
		},
	}
	if !cfgNil.DeactivateProvider("p1") {
		t.Fatal("expected DeactivateProvider on nil ActiveProviders to materialize and remove p1")
	}
	if cfgNil.ActiveProviders == nil || strings.Join(cfgNil.ActiveProviders, ",") != "p2" {
		t.Fatalf("expected materialized ActiveProviders=[p2], got %#v", cfgNil.ActiveProviders)
	}
}

func TestSystemProxyParsersAndAutoProxyPrecedence(t *testing.T) {
	// 1. Parse macOS `scutil --proxy` output
	scutilSample := `<dictionary> {
  ExceptionsList : <array> {
    0 : *.local
    1 : 169.254/16
    2 : *.internal.corp
  }
  HTTPEnable : 1
  HTTPPort : 7890
  HTTPProxy : 127.0.0.1
  HTTPSEnable : 1
  HTTPSPort : 7890
  HTTPSProxy : 127.0.0.1
  SOCKSEnable : 1
  SOCKSPort : 7891
  SOCKSProxy : 127.0.0.1
}`
	macCfg := parseDarwinScutilProxy(scutilSample)
	if macCfg.HTTPSProxy == nil || macCfg.HTTPSProxy.String() != "http://127.0.0.1:7890" {
		t.Fatalf("unexpected macOS HTTPS proxy: %v", macCfg.HTTPSProxy)
	}
	if macCfg.SOCKSProxy == nil || macCfg.SOCKSProxy.String() != "socks5://127.0.0.1:7891" {
		t.Fatalf("unexpected macOS SOCKS proxy: %v", macCfg.SOCKSProxy)
	}
	reqBypass, _ := http.NewRequest("GET", "https://api.internal.corp/v1", nil)
	if got := macCfg.proxyForRequest(reqBypass); got != nil {
		t.Fatalf("expected bypass rule to skip proxy, got %v", got)
	}
	reqLinkLocal, _ := http.NewRequest("GET", "http://169.254.169.254/latest", nil)
	if got := macCfg.proxyForRequest(reqLinkLocal); got != nil {
		t.Fatalf("expected CIDR 169.254/16 bypass, got %v", got)
	}
	reqExt, _ := http.NewRequest("GET", "https://telemetry.freellm.net/v1/events", nil)
	if got := macCfg.proxyForRequest(reqExt); got == nil || got.String() != "http://127.0.0.1:7890" {
		t.Fatalf("expected external HTTPS request to use macOS proxy, got %v", got)
	}

	// 2. Parse Windows Internet Settings ProxyServer (both single host:port and scheme map)
	winSingle := parseWindowsProxyServer("127.0.0.1:10809", "localhost;*.corp.net;<local>")
	if winSingle.HTTPSProxy == nil || winSingle.HTTPSProxy.String() != "http://127.0.0.1:10809" {
		t.Fatalf("unexpected Windows single proxy: %v", winSingle.HTTPSProxy)
	}
	reqIntranet, _ := http.NewRequest("GET", "http://intranet/api", nil)
	if got := winSingle.proxyForRequest(reqIntranet); got != nil {
		t.Fatalf("expected <local> rule to bypass single-label host, got %v", got)
	}
	reqExtIPv6, _ := http.NewRequest("GET", "https://[2606:4700::1]/v1/events", nil)
	if got := winSingle.proxyForRequest(reqExtIPv6); got == nil || got.String() != "http://127.0.0.1:10809" {
		t.Fatalf("expected <local> rule NOT to bypass external IPv6 literal, got %v", got)
	}
	winMapped := parseWindowsProxyServer("http=127.0.0.1:8080;https=127.0.0.1:8443;socks=127.0.0.1:1080", "")
	if winMapped.HTTPProxy.String() != "http://127.0.0.1:8080" || winMapped.HTTPSProxy.String() != "http://127.0.0.1:8443" || winMapped.SOCKSProxy.String() != "socks5://127.0.0.1:1080" {
		t.Fatalf("unexpected Windows mapped proxy: %+v", winMapped)
	}

	// 3. AutoProxyFunc precedence: loopback always direct -> env beats OS -> OS fallback -> direct
	origFetch := sysProxyFetchFn
	origOverridden := sysProxyFetchOverridden
	t.Cleanup(func() {
		sysProxyMu.Lock()
		sysProxyFetchFn = origFetch
		sysProxyFetchOverridden = origOverridden
		sysProxyCached = systemProxyConfig{}
		sysProxyAt = time.Time{}
		sysProxyMu.Unlock()
	})
	sysProxyMu.Lock()
	sysProxyFetchFn = func() systemProxyConfig { return macCfg }
	sysProxyFetchOverridden = true
	sysProxyAt = time.Time{}
	sysProxyMu.Unlock()

	t.Setenv("HTTP_PROXY", "")
	t.Setenv("HTTPS_PROXY", "")
	t.Setenv("ALL_PROXY", "")

	reqLocal, _ := http.NewRequest("GET", "http://127.0.0.1:11434/v1/models", nil)
	if got, err := AutoProxyFunc(reqLocal); err != nil || got != nil {
		t.Fatalf("expected loopback request to bypass system proxy, got %v err=%v", got, err)
	}
	if got, err := AutoProxyFunc(reqExt); err != nil || got == nil || got.String() != "http://127.0.0.1:7890" {
		t.Fatalf("expected AutoProxyFunc to fall back to OS system proxy, got %v err=%v", got, err)
	}
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:9999")
	if got, err := AutoProxyFunc(reqExt); err != nil || got == nil || got.String() != "http://127.0.0.1:9999" {
		t.Fatalf("expected HTTPS_PROXY env to take precedence over OS system proxy, got %v err=%v", got, err)
	}

	// NO_PROXY must bypass both env proxy and OS system proxy (including bare domain suffix & IPv6 CIDR).
	t.Setenv("NO_PROXY", "freellm.net,fe80::/10")
	if got, err := AutoProxyFunc(reqExt); err != nil || got != nil {
		t.Fatalf("expected NO_PROXY=freellm.net to bypass both env and OS system proxy, got %v err=%v", got, err)
	}
	reqIPv6LL, _ := http.NewRequest("GET", "http://[fe80::1]/status", nil)
	if got, err := AutoProxyFunc(reqIPv6LL); err != nil || got != nil {
		t.Fatalf("expected NO_PROXY IPv6 CIDR fe80::/10 to bypass proxy, got %v err=%v", got, err)
	}
}
