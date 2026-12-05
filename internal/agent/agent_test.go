package agent

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/open-free-llm-api/lapwing/internal/model"
	"github.com/pelletier/go-toml/v2"
)

func TestAgentApplyAndRestore(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)

	// 1. ListAgents should return unconfigured initially (6 proxy agents + 1 config_only agent)
	agents, err := ListAgents("http://127.0.0.1:8088")
	if err != nil {
		t.Fatal(err)
	}
	if len(agents) != 7 {
		t.Fatalf("expected 7 agents, got %d", len(agents))
	}
	for _, a := range agents {
		if a.Status != "unconfigured" {
			t.Fatalf("expected unconfigured, got: %+v", a)
		}
	}

	// 2. Apply Codex on clean environment
	if err := ApplyAgent("codex", "http://127.0.0.1:8088", "gemini-4-carbon"); err != nil {
		t.Fatal(err)
	}
	codexCfg := GetCodexConfigPath()
	data, err := os.ReadFile(codexCfg)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "127.0.0.1:8088") || !strings.Contains(string(data), "gemini-4-carbon") {
		t.Fatalf("invalid codex config content: %s", string(data))
	}
	// Agent directory MUST NOT be polluted with .bak or sidecar snapshot files
	if fileExists(codexCfg+".bak") || fileExists(legacySnapshotPathFor(codexCfg)) {
		t.Fatalf("sidecar backup files should not be created in ~/.codex/")
	}
	if !fileExists(centralBackupPathFor("codex")) {
		t.Fatalf("expected centralized backup in ~/.gemini-proxy/agent_backups/codex.json")
	}

	// List again -> codex should be configured
	agents, _ = ListAgents("http://127.0.0.1:8088")
	for _, a := range agents {
		if a.ID == "codex" {
			if a.Status != "configured" || a.ActiveModel != "gemini-4-carbon" || !a.BackupExists {
				t.Fatalf("expected codex configured with gemini-4-carbon and BackupExists=true, got %+v", a)
			}
		}
	}

	// 3. Restore Codex on clean env (should clean up file)
	if err := RestoreAgent("codex"); err != nil {
		t.Fatal(err)
	}
	if fileExists(codexCfg) {
		t.Fatal("expected codex config to be removed after restore with no prior config")
	}

	// 4. Pre-existing config byte-for-byte restoration via centralized backup
	_ = os.MkdirAll(filepath.Dir(codexCfg), 0755)
	origContent := "model = \"o3-mini\"\napproval_policy = \"on-request\"\n"
	_ = os.WriteFile(codexCfg, []byte(origContent), 0644)
	if err := ApplyAgent("codex", "http://127.0.0.1:8088", "gemini-4-argon"); err != nil {
		t.Fatal(err)
	}
	if err := RestoreAgent("codex"); err != nil {
		t.Fatal(err)
	}
	restored, _ := os.ReadFile(codexCfg)
	if string(restored) != origContent {
		t.Fatalf("expected exact restored content %q, got %q", origContent, string(restored))
	}
}

// Codex multi-line strings ("""), multi-line arrays, comments, and sub-tables must survive apply and restore byte-for-byte.
func TestCodexMultilineTomlAndSectionsPreserved(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)

	codexPath := GetCodexConfigPath()
	_ = os.MkdirAll(filepath.Dir(codexPath), 0755)

	initialTOML := `# User custom configuration
model = "old-model-v1"
developer_instructions = """
Follow project rules strictly:
[fake_section_inside_multiline_string]
model = "must_not_be_modified"
"""
mcp_global_args = [
  "[fake_header_in_array]",
  "--timeout=30",
]

[features]
auto_apply = true
show_cost = false

[mcp_servers.sqlite]
command = "uvx"
args = ["mcp-server-sqlite"]
`
	_ = os.WriteFile(codexPath, []byte(initialTOML), 0644)

	if err := ApplyAgent("codex", "http://127.0.0.1:8088", "gemini-4-carbon"); err != nil {
		t.Fatalf("ApplyAgent failed: %v", err)
	}

	patched, err := os.ReadFile(codexPath)
	if err != nil {
		t.Fatal(err)
	}
	patchedStr := string(patched)

	var parsed map[string]interface{}
	if err := toml.Unmarshal(patched, &parsed); err != nil {
		t.Fatalf("patched Codex TOML is syntactically invalid: %v\ncontent:\n%s", err, patchedStr)
	}
	if parsed["model"] != "gemini-4-carbon" || parsed["model_provider"] != "lapwing" {
		t.Fatalf("unexpected top-level model/model_provider: %+v", parsed)
	}
	if _, deprecatedExists := parsed["openai_base_url"]; deprecatedExists {
		t.Fatalf("deprecated top-level openai_base_url should not be written")
	}

	// Fake section/key inside multiline string must stay untouched.
	devInst, _ := parsed["developer_instructions"].(string)
	if !strings.Contains(devInst, "[fake_section_inside_multiline_string]") || !strings.Contains(devInst, `model = "must_not_be_modified"`) {
		t.Fatalf("multiline developer_instructions was corrupted: %q", devInst)
	}
	if !strings.Contains(patchedStr, `# User custom configuration`) {
		t.Fatalf("comments should be preserved!")
	}
	if !strings.Contains(patchedStr, `[features]`) || !strings.Contains(patchedStr, `[mcp_servers.sqlite]`) {
		t.Fatalf("sections must be preserved!")
	}

	if err := RestoreAgent("codex"); err != nil {
		t.Fatalf("RestoreAgent failed: %v", err)
	}
	restored, _ := os.ReadFile(codexPath)
	if string(restored) != initialTOML {
		t.Fatalf("restored content does not match initial TOML:\ngot:\n%s\nwant:\n%s", string(restored), initialTOML)
	}
}

// Claude Code always targets ~/.claude/settings.json (never ~/.claude.json), removes conflicting API key,
// injects onboarding flag, and restores both files byte-for-byte.
func TestClaudeSettingsConflictPreventionAndOnboardingRestore(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)

	claudeStatePath := filepath.Join(tmpDir, ".claude.json")
	origClaudeState := "{\n  \"numStartups\": 12,\n  \"projects\": {\n    \"/work/app\": {}\n  }\n}"
	_ = os.WriteFile(claudeStatePath, []byte(origClaudeState), 0600)

	claudePath := GetClaudeConfigPath()
	if filepath.Base(claudePath) != "settings.json" {
		t.Fatalf("GetClaudeConfigPath() must target ~/.claude/settings.json, got %s", claudePath)
	}
	_ = os.MkdirAll(filepath.Dir(claudePath), 0755)

	initialSettingsJSON := `{
  "oauthAccount": "user@example.com",
  "approvedTools": [
    "Bash",
    "GlobTool"
  ],
  "env": {
    "ANTHROPIC_API_KEY": "sk-ant-user-original-key",
    "CUSTOM_ENV_VAR": "my_value"
  },
  "mcpServers": {
    "filesystem": {
      "command": "npx",
      "args": ["-y", "@modelcontextprotocol/server-filesystem"]
    }
  }
}`
	_ = os.WriteFile(claudePath, []byte(initialSettingsJSON), 0600)

	if err := ApplyAgentWithOptions("claude", ApplyOptions{
		GatewayURL:   "http://127.0.0.1:8088",
		DefaultModel: "gemini-4-carbon",
		APIKey:       "sk-gw-token",
	}); err != nil {
		t.Fatalf("ApplyAgent failed: %v", err)
	}

	patchedBytes, err := os.ReadFile(claudePath)
	if err != nil {
		t.Fatal(err)
	}
	var patchedMap map[string]interface{}
	if err := json.Unmarshal(patchedBytes, &patchedMap); err != nil {
		t.Fatalf("failed to parse patched settings.json: %v", err)
	}

	envMap := patchedMap["env"].(map[string]interface{})
	if envMap["ANTHROPIC_BASE_URL"] != "http://127.0.0.1:8088" {
		t.Fatalf("expected ANTHROPIC_BASE_URL set, got: %v", envMap["ANTHROPIC_BASE_URL"])
	}
	if envMap["ANTHROPIC_AUTH_TOKEN"] != "sk-gw-token" {
		t.Fatalf("expected ANTHROPIC_AUTH_TOKEN set, got: %v", envMap["ANTHROPIC_AUTH_TOKEN"])
	}
	// ANTHROPIC_API_KEY must be removed during takeover to avoid dual-auth conflict with ANTHROPIC_AUTH_TOKEN.
	if _, conflict := envMap["ANTHROPIC_API_KEY"]; conflict {
		t.Fatalf("ANTHROPIC_API_KEY must be removed during gateway takeover to prevent Claude Code auth conflict crash")
	}
	if envMap["CUSTOM_ENV_VAR"] != "my_value" || patchedMap["oauthAccount"] != "user@example.com" {
		t.Fatalf("existing user settings lost!")
	}

	stateAfterBytes, _ := os.ReadFile(claudeStatePath)
	var stateAfter map[string]interface{}
	if err := json.Unmarshal(stateAfterBytes, &stateAfter); err != nil {
		t.Fatalf("failed to parse ~/.claude.json: %v", err)
	}
	if stateAfter["hasCompletedOnboarding"] != true || stateAfter["numStartups"] != float64(12) {
		t.Fatalf("unexpected ~/.claude.json content: %+v", stateAfter)
	}

	if err := RestoreAgent("claude"); err != nil {
		t.Fatalf("RestoreAgent failed: %v", err)
	}
	restoredSettings, _ := os.ReadFile(claudePath)
	if string(restoredSettings) != initialSettingsJSON {
		t.Fatalf("settings.json not restored byte-for-byte:\ngot:\n%s\nwant:\n%s", string(restoredSettings), initialSettingsJSON)
	}
	restoredState, _ := os.ReadFile(claudeStatePath)
	if string(restoredState) != origClaudeState {
		t.Fatalf("~/.claude.json not restored byte-for-byte:\ngot:\n%s\nwant:\n%s", string(restoredState), origClaudeState)
	}
}

func TestOpenCodeStandardSchemaAndRestore(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)

	opencodePath := GetOpenCodeConfigPath()
	expectedSuffix := filepath.Join(".config", "opencode", "opencode.json")
	if !strings.HasSuffix(opencodePath, expectedSuffix) {
		t.Fatalf("expected OpenCode path ending in %s, got %s", expectedSuffix, opencodePath)
	}
	_ = os.MkdirAll(filepath.Dir(opencodePath), 0755)

	initialJSON := `{
  "$schema": "https://opencode.ai/config.json",
  "theme": "tokyonight",
  "model": "anthropic/claude-sonnet-4-5",
  "provider": {
    "anthropic": {
      "options": {
        "apiKey": "sk-user-anthropic"
      }
    }
  },
  "mcp": {
    "github": {
      "type": "local",
      "command": ["npx", "-y", "@modelcontextprotocol/server-github"]
    }
  }
}`
	_ = os.WriteFile(opencodePath, []byte(initialJSON), 0600)

	if err := ApplyAgentWithOptions("opencode", ApplyOptions{
		GatewayURL:   "http://127.0.0.1:8088",
		DefaultModel: "gemini-3.8-flash",
		APIKey:       "sk-gw-opencode",
		Models:       []string{"gemini-3.8-flash", "gemini-4-carbon"},
	}); err != nil {
		t.Fatalf("ApplyAgent opencode failed: %v", err)
	}

	patchedBytes, err := os.ReadFile(opencodePath)
	if err != nil {
		t.Fatal(err)
	}
	var patchedMap map[string]interface{}
	if err := json.Unmarshal(patchedBytes, &patchedMap); err != nil {
		t.Fatalf("invalid OpenCode JSON: %v", err)
	}

	if _, bad := patchedMap["baseURL"]; bad {
		t.Fatalf("root-level baseURL violates OpenCode config schema!")
	}
	if patchedMap["model"] != "lapwing/gemini-3.8-flash" {
		t.Fatalf("expected model lapwing/gemini-3.8-flash, got %v", patchedMap["model"])
	}
	provMap := patchedMap["provider"].(map[string]interface{})
	if _, ok := provMap["anthropic"]; !ok {
		t.Fatalf("user provider.anthropic was lost!")
	}
	if patchedMap["theme"] != "tokyonight" || patchedMap["mcp"] == nil {
		t.Fatalf("user theme or mcp was lost!")
	}
	gwProv := provMap["lapwing"].(map[string]interface{})
	if gwProv["npm"] != "@ai-sdk/openai-compatible" {
		t.Fatalf("expected @ai-sdk/openai-compatible, got %v", gwProv["npm"])
	}
	opts := gwProv["options"].(map[string]interface{})
	if opts["baseURL"] != "http://127.0.0.1:8088/v1" || opts["apiKey"] != "sk-gw-opencode" {
		t.Fatalf("unexpected provider.lapwing.options: %+v", opts)
	}

	ags, _ := ListAgents("http://127.0.0.1:8088")
	for _, ag := range ags {
		if ag.ID == "opencode" {
			if ag.Status != "configured" || ag.ActiveModel != "gemini-3.8-flash" {
				t.Fatalf("unexpected OpenCode AgentInfo: %+v", ag)
			}
		}
	}

	if err := RestoreAgent("opencode"); err != nil {
		t.Fatal(err)
	}
	restoredBytes, _ := os.ReadFile(opencodePath)
	if string(restoredBytes) != initialJSON {
		t.Fatalf("OpenCode config not restored byte-for-byte:\ngot:\n%s\nwant:\n%s", string(restoredBytes), initialJSON)
	}
}

// If backup is deleted and ApplyAgent runs again, RestoreAgent still detaches cleanly without locking in proxy state.
func TestSoftRestoreAndDirtyTakeoverProtection(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)

	codexPath := GetCodexConfigPath()
	_ = os.MkdirAll(filepath.Dir(codexPath), 0755)
	_ = os.WriteFile(codexPath, []byte("model = \"gpt-4o\"\ncustom_flag = true\n"), 0644)

	if err := ApplyAgent("codex", "http://127.0.0.1:8088", "gemini-4-carbon"); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(centralBackupPathFor("codex"))

	// Second apply must not snapshot the already-proxied state as original.
	if err := ApplyAgent("codex", "http://127.0.0.1:8088", "gemini-3.8-flash"); err != nil {
		t.Fatal(err)
	}
	if err := RestoreAgent("codex"); err != nil {
		t.Fatal(err)
	}
	codexData, _ := os.ReadFile(codexPath)
	if strings.Contains(string(codexData), "127.0.0.1:8088") || strings.Contains(string(codexData), "lapwing") {
		t.Fatalf("gateway proxy settings should be detached after backup loss + re-apply, got:\n%s", string(codexData))
	}
	if !strings.Contains(string(codexData), "custom_flag = true") {
		t.Fatalf("custom_flag should be preserved, got:\n%s", string(codexData))
	}

	claudePath := GetClaudeConfigPath()
	_ = os.MkdirAll(filepath.Dir(claudePath), 0755)
	_ = os.WriteFile(claudePath, []byte(`{
  "user": "alice",
  "env": {
    "ANTHROPIC_BASE_URL": "http://127.0.0.1:8088",
    "ANTHROPIC_AUTH_TOKEN": "PROXY_MANAGED",
    "OTHER_VAR": "keep_me"
  }
}`), 0600)

	if err := RestoreAgent("claude"); err != nil {
		t.Fatal(err)
	}
	claudeBytes, _ := os.ReadFile(claudePath)
	var claudeMap map[string]interface{}
	_ = json.Unmarshal(claudeBytes, &claudeMap)
	envMap := claudeMap["env"].(map[string]interface{})
	if _, ok := envMap["ANTHROPIC_BASE_URL"]; ok {
		t.Fatalf("ANTHROPIC_BASE_URL should be deleted")
	}
	if envMap["OTHER_VAR"] != "keep_me" || claudeMap["user"] != "alice" {
		t.Fatalf("user and OTHER_VAR should be preserved!")
	}
}

func TestLegacyAIGatewayProviderBackwardCompatibility(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmpDir, ".config"))
	t.Setenv("GATEWAY_DATA_DIR", filepath.Join(tmpDir, ".gemini-proxy"))
	t.Setenv("GATEWAY_DISABLE_SHELL_PATH_PROBE", "1")
	t.Setenv("GATEWAY_DISABLE_RUNNING_PROCESS_PROBE", "1")

	// 1. Codex with legacy ai_gateway
	codexPath := GetCodexConfigPath()
	_ = os.MkdirAll(filepath.Dir(codexPath), 0755)
	legacyCodex := `model = "gemini-2.5-flash"
model_provider = "ai_gateway"

[model_providers.ai_gateway]
name = "AI Gateway"
base_url = "http://127.0.0.1:8088/v1"
wire_specification = "openai"
`
	_ = os.WriteFile(codexPath, []byte(legacyCodex), 0600)
	if !isAgentPointedAtGateway("codex", []byte(legacyCodex), "http://127.0.0.1:8088") {
		t.Fatalf("expected legacy codex ai_gateway config to be classified as gateway-managed")
	}
	if err := RestoreAgent("codex"); err != nil {
		t.Fatalf("failed to restore legacy codex config: %v", err)
	}
	afterCodex, _ := os.ReadFile(codexPath)
	if strings.Contains(string(afterCodex), "ai_gateway") {
		t.Fatalf("expected legacy ai_gateway stripped from codex config, got:\n%s", string(afterCodex))
	}

	// 2. OpenCode with legacy ai_gateway
	ocPath := GetOpenCodeConfigPath()
	_ = os.MkdirAll(filepath.Dir(ocPath), 0755)
	legacyOC := `{
  "model": "ai_gateway/gemini-2.5-flash",
  "provider": {
    "ai_gateway": {
      "npm": "@ai-sdk/openai-compatible",
      "options": {
        "baseURL": "http://127.0.0.1:8088/v1"
      }
    }
  }
}`
	_ = os.WriteFile(ocPath, []byte(legacyOC), 0600)
	if !isAgentPointedAtGateway("opencode", []byte(legacyOC), "http://127.0.0.1:8088") {
		t.Fatalf("expected legacy opencode ai_gateway config to be classified as gateway-managed")
	}
	if err := RestoreAgent("opencode"); err != nil {
		t.Fatalf("failed to restore legacy opencode config: %v", err)
	}
	afterOC, _ := os.ReadFile(ocPath)
	if strings.Contains(string(afterOC), "ai_gateway") {
		t.Fatalf("expected legacy ai_gateway stripped from opencode config, got:\n%s", string(afterOC))
	}
}

func TestRepeatedApplyOnCleanEnvRestoresToCleanState(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmpDir, ".config"))

	for _, id := range []string{"codex", "claude", "opencode"} {
		for i, mdl := range []string{"gemini-4-carbon", "gemini-3.8-flash", "gemini-2.5-pro"} {
			if err := ApplyAgentWithOptions(id, ApplyOptions{
				GatewayURL:   "http://127.0.0.1:9099",
				DefaultModel: mdl,
				APIKey:       "sk-gw-secret",
				Models:       []string{"gemini-4-carbon", "gemini-3.8-flash", "gemini-2.5-pro"},
			}); err != nil {
				t.Fatalf("apply %s #%d failed: %v", id, i+1, err)
			}
		}

		list, err := ListAgents("http://127.0.0.1:9099")
		if err != nil {
			t.Fatal(err)
		}
		for _, ag := range list {
			if ag.ID == id {
				if ag.Status != "configured" || !ag.BackupExists || ag.ActiveModel != "gemini-2.5-pro" {
					t.Fatalf("expected %s configured with gemini-2.5-pro and backup on port 9099, got %+v", id, ag)
				}
			}
		}

		if err := RestoreAgent(id); err != nil {
			t.Fatalf("restore %s failed: %v", id, err)
		}
	}

	if fileExists(GetCodexConfigPath()) {
		t.Fatalf("codex config leaked after restore on clean env")
	}
	if fileExists(getCodexGatewayCatalogPath()) {
		t.Fatalf("codex gateway catalog should be removed on restore")
	}
	if fileExists(GetClaudeConfigPath()) || fileExists(getClaudeOnboardingStatePath()) {
		t.Fatalf("claude settings.json or .claude.json leaked after restore on clean env")
	}
	if fileExists(GetOpenCodeConfigPath()) {
		t.Fatalf("opencode config leaked after restore on clean env")
	}
}

func TestComplexPreExistingCodexRepeatedApplyAndExactRestore(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)

	codexDir := filepath.Join(tmpDir, ".codex")
	_ = os.MkdirAll(codexDir, 0755)

	origToml := `# model = "commented-model-must-not-be-extracted"
model = "o3-pro"
model_provider = "custom"
model_catalog_json = "/Users/dev/.codex/user-custom-catalog.json"

[profiles.work]
model = "gpt-5-subtable-must-stay"

[model_providers.custom]
name = "My Private Upstream"
base_url = "https://private.example.com/v1"
wire_api = "responses"
`
	origCustomCatalog := `{"custom_catalog":true}`
	origModelsCache := `{"fetched_at":"2026-01-01T00:00:00Z","models":[{"slug":"o3-pro"}]}`
	origAuthJSON := `{"OPENAI_API_KEY":"sk-user-real-openai-key"}`

	codexCfgPath := filepath.Join(codexDir, "config.toml")
	customCatalogPath := filepath.Join(codexDir, "user-custom-catalog.json")
	modelsCachePath := filepath.Join(codexDir, "models_cache.json")
	authPath := filepath.Join(codexDir, "auth.json")

	_ = os.WriteFile(codexCfgPath, []byte(origToml), 0644)
	_ = os.WriteFile(customCatalogPath, []byte(origCustomCatalog), 0644)
	_ = os.WriteFile(modelsCachePath, []byte(origModelsCache), 0644)
	_ = os.WriteFile(authPath, []byte(origAuthJSON), 0600)

	for _, mdl := range []string{"gemini-4-carbon", "gemini-3.8-flash"} {
		if err := ApplyAgentWithOptions("codex", ApplyOptions{
			GatewayURL:   "http://127.0.0.1:8088",
			DefaultModel: mdl,
			APIKey:       "sk-gw-protected",
			Models:       []string{"gemini-4-carbon", "gemini-3.8-flash"},
		}); err != nil {
			t.Fatalf("ApplyAgentWithOptions codex failed: %v", err)
		}
	}

	// ~/.codex must not receive sidecar backup files, and models_cache.json must remain untouched.
	entries, _ := os.ReadDir(codexDir)
	for _, ent := range entries {
		name := ent.Name()
		if strings.Contains(name, "stash") || strings.HasSuffix(name, ".bak") || strings.Contains(name, "snapshot") {
			t.Fatalf("unexpected sidecar file created inside ~/.codex: %s", name)
		}
	}
	cacheDuringTakeover, _ := os.ReadFile(modelsCachePath)
	if string(cacheDuringTakeover) != origModelsCache {
		t.Fatalf("~/.codex/models_cache.json must never be overwritten during takeover, got: %s", string(cacheDuringTakeover))
	}

	patchedTomlBytes, _ := os.ReadFile(codexCfgPath)
	patchedToml := string(patchedTomlBytes)
	if !strings.Contains(patchedToml, `[model_providers.custom]`) || !strings.Contains(patchedToml, `https://private.example.com/v1`) {
		t.Fatalf("[model_providers.custom] was corrupted:\n%s", patchedToml)
	}
	if !strings.Contains(patchedToml, `model = "gpt-5-subtable-must-stay"`) {
		t.Fatalf("[profiles.work] sub-table model was overwritten:\n%s", patchedToml)
	}
	catalogAfter, _ := os.ReadFile(customCatalogPath)
	if string(catalogAfter) != origCustomCatalog {
		t.Fatalf("user-custom-catalog.json was overwritten: %s", string(catalogAfter))
	}

	ags, _ := ListAgents("http://127.0.0.1:8088")
	for _, ag := range ags {
		if ag.ID == "codex" && ag.ActiveModel != "gemini-3.8-flash" {
			t.Fatalf("expected ActiveModel gemini-3.8-flash, got %q", ag.ActiveModel)
		}
	}

	if err := RestoreAgent("codex"); err != nil {
		t.Fatalf("RestoreAgent codex failed: %v", err)
	}
	restoredToml, _ := os.ReadFile(codexCfgPath)
	if string(restoredToml) != origToml {
		t.Fatalf("config.toml not restored byte-for-byte:\ngot:\n%s\nwant:\n%s", string(restoredToml), origToml)
	}
	restoredAuth, _ := os.ReadFile(authPath)
	if string(restoredAuth) != origAuthJSON {
		t.Fatalf("auth.json not restored byte-for-byte: %s", string(restoredAuth))
	}
	authInfo, err := os.Stat(authPath)
	if err != nil || authInfo.Mode().Perm() != 0600 {
		t.Fatalf("expected auth.json restored with 0600 permission, got %v (err=%v)", authInfo.Mode().Perm(), err)
	}
}

func TestMidSessionUserEditsPreservedAndClaudeInteractiveModel(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmpDir, ".config"))

	// Claude: write top-level "model" (not env.ANTHROPIC_MODEL) so /model stays interactive,
	// and preserve mid-session edits to settings.json and ~/.claude.json on restore.
	claudeDir := filepath.Join(tmpDir, ".claude")
	_ = os.MkdirAll(claudeDir, 0700)
	claudeCfg := filepath.Join(claudeDir, "settings.json")
	claudeState := filepath.Join(tmpDir, ".claude.json")

	_ = os.WriteFile(claudeCfg, []byte(`{
  "model": "claude-sonnet-4-20250514",
  "env": {
    "ANTHROPIC_API_KEY": "sk-ant-user-orig",
    "KEEP_VAR": "1"
  }
}`), 0600)
	_ = os.WriteFile(claudeState, []byte(`{"numStartups":1}`), 0600)

	if err := ApplyAgentWithOptions("claude", ApplyOptions{
		GatewayURL:   "http://127.0.0.1:8088",
		DefaultModel: "gemini-4-carbon",
		APIKey:       "sk-gw",
	}); err != nil {
		t.Fatalf("ApplyAgent claude failed: %v", err)
	}

	appliedRaw, _ := os.ReadFile(claudeCfg)
	var appliedMap map[string]interface{}
	_ = json.Unmarshal(appliedRaw, &appliedMap)
	if appliedMap["model"] != "gemini-4-carbon" {
		t.Fatalf("expected top-level model gemini-4-carbon, got %v", appliedMap["model"])
	}
	envMap := appliedMap["env"].(map[string]interface{})
	if _, locked := envMap["ANTHROPIC_MODEL"]; locked {
		t.Fatalf("env.ANTHROPIC_MODEL must not be set so Claude Code /model command stays interactive")
	}

	// Simulate mid-session user/CLI additions to settings.json and ~/.claude.json.
	appliedMap["mcpServers"] = map[string]interface{}{
		"filesystem": map[string]interface{}{"command": "npx"},
	}
	bMid, _ := json.MarshalIndent(appliedMap, "", "  ")
	_ = os.WriteFile(claudeCfg, append(bMid, '\n'), 0600)
	_ = os.WriteFile(claudeState, []byte(`{"numStartups":1,"hasCompletedOnboarding":true,"projects":{"/repo":{"lastCost":0.12}}}`), 0600)

	if err := RestoreAgent("claude"); err != nil {
		t.Fatalf("RestoreAgent claude failed: %v", err)
	}
	restoredClaudeBytes, _ := os.ReadFile(claudeCfg)
	var restoredClaude map[string]interface{}
	if err := json.Unmarshal(restoredClaudeBytes, &restoredClaude); err != nil {
		t.Fatalf("invalid restored claude json: %v", err)
	}
	if restoredClaude["model"] != "claude-sonnet-4-20250514" {
		t.Fatalf("expected original model restored, got %v", restoredClaude["model"])
	}
	if restoredClaude["mcpServers"] == nil {
		t.Fatalf("mid-session user-added mcpServers was lost on restore: %s", string(restoredClaudeBytes))
	}
	restoredEnv := restoredClaude["env"].(map[string]interface{})
	if restoredEnv["ANTHROPIC_API_KEY"] != "sk-ant-user-orig" || restoredEnv["KEEP_VAR"] != "1" {
		t.Fatalf("expected original env restored, got %+v", restoredEnv)
	}
	if _, hasGW := restoredEnv["ANTHROPIC_BASE_URL"]; hasGW {
		t.Fatalf("gateway ANTHROPIC_BASE_URL leaked after restore: %+v", restoredEnv)
	}
	restoredStateBytes, _ := os.ReadFile(claudeState)
	if !strings.Contains(string(restoredStateBytes), `"/repo"`) || strings.Contains(string(restoredStateBytes), `"hasCompletedOnboarding"`) {
		t.Fatalf("expected .claude.json mid-session projects preserved and onboarding flag rolled back, got: %s", string(restoredStateBytes))
	}

	// Codex: preserve mid-session [mcp_servers.git] addition on restore.
	codexDir := filepath.Join(tmpDir, ".codex")
	_ = os.MkdirAll(codexDir, 0755)
	codexCfg := filepath.Join(codexDir, "config.toml")
	_ = os.WriteFile(codexCfg, []byte("model = \"o3\"\n\n[features]\nsandbox = true\n"), 0644)

	if err := ApplyAgent("codex", "http://127.0.0.1:8088", "gemini-3.8-flash"); err != nil {
		t.Fatal(err)
	}
	midCodex, _ := os.ReadFile(codexCfg)
	_ = os.WriteFile(codexCfg, append(midCodex, []byte("\n[mcp_servers.git]\ncommand = \"uvx\"\n")...), 0644)

	if err := RestoreAgent("codex"); err != nil {
		t.Fatal(err)
	}
	afterCodexBytes, _ := os.ReadFile(codexCfg)
	afterCodex := string(afterCodexBytes)
	if !strings.Contains(afterCodex, `model = "o3"`) || !strings.Contains(afterCodex, `[mcp_servers.git]`) {
		t.Fatalf("expected original model AND mid-session [mcp_servers.git] preserved:\n%s", afterCodex)
	}
	if strings.Contains(afterCodex, "lapwing") || strings.Contains(afterCodex, "127.0.0.1:8088") {
		t.Fatalf("gateway config leaked in codex after field-stash restore:\n%s", afterCodex)
	}

	// OpenCode: preserve mid-session mcp addition on restore.
	ocCfg := GetOpenCodeConfigPath()
	_ = os.MkdirAll(filepath.Dir(ocCfg), 0755)
	_ = os.WriteFile(ocCfg, []byte(`{"model":"anthropic/claude-3-7-sonnet"}`), 0600)
	if err := ApplyAgent("opencode", "http://127.0.0.1:8088", "gemini-4-carbon"); err != nil {
		t.Fatal(err)
	}
	var ocMid map[string]interface{}
	ocRaw, _ := os.ReadFile(ocCfg)
	_ = json.Unmarshal(ocRaw, &ocMid)
	ocMid["mcp"] = map[string]interface{}{"fetch": map[string]interface{}{"type": "local"}}
	ocMidBytes, _ := json.MarshalIndent(ocMid, "", "  ")
	_ = os.WriteFile(ocCfg, ocMidBytes, 0600)

	if err := RestoreAgent("opencode"); err != nil {
		t.Fatal(err)
	}
	ocRestoredRaw, _ := os.ReadFile(ocCfg)
	var ocRestored map[string]interface{}
	_ = json.Unmarshal(ocRestoredRaw, &ocRestored)
	if ocRestored["model"] != "anthropic/claude-3-7-sonnet" || ocRestored["mcp"] == nil {
		t.Fatalf("expected OpenCode original model and mid-session mcp preserved, got: %s", string(ocRestoredRaw))
	}
}

func TestSymlinkBOMAndJSONCCompatibility(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmpDir, ".config"))

	// Symlink + UTF-8 BOM + JSONC comments and trailing commas
	dotfilesDir := filepath.Join(tmpDir, "dotfiles")
	_ = os.MkdirAll(dotfilesDir, 0700)
	realClaudeTarget := filepath.Join(dotfilesDir, "claude.settings.json")
	origWithBOMAndJSONC := "\xef\xbb\xbf{\n  // user comment in dotfiles\n  \"alwaysThinkingEnabled\": true,\n  /* block comment */\n  \"env\": {\n    \"CUSTOM_FLAG\": \"yes\", // trailing comma\n  },\n}\n"
	_ = os.WriteFile(realClaudeTarget, []byte(origWithBOMAndJSONC), 0600)

	claudeLink := GetClaudeConfigPath()
	_ = os.MkdirAll(filepath.Dir(claudeLink), 0700)
	if err := os.Symlink(realClaudeTarget, claudeLink); err != nil {
		t.Fatalf("symlink setup failed: %v", err)
	}

	// OpenCode opencode.jsonc detection
	ocJsoncPath := filepath.Join(tmpDir, ".config", "opencode", "opencode.jsonc")
	_ = os.MkdirAll(filepath.Dir(ocJsoncPath), 0755)
	origOCJsonc := "// OpenCode JSONC config\n{\n  \"theme\": \"dark\",\n}\n"
	_ = os.WriteFile(ocJsoncPath, []byte(origOCJsonc), 0600)
	if gotPath := GetOpenCodeConfigPath(); gotPath != ocJsoncPath {
		t.Fatalf("expected GetOpenCodeConfigPath to detect opencode.jsonc, got %s", gotPath)
	}

	if err := ApplyAgent("claude", "http://127.0.0.1:8088", "gemini-4-carbon"); err != nil {
		t.Fatalf("ApplyAgent on JSONC+BOM symlink failed: %v", err)
	}
	if err := ApplyAgent("opencode", "http://127.0.0.1:8088", "gemini-4-carbon"); err != nil {
		t.Fatalf("ApplyAgent on opencode.jsonc failed: %v", err)
	}

	linkInfo, err := os.Lstat(claudeLink)
	if err != nil || linkInfo.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("symlink at %s was broken by writeFileAtomic! mode=%v err=%v", claudeLink, linkInfo.Mode(), err)
	}
	targetDuring, _ := os.ReadFile(realClaudeTarget)
	if !strings.HasPrefix(string(targetDuring), "\xef\xbb\xbf") {
		t.Fatalf("expected UTF-8 BOM preserved on symlink target during takeover")
	}

	if err := RestoreAgent("claude"); err != nil {
		t.Fatalf("RestoreAgent claude failed: %v", err)
	}
	if err := RestoreAgent("opencode"); err != nil {
		t.Fatalf("RestoreAgent opencode failed: %v", err)
	}
	linkInfoAfter, err := os.Lstat(claudeLink)
	if err != nil || linkInfoAfter.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("symlink broken after RestoreAgent!")
	}
	targetRestored, _ := os.ReadFile(realClaudeTarget)
	if string(targetRestored) != origWithBOMAndJSONC {
		t.Fatalf("expected exact BOM+JSONC restore, got:\n%q\nwant:\n%q", string(targetRestored), origWithBOMAndJSONC)
	}
	ocRestored, _ := os.ReadFile(ocJsoncPath)
	if string(ocRestored) != origOCJsonc {
		t.Fatalf("expected exact opencode.jsonc restore, got:\n%q", string(ocRestored))
	}
}

func TestRestoreAllOnQuitAndRewireOnStart(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)

	gwURL := "http://127.0.0.1:8088"
	if err := ApplyAgent("codex", gwURL, "gemini-3.8-flash"); err != nil {
		t.Fatal(err)
	}
	if err := ApplyAgent("claude", gwURL, "gemini-4-carbon"); err != nil {
		t.Fatal(err)
	}

	restored, err := RestoreAllOnQuit(gwURL)
	if err != nil {
		t.Fatalf("RestoreAllOnQuit failed: %v", err)
	}
	if len(restored) != 2 {
		t.Fatalf("expected 2 agents restored on quit, got %v", restored)
	}

	agsOffline, _ := ListAgents(gwURL)
	for _, ag := range agsOffline {
		if ag.Status == "configured" {
			t.Fatalf("agent %s should be temporarily detached while gateway is quit", ag.ID)
		}
	}

	rewired, err := RewireOnStart(ApplyOptions{
		GatewayURL:   gwURL,
		DefaultModel: "auto",
		APIKey:       "sk-reboot",
	})
	if err != nil {
		t.Fatalf("RewireOnStart failed: %v", err)
	}
	if len(rewired) != 2 {
		t.Fatalf("expected 2 agents rewired on start, got %v", rewired)
	}

	agsOnline, _ := ListAgents(gwURL)
	statusByID := map[string]string{}
	modelByID := map[string]string{}
	for _, ag := range agsOnline {
		statusByID[ag.ID] = ag.Status
		modelByID[ag.ID] = ag.ActiveModel
	}
	if statusByID["codex"] != "configured" || modelByID["codex"] != "gemini-3.8-flash" {
		t.Fatalf("codex not properly rewired: status=%s model=%s", statusByID["codex"], modelByID["codex"])
	}
	if statusByID["claude"] != "configured" || modelByID["claude"] != "gemini-4-carbon" {
		t.Fatalf("claude not properly rewired: status=%s model=%s", statusByID["claude"], modelByID["claude"])
	}

	// Second call is idempotent once quit_restored.json has been consumed.
	rewiredAgain, _ := RewireOnStart(ApplyOptions{GatewayURL: gwURL})
	if len(rewiredAgain) != 0 {
		t.Fatalf("expected second RewireOnStart to be no-op, got %v", rewiredAgain)
	}
}

func TestRepeatedApplyPreservesMidSessionUserEdits(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmpDir, ".config"))

	// Codex: Apply #1 -> user adds [mcp_servers.git] -> Apply #2 -> Restore preserves [mcp_servers.git]
	codexCfg := GetCodexConfigPath()
	_ = os.MkdirAll(filepath.Dir(codexCfg), 0755)
	_ = os.WriteFile(codexCfg, []byte("model = \"o3\"\n"), 0644)

	if err := ApplyAgent("codex", "http://127.0.0.1:8088", "gemini-4-carbon"); err != nil {
		t.Fatal(err)
	}
	midCodex, _ := os.ReadFile(codexCfg)
	_ = os.WriteFile(codexCfg, append(midCodex, []byte("\n[mcp_servers.git]\ncommand = \"uvx\"\n")...), 0644)

	if err := ApplyAgent("codex", "http://127.0.0.1:8088", "gemini-3.8-flash"); err != nil {
		t.Fatal(err)
	}
	if err := RestoreAgent("codex"); err != nil {
		t.Fatal(err)
	}
	afterCodexBytes, _ := os.ReadFile(codexCfg)
	afterCodex := string(afterCodexBytes)
	if !strings.Contains(afterCodex, `model = "o3"`) || !strings.Contains(afterCodex, `[mcp_servers.git]`) {
		t.Fatalf("repeated apply masked codex mid-session edits:\n%s", afterCodex)
	}
	if strings.Contains(afterCodex, "lapwing") {
		t.Fatalf("gateway section leaked after restore:\n%s", afterCodex)
	}

	// Claude: Apply #1 -> user edits settings.json + CLI writes ~/.claude.json projects -> Apply #2 -> Restore preserves both
	claudeCfg := GetClaudeConfigPath()
	claudeState := getClaudeOnboardingStatePath()
	_ = os.MkdirAll(filepath.Dir(claudeCfg), 0700)
	_ = os.WriteFile(claudeCfg, []byte(`{"model":"claude-sonnet-4","env":{"ANTHROPIC_API_KEY":"sk-orig"}}`), 0600)
	_ = os.WriteFile(claudeState, []byte(`{"numStartups":1}`), 0600)

	if err := ApplyAgent("claude", "http://127.0.0.1:8088", "gemini-4-carbon"); err != nil {
		t.Fatal(err)
	}
	var midClaude map[string]interface{}
	rawClaude, _ := os.ReadFile(claudeCfg)
	_ = json.Unmarshal(rawClaude, &midClaude)
	midClaude["mcpServers"] = map[string]interface{}{"fs": map[string]interface{}{"command": "npx"}}
	bClaude, _ := json.MarshalIndent(midClaude, "", "  ")
	_ = os.WriteFile(claudeCfg, append(bClaude, '\n'), 0600)
	_ = os.WriteFile(claudeState, []byte(`{"numStartups":1,"hasCompletedOnboarding":true,"projects":{"/work":{}}}`), 0600)

	if err := ApplyAgent("claude", "http://127.0.0.1:8088", "gemini-3.8-flash"); err != nil {
		t.Fatal(err)
	}
	if err := RestoreAgent("claude"); err != nil {
		t.Fatal(err)
	}
	restoredClaudeBytes, _ := os.ReadFile(claudeCfg)
	var restoredClaude map[string]interface{}
	_ = json.Unmarshal(restoredClaudeBytes, &restoredClaude)
	if restoredClaude["model"] != "claude-sonnet-4" || restoredClaude["mcpServers"] == nil {
		t.Fatalf("repeated apply masked claude settings.json edits: %s", string(restoredClaudeBytes))
	}
	restoredEnv := restoredClaude["env"].(map[string]interface{})
	if restoredEnv["ANTHROPIC_API_KEY"] != "sk-orig" {
		t.Fatalf("expected original ANTHROPIC_API_KEY restored, got %+v", restoredEnv)
	}
	restoredStateBytes, _ := os.ReadFile(claudeState)
	if !strings.Contains(string(restoredStateBytes), `"/work"`) || strings.Contains(string(restoredStateBytes), `"hasCompletedOnboarding"`) {
		t.Fatalf("repeated apply wiped ~/.claude.json mid-session projects: %s", string(restoredStateBytes))
	}
}

func TestJSONNullAndURLStringInJSONC(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmpDir, ".config"))

	// Literal null must not panic
	claudeCfg := GetClaudeConfigPath()
	_ = os.MkdirAll(filepath.Dir(claudeCfg), 0700)
	_ = os.WriteFile(claudeCfg, []byte("// comment\nnull\n"), 0600)
	_ = os.WriteFile(getClaudeOnboardingStatePath(), []byte("null"), 0600)

	if err := ApplyAgent("claude", "http://127.0.0.1:8088", "gemini-4-carbon"); err != nil {
		t.Fatalf("ApplyAgent claude on null JSON failed: %v", err)
	}
	if err := RestoreAgent("claude"); err != nil {
		t.Fatal(err)
	}

	// URLs containing // inside JSONC strings must not be stripped as comments, and real comments must stay intact.
	ocJsonc := filepath.Join(tmpDir, ".config", "opencode", "opencode.jsonc")
	_ = os.MkdirAll(filepath.Dir(ocJsonc), 0755)
	_ = os.WriteFile(ocJsonc, []byte("{\n  // top comment\n  \"customEndpoint\": \"http://127.0.0.1:8088/v1\", /* inline */\n}\n"), 0600)

	if err := ApplyAgent("opencode", "http://127.0.0.1:8088", "gemini-4-carbon"); err != nil {
		t.Fatalf("ApplyAgent opencode on JSONC with URL string failed: %v", err)
	}
	appliedOC, _ := os.ReadFile(ocJsonc)
	if !strings.Contains(string(appliedOC), "// top comment") || !strings.Contains(string(appliedOC), "/* inline */") {
		t.Fatalf("expected JSONC comments preserved during surgical edit, got:\n%s", string(appliedOC))
	}
	var ocMap map[string]interface{}
	if err := unmarshalJSONC(appliedOC, &ocMap); err != nil {
		t.Fatalf("invalid applied opencode JSONC: %v\ncontent:\n%s", err, string(appliedOC))
	}
	if ocMap["customEndpoint"] != "http://127.0.0.1:8088/v1" {
		t.Fatalf("URL inside JSONC string was corrupted: %v", ocMap["customEndpoint"])
	}
	if err := RestoreAgent("opencode"); err != nil {
		t.Fatal(err)
	}
}

func TestConfigOnlyAgentNeverSetsProxyAndRestoresCleanly(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("GATEWAY_DATA_DIR", filepath.Join(tmpDir, ".gemini-proxy"))

	for _, alias := range []string{"agy", "antigravity", "antigravity-cli", " AGY "} {
		if normalizeAgentID(alias) != "agy" || IsConfigOnlyAgent(alias) {
			t.Fatalf("expected %q to normalize to 'agy' with gateway takeover unlocked", alias)
		}
	}

	agyCfg := GetAgyConfigPath()
	_ = os.MkdirAll(filepath.Dir(agyCfg), 0700)
	origSettings := `{
  // keep my agy comment
  "allowNonWorkspaceAccess": true,
  "permissions": { "allow": ["Bash(git:*)"] },
  "statusLine": "compact",
  "trustedWorkspaces": ["/tmp/work"],
  "baseUrl": "http://127.0.0.1:8088",
  "env": {
    "CUSTOM_KEEP": "hello",
    "GOOGLE_GENAI_USE_VERTEXAI": "true",
    "GOOGLE_CLOUD_PROJECT": "old-proj",
    "GOOGLE_CLOUD_LOCATION": "global",
    "GOOGLE_APPLICATION_CREDENTIALS": "/tmp/sa.json",
    "GOOGLE_API_KEY": "old-google-key"
  }
}
`
	_ = os.WriteFile(agyCfg, []byte(origSettings), 0600)

	if err := ApplyAgentWithOptions("agy", ApplyOptions{
		GatewayURL:   "http://127.0.0.1:8088",
		DefaultModel: "gemini-3.1-pro",
	}); err != nil {
		t.Fatalf("ApplyAgentWithOptions(agy) failed: %v", err)
	}
	gwCfgBytes, _ := os.ReadFile(agyCfg)
	var gwCfg map[string]interface{}
	if err := unmarshalJSONC(gwCfgBytes, &gwCfg); err != nil {
		t.Fatalf("invalid agy settings.json after gateway apply: %v", err)
	}
	gwEnv, _ := gwCfg["env"].(map[string]interface{})
	if gwCfg["modelProvider"] != "gemini" || gwCfg["model"] != "gemini-3.1-pro" ||
		gwEnv["GEMINI_API_KEY"] != "gateway-local" || gwEnv["GOOGLE_GEMINI_BASE_URL"] != "http://127.0.0.1:8088" {
		t.Fatalf("unexpected agy gateway config: %+v", gwCfg)
	}
	for _, forbidden := range []string{"GOOGLE_GENAI_USE_VERTEXAI", "GOOGLE_CLOUD_PROJECT", "GOOGLE_CLOUD_LOCATION", "GOOGLE_APPLICATION_CREDENTIALS", "GOOGLE_API_KEY"} {
		if gwEnv[forbidden] != nil {
			t.Fatalf("expected conflicting Vertex var %s removed on gateway apply, got %v", forbidden, gwEnv[forbidden])
		}
	}
	if err := RestoreAgent("agy"); err != nil {
		t.Fatalf("RestoreAgent(agy) after gateway apply failed: %v", err)
	}
	restoredGW, _ := os.ReadFile(agyCfg)
	if string(restoredGW) != origSettings {
		t.Fatalf("expected exact settings.json restore after gateway apply:\ngot:\n%s\nwant:\n%s", string(restoredGW), origSettings)
	}

	if err := SaveAgentConfigOnly("agy", ConfigOnlyOptions{
		AuthMode: "gemini-api-key",
		APIKey:   "AIzaSyOfficialTestKey123456",
		Model:    "gemini-3.1-pro",
	}); err != nil {
		t.Fatalf("SaveAgentConfigOnly failed: %v", err)
	}

	afterCfgBytes, _ := os.ReadFile(agyCfg)
	afterCfg := string(afterCfgBytes)
	if strings.Contains(afterCfg, "GOOGLE_GEMINI_BASE_URL") || strings.Contains(afterCfg, "baseUrl") || strings.Contains(afterCfg, "127.0.0.1") {
		t.Fatalf("reverse proxy URL must be stripped from agy settings.json, got:\n%s", afterCfg)
	}
	if !strings.Contains(afterCfg, "// keep my agy comment") {
		t.Fatalf("expected JSONC comment preserved in ~/.gemini/antigravity-cli/settings.json, got:\n%s", afterCfg)
	}
	var parsedCfg map[string]interface{}
	if err := unmarshalJSONC(afterCfgBytes, &parsedCfg); err != nil {
		t.Fatalf("invalid agy settings.json after save: %v", err)
	}
	if parsedCfg["modelProvider"] != "gemini" || parsedCfg["model"] != "gemini-3.1-pro" || parsedCfg["allowNonWorkspaceAccess"] != true || parsedCfg["statusLine"] != "compact" {
		t.Fatalf("unexpected top-level agy settings after save: %+v", parsedCfg)
	}
	if parsedCfg["permissions"] == nil || parsedCfg["trustedWorkspaces"] == nil {
		t.Fatalf("expected permissions and trustedWorkspaces preserved, got: %+v", parsedCfg)
	}
	envObj, _ := parsedCfg["env"].(map[string]interface{})
	if envObj["GEMINI_API_KEY"] != "AIzaSyOfficialTestKey123456" || envObj["CUSTOM_KEEP"] != "hello" {
		t.Fatalf("unexpected env map after save: %+v", envObj)
	}

	archiveDir := filepath.Join(getGatewayPrivateDir(), "agent_backups", "live-first-write")
	archivePath := filepath.Join(archiveDir, "agy_settings.json_"+sha256Hex([]byte(origSettings))[:8]+".orig")
	if !fileExists(archivePath) {
		t.Fatalf("expected pristine live-first-write archive at %s", archivePath)
	}

	inspect, err := InspectAgentConfig("agy")
	if err != nil || inspect.AgentID != "agy" || inspect.AuthMode != "gemini-api-key" || !inspect.HasAPIKey || inspect.Model != "gemini-3.1-pro" {
		t.Fatalf("unexpected InspectAgentConfig result: %+v (err=%v)", inspect, err)
	}

	if _, err := RestoreAllOnQuit("http://127.0.0.1:8088"); err != nil {
		t.Fatal(err)
	}
	inspectAfterQuit, _ := InspectAgentConfig("agy")
	if !inspectAfterQuit.HasAPIKey {
		t.Fatalf("RestoreAllOnQuit must NOT wipe config_only official credentials!")
	}

	if err := RestoreAgent("agy"); err != nil {
		t.Fatalf("RestoreAgent agy failed: %v", err)
	}
	restoredCfg, _ := os.ReadFile(agyCfg)
	if string(restoredCfg) != origSettings {
		t.Fatalf("expected exact settings.json restore:\ngot:\n%s\nwant:\n%s", string(restoredCfg), origSettings)
	}
}

func TestOpenCodePathPinningAndDriftAwareRestore(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmpDir, ".config"))

	// OpenCode starts with opencode.jsonc; if opencode.json appears mid-session, restore must still target opencode.jsonc.
	ocDir := filepath.Join(tmpDir, ".config", "opencode")
	_ = os.MkdirAll(ocDir, 0755)
	jsoncFile := filepath.Join(ocDir, "opencode.jsonc")
	jsonFile := filepath.Join(ocDir, "opencode.json")
	origJsonc := "// my jsonc\n{\n  \"theme\": \"catppuccin\"\n}\n"
	_ = os.WriteFile(jsoncFile, []byte(origJsonc), 0600)

	if err := ApplyAgent("opencode", "http://127.0.0.1:8088", "gemini-4-carbon"); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(jsonFile, []byte("{\"unrelated\":true}\n"), 0600)

	if err := RestoreAgent("opencode"); err != nil {
		t.Fatal(err)
	}
	restoredJsonc, _ := os.ReadFile(jsoncFile)
	if string(restoredJsonc) != origJsonc {
		t.Fatalf("opencode.jsonc was left polluted after path shift!\ngot:\n%s\nwant:\n%s", string(restoredJsonc), origJsonc)
	}
	untouchedJson, _ := os.ReadFile(jsonFile)
	if string(untouchedJson) != "{\"unrelated\":true}\n" {
		t.Fatalf("unrelated opencode.json should not be mutated, got: %s", string(untouchedJson))
	}
}

func TestDirectProviderSingleActiveVsGatewayMode(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("GATEWAY_DATA_DIR", filepath.Join(tmpDir, ".gemini-proxy"))

	saJSON1 := `{"type":"service_account","project_id":"gcp-enterprise-1","client_email":"sa1@gcp-enterprise-1.iam.gserviceaccount.com","private_key":"-----BEGIN PRIVATE KEY-----\ndummy1\n-----END PRIVATE KEY-----\n"}`
	saJSON2 := `{"type":"service_account","project_id":"gcp-team-2","client_email":"sa2@gcp-team-2.iam.gserviceaccount.com","private_key":"-----BEGIN PRIVATE KEY-----\ndummy2\n-----END PRIVATE KEY-----\n"}`

	// Direct mode on agy: only the latest applied provider remains active.
	if err := ApplyDirectProvider("agy", DirectProviderOptions{
		ProviderName:    "gcp-1",
		ProviderType:    "gcp_vertex_ai",
		AuthType:        "credentials_json",
		CredentialsJSON: saJSON1,
		Location:        "us-central1",
		Model:           "gemini-3.1-pro",
	}); err != nil {
		t.Fatalf("ApplyDirectProvider(gcp-1) failed: %v", err)
	}

	if err := ApplyDirectProvider("agy", DirectProviderOptions{
		ProviderName:    "gcp-2",
		ProviderType:    "gcp_vertex_ai",
		AuthType:        "credentials_json",
		CredentialsJSON: saJSON2,
		Location:        "global",
		Model:           "gemini-2.5-flash",
	}); err != nil {
		t.Fatalf("ApplyDirectProvider(gcp-2) failed: %v", err)
	}

	agents, _ := ListAgents("http://127.0.0.1:8088")
	for _, ag := range agents {
		if ag.ID == "agy" && (ag.ActiveProvider != "gcp-2" || ag.ActiveModel != "gemini-2.5-flash" || ag.Name != "Antigravity CLI (agy)") {
			t.Fatalf("expected agy active_provider=gcp-2, got: %+v", ag)
		}
	}

	// Switching to AI Studio must remove old GCP GOOGLE_APPLICATION_CREDENTIALS.
	if err := ApplyDirectProvider("agy", DirectProviderOptions{
		ProviderName: "aistudio-1",
		ProviderType: "google_ai_studio",
		AuthType:     "api_key",
		APIKey:       "AIzaSyPersonalKey9999",
		Model:        "gemini-2.5-pro",
	}); err != nil {
		t.Fatalf("ApplyDirectProvider(aistudio-1) failed: %v", err)
	}
	cfgBytes, _ := os.ReadFile(GetAgyConfigPath())
	var parsedAgy map[string]interface{}
	if err := unmarshalJSONC(cfgBytes, &parsedAgy); err != nil {
		t.Fatalf("invalid agy settings.json after switching to aistudio-1: %v", err)
	}
	envAgy, _ := parsedAgy["env"].(map[string]interface{})
	if parsedAgy["modelProvider"] != "gemini" || envAgy["GEMINI_API_KEY"] != "AIzaSyPersonalKey9999" || envAgy["GOOGLE_APPLICATION_CREDENTIALS"] != nil {
		t.Fatalf("unexpected settings.json after switching to aistudio-1:\n%s", string(cfgBytes))
	}

	// Claude Code: switching from direct mode to gateway mode is mutually exclusive.
	if err := ApplyDirectProvider("claude", DirectProviderOptions{
		ProviderName: "anthropic-main",
		ProviderType: "anthropic",
		APIKey:       "sk-ant-direct-123",
		Model:        "claude-sonnet-4-5",
	}); err != nil {
		t.Fatalf("ApplyDirectProvider(claude, anthropic-main) failed: %v", err)
	}
	agentsDirect, _ := ListAgents("http://127.0.0.1:8088")
	for _, ag := range agentsDirect {
		if ag.ID == "claude" && (ag.ActiveMode != "direct_provider" || ag.ActiveProvider != "anthropic-main") {
			t.Fatalf("expected claude in direct_provider mode (anthropic-main), got: %+v", ag)
		}
	}

	if err := ApplyAgent("claude", "http://127.0.0.1:8088", "gemini-4-carbon"); err != nil {
		t.Fatal(err)
	}
	agentsGW, _ := ListAgents("http://127.0.0.1:8088")
	for _, ag := range agentsGW {
		if ag.ID == "claude" && (ag.ActiveMode != "gateway" || ag.ActiveProvider != "") {
			t.Fatalf("expected claude in gateway mode with cleared active_provider, got: %+v", ag)
		}
	}
}

func TestProtocolCompatibilityMatrixAndGatewayGuard(t *testing.T) {
	matrix := []struct {
		agentID string
		provTyp string
		want    bool
	}{
		{"codex", "openai_responses", true},
		{"codex", "openai_chat", false},
		{"codex", "openai_compatible", false},
		{"codex", "gcp_vertex_ai", false},
		{"codex", "google_ai_studio", false},
		{"codex", "anthropic", false},

		{"opencode", "openai_chat", true},
		{"opencode", "openai_compatible", true},
		{"opencode", "openrouter", true},
		{"opencode", "openai_responses", false},
		{"opencode", "gcp_vertex_ai", false},
		{"opencode", "google_ai_studio", false},
		{"opencode", "anthropic", false},

		{"claude", "anthropic", true},
		{"claude", "gcp_vertex_ai", false},
		{"claude", "google_ai_studio", false},
		{"claude", "openai_chat", false},
		{"claude", "openai_responses", false},

		{"agy", "google_ai_studio", true},
		{"agy", "gcp_vertex_ai", true},
		{"agy", "openai_responses", false},
		{"agy", "openai_chat", false},
		{"agy", "anthropic", false},
	}

	for _, tc := range matrix {
		got := IsDirectCompatible(tc.agentID, tc.provTyp)
		if got != tc.want {
			t.Fatalf("IsDirectCompatible(%q, %q) = %v, want %v", tc.agentID, tc.provTyp, got, tc.want)
		}
	}

	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("GATEWAY_DATA_DIR", filepath.Join(tmpDir, ".gemini-proxy"))

	incompatibleCalls := []struct {
		agentID string
		opts    DirectProviderOptions
	}{
		{"codex", DirectProviderOptions{ProviderName: "gcp", ProviderType: "gcp_vertex_ai", APIKey: "k"}},
		{"codex", DirectProviderOptions{ProviderName: "aistudio", ProviderType: "google_ai_studio", APIKey: "k"}},
		{"codex", DirectProviderOptions{ProviderName: "deepseek", ProviderType: "openai_chat", APIKey: "k"}},
		{"opencode", DirectProviderOptions{ProviderName: "gcp", ProviderType: "gcp_vertex_ai", APIKey: "k"}},
		{"opencode", DirectProviderOptions{ProviderName: "aistudio", ProviderType: "google_ai_studio", APIKey: "k"}},
		{"claude", DirectProviderOptions{ProviderName: "gcp", ProviderType: "gcp_vertex_ai", APIKey: "k"}},
		{"claude", DirectProviderOptions{ProviderName: "aistudio", ProviderType: "google_ai_studio", APIKey: "k"}},
		{"claude", DirectProviderOptions{ProviderName: "deepseek", ProviderType: "openai_chat", APIKey: "k"}},
		{"agy", DirectProviderOptions{ProviderName: "openai", ProviderType: "openai_responses", APIKey: "k"}},
	}
	for _, ic := range incompatibleCalls {
		if err := ApplyDirectProvider(ic.agentID, ic.opts); err == nil {
			t.Fatalf("expected ApplyDirectProvider(%s, %s) to be rejected due to protocol mismatch", ic.agentID, ic.opts.ProviderType)
		}
	}

	if err := ApplyDirectProvider("codex", DirectProviderOptions{
		ProviderName: "openai-resp",
		ProviderType: "openai_responses",
		APIKey:       "sk-123",
		BaseURL:      "http://127.0.0.1:8088/v1",
		GatewayURL:   "http://127.0.0.1:8088",
		Model:        "gpt-5-codex",
	}); err == nil {
		t.Fatalf("expected direct provider with local gateway BaseURL to be rejected")
	}
}

func TestDirectModeIndependentBaseURLFormatsSwitchAndExactRestore(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmpDir, ".config"))
	t.Setenv("GATEWAY_DATA_DIR", filepath.Join(tmpDir, ".gemini-proxy"))
	gwURL := "http://127.0.0.1:8088"

	codexDir := filepath.Join(tmpDir, ".codex")
	_ = os.MkdirAll(codexDir, 0755)
	origCodexToml := "# user comment\nmodel = \"o3\"\napproval_policy = \"on-request\"\n\n[mcp_servers.git]\ncommand = \"uvx\"\n"
	origCodexAuth := "{\"tokens\":{\"access_token\":\"user-chatgpt-oauth-keep-intact\"}}\n"
	_ = os.WriteFile(filepath.Join(codexDir, "config.toml"), []byte(origCodexToml), 0644)
	_ = os.WriteFile(filepath.Join(codexDir, "auth.json"), []byte(origCodexAuth), 0600)

	claudeDir := filepath.Join(tmpDir, ".claude")
	_ = os.MkdirAll(claudeDir, 0700)
	origClaudeJSONC := "{\n  // keep claude comment\n  \"permissions\": {\n    \"allow\": [\"Bash(git status)\"]\n  }\n}\n"
	_ = os.WriteFile(filepath.Join(claudeDir, "settings.json"), []byte(origClaudeJSONC), 0600)

	ocDir := filepath.Join(tmpDir, ".config", "opencode")
	_ = os.MkdirAll(ocDir, 0755)
	origOpenCodeJSON := "{\n  \"theme\": \"tokyonight\",\n  \"provider\": {\n    \"my_local\": {\n      \"options\": {\n        \"baseURL\": \"http://localhost:11434/v1\"\n      }\n    }\n  }\n}\n"
	_ = os.WriteFile(filepath.Join(ocDir, "opencode.json"), []byte(origOpenCodeJSON), 0600)

	// Codex direct mode with independent Responses base URL (root domain auto-appends /v1).
	if err := ApplyDirectProvider("codex", DirectProviderOptions{
		ProviderName: "corp-responses",
		ProviderType: "openai_responses",
		APIKey:       "sk-direct-resp-001",
		BaseURL:      "https://responses.corp.example.com",
		GatewayURL:   gwURL,
		Model:        "gpt-5-codex",
	}); err != nil {
		t.Fatalf("ApplyDirectProvider codex failed: %v", err)
	}

	codexRaw, _ := os.ReadFile(GetCodexConfigPath())
	if strings.Contains(string(codexRaw), "127.0.0.1:8088") {
		t.Fatalf("codex direct config must not contain gateway URL:\n%s", string(codexRaw))
	}
	if !strings.Contains(string(codexRaw), `wire_api = "responses"`) || !strings.Contains(string(codexRaw), `base_url = "https://responses.corp.example.com/v1"`) {
		t.Fatalf("unexpected codex direct config:\n%s", string(codexRaw))
	}
	authAfter, _ := os.ReadFile(filepath.Join(codexDir, "auth.json"))
	if string(authAfter) != origCodexAuth {
		t.Fatalf("codex auth.json OAuth token must remain untouched! got: %s", string(authAfter))
	}
	okCodex, msgCodex, err := TestAgentWithAuth("codex", gwURL, "")
	if err != nil || !okCodex || !strings.Contains(msgCodex, "responses.corp.example.com/v1") {
		t.Fatalf("TestAgentWithAuth codex direct failed: ok=%v msg=%q err=%v", okCodex, msgCodex, err)
	}

	// Claude direct mode strips trailing /v1 from Anthropic base URL.
	if err := ApplyDirectProvider("claude", DirectProviderOptions{
		ProviderName: "anth-direct",
		ProviderType: "anthropic",
		APIKey:       "sk-ant-direct-999",
		BaseURL:      "https://anthropic-gateway.corp.example.com/v1",
		GatewayURL:   gwURL,
		Model:        "claude-sonnet-4-5",
	}); err != nil {
		t.Fatalf("ApplyDirectProvider claude failed: %v", err)
	}
	claudeRaw, _ := os.ReadFile(GetClaudeConfigPath())
	if !strings.Contains(string(claudeRaw), "// keep claude comment") ||
		!strings.Contains(string(claudeRaw), `"ANTHROPIC_BASE_URL": "https://anthropic-gateway.corp.example.com"`) ||
		!strings.Contains(string(claudeRaw), `"ANTHROPIC_AUTH_TOKEN": "sk-ant-direct-999"`) ||
		strings.Contains(string(claudeRaw), `"ANTHROPIC_API_KEY"`) {
		t.Fatalf("unexpected claude custom relay direct config (should use ANTHROPIC_AUTH_TOKEN):\n%s", string(claudeRaw))
	}
	okClaude, msgClaude, err := TestAgentWithAuth("claude", gwURL, "")
	if err != nil || !okClaude || !strings.Contains(msgClaude, "anthropic-gateway.corp.example.com") {
		t.Fatalf("TestAgentWithAuth claude direct failed: ok=%v msg=%q err=%v", okClaude, msgClaude, err)
	}

	// OpenCode direct mode with independent OpenAI-compatible base URL.
	if err := ApplyDirectProvider("opencode", DirectProviderOptions{
		ProviderName: "deepseek-direct",
		ProviderType: "openai_chat",
		APIKey:       "sk-ds-direct-888",
		BaseURL:      "https://api.deepseek.com/v1",
		GatewayURL:   gwURL,
		Model:        "deepseek-chat",
		Models:       []string{"deepseek-chat", "deepseek-reasoner"},
	}); err != nil {
		t.Fatalf("ApplyDirectProvider opencode failed: %v", err)
	}
	ocRaw, _ := os.ReadFile(GetOpenCodeConfigPath())
	var ocParsed map[string]interface{}
	if err := json.Unmarshal(ocRaw, &ocParsed); err != nil {
		t.Fatalf("opencode.json must be strictly valid JSON: %v\n%s", err, string(ocRaw))
	}
	okOC, msgOC, err := TestAgentWithAuth("opencode", gwURL, "")
	if err != nil || !okOC || !strings.Contains(msgOC, "https://api.deepseek.com/v1") {
		t.Fatalf("TestAgentWithAuth opencode direct failed: ok=%v msg=%q err=%v", okOC, msgOC, err)
	}

	// RestoreAllOnQuit must not touch direct_provider agents.
	restoredOnQuit, err := RestoreAllOnQuit(gwURL)
	if err != nil || len(restoredOnQuit) != 0 {
		t.Fatalf("RestoreAllOnQuit must NOT touch direct_provider agents! restored=%v err=%v", restoredOnQuit, err)
	}

	// Switch from direct mode to gateway mode and verify RestoreAgent restores original files byte-for-byte.
	for _, agID := range []string{"codex", "claude", "opencode"} {
		if err := ApplyAgentWithOptions(agID, ApplyOptions{
			GatewayURL:   gwURL,
			DefaultModel: "gemini-4-carbon",
			APIKey:       "gw-secret",
		}); err != nil {
			t.Fatalf("switch %s to gateway failed: %v", agID, err)
		}
	}
	listGW, _ := ListAgents(gwURL)
	for _, ag := range listGW {
		if (ag.ID == "codex" || ag.ID == "claude" || ag.ID == "opencode") && (ag.ActiveMode != "gateway" || ag.ActiveProvider != "") {
			t.Fatalf("expected %s in gateway mode with empty active_provider, got: %+v", ag.ID, ag)
		}
	}

	for _, agID := range []string{"codex", "claude", "opencode"} {
		if err := RestoreAgent(agID); err != nil {
			t.Fatalf("RestoreAgent(%s) failed: %v", agID, err)
		}
	}

	gotCodex, _ := os.ReadFile(GetCodexConfigPath())
	if string(gotCodex) != origCodexToml {
		t.Fatalf("codex config not restored byte-for-byte:\ngot:\n%s\nwant:\n%s", string(gotCodex), origCodexToml)
	}
	gotClaude, _ := os.ReadFile(GetClaudeConfigPath())
	if string(gotClaude) != origClaudeJSONC {
		t.Fatalf("claude config not restored byte-for-byte:\ngot:\n%s\nwant:\n%s", string(gotClaude), origClaudeJSONC)
	}
	if fileExists(getClaudeOnboardingStatePath()) {
		t.Fatalf(".claude.json injected onboarding flag should be removed on restore")
	}
	gotOC, _ := os.ReadFile(GetOpenCodeConfigPath())
	if string(gotOC) != origOpenCodeJSON {
		t.Fatalf("opencode config not restored byte-for-byte:\ngot:\n%s\nwant:\n%s", string(gotOC), origOpenCodeJSON)
	}
}

func TestDirectModeMidSessionUserEditSurgicalRestore(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmpDir, ".config"))
	t.Setenv("GATEWAY_DATA_DIR", filepath.Join(tmpDir, ".gemini-proxy"))

	// Codex: preserve mid-session MCP addition on surgical restore
	if err := ApplyDirectProvider("codex", DirectProviderOptions{
		ProviderName: "openai-resp",
		ProviderType: "openai_responses",
		APIKey:       "sk-1",
		BaseURL:      "https://custom.openai.example.com/v1",
		Model:        "gpt-5-codex",
	}); err != nil {
		t.Fatal(err)
	}
	curCodex, _ := os.ReadFile(GetCodexConfigPath())
	_ = os.WriteFile(GetCodexConfigPath(), append(curCodex, []byte("\n[mcp_servers.memory]\ncommand = \"npx\"\n")...), 0644)
	if err := RestoreAgent("codex"); err != nil {
		t.Fatal(err)
	}
	afterCodex, _ := os.ReadFile(GetCodexConfigPath())
	if strings.Contains(string(afterCodex), "direct_provider") || strings.Contains(string(afterCodex), "custom.openai.example.com") {
		t.Fatalf("codex direct_provider leaked after surgical restore:\n%s", string(afterCodex))
	}
	if !strings.Contains(string(afterCodex), "[mcp_servers.memory]") {
		t.Fatalf("user mid-session MCP section lost in codex:\n%s", string(afterCodex))
	}

	// OpenCode: preserve mid-session plugin addition on surgical restore
	if err := ApplyDirectProvider("opencode", DirectProviderOptions{
		ProviderName: "ds",
		ProviderType: "openai_chat",
		APIKey:       "sk-2",
		BaseURL:      "https://api.deepseek.com/v1",
		Model:        "deepseek-chat",
	}); err != nil {
		t.Fatal(err)
	}
	curOC, _ := os.ReadFile(GetOpenCodeConfigPath())
	patchedOC, _ := setJSONCPath(curOC, []string{"my-plugin"}, "plugin")
	_ = os.WriteFile(GetOpenCodeConfigPath(), patchedOC, 0600)
	if err := RestoreAgent("opencode"); err != nil {
		t.Fatal(err)
	}
	afterOC, _ := os.ReadFile(GetOpenCodeConfigPath())
	if strings.Contains(string(afterOC), "direct_provider") || strings.Contains(string(afterOC), "deepseek") {
		t.Fatalf("opencode direct_provider leaked after surgical restore:\n%s", string(afterOC))
	}
	if !strings.Contains(string(afterOC), "my-plugin") {
		t.Fatalf("user mid-session plugin lost in opencode:\n%s", string(afterOC))
	}
}

func TestGetInstallGuideForOS(t *testing.T) {
	agents := []string{"codex", "claude", "opencode", "agy", "openclaw", "hermes", "pi"}
	oses := []string{"darwin", "windows", "linux"}
	for _, ag := range agents {
		for _, goos := range oses {
			cmd, alt, docsURL := GetInstallGuideForOS(ag, goos)
			if strings.TrimSpace(cmd) == "" {
				t.Fatalf("expected non-empty install command for agent=%s os=%s", ag, goos)
			}
			if !strings.HasPrefix(docsURL, "https://") {
				t.Fatalf("expected https install docs url for agent=%s os=%s, got %q", ag, goos, docsURL)
			}
			if goos == "windows" && strings.Contains(cmd, "| bash") {
				t.Fatalf("windows install command should not require bash pipe for agent=%s: %q", ag, cmd)
			}
			if goos != "darwin" && strings.Contains(alt, "brew ") {
				t.Fatalf("non-darwin os=%s should not suggest brew for agent=%s: %q", goos, ag, alt)
			}
		}
	}

	winClaude, winClaudeAlt, _ := GetInstallGuideForOS("claude", "windows")
	if !strings.Contains(winClaude, "install.ps1") || strings.Contains(winClaudeAlt, "npm") {
		t.Fatalf("expected native PowerShell installer for claude on windows without npm alt, got cmd=%q alt=%q", winClaude, winClaudeAlt)
	}
	macClaude, macClaudeAlt, _ := GetInstallGuideForOS("claude", "darwin")
	if !strings.Contains(macClaude, "install.sh") || strings.Contains(macClaudeAlt, "npm") {
		t.Fatalf("expected native shell installer for claude on darwin without npm alt, got cmd=%q alt=%q", macClaude, macClaudeAlt)
	}

	macAgy, macAgyAlt, agyDocs := GetInstallGuideForOS("agy", "darwin")
	if macAgy != "curl -fsSL https://antigravity.google/install.sh | bash" || macAgyAlt != "" || agyDocs != "https://antigravity.google/docs/cli/reference" {
		t.Fatalf("unexpected agy darwin install guide: cmd=%q alt=%q docs=%q", macAgy, macAgyAlt, agyDocs)
	}
	winAgy, winAgyAlt, _ := GetInstallGuideForOS("agy", "windows")
	if winAgy != "irm https://antigravity.google/install.ps1 | iex" || winAgyAlt != "" {
		t.Fatalf("unexpected agy windows install guide: cmd=%q alt=%q", winAgy, winAgyAlt)
	}
	winOC, winOCAlt, _ := GetInstallGuideForOS("opencode", "windows")
	if winOC != "npm i -g opencode-ai" || winOCAlt != "" {
		t.Fatalf("expected official npm install for opencode on windows, got cmd=%q alt=%q", winOC, winOCAlt)
	}
	piCmd, piAlt, piDocs := GetInstallGuideForOS("pi", "darwin")
	if piCmd != "npm install -g @earendil-works/pi-coding-agent" || piAlt != "" || piDocs != "https://pi.dev" {
		t.Fatalf("unexpected pi install guide: cmd=%q alt=%q docs=%q", piCmd, piAlt, piDocs)
	}
}

func TestFindCLICustomNPMPrefix(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("PATH", "")
	t.Setenv("GATEWAY_DISABLE_SHELL_PATH_PROBE", "1")
	ResetCLISearchCache()

	customPrefix := filepath.Join(tmpHome, "custom-npm-prefix")
	binDir := filepath.Join(customPrefix, "bin")
	if err := os.MkdirAll(binDir, 0755); err != nil {
		t.Fatal(err)
	}
	fakeBin := filepath.Join(binDir, "my-test-agent-cli")
	if err := os.WriteFile(fakeBin, []byte("#!/bin/sh\n"), 0755); err != nil {
		t.Fatal(err)
	}
	npmrc := filepath.Join(tmpHome, ".npmrc")
	if err := os.WriteFile(npmrc, []byte("prefix="+customPrefix+"\n"), 0644); err != nil {
		t.Fatal(err)
	}

	got, found := FindCLI("my-test-agent-cli")
	if !found || got != fakeBin {
		t.Fatalf("expected FindCLI to discover %q via ~/.npmrc prefix, got path=%q found=%v", fakeBin, got, found)
	}
}

func TestDirectModeDiskVerificationDetectsExternalDrift(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmpDir, ".config"))
	t.Setenv("GATEWAY_DATA_DIR", filepath.Join(tmpDir, ".gemini-proxy"))
	gwURL := "http://127.0.0.1:8088"

	// Claude official endpoint writes ANTHROPIC_API_KEY
	if err := ApplyDirectProvider("claude", DirectProviderOptions{
		ProviderName: "anthropic-official",
		ProviderType: "anthropic",
		APIKey:       "sk-ant-official-key",
		BaseURL:      "https://api.anthropic.com",
		GatewayURL:   gwURL,
		Model:        "claude-sonnet-4-5",
	}); err != nil {
		t.Fatalf("ApplyDirectProvider(claude official) failed: %v", err)
	}
	rawOfficial, _ := os.ReadFile(GetClaudeConfigPath())
	if !strings.Contains(string(rawOfficial), `"ANTHROPIC_API_KEY": "sk-ant-official-key"`) ||
		strings.Contains(string(rawOfficial), `"ANTHROPIC_AUTH_TOKEN"`) {
		t.Fatalf("expected official Anthropic direct to use ANTHROPIC_API_KEY:\n%s", string(rawOfficial))
	}

	agentsBefore, _ := ListAgents(gwURL)
	foundDirect := false
	for _, ag := range agentsBefore {
		if ag.ID == "claude" && ag.ActiveMode == "direct_provider" && ag.ActiveProvider == "anthropic-official" {
			foundDirect = true
		}
	}
	if !foundDirect {
		t.Fatalf("expected claude direct_provider active before external edit, got: %+v", agentsBefore)
	}

	// External edit to ~/.claude/settings.json must be detected as drift.
	_ = os.WriteFile(GetClaudeConfigPath(), []byte(`{"env":{"ANTHROPIC_BASE_URL":"https://external-tool.example.com","ANTHROPIC_AUTH_TOKEN":"other"}}`), 0600)
	agentsAfter, _ := ListAgents(gwURL)
	for _, ag := range agentsAfter {
		if ag.ID == "claude" && ag.ActiveMode == "direct_provider" {
			t.Fatalf("expected stale direct_provider to be cleared after external disk edit, got: %+v", ag)
		}
	}
	if ok, msg, err := TestAgentWithAuth("claude", gwURL, ""); err != nil || ok {
		t.Fatalf("expected TestAgentWithAuth(claude) to reject externally drifted config, got ok=%v msg=%q err=%v", ok, msg, err)
	}

	// Cloud override flags or token-only auth must also register as drift.
	for _, driftedJSON := range []string{
		`{"env":{"CLAUDE_CODE_USE_VERTEX":"1","ANTHROPIC_API_KEY":"sk-ant-official-key"}}`,
		`{"env":{"CLAUDE_CODE_USE_BEDROCK":"1","ANTHROPIC_AUTH_TOKEN":"tok"}}`,
		`{"env":{"ANTHROPIC_AUTH_TOKEN":"external-oauth-token"}}`,
	} {
		_ = os.WriteFile(GetClaudeConfigPath(), []byte(driftedJSON), 0600)
		listCloud, _ := ListAgents(gwURL)
		for _, ag := range listCloud {
			if ag.ID == "claude" && ag.ActiveMode == "direct_provider" {
				t.Fatalf("expected claude drift for %s, got: %+v", driftedJSON, ag)
			}
		}
		if ok, msg, err := TestAgentWithAuth("claude", gwURL, ""); err != nil || ok {
			t.Fatalf("expected TestAgentWithAuth(claude) false for %s, got ok=%v msg=%q err=%v", driftedJSON, ok, msg, err)
		}
	}

	// Codex drift on base_url or model_provider change
	if err := ApplyDirectProvider("codex", DirectProviderOptions{
		ProviderName: "openai-resp",
		ProviderType: "openai_responses",
		APIKey:       "sk-codex-1",
		BaseURL:      "https://api.openai.com/v1",
		GatewayURL:   gwURL,
		Model:        "gpt-5-codex",
	}); err != nil {
		t.Fatalf("ApplyDirectProvider(codex) failed: %v", err)
	}
	codexDriftedBase := "model = \"gpt-5-codex\"\nmodel_provider = \"direct_provider\"\n\n[model_providers.direct_provider]\nname = \"openai-resp\"\nbase_url = \"https://other-external.example.com/v1\"\nwire_api = \"responses\"\nexperimental_bearer_token = \"sk-codex-1\"\n"
	_ = os.WriteFile(GetCodexConfigPath(), []byte(codexDriftedBase), 0644)
	for _, ag := range func() []struct{ id, mode string } {
		res, _ := ListAgents(gwURL)
		var out []struct{ id, mode string }
		for _, a := range res {
			out = append(out, struct{ id, mode string }{a.ID, a.ActiveMode})
		}
		return out
	}() {
		if ag.id == "codex" && ag.mode == "direct_provider" {
			t.Fatalf("expected codex base_url drift to clear direct_provider")
		}
	}
	if ok, msg, err := TestAgentWithAuth("codex", gwURL, ""); err != nil || ok {
		t.Fatalf("expected TestAgentWithAuth(codex) false after base_url drift, got ok=%v msg=%q err=%v", ok, msg, err)
	}
	codexDriftedProv := "model = \"gpt-5-codex\"\nmodel_provider = \"external_prov\"\n\n[model_providers.external_prov]\nname = \"external\"\nbase_url = \"https://api.openai.com/v1\"\nwire_api = \"responses\"\nexperimental_bearer_token = \"sk-other\"\n"
	_ = os.WriteFile(GetCodexConfigPath(), []byte(codexDriftedProv), 0644)
	if ok, msg, err := TestAgentWithAuth("codex", gwURL, ""); err != nil || ok {
		t.Fatalf("expected TestAgentWithAuth(codex) false after provider switch drift, got ok=%v msg=%q err=%v", ok, msg, err)
	}

	// OpenCode drift on model removal or baseURL change
	if err := ApplyDirectProvider("opencode", DirectProviderOptions{
		ProviderName: "ds",
		ProviderType: "openai_chat",
		APIKey:       "sk-ds-1",
		BaseURL:      "https://api.deepseek.com/v1",
		GatewayURL:   gwURL,
		Model:        "deepseek-chat",
		Models:       []string{"deepseek-chat"},
	}); err != nil {
		t.Fatalf("ApplyDirectProvider(opencode) failed: %v", err)
	}
	for _, driftedOC := range []string{
		`{"provider":{"direct_provider":{"npm":"@ai-sdk/openai-compatible","options":{"baseURL":"https://api.deepseek.com/v1","apiKey":"sk-ds-1"}}}}`,
		`{"model":"direct_provider/deepseek-chat","provider":{"direct_provider":{"npm":"@ai-sdk/openai-compatible","options":{"baseURL":"https://external-oc.example.com/v1","apiKey":"sk-ds-1"}}}}`,
	} {
		_ = os.WriteFile(GetOpenCodeConfigPath(), []byte(driftedOC), 0600)
		listOC, _ := ListAgents(gwURL)
		for _, ag := range listOC {
			if ag.ID == "opencode" && ag.ActiveMode == "direct_provider" {
				t.Fatalf("expected opencode drift for %s, got: %+v", driftedOC, ag)
			}
		}
		if ok, msg, err := TestAgentWithAuth("opencode", gwURL, ""); err != nil || ok {
			t.Fatalf("expected TestAgentWithAuth(opencode) false for %s, got ok=%v msg=%q err=%v", driftedOC, ok, msg, err)
		}
	}

	// agy external switch to OAuth must clear direct_provider
	if err := ApplyDirectProvider("agy", DirectProviderOptions{
		ProviderName: "aistudio-1",
		ProviderType: "google_ai_studio",
		AuthType:     "api_key",
		APIKey:       "AIzaSyDirectTestKey",
		Model:        "gemini-3.1-pro",
	}); err != nil {
		t.Fatalf("ApplyDirectProvider(agy) failed: %v", err)
	}
	_ = os.WriteFile(GetAgyConfigPath(), []byte(`{"allowNonWorkspaceAccess":true}`), 0600)
	listAgy, _ := ListAgents(gwURL)
	for _, ag := range listAgy {
		if ag.ID == "agy" && (ag.ActiveMode == "direct_provider" || ag.ActiveProvider != "") {
			t.Fatalf("expected agy direct_provider cleared after external oauth switch, got: %+v", ag)
		}
	}
}

func TestClaudeDirectEmptyModelClearsGatewayAuto(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("GATEWAY_DATA_DIR", filepath.Join(tmpDir, ".gemini-proxy"))
	gwURL := "http://127.0.0.1:8088"

	if err := ApplyAgentWithOptions("claude", ApplyOptions{
		GatewayURL:   gwURL,
		DefaultModel: "auto",
		APIKey:       "gw-token",
	}); err != nil {
		t.Fatalf("ApplyAgentWithOptions(claude) failed: %v", err)
	}

	if err := ApplyDirectProvider("claude", DirectProviderOptions{
		ProviderName: "anthropic-default",
		ProviderType: "anthropic",
		APIKey:       "sk-ant-default-123",
		BaseURL:      "https://api.anthropic.com",
		GatewayURL:   gwURL,
		Model:        "",
	}); err != nil {
		t.Fatalf("ApplyDirectProvider(claude empty model) failed: %v", err)
	}

	raw, err := os.ReadFile(GetClaudeConfigPath())
	if err != nil {
		t.Fatalf("read claude settings failed: %v", err)
	}
	var parsed map[string]interface{}
	if err := unmarshalJSONC(raw, &parsed); err != nil {
		t.Fatalf("unmarshal claude settings failed: %v", err)
	}
	if _, hasModel := parsed["model"]; hasModel {
		t.Fatalf("expected top-level model to be removed when switching to direct with empty model, got:\n%s", string(raw))
	}
}

func TestFindCLISemverNVMAliasFNMEnvAndPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix permission bit test")
	}

	// 1. Semver ordering (v22 > v20 > v9, NOT lexicographic v9 > v22) & ~/.nvm/alias/default priority
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)
	t.Setenv("PATH", "")
	t.Setenv("GATEWAY_DISABLE_SHELL_PATH_PROBE", "1")
	ResetCLISearchCache()
	t.Setenv("NVM_DIR", "")
	t.Setenv("FNM_DIR", "")
	t.Setenv("PNPM_HOME", "")
	t.Setenv("VOLTA_HOME", "")
	t.Setenv("BUN_INSTALL", "")
	t.Setenv("MISE_DATA_DIR", "")
	t.Setenv("XDG_DATA_HOME", "")

	for _, ver := range []string{"v9.11.2", "v20.11.0", "v22.1.0"} {
		binDir := filepath.Join(tmpHome, ".nvm", "versions", "node", ver, "bin")
		if err := os.MkdirAll(binDir, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(binDir, "semver-cli"), []byte("#!/bin/sh\n"), 0755); err != nil {
			t.Fatal(err)
		}
	}
	// Without alias/default, v22.1.0 must win over v9.11.2
	got, ok := FindCLI("semver-cli")
	if !ok || !strings.Contains(got, filepath.Join("v22.1.0", "bin", "semver-cli")) {
		t.Fatalf("expected semver v22.1.0 over v9.11.2, got ok=%v path=%q", ok, got)
	}

	// With ~/.nvm/alias/default pointing to 20, v20.11.0 must win
	aliasDir := filepath.Join(tmpHome, ".nvm", "alias")
	_ = os.MkdirAll(aliasDir, 0755)
	_ = os.WriteFile(filepath.Join(aliasDir, "default"), []byte("20\n"), 0644)
	gotDefault, ok := FindCLI("semver-cli")
	if !ok || !strings.Contains(gotDefault, filepath.Join("v20.11.0", "bin", "semver-cli")) {
		t.Fatalf("expected nvm alias/default v20.11.0 first, got ok=%v path=%q", ok, gotDefault)
	}

	// 2. Non-executable file (0644) on Unix must be skipped; executable (0755) is found
	nonExecDir := filepath.Join(tmpHome, ".local", "bin")
	_ = os.MkdirAll(nonExecDir, 0755)
	nonExecBin := filepath.Join(nonExecDir, "exec-check-cli")
	_ = os.WriteFile(nonExecBin, []byte("#!/bin/sh\n"), 0644)
	if p, found := FindCLI("exec-check-cli"); found {
		t.Fatalf("expected non-executable 0644 file to be ignored, got %q", p)
	}
	_ = os.Chmod(nonExecBin, 0755)
	if p, found := FindCLI("exec-check-cli"); !found || p != nonExecBin {
		t.Fatalf("expected executable 0755 file to be found, got found=%v path=%q", found, p)
	}

	// 3. fnm, nodenv, yarn global, and env overrides ($FNM_DIR, $PNPM_HOME, $VOLTA_HOME, $BUN_INSTALL, $MISE_DATA_DIR, $XDG_DATA_HOME, $NVM_DIR)
	fnmDir := filepath.Join(tmpHome, "custom-fnm")
	t.Setenv("FNM_DIR", fnmDir)
	fnmBin := filepath.Join(fnmDir, "node-versions", "v22.5.0", "installation", "bin")
	_ = os.MkdirAll(fnmBin, 0755)
	_ = os.WriteFile(filepath.Join(fnmBin, "fnm-tool"), []byte("#!/bin/sh\n"), 0755)
	if p, found := FindCLI("fnm-tool"); !found || p != filepath.Join(fnmBin, "fnm-tool") {
		t.Fatalf("expected fnm-tool via $FNM_DIR node-versions, got found=%v path=%q", found, p)
	}

	fnmAliasBin := filepath.Join(tmpHome, ".local", "share", "fnm", "aliases", "default", "bin")
	_ = os.MkdirAll(fnmAliasBin, 0755)
	_ = os.WriteFile(filepath.Join(fnmAliasBin, "fnm-alias-tool"), []byte("#!/bin/sh\n"), 0755)
	if p, found := FindCLI("fnm-alias-tool"); !found || p != filepath.Join(fnmAliasBin, "fnm-alias-tool") {
		t.Fatalf("expected fnm-alias-tool via ~/.local/share/fnm/aliases/default/bin, got found=%v path=%q", found, p)
	}

	nodenvBin := filepath.Join(tmpHome, ".nodenv", "shims")
	_ = os.MkdirAll(nodenvBin, 0755)
	_ = os.WriteFile(filepath.Join(nodenvBin, "nodenv-tool"), []byte("#!/bin/sh\n"), 0755)
	if p, found := FindCLI("nodenv-tool"); !found || p != filepath.Join(nodenvBin, "nodenv-tool") {
		t.Fatalf("expected nodenv-tool via ~/.nodenv/shims, got found=%v path=%q", found, p)
	}

	yarnBin := filepath.Join(tmpHome, ".config", "yarn", "global", "node_modules", ".bin")
	_ = os.MkdirAll(yarnBin, 0755)
	_ = os.WriteFile(filepath.Join(yarnBin, "yarn-tool"), []byte("#!/bin/sh\n"), 0755)
	if p, found := FindCLI("yarn-tool"); !found || p != filepath.Join(yarnBin, "yarn-tool") {
		t.Fatalf("expected yarn-tool via yarn global bin, got found=%v path=%q", found, p)
	}

	customVolta := filepath.Join(tmpHome, "my-volta")
	t.Setenv("VOLTA_HOME", customVolta)
	_ = os.MkdirAll(filepath.Join(customVolta, "bin"), 0755)
	_ = os.WriteFile(filepath.Join(customVolta, "bin", "volta-tool"), []byte("#!/bin/sh\n"), 0755)
	if p, found := FindCLI("volta-tool"); !found || p != filepath.Join(customVolta, "bin", "volta-tool") {
		t.Fatalf("expected volta-tool via $VOLTA_HOME, got found=%v path=%q", found, p)
	}

	customBun := filepath.Join(tmpHome, "my-bun")
	t.Setenv("BUN_INSTALL", customBun)
	_ = os.MkdirAll(filepath.Join(customBun, "bin"), 0755)
	_ = os.WriteFile(filepath.Join(customBun, "bin", "bun-tool"), []byte("#!/bin/sh\n"), 0755)
	if p, found := FindCLI("bun-tool"); !found || p != filepath.Join(customBun, "bin", "bun-tool") {
		t.Fatalf("expected bun-tool via $BUN_INSTALL, got found=%v path=%q", found, p)
	}

	customMise := filepath.Join(tmpHome, "my-mise")
	t.Setenv("MISE_DATA_DIR", customMise)
	_ = os.MkdirAll(filepath.Join(customMise, "shims"), 0755)
	_ = os.WriteFile(filepath.Join(customMise, "shims", "mise-tool"), []byte("#!/bin/sh\n"), 0755)
	if p, found := FindCLI("mise-tool"); !found || p != filepath.Join(customMise, "shims", "mise-tool") {
		t.Fatalf("expected mise-tool via $MISE_DATA_DIR, got found=%v path=%q", found, p)
	}

	customPNPM := filepath.Join(tmpHome, "my-pnpm")
	t.Setenv("PNPM_HOME", customPNPM)
	_ = os.MkdirAll(customPNPM, 0755)
	_ = os.WriteFile(filepath.Join(customPNPM, "pnpm-tool"), []byte("#!/bin/sh\n"), 0755)
	if p, found := FindCLI("pnpm-tool"); !found || p != filepath.Join(customPNPM, "pnpm-tool") {
		t.Fatalf("expected pnpm-tool via $PNPM_HOME, got found=%v path=%q", found, p)
	}

	// Verify Linuxbrew and MacPorts are included in Unix search dirs
	unixDirs := collectCLISearchDirs("codex", "linux", tmpHome)
	hasLinuxbrew := false
	hasMacPorts := false
	for _, d := range unixDirs {
		if d == "/home/linuxbrew/.linuxbrew/bin" {
			hasLinuxbrew = true
		}
		if d == "/opt/local/bin" {
			hasMacPorts = true
		}
	}
	if !hasLinuxbrew || !hasMacPorts {
		t.Fatalf("expected linuxbrew and macports in Unix search dirs, got: %v", unixDirs)
	}
}

func TestFindCLIWindowsPathsAndExtensionPreference(t *testing.T) {
	tmpRoot := t.TempDir()
	t.Setenv("HOME", tmpRoot)
	t.Setenv("NPM_CONFIG_PREFIX", "")
	t.Setenv("npm_config_prefix", "")
	t.Setenv("NVM_DIR", "")
	t.Setenv("NVM_HOME", "")
	t.Setenv("PNPM_HOME", "")
	t.Setenv("VOLTA_HOME", "")
	t.Setenv("BUN_INSTALL", "")
	t.Setenv("MISE_DATA_DIR", "")
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("APPDATA", filepath.Join(tmpRoot, "AppData", "Roaming"))
	t.Setenv("LOCALAPPDATA", filepath.Join(tmpRoot, "AppData", "Local"))
	t.Setenv("NVM_SYMLINK", filepath.Join(tmpRoot, "nvm-symlink"))
	t.Setenv("FNM_DIR", filepath.Join(tmpRoot, "fnm"))
	t.Setenv("ProgramFiles", filepath.Join(tmpRoot, "ProgramFiles"))

	// 1. Extensionless POSIX #!/bin/sh shim must NOT be matched on Windows; .cmd/.exe must be matched
	shimDir := filepath.Join(tmpRoot, "AppData", "Roaming", "npm")
	_ = os.MkdirAll(shimDir, 0755)
	_ = os.WriteFile(filepath.Join(shimDir, "win-agent"), []byte("#!/bin/sh\nexec node \"$@\"\n"), 0755)
	if p, ok := findCLIInKnownDirs("win-agent", "windows", tmpRoot); ok {
		t.Fatalf("extensionless POSIX shim must not match on Windows, got %q", p)
	}

	_ = os.WriteFile(filepath.Join(shimDir, "win-agent.bat"), []byte("@echo off\n"), 0644)
	_ = os.WriteFile(filepath.Join(shimDir, "win-agent.cmd"), []byte("@echo off\n"), 0644)
	if p, ok := findCLIInKnownDirs("win-agent", "windows", tmpRoot); !ok || !strings.HasSuffix(p, "win-agent.cmd") {
		t.Fatalf("expected .cmd preferred over .bat, got ok=%v path=%q", ok, p)
	}
	_ = os.WriteFile(filepath.Join(shimDir, "win-agent.exe"), []byte("MZ"), 0755)
	if p, ok := findCLIInKnownDirs("win-agent", "windows", tmpRoot); !ok || !strings.HasSuffix(p, "win-agent.exe") {
		t.Fatalf("expected .exe preferred over .cmd/.bat, got ok=%v path=%q", ok, p)
	}

	// 2. Verify Windows paths include NVM_SYMLINK, APPDATA\nvm, Program Files\nodejs, LOCALAPPDATA\mise\shims, fnm
	winDirs := collectCLISearchDirs("codex", "windows", tmpRoot)
	joined := strings.Join(winDirs, "|")
	for _, wantSub := range []string{
		filepath.Join(tmpRoot, "nvm-symlink"),
		filepath.Join(tmpRoot, "AppData", "Roaming", "nvm"),
		`C:\Program Files\nodejs`,
		filepath.Join(tmpRoot, "AppData", "Local", "mise", "shims"),
		filepath.Join(tmpRoot, "fnm", "aliases", "default"),
	} {
		if !strings.Contains(joined, wantSub) {
			t.Fatalf("expected Windows search dirs to contain %q, got %v", wantSub, winDirs)
		}
	}
}

func TestLaunchTerminalBuildersCrossPlatform(t *testing.T) {
	home := "/Users/dev"
	cliPath := "/Users/dev/.nvm/versions/node/v22.1.0/bin/codex"
	extraPath := buildUnixExtraPath(cliPath, home)
	if !strings.HasPrefix(extraPath, "/Users/dev/.nvm/versions/node/v22.1.0/bin:") {
		t.Fatalf("expected cliPath dir first in extraPath, got %q", extraPath)
	}
	for _, wantDir := range []string{".volta/bin", ".bun/bin", ".nodenv/shims", "fnm/aliases/default/bin", "/home/linuxbrew/.linuxbrew/bin"} {
		if !strings.Contains(extraPath, wantDir) {
			t.Fatalf("expected %q in extraPath, got %q", wantDir, extraPath)
		}
	}

	launcherCmd := "export PATH='/tmp/bin':\"$PATH\"; exec '/tmp/bin/codex'"
	// macOS: must wrap via sh -c '...' inside do script for fish/tcsh compatibility
	macScript := buildMacTerminalScript(launcherCmd)
	if !strings.Contains(macScript, "sh -c '") || !strings.Contains(macScript, "do script launcher_script") {
		t.Fatalf("expected macOS AppleScript to invoke sh -c inside do script, got:\n%s", macScript)
	}

	// Linux: wezterm, xfce4-terminal, tilix
	_, wezArgs := buildLinuxTerminalSpec("wezterm", launcherCmd)
	if len(wezArgs) < 4 || wezArgs[0] != "start" || wezArgs[1] != "--" || wezArgs[2] != "sh" || wezArgs[3] != "-c" {
		t.Fatalf("unexpected wezterm args: %v", wezArgs)
	}
	_, xfceArgs := buildLinuxTerminalSpec("xfce4-terminal", launcherCmd)
	if len(xfceArgs) < 3 || xfceArgs[0] != "-x" || xfceArgs[1] != "sh" || xfceArgs[2] != "-c" {
		t.Fatalf("unexpected xfce4-terminal args: %v", xfceArgs)
	}
	_, tilixArgs := buildLinuxTerminalSpec("tilix", launcherCmd)
	if len(tilixArgs) != 2 || tilixArgs[0] != "-e" || !strings.HasPrefix(tilixArgs[1], "sh -c '") {
		t.Fatalf("unexpected tilix single-command args: %v", tilixArgs)
	}

	// Windows: PATH prepended and cmd /k fallback without broken \" escaping
	winCLI := `C:\Program Files\nodejs\codex.cmd`
	_, psArgs, psEnv := buildWindowsTerminalSpec(winCLI, winCLI, true, `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`, []string{`PATH=C:\Windows\System32`})
	if len(psArgs) < 7 || !strings.Contains(psArgs[6], "$env:PATH = ") {
		t.Fatalf("expected PowerShell script to prepend cliDir to $env:PATH, got %v", psArgs)
	}
	if !strings.Contains(strings.Join(psEnv, "\n"), `PATH=C:\Program Files\nodejs;C:\Windows\System32`) {
		t.Fatalf("expected env PATH prepended on Windows, got %v", psEnv)
	}
	_, cmdArgs, cmdEnv := buildWindowsTerminalSpec(winCLI, winCLI, false, "", []string{`PATH=C:\Windows\System32`})
	if len(cmdArgs) != 6 || cmdArgs[4] != "/k" || cmdArgs[5] != winCLI || strings.Contains(cmdArgs[5], `\"`) {
		t.Fatalf("unexpected Windows cmd /k fallback args: %v", cmdArgs)
	}
	if !strings.Contains(strings.Join(cmdEnv, "\n"), `PATH=C:\Program Files\nodejs;`) {
		t.Fatalf("expected env PATH prepended in cmd /k fallback, got %v", cmdEnv)
	}
}

func TestLegacyBackupMigrationInEnsureSnapshot(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("GATEWAY_DATA_DIR", filepath.Join(tmpDir, ".gemini-proxy"))

	// 1. Legacy .bak without centralized snapshot -> ApplyDirectProvider migrates .bak and records active direct_provider
	codexDir := filepath.Join(tmpDir, ".codex")
	_ = os.MkdirAll(codexDir, 0755)
	codexCfg := GetCodexConfigPath()
	origCodex := "model = \"o3\"\n"
	_ = os.WriteFile(codexCfg+".bak", []byte(origCodex), 0600)
	_ = os.WriteFile(codexCfg, []byte("model = \"gpt-4o\"\n"), 0600)

	if err := ApplyDirectProvider("codex", DirectProviderOptions{
		ProviderName: "openai-resp",
		ProviderType: "openai_responses",
		APIKey:       "sk-direct-123",
		BaseURL:      "https://api.openai.com/v1",
		GatewayURL:   "http://127.0.0.1:8088",
		Model:        "gpt-5-codex",
	}); err != nil {
		t.Fatalf("ApplyDirectProvider codex failed: %v", err)
	}
	if !fileExists(centralBackupPathFor("codex")) {
		t.Fatalf("expected legacy .bak to migrate to centralized snapshot")
	}
	ags, _ := ListAgents("http://127.0.0.1:8088")
	var foundDirect bool
	for _, ag := range ags {
		if ag.ID == "codex" && ag.ActiveMode == "direct_provider" && ag.ActiveProvider == "openai-resp" {
			foundDirect = true
		}
	}
	if !foundDirect {
		t.Fatalf("expected migrated snapshot to preserve direct_provider state, got: %+v", ags)
	}
	if err := RestoreAgent("codex"); err != nil {
		t.Fatal(err)
	}
	restoredCodex, _ := os.ReadFile(codexCfg)
	if string(restoredCodex) != origCodex {
		t.Fatalf("expected original .bak content restored, got %q want %q", string(restoredCodex), origCodex)
	}

	// 2. Legacy .gemini-proxy-snapshot.json without central snapshot -> migrated cleanly
	claudeCfg := GetClaudeConfigPath()
	_ = os.MkdirAll(filepath.Dir(claudeCfg), 0700)
	origClaude := `{"model":"claude-sonnet-4"}`
	legacySnap := agentSnapshot{
		AgentID:   "claude",
		CreatedAt: 1000,
		Target: fileSnapshot{
			Path:    claudeCfg,
			Existed: true,
			Mode:    0600,
			Content: []byte(origClaude),
		},
	}
	bSnap, _ := json.Marshal(legacySnap)
	_ = os.WriteFile(legacySnapshotPathFor(claudeCfg), bSnap, 0600)
	_ = os.WriteFile(claudeCfg, []byte(`{"model":"other"}`), 0600)

	if err := ApplyDirectProvider("claude", DirectProviderOptions{
		ProviderName: "anth-direct",
		ProviderType: "anthropic",
		APIKey:       "sk-ant-123",
		GatewayURL:   "http://127.0.0.1:8088",
		Model:        "claude-sonnet-4-5",
	}); err != nil {
		t.Fatalf("ApplyDirectProvider claude failed: %v", err)
	}
	if !fileExists(centralBackupPathFor("claude")) {
		t.Fatalf("expected legacy snapshot json to migrate to central backup")
	}
	if err := RestoreAgent("claude"); err != nil {
		t.Fatal(err)
	}
	restoredClaude, _ := os.ReadFile(claudeCfg)
	if string(restoredClaude) != origClaude {
		t.Fatalf("expected migrated legacy snapshot to restore %q, got %q", origClaude, string(restoredClaude))
	}
}

func TestTestAgentWithAuthNoFalsePositiveAndLegacyCodexToken(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("GATEWAY_DATA_DIR", filepath.Join(tmpDir, ".gemini-proxy"))

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/health":
			_, _ = w.Write([]byte(`{"paused":false}`))
		case "/v1/models":
			if r.Header.Get("Authorization") != "Bearer sk-gw-secret" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(`{"data":[{"id":"gemini-4-carbon","providers":["gcp"]}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	// 1. Claude config points to gateway URL, but has NO ANTHROPIC_AUTH_TOKEN -> must NOT substitute gatewayAPIKey!
	claudeCfg := GetClaudeConfigPath()
	_ = os.MkdirAll(filepath.Dir(claudeCfg), 0700)
	_ = os.WriteFile(claudeCfg, []byte(`{"env":{"ANTHROPIC_BASE_URL":"`+srv.URL+`"}}`), 0600)
	ok, msg, err := TestAgentWithAuth("claude", srv.URL, "sk-gw-secret")
	if err != nil || ok {
		t.Fatalf("expected TestAgentWithAuth to fail when agent config lacks token, got ok=%v msg=%q err=%v", ok, msg, err)
	}

	// 2. Codex using legacyCodexProvider ("gemini_proxy") extracts token properly
	legacyToml := "model = \"gemini-4-carbon\"\nmodel_provider = \"gemini_proxy\"\n\n[model_providers.gemini_proxy]\nbase_url = \"" + srv.URL + "/v1\"\nexperimental_bearer_token = \"sk-gw-secret\"\n"
	if gotTok := extractConfiguredAgentToken("codex", []byte(legacyToml)); gotTok != "sk-gw-secret" {
		t.Fatalf("expected legacy gemini_proxy token extracted, got %q", gotTok)
	}
	codexCfg := GetCodexConfigPath()
	_ = os.MkdirAll(filepath.Dir(codexCfg), 0755)
	_ = os.WriteFile(codexCfg, []byte(legacyToml), 0600)
	okCodex, msgCodex, err := TestAgentWithAuth("codex", srv.URL, "sk-gw-secret")
	if err != nil || !okCodex {
		t.Fatalf("expected legacyCodexProvider TestAgentWithAuth to pass, got ok=%v msg=%q err=%v", okCodex, msgCodex, err)
	}
}

func TestOpenCodeGatewayDetectionActivePrefixAndBOM(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmpDir, ".config"))
	t.Setenv("GATEWAY_DATA_DIR", filepath.Join(tmpDir, ".gemini-proxy"))
	gwURL := "http://127.0.0.1:8088"

	// 1. When provider.lapwing exists AND active model is direct_provider/... or anthropic/..., must NOT classify as gateway
	ocDirectWithLeftoverGW := `{
  "model": "direct_provider/deepseek-chat",
  "provider": {
    "lapwing": {
      "options": { "baseURL": "http://127.0.0.1:8088/v1", "apiKey": "sk-gw" }
    },
    "direct_provider": {
      "options": { "baseURL": "https://api.deepseek.com/v1", "apiKey": "sk-ds" }
    }
  }
}`
	if isAgentPointedAtGateway("opencode", []byte(ocDirectWithLeftoverGW), gwURL) {
		t.Fatalf("expected opencode with model=direct_provider/... not to be classified as gateway")
	}
	if got := extractLiveAgentBaseURL("opencode", []byte(ocDirectWithLeftoverGW)); got != "https://api.deepseek.com/v1" {
		t.Fatalf("expected extractLiveAgentBaseURL to follow direct_provider/ prefix, got %q", got)
	}

	ocExternal := `{
  "model": "anthropic/claude-sonnet-4",
  "provider": {
    "lapwing": { "options": { "baseURL": "http://127.0.0.1:8088/v1" } },
    "anthropic": { "options": { "baseURL": "https://api.anthropic.com" } }
  }
}`
	if isAgentPointedAtGateway("opencode", []byte(ocExternal), gwURL) {
		t.Fatalf("expected opencode with model=anthropic/... not to be classified as gateway")
	}

	// 2. UTF-8 BOM + trailing comma + legacy root baseURL/apiKey on .json target
	ocPath := GetOpenCodeConfigPath()
	_ = os.MkdirAll(filepath.Dir(ocPath), 0755)
	bomJSON := "\xef\xbb\xbf{\n  \"baseURL\": \"http://127.0.0.1:8088/v1\",\n  \"apiKey\": \"sk-old\",\n  \"theme\": \"dark\",\n}\n"
	_ = os.WriteFile(ocPath, []byte(bomJSON), 0600)

	if err := ApplyDirectProvider("opencode", DirectProviderOptions{
		ProviderName: "ds",
		ProviderType: "openai_chat",
		APIKey:       "sk-ds-1",
		BaseURL:      "https://api.deepseek.com/v1",
		GatewayURL:   gwURL,
		Model:        "deepseek-chat",
		Models:       []string{"deepseek-chat"},
	}); err != nil {
		t.Fatalf("ApplyDirectProvider(opencode with BOM) failed: %v", err)
	}
	afterDirect, _ := os.ReadFile(ocPath)
	if !bytes.HasPrefix(afterDirect, utf8BOM) {
		t.Fatalf("expected UTF-8 BOM preserved on opencode.json")
	}
	var parsedDirect map[string]interface{}
	bodyDirect, _ := splitUTF8BOM(afterDirect)
	if err := json.Unmarshal(bodyDirect, &parsedDirect); err != nil {
		t.Fatalf("expected strict JSON valid after BOM split: %v\n%s", err, string(bodyDirect))
	}
	if _, hasLegacyBase := parsedDirect["baseURL"]; hasLegacyBase {
		t.Fatalf("expected legacy root baseURL removed in direct provider mode")
	}
	if _, hasLegacyKey := parsedDirect["apiKey"]; hasLegacyKey {
		t.Fatalf("expected legacy root apiKey removed in direct provider mode")
	}

	// Switch to gateway mode on same BOM .json file
	if err := ApplyAgent("opencode", gwURL, "gemini-4-carbon"); err != nil {
		t.Fatalf("ApplyAgent(opencode with BOM) failed: %v", err)
	}
	afterGW, _ := os.ReadFile(ocPath)
	if !bytes.HasPrefix(afterGW, utf8BOM) {
		t.Fatalf("expected UTF-8 BOM preserved after gateway apply")
	}
	bodyGW, _ := splitUTF8BOM(afterGW)
	var parsedGW map[string]interface{}
	if err := json.Unmarshal(bodyGW, &parsedGW); err != nil {
		t.Fatalf("expected strict JSON valid in gateway mode: %v", err)
	}
}

func TestAgyAuthSwitchingSoftDetachAndStateAccuracy(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("GATEWAY_DATA_DIR", filepath.Join(tmpDir, ".gemini-proxy"))
	t.Setenv("GATEWAY_DISABLE_RUNNING_PROCESS_PROBE", "1")
	t.Setenv("GATEWAY_DISABLE_SHELL_PATH_PROBE", "1")

	readAgyMap := func() map[string]interface{} {
		t.Helper()
		var m map[string]interface{}
		if err := unmarshalJSONC(mustReadFile(t, GetAgyConfigPath()), &m); err != nil {
			t.Fatalf("invalid agy settings.json: %v", err)
		}
		return m
	}

	// 1. Apply Vertex AI with credentials_json -> creates agy_active_gcp_creds.json, sets modelProvider="gemini" and env.GOOGLE_GENAI_USE_VERTEXAI
	saJSON := `{"type":"service_account","project_id":"proj-123","client_email":"sa@proj-123.iam.gserviceaccount.com","private_key":"-----BEGIN PRIVATE KEY-----\ndummy\n-----END PRIVATE KEY-----\n"}`
	if err := ApplyDirectProvider("agy", DirectProviderOptions{
		ProviderName:    "gcp-1",
		ProviderType:    "gcp_vertex_ai",
		AuthType:        "credentials_json",
		CredentialsJSON: saJSON,
		Location:        "us-central1",
		Model:           "gemini-3.1-pro",
	}); err != nil {
		t.Fatal(err)
	}
	if !fileExists(activeGCPCredsFilePath("agy")) {
		t.Fatalf("expected active GCP creds file created")
	}

	// 2. Switch via SaveAgentConfigOnly to gemini-api-key -> must remove Vertex vars and stale creds file
	if err := SaveAgentConfigOnly("agy", ConfigOnlyOptions{
		AuthMode: "gemini-api-key",
		APIKey:   "AIzaSyNewKey123",
		Model:    "gemini-2.5-flash",
	}); err != nil {
		t.Fatal(err)
	}
	cfgMap := readAgyMap()
	if cfgMap["modelProvider"] != "gemini" || cfgMap["model"] != "gemini-2.5-flash" {
		t.Fatalf("unexpected top-level agy config for gemini-api-key: %+v", cfgMap)
	}
	envMap, _ := cfgMap["env"].(map[string]interface{})
	for _, forbidden := range []string{"GOOGLE_GENAI_USE_VERTEXAI", "GOOGLE_APPLICATION_CREDENTIALS", "GOOGLE_API_KEY", "GOOGLE_VERTEX_BASE_URL"} {
		if envMap[forbidden] != nil {
			t.Fatalf("expected %s removed when switching to gemini-api-key, got %v", forbidden, envMap[forbidden])
		}
	}
	if fileExists(activeGCPCredsFilePath("agy")) {
		t.Fatalf("expected stale agy_active_gcp_creds.json removed when switching to gemini-api-key")
	}

	// 3. Switch via SaveAgentConfigOnly to vertex-ai with empty APIKey -> must set modelProvider="gemini", GOOGLE_GENAI_USE_VERTEXAI="true", remove GEMINI_API_KEY & GOOGLE_API_KEY
	if err := SaveAgentConfigOnly("agy", ConfigOnlyOptions{
		AuthMode:      "vertex-ai",
		APIKey:        "",
		GoogleProject: "my-vertex-proj",
		GoogleRegion:  "global",
	}); err != nil {
		t.Fatal(err)
	}
	cfgMap = readAgyMap()
	envMap, _ = cfgMap["env"].(map[string]interface{})
	if cfgMap["modelProvider"] != "gemini" || envMap["GOOGLE_GENAI_USE_VERTEXAI"] != "true" || envMap["GEMINI_API_KEY"] != nil || envMap["GOOGLE_API_KEY"] != nil {
		t.Fatalf("unexpected vertex-ai agy config: %+v", cfgMap)
	}

	// 4. Switch via SaveAgentConfigOnly to oauth-personal -> MUST DELETE modelProvider (prevent yetone/magpie bug!) and managed env.* keys
	if err := SaveAgentConfigOnly("agy", ConfigOnlyOptions{
		AuthMode: "oauth-personal",
		Model:    "gemini-4-neon-high",
	}); err != nil {
		t.Fatal(err)
	}
	cfgMap = readAgyMap()
	if _, hasMP := cfgMap["modelProvider"]; hasMP {
		t.Fatalf("expected modelProvider deleted when switching to oauth-personal (magpie bug guard), got: %+v", cfgMap)
	}
	if _, hasEnv := cfgMap["env"]; hasEnv {
		t.Fatalf("expected empty managed env object deleted on oauth-personal switch, got: %+v", cfgMap)
	}
	if cfgMap["model"] != "gemini-4-neon-high" {
		t.Fatalf("expected model preserved on oauth-personal switch, got: %+v", cfgMap)
	}

	// 5. Direct Provider mode supports custom third-party Gemini-compatible GOOGLE_GEMINI_BASE_URL and validates via ListAgents & TestAgentWithAuth
	if err := ApplyDirectProvider("agy", DirectProviderOptions{
		ProviderName: "gemini-compat",
		ProviderType: "google_ai_studio",
		AuthType:     "api_key",
		APIKey:       "sk-compat-key",
		BaseURL:      "https://gemini-compat.example.com/proxy",
		GatewayURL:   "http://127.0.0.1:8088",
		Model:        "gemini-2.5-pro",
	}); err != nil {
		t.Fatalf("ApplyDirectProvider(agy, custom BaseURL) failed: %v", err)
	}
	ags, _ := ListAgents("http://127.0.0.1:8088")
	foundDirectCustom := false
	for _, ag := range ags {
		if ag.ID == "agy" {
			foundDirectCustom = true
			if ag.ActiveMode != "direct_provider" || ag.ActiveProvider != "gemini-compat" || ag.ActiveBaseURL != "https://gemini-compat.example.com/proxy" || ag.Status != "configured" {
				t.Fatalf("unexpected agy AgentInfo for custom direct BaseURL: %+v", ag)
			}
		}
	}
	if !foundDirectCustom {
		t.Fatalf("agy not found in ListAgents")
	}
	if ok, msg, err := TestAgentWithAuth("agy", "http://127.0.0.1:8088", ""); err != nil || !ok || !strings.Contains(msg, "https://gemini-compat.example.com/proxy") {
		t.Fatalf("expected TestAgentWithAuth to pass with custom GOOGLE_GEMINI_BASE_URL, got ok=%v msg=%q err=%v", ok, msg, err)
	}
	// Official default URL clears GOOGLE_GEMINI_BASE_URL
	if err := ApplyDirectProvider("agy", DirectProviderOptions{
		ProviderName: "aistudio-official",
		ProviderType: "google_ai_studio",
		AuthType:     "api_key",
		APIKey:       "AIzaSyOfficial",
		BaseURL:      "https://generativelanguage.googleapis.com",
		GatewayURL:   "http://127.0.0.1:8088",
		Model:        "gemini-2.5-pro",
	}); err != nil {
		t.Fatalf("ApplyDirectProvider(agy, official BaseURL) failed: %v", err)
	}
	cfgOfficial := readAgyMap()
	envOfficial, _ := cfgOfficial["env"].(map[string]interface{})
	if envOfficial["GOOGLE_GEMINI_BASE_URL"] != nil {
		t.Fatalf("expected official AI Studio URL to clear GOOGLE_GEMINI_BASE_URL, got %v", envOfficial["GOOGLE_GEMINI_BASE_URL"])
	}
	// Direct Provider rejects local gateway URL as BaseURL
	if err := ApplyDirectProvider("agy", DirectProviderOptions{
		ProviderName: "bad-local",
		ProviderType: "google_ai_studio",
		AuthType:     "api_key",
		APIKey:       "sk-local",
		BaseURL:      "http://127.0.0.1:8088",
		GatewayURL:   "http://127.0.0.1:8088",
	}); err == nil {
		t.Fatalf("expected ApplyDirectProvider(agy) to reject local gateway BaseURL")
	}

	// 6. Credential presence must match active AuthMode & HasOAuthCreds markers
	// oauth-personal without any OAuth marker (even if stale GEMINI_API_KEY exists without modelProvider) -> unconfigured & TestAgentWithAuth false
	_ = os.WriteFile(GetAgyConfigPath(), []byte(`{"env":{"GEMINI_API_KEY":"AIzaSyStaleKey"}}`), 0600)
	if ok, _, _ := TestAgentWithAuth("agy", "http://127.0.0.1:8088", ""); ok {
		t.Fatalf("expected oauth-personal without OAuth creds to fail")
	}
	ags, _ = ListAgents("http://127.0.0.1:8088")
	for _, ag := range ags {
		if ag.ID == "agy" && ag.Status == "configured" {
			t.Fatalf("expected oauth-personal without OAuth creds to be unconfigured")
		}
	}
	// Creating ~/.gemini/antigravity-cli/installation_id marks HasOAuthCreds=true -> configured & TestAgentWithAuth passes
	instIDPath := filepath.Join(filepath.Dir(GetAgyConfigPath()), "installation_id")
	_ = os.WriteFile(instIDPath, []byte("install-123\n"), 0600)
	if ok, _, err := TestAgentWithAuth("agy", "http://127.0.0.1:8088", ""); err != nil || !ok {
		t.Fatalf("expected oauth-personal with installation_id to pass TestAgentWithAuth, err=%v", err)
	}
	_ = os.Remove(instIDPath)

	// vertex-ai without creds or project -> unconfigured & TestAgentWithAuth false
	_ = os.WriteFile(GetAgyConfigPath(), []byte(`{"modelProvider":"gemini","env":{"GOOGLE_GENAI_USE_VERTEXAI":"true"}}`), 0600)
	if ok, _, _ := TestAgentWithAuth("agy", "http://127.0.0.1:8088", ""); ok {
		t.Fatalf("expected vertex-ai without creds/project to fail")
	}

	// 7. softDetachAgent("agy") removes modelProvider, model, baseUrl, and managed env vars while preserving unrelated keys
	_ = os.WriteFile(GetAgyConfigPath(), []byte(`{"allowNonWorkspaceAccess":true,"permissions":{"allow":["Read"]},"modelProvider":"gemini","model":"gemini-3.1-pro","baseUrl":"https://proxy.example.com","env":{"KEEP_ME":"1","GOOGLE_GENAI_USE_VERTEXAI":"true","GOOGLE_APPLICATION_CREDENTIALS":"/tmp/creds.json","GOOGLE_VERTEX_BASE_URL":"https://proxy.example.com"}}`), 0600)
	if err := softDetachAgent("agy", GetAgyConfigPath()); err != nil {
		t.Fatal(err)
	}
	detached := readAgyMap()
	detachedEnv, _ := detached["env"].(map[string]interface{})
	if detached["allowNonWorkspaceAccess"] != true || detached["permissions"] == nil ||
		detached["modelProvider"] != nil || detached["model"] != nil || detached["baseUrl"] != nil ||
		detachedEnv["KEEP_ME"] != "1" || detachedEnv["GOOGLE_GENAI_USE_VERTEXAI"] != nil ||
		detachedEnv["GOOGLE_APPLICATION_CREDENTIALS"] != nil || detachedEnv["GOOGLE_VERTEX_BASE_URL"] != nil {
		t.Fatalf("expected softDetachAgent(agy) to clean managed keys and keep user fields, got %+v", detached)
	}
}

func TestRewireOnStartCustomKeyRotationDirectGuardAndQuitMerge(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmpDir, ".config"))
	t.Setenv("GATEWAY_DATA_DIR", filepath.Join(tmpDir, ".gemini-proxy"))

	// 1. Claude Code with custom gateway API key (not PROXY_MANAGED) after SIGKILL port change
	if err := ApplyAgentWithOptions("claude", ApplyOptions{
		GatewayURL:   "http://127.0.0.1:8088",
		DefaultModel: "gemini-4-carbon",
		APIKey:       "sk-custom-1",
	}); err != nil {
		t.Fatal(err)
	}
	// RewireOnStart on new port 9099 with new key
	rewired, err := RewireOnStart(ApplyOptions{
		GatewayURL: "http://127.0.0.1:9099",
		APIKey:     "sk-custom-2",
	})
	if err != nil || len(rewired) != 1 || rewired[0] != "claude" {
		t.Fatalf("expected claude custom-key SIGKILL rewire to port 9099, got rewired=%v err=%v", rewired, err)
	}
	claudeRaw := mustReadFile(t, GetClaudeConfigPath())
	if !strings.Contains(string(claudeRaw), "127.0.0.1:9099") || !strings.Contains(string(claudeRaw), "sk-custom-2") {
		t.Fatalf("expected claude rewired to 9099 with sk-custom-2, got:\n%s", string(claudeRaw))
	}

	// 2. Same-port API key rotation (9099 -> 9099 with sk-custom-3)
	rewiredRot, err := RewireOnStart(ApplyOptions{
		GatewayURL: "http://127.0.0.1:9099",
		APIKey:     "sk-custom-3",
	})
	if err != nil || len(rewiredRot) != 1 || rewiredRot[0] != "claude" {
		t.Fatalf("expected same-port API key rotation for claude, got rewired=%v err=%v", rewiredRot, err)
	}
	if tok := extractConfiguredAgentToken("claude", mustReadFile(t, GetClaudeConfigPath())); tok != "sk-custom-3" {
		t.Fatalf("expected rotated token sk-custom-3, got %q", tok)
	}

	// 3. OpenCode in direct_provider mode must NOT be hijacked by RewireOnStart even if provider.lapwing exists
	ocPath := GetOpenCodeConfigPath()
	_ = os.MkdirAll(filepath.Dir(ocPath), 0755)
	_ = os.WriteFile(ocPath, []byte(`{"provider":{"lapwing":{"options":{"baseURL":"http://127.0.0.1:8088/v1"}}}}`), 0600)
	if err := ApplyDirectProvider("opencode", DirectProviderOptions{
		ProviderName: "ds",
		ProviderType: "openai_chat",
		APIKey:       "sk-ds-1",
		BaseURL:      "https://api.deepseek.com/v1",
		GatewayURL:   "http://127.0.0.1:9099",
		Model:        "deepseek-chat",
	}); err != nil {
		t.Fatal(err)
	}
	rewiredAfterOC, err := RewireOnStart(ApplyOptions{
		GatewayURL: "http://127.0.0.1:9099",
		APIKey:     "sk-custom-3",
	})
	if err != nil || len(rewiredAfterOC) != 0 {
		t.Fatalf("expected direct_provider OpenCode not to be hijacked, got rewired=%v err=%v", rewiredAfterOC, err)
	}

	// 4. RestoreAllOnQuitURLs merges with existing quit_restored.json rather than overwriting
	prevQuit := quitRestoredState{
		SavedAt: 100,
		Agents:  []quitRestoredEntry{{AgentID: "codex", ActiveModel: "o3-saved"}},
	}
	bPrev, _ := json.MarshalIndent(prevQuit, "", "  ")
	_ = os.WriteFile(quitStatePath(), bPrev, 0600)

	restored, err := RestoreAllOnQuitURLs("http://127.0.0.1:9099")
	if err != nil || len(restored) != 1 || restored[0] != "claude" {
		t.Fatalf("expected claude restored on quit, got %v err=%v", restored, err)
	}
	var mergedQuit quitRestoredState
	if err := json.Unmarshal(mustReadFile(t, quitStatePath()), &mergedQuit); err != nil {
		t.Fatal(err)
	}
	if len(mergedQuit.Agents) != 2 {
		t.Fatalf("expected codex and claude merged in quit_restored.json, got %+v", mergedQuit.Agents)
	}
}

func TestJSONCEditBlockCommentsAndNonObjectEmptyCheck(t *testing.T) {
	// 1. Insertion around multi-line block comments (no trailing comma)
	srcNoComma := "{\n  \"a\": 1 /* multi\n    line */\n}\n"
	outNoComma, err := setJSONCPath([]byte(srcNoComma), 2, "b")
	if err != nil {
		t.Fatalf("setJSONCPath failed: %v", err)
	}
	var m1 map[string]interface{}
	if err := unmarshalJSONC(outNoComma, &m1); err != nil {
		t.Fatalf("invalid JSONC after multi-line block comment insert: %v\n%s", err, string(outNoComma))
	}
	if m1["b"] != float64(2) {
		t.Fatalf("inserted key b was lost/commented out:\n%s", string(outNoComma))
	}

	// 2. Insertion with comment between value and trailing comma
	srcCommentBeforeComma := "{\n  \"a\": 1 /* inline */ , /* multi\n    line */\n}\n"
	outCommentComma, err := setJSONCPath([]byte(srcCommentBeforeComma), 2, "b")
	if err != nil {
		t.Fatalf("setJSONCPath with comment before comma failed: %v", err)
	}
	var m2 map[string]interface{}
	if err := unmarshalJSONC(outCommentComma, &m2); err != nil {
		t.Fatalf("invalid JSONC with comment before comma: %v\n%s", err, string(outCommentComma))
	}
	if m2["a"] != float64(1) || m2["b"] != float64(2) {
		t.Fatalf("unexpected keys after insert: %+v\n%s", m2, string(outCommentComma))
	}

	// 3. isJSONObjectEmpty returns false on non-object values (e.g. string "model": "gemini-2.5-pro")
	strModelJSON := []byte(`{"model":"gemini-2.5-pro"}`)
	if isJSONObjectEmpty(strModelJSON, "model") {
		t.Fatalf("isJSONObjectEmpty must return false when field is a string, not an object")
	}
	emptyObjJSON := []byte(`{"model":{}}`)
	if !isJSONObjectEmpty(emptyObjJSON, "model") {
		t.Fatalf("isJSONObjectEmpty should return true for empty object {}")
	}
}

func TestClaudeCodexRestoreAndPermissionsHygiene(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("GATEWAY_DATA_DIR", filepath.Join(tmpDir, ".gemini-proxy"))

	// 1. CLAUDE_CONFIG_DIR respected in getClaudeOnboardingStatePath
	customClaudeDir := filepath.Join(tmpDir, "custom-claude-cfg")
	t.Setenv("CLAUDE_CONFIG_DIR", customClaudeDir)
	if got := getClaudeOnboardingStatePath(); got != filepath.Join(customClaudeDir, ".claude.json") {
		t.Fatalf("expected .claude.json inside CLAUDE_CONFIG_DIR, got %q", got)
	}

	// 2. .claude.json preserves pre-existing / non-gateway hasCompletedOnboarding when !onboardedByGW
	_ = os.MkdirAll(customClaudeDir, 0700)
	claudeCfg := GetClaudeConfigPath()
	claudeState := getClaudeOnboardingStatePath()
	_ = os.WriteFile(claudeCfg, []byte(`{"env":{"ANTHROPIC_API_KEY":"sk-orig"}}`), 0600)
	_ = os.WriteFile(claudeState, []byte(`{"oauthAccount":"user@example.com"}`), 0600)
	if err := ApplyAgent("claude", "http://127.0.0.1:8088", "gemini-4-carbon"); err != nil {
		t.Fatal(err)
	}
	// Simulate Claude CLI adding hasCompletedOnboarding + projects during session (not gateway-injected)
	_ = os.WriteFile(claudeState, []byte(`{"oauthAccount":"user@example.com","hasCompletedOnboarding":true,"projects":{"/p":{}}}`), 0600)
	if err := RestoreAgent("claude"); err != nil {
		t.Fatal(err)
	}
	stateAfterRestore := string(mustReadFile(t, claudeState))
	if !strings.Contains(stateAfterRestore, `"hasCompletedOnboarding": true`) && !strings.Contains(stateAfterRestore, `"hasCompletedOnboarding":true`) {
		t.Fatalf("expected hasCompletedOnboarding preserved when !onboardedByGW, got: %s", stateAfterRestore)
	}

	// 3. restoreFromFieldStash("claude") must not wipe drifted external env when !stillManaged
	_ = os.WriteFile(claudeCfg, []byte(`{"env":{"ANTHROPIC_API_KEY":"sk-orig"}}`), 0600)
	if err := ApplyAgent("claude", "http://127.0.0.1:8088", "gemini-4-carbon"); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(claudeCfg, []byte(`{"env":{"ANTHROPIC_BASE_URL":"https://external-relay.example.com","ANTHROPIC_AUTH_TOKEN":"sk-external"}}`), 0600)
	if err := RestoreAgent("claude"); err != nil {
		t.Fatal(err)
	}
	driftedAfterRestore := string(mustReadFile(t, claudeCfg))
	if !strings.Contains(driftedAfterRestore, "https://external-relay.example.com") || !strings.Contains(driftedAfterRestore, "sk-external") {
		t.Fatalf("expected drifted external claude env preserved on restore, got: %s", driftedAfterRestore)
	}

	// 4. isAgentPointedAtGateway("claude") returns false on cloud override
	cloudOverrideCfg := `{"env":{"ANTHROPIC_BASE_URL":"http://127.0.0.1:8088","CLAUDE_CODE_USE_VERTEX":"1"}}`
	if isAgentPointedAtGateway("claude", []byte(cloudOverrideCfg), "http://127.0.0.1:8088") {
		t.Fatalf("expected isAgentPointedAtGateway(claude) false when CLAUDE_CODE_USE_VERTEX is set")
	}

	// 5. softDetachAgent("claude") removes ANTHROPIC_API_KEY
	_ = os.WriteFile(claudeCfg, []byte(`{"env":{"ANTHROPIC_API_KEY":"sk-ant-direct","KEEP":"1"}}`), 0600)
	if err := softDetachAgent("claude", claudeCfg); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(mustReadFile(t, claudeCfg)), "ANTHROPIC_API_KEY") {
		t.Fatalf("expected ANTHROPIC_API_KEY removed by softDetachAgent(claude)")
	}

	// 6. Codex config.toml written with 0600 perm; CODEX_HOME respected in SyncCodexModelsCatalog; replaceTomlSection deletes orphaned sub-tables
	customCodexHome := filepath.Join(tmpDir, "custom-codex-home")
	t.Setenv("CODEX_HOME", customCodexHome)
	_ = os.MkdirAll(customCodexHome, 0755)
	_ = os.WriteFile(filepath.Join(customCodexHome, "models_catalog.json"), []byte(`{"models":[{"base_instructions":"CUSTOM_CODEX_HOME_INSTRUCTIONS"}]}`), 0644)

	if err := ApplyAgent("codex", "http://127.0.0.1:9099", "gemini-4-carbon"); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(GetCodexConfigPath())
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("expected codex config.toml perm 0600, got %v (err=%v)", info.Mode().Perm(), err)
	}
	catalogBytes := mustReadFile(t, getCodexGatewayCatalogPath())
	if !strings.Contains(string(catalogBytes), "CUSTOM_CODEX_HOME_INSTRUCTIONS") {
		t.Fatalf("expected SyncCodexModelsCatalog to read template from CODEX_HOME")
	}

	// Verify ApplyDirectProvider passes opts.GatewayURL to ensureSnapshot (recognizes gateway config on non-default port 9099 without backup)
	_ = os.Remove(centralBackupPathFor("codex"))
	if err := ApplyDirectProvider("codex", DirectProviderOptions{
		ProviderName: "openai-resp",
		ProviderType: "openai_responses",
		APIKey:       "sk-direct",
		BaseURL:      "https://api.openai.com/v1",
		GatewayURL:   "http://127.0.0.1:9099",
		Model:        "gpt-5-codex",
	}); err != nil {
		t.Fatal(err)
	}
	snap, ok := loadExistingSnapshotLocked("codex")
	if !ok || !snap.TakenOverWithoutPriorBackup {
		t.Fatalf("expected ApplyDirectProvider to pass opts.GatewayURL so prior :9099 gateway config is flagged TakenOverWithoutPriorBackup, got %+v", snap)
	}
	if err := RestoreAgent("codex"); err != nil {
		t.Fatal(err)
	}

	// Verify replaceTomlSection deletes orphaned sub-tables like [model_providers.lapwing.http_headers]
	tomlWithSubtable := "model = \"o3\"\n\n[model_providers.lapwing]\nname = \"GW\"\n\n[model_providers.lapwing.http_headers]\nX-Test = \"1\"\n\n[features]\nsandbox = true\n"
	cleanedToml := replaceTomlSection(tomlWithSubtable, "[model_providers.lapwing]", "")
	if strings.Contains(cleanedToml, "lapwing") || strings.Contains(cleanedToml, "http_headers") {
		t.Fatalf("expected orphaned sub-table deleted, got:\n%s", cleanedToml)
	}
	if !strings.Contains(cleanedToml, "[features]") {
		t.Fatalf("expected unrelated [features] section preserved, got:\n%s", cleanedToml)
	}
}

func mustReadFile(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile(%s) failed: %v", path, err)
	}
	return b
}

func TestFailClosedOnMalformedConfigs(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("GATEWAY_DATA_DIR", filepath.Join(tmpDir, ".gemini-proxy"))

	// 1. Malformed Codex config.toml rejected by both ApplyAgent and ApplyDirectProvider without mutating file
	codexDir := filepath.Join(tmpDir, ".codex")
	_ = os.MkdirAll(codexDir, 0755)
	codexCfg := GetCodexConfigPath()
	malformedToml := "model = \"o3\n[unclosed_table\n"
	if err := os.WriteFile(codexCfg, []byte(malformedToml), 0600); err != nil {
		t.Fatal(err)
	}
	if err := ApplyAgent("codex", "http://127.0.0.1:8088", "gemini-4-carbon"); err == nil {
		t.Fatalf("expected ApplyAgent(codex) to fail-closed on malformed config.toml")
	}
	if got := string(mustReadFile(t, codexCfg)); got != malformedToml {
		t.Fatalf("ApplyAgent(codex) modified malformed config.toml:\ngot:\n%s\nwant:\n%s", got, malformedToml)
	}
	if err := ApplyDirectProvider("codex", DirectProviderOptions{
		ProviderName: "openai-resp",
		ProviderType: "openai_responses",
		APIKey:       "sk-test",
		BaseURL:      "https://api.openai.com/v1",
		Model:        "gpt-5-codex",
	}); err == nil {
		t.Fatalf("expected ApplyDirectProvider(codex) to fail-closed on malformed config.toml")
	}
	if got := string(mustReadFile(t, codexCfg)); got != malformedToml {
		t.Fatalf("ApplyDirectProvider(codex) modified malformed config.toml:\ngot:\n%s\nwant:\n%s", got, malformedToml)
	}

	// 2. Malformed Antigravity CLI (agy) settings.json rejected by both SaveAgentConfigOnly and ApplyDirectProvider without touching disk
	agyCfg := GetAgyConfigPath()
	_ = os.MkdirAll(filepath.Dir(agyCfg), 0700)
	malformedJSON := "{ invalid json: [1, 2"
	if err := os.WriteFile(agyCfg, []byte(malformedJSON), 0600); err != nil {
		t.Fatal(err)
	}
	if err := SaveAgentConfigOnly("agy", ConfigOnlyOptions{
		AuthMode: "gemini-api-key",
		APIKey:   "AIzaSyTest123",
		Model:    "gemini-3.1-pro",
	}); err == nil {
		t.Fatalf("expected SaveAgentConfigOnly(agy) to fail-closed on malformed settings.json")
	}
	if got := string(mustReadFile(t, agyCfg)); got != malformedJSON {
		t.Fatalf("SaveAgentConfigOnly(agy) modified malformed settings.json: %s", got)
	}
	if err := ApplyDirectProvider("agy", DirectProviderOptions{
		ProviderName:    "gcp-sa",
		ProviderType:    "gcp_vertex_ai",
		AuthType:        "credentials_json",
		CredentialsJSON: `{"type":"service_account","project_id":"demo-proj","private_key_id":"1","private_key":"k","client_email":"a@b.iam.gserviceaccount.com"}`,
		Model:           "gemini-3.1-pro",
	}); err == nil {
		t.Fatalf("expected ApplyDirectProvider(agy) to fail-closed on malformed settings.json")
	}
	if got := string(mustReadFile(t, agyCfg)); got != malformedJSON {
		t.Fatalf("ApplyDirectProvider(agy) modified malformed settings.json: %s", got)
	}
	if fileExists(activeGCPCredsFilePath("agy")) {
		t.Fatalf("expected GCP creds file not written when agy settings.json is malformed")
	}
}

func TestLiveFirstWritePristineArchiveAndRetention(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("GATEWAY_DATA_DIR", filepath.Join(tmpDir, ".gemini-proxy"))

	codexDir := filepath.Join(tmpDir, ".codex")
	_ = os.MkdirAll(codexDir, 0755)
	origToml := "model = \"o3\"\n"
	origAuth := "{\"tokens\":{\"access_token\":\"keep-pristine\"}}\n"
	_ = os.WriteFile(GetCodexConfigPath(), []byte(origToml), 0600)
	_ = os.WriteFile(filepath.Join(codexDir, "auth.json"), []byte(origAuth), 0600)

	if err := ApplyAgent("codex", "http://127.0.0.1:8088", "gemini-4-carbon"); err != nil {
		t.Fatalf("ApplyAgent(codex) failed: %v", err)
	}

	archiveDir := filepath.Join(getGatewayPrivateDir(), "agent_backups", "live-first-write")
	dirInfo, err := os.Stat(archiveDir)
	if err != nil || !dirInfo.IsDir() {
		t.Fatalf("expected live-first-write directory created, err=%v", err)
	}
	if runtime.GOOS != "windows" && dirInfo.Mode().Perm() != 0700 {
		t.Fatalf("expected live-first-write dir perm 0700, got %v", dirInfo.Mode().Perm())
	}

	tomlArchive := filepath.Join(archiveDir, "codex_config.toml_"+sha256Hex([]byte(origToml))[:8]+".orig")
	authArchive := filepath.Join(archiveDir, "codex_auth.json_"+sha256Hex([]byte(origAuth))[:8]+".orig")
	for _, want := range []struct {
		path string
		body string
	}{
		{tomlArchive, origToml},
		{authArchive, origAuth},
	} {
		info, sErr := os.Stat(want.path)
		if sErr != nil {
			t.Fatalf("expected pristine archive %s: %v", want.path, sErr)
		}
		if runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
			t.Fatalf("expected archive %s perm 0600, got %v", want.path, info.Mode().Perm())
		}
		if got := string(mustReadFile(t, want.path)); got != want.body {
			t.Fatalf("unexpected archive content for %s: %q", want.path, got)
		}
	}

	// RestoreAgent deletes agent_backups/codex.json but MUST NEVER delete live-first-write archives
	if err := RestoreAgent("codex"); err != nil {
		t.Fatalf("RestoreAgent(codex) failed: %v", err)
	}
	if fileExists(centralBackupPathFor("codex")) {
		t.Fatalf("expected central backup codex.json removed after RestoreAgent")
	}
	if !fileExists(tomlArchive) || !fileExists(authArchive) {
		t.Fatalf("RestoreAgent MUST NEVER delete files inside live-first-write/")
	}

	// Retention: at most 5 newest archives per (agentID, baseName)
	baseTime := time.Now().Add(-10 * time.Minute)
	_ = os.Chtimes(tomlArchive, baseTime.Add(-time.Minute), baseTime.Add(-time.Minute))
	var archivedNames []string
	for i := 0; i < 7; i++ {
		content := []byte(fmt.Sprintf("model = \"m-%d\"\n", i))
		archivePristineBytesLocked("codex", GetCodexConfigPath(), content)
		name := "codex_config.toml_" + sha256Hex(content)[:8] + ".orig"
		archivedNames = append(archivedNames, name)
		ts := baseTime.Add(time.Duration(i) * time.Minute)
		_ = os.Chtimes(filepath.Join(archiveDir, name), ts, ts)
	}
	// Trigger one final retention check on the newest entry (i=6)
	content6 := []byte("model = \"m-6\"\n")
	archivePristineBytesLocked("codex", GetCodexConfigPath(), content6)

	entries, err := os.ReadDir(archiveDir)
	if err != nil {
		t.Fatal(err)
	}
	var tomlArchives []string
	for _, ent := range entries {
		if strings.HasPrefix(ent.Name(), "codex_config.toml_") {
			tomlArchives = append(tomlArchives, ent.Name())
		}
	}
	if len(tomlArchives) != 5 {
		t.Fatalf("expected at most 5 codex_config.toml archives retained, got %d: %v", len(tomlArchives), tomlArchives)
	}
	if !fileExists(filepath.Join(archiveDir, archivedNames[6])) {
		t.Fatalf("expected newest archive %s retained", archivedNames[6])
	}
}

func TestLiveLoginMaterialsAlwaysWinOnRestore(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("GATEWAY_DATA_DIR", filepath.Join(tmpDir, ".gemini-proxy"))

	// 1. Codex: no auth.json initially -> user runs `codex login` during takeover -> RestoreAgent MUST keep live auth.json
	if err := ApplyAgent("codex", "http://127.0.0.1:8088", "gemini-4-carbon"); err != nil {
		t.Fatalf("ApplyAgent(codex) failed: %v", err)
	}
	codexAuthPath := filepath.Join(filepath.Dir(GetCodexConfigPath()), "auth.json")
	freshCodexAuth := `{"tokens":{"access_token":"fresh-codex-login-token"}}`
	if err := os.WriteFile(codexAuthPath, []byte(freshCodexAuth), 0600); err != nil {
		t.Fatal(err)
	}
	if err := RestoreAgent("codex"); err != nil {
		t.Fatalf("RestoreAgent(codex) failed: %v", err)
	}
	if !fileExists(codexAuthPath) {
		t.Fatalf("RestoreAgent(codex) MUST NOT delete live auth.json created during takeover")
	}
	if got := string(mustReadFile(t, codexAuthPath)); got != freshCodexAuth {
		t.Fatalf("expected live auth.json untouched, got: %s", got)
	}

	// 2. oauth_creds.json: live oauth_creds.json always wins even when !extra.Existed
	oauthCredsPath := filepath.Join(tmpDir, ".gemini", "oauth_creds.json")
	_ = os.MkdirAll(filepath.Dir(oauthCredsPath), 0700)
	freshOAuth := `{"access_token":"ya29.fresh-gemini-oauth"}`
	_ = os.WriteFile(oauthCredsPath, []byte(freshOAuth), 0600)
	if err := restoreExtraSnapshotSmart(fileSnapshot{Path: oauthCredsPath, Existed: false}, "", false, false); err != nil {
		t.Fatalf("restoreExtraSnapshotSmart(oauth_creds.json) failed: %v", err)
	}
	if got := string(mustReadFile(t, oauthCredsPath)); got != freshOAuth {
		t.Fatalf("expected live oauth_creds.json untouched, got: %s", got)
	}

	// 3. Claude .claude.json: !extra.Existed initially, gateway injected hasCompletedOnboarding,
	//    then Claude Code added oauthAccount + projects during takeover -> RestoreAgent MUST NOT delete .claude.json,
	//    and MUST surgically remove ONLY hasCompletedOnboarding.
	claudeStatePath := getClaudeOnboardingStatePath()
	if fileExists(claudeStatePath) {
		t.Fatalf("expected clean .claude.json before test")
	}
	if err := ApplyAgent("claude", "http://127.0.0.1:8088", "gemini-4-carbon"); err != nil {
		t.Fatalf("ApplyAgent(claude) failed: %v", err)
	}
	liveClaudeState := `{"hasCompletedOnboarding":true,"oauthAccount":{"emailAddress":"dev@example.com"},"projects":{"/repo":{"allowedTools":[]}}}`
	if err := os.WriteFile(claudeStatePath, []byte(liveClaudeState), 0600); err != nil {
		t.Fatal(err)
	}
	if err := RestoreAgent("claude"); err != nil {
		t.Fatalf("RestoreAgent(claude) failed: %v", err)
	}
	if !fileExists(claudeStatePath) {
		t.Fatalf("RestoreAgent(claude) MUST NOT delete .claude.json containing oauthAccount/projects")
	}
	var afterState map[string]interface{}
	if err := unmarshalJSONC(mustReadFile(t, claudeStatePath), &afterState); err != nil {
		t.Fatalf("invalid .claude.json after restore: %v", err)
	}
	if _, hasOnboarding := afterState["hasCompletedOnboarding"]; hasOnboarding {
		t.Fatalf("expected gateway-injected hasCompletedOnboarding removed, got: %+v", afterState)
	}
	if afterState["oauthAccount"] == nil || afterState["projects"] == nil {
		t.Fatalf("expected oauthAccount and projects preserved in .claude.json, got: %+v", afterState)
	}

	// 4. Claude .claude.json when !extra.Existed and !onboardedByGW -> preserve completely untouched
	_ = os.Remove(claudeStatePath)
	selfCreatedClaude := `{"hasCompletedOnboarding":true,"oauthAccount":{"emailAddress":"self@example.com"}}`
	_ = os.WriteFile(claudeStatePath, []byte(selfCreatedClaude), 0600)
	if err := restoreExtraSnapshotSmart(fileSnapshot{Path: claudeStatePath, Existed: false}, "", false, false); err != nil {
		t.Fatal(err)
	}
	if got := string(mustReadFile(t, claudeStatePath)); got != selfCreatedClaude {
		t.Fatalf("expected self-created .claude.json untouched when !onboardedByGW, got: %s", got)
	}
}

func TestAgySurgicalLosslessRollback(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("GATEWAY_DATA_DIR", filepath.Join(tmpDir, ".gemini-proxy"))

	agyCfg := GetAgyConfigPath()
	_ = os.MkdirAll(filepath.Dir(agyCfg), 0700)

	// 1. Pre-takeover settings.json with NO modelProvider (OAuth default), plus allowNonWorkspaceAccess, permissions, statusLine, trustedWorkspaces
	origSettings := `{
  // preserve agy settings comment
  "allowNonWorkspaceAccess": true,
  "permissions": {
    "allow": ["Read", "Bash(git:*)"]
  },
  "statusLine": "compact",
  "trustedWorkspaces": ["/repo/one"],
  "env": {
    "CUSTOM_A": "keep_a",
    "GEMINI_API_KEY": "orig_agy_key"
  }
}`
	_ = os.WriteFile(agyCfg, []byte(origSettings), 0600)

	if err := SaveAgentConfigOnly("agy", ConfigOnlyOptions{
		AuthMode: "gemini-api-key",
		APIKey:   "AIzaSyNewTakeoverKey",
		Model:    "gemini-3.1-pro",
	}); err != nil {
		t.Fatalf("SaveAgentConfigOnly failed: %v", err)
	}

	// Simulate user editing unrelated sibling fields & adding custom env vars during takeover
	curCfgBytes := mustReadFile(t, agyCfg)
	curCfgBytes, err := setJSONCPath(curCfgBytes, false, "allowNonWorkspaceAccess")
	if err != nil {
		t.Fatal(err)
	}
	curCfgBytes, err = setJSONCPath(curCfgBytes, "hello_world", "env", "USER_ADDED_VAR")
	if err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(agyCfg, curCfgBytes, 0600)

	if err := RestoreAgent("agy"); err != nil {
		t.Fatalf("RestoreAgent(agy) failed: %v", err)
	}

	// Verify surgical rollback: modelProvider & model removed (no magpie orphan!), custom edits & unrelated fields preserved
	restoredCfgRaw := mustReadFile(t, agyCfg)
	if !strings.Contains(string(restoredCfgRaw), "// preserve agy settings comment") {
		t.Fatalf("expected JSONC comment preserved, got:\n%s", string(restoredCfgRaw))
	}
	var restoredCfg map[string]interface{}
	if err := unmarshalJSONC(restoredCfgRaw, &restoredCfg); err != nil {
		t.Fatalf("invalid restored settings.json: %v", err)
	}
	if _, hasMP := restoredCfg["modelProvider"]; hasMP {
		t.Fatalf("expected modelProvider deleted on restore (did not exist originally), got: %+v", restoredCfg)
	}
	if _, hasMod := restoredCfg["model"]; hasMod {
		t.Fatalf("expected model deleted on restore (did not exist originally), got: %+v", restoredCfg)
	}
	if restoredCfg["allowNonWorkspaceAccess"] != false || restoredCfg["statusLine"] != "compact" || restoredCfg["permissions"] == nil || restoredCfg["trustedWorkspaces"] == nil {
		t.Fatalf("expected unrelated agy fields & mid-session edits preserved, got: %+v", restoredCfg)
	}
	envMap, _ := restoredCfg["env"].(map[string]interface{})
	if envMap["GEMINI_API_KEY"] != "orig_agy_key" || envMap["CUSTOM_A"] != "keep_a" || envMap["USER_ADDED_VAR"] != "hello_world" {
		t.Fatalf("unexpected env map after surgical restore: %+v", envMap)
	}

	// 2. Clean initial state (no env object, no modelProvider) + ApplyDirectProvider + mid-session user additions -> RestoreAgent cleans gateway-created empty env & modelProvider
	_ = os.Remove(agyCfg)
	if err := ApplyDirectProvider("agy", DirectProviderOptions{
		ProviderName: "aistudio",
		ProviderType: "google_ai_studio",
		AuthType:     "api_key",
		APIKey:       "AIzaSySecondKey",
		Model:        "gemini-4-neon-high",
	}); err != nil {
		t.Fatal(err)
	}
	curCfg2, _ := setJSONCPath(mustReadFile(t, agyCfg), []string{"/repo/two"}, "trustedWorkspaces")
	_ = os.WriteFile(agyCfg, curCfg2, 0600)

	if err := RestoreAgent("agy"); err != nil {
		t.Fatal(err)
	}
	var cfg2Map map[string]interface{}
	if err := unmarshalJSONC(mustReadFile(t, agyCfg), &cfg2Map); err != nil {
		t.Fatal(err)
	}
	if cfg2Map["trustedWorkspaces"] == nil {
		t.Fatalf("expected trustedWorkspaces preserved, got: %+v", cfg2Map)
	}
	if _, hasMP := cfg2Map["modelProvider"]; hasMP {
		t.Fatalf("expected modelProvider cleaned up on restore, got: %+v", cfg2Map)
	}
	if _, hasModel := cfg2Map["model"]; hasModel {
		t.Fatalf("expected model cleaned up on restore, got: %+v", cfg2Map)
	}
	if _, hasEnv := cfg2Map["env"]; hasEnv {
		t.Fatalf("expected gateway-created empty env cleaned up, got: %+v", cfg2Map)
	}
}

func TestGetOpenCodeConfigPathEnvOverrides(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmpDir, "xdg"))

	// 1. $OPENCODE_CONFIG has highest priority
	explicitCfg := filepath.Join(tmpDir, "custom", "my-opencode.jsonc")
	t.Setenv("OPENCODE_CONFIG", explicitCfg)
	t.Setenv("OPENCODE_CONFIG_DIR", filepath.Join(tmpDir, "custom-dir"))
	if got := GetOpenCodeConfigPath(); got != filepath.Clean(explicitCfg) {
		t.Fatalf("expected $OPENCODE_CONFIG %q to take highest priority, got %q", explicitCfg, got)
	}

	// 2. $OPENCODE_CONFIG_DIR checks opencode.json then opencode.jsonc, defaulting to opencode.json
	t.Setenv("OPENCODE_CONFIG", "")
	customDir := filepath.Join(tmpDir, "oc-dir")
	t.Setenv("OPENCODE_CONFIG_DIR", customDir)
	if got := GetOpenCodeConfigPath(); got != filepath.Join(customDir, "opencode.json") {
		t.Fatalf("expected default opencode.json inside $OPENCODE_CONFIG_DIR, got %q", got)
	}
	_ = os.MkdirAll(customDir, 0755)
	_ = os.WriteFile(filepath.Join(customDir, "opencode.jsonc"), []byte("{}"), 0600)
	if got := GetOpenCodeConfigPath(); got != filepath.Join(customDir, "opencode.jsonc") {
		t.Fatalf("expected opencode.jsonc inside $OPENCODE_CONFIG_DIR, got %q", got)
	}
	_ = os.WriteFile(filepath.Join(customDir, "opencode.json"), []byte("{}"), 0600)
	if got := GetOpenCodeConfigPath(); got != filepath.Join(customDir, "opencode.json") {
		t.Fatalf("expected opencode.json preferred over opencode.jsonc inside $OPENCODE_CONFIG_DIR, got %q", got)
	}

	// 3. Fallback to $XDG_CONFIG_HOME/opencode/opencode.json when env overrides are unset
	t.Setenv("OPENCODE_CONFIG_DIR", "")
	if got := GetOpenCodeConfigPath(); got != filepath.Join(tmpDir, "xdg", "opencode", "opencode.json") {
		t.Fatalf("expected fallback to XDG_CONFIG_HOME, got %q", got)
	}
}

func TestFindCLIBrokenSymlinkShellProbeAndCache(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("GATEWAY_DATA_DIR", filepath.Join(tmpDir, ".gemini-proxy"))
	t.Setenv("GATEWAY_DISABLE_SHELL_PATH_PROBE", "1")
	ResetCLISearchCache()

	// 1. Broken symlink in PATH must be skipped (never cause false positive)
	pathDir := filepath.Join(tmpDir, "path-bin")
	_ = os.MkdirAll(pathDir, 0755)
	t.Setenv("PATH", pathDir)
	brokenLink := filepath.Join(pathDir, "broken-cli")
	if err := os.Symlink(filepath.Join(tmpDir, "nonexistent-target"), brokenLink); err != nil {
		t.Skipf("symlink not supported in this environment: %v", err)
	}
	if p, found := FindCLI("broken-cli"); found {
		t.Fatalf("expected broken symlink %q to be skipped, got %q", brokenLink, p)
	}

	// 2. Anti-false-positive: config files / auth.json alone MUST NEVER mark cli_installed=true
	_ = os.MkdirAll(filepath.Join(tmpDir, ".codex"), 0700)
	_ = os.WriteFile(filepath.Join(tmpDir, ".codex", "auth.json"), []byte(`{"tokens":{"access_token":"abc"}}`), 0600)
	_ = os.WriteFile(filepath.Join(tmpDir, ".codex", "config.toml"), []byte("model = \"o3\"\n"), 0600)
	_, realCodexFound := FindCLI("codex")
	agents, err := ListAgents("http://127.0.0.1:8088")
	if err != nil {
		t.Fatal(err)
	}
	for _, ag := range agents {
		if ag.ID == "codex" && ag.CliInstalled != realCodexFound {
			t.Fatalf("expected codex CliInstalled=%v (matching FindCLI, never inferred from auth.json/config.toml), got %v", realCodexFound, ag.CliInstalled)
		}
	}

	if runtime.GOOS == "windows" {
		return
	}

	// 3. Unix login-shell PATH probe + 30s cache + ResetCLISearchCache + GATEWAY_DISABLE_SHELL_PATH_PROBE=1
	shellDir := filepath.Join(tmpDir, "shell-bin")
	_ = os.MkdirAll(shellDir, 0755)
	probeBin := filepath.Join(shellDir, "shell-probed-cli")
	if err := os.WriteFile(probeBin, []byte("#!/bin/sh\n"), 0755); err != nil {
		t.Fatal(err)
	}
	// Broken symlink in shellDir for another name should also be skipped
	_ = os.Symlink(filepath.Join(tmpDir, "missing-target"), filepath.Join(shellDir, "shell-broken-cli"))

	countFile := filepath.Join(tmpDir, "probe-count.txt")
	fakeShell := filepath.Join(tmpDir, "fake-shell.sh")
	shellScript := fmt.Sprintf("#!/bin/sh\nprintf x >> %q\nprintf '%%s' %q\n", countFile, shellDir)
	if err := os.WriteFile(fakeShell, []byte(shellScript), 0755); err != nil {
		t.Fatal(err)
	}

	t.Setenv("PATH", "")
	t.Setenv("SHELL", fakeShell)
	t.Setenv("GATEWAY_DISABLE_SHELL_PATH_PROBE", "")
	ResetCLISearchCache()

	got, found := FindCLI("shell-probed-cli")
	if !found || got != probeBin {
		t.Fatalf("expected FindCLI to discover %q via login-shell PATH probe, got found=%v path=%q", probeBin, found, got)
	}
	if _, foundBroken := FindCLI("shell-broken-cli"); foundBroken {
		t.Fatalf("expected broken symlink in login-shell PATH to be skipped")
	}

	// Calling FindCLI again within 30s must hit cache (probe script ran only once)
	if _, foundAgain := FindCLI("nonexistent-cached-check"); foundAgain {
		t.Fatalf("unexpected match for nonexistent CLI")
	}
	if countBytes := mustReadFile(t, countFile); len(countBytes) != 1 {
		t.Fatalf("expected login-shell probe cached (1 invocation), got %d", len(countBytes))
	}

	// ResetCLISearchCache forces a fresh probe
	ResetCLISearchCache()
	if _, foundAfterReset := FindCLI("shell-probed-cli"); !foundAfterReset {
		t.Fatalf("expected FindCLI to succeed after ResetCLISearchCache")
	}
	if countBytes := mustReadFile(t, countFile); len(countBytes) != 2 {
		t.Fatalf("expected ResetCLISearchCache to trigger second probe (2 invocations), got %d", len(countBytes))
	}

	// GATEWAY_DISABLE_SHELL_PATH_PROBE=1 disables probe even after ResetCLISearchCache
	t.Setenv("GATEWAY_DISABLE_SHELL_PATH_PROBE", "1")
	ResetCLISearchCache()
	if p, foundDisabled := FindCLI("shell-probed-cli"); foundDisabled {
		t.Fatalf("expected GATEWAY_DISABLE_SHELL_PATH_PROBE=1 to disable shell probe, got %q", p)
	}
	if countBytes := mustReadFile(t, countFile); len(countBytes) != 2 {
		t.Fatalf("expected no additional probe when GATEWAY_DISABLE_SHELL_PATH_PROBE=1, got %d", len(countBytes))
	}
}

func TestMatchRunningAgentProcess(t *testing.T) {
	tests := []struct {
		name string
		comm string
		args string
		want string
	}{
		// Positive matches
		{
			name: "claude native version binary macOS",
			comm: "/Users/x/.local/share/claude/versions/2.1.322",
			args: "/Users/x/.local/share/claude/versions/2.1.322 --resume",
			want: "claude",
		},
		{
			name: "claude native version binary Linux short comm",
			comm: "2.1.322",
			args: "/home/dev/.local/share/claude/versions/2.1.322",
			want: "claude",
		},
		{
			name: "claude direct binary",
			comm: "claude",
			args: "claude",
			want: "claude",
		},
		{
			name: "claude via node package",
			comm: "node",
			args: "node /usr/local/lib/node_modules/@anthropic-ai/claude-code/cli.js",
			want: "claude",
		},
		{
			name: "codex standalone binary",
			comm: "/Users/x/.codex/packages/standalone/current/bin/codex",
			args: "/Users/x/.codex/packages/standalone/current/bin/codex",
			want: "codex",
		},
		{
			name: "codex app-server",
			comm: "codex",
			args: "codex app-server",
			want: "codex",
		},
		{
			name: "codex via node package",
			comm: "node",
			args: "node /usr/local/lib/node_modules/@openai/codex/bin/codex.js",
			want: "codex",
		},
		{
			name: "codex exe suffix stripped",
			comm: "codex.exe",
			args: `C:\Users\x\codex.exe`,
			want: "codex",
		},
		{
			name: "opencode direct binary",
			comm: "opencode",
			args: "opencode",
			want: "opencode",
		},
		{
			name: "opencode via node package",
			comm: "node",
			args: "node /usr/local/lib/node_modules/opencode-ai/bin/opencode",
			want: "opencode",
		},
		{
			name: "opencode via node without repeated argv0",
			comm: "/usr/local/bin/node",
			args: "/usr/local/lib/node_modules/opencode-ai/bin/opencode",
			want: "opencode",
		},
		{
			name: "agy direct binary",
			comm: "agy",
			args: "agy",
			want: "agy",
		},
		{
			name: "agy native bin path",
			comm: "/Users/x/.gemini/antigravity-cli/bin/agy",
			args: "/Users/x/.gemini/antigravity-cli/bin/agy --model gemini-3.1-pro",
			want: "agy",
		},
		{
			name: "antigravity-cli binary",
			comm: "antigravity-cli",
			args: "antigravity-cli",
			want: "agy",
		},

		// False-positive exclusions
		{name: "empty", comm: "", args: "", want: ""},
		{name: "lapwing binary", comm: "./bin/lapwing", args: "./bin/lapwing -config config.toml", want: ""},
		{name: "Lapwing app", comm: "/Applications/Lapwing.app/Contents/MacOS/Lapwing", args: "/Applications/Lapwing.app/Contents/MacOS/Lapwing", want: ""},
		{name: "codex-code-mode-host", comm: "codex-code-mode-host", args: "/Users/x/.codex/codex-code-mode-host", want: ""},
		{name: "codex mcp-server subcommand", comm: "codex", args: "codex mcp-server", want: ""},
		{name: "node mcp-server script", comm: "node", args: "node /usr/local/lib/node_modules/@openai/codex/mcp-server.js", want: ""},
		{name: "Claude Helper Renderer", comm: "Claude Helper (Renderer)", args: "/Applications/Claude.app/Contents/Frameworks/Claude Helper (Renderer).app/Contents/MacOS/Claude Helper (Renderer) --type=renderer", want: ""},
		{name: "Claude Helper split comm", comm: "Claude", args: "Helper (Renderer) --type=renderer", want: ""},
		{name: "grep claude", comm: "grep", args: "grep claude", want: ""},
		{name: "rg codex", comm: "rg", args: "rg codex", want: ""},
		{name: "ps probe", comm: "ps", args: "ps -eo pid=,comm=,args=", want: ""},
		{name: "lsof", comm: "lsof", args: "lsof -i :8088", want: ""},
		{name: "pgrep", comm: "pgrep", args: "pgrep -f gemini", want: ""},
		{name: "awk", comm: "awk", args: "awk '/claude/'", want: ""},
		{name: "sed", comm: "sed", args: "sed -n '/codex/p'", want: ""},
		{name: "sh -c inspection", comm: "sh", args: "sh -c 'ps -eo pid=,comm=,args= | grep claude'", want: ""},
		{name: "zsh -c inspection", comm: "zsh", args: "zsh -c 'pgrep codex'", want: ""},
		{name: "linux defunct zombie", comm: "claude", args: "[claude] <defunct>", want: ""},
		{name: "macOS zombie", comm: "(claude)", args: "", want: ""},
		{name: "node inline eval", comm: "node", args: `node -e "console.log('claude')"`, want: ""},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := matchRunningAgentProcess(tc.comm, tc.args); got != tc.want {
				t.Fatalf("matchRunningAgentProcess(%q, %q) = %q, want %q", tc.comm, tc.args, got, tc.want)
			}
		})
	}
}

func TestParseUnixPSRunningAgents(t *testing.T) {
	const selfPID = 1000
	psOutput := strings.Join([]string{
		"",
		"   ",
		" 1000 /Users/x/.local/share/claude/versions/2.1.322 /Users/x/.local/share/claude/versions/2.1.322",
		" 1001 /Users/x/.local/share/claude/versions/2.1.322 /Users/x/.local/share/claude/versions/2.1.322 --resume",
		" 1002 node node /usr/local/lib/node_modules/@anthropic-ai/claude-code/cli.js",
		" 1003 /Users/x/.codex/packages/standalone/current/bin/codex /Users/x/.codex/packages/standalone/current/bin/codex",
		" 1004 codex codex app-server",
		" 1005 opencode opencode",
		" 1006 /usr/local/bin/node node /usr/local/lib/node_modules/opencode-ai/bin/opencode",
		" 1007 /Users/x/.gemini/antigravity-cli/bin/agy /Users/x/.gemini/antigravity-cli/bin/agy",
		" 2001 ./bin/lapwing ./bin/lapwing -config config.toml",
		" 2002 /Applications/Lapwing.app/Contents/MacOS/Lapwing /Applications/Lapwing.app/Contents/MacOS/Lapwing",
		" 2003 codex-code-mode-host /Users/x/.codex/codex-code-mode-host",
		" 2004 grep grep claude",
		" 2005 /Applications/Claude.app/Contents/Frameworks/Claude Helper (Renderer).app/Contents/MacOS/Claude Helper (Renderer) /Applications/Claude.app/Contents/Frameworks/Claude Helper (Renderer).app/Contents/MacOS/Claude Helper (Renderer) --type=renderer",
		" 2006 claude [claude] <defunct>",
		" 2007 sh sh -c ps -eo pid=,comm=,args= | grep opencode",
		" 2008 codex codex mcp-server",
		" malformed_pid claude claude",
	}, "\n")

	counts := parseUnixPSRunningAgents(psOutput, selfPID)
	want := map[string]int{
		"claude":   2,
		"codex":    2,
		"opencode": 2,
		"agy":      1,
	}
	if len(counts) != len(want) {
		t.Fatalf("unexpected agent count keys: got %+v, want %+v", counts, want)
	}
	for id, wantCount := range want {
		if counts[id] != wantCount {
			t.Fatalf("counts[%q] = %d, want %d (all=%+v)", id, counts[id], wantCount, counts)
		}
	}
}

func TestListAgentsRunningProcessProbeDisabled(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("GATEWAY_DISABLE_SHELL_PATH_PROBE", "1")
	t.Setenv("GATEWAY_DISABLE_RUNNING_PROCESS_PROBE", "1")
	ResetCLISearchCache()

	agents, err := ListAgents("http://127.0.0.1:8088")
	if err != nil {
		t.Fatalf("ListAgents failed: %v", err)
	}
	if len(agents) != 7 {
		t.Fatalf("expected 7 agents, got %d", len(agents))
	}
	for _, ag := range agents {
		if ag.RunningSessions != 0 {
			t.Fatalf("expected RunningSessions=0 when probe disabled for %s, got %d", ag.ID, ag.RunningSessions)
		}
	}
}

func TestFindCLIAgyKnownDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix permission bit test")
	}
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)
	t.Setenv("PATH", "")
	t.Setenv("GATEWAY_DISABLE_SHELL_PATH_PROBE", "1")
	ResetCLISearchCache()

	agyBinDir := filepath.Join(tmpHome, ".gemini", "antigravity-cli", "bin")
	if err := os.MkdirAll(agyBinDir, 0755); err != nil {
		t.Fatal(err)
	}
	agyBin := filepath.Join(agyBinDir, "agy")
	if err := os.WriteFile(agyBin, []byte("#!/bin/sh\necho agy\n"), 0755); err != nil {
		t.Fatal(err)
	}

	got, found := FindCLI("agy")
	if !found || got != agyBin {
		t.Fatalf("FindCLI(agy) = (%q, %v), want (%q, true)", got, found, agyBin)
	}
}

func TestOpenClawGatewayApplyListTestAndRestore(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("GATEWAY_DATA_DIR", filepath.Join(tmpDir, ".gemini-proxy"))
	t.Setenv("GATEWAY_DISABLE_SHELL_PATH_PROBE", "1")
	t.Setenv("GATEWAY_DISABLE_RUNNING_PROCESS_PROBE", "1")

	if normalizeAgentID("open-claw") != "openclaw" || normalizeAgentID("OpenClaw") != "openclaw" {
		t.Fatalf("unexpected normalizeAgentID for openclaw")
	}

	// Path priority: $OPENCLAW_CONFIG_PATH > $OPENCLAW_STATE_DIR/openclaw.json > ~/.openclaw/openclaw.json
	if got := GetOpenClawConfigPath(); got != filepath.Join(tmpDir, ".openclaw", "openclaw.json") {
		t.Fatalf("default GetOpenClawConfigPath() = %q", got)
	}
	t.Setenv("OPENCLAW_STATE_DIR", filepath.Join(tmpDir, "state-dir"))
	if got := GetOpenClawConfigPath(); got != filepath.Join(tmpDir, "state-dir", "openclaw.json") {
		t.Fatalf("state dir GetOpenClawConfigPath() = %q", got)
	}
	t.Setenv("OPENCLAW_CONFIG_PATH", filepath.Join(tmpDir, "custom", "my-openclaw.json"))
	if got := GetOpenClawConfigPath(); got != filepath.Join(tmpDir, "custom", "my-openclaw.json") {
		t.Fatalf("override GetOpenClawConfigPath() = %q", got)
	}
	t.Setenv("OPENCLAW_CONFIG_PATH", "")
	t.Setenv("OPENCLAW_STATE_DIR", "")

	cfgPath := GetOpenClawConfigPath()
	_ = os.MkdirAll(filepath.Dir(cfgPath), 0755)

	// Fail-Closed on malformed JSONC
	malformed := "{ invalid openclaw json: ["
	_ = os.WriteFile(cfgPath, []byte(malformed), 0600)
	if err := ApplyAgent("openclaw", "http://127.0.0.1:8399", "gemini-4-carbon"); err == nil {
		t.Fatalf("expected ApplyAgent(openclaw) to fail-closed on malformed JSON")
	}
	if string(mustReadFile(t, cfgPath)) != malformed {
		t.Fatalf("malformed openclaw.json must not be modified")
	}
	if fileExists(centralBackupPathFor("openclaw")) {
		t.Fatalf("snapshot must not be created when fail-closed rejects malformed config")
	}

	// Pre-existing JSONC with comments, channels, skills, existing models.mode="replace" and anthropic provider
	origJSONC := `{
  // User comment preserved
  "channels": {
    "telegram": { "enabled": true }
  },
  "skills": ["search"],
  "agents": {
    "defaults": {
      "model": {
        "primary": "anthropic/claude-sonnet-4-5"
      }
    }
  },
  "models": {
    "mode": "replace",
    "providers": {
      "anthropic": {
        "baseUrl": "https://api.anthropic.com",
        "apiKey": "sk-ant-orig",
        "api": "anthropic-messages"
      }
    }
  }
}
`
	_ = os.WriteFile(cfgPath, []byte(origJSONC), 0600)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/health":
			_, _ = w.Write([]byte(`{"paused":false}`))
		case "/v1/models":
			if r.Header.Get("Authorization") != "Bearer sk-oc-gw" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(`{"data":[{"id":"gemini-4-carbon","providers":["gcp"]}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	if err := ApplyAgentWithOptions("openclaw", ApplyOptions{
		GatewayURL:   srv.URL,
		DefaultModel: "gemini-4-carbon",
		APIKey:       "sk-oc-gw",
		Models:       []string{"gemini-4-carbon", "gemini-3.8-flash"},
	}); err != nil {
		t.Fatalf("ApplyAgentWithOptions(openclaw) failed: %v", err)
	}

	patched := mustReadFile(t, cfgPath)
	if !strings.Contains(string(patched), "// User comment preserved") {
		t.Fatalf("expected JSONC comment preserved:\n%s", string(patched))
	}
	var parsed map[string]interface{}
	if err := unmarshalJSONC(patched, &parsed); err != nil {
		t.Fatalf("patched openclaw.json invalid JSONC: %v", err)
	}
	if extractOpenClawPrimaryModel(parsed) != "lapwing/gemini-4-carbon" {
		t.Fatalf("unexpected primary model: %q", extractOpenClawPrimaryModel(parsed))
	}
	modelsMap := parsed["models"].(map[string]interface{})
	if modelsMap["mode"] != "replace" {
		t.Fatalf("existing models.mode should be preserved as 'replace', got %v", modelsMap["mode"])
	}
	gwProv := extractOpenClawProviderMap(parsed, "lapwing")
	if gwProv == nil || gwProv["baseUrl"] != srv.URL+"/v1" || gwProv["apiKey"] != "sk-oc-gw" || gwProv["api"] != "openai-completions" {
		t.Fatalf("unexpected lapwing provider: %+v", gwProv)
	}
	if extractOpenClawProviderMap(parsed, "anthropic") == nil {
		t.Fatalf("existing anthropic provider must be preserved")
	}

	// ListAgents & TestAgentWithAuth
	agents, err := ListAgents(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	var ocInfo *model.AgentInfo
	for i := range agents {
		if agents[i].ID == "openclaw" {
			ocInfo = &agents[i]
			break
		}
	}
	if ocInfo == nil || ocInfo.Status != "configured" || ocInfo.ActiveMode != "gateway" || ocInfo.ActiveModel != "gemini-4-carbon" || !ocInfo.BackupExists {
		t.Fatalf("unexpected openclaw AgentInfo: %+v", ocInfo)
	}
	ok, msg, err := TestAgentWithAuth("openclaw", srv.URL, "sk-oc-gw")
	if err != nil || !ok {
		t.Fatalf("TestAgentWithAuth(openclaw) failed: ok=%v msg=%q err=%v", ok, msg, err)
	}

	// Exact restore when untouched
	if err := RestoreAgent("openclaw"); err != nil {
		t.Fatalf("RestoreAgent(openclaw) failed: %v", err)
	}
	if got := string(mustReadFile(t, cfgPath)); got != origJSONC {
		t.Fatalf("expected byte-exact restore:\ngot:\n%s\nwant:\n%s", got, origJSONC)
	}

	// live-first-write archive preserved
	archiveDir := filepath.Join(getGatewayPrivateDir(), "agent_backups", "live-first-write")
	archiveName := "openclaw_openclaw.json_" + sha256Hex([]byte(origJSONC))[:8] + ".orig"
	if !fileExists(filepath.Join(archiveDir, archiveName)) {
		t.Fatalf("expected live-first-write archive %s preserved after restore", archiveName)
	}

	// Surgical rollback when user modifies unrelated keys during takeover
	if err := ApplyAgentWithOptions("openclaw", ApplyOptions{
		GatewayURL:   srv.URL,
		DefaultModel: "gemini-4-carbon",
		APIKey:       "sk-oc-gw",
	}); err != nil {
		t.Fatal(err)
	}
	liveBytes := mustReadFile(t, cfgPath)
	editedBytes, err := setJSONCPath(liveBytes, true, "channels", "discord", "enabled")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, editedBytes, 0600); err != nil {
		t.Fatal(err)
	}
	if err := RestoreAgent("openclaw"); err != nil {
		t.Fatalf("surgical RestoreAgent(openclaw) failed: %v", err)
	}
	var afterSurgical map[string]interface{}
	if err := unmarshalJSONC(mustReadFile(t, cfgPath), &afterSurgical); err != nil {
		t.Fatal(err)
	}
	if extractOpenClawPrimaryModel(afterSurgical) != "anthropic/claude-sonnet-4-5" {
		t.Fatalf("expected primary model restored, got %q", extractOpenClawPrimaryModel(afterSurgical))
	}
	if extractOpenClawProviderMap(afterSurgical, "lapwing") != nil {
		t.Fatalf("expected lapwing removed after surgical restore")
	}
	chMap := afterSurgical["channels"].(map[string]interface{})
	if _, hasDiscord := chMap["discord"]; !hasDiscord {
		t.Fatalf("expected user mid-session edit channels.discord preserved")
	}
}

func TestOpenClawDirectProviderAndProtocolGuard(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("GATEWAY_DATA_DIR", filepath.Join(tmpDir, ".gemini-proxy"))
	t.Setenv("GATEWAY_DISABLE_SHELL_PATH_PROBE", "1")
	t.Setenv("GATEWAY_DISABLE_RUNNING_PROCESS_PROBE", "1")

	for _, pt := range []string{"openai_chat", "openai_compatible", "openrouter", "nvidia", "anthropic", "anthropic_messages", "anthropic_compatible"} {
		if !IsDirectCompatible("openclaw", pt) {
			t.Fatalf("expected IsDirectCompatible(openclaw, %q) = true", pt)
		}
	}
	for _, pt := range []string{"openai_responses", "gcp_vertex_ai", "google_ai_studio"} {
		if IsDirectCompatible("openclaw", pt) {
			t.Fatalf("expected IsDirectCompatible(openclaw, %q) = false", pt)
		}
	}

	if err := ApplyDirectProvider("openclaw", DirectProviderOptions{
		ProviderName: "resp-prov",
		ProviderType: "openai_responses",
		APIKey:       "sk-x",
	}); err == nil {
		t.Fatalf("expected incompatible provider rejected for openclaw")
	}

	// OpenAI compatible direct provider
	if err := ApplyDirectProvider("openclaw", DirectProviderOptions{
		ProviderName: "deepseek",
		ProviderType: "openai_compatible",
		APIKey:       "sk-ds",
		BaseURL:      "https://api.deepseek.com",
		GatewayURL:   "http://127.0.0.1:8399",
		Model:        "deepseek-chat",
		Models:       []string{"deepseek-chat", "deepseek-reasoner"},
	}); err != nil {
		t.Fatalf("ApplyDirectProvider(openclaw, openai_compatible) failed: %v", err)
	}
	var m map[string]interface{}
	_ = unmarshalJSONC(mustReadFile(t, GetOpenClawConfigPath()), &m)
	if extractOpenClawPrimaryModel(m) != "direct_provider/deepseek-chat" {
		t.Fatalf("unexpected primary model: %q", extractOpenClawPrimaryModel(m))
	}
	dp := extractOpenClawProviderMap(m, "direct_provider")
	if dp["api"] != "openai-completions" || dp["baseUrl"] != "https://api.deepseek.com/v1" {
		t.Fatalf("unexpected openclaw direct_provider: %+v", dp)
	}
	ok, _, err := TestAgentWithAuth("openclaw", "http://127.0.0.1:8399", "")
	if err != nil || !ok {
		t.Fatalf("TestAgentWithAuth direct openclaw failed: ok=%v err=%v", ok, err)
	}

	// Anthropic direct provider
	if err := ApplyDirectProvider("openclaw", DirectProviderOptions{
		ProviderName: "anthropic-official",
		ProviderType: "anthropic",
		APIKey:       "sk-ant-direct",
		BaseURL:      "https://api.anthropic.com/v1",
		GatewayURL:   "http://127.0.0.1:8399",
		Model:        "claude-sonnet-4-5",
	}); err != nil {
		t.Fatalf("ApplyDirectProvider(openclaw, anthropic) failed: %v", err)
	}
	_ = unmarshalJSONC(mustReadFile(t, GetOpenClawConfigPath()), &m)
	dp = extractOpenClawProviderMap(m, "direct_provider")
	if dp["api"] != "anthropic-messages" || dp["baseUrl"] != "https://api.anthropic.com" {
		t.Fatalf("unexpected openclaw anthropic direct_provider: %+v", dp)
	}

	ags, _ := ListAgents("http://127.0.0.1:8399")
	for _, ag := range ags {
		if ag.ID == "openclaw" {
			if ag.ActiveMode != "direct_provider" || ag.ActiveProvider != "anthropic-official" || ag.ActiveModel != "claude-sonnet-4-5" {
				t.Fatalf("unexpected openclaw direct AgentInfo: %+v", ag)
			}
		}
	}

	// Switch to Gateway mode removes direct_provider
	if err := ApplyAgentWithOptions("openclaw", ApplyOptions{
		GatewayURL:   "http://127.0.0.1:8399",
		DefaultModel: "gemini-4-carbon",
		APIKey:       "sk-gw",
	}); err != nil {
		t.Fatal(err)
	}
	_ = unmarshalJSONC(mustReadFile(t, GetOpenClawConfigPath()), &m)
	if extractOpenClawProviderMap(m, "direct_provider") != nil || extractOpenClawProviderMap(m, "lapwing") == nil {
		t.Fatalf("expected direct_provider removed and lapwing active")
	}

	// Clean env restore removes file
	if err := RestoreAgent("openclaw"); err != nil {
		t.Fatal(err)
	}
	if fileExists(GetOpenClawConfigPath()) {
		t.Fatalf("expected clean-env openclaw.json removed after restore")
	}
}

func TestHermesGatewayApplyScalarUpgradeSurgicalEnvAndRestore(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("GATEWAY_DATA_DIR", filepath.Join(tmpDir, ".gemini-proxy"))
	t.Setenv("GATEWAY_DISABLE_SHELL_PATH_PROBE", "1")
	t.Setenv("GATEWAY_DISABLE_RUNNING_PROCESS_PROBE", "1")

	if normalizeAgentID("hermes-agent") != "hermes" || normalizeAgentID("Hermes") != "hermes" {
		t.Fatalf("unexpected normalizeAgentID for hermes")
	}

	if got := GetHermesConfigPath(); got != filepath.Join(tmpDir, ".hermes", "config.yaml") {
		t.Fatalf("default GetHermesConfigPath() = %q", got)
	}
	t.Setenv("HERMES_HOME", filepath.Join(tmpDir, "custom-hermes"))
	if got := GetHermesConfigPath(); got != filepath.Join(tmpDir, "custom-hermes", "config.yaml") {
		t.Fatalf("HERMES_HOME GetHermesConfigPath() = %q", got)
	}
	if got := GetHermesEnvPath(); got != filepath.Join(tmpDir, "custom-hermes", ".env") {
		t.Fatalf("HERMES_HOME GetHermesEnvPath() = %q", got)
	}
	t.Setenv("HERMES_HOME", "")

	cfgPath := GetHermesConfigPath()
	envPath := GetHermesEnvPath()
	_ = os.MkdirAll(filepath.Dir(cfgPath), 0700)

	// Fail-Closed on tab indentation and unterminated quote
	for _, badYAML := range []string{
		"model:\n\tdefault: gpt-4o\n",
		"model:\n  default: \"unterminated\n",
	} {
		_ = os.WriteFile(cfgPath, []byte(badYAML), 0600)
		if err := ApplyAgent("hermes", "http://127.0.0.1:8399", "gemini-4-carbon"); err == nil {
			t.Fatalf("expected fail-closed on malformed YAML:\n%s", badYAML)
		}
		if string(mustReadFile(t, cfgPath)) != badYAML {
			t.Fatalf("malformed config.yaml must not be modified")
		}
		if fileExists(centralBackupPathFor("hermes")) {
			t.Fatalf("snapshot must not be created on fail-closed")
		}
	}

	// Scalar `model: ""` + other YAML sections + comments + pre-existing .env
	origYAML := `# Hermes user config
model: ""

terminal:
  backend: local
  timeout: 180

tools:
  enabled:
    - web_search

memory:
  enabled: true
`
	origEnv := "# Hermes secrets\nTAVILY_API_KEY=tvly-user-key\nOPENAI_API_KEY=sk-user-orig\n"
	_ = os.WriteFile(cfgPath, []byte(origYAML), 0600)
	_ = os.WriteFile(envPath, []byte(origEnv), 0600)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/health":
			_, _ = w.Write([]byte(`{"paused":false}`))
		case "/v1/models":
			if r.Header.Get("Authorization") != "Bearer sk-hermes-gw" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(`{"data":[{"id":"gemini-4-carbon","providers":["gcp"]}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	if err := ApplyAgentWithOptions("hermes", ApplyOptions{
		GatewayURL:   srv.URL,
		DefaultModel: "gemini-4-carbon",
		APIKey:       "sk-hermes-gw",
	}); err != nil {
		t.Fatalf("ApplyAgentWithOptions(hermes) failed: %v", err)
	}

	patchedYAML := string(mustReadFile(t, cfgPath))
	parsed, err := parseHermesModelYAML([]byte(patchedYAML))
	if err != nil {
		t.Fatalf("patched hermes config.yaml invalid: %v\n%s", err, patchedYAML)
	}
	if parsed.IsScalar || parsed.Default != "gemini-4-carbon" || parsed.Provider != "custom" || parsed.BaseURL != srv.URL+"/v1" || parsed.APIMode != "chat_completions" {
		t.Fatalf("unexpected parsed hermes model: %+v\n%s", parsed, patchedYAML)
	}
	for _, keep := range []string{"# Hermes user config", "terminal:", "backend: local", "tools:", "- web_search", "memory:"} {
		if !strings.Contains(patchedYAML, keep) {
			t.Fatalf("expected %q preserved in config.yaml:\n%s", keep, patchedYAML)
		}
	}

	patchedEnv := parseDotEnvMap(mustReadFile(t, envPath))
	if patchedEnv["OPENAI_API_KEY"] != "sk-hermes-gw" || patchedEnv["TAVILY_API_KEY"] != "tvly-user-key" {
		t.Fatalf("unexpected hermes .env map: %+v", patchedEnv)
	}

	// live-first-write archives created for both config.yaml and .env
	archiveDir := filepath.Join(getGatewayPrivateDir(), "agent_backups", "live-first-write")
	cfgArch := filepath.Join(archiveDir, "hermes_config.yaml_"+sha256Hex([]byte(origYAML))[:8]+".orig")
	envArch := filepath.Join(archiveDir, "hermes_.env_"+sha256Hex([]byte(origEnv))[:8]+".orig")
	if !fileExists(cfgArch) || !fileExists(envArch) {
		t.Fatalf("expected live-first-write archives for hermes config.yaml and .env")
	}

	// ListAgents & TestAgentWithAuth
	ags, _ := ListAgents(srv.URL)
	var hInfo *model.AgentInfo
	for i := range ags {
		if ags[i].ID == "hermes" {
			hInfo = &ags[i]
			break
		}
	}
	if hInfo == nil || hInfo.Status != "configured" || hInfo.ActiveMode != "gateway" || hInfo.ActiveModel != "gemini-4-carbon" {
		t.Fatalf("unexpected hermes AgentInfo: %+v", hInfo)
	}
	ok, msg, err := TestAgentWithAuth("hermes", srv.URL, "sk-hermes-gw")
	if err != nil || !ok {
		t.Fatalf("TestAgentWithAuth(hermes) failed: ok=%v msg=%q err=%v", ok, msg, err)
	}

	// Byte-exact restore when untouched
	if err := RestoreAgent("hermes"); err != nil {
		t.Fatalf("RestoreAgent(hermes) failed: %v", err)
	}
	if string(mustReadFile(t, cfgPath)) != origYAML {
		t.Fatalf("expected byte-exact config.yaml restore:\ngot:\n%s\nwant:\n%s", string(mustReadFile(t, cfgPath)), origYAML)
	}
	if string(mustReadFile(t, envPath)) != origEnv {
		t.Fatalf("expected byte-exact .env restore:\ngot:\n%s\nwant:\n%s", string(mustReadFile(t, envPath)), origEnv)
	}
	if !fileExists(cfgArch) || !fileExists(envArch) {
		t.Fatalf("live-first-write archives must survive RestoreAgent")
	}

	// Surgical rollback when user edits BOTH config.yaml (memory) and .env (adds CUSTOM_ENV=keep) during takeover
	if err := ApplyAgentWithOptions("hermes", ApplyOptions{
		GatewayURL:   srv.URL,
		DefaultModel: "gemini-4-carbon",
		APIKey:       "sk-hermes-gw",
	}); err != nil {
		t.Fatal(err)
	}
	curYAML := strings.Replace(string(mustReadFile(t, cfgPath)), "memory:\n  enabled: true", "memory:\n  enabled: false", 1)
	_ = os.WriteFile(cfgPath, []byte(curYAML), 0600)
	curEnv := string(mustReadFile(t, envPath)) + "CUSTOM_ENV=keep\n"
	_ = os.WriteFile(envPath, []byte(curEnv), 0600)

	if err := RestoreAgent("hermes"); err != nil {
		t.Fatalf("surgical RestoreAgent(hermes) failed: %v", err)
	}
	restoredYAML := string(mustReadFile(t, cfgPath))
	pRestored, err := parseHermesModelYAML([]byte(restoredYAML))
	if err != nil || !pRestored.IsScalar || pRestored.ScalarValue != "" {
		t.Fatalf("expected scalar model: \"\" restored, got %+v\n%s", pRestored, restoredYAML)
	}
	if !strings.Contains(restoredYAML, "enabled: false") {
		t.Fatalf("expected user edit to memory.enabled preserved:\n%s", restoredYAML)
	}
	restoredEnvMap := parseDotEnvMap(mustReadFile(t, envPath))
	if restoredEnvMap["OPENAI_API_KEY"] != "sk-user-orig" || restoredEnvMap["TAVILY_API_KEY"] != "tvly-user-key" || restoredEnvMap["CUSTOM_ENV"] != "keep" {
		t.Fatalf("expected surgical .env rollback preserving CUSTOM_ENV, got %+v", restoredEnvMap)
	}
}

func TestHermesDirectProviderProtocolGuardAndQuitRewire(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("GATEWAY_DATA_DIR", filepath.Join(tmpDir, ".gemini-proxy"))
	t.Setenv("GATEWAY_DISABLE_SHELL_PATH_PROBE", "1")
	t.Setenv("GATEWAY_DISABLE_RUNNING_PROCESS_PROBE", "1")

	for _, pt := range []string{"openai_chat", "openai_compatible", "openrouter", "nvidia", "anthropic", "anthropic_messages", "anthropic_compatible"} {
		if !IsDirectCompatible("hermes", pt) {
			t.Fatalf("expected IsDirectCompatible(hermes, %q) = true", pt)
		}
	}
	for _, pt := range []string{"openai_responses", "gcp_vertex_ai", "google_ai_studio"} {
		if IsDirectCompatible("hermes", pt) {
			t.Fatalf("expected IsDirectCompatible(hermes, %q) = false", pt)
		}
	}

	if err := ApplyDirectProvider("hermes", DirectProviderOptions{
		ProviderName: "gcp",
		ProviderType: "gcp_vertex_ai",
		APIKey:       "k",
	}); err == nil {
		t.Fatalf("expected incompatible provider rejected for hermes")
	}

	// Direct Anthropic on Hermes
	if err := ApplyDirectProvider("hermes", DirectProviderOptions{
		ProviderName: "ant-direct",
		ProviderType: "anthropic",
		APIKey:       "sk-ant-hermes",
		BaseURL:      "https://api.anthropic.com",
		GatewayURL:   "http://127.0.0.1:8399",
		Model:        "claude-sonnet-4-5",
	}); err != nil {
		t.Fatalf("ApplyDirectProvider(hermes, anthropic) failed: %v", err)
	}
	parsed, err := parseHermesModelYAML(mustReadFile(t, GetHermesConfigPath()))
	if err != nil || parsed.APIMode != "anthropic_messages" || parsed.BaseURL != "https://api.anthropic.com" {
		t.Fatalf("unexpected hermes anthropic config: %+v err=%v", parsed, err)
	}
	envMap := parseDotEnvMap(mustReadFile(t, GetHermesEnvPath()))
	if envMap["ANTHROPIC_API_KEY"] != "sk-ant-hermes" {
		t.Fatalf("expected ANTHROPIC_API_KEY in .env, got %+v", envMap)
	}
	ok, _, err := TestAgentWithAuth("hermes", "http://127.0.0.1:8399", "")
	if err != nil || !ok {
		t.Fatalf("TestAgentWithAuth direct hermes failed: ok=%v err=%v", ok, err)
	}

	// Restore clean env removes files
	if err := RestoreAgent("hermes"); err != nil {
		t.Fatal(err)
	}
	if fileExists(GetHermesConfigPath()) || fileExists(GetHermesEnvPath()) {
		t.Fatalf("expected clean-env hermes config.yaml and .env removed on restore")
	}

	// RestoreAllOnQuit + RewireOnStart for both openclaw and hermes
	gw1 := "http://127.0.0.1:8399"
	gw2 := "http://127.0.0.1:9455"
	if err := ApplyAgentWithOptions("openclaw", ApplyOptions{GatewayURL: gw1, DefaultModel: "gemini-4-carbon", APIKey: "k1"}); err != nil {
		t.Fatal(err)
	}
	if err := ApplyAgentWithOptions("hermes", ApplyOptions{GatewayURL: gw1, DefaultModel: "gemini-3.8-flash", APIKey: "k1"}); err != nil {
		t.Fatal(err)
	}

	restored, err := RestoreAllOnQuit(gw1)
	if err != nil {
		t.Fatal(err)
	}
	if len(restored) != 2 {
		t.Fatalf("expected 2 agents restored on quit, got %v", restored)
	}
	if fileExists(GetOpenClawConfigPath()) || fileExists(GetHermesConfigPath()) {
		t.Fatalf("expected openclaw and hermes restored to clean state on quit")
	}

	rewired, err := RewireOnStart(ApplyOptions{GatewayURL: gw2, DefaultModel: "gemini-4-carbon", APIKey: "k2"})
	if err != nil {
		t.Fatal(err)
	}
	if len(rewired) != 2 {
		t.Fatalf("expected 2 agents rewired on start, got %v", rewired)
	}
	if !isAgentPointedAtGateway("openclaw", mustReadFile(t, GetOpenClawConfigPath()), gw2) {
		t.Fatalf("expected openclaw rewired to %s", gw2)
	}
	if !isAgentPointedAtGateway("hermes", mustReadFile(t, GetHermesConfigPath()), gw2) {
		t.Fatalf("expected hermes rewired to %s", gw2)
	}
}

func TestOpenClawAndHermesRunningDetectionAndCLI(t *testing.T) {
	cases := []struct {
		comm string
		args string
		want string
	}{
		{"openclaw", "openclaw tui", "openclaw"},
		{"node", "node /usr/local/lib/node_modules/openclaw/dist/index.js", "openclaw"},
		{"hermes", "hermes chat", "hermes"},
		{"python3", "python3 -m hermes_agent.cli", "hermes"},
		{"python3.12", "/Users/x/.hermes/venv/bin/python3.12 /Users/x/hermes_agent/main.py", "hermes"},
		{"python3", `python3 -c "import hermes_agent"`, ""},
		{"grep", "grep openclaw", ""},
	}
	for _, tc := range cases {
		if got := matchRunningAgentProcess(tc.comm, tc.args); got != tc.want {
			t.Fatalf("matchRunningAgentProcess(%q, %q) = %q, want %q", tc.comm, tc.args, got, tc.want)
		}
	}

	if runtime.GOOS != "windows" {
		tmpHome := t.TempDir()
		t.Setenv("HOME", tmpHome)
		t.Setenv("PATH", "")
		t.Setenv("GATEWAY_DISABLE_SHELL_PATH_PROBE", "1")
		ResetCLISearchCache()

		hermesBinDir := filepath.Join(tmpHome, ".hermes", "bin")
		_ = os.MkdirAll(hermesBinDir, 0755)
		hermesBin := filepath.Join(hermesBinDir, "hermes")
		_ = os.WriteFile(hermesBin, []byte("#!/bin/sh\necho hermes\n"), 0755)

		got, found := FindCLI("hermes")
		if !found || got != hermesBin {
			t.Fatalf("FindCLI(hermes) = (%q, %v), want (%q, true)", got, found, hermesBin)
		}
	}
}

func TestPiGatewayApplyIdempotentAndSurgicalRestore(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("GATEWAY_DATA_DIR", filepath.Join(tmpDir, ".gemini-proxy"))
	t.Setenv("GATEWAY_DISABLE_SHELL_PATH_PROBE", "1")
	t.Setenv("GATEWAY_DISABLE_RUNNING_PROCESS_PROBE", "1")
	t.Setenv("PI_CODING_AGENT_DIR", "")

	for _, alias := range []string{"pi", "pi-agent", "pi-coding-agent", "pi_agent", "Pi"} {
		if got := normalizeAgentID(alias); got != "pi" {
			t.Fatalf("normalizeAgentID(%q) = %q, want pi", alias, got)
		}
	}

	if got := GetPiAgentDir(); got != filepath.Join(tmpDir, ".pi", "agent") {
		t.Fatalf("default GetPiAgentDir() = %q", got)
	}
	t.Setenv("PI_CODING_AGENT_DIR", "~/custom-pi-agent")
	if got := GetPiAgentDir(); got != filepath.Join(tmpDir, "custom-pi-agent") {
		t.Fatalf("tilde-expanded GetPiAgentDir() = %q", got)
	}
	if got := GetPiModelsConfigPath(); got != filepath.Join(tmpDir, "custom-pi-agent", "models.json") {
		t.Fatalf("GetPiModelsConfigPath() = %q", got)
	}
	if got := GetPiSettingsConfigPath(); got != filepath.Join(tmpDir, "custom-pi-agent", "settings.json") {
		t.Fatalf("GetPiSettingsConfigPath() = %q", got)
	}
	t.Setenv("PI_CODING_AGENT_DIR", "")

	modelsPath := GetPiModelsConfigPath()
	settingsPath := GetPiSettingsConfigPath()
	_ = os.MkdirAll(filepath.Dir(modelsPath), 0755)

	// Fail-Closed on malformed JSONC in models.json and settings.json
	badJSON := "{ invalid pi json: ["
	_ = os.WriteFile(modelsPath, []byte(badJSON), 0600)
	if err := ApplyAgent("pi", "http://127.0.0.1:8399", "gemini-4-carbon"); err == nil {
		t.Fatalf("expected fail-closed on malformed models.json")
	}
	if string(mustReadFile(t, modelsPath)) != badJSON {
		t.Fatalf("malformed models.json must not be modified")
	}
	if fileExists(centralBackupPathFor("pi")) {
		t.Fatalf("snapshot must not be created on fail-closed")
	}
	_ = os.Remove(modelsPath)

	_ = os.WriteFile(settingsPath, []byte(badJSON), 0600)
	if err := ApplyAgent("pi", "http://127.0.0.1:8399", "gemini-4-carbon"); err == nil {
		t.Fatalf("expected fail-closed on malformed settings.json")
	}
	if string(mustReadFile(t, settingsPath)) != badJSON {
		t.Fatalf("malformed settings.json must not be modified")
	}
	if fileExists(centralBackupPathFor("pi")) {
		t.Fatalf("snapshot must not be created when settings.json is malformed")
	}

	origModels := `{
  // User comment in models.json
  "providers": {
    "anthropic": {
      "baseUrl": "https://api.anthropic.com",
      "apiKey": "sk-ant-orig",
      "api": "anthropic-messages"
    }
  }
}
`
	origSettings := `{
  "theme": "dark",
  "defaultThinkingLevel": "medium",
  "defaultProvider": "anthropic",
  "defaultModel": "claude-sonnet-4"
}
`
	_ = os.WriteFile(modelsPath, []byte(origModels), 0600)
	_ = os.WriteFile(settingsPath, []byte(origSettings), 0600)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/health":
			_, _ = w.Write([]byte(`{"paused":false}`))
		case "/v1/models":
			if r.Header.Get("Authorization") != "Bearer sk-pi-gw" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(`{"data":[{"id":"gemini-4-carbon","providers":["gcp"]}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	applyOpts := ApplyOptions{
		GatewayURL:   srv.URL,
		DefaultModel: "gemini-4-carbon",
		APIKey:       "sk-pi-gw",
		Models:       []string{"gemini-4-carbon", "gemini-3.8-flash"},
	}
	if err := ApplyAgentWithOptions("pi", applyOpts); err != nil {
		t.Fatalf("ApplyAgentWithOptions(pi) failed: %v", err)
	}

	patchedModels := mustReadFile(t, modelsPath)
	if !strings.Contains(string(patchedModels), "// User comment in models.json") {
		t.Fatalf("expected JSONC comment preserved in models.json:\n%s", string(patchedModels))
	}
	var modelsMap map[string]interface{}
	if err := unmarshalJSONC(patchedModels, &modelsMap); err != nil {
		t.Fatalf("patched models.json invalid JSONC: %v", err)
	}
	if extractPiProviderMap(modelsMap, "anthropic") == nil {
		t.Fatalf("expected pre-existing anthropic provider preserved")
	}
	gwProv := extractPiProviderMap(modelsMap, piProviderKey)
	if gwProv == nil || gwProv["baseUrl"] != srv.URL+"/v1" || gwProv["apiKey"] != "sk-pi-gw" || gwProv["api"] != "openai-completions" {
		t.Fatalf("unexpected lapwing provider in models.json: %+v", gwProv)
	}
	if modelsRaw, ok := gwProv["models"].([]interface{}); !ok || len(modelsRaw) == 0 {
		t.Fatalf("expected non-empty models in lapwing provider: %+v", gwProv)
	} else if firstModel, ok := modelsRaw[0].(map[string]interface{}); !ok {
		t.Fatalf("unexpected model entry type: %T", modelsRaw[0])
	} else if inputs, ok := firstModel["input"].([]interface{}); !ok || len(inputs) < 2 || inputs[0] != "text" || inputs[1] != "image" {
		t.Fatalf("expected Pi model entry to declare [text image] input modalities, got %+v", firstModel)
	}

	dp, dm := readPiSettingsProviderAndModel(settingsPath)
	if dp != piProviderKey || dm != "gemini-4-carbon" {
		t.Fatalf("unexpected settings.json defaultProvider=%q defaultModel=%q", dp, dm)
	}
	var settingsMap map[string]interface{}
	if err := unmarshalJSONC(mustReadFile(t, settingsPath), &settingsMap); err != nil {
		t.Fatal(err)
	}
	if settingsMap["theme"] != "dark" || settingsMap["defaultThinkingLevel"] != "medium" {
		t.Fatalf("expected pre-existing settings keys preserved: %+v", settingsMap)
	}

	// Idempotent re-apply
	snapBefore := string(mustReadFile(t, modelsPath))
	if err := ApplyAgentWithOptions("pi", applyOpts); err != nil {
		t.Fatalf("idempotent re-apply failed: %v", err)
	}
	if string(mustReadFile(t, modelsPath)) != snapBefore {
		t.Fatalf("expected idempotent re-apply to keep models.json unchanged")
	}

	// ListAgents & TestAgentWithAuth
	agents, err := ListAgents(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	var piInfo *model.AgentInfo
	for i := range agents {
		if agents[i].ID == "pi" {
			piInfo = &agents[i]
			break
		}
	}
	if piInfo == nil || piInfo.Status != "configured" || piInfo.ActiveMode != "gateway" || piInfo.ActiveModel != "gemini-4-carbon" || !piInfo.BackupExists {
		t.Fatalf("unexpected pi AgentInfo: %+v", piInfo)
	}
	ok, msg, err := TestAgentWithAuth("pi", srv.URL, "sk-pi-gw")
	if err != nil || !ok {
		t.Fatalf("TestAgentWithAuth(pi) failed: ok=%v msg=%q err=%v", ok, msg, err)
	}

	// Byte-exact restore when untouched
	if err := RestoreAgent("pi"); err != nil {
		t.Fatalf("RestoreAgent(pi) failed: %v", err)
	}
	if got := string(mustReadFile(t, modelsPath)); got != origModels {
		t.Fatalf("expected byte-exact models.json restore:\ngot:\n%s\nwant:\n%s", got, origModels)
	}
	if got := string(mustReadFile(t, settingsPath)); got != origSettings {
		t.Fatalf("expected byte-exact settings.json restore:\ngot:\n%s\nwant:\n%s", got, origSettings)
	}

	// Surgical rollback preserving mid-session edits in BOTH models.json and settings.json
	if err := ApplyAgentWithOptions("pi", applyOpts); err != nil {
		t.Fatal(err)
	}
	editedModels, err := setJSONCPath(mustReadFile(t, modelsPath), map[string]interface{}{
		"baseUrl": "http://127.0.0.1:11434/v1",
		"api":     "openai-completions",
	}, "providers", "my_local")
	if err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(modelsPath, editedModels, 0600)

	editedSettings, err := setJSONCPath(mustReadFile(t, settingsPath), "high", "defaultThinkingLevel")
	if err != nil {
		t.Fatal(err)
	}
	editedSettings, err = setJSONCPath(editedSettings, 2, "editorPadding")
	if err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(settingsPath, editedSettings, 0600)

	if err := RestoreAgent("pi"); err != nil {
		t.Fatalf("surgical RestoreAgent(pi) failed: %v", err)
	}
	var afterModels map[string]interface{}
	if err := unmarshalJSONC(mustReadFile(t, modelsPath), &afterModels); err != nil {
		t.Fatal(err)
	}
	if extractPiProviderMap(afterModels, piProviderKey) != nil {
		t.Fatalf("expected lapwing removed after surgical restore")
	}
	if extractPiProviderMap(afterModels, "anthropic") == nil || extractPiProviderMap(afterModels, "my_local") == nil {
		t.Fatalf("expected pre-existing anthropic and mid-session my_local providers preserved")
	}
	dp, dm = readPiSettingsProviderAndModel(settingsPath)
	if dp != "anthropic" || dm != "claude-sonnet-4" {
		t.Fatalf("expected settings defaultProvider/defaultModel restored, got (%q, %q)", dp, dm)
	}
	var afterSettings map[string]interface{}
	_ = unmarshalJSONC(mustReadFile(t, settingsPath), &afterSettings)
	if afterSettings["defaultThinkingLevel"] != "high" || afterSettings["theme"] != "dark" || afterSettings["editorPadding"] == nil {
		t.Fatalf("expected mid-session settings edits preserved: %+v", afterSettings)
	}

	// Drift protection: if user switches settings.json defaultProvider to an unrelated external provider ("openai"), restore must not overwrite it
	if err := ApplyAgentWithOptions("pi", applyOpts); err != nil {
		t.Fatal(err)
	}
	driftedSettings, _ := setJSONCPath(mustReadFile(t, settingsPath), "openai", "defaultProvider")
	driftedSettings, _ = setJSONCPath(driftedSettings, "gpt-4o", "defaultModel")
	_ = os.WriteFile(settingsPath, driftedSettings, 0600)
	if err := RestoreAgent("pi"); err != nil {
		t.Fatal(err)
	}
	dp, dm = readPiSettingsProviderAndModel(settingsPath)
	if dp != "openai" || dm != "gpt-4o" {
		t.Fatalf("expected drifted external provider preserved on restore, got (%q, %q)", dp, dm)
	}
}

func TestPiDirectProviderProtocolGuardSwitchAndRestore(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("GATEWAY_DATA_DIR", filepath.Join(tmpDir, ".gemini-proxy"))
	t.Setenv("GATEWAY_DISABLE_SHELL_PATH_PROBE", "1")
	t.Setenv("GATEWAY_DISABLE_RUNNING_PROCESS_PROBE", "1")
	t.Setenv("PI_CODING_AGENT_DIR", "")

	for _, pt := range []string{
		"openai_chat", "openai_compatible", "openrouter", "nvidia",
		"openai_responses", "responses",
		"anthropic", "anthropic_messages", "anthropic_compatible",
	} {
		if !IsDirectCompatible("pi", pt) {
			t.Fatalf("expected IsDirectCompatible(pi, %q) = true", pt)
		}
	}
	for _, pt := range []string{"gcp_vertex_ai", "google_ai_studio"} {
		if IsDirectCompatible("pi", pt) {
			t.Fatalf("expected IsDirectCompatible(pi, %q) = false", pt)
		}
	}

	if err := ApplyDirectProvider("pi", DirectProviderOptions{
		ProviderName: "gcp",
		ProviderType: "gcp_vertex_ai",
		APIKey:       "sk-gcp",
	}); err == nil {
		t.Fatalf("expected incompatible gcp_vertex_ai rejected for pi")
	}

	// 1. OpenAI Chat Compatible -> openai-completions
	if err := ApplyDirectProvider("pi", DirectProviderOptions{
		ProviderName: "deepseek",
		ProviderType: "openai_compatible",
		APIKey:       "sk-ds",
		BaseURL:      "https://api.deepseek.com",
		GatewayURL:   "http://127.0.0.1:8399",
		Model:        "deepseek-chat",
		Models:       []string{"deepseek-chat", "deepseek-reasoner"},
	}); err != nil {
		t.Fatalf("ApplyDirectProvider(pi, openai_compatible) failed: %v", err)
	}
	var m map[string]interface{}
	_ = unmarshalJSONC(mustReadFile(t, GetPiModelsConfigPath()), &m)
	dpProv := extractPiProviderMap(m, piDirectProviderKey)
	if dpProv == nil || dpProv["api"] != "openai-completions" || dpProv["baseUrl"] != "https://api.deepseek.com/v1" {
		t.Fatalf("unexpected pi openai_compatible direct_provider: %+v", dpProv)
	}
	dp, dm := readPiSettingsProviderAndModel(GetPiSettingsConfigPath())
	if dp != piDirectProviderKey || dm != "deepseek-chat" {
		t.Fatalf("unexpected pi settings after openai_compatible direct: (%q, %q)", dp, dm)
	}

	// 2. OpenAI Responses -> openai-responses
	if err := ApplyDirectProvider("pi", DirectProviderOptions{
		ProviderName: "openai-resp",
		ProviderType: "openai_responses",
		APIKey:       "sk-resp",
		GatewayURL:   "http://127.0.0.1:8399",
	}); err != nil {
		t.Fatalf("ApplyDirectProvider(pi, openai_responses) failed: %v", err)
	}
	_ = unmarshalJSONC(mustReadFile(t, GetPiModelsConfigPath()), &m)
	dpProv = extractPiProviderMap(m, piDirectProviderKey)
	if dpProv == nil || dpProv["api"] != "openai-responses" || dpProv["baseUrl"] != "https://api.openai.com/v1" {
		t.Fatalf("unexpected pi openai_responses direct_provider: %+v", dpProv)
	}
	if _, dm = readPiSettingsProviderAndModel(GetPiSettingsConfigPath()); dm != "gpt-5.1-codex" {
		t.Fatalf("expected fallback model gpt-5.1-codex, got %q", dm)
	}

	// 3. Anthropic -> anthropic-messages
	if err := ApplyDirectProvider("pi", DirectProviderOptions{
		ProviderName: "anthropic-official",
		ProviderType: "anthropic",
		APIKey:       "sk-ant-pi",
		BaseURL:      "https://api.anthropic.com/v1",
		GatewayURL:   "http://127.0.0.1:8399",
		Model:        "claude-sonnet-4-5",
	}); err != nil {
		t.Fatalf("ApplyDirectProvider(pi, anthropic) failed: %v", err)
	}
	_ = unmarshalJSONC(mustReadFile(t, GetPiModelsConfigPath()), &m)
	dpProv = extractPiProviderMap(m, piDirectProviderKey)
	if dpProv == nil || dpProv["api"] != "anthropic-messages" || dpProv["baseUrl"] != "https://api.anthropic.com" {
		t.Fatalf("unexpected pi anthropic direct_provider: %+v", dpProv)
	}
	ok, _, err := TestAgentWithAuth("pi", "http://127.0.0.1:8399", "")
	if err != nil || !ok {
		t.Fatalf("TestAgentWithAuth direct pi failed: ok=%v err=%v", ok, err)
	}
	ags, _ := ListAgents("http://127.0.0.1:8399")
	for _, ag := range ags {
		if ag.ID == "pi" {
			if ag.ActiveMode != "direct_provider" || ag.ActiveProvider != "anthropic-official" || ag.ActiveModel != "claude-sonnet-4-5" {
				t.Fatalf("unexpected pi direct AgentInfo: %+v", ag)
			}
		}
	}

	// 4. Switch Direct -> Gateway removes direct_provider
	if err := ApplyAgentWithOptions("pi", ApplyOptions{
		GatewayURL:   "http://127.0.0.1:8399",
		DefaultModel: "gemini-4-carbon",
		APIKey:       "sk-gw",
	}); err != nil {
		t.Fatal(err)
	}
	_ = unmarshalJSONC(mustReadFile(t, GetPiModelsConfigPath()), &m)
	if extractPiProviderMap(m, piDirectProviderKey) != nil || extractPiProviderMap(m, piProviderKey) == nil {
		t.Fatalf("expected direct_provider removed and lapwing active")
	}
	if dp, _ = readPiSettingsProviderAndModel(GetPiSettingsConfigPath()); dp != piProviderKey {
		t.Fatalf("expected settings defaultProvider = lapwing, got %q", dp)
	}

	// 5. Restore on clean env removes both models.json and settings.json
	if err := RestoreAgent("pi"); err != nil {
		t.Fatal(err)
	}
	if fileExists(GetPiModelsConfigPath()) || fileExists(GetPiSettingsConfigPath()) {
		t.Fatalf("expected clean-env models.json and settings.json removed on restore")
	}

	// 6. RestoreAllOnQuit + RewireOnStart for pi
	gw1 := "http://127.0.0.1:8399"
	gw2 := "http://127.0.0.1:9455"
	if err := ApplyAgentWithOptions("pi", ApplyOptions{GatewayURL: gw1, DefaultModel: "gemini-4-carbon", APIKey: "k1"}); err != nil {
		t.Fatal(err)
	}
	restored, err := RestoreAllOnQuit(gw1)
	if err != nil || len(restored) != 1 || restored[0] != "pi" {
		t.Fatalf("expected [pi] restored on quit, got %v err=%v", restored, err)
	}
	if fileExists(GetPiModelsConfigPath()) || fileExists(GetPiSettingsConfigPath()) {
		t.Fatalf("expected pi files removed after RestoreAllOnQuit")
	}
	rewired, err := RewireOnStart(ApplyOptions{GatewayURL: gw2, DefaultModel: "gemini-4-carbon", APIKey: "k2"})
	if err != nil || len(rewired) != 1 || rewired[0] != "pi" {
		t.Fatalf("expected [pi] rewired on start, got %v err=%v", rewired, err)
	}
	if !isAgentPointedAtGateway("pi", mustReadFile(t, GetPiModelsConfigPath()), gw2) {
		t.Fatalf("expected pi rewired to %s", gw2)
	}
}

func TestPiRunningDetection(t *testing.T) {
	cases := []struct {
		comm string
		args string
		want string
	}{
		{"pi", "pi", "pi"},
		{"pi", "/opt/homebrew/bin/pi --model gpt-4o", "pi"},
		{"node", "node /usr/local/lib/node_modules/@earendil-works/pi-coding-agent/dist/cli.js", "pi"},
		{"node", "node /usr/local/lib/node_modules/@mariozechner/pi-coding-agent/dist/cli.js", "pi"},
		{"python3", "python3 -m pip install requests", ""},
		{"grep", "grep pi-coding-agent", ""},
		{"sh", "sh -c 'echo pi'", ""},
	}
	for _, tc := range cases {
		if got := matchRunningAgentProcess(tc.comm, tc.args); got != tc.want {
			t.Fatalf("matchRunningAgentProcess(%q, %q) = %q, want %q", tc.comm, tc.args, got, tc.want)
		}
	}
}

func TestAgyGatewayModeTestRewireAndRestore(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)
	t.Setenv("GATEWAY_DATA_DIR", filepath.Join(tmpDir, ".gemini-proxy"))
	t.Setenv("GATEWAY_DISABLE_RUNNING_PROCESS_PROBE", "1")
	t.Setenv("GATEWAY_DISABLE_SHELL_PATH_PROBE", "1")

	const gwSecret = "sk-agy-gw-test"
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/health":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"paused":false}`))
		case "/v1/models":
			if r.Header.Get("Authorization") != "Bearer "+gwSecret {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"gemini-2.5-pro","providers":["gcp"]}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ts.Close()

	if err := ApplyAgentWithOptions("agy", ApplyOptions{
		GatewayURL:   ts.URL,
		DefaultModel: "gemini-2.5-pro",
		APIKey:       gwSecret,
	}); err != nil {
		t.Fatalf("ApplyAgentWithOptions(agy) failed: %v", err)
	}

	ags, err := ListAgents(ts.URL)
	if err != nil {
		t.Fatal(err)
	}
	var agyInfo *model.AgentInfo
	for i := range ags {
		if ags[i].ID == "agy" {
			agyInfo = &ags[i]
			break
		}
	}
	if agyInfo == nil || !agyInfo.SupportsProxy || agyInfo.ActiveMode != "gateway" || agyInfo.Status != "configured" || agyInfo.ActiveBaseURL != ts.URL {
		t.Fatalf("unexpected agy AgentInfo in gateway mode: %+v", agyInfo)
	}

	ok, msg, err := TestAgentWithAuth("agy", ts.URL, gwSecret)
	if err != nil || !ok || !strings.Contains(msg, "gemini-2.5-pro") {
		t.Fatalf("expected TestAgentWithAuth(agy) in gateway mode to pass, got ok=%v msg=%q err=%v", ok, msg, err)
	}

	restored, err := RestoreAllOnQuit(ts.URL)
	if err != nil || len(restored) != 1 || restored[0] != "agy" {
		t.Fatalf("expected [agy] restored on quit, got %v err=%v", restored, err)
	}
	if fileExists(GetAgyConfigPath()) {
		t.Fatalf("expected agy settings.json removed after RestoreAllOnQuit when originally absent")
	}

	gw2 := "http://127.0.0.1:9456"
	rewired, err := RewireOnStart(ApplyOptions{
		GatewayURL:   gw2,
		DefaultModel: "gemini-2.5-pro",
		APIKey:       "sk-rotated",
	})
	if err != nil || len(rewired) != 1 || rewired[0] != "agy" {
		t.Fatalf("expected [agy] rewired on start, got %v err=%v", rewired, err)
	}
	if !isAgentPointedAtGateway("agy", mustReadFile(t, GetAgyConfigPath()), gw2) {
		t.Fatalf("expected agy pointed at %s after RewireOnStart", gw2)
	}
}
