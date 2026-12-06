package config

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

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

func TestDefaultProxyURLKeptAndNoHardcodedProjectID(t *testing.T) {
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
	if cfg.ProxyURL != "http://127.0.0.1:7890" {
		t.Fatalf("expected default ProxyURL http://127.0.0.1:7890, got %q", cfg.ProxyURL)
	}
	for _, p := range cfg.Providers {
		if p.Name == "gcp" && p.ProjectID != "" {
			t.Fatalf("expected empty default ProjectID for gcp provider, got %q", p.ProjectID)
		}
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
