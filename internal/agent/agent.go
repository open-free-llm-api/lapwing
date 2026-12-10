package agent

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/open-free-llm-api/lapwing/internal/model"
	"github.com/pelletier/go-toml/v2"
)

const (
	codexProviderKey             = "lapwing"
	legacyCodexProviderAIGateway = "ai_gateway"
	legacyCodexProvider          = "gemini_proxy"
	codexDirectProviderKey       = "direct_provider"
	opencodeProviderKey          = "lapwing"
	legacyOpencodeProviderKey    = "ai_gateway"
	opencodeDirectProviderKey    = "direct_provider"
	openCodeSchemaURL            = "https://opencode.ai/config.json"
	openclawProviderKey          = "lapwing"
	legacyOpenclawProviderKey    = "ai_gateway"
	openclawDirectProviderKey    = "direct_provider"
	piProviderKey                = "lapwing"
	legacyPiProviderKey          = "ai_gateway"
	piDirectProviderKey          = "direct_provider"

	IntegrationModeProxy      = "proxy"       // Supports local gateway proxying and third-party model routing
	IntegrationModeConfigOnly = "config_only" // Manages official credentials/config only; never injects proxy BaseURL
)

// agentMu serializes all reads and writes of agent configs, backups, and state files.
var agentMu sync.Mutex

// ApplyOptions configures local gateway takeover for proxy-capable agents.
type ApplyOptions struct {
	GatewayURL   string
	DefaultModel string
	APIKey       string
	Models       []string
}

// ConfigOnlyOptions configures official credentials and settings for config-only agents (never a proxy BaseURL).
type ConfigOnlyOptions struct {
	AuthMode      string `json:"auth_mode"`      // "gemini-api-key" | "oauth-personal" | "vertex-ai"
	APIKey        string `json:"api_key"`        // Official GEMINI_API_KEY / GOOGLE_API_KEY
	Model         string `json:"model"`          // Official model name
	GoogleProject string `json:"google_project"` // Optional GOOGLE_CLOUD_PROJECT for Vertex AI
	GoogleRegion  string `json:"google_region"`  // Optional GOOGLE_CLOUD_LOCATION for Vertex AI
}

// ConfigOnlyInspect summarizes the current credential/config state of a config-only agent.
type ConfigOnlyInspect struct {
	AgentID       string `json:"agent_id"`
	ConfigPath    string `json:"config_path"`
	EnvPath       string `json:"env_path"`
	AuthMode      string `json:"auth_mode"`
	MaskedAPIKey  string `json:"masked_api_key"`
	HasAPIKey     bool   `json:"has_api_key"`
	HasOAuthCreds bool   `json:"has_oauth_creds"`
	Model         string `json:"model"`
	GoogleProject string `json:"google_project"`
	GoogleRegion  string `json:"google_region"`
}

type fileSnapshot struct {
	Path    string      `json:"path"`
	Existed bool        `json:"existed"`
	Mode    os.FileMode `json:"mode,omitempty"`
	Content []byte      `json:"content,omitempty"`
}

type stashedField struct {
	Existed bool            `json:"existed"`
	RawJSON json.RawMessage `json:"raw_json,omitempty"`
	StrVal  string          `json:"str_val,omitempty"`
}

type agentSnapshot struct {
	AgentID                     string                  `json:"agent_id"`
	CreatedAt                   int64                   `json:"created_at"`
	TakenOverWithoutPriorBackup bool                    `json:"taken_over_without_prior_backup,omitempty"`
	LastContractKey             string                  `json:"last_contract_key,omitempty"`
	LastAppliedFields           map[string]string       `json:"last_applied_fields,omitempty"`
	LastAppliedHash             string                  `json:"last_applied_hash,omitempty"`
	TargetUserModified          bool                    `json:"target_user_modified,omitempty"`
	ExtraAppliedHashes          map[string]string       `json:"extra_applied_hashes,omitempty"`
	ExtraUserModified           map[string]bool         `json:"extra_user_modified,omitempty"`
	OnboardedByGateway          bool                    `json:"onboarded_by_gateway,omitempty"`
	FieldStash                  map[string]stashedField `json:"field_stash,omitempty"`
	Target                      fileSnapshot            `json:"target"`
	Extras                      []fileSnapshot          `json:"extras,omitempty"`
}

type quitRestoredEntry struct {
	AgentID     string `json:"agent_id"`
	ActiveModel string `json:"active_model,omitempty"`
}

type quitRestoredState struct {
	SavedAt int64               `json:"saved_at"`
	Agents  []quitRestoredEntry `json:"agents"`
}

// IsConfigOnlyAgent reports whether the agent only supports credential management and forbids gateway proxying.
func IsConfigOnlyAgent(agentID string) bool {
	return false
}

func normalizeAgentID(agentID string) string {
	id := strings.ToLower(strings.TrimSpace(agentID))
	switch id {
	case "agy", "antigravity", "antigravity-cli":
		return "agy"
	case "claudecode", "claude-code":
		return "claude"
	case "open-code":
		return "opencode"
	case "openclaw", "open-claw":
		return "openclaw"
	case "hermes", "hermes-agent":
		return "hermes"
	case "pi", "pi-agent", "pi-coding-agent", "pi_agent":
		return "pi"
	default:
		return id
	}
}

func getHomeDir() string {
	// Prefer USERPROFILE / os.UserHomeDir on Windows to avoid Git Bash/MSYS2 POSIX HOME=/c/Users/... paths.
	if runtime.GOOS == "windows" {
		if h := strings.TrimSpace(os.Getenv("USERPROFILE")); h != "" {
			return h
		}
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			return home
		}
	}
	if h := strings.TrimSpace(os.Getenv("HOME")); h != "" {
		return h
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return home
}

// getGatewayPrivateDir returns the gateway's isolated data directory (~/.lapwing) to avoid polluting agent config dirs.
func getGatewayPrivateDir() string {
	for _, envKey := range []string{"GATEWAY_HOME", "GATEWAY_DATA_DIR"} {
		if custom := os.Getenv(envKey); custom != "" {
			_ = os.MkdirAll(custom, 0700)
			_ = os.Chmod(custom, 0700)
			return custom
		}
	}
	dir := filepath.Join(getHomeDir(), ".lapwing")
	_ = os.MkdirAll(dir, 0700)
	_ = os.Chmod(dir, 0700)
	return dir
}

func centralBackupPathFor(agentID string) string {
	dir := filepath.Join(getGatewayPrivateDir(), "agent_backups")
	_ = os.MkdirAll(dir, 0700)
	_ = os.Chmod(dir, 0700)
	return filepath.Join(dir, normalizeAgentID(agentID)+".json")
}

func quitStatePath() string {
	dir := filepath.Join(getGatewayPrivateDir(), "agent_backups")
	_ = os.MkdirAll(dir, 0700)
	_ = os.Chmod(dir, 0700)
	return filepath.Join(dir, "quit_restored.json")
}

var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

func splitUTF8BOM(data []byte) ([]byte, bool) {
	if bytes.HasPrefix(data, utf8BOM) {
		return data[len(utf8BOM):], true
	}
	return data, false
}

func prependBOMIfNeeded(data []byte, hasBOM bool) []byte {
	if !hasBOM || bytes.HasPrefix(data, utf8BOM) {
		return data
	}
	out := make([]byte, 0, len(utf8BOM)+len(data))
	out = append(out, utf8BOM...)
	out = append(out, data...)
	return out
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func computeApplyContractKey(agentID, gatewayURL, defaultModel, bearerToken string, models []string) string {
	sorted := make([]string, len(models))
	copy(sorted, models)
	sort.Strings(sorted)
	raw := fmt.Sprintf("%s|%s|%s|%s|%s", agentID, gatewayURL, defaultModel, bearerToken, strings.Join(sorted, ","))
	return sha256Hex([]byte(raw))
}

// stripJSONC removes // and /* */ comments and trailing commas outside string literals.
func stripJSONC(src []byte) []byte {
	noComments := make([]byte, 0, len(src))
	inString := false
	escaped := false

	for i := 0; i < len(src); i++ {
		ch := src[i]
		if inString {
			noComments = append(noComments, ch)
			if escaped {
				escaped = false
			} else if ch == '\\' {
				escaped = true
			} else if ch == '"' {
				inString = false
			}
			continue
		}
		if ch == '"' {
			inString = true
			noComments = append(noComments, ch)
			continue
		}
		if ch == '/' && i+1 < len(src) {
			if src[i+1] == '/' {
				i += 2
				for i < len(src) && src[i] != '\n' {
					i++
				}
				if i < len(src) && src[i] == '\n' {
					noComments = append(noComments, '\n')
				}
				continue
			}
			if src[i+1] == '*' {
				end := bytes.Index(src[i+2:], []byte("*/"))
				if end == -1 {
					noComments = append(noComments, src[i:]...)
					break
				}
				for _, b := range src[i+2 : i+2+end] {
					if b == '\n' {
						noComments = append(noComments, '\n')
					}
				}
				i = i + 2 + end + 1
				continue
			}
		}
		noComments = append(noComments, ch)
	}

	out := make([]byte, 0, len(noComments))
	inString = false
	escaped = false
	for i := 0; i < len(noComments); i++ {
		ch := noComments[i]
		if inString {
			out = append(out, ch)
			if escaped {
				escaped = false
			} else if ch == '\\' {
				escaped = true
			} else if ch == '"' {
				inString = false
			}
			continue
		}
		if ch == '"' {
			inString = true
			out = append(out, ch)
			continue
		}
		if ch == ',' {
			j := i + 1
			for j < len(noComments) && (noComments[j] == ' ' || noComments[j] == '\t' || noComments[j] == '\r' || noComments[j] == '\n') {
				j++
			}
			if j < len(noComments) && (noComments[j] == '}' || noComments[j] == ']') {
				continue
			}
		}
		out = append(out, ch)
	}
	return out
}

func unmarshalJSONC(raw []byte, v interface{}) error {
	body, _ := splitUTF8BOM(raw)
	if err := json.Unmarshal(body, v); err == nil {
		return nil
	}
	return json.Unmarshal(stripJSONC(body), v)
}

func resolveWritableTargetPath(path string) string {
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		return path
	}
	if resolved, evalErr := filepath.EvalSymlinks(path); evalErr == nil {
		return resolved
	}
	cur := path
	for depth := 0; depth < 16; depth++ {
		fi, lerr := os.Lstat(cur)
		if lerr != nil || fi.Mode()&os.ModeSymlink == 0 {
			break
		}
		linkTarget, linkErr := os.Readlink(cur)
		if linkErr != nil || linkTarget == "" {
			break
		}
		if !filepath.IsAbs(linkTarget) {
			linkTarget = filepath.Join(filepath.Dir(cur), linkTarget)
		}
		cur = filepath.Clean(linkTarget)
	}
	return cur
}

func legacySnapshotPathFor(configPath string) string {
	return configPath + ".gemini-proxy-snapshot.json"
}

func hasGatewayBackup(agentID, configPath string) bool {
	return fileExists(centralBackupPathFor(agentID)) ||
		fileExists(configPath+".bak") ||
		fileExists(legacySnapshotPathFor(configPath))
}

func loadExistingSnapshotLocked(agentID string) (*agentSnapshot, bool) {
	raw, err := os.ReadFile(centralBackupPathFor(agentID))
	if err != nil {
		return nil, false
	}
	var snap agentSnapshot
	if json.Unmarshal(raw, &snap) != nil {
		return nil, false
	}
	return &snap, true
}

// writeFileAtomic writes data via a temp file + sync + rename in the target's directory.
// Skips writes when disk content is identical (avoiding spurious CLI file-watcher triggers),
// follows symlinks to preserve user dotfiles links, and retries on Windows transient locks.
func writeFileAtomic(path string, data []byte, defaultPerm os.FileMode) error {
	targetPath := resolveWritableTargetPath(path)
	dir := filepath.Dir(targetPath)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	perm := defaultPerm
	if info, err := os.Stat(targetPath); err == nil && !info.IsDir() {
		perm = info.Mode().Perm()
		if existing, rErr := os.ReadFile(targetPath); rErr == nil && bytes.Equal(existing, data) {
			return nil
		}
	}
	if runtime.GOOS == "windows" {
		perm |= 0200
	}

	tmpFile, err := os.CreateTemp(dir, ".gw-tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmpFile.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmpFile.Write(data); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if err := tmpFile.Sync(); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if err := tmpFile.Close(); err != nil {
		return err
	}
	_ = os.Chmod(tmpPath, perm)

	if err := renameFileCrossPlatform(tmpPath, targetPath, data, perm); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func renameFileCrossPlatform(tmpPath, targetPath string, fallbackData []byte, perm os.FileMode) error {
	if err := os.Rename(tmpPath, targetPath); err == nil {
		return nil
	} else if runtime.GOOS != "windows" {
		return err
	}

	// On Windows, clear read-only attribute and retry briefly in case of AV/editor locks.
	_ = os.Chmod(targetPath, 0600)
	var lastErr error
	for attempt := 1; attempt <= 4; attempt++ {
		time.Sleep(time.Duration(attempt*25) * time.Millisecond)
		if err := os.Rename(tmpPath, targetPath); err == nil {
			return nil
		} else {
			lastErr = err
		}
	}
	// Fallback for reparse points / cross-volume rename failures on Windows.
	if wErr := os.WriteFile(targetPath, fallbackData, perm); wErr == nil {
		_ = os.Remove(tmpPath)
		return nil
	}
	return lastErr
}

func removeFileCrossPlatform(path string) error {
	err := os.Remove(path)
	if err == nil || os.IsNotExist(err) {
		return nil
	}
	if runtime.GOOS == "windows" {
		_ = os.Chmod(path, 0600)
		for attempt := 1; attempt <= 3; attempt++ {
			time.Sleep(time.Duration(attempt*20) * time.Millisecond)
			if rErr := os.Remove(path); rErr == nil || os.IsNotExist(rErr) {
				return nil
			} else {
				err = rErr
			}
		}
	}
	return err
}

func removeFilePreservingSymlink(path string) error {
	if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 {
		resolved := resolveWritableTargetPath(path)
		if resolved != path && fileExists(resolved) {
			return removeFileCrossPlatform(resolved)
		}
		return nil
	}
	if fileExists(path) {
		return removeFileCrossPlatform(path)
	}
	return nil
}

func captureFileSnapshot(p string) fileSnapshot {
	info, err := os.Stat(p)
	if err == nil && !info.IsDir() {
		if b, readErr := os.ReadFile(p); readErr == nil {
			return fileSnapshot{
				Path:    p,
				Existed: true,
				Mode:    info.Mode().Perm(),
				Content: b,
			}
		}
	}
	return fileSnapshot{Path: p, Existed: false}
}

func restoreFileSnapshot(fs fileSnapshot) error {
	if fs.Path == "" {
		return nil
	}
	if fs.Existed {
		perm := fs.Mode
		if perm == 0 {
			perm = 0644
		}
		return writeFileAtomic(fs.Path, fs.Content, perm)
	}
	return removeFilePreservingSymlink(fs.Path)
}

// claudeManagedEnvKeys are env vars stashed and managed during Claude Code takeover, including cloud-override flags.
var claudeManagedEnvKeys = []string{
	"ANTHROPIC_BASE_URL",
	"ANTHROPIC_AUTH_TOKEN",
	"ANTHROPIC_API_KEY",
	"ANTHROPIC_MODEL",
	"ANTHROPIC_SMALL_FAST_MODEL",
	"ANTHROPIC_DEFAULT_SONNET_MODEL",
	"ANTHROPIC_DEFAULT_OPUS_MODEL",
	"ANTHROPIC_DEFAULT_HAIKU_MODEL",
	"CLAUDE_CODE_USE_BEDROCK",
	"CLAUDE_CODE_USE_VERTEX",
	"CLAUDE_CODE_USE_FOUNDRY",
	"ANTHROPIC_BEDROCK_BASE_URL",
	"ANTHROPIC_VERTEX_BASE_URL",
	"ANTHROPIC_FOUNDRY_BASE_URL",
	"ANTHROPIC_VERTEX_PROJECT_ID",
	"CLOUD_ML_REGION",
	"GOOGLE_APPLICATION_CREDENTIALS",
}

// agyManagedEnvKeys are env vars stashed and cleaned when managing Antigravity CLI (agy).
var agyManagedEnvKeys = []string{
	"GEMINI_API_KEY",
	"GOOGLE_API_KEY",
	"GOOGLE_GENAI_USE_VERTEXAI",
	"GOOGLE_CLOUD_PROJECT",
	"GOOGLE_CLOUD_LOCATION",
	"GOOGLE_APPLICATION_CREDENTIALS",
	"GOOGLE_GEMINI_BASE_URL",
	"GEMINI_BASE_URL",
	"GOOGLE_VERTEX_BASE_URL",
}

func stashJSONValue(stash map[string]stashedField, key string, m map[string]interface{}, mapKey string) {
	if m == nil {
		stash[key] = stashedField{Existed: false}
		return
	}
	val, exists := m[mapKey]
	if !exists {
		stash[key] = stashedField{Existed: false}
		return
	}
	raw, _ := json.Marshal(val)
	stash[key] = stashedField{Existed: true, RawJSON: raw}
}

func buildInitialFieldStash(agentID string, target fileSnapshot) map[string]stashedField {
	stash := make(map[string]stashedField)
	switch agentID {
	case "codex":
		keys := []string{"model", "model_provider", "model_catalog_json", "openai_base_url"}
		if !target.Existed || len(target.Content) == 0 {
			for _, k := range keys {
				stash[k] = stashedField{Existed: false}
			}
			return stash
		}
		body, _ := splitUTF8BOM(target.Content)
		content := string(body)
		for _, k := range keys {
			val, ok := extractTopLevelTomlStringWithPresence(content, k)
			stash[k] = stashedField{Existed: ok, StrVal: val}
		}
	case "claude":
		var cfgMap map[string]interface{}
		if target.Existed && len(bytes.TrimSpace(target.Content)) > 0 {
			_ = unmarshalJSONC(target.Content, &cfgMap)
		}
		stashJSONValue(stash, "model", cfgMap, "model")
		var envMap map[string]interface{}
		if cfgMap != nil {
			if em, ok := cfgMap["env"].(map[string]interface{}); ok {
				envMap = em
				stash["has_env_object"] = stashedField{Existed: true}
			}
		}
		for _, k := range claudeManagedEnvKeys {
			stashJSONValue(stash, "env."+k, envMap, k)
		}
	case "opencode":
		var cfgMap map[string]interface{}
		if target.Existed && len(bytes.TrimSpace(target.Content)) > 0 {
			_ = unmarshalJSONC(target.Content, &cfgMap)
		}
		for _, k := range []string{"$schema", "model", "baseURL", "apiKey"} {
			stashJSONValue(stash, k, cfgMap, k)
		}
		var provMap map[string]interface{}
		if cfgMap != nil {
			if pm, ok := cfgMap["provider"].(map[string]interface{}); ok {
				provMap = pm
				stash["has_provider_object"] = stashedField{Existed: true}
			}
		}
		stashJSONValue(stash, "provider."+opencodeProviderKey, provMap, opencodeProviderKey)
		stashJSONValue(stash, "provider."+legacyOpencodeProviderKey, provMap, legacyOpencodeProviderKey)
		stashJSONValue(stash, "provider."+opencodeDirectProviderKey, provMap, opencodeDirectProviderKey)
	case "agy":
		var cfgMap map[string]interface{}
		if target.Existed && len(bytes.TrimSpace(target.Content)) > 0 {
			_ = unmarshalJSONC(target.Content, &cfgMap)
		}
		stashJSONValue(stash, "model", cfgMap, "model")
		stashJSONValue(stash, "modelProvider", cfgMap, "modelProvider")
		stashJSONValue(stash, "baseUrl", cfgMap, "baseUrl")
		var envMap map[string]interface{}
		if cfgMap != nil {
			if em, ok := cfgMap["env"].(map[string]interface{}); ok {
				envMap = em
				stash["has_env_object"] = stashedField{Existed: true}
			}
		}
		for _, k := range agyManagedEnvKeys {
			stashJSONValue(stash, "env."+k, envMap, k)
		}
	case "openclaw":
		var cfgMap map[string]interface{}
		if target.Existed && len(bytes.TrimSpace(target.Content)) > 0 {
			_ = unmarshalJSONC(target.Content, &cfgMap)
		}
		var agentsDefaultsModelMap map[string]interface{}
		if cfgMap != nil {
			if am, ok := cfgMap["agents"].(map[string]interface{}); ok {
				stash["has_agents_object"] = stashedField{Existed: true}
				if dm, ok := am["defaults"].(map[string]interface{}); ok {
					stash["has_agents_defaults_object"] = stashedField{Existed: true}
					if mm, ok := dm["model"].(map[string]interface{}); ok {
						stash["has_agents_defaults_model_object"] = stashedField{Existed: true}
						agentsDefaultsModelMap = mm
					}
				}
			}
		}
		stashJSONValue(stash, "agents.defaults.model.primary", agentsDefaultsModelMap, "primary")

		var modelsMap map[string]interface{}
		var providersMap map[string]interface{}
		if cfgMap != nil {
			if mm, ok := cfgMap["models"].(map[string]interface{}); ok {
				modelsMap = mm
				stash["has_models_object"] = stashedField{Existed: true}
				if pm, ok := mm["providers"].(map[string]interface{}); ok {
					providersMap = pm
					stash["has_models_providers_object"] = stashedField{Existed: true}
				}
			}
		}
		stashJSONValue(stash, "models.mode", modelsMap, "mode")
		stashJSONValue(stash, "models.providers."+openclawProviderKey, providersMap, openclawProviderKey)
		stashJSONValue(stash, "models.providers."+legacyOpenclawProviderKey, providersMap, legacyOpenclawProviderKey)
		stashJSONValue(stash, "models.providers."+openclawDirectProviderKey, providersMap, openclawDirectProviderKey)
	case "hermes":
		keys := []string{"default", "provider", "base_url", "api_mode"}
		if !target.Existed || len(bytes.TrimSpace(target.Content)) == 0 {
			stash["has_model_section"] = stashedField{Existed: false}
			stash["model_was_scalar"] = stashedField{Existed: false}
			for _, k := range keys {
				stash["model."+k] = stashedField{Existed: false}
			}
			return stash
		}
		parsed, err := parseHermesModelYAML(target.Content)
		if err != nil {
			stash["has_model_section"] = stashedField{Existed: false}
			stash["model_was_scalar"] = stashedField{Existed: false}
			for _, k := range keys {
				stash["model."+k] = stashedField{Existed: false}
			}
			return stash
		}
		stash["has_model_section"] = stashedField{Existed: parsed.HasModelSection}
		stash["model_was_scalar"] = stashedField{Existed: parsed.IsScalar, StrVal: parsed.ScalarValue}
		stash["model.default"] = stashedField{Existed: parsed.HasDefault, StrVal: parsed.Default}
		stash["model.provider"] = stashedField{Existed: parsed.HasProvider, StrVal: parsed.Provider}
		stash["model.base_url"] = stashedField{Existed: parsed.HasBaseURL, StrVal: parsed.BaseURL}
		stash["model.api_mode"] = stashedField{Existed: parsed.HasAPIMode, StrVal: parsed.APIMode}
	case "pi":
		var cfgMap map[string]interface{}
		if target.Existed && len(bytes.TrimSpace(target.Content)) > 0 {
			_ = unmarshalJSONC(target.Content, &cfgMap)
		}
		var provsMap map[string]interface{}
		if cfgMap != nil {
			if pm, ok := cfgMap["providers"].(map[string]interface{}); ok {
				provsMap = pm
				stash["has_providers_object"] = stashedField{Existed: true}
			}
		}
		stashJSONValue(stash, "providers."+piProviderKey, provsMap, piProviderKey)
		stashJSONValue(stash, "providers."+legacyPiProviderKey, provsMap, legacyPiProviderKey)
		stashJSONValue(stash, "providers."+piDirectProviderKey, provsMap, piDirectProviderKey)

		settingsPath := GetPiSettingsConfigPath()
		var settingsMap map[string]interface{}
		if fileExists(settingsPath) {
			stash["settings.existed"] = stashedField{Existed: true}
			if rawSettings, err := os.ReadFile(settingsPath); err == nil && len(bytes.TrimSpace(rawSettings)) > 0 {
				_ = unmarshalJSONC(rawSettings, &settingsMap)
			}
		} else {
			stash["settings.existed"] = stashedField{Existed: false}
		}
		stashJSONValue(stash, "settings.defaultProvider", settingsMap, "defaultProvider")
		stashJSONValue(stash, "settings.defaultModel", settingsMap, "defaultModel")
	}
	return stash
}

func updateSnapshotAppliedState(agentID string, contractKey string, appliedFields map[string]string, onboardedByGW *bool, preTargetHash string, targetBytes []byte, preExtraHashes, extraHashes map[string]string) {
	centralFile := centralBackupPathFor(agentID)
	rawSnap, err := os.ReadFile(centralFile)
	if err != nil {
		return
	}
	var snap agentSnapshot
	if json.Unmarshal(rawSnap, &snap) != nil {
		return
	}
	if preTargetHash != "" && snap.LastAppliedHash != "" && preTargetHash != snap.LastAppliedHash {
		snap.TargetUserModified = true
	}
	if targetBytes != nil {
		snap.LastAppliedHash = sha256Hex(targetBytes)
	}
	if contractKey == "-" {
		snap.LastContractKey = ""
	} else if contractKey != "" {
		snap.LastContractKey = contractKey
	}
	if len(appliedFields) > 0 {
		if snap.LastAppliedFields == nil {
			snap.LastAppliedFields = make(map[string]string, len(appliedFields))
		}
		for k, v := range appliedFields {
			if v == "" {
				delete(snap.LastAppliedFields, k)
			} else {
				snap.LastAppliedFields[k] = v
			}
		}
	}
	if onboardedByGW != nil && *onboardedByGW {
		snap.OnboardedByGateway = true
	}
	if len(extraHashes) > 0 {
		if snap.ExtraAppliedHashes == nil {
			snap.ExtraAppliedHashes = make(map[string]string, len(extraHashes))
		}
		for k, v := range extraHashes {
			if prevHash, hadPrev := snap.ExtraAppliedHashes[k]; hadPrev && prevHash != "" && preExtraHashes[k] != "" && preExtraHashes[k] != prevHash {
				if snap.ExtraUserModified == nil {
					snap.ExtraUserModified = make(map[string]bool)
				}
				snap.ExtraUserModified[k] = true
			}
			snap.ExtraAppliedHashes[k] = v
		}
	}
	if b, mErr := json.MarshalIndent(snap, "", "  "); mErr == nil {
		_ = writeFileAtomic(centralFile, b, 0600)
	}
}

// sameURLHostPort compares host and port of two URLs, treating loopback aliases as equivalent.
func sameURLHostPort(rawCandidate, gatewayURL string) bool {
	cand := strings.TrimSpace(rawCandidate)
	if cand == "" {
		return false
	}
	gw := strings.TrimRight(strings.TrimSpace(gatewayURL), "/")
	if gw == "" {
		gw = "http://127.0.0.1:8399"
	}
	uCand, err1 := url.Parse(cand)
	uGW, err2 := url.Parse(gw)
	if err1 != nil || err2 != nil || uCand.Host == "" || uGW.Host == "" {
		return strings.TrimRight(cand, "/") == gw || strings.TrimRight(cand, "/") == gw+"/v1"
	}
	candPort := uCand.Port()
	gwPort := uGW.Port()
	if candPort == "" {
		if uCand.Scheme == "https" {
			candPort = "443"
		} else {
			candPort = "80"
		}
	}
	if gwPort == "" {
		if uGW.Scheme == "https" {
			gwPort = "443"
		} else {
			gwPort = "80"
		}
	}
	if candPort != gwPort {
		return false
	}
	normHost := func(h string) string {
		h = strings.ToLower(strings.TrimSpace(h))
		if h == "localhost" || h == "127.0.0.1" || h == "::1" || h == "[::1]" {
			return "loopback"
		}
		return h
	}
	return normHost(uCand.Hostname()) == normHost(uGW.Hostname())
}

// isAgentPointedAtGateway parses the agent config to check whether it currently targets gatewayURL.
func isAgentPointedAtGateway(agentID string, raw []byte, gatewayURL string) bool {
	body, _ := splitUTF8BOM(raw)
	if len(bytes.TrimSpace(body)) == 0 {
		return false
	}
	switch agentID {
	case "codex":
		var parsed map[string]interface{}
		if toml.Unmarshal(body, &parsed) == nil && parsed != nil {
			mp, _ := parsed["model_provider"].(string)
			if mp == codexProviderKey || mp == legacyCodexProviderAIGateway || mp == legacyCodexProvider {
				if provs, ok := parsed["model_providers"].(map[string]interface{}); ok {
					if gwMap, ok := provs[mp].(map[string]interface{}); ok {
						if bu, _ := gwMap["base_url"].(string); sameURLHostPort(bu, gatewayURL) {
							return true
						}
					}
				}
			}
			if obu, _ := parsed["openai_base_url"].(string); sameURLHostPort(obu, gatewayURL) {
				return true
			}
			return false
		}
		// Fallback to lexical top-level scan when TOML has non-standard syntax.
		mp := extractTopLevelTomlString(string(body), "model_provider")
		return (mp == codexProviderKey || mp == legacyCodexProviderAIGateway || mp == legacyCodexProvider) && matchesGatewayURL(string(body), gatewayURL)

	case "claude":
		var m map[string]interface{}
		if unmarshalJSONC(body, &m) == nil && m != nil {
			if envMap, ok := m["env"].(map[string]interface{}); ok {
				if hasClaudeCloudOverride(envMap) {
					return false
				}
				if bu, _ := envMap["ANTHROPIC_BASE_URL"].(string); sameURLHostPort(bu, gatewayURL) {
					return true
				}
			}
		}
		return false

	case "opencode":
		var m map[string]interface{}
		if unmarshalJSONC(body, &m) == nil && m != nil {
			mod, _ := m["model"].(string)
			mod = strings.TrimSpace(mod)
			if strings.HasPrefix(mod, opencodeProviderKey+"/") || strings.HasPrefix(mod, legacyOpencodeProviderKey+"/") {
				if provMap, ok := m["provider"].(map[string]interface{}); ok {
					for _, pk := range []string{opencodeProviderKey, legacyOpencodeProviderKey} {
						if gwProv, ok := provMap[pk].(map[string]interface{}); ok {
							if opts, ok := gwProv["options"].(map[string]interface{}); ok {
								if bu, _ := opts["baseURL"].(string); sameURLHostPort(bu, gatewayURL) {
									return true
								}
							}
						}
					}
				}
			}
			if legacyBase, _ := m["baseURL"].(string); sameURLHostPort(legacyBase, gatewayURL) && !strings.HasPrefix(mod, opencodeDirectProviderKey+"/") {
				return true
			}
		}
		return false

	case "openclaw":
		var m map[string]interface{}
		if unmarshalJSONC(body, &m) == nil && m != nil {
			primary := extractOpenClawPrimaryModel(m)
			if strings.HasPrefix(primary, openclawProviderKey+"/") || strings.HasPrefix(primary, legacyOpenclawProviderKey+"/") {
				for _, pk := range []string{openclawProviderKey, legacyOpenclawProviderKey} {
					if gwProv := extractOpenClawProviderMap(m, pk); gwProv != nil {
						if bu, _ := gwProv["baseUrl"].(string); sameURLHostPort(bu, gatewayURL) {
							return true
						}
					}
				}
			}
		}
		return false

	case "hermes":
		parsed, err := parseHermesModelYAML(body)
		if err != nil {
			return false
		}
		return parsed.Provider == "custom" && sameURLHostPort(parsed.BaseURL, gatewayURL)

	case "pi":
		var m map[string]interface{}
		if unmarshalJSONC(body, &m) == nil && m != nil {
			for _, pk := range []string{piProviderKey, legacyPiProviderKey} {
				if gwProv := extractPiProviderMap(m, pk); gwProv != nil {
					if bu, _ := gwProv["baseUrl"].(string); sameURLHostPort(bu, gatewayURL) {
						dp, _ := readPiSettingsProviderAndModel(GetPiSettingsConfigPath())
						if dp != "" && dp != pk {
							return false
						}
						return true
					}
				}
			}
		}
		return false

	case "agy":
		var m map[string]interface{}
		if unmarshalJSONC(body, &m) == nil && m != nil {
			mp, _ := m["modelProvider"].(string)
			if !strings.EqualFold(strings.TrimSpace(mp), "gemini") {
				return false
			}
			if envMap, ok := m["env"].(map[string]interface{}); ok {
				if isTruthyEnvFlag(envMap, "GOOGLE_GENAI_USE_VERTEXAI") {
					return false
				}
				if bu := jsonEnvString(envMap, "GOOGLE_GEMINI_BASE_URL"); sameURLHostPort(bu, gatewayURL) {
					return true
				}
			}
		}
		return false
	}
	return false
}

// isAlreadyGatewayManaged detects existing gateway-injected config so a missing snapshot never backs up proxy state as original.
func isAlreadyGatewayManaged(agentID string, raw []byte, gatewayURL string) bool {
	if isAgentPointedAtGateway(agentID, raw, gatewayURL) {
		return true
	}
	body, _ := splitUTF8BOM(raw)
	if len(body) == 0 {
		return false
	}
	content := string(body)
	switch agentID {
	case "codex":
		mp := extractTopLevelTomlString(content, "model_provider")
		return mp == codexProviderKey || mp == legacyCodexProviderAIGateway || mp == legacyCodexProvider ||
			strings.Contains(content, "[model_providers."+codexProviderKey+"]") ||
			strings.Contains(content, "[model_providers."+legacyCodexProviderAIGateway+"]") ||
			strings.Contains(content, "[model_providers."+legacyCodexProvider+"]")
	case "claude":
		var m map[string]interface{}
		if unmarshalJSONC(body, &m) == nil {
			if envMap, ok := m["env"].(map[string]interface{}); ok {
				if tok, _ := envMap["ANTHROPIC_AUTH_TOKEN"].(string); tok == "PROXY_MANAGED" {
					return true
				}
			}
		}
	case "opencode":
		var m map[string]interface{}
		if unmarshalJSONC(body, &m) == nil && m != nil {
			mod, _ := m["model"].(string)
			mod = strings.TrimSpace(mod)
			if strings.HasPrefix(mod, opencodeDirectProviderKey+"/") {
				return false
			}
			if strings.HasPrefix(mod, opencodeProviderKey+"/") || strings.HasPrefix(mod, legacyOpencodeProviderKey+"/") {
				return true
			}
			if mod == "" {
				if provMap, ok := m["provider"].(map[string]interface{}); ok {
					if _, exists := provMap[opencodeProviderKey]; exists {
						return true
					}
					if _, exists := provMap[legacyOpencodeProviderKey]; exists {
						return true
					}
				}
			}
		}
	case "openclaw":
		var m map[string]interface{}
		if unmarshalJSONC(body, &m) == nil && m != nil {
			primary := extractOpenClawPrimaryModel(m)
			if strings.HasPrefix(primary, openclawDirectProviderKey+"/") {
				return false
			}
			if strings.HasPrefix(primary, openclawProviderKey+"/") || strings.HasPrefix(primary, legacyOpenclawProviderKey+"/") {
				return true
			}
			if primary == "" && (extractOpenClawProviderMap(m, openclawProviderKey) != nil || extractOpenClawProviderMap(m, legacyOpenclawProviderKey) != nil) {
				return true
			}
		}
	case "hermes":
		if parsed, err := parseHermesModelYAML(body); err == nil && parsed.Provider == "custom" && parsed.BaseURL != "" {
			if u, uErr := url.Parse(strings.TrimSpace(parsed.BaseURL)); uErr == nil {
				h := strings.ToLower(u.Hostname())
				if h == "127.0.0.1" || h == "localhost" || h == "::1" {
					if rawEnv, rErr := os.ReadFile(GetHermesEnvPath()); rErr == nil {
						if parseDotEnvMap(rawEnv)["OPENAI_API_KEY"] == "PROXY_MANAGED" {
							return true
						}
					}
				}
			}
		}
	case "pi":
		var m map[string]interface{}
		if unmarshalJSONC(body, &m) == nil && m != nil {
			if extractPiProviderMap(m, piProviderKey) != nil || extractPiProviderMap(m, legacyPiProviderKey) != nil {
				dp, _ := readPiSettingsProviderAndModel(GetPiSettingsConfigPath())
				if dp == "" || dp == piProviderKey || dp == legacyPiProviderKey {
					return true
				}
			}
		}
	case "agy":
		var m map[string]interface{}
		if unmarshalJSONC(body, &m) == nil && m != nil {
			mp, _ := m["modelProvider"].(string)
			if strings.EqualFold(strings.TrimSpace(mp), "gemini") {
				if envMap, ok := m["env"].(map[string]interface{}); ok && !isTruthyEnvFlag(envMap, "GOOGLE_GENAI_USE_VERTEXAI") {
					if tok := jsonEnvString(envMap, "GEMINI_API_KEY"); tok == "gateway-local" || tok == "PROXY_MANAGED" {
						return true
					}
					if bu := jsonEnvString(envMap, "GOOGLE_GEMINI_BASE_URL"); bu != "" && isLoopbackBaseURL(bu) {
						return true
					}
				}
			}
		}
	}
	return false
}

func appendMissingExtraSnapshots(snap *agentSnapshot, extraPaths []string) {
	seen := make(map[string]bool, len(snap.Extras))
	for _, ex := range snap.Extras {
		if ex.Path != "" {
			seen[filepath.Clean(ex.Path)] = true
		}
	}
	for _, ep := range extraPaths {
		if ep == "" {
			continue
		}
		clean := filepath.Clean(ep)
		if !seen[clean] {
			seen[clean] = true
			snap.Extras = append(snap.Extras, captureFileSnapshot(ep))
		}
	}
}

// archivePristineFileLocked stores an immutable pre-takeover copy in live-first-write/,
// deduplicated by content hash with at most 5 retained archives per (agentID, baseName). Never deleted by RestoreAgent.
func archivePristineFileLocked(agentID, targetPath string) {
	if targetPath == "" || !fileExists(targetPath) {
		return
	}
	content, err := os.ReadFile(targetPath)
	if err != nil {
		return
	}
	archivePristineBytesLocked(agentID, targetPath, content)
}

func archivePristineBytesLocked(agentID, targetPath string, content []byte) {
	if targetPath == "" {
		return
	}
	agentID = normalizeAgentID(agentID)
	if agentID == "" {
		return
	}
	baseName := filepath.Base(targetPath)
	if baseName == "" || baseName == "." || baseName == string(filepath.Separator) {
		return
	}
	archiveDir := filepath.Join(getGatewayPrivateDir(), "agent_backups", "live-first-write")
	if err := os.MkdirAll(archiveDir, 0700); err != nil {
		return
	}
	_ = os.Chmod(archiveDir, 0700)

	hash8 := sha256Hex(content)[:8]
	prefix := agentID + "_" + baseName + "_"
	archiveName := prefix + hash8 + ".orig"
	archivePath := filepath.Join(archiveDir, archiveName)

	if !fileExists(archivePath) {
		if err := writeFileAtomic(archivePath, content, 0600); err != nil {
			return
		}
		_ = os.Chmod(archivePath, 0600)
	}

	entries, err := os.ReadDir(archiveDir)
	if err != nil {
		return
	}
	type archiveEntry struct {
		name    string
		modTime time.Time
	}
	var matches []archiveEntry
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		name := ent.Name()
		if !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, ".orig") {
			continue
		}
		info, infoErr := ent.Info()
		if infoErr != nil {
			continue
		}
		matches = append(matches, archiveEntry{
			name:    name,
			modTime: info.ModTime(),
		})
	}
	if len(matches) <= 5 {
		return
	}
	sort.Slice(matches, func(i, j int) bool {
		if matches[i].name == archiveName {
			return true
		}
		if matches[j].name == archiveName {
			return false
		}
		if !matches[i].modTime.Equal(matches[j].modTime) {
			return matches[i].modTime.After(matches[j].modTime)
		}
		return matches[i].name > matches[j].name
	})
	for i := 5; i < len(matches); i++ {
		_ = removeFileCrossPlatform(filepath.Join(archiveDir, matches[i].name))
	}
}

func ensureSnapshot(agentID, targetPath, gatewayURL string, extraPaths ...string) error {
	centralFile := centralBackupPathFor(agentID)
	if fileExists(centralFile) {
		return nil
	}

	legacySnapFile := legacySnapshotPathFor(targetPath)
	legacyBak := targetPath + ".bak"

	// Migrate legacy sidecar snapshots or .bak files into centralized backup storage.
	if fileExists(legacySnapFile) {
		if raw, err := os.ReadFile(legacySnapFile); err == nil {
			var snap agentSnapshot
			if json.Unmarshal(raw, &snap) == nil {
				snap.AgentID = agentID
				if snap.Target.Path == "" {
					snap.Target.Path = targetPath
				}
				if snap.Target.Existed && len(snap.Target.Content) == 0 && fileExists(legacyBak) {
					if bakBytes, bErr := os.ReadFile(legacyBak); bErr == nil {
						snap.Target.Content = bakBytes
					}
				}
				if !snap.TakenOverWithoutPriorBackup && len(snap.FieldStash) == 0 {
					snap.FieldStash = buildInitialFieldStash(agentID, snap.Target)
				}
				appendMissingExtraSnapshots(&snap, extraPaths)
				if b, mErr := json.MarshalIndent(snap, "", "  "); mErr == nil {
					if wErr := writeFileAtomic(centralFile, b, 0600); wErr != nil {
						return wErr
					}
					if !snap.TakenOverWithoutPriorBackup && snap.Target.Existed {
						archivePristineBytesLocked(agentID, snap.Target.Path, snap.Target.Content)
					}
					for _, ex := range snap.Extras {
						if ex.Existed {
							archivePristineBytesLocked(agentID, ex.Path, ex.Content)
						}
					}
					_ = removeFileCrossPlatform(legacySnapFile)
					_ = removeFileCrossPlatform(legacyBak)
					return nil
				}
			}
		}
	}

	if fileExists(legacyBak) {
		if bakBytes, err := os.ReadFile(legacyBak); err == nil {
			targetSnap := captureFileSnapshot(targetPath)
			targetSnap.Path = targetPath
			targetSnap.Existed = true
			targetSnap.Content = bakBytes
			if targetSnap.Mode == 0 {
				targetSnap.Mode = 0600
			}
			snap := agentSnapshot{
				AgentID:    agentID,
				CreatedAt:  time.Now().Unix(),
				Target:     targetSnap,
				FieldStash: buildInitialFieldStash(agentID, targetSnap),
			}
			appendMissingExtraSnapshots(&snap, extraPaths)
			b, mErr := json.MarshalIndent(snap, "", "  ")
			if mErr != nil {
				return mErr
			}
			if wErr := writeFileAtomic(centralFile, b, 0600); wErr != nil {
				return wErr
			}
			archivePristineBytesLocked(agentID, targetPath, targetSnap.Content)
			for _, ex := range snap.Extras {
				if ex.Existed {
					archivePristineFileLocked(agentID, ex.Path)
				}
			}
			_ = removeFileCrossPlatform(legacyBak)
			_ = removeFileCrossPlatform(legacySnapFile)
			return nil
		}
	}

	targetSnap := captureFileSnapshot(targetPath)
	alreadyManaged := !IsConfigOnlyAgent(agentID) && targetSnap.Existed && isAlreadyGatewayManaged(agentID, targetSnap.Content, gatewayURL)

	snap := agentSnapshot{
		AgentID:                     agentID,
		CreatedAt:                   time.Now().Unix(),
		TakenOverWithoutPriorBackup: alreadyManaged,
		Target:                      targetSnap,
	}
	if alreadyManaged {
		snap.Target.Content = nil
	} else {
		snap.FieldStash = buildInitialFieldStash(agentID, targetSnap)
		if targetSnap.Existed {
			archivePristineFileLocked(agentID, targetPath)
		}
	}
	appendMissingExtraSnapshots(&snap, extraPaths)
	for _, ex := range snap.Extras {
		if ex.Existed {
			archivePristineFileLocked(agentID, ex.Path)
		}
	}

	b, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(centralFile, b, 0600)
}

// resolveCustomNPMPrefixDirs resolves user-configured global npm prefix dirs from env and ~/.npmrc.
func resolveCustomNPMPrefixDirs(home string) []string {
	return resolveCustomNPMPrefixDirsForOS(home, runtime.GOOS)
}

func resolveCustomNPMPrefixDirsForOS(home, goos string) []string {
	var prefixes []string
	for _, envKey := range []string{"NPM_CONFIG_PREFIX", "npm_config_prefix"} {
		if v := strings.TrimSpace(os.Getenv(envKey)); v != "" {
			prefixes = append(prefixes, v)
		}
	}
	if home != "" {
		if raw, err := os.ReadFile(filepath.Join(home, ".npmrc")); err == nil {
			for _, line := range strings.Split(string(raw), "\n") {
				trimmed := strings.TrimSpace(line)
				if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, ";") {
					continue
				}
				k, v, ok := strings.Cut(trimmed, "=")
				if !ok || !strings.EqualFold(strings.TrimSpace(k), "prefix") {
					continue
				}
				val := strings.Trim(strings.TrimSpace(v), `"'`)
				if val == "" {
					continue
				}
				if strings.HasPrefix(val, "~/") || strings.HasPrefix(val, `~\`) {
					val = filepath.Join(home, val[2:])
				}
				prefixes = append(prefixes, val)
			}
		}
	}

	var dirs []string
	seen := make(map[string]bool)
	addDir := func(d string) {
		if d == "" {
			return
		}
		clean := filepath.Clean(d)
		if !seen[clean] {
			seen[clean] = true
			dirs = append(dirs, clean)
		}
	}
	for _, p := range prefixes {
		if goos == "windows" {
			addDir(p)
			addDir(filepath.Join(p, "bin"))
		} else {
			addDir(filepath.Join(p, "bin"))
			addDir(p)
		}
	}
	return dirs
}

func parseSemverDirName(name string) (major, minor, patch int, ok bool) {
	s := strings.TrimSpace(name)
	s = strings.TrimPrefix(strings.TrimPrefix(s, "v"), "V")
	if idx := strings.IndexAny(s, "-+"); idx != -1 {
		s = s[:idx]
	}
	if s == "" {
		return 0, 0, 0, false
	}
	parts := strings.Split(s, ".")
	if len(parts) == 0 || len(parts) > 3 {
		return 0, 0, 0, false
	}
	nums := [3]int{}
	for i, part := range parts {
		if part == "" {
			return 0, 0, 0, false
		}
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 {
			return 0, 0, 0, false
		}
		nums[i] = n
	}
	return nums[0], nums[1], nums[2], true
}

func sortVersionPathsDesc(paths []string, extractVer func(string) string) {
	sort.SliceStable(paths, func(i, j int) bool {
		vi := extractVer(paths[i])
		vj := extractVer(paths[j])
		majI, minI, patI, okI := parseSemverDirName(vi)
		majJ, minJ, patJ, okJ := parseSemverDirName(vj)
		if okI != okJ {
			return okI
		}
		if okI && okJ {
			if majI != majJ {
				return majI > majJ
			}
			if minI != minJ {
				return minI > minJ
			}
			if patI != patJ {
				return patI > patJ
			}
		}
		return vi > vj
	})
}

func resolveNVMDefaultBin(nvmDir string) string {
	if nvmDir == "" {
		return ""
	}
	alias := "default"
	visited := make(map[string]bool)
	for depth := 0; depth < 5; depth++ {
		if visited[alias] {
			return ""
		}
		visited[alias] = true
		aliasPath := filepath.Join(nvmDir, "alias", filepath.FromSlash(alias))
		raw, err := os.ReadFile(aliasPath)
		if err != nil {
			break
		}
		val := strings.TrimSpace(string(raw))
		if val == "" {
			return ""
		}
		alias = val
	}
	lower := strings.ToLower(alias)
	if lower == "default" || lower == "node" || lower == "stable" || lower == "system" {
		return ""
	}
	verDirs, err := filepath.Glob(filepath.Join(nvmDir, "versions", "node", "*"))
	if err != nil || len(verDirs) == 0 {
		return ""
	}
	sortVersionPathsDesc(verDirs, filepath.Base)
	cleanAlias := strings.TrimPrefix(strings.TrimPrefix(alias, "v"), "V")
	for _, vd := range verDirs {
		base := filepath.Base(vd)
		cleanBase := strings.TrimPrefix(strings.TrimPrefix(base, "v"), "V")
		if cleanBase == cleanAlias || strings.HasPrefix(cleanBase, cleanAlias+".") {
			return filepath.Join(vd, "bin")
		}
	}
	return ""
}

func appendFNMBinDirs(addDir func(string), fnmBase, goos string) {
	if fnmBase == "" {
		return
	}
	addDir(filepath.Join(fnmBase, "aliases", "default", "bin"))
	if goos == "windows" {
		addDir(filepath.Join(fnmBase, "aliases", "default"))
	}
	if instDirs, err := filepath.Glob(filepath.Join(fnmBase, "node-versions", "*", "installation")); err == nil && len(instDirs) > 0 {
		sortVersionPathsDesc(instDirs, func(p string) string {
			return filepath.Base(filepath.Dir(p))
		})
		for _, inst := range instDirs {
			addDir(filepath.Join(inst, "bin"))
			if goos == "windows" {
				addDir(inst)
			}
		}
	}
}

func appendNVMBinDirs(addDir func(string), nvmDir string) {
	if nvmDir == "" {
		return
	}
	if defBin := resolveNVMDefaultBin(nvmDir); defBin != "" {
		addDir(defBin)
	}
	if nvmBins, err := filepath.Glob(filepath.Join(nvmDir, "versions", "node", "*", "bin")); err == nil && len(nvmBins) > 0 {
		sortVersionPathsDesc(nvmBins, func(p string) string {
			return filepath.Base(filepath.Dir(p))
		})
		for _, b := range nvmBins {
			addDir(b)
		}
	}
}

func collectCLISearchDirs(name, goos, home string) []string {
	var dirs []string
	seen := make(map[string]bool)
	addDir := func(d string) {
		d = strings.TrimSpace(d)
		if d == "" {
			return
		}
		clean := filepath.Clean(d)
		if !seen[clean] {
			seen[clean] = true
			dirs = append(dirs, clean)
		}
	}

	for _, d := range resolveCustomNPMPrefixDirsForOS(home, goos) {
		addDir(d)
	}

	envFNM := strings.TrimSpace(os.Getenv("FNM_DIR"))
	envNVM := strings.TrimSpace(os.Getenv("NVM_DIR"))
	envPNPM := strings.TrimSpace(os.Getenv("PNPM_HOME"))
	envVolta := strings.TrimSpace(os.Getenv("VOLTA_HOME"))
	envBun := strings.TrimSpace(os.Getenv("BUN_INSTALL"))
	envMise := strings.TrimSpace(os.Getenv("MISE_DATA_DIR"))
	envXDGData := strings.TrimSpace(os.Getenv("XDG_DATA_HOME"))
	envNodenv := strings.TrimSpace(os.Getenv("NODENV_ROOT"))
	envAsdf := strings.TrimSpace(os.Getenv("ASDF_DATA_DIR"))

	if goos == "windows" {
		if appData := strings.TrimSpace(os.Getenv("APPDATA")); appData != "" {
			addDir(filepath.Join(appData, "npm"))
		}
		if nvmSym := strings.TrimSpace(os.Getenv("NVM_SYMLINK")); nvmSym != "" {
			addDir(nvmSym)
		}
		if progFiles := strings.TrimSpace(os.Getenv("ProgramFiles")); progFiles != "" {
			addDir(filepath.Join(progFiles, "nodejs"))
		}
		addDir(`C:\Program Files\nodejs`)

		// nvm-windows (%NVM_HOME% / %APPDATA%\nvm)
		var winNVMDirs []string
		if nvmHome := strings.TrimSpace(os.Getenv("NVM_HOME")); nvmHome != "" {
			winNVMDirs = append(winNVMDirs, nvmHome)
		}
		if appData := strings.TrimSpace(os.Getenv("APPDATA")); appData != "" {
			winNVMDirs = append(winNVMDirs, filepath.Join(appData, "nvm"))
		}
		for _, wd := range winNVMDirs {
			addDir(wd)
			if subs, err := filepath.Glob(filepath.Join(wd, "*")); err == nil && len(subs) > 0 {
				sortVersionPathsDesc(subs, filepath.Base)
				for _, s := range subs {
					addDir(s)
				}
			}
		}
		if envNVM != "" {
			appendNVMBinDirs(addDir, envNVM)
		}

		// fnm on Windows
		if envFNM != "" {
			appendFNMBinDirs(addDir, envFNM, goos)
		}
		if appData := strings.TrimSpace(os.Getenv("APPDATA")); appData != "" {
			appendFNMBinDirs(addDir, filepath.Join(appData, "fnm"), goos)
		}
		if localAppData := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); localAppData != "" {
			appendFNMBinDirs(addDir, filepath.Join(localAppData, "fnm"), goos)
			addDir(filepath.Join(localAppData, "Microsoft", "WinGet", "Links"))
			addDir(filepath.Join(localAppData, "Programs", name))
			addDir(filepath.Join(localAppData, "pnpm"))
			addDir(filepath.Join(localAppData, "mise", "shims"))
		}
		if envXDGData != "" {
			appendFNMBinDirs(addDir, filepath.Join(envXDGData, "fnm"), goos)
			addDir(filepath.Join(envXDGData, "mise", "shims"))
			addDir(filepath.Join(envXDGData, "pnpm"))
		}
		if home != "" {
			appendFNMBinDirs(addDir, filepath.Join(home, ".local", "share", "fnm"), goos)
			appendFNMBinDirs(addDir, filepath.Join(home, ".fnm"), goos)
		}

		addDir(envPNPM)
		if appData := strings.TrimSpace(os.Getenv("APPDATA")); appData != "" {
			addDir(filepath.Join(appData, "pnpm"))
		}
		if envMise != "" {
			addDir(filepath.Join(envMise, "shims"))
		}
		if envVolta != "" {
			addDir(filepath.Join(envVolta, "bin"))
		}
		if envBun != "" {
			addDir(filepath.Join(envBun, "bin"))
		}
		if home != "" {
			addDir(filepath.Join(home, ".local", "bin"))
			addDir(filepath.Join(home, ".gemini", "antigravity-cli", "bin"))
			addDir(filepath.Join(home, ".antigravity", "bin"))
			addDir(filepath.Join(home, ".opencode", "bin"))
			addDir(filepath.Join(home, ".openclaw", "bin"))
			addDir(filepath.Join(home, ".hermes", "bin"))
			addDir(filepath.Join(home, ".claude", "bin"))
			addDir(filepath.Join(home, ".claude", "local"))
			addDir(filepath.Join(home, "scoop", "shims"))
			addDir(filepath.Join(home, ".volta", "bin"))
			addDir(filepath.Join(home, ".bun", "bin"))
			addDir(filepath.Join(home, ".npm-global", "bin"))
			addDir(filepath.Join(home, ".yarn", "bin"))
			addDir(filepath.Join(home, "go", "bin"))
			addDir(filepath.Join(home, ".cargo", "bin"))
		}
		return dirs
	}

	// Unix (macOS / Linux)
	if hermesHome := strings.TrimSpace(os.Getenv("HERMES_HOME")); hermesHome != "" {
		addDir(filepath.Join(filepath.Clean(hermesHome), "bin"))
	}
	if home != "" {
		addDir(filepath.Join(home, ".local", "bin"))
		addDir(filepath.Join(home, ".gemini", "antigravity-cli", "bin"))
		addDir(filepath.Join(home, ".antigravity", "bin"))
		addDir(filepath.Join(home, ".opencode", "bin"))
		addDir(filepath.Join(home, ".openclaw", "bin"))
		addDir(filepath.Join(home, ".hermes", "bin"))
		addDir(filepath.Join(home, ".claude", "local"))
		addDir(filepath.Join(home, ".claude", "bin"))
		addDir(filepath.Join(home, ".npm-global", "bin"))
	}
	if envVolta != "" {
		addDir(filepath.Join(envVolta, "bin"))
	}
	if home != "" {
		addDir(filepath.Join(home, ".volta", "bin"))
	}
	if envBun != "" {
		addDir(filepath.Join(envBun, "bin"))
	}
	if home != "" {
		addDir(filepath.Join(home, ".bun", "bin"))
	}
	if envAsdf != "" {
		addDir(filepath.Join(envAsdf, "shims"))
	}
	if home != "" {
		addDir(filepath.Join(home, ".asdf", "shims"))
	}
	if envNodenv != "" {
		addDir(filepath.Join(envNodenv, "shims"))
	}
	if home != "" {
		addDir(filepath.Join(home, ".nodenv", "shims"))
	}
	if envMise != "" {
		addDir(filepath.Join(envMise, "shims"))
	}
	if envXDGData != "" {
		addDir(filepath.Join(envXDGData, "mise", "shims"))
	}
	if home != "" {
		addDir(filepath.Join(home, ".local", "share", "mise", "shims"))
	}
	addDir(envPNPM)
	if envXDGData != "" {
		addDir(filepath.Join(envXDGData, "pnpm"))
	}
	if home != "" {
		addDir(filepath.Join(home, ".local", "share", "pnpm"))
		addDir(filepath.Join(home, "Library", "pnpm"))
		addDir(filepath.Join(home, ".yarn", "bin"))
		addDir(filepath.Join(home, ".config", "yarn", "global", "node_modules", ".bin"))
		addDir(filepath.Join(home, "go", "bin"))
		addDir(filepath.Join(home, ".cargo", "bin"))
	}

	// fnm (Fast Node Manager)
	if envFNM != "" {
		appendFNMBinDirs(addDir, envFNM, goos)
	}
	if envXDGData != "" {
		appendFNMBinDirs(addDir, filepath.Join(envXDGData, "fnm"), goos)
	}
	if home != "" {
		appendFNMBinDirs(addDir, filepath.Join(home, ".local", "share", "fnm"), goos)
		appendFNMBinDirs(addDir, filepath.Join(home, "Library", "Application Support", "fnm"), goos)
		appendFNMBinDirs(addDir, filepath.Join(home, ".fnm"), goos)
	}

	// nvm: check alias/default first, then versions/node/*/bin in descending semver order.
	nvmDir := envNVM
	if nvmDir == "" && home != "" {
		nvmDir = filepath.Join(home, ".nvm")
	}
	appendNVMBinDirs(addDir, nvmDir)

	addDir("/opt/homebrew/bin")
	addDir("/home/linuxbrew/.linuxbrew/bin")
	addDir("/opt/local/bin")
	addDir("/usr/local/bin")
	addDir("/usr/bin")
	addDir("/bin")

	return dirs
}

func cliCandidateSuffixes(goos string) []string {
	if goos == "windows" {
		return []string{".exe", ".cmd", ".bat"}
	}
	return []string{""}
}

func isValidCLICandidate(cp, goos string) bool {
	info, err := os.Stat(cp)
	if err != nil || info.IsDir() {
		return false
	}
	if goos == "windows" {
		ext := strings.ToLower(filepath.Ext(cp))
		return ext == ".exe" || ext == ".cmd" || ext == ".bat"
	}
	return info.Mode()&0111 != 0
}

// FindCLI locates a CLI binary via PATH, the user's login shell / registry PATH, and common install locations.
func FindCLI(name string) (string, bool) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", false
	}
	if p, err := exec.LookPath(name); err == nil && isValidCLICandidate(p, runtime.GOOS) {
		return p, true
	}
	if p, ok := findCLIInDirs(name, getSystemUserPATHDirs(), runtime.GOOS); ok {
		return p, true
	}
	return findCLIInKnownDirs(name, runtime.GOOS, getHomeDir())
}

func findCLIInDirs(name string, dirs []string, goos string) (string, bool) {
	suffixes := cliCandidateSuffixes(goos)
	for _, dir := range dirs {
		if dir == "" {
			continue
		}
		for _, suf := range suffixes {
			cp := filepath.Join(dir, name+suf)
			if isValidCLICandidate(cp, goos) {
				return cp, true
			}
		}
	}
	return "", false
}

func findCLIInKnownDirs(name, goos, home string) (string, bool) {
	return findCLIInDirs(name, collectCLISearchDirs(name, goos, home), goos)
}

// GetInstallGuideForOS returns the primary install command, alternative command, and docs URL for an agent on goos.
func GetInstallGuideForOS(agentID, goos string) (primary, alt, docsURL string) {
	switch normalizeAgentID(agentID) {
	case "codex":
		docsURL = "https://github.com/openai/codex"
		switch goos {
		case "darwin":
			return "npm i -g @openai/codex", "brew install --cask codex", docsURL
		case "windows":
			return "npm i -g @openai/codex", "", docsURL
		default:
			return "npm i -g @openai/codex", "", docsURL
		}
	case "claude":
		docsURL = "https://docs.anthropic.com/en/docs/claude-code/overview"
		switch goos {
		case "windows":
			return "irm https://claude.ai/install.ps1 | iex", "", docsURL
		default:
			return "curl -fsSL https://claude.ai/install.sh | bash", "", docsURL
		}
	case "opencode":
		docsURL = "https://opencode.ai/docs"
		switch goos {
		case "darwin":
			return "curl -fsSL https://opencode.ai/install | bash", "npm i -g opencode-ai", docsURL
		case "windows":
			return "npm i -g opencode-ai", "", docsURL
		default:
			return "curl -fsSL https://opencode.ai/install | bash", "npm i -g opencode-ai", docsURL
		}
	case "agy":
		docsURL = "https://antigravity.google/docs/cli/reference"
		switch goos {
		case "windows":
			return "irm https://antigravity.google/install.ps1 | iex", "", docsURL
		default:
			return "curl -fsSL https://antigravity.google/install.sh | bash", "", docsURL
		}
	case "openclaw":
		docsURL = "https://docs.openclaw.ai"
		switch goos {
		case "windows":
			return "npm i -g openclaw", "irm https://openclaw.ai/install.ps1 | iex", docsURL
		default:
			return "npm i -g openclaw", "curl -fsSL https://openclaw.ai/install.sh | bash", docsURL
		}
	case "hermes":
		docsURL = "https://github.com/NousResearch/hermes-agent"
		switch goos {
		case "windows":
			return "uv tool install hermes-agent", "", docsURL
		default:
			return "curl -fsSL https://raw.githubusercontent.com/NousResearch/hermes-agent/main/scripts/install.sh | bash", "", docsURL
		}
	case "pi":
		docsURL = "https://pi.dev"
		return "npm install -g @earendil-works/pi-coding-agent", "", docsURL
	default:
		return "", "", ""
	}
}

func posixSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func buildUnixExtraPath(cliPath, home string) string {
	var pathEntries []string
	seen := make(map[string]bool)
	addPath := func(d string) {
		d = strings.TrimSpace(d)
		if d == "" || d == "." {
			return
		}
		clean := filepath.Clean(d)
		if !seen[clean] {
			seen[clean] = true
			pathEntries = append(pathEntries, clean)
		}
	}

	if cliPath != "" {
		addPath(filepath.Dir(cliPath))
	}
	if hermesHome := strings.TrimSpace(os.Getenv("HERMES_HOME")); hermesHome != "" {
		addPath(filepath.Join(filepath.Clean(hermesHome), "bin"))
	}
	if home != "" {
		addPath(filepath.Join(home, ".local", "bin"))
		addPath(filepath.Join(home, ".gemini", "antigravity-cli", "bin"))
		addPath(filepath.Join(home, ".antigravity", "bin"))
		addPath(filepath.Join(home, ".opencode", "bin"))
		addPath(filepath.Join(home, ".openclaw", "bin"))
		addPath(filepath.Join(home, ".hermes", "bin"))
		addPath(filepath.Join(home, ".claude", "local"))
		addPath(filepath.Join(home, ".claude", "bin"))
		addPath(filepath.Join(home, ".npm-global", "bin"))
	}
	if v := strings.TrimSpace(os.Getenv("VOLTA_HOME")); v != "" {
		addPath(filepath.Join(v, "bin"))
	} else if home != "" {
		addPath(filepath.Join(home, ".volta", "bin"))
	}
	if b := strings.TrimSpace(os.Getenv("BUN_INSTALL")); b != "" {
		addPath(filepath.Join(b, "bin"))
	} else if home != "" {
		addPath(filepath.Join(home, ".bun", "bin"))
	}
	if home != "" {
		addPath(filepath.Join(home, ".asdf", "shims"))
		addPath(filepath.Join(home, ".nodenv", "shims"))
	}
	if m := strings.TrimSpace(os.Getenv("MISE_DATA_DIR")); m != "" {
		addPath(filepath.Join(m, "shims"))
	}
	if xdg := strings.TrimSpace(os.Getenv("XDG_DATA_HOME")); xdg != "" {
		addPath(filepath.Join(xdg, "mise", "shims"))
		addPath(filepath.Join(xdg, "pnpm"))
		addPath(filepath.Join(xdg, "fnm", "aliases", "default", "bin"))
	}
	if home != "" {
		addPath(filepath.Join(home, ".local", "share", "mise", "shims"))
	}
	if p := strings.TrimSpace(os.Getenv("PNPM_HOME")); p != "" {
		addPath(p)
	}
	if home != "" {
		addPath(filepath.Join(home, ".local", "share", "pnpm"))
		addPath(filepath.Join(home, "Library", "pnpm"))
		addPath(filepath.Join(home, ".yarn", "bin"))
		addPath(filepath.Join(home, ".config", "yarn", "global", "node_modules", ".bin"))
	}
	if f := strings.TrimSpace(os.Getenv("FNM_DIR")); f != "" {
		addPath(filepath.Join(f, "aliases", "default", "bin"))
	}
	if home != "" {
		addPath(filepath.Join(home, ".local", "share", "fnm", "aliases", "default", "bin"))
		addPath(filepath.Join(home, "Library", "Application Support", "fnm", "aliases", "default", "bin"))
		addPath(filepath.Join(home, ".fnm", "aliases", "default", "bin"))
	}
	addPath("/opt/homebrew/bin")
	addPath("/home/linuxbrew/.linuxbrew/bin")
	addPath("/opt/local/bin")
	addPath("/usr/local/bin")
	if home != "" {
		addPath(filepath.Join(home, "go", "bin"))
		addPath(filepath.Join(home, ".cargo", "bin"))
	}
	return strings.Join(pathEntries, ":")
}

func buildMacTerminalScript(launcherCmd string) string {
	// Wrap in sh -c so export PATH=... works even when the user's login shell is fish or tcsh.
	wrapped := "sh -c " + posixSingleQuote(launcherCmd)
	return fmt.Sprintf(`set launcher_script to %q
set was_running to application "Terminal" is running
tell application "Terminal"
    if was_running then
        activate
        do script launcher_script
    else
        launch
        do script launcher_script
        activate
    end if
end tell`, wrapped)
}

func buildLinuxTerminalSpec(term, launcherCmd string) (string, []string) {
	switch term {
	case "gnome-terminal":
		return term, []string{"--", "sh", "-c", launcherCmd}
	case "wezterm":
		return term, []string{"start", "--", "sh", "-c", launcherCmd}
	case "xfce4-terminal":
		return term, []string{"-x", "sh", "-c", launcherCmd}
	case "tilix":
		return term, []string{"-e", "sh -c " + posixSingleQuote(launcherCmd)}
	case "kitty":
		return term, []string{"sh", "-c", launcherCmd}
	default:
		return term, []string{"-e", "sh", "-c", launcherCmd}
	}
}

func prependDirToEnvPath(baseEnv []string, dir string, sep rune) []string {
	dir = strings.TrimSpace(dir)
	if dir == "" || dir == "." {
		return nil
	}
	out := make([]string, 0, len(baseEnv)+1)
	foundPath := false
	for _, entry := range baseEnv {
		k, v, ok := strings.Cut(entry, "=")
		if ok && strings.EqualFold(k, "PATH") {
			if v != "" {
				out = append(out, k+"="+dir+string(sep)+v)
			} else {
				out = append(out, k+"="+dir)
			}
			foundPath = true
		} else {
			out = append(out, entry)
		}
	}
	if !foundPath {
		out = append(out, "PATH="+dir)
	}
	return out
}

func buildWindowsTerminalSpec(cliPath, cmdToRun string, hasPS bool, psPath string, baseEnv []string) (string, []string, []string) {
	var cliDir string
	if cliPath != "" {
		if d := filepath.Dir(cliPath); d != "" && d != "." {
			cliDir = d
		} else if idx := strings.LastIndexAny(cliPath, `\/`); idx > 0 {
			cliDir = cliPath[:idx]
		}
	}
	env := prependDirToEnvPath(baseEnv, cliDir, ';')

	if hasPS && psPath != "" {
		psEscapedCmd := strings.ReplaceAll(cmdToRun, "'", "''")
		psScript := fmt.Sprintf("& '%s'", psEscapedCmd)
		if cliDir != "" {
			psEscapedDir := strings.ReplaceAll(cliDir, "'", "''")
			psScript = fmt.Sprintf("$env:PATH = '%s;' + $env:PATH; %s", psEscapedDir, psScript)
		}
		return "cmd", []string{"/c", "start", "", psPath, "-NoExit", "-Command", psScript}, env
	}

	// cmd /k fallback: pass cmdToRun directly so Go handles Windows CreateProcess quoting.
	return "cmd", []string{"/c", "start", "", "cmd", "/k", cmdToRun}, env
}

// LaunchTerminal opens a system terminal and starts the agent CLI.
func LaunchTerminal(agentID string) error {
	agentID = normalizeAgentID(agentID)
	var cliName string
	switch agentID {
	case "codex":
		cliName = "codex"
	case "claude":
		cliName = "claude"
	case "opencode":
		cliName = "opencode"
	case "agy":
		cliName = "agy"
	case "openclaw":
		cliName = "openclaw"
	case "hermes":
		cliName = "hermes"
	case "pi":
		cliName = "pi"
	default:
		return fmt.Errorf("unknown agent ID: %s", agentID)
	}

	cliPath, found := FindCLI(cliName)
	if !found {
		return fmt.Errorf("%s command not found in PATH; verify the CLI is installed", cliName)
	}

	cmdToRun := cliName
	if cliPath != "" {
		cmdToRun = cliPath
	}

	home := getHomeDir()
	extraPath := buildUnixExtraPath(cliPath, home)
	launcherCmd := fmt.Sprintf("export PATH=%s:\"$PATH\"; exec %s",
		posixSingleQuote(extraPath),
		posixSingleQuote(cmdToRun),
	)

	startAndReap := func(cmd *exec.Cmd) error {
		if err := cmd.Start(); err != nil {
			return err
		}
		go func() { _ = cmd.Wait() }()
		return nil
	}

	switch runtime.GOOS {
	case "darwin":
		appleScript := buildMacTerminalScript(launcherCmd)
		return startAndReap(exec.Command("osascript", "-e", appleScript))
	case "windows":
		psPath, psErr := exec.LookPath("powershell")
		bin, args, env := buildWindowsTerminalSpec(cliPath, cmdToRun, psErr == nil, psPath, os.Environ())
		cmd := exec.Command(bin, args...)
		if len(env) > 0 {
			cmd.Env = env
		}
		return startAndReap(cmd)
	default:
		terminals := []string{"x-terminal-emulator", "gnome-terminal", "konsole", "xfce4-terminal", "alacritty", "kitty", "wezterm", "tilix", "xterm"}
		for _, term := range terminals {
			if _, err := exec.LookPath(term); err == nil {
				bin, args := buildLinuxTerminalSpec(term, launcherCmd)
				return startAndReap(exec.Command(bin, args...))
			}
		}
		return fmt.Errorf("no supported terminal emulator found (tried: %s)", strings.Join(terminals, ", "))
	}
}

func GetCodexConfigPath() string {
	if custom := strings.TrimSpace(os.Getenv("CODEX_HOME")); custom != "" {
		return filepath.Join(custom, "config.toml")
	}
	return filepath.Join(getHomeDir(), ".codex", "config.toml")
}

func getCodexGatewayCatalogPath() string {
	return filepath.Join(getGatewayPrivateDir(), "codex_models_catalog.json")
}

func getLegacyCodexCatalogPath() string {
	return filepath.Join(filepath.Dir(GetCodexConfigPath()), "gemini_proxy_models_catalog.json")
}

func GetClaudeConfigPath() string {
	if custom := strings.TrimSpace(os.Getenv("CLAUDE_CONFIG_DIR")); custom != "" {
		return filepath.Join(custom, "settings.json")
	}
	return filepath.Join(getHomeDir(), ".claude", "settings.json")
}

func getClaudeOnboardingStatePath() string {
	if custom := strings.TrimSpace(os.Getenv("CLAUDE_CONFIG_DIR")); custom != "" {
		return filepath.Join(custom, ".claude.json")
	}
	return filepath.Join(getHomeDir(), ".claude.json")
}

func hasExistingClaudeSignIn(home string, onboardingMap map[string]interface{}) bool {
	if onboardingMap != nil {
		if acct, ok := onboardingMap["oauthAccount"]; ok && acct != nil {
			return true
		}
	}
	if fileExists(filepath.Join(filepath.Dir(GetClaudeConfigPath()), ".credentials.json")) {
		return true
	}
	if fileExists(filepath.Join(home, ".claude", ".credentials.json")) {
		return true
	}
	return false
}

// GetOpenCodeConfigPath resolves the global OpenCode config path across env overrides, XDG, Windows APPDATA, and legacy paths.
func GetOpenCodeConfigPath() string {
	if customCfg := strings.TrimSpace(os.Getenv("OPENCODE_CONFIG")); customCfg != "" {
		return filepath.Clean(customCfg)
	}
	if customDir := strings.TrimSpace(os.Getenv("OPENCODE_CONFIG_DIR")); customDir != "" {
		dir := filepath.Clean(customDir)
		jsonPath := filepath.Join(dir, "opencode.json")
		if fileExists(jsonPath) {
			return jsonPath
		}
		jsoncPath := filepath.Join(dir, "opencode.jsonc")
		if fileExists(jsoncPath) {
			return jsoncPath
		}
		return jsonPath
	}
	var baseDir string
	if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		baseDir = filepath.Join(xdg, "opencode")
	} else {
		baseDir = filepath.Join(getHomeDir(), ".config", "opencode")
	}
	primary := filepath.Join(baseDir, "opencode.json")
	if fileExists(primary) {
		return primary
	}
	jsoncPath := filepath.Join(baseDir, "opencode.jsonc")
	if fileExists(jsoncPath) {
		return jsoncPath
	}
	if runtime.GOOS == "windows" {
		if appData := strings.TrimSpace(os.Getenv("APPDATA")); appData != "" {
			winBase := filepath.Join(appData, "opencode")
			winJSON := filepath.Join(winBase, "opencode.json")
			if fileExists(winJSON) {
				return winJSON
			}
			winJSONC := filepath.Join(winBase, "opencode.jsonc")
			if fileExists(winJSONC) {
				return winJSONC
			}
		}
	}
	legacy := filepath.Join(getHomeDir(), ".opencode", "config.json")
	if fileExists(legacy) {
		return legacy
	}
	return primary
}

// resolveOpenCodeActiveTargetPath pins the config path recorded in the snapshot to prevent path drift mid-session.
func resolveOpenCodeActiveTargetPath() string {
	if snap, ok := loadExistingSnapshotLocked("opencode"); ok && snap.Target.Path != "" {
		return snap.Target.Path
	}
	return GetOpenCodeConfigPath()
}

func GetAgyConfigPath() string {
	return filepath.Join(getHomeDir(), ".gemini", "antigravity-cli", "settings.json")
}

func GetAgyEnvPath() string {
	return GetAgyConfigPath()
}

func GetOpenClawConfigPath() string {
	if customCfg := strings.TrimSpace(os.Getenv("OPENCLAW_CONFIG_PATH")); customCfg != "" {
		return filepath.Clean(customCfg)
	}
	if customStateDir := strings.TrimSpace(os.Getenv("OPENCLAW_STATE_DIR")); customStateDir != "" {
		return filepath.Join(filepath.Clean(customStateDir), "openclaw.json")
	}
	return filepath.Join(getHomeDir(), ".openclaw", "openclaw.json")
}

func getHermesHomeDir() string {
	if custom := strings.TrimSpace(os.Getenv("HERMES_HOME")); custom != "" {
		return filepath.Clean(custom)
	}
	return filepath.Join(getHomeDir(), ".hermes")
}

func GetHermesConfigPath() string {
	return filepath.Join(getHermesHomeDir(), "config.yaml")
}

func GetHermesEnvPath() string {
	return filepath.Join(getHermesHomeDir(), ".env")
}

func expandUserHomePath(raw string) string {
	p := strings.TrimSpace(raw)
	if p == "" {
		return ""
	}
	if p == "~" {
		return filepath.Clean(getHomeDir())
	}
	if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		return filepath.Clean(filepath.Join(getHomeDir(), p[2:]))
	}
	return filepath.Clean(p)
}

func GetPiAgentDir() string {
	if custom := strings.TrimSpace(os.Getenv("PI_CODING_AGENT_DIR")); custom != "" {
		return expandUserHomePath(custom)
	}
	return filepath.Join(getHomeDir(), ".pi", "agent")
}

func GetPiModelsConfigPath() string {
	return filepath.Join(GetPiAgentDir(), "models.json")
}

func GetPiSettingsConfigPath() string {
	return filepath.Join(GetPiAgentDir(), "settings.json")
}

func hasAgyOAuthCreds() bool {
	home := getHomeDir()
	if home == "" {
		return false
	}
	candidates := []string{
		filepath.Join(home, ".gemini", "antigravity-cli", "installation_id"),
		filepath.Join(home, ".gemini", "antigravity-cli", "jetski_state.pbtxt"),
		filepath.Join(home, ".gemini", "oauth_creds.json"),
		filepath.Join(home, ".gemini", "google_accounts.json"),
	}
	for _, p := range candidates {
		if fileExists(p) {
			return true
		}
	}
	return false
}

func jsonEnvString(envMap map[string]interface{}, key string) string {
	if envMap == nil {
		return ""
	}
	v, ok := envMap[key]
	if !ok || v == nil {
		return ""
	}
	switch val := v.(type) {
	case string:
		return strings.TrimSpace(val)
	case bool:
		if val {
			return "true"
		}
		return "false"
	case float64:
		return strconv.FormatFloat(val, 'f', -1, 64)
	default:
		return strings.TrimSpace(fmt.Sprintf("%v", val))
	}
}

func maskKeyShort(k string) string {
	k = strings.TrimSpace(k)
	if k == "" {
		return ""
	}
	if len(k) > 8 {
		return k[:4] + "••••" + k[len(k)-4:]
	}
	return "••••••••"
}

func parseDotEnvMap(raw []byte) map[string]string {
	res := make(map[string]string)
	body, _ := splitUTF8BOM(raw)
	for _, line := range strings.Split(string(body), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		trimmed = strings.TrimSpace(strings.TrimPrefix(trimmed, "export "))
		k, v, ok := strings.Cut(trimmed, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if len(v) >= 2 && ((v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'')) {
			if v[0] == '"' {
				if unq, err := strconv.Unquote(v); err == nil {
					v = unq
				} else {
					v = v[1 : len(v)-1]
				}
			} else {
				v = v[1 : len(v)-1]
			}
		} else if idx := strings.Index(v, " #"); idx != -1 {
			v = strings.TrimSpace(v[:idx])
		}
		if k != "" {
			res[k] = v
		}
	}
	return res
}

// patchDotEnv updates or removes keys in place while preserving comments, blank lines, export prefixes, and line endings.
func patchDotEnv(original []byte, updates map[string]string, removeKeys []string) []byte {
	body, hasBOM := splitUTF8BOM(original)
	nl := "\n"
	if bytes.Contains(body, []byte("\r\n")) {
		nl = "\r\n"
	}
	removeSet := make(map[string]bool, len(removeKeys))
	for _, rk := range removeKeys {
		removeSet[rk] = true
	}

	var lines []string
	if len(bytes.TrimSpace(body)) > 0 {
		rawStr := strings.ReplaceAll(string(body), "\r\n", "\n")
		rawStr = strings.TrimRight(rawStr, "\n")
		lines = strings.Split(rawStr, "\n")
	}

	seen := make(map[string]bool)
	var outLines []string
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			outLines = append(outLines, line)
			continue
		}
		hasExport := strings.HasPrefix(trimmed, "export ")
		rest := strings.TrimSpace(strings.TrimPrefix(trimmed, "export "))
		k, _, ok := strings.Cut(rest, "=")
		if !ok {
			outLines = append(outLines, line)
			continue
		}
		k = strings.TrimSpace(k)
		if removeSet[k] {
			continue
		}
		if newVal, hasUpdate := updates[k]; hasUpdate {
			if !seen[k] {
				prefix := ""
				if hasExport {
					prefix = "export "
				}
				outLines = append(outLines, prefix+k+"="+formatDotEnvValue(newVal))
				seen[k] = true
			}
			continue
		}
		outLines = append(outLines, line)
	}

	ordered := []string{"GEMINI_API_KEY", "GOOGLE_API_KEY", "GOOGLE_CLOUD_PROJECT", "GOOGLE_CLOUD_LOCATION", "GEMINI_MODEL"}
	for k := range updates {
		found := false
		for _, okKey := range ordered {
			if okKey == k {
				found = true
				break
			}
		}
		if !found {
			ordered = append(ordered, k)
		}
	}
	for _, k := range ordered {
		v, ok := updates[k]
		if !ok || seen[k] || removeSet[k] {
			continue
		}
		outLines = append(outLines, k+"="+formatDotEnvValue(v))
		seen[k] = true
	}

	if len(outLines) == 0 {
		return nil
	}
	joined := strings.Join(outLines, nl) + nl
	return prependBOMIfNeeded([]byte(joined), hasBOM)
}

func formatDotEnvValue(v string) string {
	if v == "" {
		return `""`
	}
	if strings.ContainsAny(v, " \t\r\n#\"'$`\\") {
		return strconv.Quote(v)
	}
	return v
}

func inspectAgyStateInternal() ConfigOnlyInspect {
	cfgPath := GetAgyConfigPath()
	info := ConfigOnlyInspect{
		AgentID:       "agy",
		ConfigPath:    cfgPath,
		EnvPath:       cfgPath,
		HasOAuthCreds: hasAgyOAuthCreds(),
	}

	var cfgExists bool
	var modelProvider string
	var envMap map[string]interface{}
	if fileExists(cfgPath) {
		cfgExists = true
		if raw, err := os.ReadFile(cfgPath); err == nil {
			var m map[string]interface{}
			if unmarshalJSONC(raw, &m) == nil && m != nil {
				if mp, _ := m["modelProvider"].(string); strings.TrimSpace(mp) != "" {
					modelProvider = strings.TrimSpace(mp)
				}
				if mn, ok := m["model"].(string); ok && strings.TrimSpace(mn) != "" {
					info.Model = strings.TrimSpace(mn)
				} else if modObj, ok := m["model"].(map[string]interface{}); ok {
					if mn, _ := modObj["name"].(string); strings.TrimSpace(mn) != "" {
						info.Model = strings.TrimSpace(mn)
					}
				}
				if em, ok := m["env"].(map[string]interface{}); ok {
					envMap = em
					geminiKey := jsonEnvString(envMap, "GEMINI_API_KEY")
					googleKey := jsonEnvString(envMap, "GOOGLE_API_KEY")
					if geminiKey != "" {
						info.HasAPIKey = true
						info.MaskedAPIKey = maskKeyShort(geminiKey)
					} else if googleKey != "" {
						info.HasAPIKey = true
						info.MaskedAPIKey = maskKeyShort(googleKey)
					} else if creds := jsonEnvString(envMap, "GOOGLE_APPLICATION_CREDENTIALS"); creds != "" && fileExists(creds) {
						info.HasAPIKey = true
						info.MaskedAPIKey = "GCP Service Account"
					}
					info.GoogleProject = jsonEnvString(envMap, "GOOGLE_CLOUD_PROJECT")
					info.GoogleRegion = jsonEnvString(envMap, "GOOGLE_CLOUD_LOCATION")
				}
			}
		}
	}

	if strings.EqualFold(modelProvider, "gemini") {
		useVertex := isTruthyEnvFlag(envMap, "GOOGLE_GENAI_USE_VERTEXAI")
		credsPath := jsonEnvString(envMap, "GOOGLE_APPLICATION_CREDENTIALS")
		geminiKey := jsonEnvString(envMap, "GEMINI_API_KEY")
		googleKey := jsonEnvString(envMap, "GOOGLE_API_KEY")
		if useVertex || credsPath != "" || (googleKey != "" && geminiKey == "") {
			info.AuthMode = "vertex-ai"
		} else {
			info.AuthMode = "gemini-api-key"
		}
	} else if modelProvider == "" && (info.HasOAuthCreds || cfgExists) {
		info.AuthMode = "oauth-personal"
	}
	return info
}

// InspectAgentConfig returns masked credential details for a config-only agent.
func InspectAgentConfig(agentID string) (ConfigOnlyInspect, error) {
	agentMu.Lock()
	defer agentMu.Unlock()

	agentID = normalizeAgentID(agentID)
	if agentID != "agy" {
		return ConfigOnlyInspect{}, fmt.Errorf("agent %s does not use config-only credential inspector", agentID)
	}
	return inspectAgyStateInternal(), nil
}

// SaveAgentConfigOnly updates official credentials and settings for agy without injecting proxy base URLs,
// stripping any legacy proxy overrides and snapshotting before the first write.
func SaveAgentConfigOnly(agentID string, opts ConfigOnlyOptions) error {
	agentMu.Lock()
	defer agentMu.Unlock()

	agentID = normalizeAgentID(agentID)
	if agentID != "agy" {
		return fmt.Errorf("agent %s is not a config-only agent", agentID)
	}

	cfgPath := GetAgyConfigPath()

	var rawSettings []byte
	var existingMap map[string]interface{}
	preTargetHash := ""
	if fileExists(cfgPath) {
		var err error
		rawSettings, err = os.ReadFile(cfgPath)
		if err != nil {
			return err
		}
		preTargetHash = sha256Hex(rawSettings)
		body, _ := splitUTF8BOM(rawSettings)
		if len(bytes.TrimSpace(body)) > 0 {
			if err := unmarshalJSONC(rawSettings, &existingMap); err != nil {
				return fmt.Errorf("failed to parse existing %s; aborted write to protect original file: %w", cfgPath, err)
			}
		}
	}

	authMode := strings.TrimSpace(opts.AuthMode)
	if authMode == "" {
		authMode = "gemini-api-key"
	}
	switch authMode {
	case "gemini-api-key", "oauth-personal", "vertex-ai":
	default:
		return fmt.Errorf("unsupported Antigravity CLI (agy) auth mode: %s", authMode)
	}

	var existingEnvMap map[string]interface{}
	if existingMap != nil {
		existingEnvMap, _ = existingMap["env"].(map[string]interface{})
	}

	apiKey := strings.TrimSpace(opts.APIKey)
	if strings.Contains(apiKey, "•") || strings.Contains(apiKey, "*") {
		apiKey = jsonEnvString(existingEnvMap, "GEMINI_API_KEY")
		if apiKey == "" {
			apiKey = jsonEnvString(existingEnvMap, "GOOGLE_API_KEY")
		}
	}
	if authMode == "gemini-api-key" && apiKey == "" {
		return fmt.Errorf("a valid official Gemini API key is required for gemini-api-key auth mode")
	}

	if err := os.MkdirAll(filepath.Dir(cfgPath), 0700); err != nil {
		return err
	}
	if err := ensureSnapshot("agy", cfgPath, ""); err != nil {
		return fmt.Errorf("failed to create Antigravity CLI (agy) config backup: %w", err)
	}

	patchedSettings := rawSettings
	var err error
	// Strip any reverse-proxy endpoint overrides to protect official accounts.
	patchedSettings, _ = deleteJSONCPath(patchedSettings, "baseUrl")
	for _, proxyKey := range []string{"GOOGLE_GEMINI_BASE_URL", "GEMINI_BASE_URL", "GOOGLE_VERTEX_BASE_URL"} {
		patchedSettings, _ = deleteJSONCPath(patchedSettings, "env", proxyKey)
	}

	switch authMode {
	case "gemini-api-key":
		patchedSettings, err = setJSONCPath(patchedSettings, "gemini", "modelProvider")
		if err != nil {
			return err
		}
		patchedSettings, err = setJSONCPath(patchedSettings, apiKey, "env", "GEMINI_API_KEY")
		if err != nil {
			return err
		}
		for _, rk := range []string{
			"GOOGLE_API_KEY",
			"GOOGLE_CLOUD_PROJECT",
			"GOOGLE_CLOUD_LOCATION",
			"GOOGLE_GENAI_USE_VERTEXAI",
			"GOOGLE_APPLICATION_CREDENTIALS",
		} {
			patchedSettings, _ = deleteJSONCPath(patchedSettings, "env", rk)
		}

	case "vertex-ai":
		patchedSettings, err = setJSONCPath(patchedSettings, "gemini", "modelProvider")
		if err != nil {
			return err
		}
		patchedSettings, err = setJSONCPath(patchedSettings, "true", "env", "GOOGLE_GENAI_USE_VERTEXAI")
		if err != nil {
			return err
		}
		patchedSettings, _ = deleteJSONCPath(patchedSettings, "env", "GEMINI_API_KEY")
		if apiKey != "" {
			patchedSettings, err = setJSONCPath(patchedSettings, apiKey, "env", "GOOGLE_API_KEY")
			if err != nil {
				return err
			}
			patchedSettings, _ = deleteJSONCPath(patchedSettings, "env", "GOOGLE_APPLICATION_CREDENTIALS")
		} else {
			patchedSettings, _ = deleteJSONCPath(patchedSettings, "env", "GOOGLE_API_KEY")
		}
		if proj := strings.TrimSpace(opts.GoogleProject); proj != "" {
			patchedSettings, err = setJSONCPath(patchedSettings, proj, "env", "GOOGLE_CLOUD_PROJECT")
			if err != nil {
				return err
			}
		}
		if loc := strings.TrimSpace(opts.GoogleRegion); loc != "" {
			patchedSettings, err = setJSONCPath(patchedSettings, loc, "env", "GOOGLE_CLOUD_LOCATION")
			if err != nil {
				return err
			}
		}

	case "oauth-personal":
		// Remove modelProvider and API key / Vertex env vars so agy uses Google OAuth without missing-key errors.
		patchedSettings, _ = deleteJSONCPath(patchedSettings, "modelProvider")
		for _, rk := range []string{
			"GEMINI_API_KEY",
			"GOOGLE_API_KEY",
			"GOOGLE_CLOUD_PROJECT",
			"GOOGLE_CLOUD_LOCATION",
			"GOOGLE_GENAI_USE_VERTEXAI",
			"GOOGLE_APPLICATION_CREDENTIALS",
		} {
			patchedSettings, _ = deleteJSONCPath(patchedSettings, "env", rk)
		}
		if isJSONObjectEmpty(patchedSettings, "env") {
			patchedSettings, _ = deleteJSONCPath(patchedSettings, "env")
		}
	}

	modelName := strings.TrimSpace(opts.Model)
	if modelName != "" {
		patchedSettings, err = setJSONCPath(patchedSettings, modelName, "model")
		if err != nil {
			return err
		}
	} else {
		patchedSettings, _ = deleteJSONCPath(patchedSettings, "model")
	}

	if len(bytes.TrimSpace(patchedSettings)) == 0 {
		patchedSettings = []byte("{}\n")
	}
	var verify map[string]interface{}
	if err := unmarshalJSONC(patchedSettings, &verify); err != nil {
		return fmt.Errorf("generated Antigravity CLI (agy) config failed JSONC validation: %w", err)
	}

	if err := writeFileAtomic(cfgPath, patchedSettings, 0600); err != nil {
		return err
	}
	if authMode != "vertex-ai" || apiKey != "" {
		_ = removeFileCrossPlatform(activeGCPCredsFilePath("agy"))
	}

	appliedFields := map[string]string{
		"auth_mode":       authMode,
		"model":           modelName,
		"direct_provider": "",
	}
	updateSnapshotAppliedState("agy", "-", appliedFields, nil, preTargetHash, patchedSettings, nil, nil)
	return nil
}

func matchesGatewayURL(content, gatewayURL string) bool {
	cleanURL := strings.TrimRight(strings.TrimSpace(gatewayURL), "/")
	if cleanURL == "" {
		cleanURL = "http://127.0.0.1:8399"
	}
	if strings.Contains(content, cleanURL+"\"") || strings.Contains(content, cleanURL+"/") || strings.Contains(content, cleanURL+"'") {
		return true
	}
	if parsed, err := url.Parse(cleanURL); err == nil && parsed.Port() != "" {
		port := parsed.Port()
		for _, host := range []string{"127.0.0.1:" + port, "localhost:" + port} {
			if strings.Contains(content, host+"\"") || strings.Contains(content, host+"/") || strings.Contains(content, host+"'") {
				return true
			}
		}
	}
	return false
}

func extractTopLevelTomlStringWithPresence(content, key string) (string, bool) {
	body, _ := splitUTF8BOM([]byte(content))
	content = string(body)
	var parsed map[string]interface{}
	if err := toml.Unmarshal(body, &parsed); err == nil {
		rawVal, exists := parsed[key]
		if !exists {
			return "", false
		}
		if val, ok := rawVal.(string); ok {
			return val, true
		}
		return "", true
	}

	states := analyzeTomlLines(strings.Split(content, "\n"))
	for _, st := range states {
		if st.isTableHeader {
			break
		}
		if !st.atTopValueLevel || st.key != key {
			continue
		}
		valPart := strings.TrimSpace(st.rawValue)
		if unquoted, err := strconv.Unquote(valPart); err == nil {
			return unquoted, true
		}
		if hashIdx := strings.Index(valPart, " #"); hashIdx != -1 {
			valPart = strings.TrimSpace(valPart[:hashIdx])
		}
		return strings.Trim(valPart, "\"'"), true
	}
	return "", false
}

func extractTopLevelTomlString(content, key string) string {
	val, _ := extractTopLevelTomlStringWithPresence(content, key)
	return val
}

func extractClaudeActiveModel(m map[string]interface{}) string {
	if m == nil {
		return ""
	}
	if mod, ok := m["model"].(string); ok && strings.TrimSpace(mod) != "" {
		return strings.TrimSpace(mod)
	}
	if envMap, ok := m["env"].(map[string]interface{}); ok {
		for _, k := range []string{"ANTHROPIC_MODEL", "ANTHROPIC_DEFAULT_SONNET_MODEL"} {
			if mod, ok := envMap[k].(string); ok && strings.TrimSpace(mod) != "" {
				return strings.TrimSpace(mod)
			}
		}
	}
	return ""
}

func normalizeOpenCodeModelName(raw string) string {
	raw = strings.TrimSpace(raw)
	raw = strings.TrimPrefix(raw, opencodeProviderKey+"/")
	raw = strings.TrimPrefix(raw, legacyOpencodeProviderKey+"/")
	raw = strings.TrimPrefix(raw, opencodeDirectProviderKey+"/")
	return raw
}

func normalizeOpenClawModelName(raw string) string {
	raw = strings.TrimSpace(raw)
	raw = strings.TrimPrefix(raw, openclawProviderKey+"/")
	raw = strings.TrimPrefix(raw, legacyOpenclawProviderKey+"/")
	raw = strings.TrimPrefix(raw, openclawDirectProviderKey+"/")
	return raw
}

func extractOpenClawPrimaryModel(m map[string]interface{}) string {
	if m == nil {
		return ""
	}
	agentsMap, _ := m["agents"].(map[string]interface{})
	defaultsMap, _ := agentsMap["defaults"].(map[string]interface{})
	modelMap, _ := defaultsMap["model"].(map[string]interface{})
	primary, _ := modelMap["primary"].(string)
	return strings.TrimSpace(primary)
}

func extractOpenClawProviderMap(m map[string]interface{}, provKey string) map[string]interface{} {
	if m == nil {
		return nil
	}
	modelsMap, _ := m["models"].(map[string]interface{})
	provsMap, _ := modelsMap["providers"].(map[string]interface{})
	if provsMap == nil {
		return nil
	}
	prov, _ := provsMap[provKey].(map[string]interface{})
	return prov
}

func extractPiProviderMap(m map[string]interface{}, key string) map[string]interface{} {
	if m == nil {
		return nil
	}
	provsMap, _ := m["providers"].(map[string]interface{})
	if provsMap == nil {
		return nil
	}
	prov, _ := provsMap[key].(map[string]interface{})
	return prov
}

func normalizePiModelName(raw string) string {
	raw = strings.TrimSpace(raw)
	raw = strings.TrimPrefix(raw, piProviderKey+"/")
	raw = strings.TrimPrefix(raw, legacyPiProviderKey+"/")
	raw = strings.TrimPrefix(raw, piDirectProviderKey+"/")
	return raw
}

func inferModelSupportsImage(modelID string) bool {
	lower := strings.ToLower(strings.TrimSpace(modelID))
	if lower == "" {
		return true
	}
	nonVisionMarkers := []string{
		"deepseek-chat", "deepseek-reasoner", "deepseek-r1", "deepseek-v2", "deepseek-v3",
		"text-embedding", "embedding", "embed-", "rerank", "tts-", "whisper",
		"codex-mini", "moderation", "dall-e", "imagen",
	}
	for _, marker := range nonVisionMarkers {
		if strings.Contains(lower, marker) {
			return false
		}
	}
	return true
}

func modelInputModalities(modelID string) []string {
	if inferModelSupportsImage(modelID) {
		return []string{"text", "image"}
	}
	return []string{"text"}
}

func buildPiModelEntry(mName string) map[string]interface{} {
	return map[string]interface{}{
		"id":    mName,
		"name":  mName,
		"input": modelInputModalities(mName),
	}
}

func readPiSettingsProviderAndModel(settingsPath string) (provider, model string) {
	if settingsPath == "" || !fileExists(settingsPath) {
		return "", ""
	}
	raw, err := os.ReadFile(settingsPath)
	if err != nil || len(bytes.TrimSpace(raw)) == 0 {
		return "", ""
	}
	var m map[string]interface{}
	if unmarshalJSONC(raw, &m) != nil || m == nil {
		return "", ""
	}
	if p, ok := m["defaultProvider"].(string); ok {
		provider = strings.TrimSpace(p)
	}
	if mod, ok := m["defaultModel"].(string); ok {
		model = strings.TrimSpace(mod)
	}
	return provider, model
}

func ListAgents(gatewayURL string) ([]model.AgentInfo, error) {
	agentMu.Lock()
	defer agentMu.Unlock()
	return listAgentsLocked(gatewayURL)
}

func activeDirectProviderFromSnapshotLocked(agentID string) string {
	if snap, ok := loadExistingSnapshotLocked(agentID); ok && snap.LastAppliedFields != nil {
		return strings.TrimSpace(snap.LastAppliedFields["direct_provider"])
	}
	return ""
}

func activeBaseURLFromSnapshotLocked(agentID string) string {
	if snap, ok := loadExistingSnapshotLocked(agentID); ok && snap.LastAppliedFields != nil {
		return strings.TrimSpace(snap.LastAppliedFields["base_url"])
	}
	return ""
}

func extractLiveAgentBaseURL(agentID string, raw []byte) string {
	body, _ := splitUTF8BOM(raw)
	if len(bytes.TrimSpace(body)) == 0 {
		return ""
	}
	switch agentID {
	case "codex":
		var parsed map[string]interface{}
		if toml.Unmarshal(body, &parsed) == nil && parsed != nil {
			if mp, _ := parsed["model_provider"].(string); mp != "" {
				if provs, ok := parsed["model_providers"].(map[string]interface{}); ok {
					if pMap, ok := provs[mp].(map[string]interface{}); ok {
						if bu, _ := pMap["base_url"].(string); strings.TrimSpace(bu) != "" {
							return strings.TrimSpace(bu)
						}
					}
				}
			}
			if obu, _ := parsed["openai_base_url"].(string); strings.TrimSpace(obu) != "" {
				return strings.TrimSpace(obu)
			}
		}
	case "claude":
		var m map[string]interface{}
		if unmarshalJSONC(body, &m) == nil && m != nil {
			if envMap, ok := m["env"].(map[string]interface{}); ok {
				if bu, _ := envMap["ANTHROPIC_BASE_URL"].(string); strings.TrimSpace(bu) != "" {
					return strings.TrimSpace(bu)
				}
			}
		}
	case "opencode":
		var m map[string]interface{}
		if unmarshalJSONC(body, &m) == nil && m != nil {
			mod, _ := m["model"].(string)
			mod = strings.TrimSpace(mod)
			if provMap, ok := m["provider"].(map[string]interface{}); ok {
				var order []string
				if prefix, _, hasSlash := strings.Cut(mod, "/"); hasSlash && prefix != "" {
					order = append(order, prefix)
				} else {
					order = []string{opencodeProviderKey, opencodeDirectProviderKey, "openai"}
				}
				for _, pk := range order {
					if pObj, ok := provMap[pk].(map[string]interface{}); ok {
						if opts, ok := pObj["options"].(map[string]interface{}); ok {
							if bu, _ := opts["baseURL"].(string); strings.TrimSpace(bu) != "" {
								return strings.TrimSpace(bu)
							}
						}
					}
				}
			}
			if legacyBase, _ := m["baseURL"].(string); strings.TrimSpace(legacyBase) != "" {
				return strings.TrimSpace(legacyBase)
			}
		}
	case "openclaw":
		var m map[string]interface{}
		if unmarshalJSONC(body, &m) == nil && m != nil {
			primary := extractOpenClawPrimaryModel(m)
			var order []string
			if prefix, _, hasSlash := strings.Cut(primary, "/"); hasSlash && prefix != "" {
				order = append(order, prefix)
			} else {
				order = []string{openclawProviderKey, openclawDirectProviderKey}
			}
			for _, pk := range order {
				if pObj := extractOpenClawProviderMap(m, pk); pObj != nil {
					if bu, _ := pObj["baseUrl"].(string); strings.TrimSpace(bu) != "" {
						return strings.TrimSpace(bu)
					}
				}
			}
		}
	case "hermes":
		if parsed, err := parseHermesModelYAML(body); err == nil {
			if strings.TrimSpace(parsed.BaseURL) != "" {
				return strings.TrimSpace(parsed.BaseURL)
			}
		}
	case "pi":
		var m map[string]interface{}
		if unmarshalJSONC(body, &m) == nil && m != nil {
			dp, _ := readPiSettingsProviderAndModel(GetPiSettingsConfigPath())
			var order []string
			if dp != "" {
				order = append(order, dp)
			}
			for _, k := range []string{piProviderKey, piDirectProviderKey} {
				if k != dp {
					order = append(order, k)
				}
			}
			for _, pk := range order {
				if pObj := extractPiProviderMap(m, pk); pObj != nil {
					if bu, _ := pObj["baseUrl"].(string); strings.TrimSpace(bu) != "" {
						return strings.TrimSpace(bu)
					}
				}
			}
		}
	case "agy":
		var m map[string]interface{}
		if unmarshalJSONC(body, &m) == nil && m != nil {
			if envMap, ok := m["env"].(map[string]interface{}); ok {
				for _, k := range []string{"GOOGLE_GEMINI_BASE_URL", "GEMINI_BASE_URL", "GOOGLE_VERTEX_BASE_URL"} {
					if bu := jsonEnvString(envMap, k); bu != "" {
						return bu
					}
				}
			}
			if bu, _ := m["baseUrl"].(string); strings.TrimSpace(bu) != "" {
				return strings.TrimSpace(bu)
			}
		}
	}
	return ""
}

func findAgyReverseProxySettingInMap(m map[string]interface{}) string {
	if m == nil {
		return ""
	}
	if bu, _ := m["baseUrl"].(string); strings.TrimSpace(bu) != "" {
		return "baseUrl"
	}
	if envMap, ok := m["env"].(map[string]interface{}); ok {
		for _, k := range []string{"GOOGLE_GEMINI_BASE_URL", "GEMINI_BASE_URL", "GOOGLE_VERTEX_BASE_URL"} {
			if jsonEnvString(envMap, k) != "" {
				return k
			}
		}
	}
	return ""
}

func findAgyReverseProxySetting(cfgPath string) string {
	if !fileExists(cfgPath) {
		return ""
	}
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		return ""
	}
	var m map[string]interface{}
	if unmarshalJSONC(raw, &m) != nil {
		return ""
	}
	return findAgyReverseProxySettingInMap(m)
}

func isAgyAuthReadyForMode(inspect ConfigOnlyInspect) bool {
	var m map[string]interface{}
	var envMap map[string]interface{}
	var modelProvider string
	if fileExists(inspect.ConfigPath) {
		if raw, err := os.ReadFile(inspect.ConfigPath); err == nil {
			if unmarshalJSONC(raw, &m) == nil && m != nil {
				modelProvider, _ = m["modelProvider"].(string)
				modelProvider = strings.TrimSpace(modelProvider)
				envMap, _ = m["env"].(map[string]interface{})
			}
		}
	}
	switch strings.TrimSpace(inspect.AuthMode) {
	case "gemini-api-key":
		return strings.EqualFold(modelProvider, "gemini") &&
			(jsonEnvString(envMap, "GEMINI_API_KEY") != "" || jsonEnvString(envMap, "GOOGLE_API_KEY") != "")
	case "oauth-personal":
		return modelProvider == "" && inspect.HasOAuthCreds
	case "vertex-ai":
		if !strings.EqualFold(modelProvider, "gemini") || !isTruthyEnvFlag(envMap, "GOOGLE_GENAI_USE_VERTEXAI") {
			return false
		}
		if jsonEnvString(envMap, "GOOGLE_API_KEY") != "" || strings.TrimSpace(inspect.GoogleProject) != "" {
			return true
		}
		if creds := jsonEnvString(envMap, "GOOGLE_APPLICATION_CREDENTIALS"); creds != "" && fileExists(creds) {
			return true
		}
		return false
	default:
		return false
	}
}

func listAgentsLocked(gatewayURL string) ([]model.AgentInfo, error) {
	var agents []model.AgentInfo
	runningCounts := detectRunningAgentSessions()

	codexPath := GetCodexConfigPath()
	codexStatus := "unconfigured"
	codexModel := ""
	codexBaseURL := ""
	codexBackup := hasGatewayBackup("codex", codexPath)

	var codexRaw []byte
	if fileExists(codexPath) {
		if data, err := os.ReadFile(codexPath); err == nil {
			codexRaw = data
			if isAgentPointedAtGateway("codex", data, gatewayURL) {
				codexStatus = "configured"
			}
			codexModel = extractTopLevelTomlString(string(data), "model")
			codexBaseURL = extractLiveAgentBaseURL("codex", data)
		}
	}
	codexCliPath, codexCliFound := FindCLI("codex")
	codexDirectProv := ""
	codexMode := "none"
	if codexStatus == "configured" {
		codexMode = "gateway"
	} else if dp := activeDirectProviderFromSnapshotLocked("codex"); dp != "" &&
		isAgentPointedAtDirectProvider("codex", codexRaw, gatewayURL, activeBaseURLFromSnapshotLocked("codex")) {
		codexDirectProv = dp
		codexMode = "direct_provider"
		codexStatus = "configured"
		if codexBaseURL == "" {
			codexBaseURL = activeBaseURLFromSnapshotLocked("codex")
		}
	}
	agents = append(agents, model.AgentInfo{
		ID:              "codex",
		Name:            "Codex",
		ConfigPath:      codexPath,
		Status:          codexStatus,
		IntegrationMode: IntegrationModeProxy,
		SupportsProxy:   true,
		ActiveMode:      codexMode,
		ActiveProvider:  codexDirectProv,
		ActiveModel:     codexModel,
		ActiveBaseURL:   codexBaseURL,
		BackupExists:    codexBackup,
		CliInstalled:    codexCliFound,
		CliPath:         codexCliPath,
	})

	claudePath := GetClaudeConfigPath()
	claudeStatus := "unconfigured"
	claudeModel := ""
	claudeBaseURL := ""
	claudeBackup := hasGatewayBackup("claude", claudePath)
	var claudeRaw []byte
	if fileExists(claudePath) {
		if data, err := os.ReadFile(claudePath); err == nil {
			claudeRaw = data
			if isAgentPointedAtGateway("claude", data, gatewayURL) {
				claudeStatus = "configured"
			}
			var m map[string]interface{}
			if unmarshalJSONC(data, &m) == nil {
				claudeModel = extractClaudeActiveModel(m)
			}
			claudeBaseURL = extractLiveAgentBaseURL("claude", data)
		}
	}
	claudeCliPath, claudeCliFound := FindCLI("claude")
	claudeDirectProv := ""
	claudeMode := "none"
	if claudeStatus == "configured" {
		claudeMode = "gateway"
	} else if dp := activeDirectProviderFromSnapshotLocked("claude"); dp != "" &&
		isAgentPointedAtDirectProvider("claude", claudeRaw, gatewayURL, activeBaseURLFromSnapshotLocked("claude")) {
		claudeDirectProv = dp
		claudeMode = "direct_provider"
		claudeStatus = "configured"
		if claudeBaseURL == "" {
			claudeBaseURL = activeBaseURLFromSnapshotLocked("claude")
		}
	}
	agents = append(agents, model.AgentInfo{
		ID:              "claude",
		Name:            "Claude Code",
		ConfigPath:      claudePath,
		Status:          claudeStatus,
		IntegrationMode: IntegrationModeProxy,
		SupportsProxy:   true,
		ActiveMode:      claudeMode,
		ActiveProvider:  claudeDirectProv,
		ActiveModel:     claudeModel,
		ActiveBaseURL:   claudeBaseURL,
		BackupExists:    claudeBackup,
		CliInstalled:    claudeCliFound,
		CliPath:         claudeCliPath,
	})

	opencodePath := resolveOpenCodeActiveTargetPath()
	opencodeStatus := "unconfigured"
	opencodeModel := ""
	opencodeBaseURL := ""
	opencodeBackup := hasGatewayBackup("opencode", opencodePath)
	var opencodeRaw []byte
	if fileExists(opencodePath) {
		if data, err := os.ReadFile(opencodePath); err == nil {
			opencodeRaw = data
			if isAgentPointedAtGateway("opencode", data, gatewayURL) {
				opencodeStatus = "configured"
			}
			var m map[string]interface{}
			if unmarshalJSONC(data, &m) == nil {
				if mod, ok := m["model"].(string); ok {
					opencodeModel = normalizeOpenCodeModelName(mod)
				}
			}
			opencodeBaseURL = extractLiveAgentBaseURL("opencode", data)
		}
	}
	opencodeCliPath, opencodeCliFound := FindCLI("opencode")
	opencodeDirectProv := ""
	opencodeMode := "none"
	if opencodeStatus == "configured" {
		opencodeMode = "gateway"
	} else if dp := activeDirectProviderFromSnapshotLocked("opencode"); dp != "" &&
		isAgentPointedAtDirectProvider("opencode", opencodeRaw, gatewayURL, activeBaseURLFromSnapshotLocked("opencode")) {
		opencodeDirectProv = dp
		opencodeMode = "direct_provider"
		opencodeStatus = "configured"
		if opencodeBaseURL == "" {
			opencodeBaseURL = activeBaseURLFromSnapshotLocked("opencode")
		}
	}
	agents = append(agents, model.AgentInfo{
		ID:              "opencode",
		Name:            "OpenCode",
		ConfigPath:      opencodePath,
		Status:          opencodeStatus,
		IntegrationMode: IntegrationModeProxy,
		SupportsProxy:   true,
		ActiveMode:      opencodeMode,
		ActiveProvider:  opencodeDirectProv,
		ActiveModel:     opencodeModel,
		ActiveBaseURL:   opencodeBaseURL,
		BackupExists:    opencodeBackup,
		CliInstalled:    opencodeCliFound,
		CliPath:         opencodeCliPath,
	})

	agyInspect := inspectAgyStateInternal()
	var agyRaw []byte
	if fileExists(agyInspect.ConfigPath) {
		agyRaw, _ = os.ReadFile(agyInspect.ConfigPath)
	}
	agyStatus := "unconfigured"
	agyAuthReady := agyInspect.AuthMode != "" && isAgyAuthReadyForMode(agyInspect)
	agyBaseURL := extractLiveAgentBaseURL("agy", agyRaw)
	agyBackup := hasGatewayBackup("agy", agyInspect.ConfigPath)
	agyCliPath, agyCliFound := FindCLI("agy")
	agyDirectProv := ""
	agyMode := "none"
	if isAgentPointedAtGateway("agy", agyRaw, gatewayURL) {
		agyStatus = "configured"
		agyMode = "gateway"
		agyAuthReady = true
	} else if dp := activeDirectProviderFromSnapshotLocked("agy"); dp != "" && isAgyPointedAtDirectProviderLocked(agyInspect, gatewayURL) {
		agyDirectProv = dp
		agyMode = "direct_provider"
		if agyAuthReady {
			agyStatus = "configured"
		}
		if agyBaseURL == "" {
			agyBaseURL = activeBaseURLFromSnapshotLocked("agy")
		}
	} else if agyAuthReady {
		agyStatus = "configured"
		agyMode = "config_only"
	}
	agents = append(agents, model.AgentInfo{
		ID:              "agy",
		Name:            "Antigravity CLI (agy)",
		ConfigPath:      agyInspect.ConfigPath,
		Status:          agyStatus,
		IntegrationMode: IntegrationModeProxy,
		SupportsProxy:   true,
		ActiveMode:      agyMode,
		ActiveProvider:  agyDirectProv,
		ActiveModel:     agyInspect.Model,
		ActiveBaseURL:   agyBaseURL,
		AuthConfigured:  agyAuthReady,
		AuthMode:        agyInspect.AuthMode,
		MaskedAPIKey:    agyInspect.MaskedAPIKey,
		BackupExists:    agyBackup,
		CliInstalled:    agyCliFound,
		CliPath:         agyCliPath,
	})

	openclawPath := GetOpenClawConfigPath()
	openclawStatus := "unconfigured"
	openclawModel := ""
	openclawBaseURL := ""
	openclawBackup := hasGatewayBackup("openclaw", openclawPath)
	var openclawRaw []byte
	if fileExists(openclawPath) {
		if data, err := os.ReadFile(openclawPath); err == nil {
			openclawRaw = data
			if isAgentPointedAtGateway("openclaw", data, gatewayURL) {
				openclawStatus = "configured"
			}
			var m map[string]interface{}
			if unmarshalJSONC(data, &m) == nil && m != nil {
				openclawModel = normalizeOpenClawModelName(extractOpenClawPrimaryModel(m))
			}
			openclawBaseURL = extractLiveAgentBaseURL("openclaw", data)
		}
	}
	openclawCliPath, openclawCliFound := FindCLI("openclaw")
	openclawDirectProv := ""
	openclawMode := "none"
	if openclawStatus == "configured" {
		openclawMode = "gateway"
	} else if dp := activeDirectProviderFromSnapshotLocked("openclaw"); dp != "" &&
		isAgentPointedAtDirectProvider("openclaw", openclawRaw, gatewayURL, activeBaseURLFromSnapshotLocked("openclaw")) {
		openclawDirectProv = dp
		openclawMode = "direct_provider"
		openclawStatus = "configured"
		if openclawBaseURL == "" {
			openclawBaseURL = activeBaseURLFromSnapshotLocked("openclaw")
		}
	}
	agents = append(agents, model.AgentInfo{
		ID:              "openclaw",
		Name:            "OpenClaw",
		ConfigPath:      openclawPath,
		Status:          openclawStatus,
		IntegrationMode: IntegrationModeProxy,
		SupportsProxy:   true,
		ActiveMode:      openclawMode,
		ActiveProvider:  openclawDirectProv,
		ActiveModel:     openclawModel,
		ActiveBaseURL:   openclawBaseURL,
		BackupExists:    openclawBackup,
		CliInstalled:    openclawCliFound,
		CliPath:         openclawCliPath,
	})

	hermesPath := GetHermesConfigPath()
	hermesStatus := "unconfigured"
	hermesModel := ""
	hermesBaseURL := ""
	hermesBackup := hasGatewayBackup("hermes", hermesPath)
	var hermesRaw []byte
	if fileExists(hermesPath) {
		if data, err := os.ReadFile(hermesPath); err == nil {
			hermesRaw = data
			if isAgentPointedAtGateway("hermes", data, gatewayURL) {
				hermesStatus = "configured"
			}
			if parsed, pErr := parseHermesModelYAML(data); pErr == nil {
				if parsed.IsScalar {
					hermesModel = parsed.ScalarValue
				} else {
					hermesModel = parsed.Default
				}
				hermesBaseURL = strings.TrimSpace(parsed.BaseURL)
			}
		}
	}
	hermesCliPath, hermesCliFound := FindCLI("hermes")
	hermesDirectProv := ""
	hermesMode := "none"
	if hermesStatus == "configured" {
		hermesMode = "gateway"
	} else if dp := activeDirectProviderFromSnapshotLocked("hermes"); dp != "" &&
		isAgentPointedAtDirectProvider("hermes", hermesRaw, gatewayURL, activeBaseURLFromSnapshotLocked("hermes")) {
		hermesDirectProv = dp
		hermesMode = "direct_provider"
		hermesStatus = "configured"
		if hermesBaseURL == "" {
			hermesBaseURL = activeBaseURLFromSnapshotLocked("hermes")
		}
	}
	agents = append(agents, model.AgentInfo{
		ID:              "hermes",
		Name:            "Hermes Agent",
		ConfigPath:      hermesPath,
		Status:          hermesStatus,
		IntegrationMode: IntegrationModeProxy,
		SupportsProxy:   true,
		ActiveMode:      hermesMode,
		ActiveProvider:  hermesDirectProv,
		ActiveModel:     hermesModel,
		ActiveBaseURL:   hermesBaseURL,
		BackupExists:    hermesBackup,
		CliInstalled:    hermesCliFound,
		CliPath:         hermesCliPath,
	})

	piModelsPath := GetPiModelsConfigPath()
	piSettingsPath := GetPiSettingsConfigPath()
	piStatus := "unconfigured"
	piModel := ""
	piBaseURL := ""
	piBackup := hasGatewayBackup("pi", piModelsPath)
	var piRaw []byte
	if fileExists(piModelsPath) {
		if data, err := os.ReadFile(piModelsPath); err == nil {
			piRaw = data
			if isAgentPointedAtGateway("pi", data, gatewayURL) {
				piStatus = "configured"
			}
			piBaseURL = extractLiveAgentBaseURL("pi", data)
		}
	}
	if _, dm := readPiSettingsProviderAndModel(piSettingsPath); dm != "" {
		piModel = normalizePiModelName(dm)
	}
	piCliPath, piCliFound := FindCLI("pi")
	piDirectProv := ""
	piMode := "none"
	if piStatus == "configured" {
		piMode = "gateway"
	} else if dp := activeDirectProviderFromSnapshotLocked("pi"); dp != "" &&
		isAgentPointedAtDirectProvider("pi", piRaw, gatewayURL, activeBaseURLFromSnapshotLocked("pi")) {
		piDirectProv = dp
		piMode = "direct_provider"
		piStatus = "configured"
		if piBaseURL == "" {
			piBaseURL = activeBaseURLFromSnapshotLocked("pi")
		}
	}
	agents = append(agents, model.AgentInfo{
		ID:              "pi",
		Name:            "Pi",
		ConfigPath:      piModelsPath,
		Status:          piStatus,
		IntegrationMode: IntegrationModeProxy,
		SupportsProxy:   true,
		ActiveMode:      piMode,
		ActiveProvider:  piDirectProv,
		ActiveModel:     piModel,
		ActiveBaseURL:   piBaseURL,
		BackupExists:    piBackup,
		CliInstalled:    piCliFound,
		CliPath:         piCliPath,
	})

	for i := range agents {
		primary, alt, docsURL := GetInstallGuideForOS(agents[i].ID, runtime.GOOS)
		agents[i].HostOS = runtime.GOOS
		agents[i].InstallCommand = primary
		agents[i].InstallAlt = alt
		agents[i].InstallURL = docsURL
		agents[i].RunningSessions = runningCounts[agents[i].ID]
	}

	return agents, nil
}

type tomlLineInfo struct {
	atTopValueLevel bool
	isTableHeader   bool
	tableHeader     string
	key             string
	rawValue        string
}

func parseTomlHeaderCandidate(trimmed string) (string, bool) {
	if !strings.HasPrefix(trimmed, "[") {
		return "", false
	}
	inBasic := false
	inLiteral := false
	escaped := false
	endBracket := -1
	for i := 0; i < len(trimmed); i++ {
		ch := trimmed[i]
		if inBasic {
			if escaped {
				escaped = false
				continue
			}
			if ch == '\\' {
				escaped = true
				continue
			}
			if ch == '"' {
				inBasic = false
			}
			continue
		}
		if inLiteral {
			if ch == '\'' {
				inLiteral = false
			}
			continue
		}
		if ch == '"' {
			inBasic = true
			continue
		}
		if ch == '\'' {
			inLiteral = true
			continue
		}
		if ch == '#' {
			trimmed = strings.TrimSpace(trimmed[:i])
			break
		}
		if ch == '=' {
			return "", false
		}
		if ch == ']' {
			endBracket = i
		}
	}
	if endBracket == len(trimmed)-1 && len(trimmed) >= 3 {
		return trimmed, true
	}
	return "", false
}

func analyzeTomlLines(lines []string) []tomlLineInfo {
	infos := make([]tomlLineInfo, len(lines))
	inMultiBasic := false
	inMultiLiteral := false
	bracketDepth := 0
	braceDepth := 0

	for idx, line := range lines {
		atTop := !inMultiBasic && !inMultiLiteral && bracketDepth == 0 && braceDepth == 0
		info := tomlLineInfo{atTopValueLevel: atTop}

		trimmed := strings.TrimSpace(line)
		if atTop && trimmed != "" && !strings.HasPrefix(trimmed, "#") {
			if hdr, ok := parseTomlHeaderCandidate(trimmed); ok {
				info.isTableHeader = true
				info.tableHeader = hdr
				infos[idx] = info
				continue
			}
			if eqIdx := findTopLevelEquals(line); eqIdx > 0 {
				rawKey := strings.TrimSpace(line[:eqIdx])
				info.key = strings.Trim(rawKey, "\"'")
				info.rawValue = line[eqIdx+1:]
			}
		}

		inSingleBasic := false
		inSingleLiteral := false
		escaped := false
		for i := 0; i < len(line); i++ {
			ch := line[i]
			if inMultiBasic {
				if escaped {
					escaped = false
					continue
				}
				if ch == '\\' {
					escaped = true
					continue
				}
				if strings.HasPrefix(line[i:], `"""`) {
					j := i + 3
					for j < len(line) && line[j] == '"' && (j-i) < 5 {
						j++
					}
					inMultiBasic = false
					i = j - 1
				}
				continue
			}
			if inMultiLiteral {
				if strings.HasPrefix(line[i:], `'''`) {
					j := i + 3
					for j < len(line) && line[j] == '\'' && (j-i) < 5 {
						j++
					}
					inMultiLiteral = false
					i = j - 1
				}
				continue
			}
			if inSingleBasic {
				if escaped {
					escaped = false
					continue
				}
				if ch == '\\' {
					escaped = true
					continue
				}
				if ch == '"' {
					inSingleBasic = false
				}
				continue
			}
			if inSingleLiteral {
				if ch == '\'' {
					inSingleLiteral = false
				}
				continue
			}

			if ch == '#' {
				break
			}
			if strings.HasPrefix(line[i:], `"""`) {
				inMultiBasic = true
				i += 2
				continue
			}
			if strings.HasPrefix(line[i:], `'''`) {
				inMultiLiteral = true
				i += 2
				continue
			}
			if ch == '"' {
				inSingleBasic = true
				continue
			}
			if ch == '\'' {
				inSingleLiteral = true
				continue
			}
			switch ch {
			case '[':
				bracketDepth++
			case ']':
				if bracketDepth > 0 {
					bracketDepth--
				}
			case '{':
				braceDepth++
			case '}':
				if braceDepth > 0 {
					braceDepth--
				}
			}
		}

		infos[idx] = info
	}
	return infos
}

func findTopLevelEquals(line string) int {
	inBasic := false
	inLiteral := false
	escaped := false
	for i := 0; i < len(line); i++ {
		ch := line[i]
		if inBasic {
			if escaped {
				escaped = false
				continue
			}
			if ch == '\\' {
				escaped = true
				continue
			}
			if ch == '"' {
				inBasic = false
			}
			continue
		}
		if inLiteral {
			if ch == '\'' {
				inLiteral = false
			}
			continue
		}
		if ch == '"' {
			inBasic = true
			continue
		}
		if ch == '\'' {
			inLiteral = true
			continue
		}
		if ch == '#' {
			return -1
		}
		if ch == '=' {
			return i
		}
	}
	return -1
}

func statementEndLine(infos []tomlLineInfo, startIdx, limit int) int {
	end := startIdx + 1
	for end < limit && !infos[end].atTopValueLevel {
		end++
	}
	return end
}

func patchTomlConfig(original []byte, updates map[string]string) string {
	content := string(original)
	lines := strings.Split(content, "\n")
	infos := analyzeTomlLines(lines)

	firstSectionIdx := len(lines)
	for idx, info := range infos {
		if info.isTableHeader {
			firstSectionIdx = idx
			break
		}
	}

	foundKeys := make(map[string]bool)
	var rebuiltTop []string
	for i := 0; i < firstSectionIdx; {
		info := infos[i]
		if info.atTopValueLevel && info.key != "" {
			endIdx := statementEndLine(infos, i, firstSectionIdx)
			if newVal, ok := updates[info.key]; ok {
				if !foundKeys[info.key] {
					rebuiltTop = append(rebuiltTop, fmt.Sprintf("%s = %s", info.key, strconv.Quote(newVal)))
					foundKeys[info.key] = true
				}
				i = endIdx
				continue
			}
		}
		rebuiltTop = append(rebuiltTop, lines[i])
		i++
	}

	orderedKeys := []string{"model", "model_provider", "model_catalog_json"}
	for k := range updates {
		exists := false
		for _, okKey := range orderedKeys {
			if okKey == k {
				exists = true
				break
			}
		}
		if !exists {
			orderedKeys = append(orderedKeys, k)
		}
	}

	var toAppend []string
	for _, k := range orderedKeys {
		v, ok := updates[k]
		if ok && !foundKeys[k] {
			toAppend = append(toAppend, fmt.Sprintf("%s = %s", k, strconv.Quote(v)))
		}
	}

	restLines := lines[firstSectionIdx:]
	if len(toAppend) == 0 {
		all := append(rebuiltTop, restLines...)
		return strings.Join(all, "\n")
	}

	if strings.TrimSpace(content) == "" {
		return strings.Join(toAppend, "\n") + "\n"
	}

	if firstSectionIdx < len(lines) {
		insertAt := len(rebuiltTop)
		for insertAt > 0 && strings.TrimSpace(rebuiltTop[insertAt-1]) == "" {
			insertAt--
		}
		newLines := make([]string, 0, len(rebuiltTop)+len(toAppend)+len(restLines)+1)
		newLines = append(newLines, rebuiltTop[:insertAt]...)
		newLines = append(newLines, toAppend...)
		newLines = append(newLines, "")
		newLines = append(newLines, restLines...)
		return strings.Join(newLines, "\n")
	}

	base := strings.TrimRight(strings.Join(rebuiltTop, "\n"), "\n")
	if base == "" {
		return strings.Join(toAppend, "\n") + "\n"
	}
	return base + "\n" + strings.Join(toAppend, "\n") + "\n"
}

func extractTomlTableName(hdr string) string {
	s := strings.TrimSpace(hdr)
	if strings.HasPrefix(s, "[[") && strings.HasSuffix(s, "]]") {
		return strings.TrimSpace(s[2 : len(s)-2])
	}
	if strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") {
		return strings.TrimSpace(s[1 : len(s)-1])
	}
	return s
}

func isSameOrSubTomlTable(hdr, targetHeader string) bool {
	if hdr == targetHeader {
		return true
	}
	hName := extractTomlTableName(hdr)
	tName := extractTomlTableName(targetHeader)
	if tName == "" {
		return false
	}
	return hName == tName || strings.HasPrefix(hName, tName+".")
}

func replaceTomlSection(content string, sectionHeader string, newSectionContent string) string {
	lines := strings.Split(content, "\n")
	infos := analyzeTomlLines(lines)

	// Deletion mode: remove the target table and all its sub-tables (e.g. [model_providers.ai_gateway.http_headers]).
	if strings.TrimSpace(newSectionContent) == "" {
		var out []string
		i := 0
		for i < len(lines) {
			if infos[i].isTableHeader && isSameOrSubTomlTable(infos[i].tableHeader, sectionHeader) {
				j := i + 1
				for j < len(lines) && !infos[j].isTableHeader {
					j++
				}
				for len(out) > 0 && strings.TrimSpace(out[len(out)-1]) == "" &&
					j < len(lines) && strings.TrimSpace(lines[j]) == "" {
					out = out[:len(out)-1]
				}
				i = j
				continue
			}
			out = append(out, lines[i])
			i++
		}
		return strings.Join(out, "\n")
	}

	startIdx := -1
	endIdx := -1
	for i, info := range infos {
		if info.isTableHeader {
			if extractTomlTableName(info.tableHeader) == extractTomlTableName(sectionHeader) {
				startIdx = i
			} else if startIdx != -1 {
				endIdx = i
				break
			}
		}
	}
	if startIdx != -1 {
		if endIdx == -1 {
			endIdx = len(lines)
		}
		var newLines []string
		newLines = append(newLines, lines[:startIdx]...)
		newLines = append(newLines, strings.TrimRight(newSectionContent, "\n"))
		newLines = append(newLines, lines[endIdx:]...)
		return strings.Join(newLines, "\n")
	}
	if strings.TrimSpace(content) == "" {
		return strings.TrimRight(newSectionContent, "\n") + "\n"
	}
	return strings.TrimRight(content, "\n") + "\n\n" + strings.TrimRight(newSectionContent, "\n") + "\n"
}

func removeTopLevelTomlKeys(original []byte, keys []string) string {
	keySet := make(map[string]bool, len(keys))
	for _, k := range keys {
		keySet[k] = true
	}
	lines := strings.Split(string(original), "\n")
	infos := analyzeTomlLines(lines)

	firstSectionIdx := len(lines)
	for idx, info := range infos {
		if info.isTableHeader {
			firstSectionIdx = idx
			break
		}
	}

	out := make([]string, 0, len(lines))
	for i := 0; i < firstSectionIdx; {
		info := infos[i]
		if info.atTopValueLevel && info.key != "" && keySet[info.key] {
			i = statementEndLine(infos, i, firstSectionIdx)
			continue
		}
		out = append(out, lines[i])
		i++
	}
	out = append(out, lines[firstSectionIdx:]...)
	return strings.Join(out, "\n")
}

func ApplyAgent(agentID, gatewayURL, defaultModel string) error {
	return ApplyAgentWithOptions(agentID, ApplyOptions{
		GatewayURL:   gatewayURL,
		DefaultModel: defaultModel,
	})
}

func removeAgentFromQuitStateLocked(agentID string) {
	p := quitStatePath()
	raw, err := os.ReadFile(p)
	if err != nil {
		return
	}
	var st quitRestoredState
	if json.Unmarshal(raw, &st) != nil {
		return
	}
	filtered := make([]quitRestoredEntry, 0, len(st.Agents))
	for _, entry := range st.Agents {
		if entry.AgentID != agentID {
			filtered = append(filtered, entry)
		}
	}
	if len(filtered) == 0 {
		_ = os.Remove(p)
		return
	}
	st.Agents = filtered
	if b, err := json.MarshalIndent(st, "", "  "); err == nil {
		_ = writeFileAtomic(p, b, 0600)
	}
}

func ApplyAgentWithOptions(agentID string, opts ApplyOptions) error {
	agentMu.Lock()
	defer agentMu.Unlock()
	return applyAgentWithOptionsLocked(agentID, opts)
}

func applyAgentWithOptionsLocked(agentID string, opts ApplyOptions) error {
	agentID = normalizeAgentID(agentID)
	if IsConfigOnlyAgent(agentID) {
		return fmt.Errorf("%s only supports official credential/config management", agentID)
	}

	gatewayURL := opts.GatewayURL
	if gatewayURL == "" {
		gatewayURL = "http://127.0.0.1:8399"
	}
	defaultModel := strings.TrimSpace(opts.DefaultModel)
	if defaultModel == "" {
		defaultModel = "gemini-4-carbon"
	}
	cleanGatewayURL := strings.TrimRight(strings.TrimSpace(gatewayURL), "/")
	bearerToken := strings.TrimSpace(opts.APIKey)
	if bearerToken == "" {
		bearerToken = "PROXY_MANAGED"
	}
	modelList := buildOrderedModelList(defaultModel, opts.Models)
	contractKey := computeApplyContractKey(agentID, cleanGatewayURL, defaultModel, bearerToken, modelList)
	removeAgentFromQuitStateLocked(agentID)

	switch agentID {
	case "codex":
		p := GetCodexConfigPath()
		codexDir := filepath.Dir(p)
		authP := filepath.Join(codexDir, "auth.json")

		var existingContent []byte
		hasBOM := false
		preTargetHash := ""
		if fileExists(p) {
			raw, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			preTargetHash = sha256Hex(raw)
			// Fast path: skip disk writes when contract, file hash, and catalog are unchanged.
			if snap, ok := loadExistingSnapshotLocked("codex"); ok &&
				snap.LastContractKey == contractKey &&
				snap.LastAppliedHash == preTargetHash &&
				fileExists(getCodexGatewayCatalogPath()) {
				return nil
			}
			existingContent, hasBOM = splitUTF8BOM(raw)
			if len(strings.TrimSpace(string(existingContent))) > 0 {
				var check map[string]interface{}
				if err := toml.Unmarshal(existingContent, &check); err != nil {
					return fmt.Errorf("failed to parse existing %s; aborted write to protect original file: %w", p, err)
				}
			}
		}

		if err := os.MkdirAll(codexDir, 0755); err != nil {
			return err
		}
		// Snapshot config.toml and auth.json before first takeover; never delete ~/.codex/auth.json on disk.
		if err := ensureSnapshot("codex", p, cleanGatewayURL, authP); err != nil {
			return fmt.Errorf("failed to create Codex config snapshot: %w", err)
		}

		cleanedInput := removeTopLevelTomlKeys(existingContent, []string{"openai_base_url"})
		catalogPath := getCodexGatewayCatalogPath()

		patched := patchTomlConfig([]byte(cleanedInput), map[string]string{
			"model":              defaultModel,
			"model_provider":     codexProviderKey,
			"model_catalog_json": catalogPath,
		})
		patched = replaceTomlSection(patched, "[model_providers."+legacyCodexProvider+"]", "")
		patched = replaceTomlSection(patched, "[model_providers."+codexDirectProviderKey+"]", "")

		providerTable := fmt.Sprintf(
			"[model_providers.%s]\nname = \"Lapwing\"\nbase_url = %s\nwire_api = \"responses\"\nexperimental_bearer_token = %s\n",
			codexProviderKey,
			strconv.Quote(cleanGatewayURL+"/v1"),
			strconv.Quote(bearerToken),
		)
		patched = replaceTomlSection(patched, "[model_providers."+codexProviderKey+"]", providerTable)
		patched = replaceTomlSection(patched, "[model_providers."+legacyCodexProviderAIGateway+"]", "")
		patched = replaceTomlSection(patched, "[model_providers."+legacyCodexProvider+"]", "")

		var verify map[string]interface{}
		if err := toml.Unmarshal([]byte(patched), &verify); err != nil {
			return fmt.Errorf("generated Codex TOML config failed validation; write aborted: %w", err)
		}

		if err := syncCodexModelsCatalogLocked(modelList); err != nil {
			return fmt.Errorf("failed to sync Codex models catalog: %w", err)
		}
		finalBytes := prependBOMIfNeeded([]byte(patched), hasBOM)
		if err := writeFileAtomic(p, finalBytes, 0600); err != nil {
			return err
		}
		appliedFields := map[string]string{
			"model":              defaultModel,
			"model_provider":     codexProviderKey,
			"model_catalog_json": catalogPath,
			"base_url":           cleanGatewayURL + "/v1",
			"direct_provider":    "",
			"custom_base_url":    "",
			"provider_base_url":  "",
		}
		updateSnapshotAppliedState("codex", contractKey, appliedFields, nil, preTargetHash, finalBytes, nil, nil)
		return nil

	case "claude":
		p := GetClaudeConfigPath()
		onboardingPath := getClaudeOnboardingStatePath()

		if err := ensureSnapshot("claude", p, cleanGatewayURL, onboardingPath); err != nil {
			return fmt.Errorf("failed to create Claude Code config snapshot: %w", err)
		}

		var rawBytes []byte
		preTargetHash := ""
		if fileExists(p) {
			var err error
			rawBytes, err = os.ReadFile(p)
			if err != nil {
				return err
			}
			preTargetHash = sha256Hex(rawBytes)
			if snap, ok := loadExistingSnapshotLocked("claude"); ok &&
				snap.LastContractKey == contractKey &&
				snap.LastAppliedHash == preTargetHash {
				return nil
			}
			body, _ := splitUTF8BOM(rawBytes)
			if len(strings.TrimSpace(string(body))) > 0 {
				var check map[string]interface{}
				if err := unmarshalJSONC(rawBytes, &check); err != nil {
					return fmt.Errorf("failed to parse existing %s; aborted write to protect original file: %w", p, err)
				}
			}
		}

		patched := rawBytes
		var err error
		if defaultModel != "" {
			patched, err = setJSONCPath(patched, defaultModel, "model")
			if err != nil {
				return err
			}
		}
		patched, err = setJSONCPath(patched, cleanGatewayURL, "env", "ANTHROPIC_BASE_URL")
		if err != nil {
			return err
		}
		patched, err = setJSONCPath(patched, bearerToken, "env", "ANTHROPIC_AUTH_TOKEN")
		if err != nil {
			return err
		}
		// Remove conflicting auth/cloud-override env vars and ANTHROPIC_MODEL (which locks /model); originals are in FieldStash.
		for _, asideKey := range []string{
			"ANTHROPIC_API_KEY",
			"ANTHROPIC_MODEL",
			"CLAUDE_CODE_USE_BEDROCK",
			"CLAUDE_CODE_USE_VERTEX",
			"CLAUDE_CODE_USE_FOUNDRY",
			"ANTHROPIC_BEDROCK_BASE_URL",
			"ANTHROPIC_VERTEX_BASE_URL",
			"ANTHROPIC_FOUNDRY_BASE_URL",
			"ANTHROPIC_VERTEX_PROJECT_ID",
			"CLOUD_ML_REGION",
			"GOOGLE_APPLICATION_CREDENTIALS",
		} {
			patched, err = deleteJSONCPath(patched, "env", asideKey)
			if err != nil {
				return err
			}
		}
		if defaultModel != "" {
			for _, tierKey := range []string{
				"ANTHROPIC_SMALL_FAST_MODEL",
				"ANTHROPIC_DEFAULT_SONNET_MODEL",
				"ANTHROPIC_DEFAULT_OPUS_MODEL",
				"ANTHROPIC_DEFAULT_HAIKU_MODEL",
			} {
				patched, err = setJSONCPath(patched, defaultModel, "env", tierKey)
				if err != nil {
					return err
				}
			}
		}

		if err := writeFileAtomic(p, patched, 0600); err != nil {
			return err
		}

		preExtraHashes := make(map[string]string)
		if obPre, obPreErr := os.ReadFile(onboardingPath); obPreErr == nil {
			preExtraHashes[onboardingPath] = sha256Hex(obPre)
		}
		injectedOnboarding, err := ensureClaudeOnboardingFlag(onboardingPath)
		if err != nil {
			return err
		}
		extraHashes := make(map[string]string)
		if obBytes, obErr := os.ReadFile(onboardingPath); obErr == nil {
			extraHashes[onboardingPath] = sha256Hex(obBytes)
		}
		appliedFields := map[string]string{
			"model":             defaultModel,
			"base_url":          cleanGatewayURL,
			"direct_provider":   "",
			"custom_base_url":   "",
			"provider_base_url": "",
		}
		updateSnapshotAppliedState("claude", contractKey, appliedFields, &injectedOnboarding, preTargetHash, patched, preExtraHashes, extraHashes)
		return nil

	case "opencode":
		p := resolveOpenCodeActiveTargetPath()
		isStrictJSONTarget := strings.HasSuffix(strings.ToLower(p), ".json")
		if err := ensureSnapshot("opencode", p, cleanGatewayURL); err != nil {
			return fmt.Errorf("failed to create OpenCode config snapshot: %w", err)
		}

		var rawBytes []byte
		var existingMap map[string]interface{}
		preTargetHash := ""
		if fileExists(p) {
			var err error
			rawBytes, err = os.ReadFile(p)
			if err != nil {
				return err
			}
			preTargetHash = sha256Hex(rawBytes)
			if snap, ok := loadExistingSnapshotLocked("opencode"); ok &&
				snap.LastContractKey == contractKey &&
				snap.LastAppliedHash == preTargetHash {
				return nil
			}
			body, _ := splitUTF8BOM(rawBytes)
			if len(strings.TrimSpace(string(body))) > 0 {
				if err := unmarshalJSONC(rawBytes, &existingMap); err != nil {
					return fmt.Errorf("failed to parse existing %s; aborted write to protect original file: %w", p, err)
				}
			}
		}

		patched := rawBytes
		var err error
		if existingMap == nil || existingMap["$schema"] == nil {
			patched, err = setJSONCPath(patched, openCodeSchemaURL, "$schema")
			if err != nil {
				return err
			}
		}
		if existingMap != nil {
			if legacyBase, ok := existingMap["baseURL"].(string); ok && sameURLHostPort(legacyBase, cleanGatewayURL) {
				patched, _ = deleteJSONCPath(patched, "baseURL")
				patched, _ = deleteJSONCPath(patched, "apiKey")
			}
		}

		cleanModel := normalizeOpenCodeModelName(defaultModel)
		fullModel := opencodeProviderKey + "/" + cleanModel
		patched, err = setJSONCPath(patched, fullModel, "model")
		if err != nil {
			return err
		}

		// Preserve custom provider options (e.g. timeout, headers) already configured under the gateway provider.
		gwOptions := map[string]interface{}{
			"baseURL": cleanGatewayURL + "/v1",
			"apiKey":  bearerToken,
		}
		var prevModels map[string]interface{}
		gwProvObj := map[string]interface{}{
			"npm":  "@ai-sdk/openai-compatible",
			"name": "Lapwing",
		}
		if existingMap != nil {
			if pm, ok := existingMap["provider"].(map[string]interface{}); ok {
				if prevGW, ok := pm[opencodeProviderKey].(map[string]interface{}); ok {
					for k, v := range prevGW {
						if k != "options" && k != "models" && k != "npm" && k != "name" {
							gwProvObj[k] = v
						}
					}
					if prevOpts, ok := prevGW["options"].(map[string]interface{}); ok {
						for k, v := range prevOpts {
							if k != "baseURL" && k != "apiKey" {
								gwOptions[k] = v
							}
						}
					}
					prevModels, _ = prevGW["models"].(map[string]interface{})
				}
			}
		}

		modelsObj := make(map[string]interface{})
		for _, m := range modelList {
			mName := normalizeOpenCodeModelName(m)
			if mName == "" {
				continue
			}
			entry := map[string]interface{}{
				"name": mName,
				"modalities": map[string]interface{}{
					"input":  modelInputModalities(mName),
					"output": []string{"text"},
				},
			}
			if prevModels != nil {
				if prevM, ok := prevModels[mName].(map[string]interface{}); ok {
					for pk, pv := range prevM {
						if pk != "name" {
							entry[pk] = pv
						}
					}
				}
			}
			modelsObj[mName] = entry
		}
		gwProvObj["options"] = gwOptions
		gwProvObj["models"] = modelsObj

		// Clean up previously injected direct_provider when switching back to gateway mode.
		if snap, ok := loadExistingSnapshotLocked("opencode"); !ok || !snap.FieldStash["provider."+opencodeDirectProviderKey].Existed {
			patched, _ = deleteJSONCPath(patched, "provider", opencodeDirectProviderKey)
		}

		patched, err = setJSONCPath(patched, gwProvObj, "provider", opencodeProviderKey)
		if err != nil {
			return err
		}
		patched, _ = deleteJSONCPath(patched, "provider", legacyOpencodeProviderKey)

		// Strip JSONC syntax only if targeting a strict .json file that fails standard JSON parsing.
		if isStrictJSONTarget {
			body, hasBOM := splitUTF8BOM(patched)
			var normMap map[string]interface{}
			if json.Unmarshal(body, &normMap) != nil && unmarshalJSONC(body, &normMap) == nil {
				patched = prependBOMIfNeeded(stripJSONC(body), hasBOM)
			}
		}

		if err := writeFileAtomic(p, patched, 0600); err != nil {
			return err
		}
		appliedFields := map[string]string{
			"model":             fullModel,
			"base_url":          cleanGatewayURL + "/v1",
			"direct_provider":   "",
			"custom_base_url":   "",
			"provider_base_url": "",
		}
		updateSnapshotAppliedState("opencode", contractKey, appliedFields, nil, preTargetHash, patched, nil, nil)
		return nil

	case "openclaw":
		p := GetOpenClawConfigPath()

		var rawBytes []byte
		var existingMap map[string]interface{}
		preTargetHash := ""
		if fileExists(p) {
			var err error
			rawBytes, err = os.ReadFile(p)
			if err != nil {
				return err
			}
			preTargetHash = sha256Hex(rawBytes)
			if snap, ok := loadExistingSnapshotLocked("openclaw"); ok &&
				snap.LastContractKey == contractKey &&
				snap.LastAppliedHash == preTargetHash {
				return nil
			}
			body, _ := splitUTF8BOM(rawBytes)
			if len(strings.TrimSpace(string(body))) > 0 {
				if err := unmarshalJSONC(rawBytes, &existingMap); err != nil {
					return fmt.Errorf("failed to parse existing %s; aborted write to protect original file: %w", p, err)
				}
			}
		}

		if err := ensureSnapshot("openclaw", p, cleanGatewayURL); err != nil {
			return fmt.Errorf("failed to create OpenClaw config snapshot: %w", err)
		}

		patched := rawBytes
		var err error
		hasModelsMode := false
		if existingMap != nil {
			if modelsMap, ok := existingMap["models"].(map[string]interface{}); ok {
				if modeVal, ok := modelsMap["mode"].(string); ok && strings.TrimSpace(modeVal) != "" {
					hasModelsMode = true
				}
			}
		}
		if !hasModelsMode {
			patched, err = setJSONCPath(patched, "merge", "models", "mode")
			if err != nil {
				return err
			}
		}

		if snap, ok := loadExistingSnapshotLocked("openclaw"); !ok || !snap.FieldStash["models.providers."+openclawDirectProviderKey].Existed {
			patched, _ = deleteJSONCPath(patched, "models", "providers", openclawDirectProviderKey)
		}

		cleanModel := normalizeOpenClawModelName(defaultModel)
		if cleanModel == "" {
			cleanModel = "gemini-4-carbon"
		}
		seenModels := make(map[string]bool)
		var openclawModels []map[string]interface{}
		for _, m := range append([]string{cleanModel}, modelList...) {
			mName := normalizeOpenClawModelName(m)
			if mName == "" || seenModels[mName] {
				continue
			}
			seenModels[mName] = true
			openclawModels = append(openclawModels, buildPiModelEntry(mName))
		}

		gwProvObj := map[string]interface{}{
			"baseUrl": cleanGatewayURL + "/v1",
			"apiKey":  bearerToken,
			"api":     "openai-completions",
			"models":  openclawModels,
		}
		patched, err = setJSONCPath(patched, gwProvObj, "models", "providers", openclawProviderKey)
		if err != nil {
			return err
		}
		patched, _ = deleteJSONCPath(patched, "models", "providers", legacyOpenclawProviderKey)

		fullModel := openclawProviderKey + "/" + cleanModel
		patched, err = setJSONCPath(patched, fullModel, "agents", "defaults", "model", "primary")
		if err != nil {
			return err
		}

		var verify map[string]interface{}
		if err := unmarshalJSONC(patched, &verify); err != nil {
			return fmt.Errorf("generated OpenClaw config failed JSON/JSONC validation: %w", err)
		}
		if err := writeFileAtomic(p, patched, 0600); err != nil {
			return err
		}

		appliedFields := map[string]string{
			"model":             fullModel,
			"base_url":          cleanGatewayURL + "/v1",
			"direct_provider":   "",
			"custom_base_url":   "",
			"provider_base_url": "",
		}
		updateSnapshotAppliedState("openclaw", contractKey, appliedFields, nil, preTargetHash, patched, nil, nil)
		return nil

	case "hermes":
		cfgPath := GetHermesConfigPath()
		envPath := GetHermesEnvPath()

		var rawCfg []byte
		preTargetHash := ""
		if fileExists(cfgPath) {
			var err error
			rawCfg, err = os.ReadFile(cfgPath)
			if err != nil {
				return err
			}
			preTargetHash = sha256Hex(rawCfg)
			if err := validateSimpleYAMLIndentation(rawCfg); err != nil {
				return fmt.Errorf("failed to parse existing %s; aborted write to protect original file: %w", cfgPath, err)
			}
		}

		var rawEnv []byte
		preEnvHash := ""
		if fileExists(envPath) {
			if b, err := os.ReadFile(envPath); err == nil {
				rawEnv = b
				preEnvHash = sha256Hex(rawEnv)
			}
		}
		if snap, ok := loadExistingSnapshotLocked("hermes"); ok &&
			snap.LastContractKey == contractKey &&
			snap.LastAppliedHash == preTargetHash &&
			preEnvHash != "" &&
			snap.ExtraAppliedHashes[envPath] == preEnvHash {
			return nil
		}

		if err := ensureSnapshot("hermes", cfgPath, cleanGatewayURL, envPath); err != nil {
			return fmt.Errorf("failed to create Hermes Agent config snapshot: %w", err)
		}

		cleanModel := normalizeOpenClawModelName(defaultModel)
		if cleanModel == "" {
			cleanModel = "gemini-4-carbon"
		}
		patchedCfg, err := patchHermesModelYAML(rawCfg, map[string]string{
			"default":  cleanModel,
			"provider": "custom",
			"base_url": cleanGatewayURL + "/v1",
			"api_mode": "chat_completions",
		})
		if err != nil {
			return fmt.Errorf("failed to generate Hermes Agent YAML config: %w", err)
		}
		if err := writeFileAtomic(cfgPath, patchedCfg, 0600); err != nil {
			return err
		}

		patchedEnv := patchDotEnv(rawEnv, map[string]string{
			"OPENAI_API_KEY": bearerToken,
		}, nil)
		if err := writeFileAtomic(envPath, patchedEnv, 0600); err != nil {
			return err
		}

		preExtraHashes := map[string]string{}
		if preEnvHash != "" {
			preExtraHashes[envPath] = preEnvHash
		}
		extraHashes := map[string]string{
			envPath: sha256Hex(patchedEnv),
		}
		appliedFields := map[string]string{
			"model":             cleanModel,
			"base_url":          cleanGatewayURL + "/v1",
			"direct_provider":   "",
			"custom_base_url":   "",
			"provider_base_url": "",
			"api_mode":          "chat_completions",
		}
		updateSnapshotAppliedState("hermes", contractKey, appliedFields, nil, preTargetHash, patchedCfg, preExtraHashes, extraHashes)
		return nil

	case "pi":
		modelsPath := GetPiModelsConfigPath()
		settingsPath := GetPiSettingsConfigPath()

		var rawModels []byte
		preTargetHash := ""
		if fileExists(modelsPath) {
			var err error
			rawModels, err = os.ReadFile(modelsPath)
			if err != nil {
				return err
			}
			preTargetHash = sha256Hex(rawModels)
			body, _ := splitUTF8BOM(rawModels)
			if len(strings.TrimSpace(string(body))) > 0 {
				var check map[string]interface{}
				if err := unmarshalJSONC(rawModels, &check); err != nil {
					return fmt.Errorf("failed to parse existing %s; aborted write to protect original file: %w", modelsPath, err)
				}
			}
		}

		var rawSettings []byte
		preSettingsHash := ""
		if fileExists(settingsPath) {
			var err error
			rawSettings, err = os.ReadFile(settingsPath)
			if err != nil {
				return err
			}
			preSettingsHash = sha256Hex(rawSettings)
			body, _ := splitUTF8BOM(rawSettings)
			if len(strings.TrimSpace(string(body))) > 0 {
				var check map[string]interface{}
				if err := unmarshalJSONC(rawSettings, &check); err != nil {
					return fmt.Errorf("failed to parse existing %s; aborted write to protect original file: %w", settingsPath, err)
				}
			}
		}

		if snap, ok := loadExistingSnapshotLocked("pi"); ok &&
			snap.LastContractKey == contractKey &&
			snap.LastAppliedHash == preTargetHash &&
			preSettingsHash != "" &&
			snap.ExtraAppliedHashes[settingsPath] == preSettingsHash {
			return nil
		}

		if err := ensureSnapshot("pi", modelsPath, cleanGatewayURL, settingsPath); err != nil {
			return fmt.Errorf("failed to create Pi config snapshot: %w", err)
		}

		patchedModels := rawModels
		if snap, ok := loadExistingSnapshotLocked("pi"); !ok || !snap.FieldStash["providers."+piDirectProviderKey].Existed {
			patchedModels, _ = deleteJSONCPath(patchedModels, "providers", piDirectProviderKey)
		}

		cleanModel := normalizePiModelName(defaultModel)
		if cleanModel == "" {
			cleanModel = "gemini-4-carbon"
		}
		seenModels := make(map[string]bool)
		var piModels []map[string]interface{}
		for _, m := range append([]string{cleanModel}, modelList...) {
			mName := normalizePiModelName(m)
			if mName == "" || seenModels[mName] {
				continue
			}
			seenModels[mName] = true
			piModels = append(piModels, buildPiModelEntry(mName))
		}

		gwProvObj := map[string]interface{}{
			"baseUrl": cleanGatewayURL + "/v1",
			"apiKey":  bearerToken,
			"api":     "openai-completions",
			"models":  piModels,
		}
		var err error
		patchedModels, err = setJSONCPath(patchedModels, gwProvObj, "providers", piProviderKey)
		if err != nil {
			return err
		}
		patchedModels, _ = deleteJSONCPath(patchedModels, "providers", legacyPiProviderKey)
		var verifyModels map[string]interface{}
		if err := unmarshalJSONC(patchedModels, &verifyModels); err != nil {
			return fmt.Errorf("generated Pi models.json failed JSON/JSONC validation: %w", err)
		}
		if err := writeFileAtomic(modelsPath, patchedModels, 0600); err != nil {
			return err
		}

		patchedSettings, err := setJSONCPath(rawSettings, piProviderKey, "defaultProvider")
		if err != nil {
			return err
		}
		patchedSettings, err = setJSONCPath(patchedSettings, cleanModel, "defaultModel")
		if err != nil {
			return err
		}
		var verifySettings map[string]interface{}
		if err := unmarshalJSONC(patchedSettings, &verifySettings); err != nil {
			return fmt.Errorf("generated Pi settings.json failed JSON/JSONC validation: %w", err)
		}
		if err := writeFileAtomic(settingsPath, patchedSettings, 0600); err != nil {
			return err
		}

		preExtraHashes := map[string]string{}
		if preSettingsHash != "" {
			preExtraHashes[settingsPath] = preSettingsHash
		}
		extraHashes := map[string]string{
			settingsPath: sha256Hex(patchedSettings),
		}
		appliedFields := map[string]string{
			"model":             cleanModel,
			"base_url":          cleanGatewayURL + "/v1",
			"direct_provider":   "",
			"custom_base_url":   "",
			"provider_base_url": "",
		}
		updateSnapshotAppliedState("pi", contractKey, appliedFields, nil, preTargetHash, patchedModels, preExtraHashes, extraHashes)
		return nil

	case "agy":
		cfgPath := GetAgyConfigPath()
		var rawBytes []byte
		preTargetHash := ""
		if fileExists(cfgPath) {
			var err error
			rawBytes, err = os.ReadFile(cfgPath)
			if err != nil {
				return err
			}
			preTargetHash = sha256Hex(rawBytes)
			if snap, ok := loadExistingSnapshotLocked("agy"); ok &&
				snap.LastContractKey == contractKey &&
				snap.LastAppliedHash == preTargetHash {
				return nil
			}
			body, _ := splitUTF8BOM(rawBytes)
			if len(strings.TrimSpace(string(body))) > 0 {
				var check map[string]interface{}
				if err := unmarshalJSONC(rawBytes, &check); err != nil {
					return fmt.Errorf("failed to parse existing %s; aborted write to protect original file: %w", cfgPath, err)
				}
			}
		}

		if err := os.MkdirAll(filepath.Dir(cfgPath), 0700); err != nil {
			return err
		}
		if err := ensureSnapshot("agy", cfgPath, cleanGatewayURL); err != nil {
			return fmt.Errorf("failed to create Antigravity CLI (agy) config snapshot: %w", err)
		}

		agyAPIKey := strings.TrimSpace(opts.APIKey)
		if agyAPIKey == "" {
			agyAPIKey = "gateway-local"
		}

		patched := rawBytes
		var err error
		patched, err = setJSONCPath(patched, "gemini", "modelProvider")
		if err != nil {
			return err
		}
		patched, err = setJSONCPath(patched, agyAPIKey, "env", "GEMINI_API_KEY")
		if err != nil {
			return err
		}
		patched, err = setJSONCPath(patched, cleanGatewayURL, "env", "GOOGLE_GEMINI_BASE_URL")
		if err != nil {
			return err
		}
		specModel := strings.TrimSpace(opts.DefaultModel)
		if specModel != "" {
			patched, err = setJSONCPath(patched, specModel, "model")
			if err != nil {
				return err
			}
		}

		patched, _ = deleteJSONCPath(patched, "baseUrl")
		for _, rk := range []string{
			"GOOGLE_GENAI_USE_VERTEXAI",
			"GOOGLE_CLOUD_PROJECT",
			"GOOGLE_CLOUD_LOCATION",
			"GOOGLE_APPLICATION_CREDENTIALS",
			"GOOGLE_API_KEY",
			"GEMINI_BASE_URL",
			"GOOGLE_VERTEX_BASE_URL",
		} {
			patched, _ = deleteJSONCPath(patched, "env", rk)
		}

		var verify map[string]interface{}
		if err := unmarshalJSONC(patched, &verify); err != nil {
			return fmt.Errorf("generated Antigravity CLI (agy) config failed JSONC validation: %w", err)
		}
		if err := writeFileAtomic(cfgPath, patched, 0600); err != nil {
			return err
		}
		_ = removeFileCrossPlatform(activeGCPCredsFilePath("agy"))

		appliedFields := map[string]string{
			"auth_mode":         "gemini-api-key",
			"model":             specModel,
			"base_url":          cleanGatewayURL,
			"direct_provider":   "",
			"custom_base_url":   "",
			"provider_base_url": "",
		}
		updateSnapshotAppliedState("agy", contractKey, appliedFields, nil, preTargetHash, patched, nil, nil)
		return nil

	default:
		return fmt.Errorf("unknown agent: %s", agentID)
	}
}

func buildOrderedModelList(defaultModel string, extra []string) []string {
	var raw []string
	if len(extra) == 0 {
		raw = []string{
			"auto",
			defaultModel,
			"gemini-4-carbon",
			"gemini-4-argon",
			"gemini-3.8-flash",
			"gemini-2.5-pro",
			"gemini-2.5-flash",
		}
	} else {
		raw = append([]string{"auto", defaultModel}, extra...)
	}
	seen := make(map[string]bool, len(raw))
	out := make([]string, 0, len(raw))
	for _, m := range raw {
		m = strings.TrimSpace(m)
		if m == "" || seen[m] {
			continue
		}
		seen[m] = true
		out = append(out, m)
	}
	return out
}

// ensureClaudeOnboardingFlag injects hasCompletedOnboarding=true only when neither completed nor signed in, returning true if injected.
func ensureClaudeOnboardingFlag(onboardingPath string) (bool, error) {
	var raw []byte
	var stateMap map[string]interface{}
	if fileExists(onboardingPath) {
		var err error
		raw, err = os.ReadFile(onboardingPath)
		if err != nil {
			return false, nil
		}
		body, _ := splitUTF8BOM(raw)
		if len(strings.TrimSpace(string(body))) > 0 {
			if err := unmarshalJSONC(raw, &stateMap); err != nil {
				return false, nil
			}
		}
		if stateMap != nil {
			if done, ok := stateMap["hasCompletedOnboarding"].(bool); ok && done {
				return false, nil
			}
			if hasExistingClaudeSignIn(getHomeDir(), stateMap) {
				return false, nil
			}
		}
	}
	patched, err := setJSONCPath(raw, true, "hasCompletedOnboarding")
	if err != nil {
		return false, err
	}
	return true, writeFileAtomic(onboardingPath, patched, 0600)
}

func restoreJSONCFieldFromStash(raw []byte, sf stashedField, path ...string) ([]byte, error) {
	if !sf.Existed {
		return deleteJSONCPath(raw, path...)
	}
	var val interface{}
	if err := json.Unmarshal(sf.RawJSON, &val); err != nil {
		return raw, nil
	}
	return setJSONCPath(raw, val, path...)
}

// shouldRestoreModelField returns false if the user switched to an unmanaged external provider model,
// so restore respects their external change instead of clobbering it with stale stashed state.
func shouldRestoreModelField(agentID, currentModel string, currentManaged bool, snap agentSnapshot) bool {
	if currentManaged || currentModel == "" {
		return true
	}
	lastModel := snap.LastAppliedFields["model"]
	if lastModel != "" && currentModel == lastModel {
		return true
	}
	if (agentID == "opencode" || agentID == "openclaw") &&
		(strings.HasPrefix(currentModel, opencodeProviderKey+"/") || strings.HasPrefix(currentModel, opencodeDirectProviderKey+"/")) {
		return true
	}
	return false
}

// restoreFromFieldStash rolls back managed fields in place so mid-session user edits and comments are preserved.
func restoreFromFieldStash(agentID, p string, currentBytes []byte, snap agentSnapshot) error {
	if len(snap.FieldStash) == 0 {
		return softDetachAgent(agentID, p)
	}
	perm := snap.Target.Mode
	if perm == 0 {
		perm = 0600
	}

	switch agentID {
	case "codex":
		body, hasBOM := splitUTF8BOM(currentBytes)
		curContent := string(body)
		curMP := extractTopLevelTomlString(curContent, "model_provider")
		curModel := extractTopLevelTomlString(curContent, "model")
		stillManaged := curMP == codexProviderKey || curMP == legacyCodexProviderAIGateway || curMP == legacyCodexProvider || curMP == codexDirectProviderKey

		var toRemove []string
		updates := make(map[string]string)
		for _, k := range []string{"model", "model_provider", "model_catalog_json", "openai_base_url"} {
			if k == "model" && !shouldRestoreModelField("codex", curModel, stillManaged, snap) {
				continue
			}
			if k == "model_provider" && !stillManaged && curMP != "" {
				continue
			}
			if sf, ok := snap.FieldStash[k]; ok && sf.Existed {
				updates[k] = sf.StrVal
			} else {
				toRemove = append(toRemove, k)
			}
		}
		cleaned := removeTopLevelTomlKeys(body, toRemove)
		if len(updates) > 0 {
			cleaned = patchTomlConfig([]byte(cleaned), updates)
		}
		cleaned = replaceTomlSection(cleaned, "[model_providers."+codexProviderKey+"]", "")
		cleaned = replaceTomlSection(cleaned, "[model_providers."+legacyCodexProviderAIGateway+"]", "")
		cleaned = replaceTomlSection(cleaned, "[model_providers."+legacyCodexProvider+"]", "")
		cleaned = replaceTomlSection(cleaned, "[model_providers."+codexDirectProviderKey+"]", "")
		if !snap.Target.Existed && strings.TrimSpace(cleaned) == "" {
			return removeFilePreservingSymlink(p)
		}
		return writeFileAtomic(p, prependBOMIfNeeded([]byte(cleaned), hasBOM), perm)

	case "claude":
		var curMap map[string]interface{}
		if err := unmarshalJSONC(currentBytes, &curMap); err != nil {
			return restoreFileSnapshot(snap.Target)
		}
		curModel, _ := curMap["model"].(string)
		stillManaged := snap.LastAppliedFields["direct_provider"] != "" &&
			isAgentPointedAtDirectProvider("claude", currentBytes, "", snap.LastAppliedFields["base_url"])
		if envMap, ok := curMap["env"].(map[string]interface{}); ok && !hasClaudeCloudOverride(envMap) {
			bu, _ := envMap["ANTHROPIC_BASE_URL"].(string)
			if tok, _ := envMap["ANTHROPIC_AUTH_TOKEN"].(string); tok == "PROXY_MANAGED" ||
				(snap.LastAppliedFields["base_url"] != "" && sameURLHostPort(bu, snap.LastAppliedFields["base_url"])) {
				stillManaged = true
			}
		}

		patched := currentBytes
		var err error
		if shouldRestoreModelField("claude", curModel, stillManaged, snap) {
			patched, err = restoreJSONCFieldFromStash(patched, snap.FieldStash["model"], "model")
			if err != nil {
				return err
			}
		}
		if stillManaged {
			for _, k := range claudeManagedEnvKeys {
				patched, err = restoreJSONCFieldFromStash(patched, snap.FieldStash["env."+k], "env", k)
				if err != nil {
					return err
				}
			}
			if isJSONObjectEmpty(patched, "env") && !snap.FieldStash["has_env_object"].Existed {
				patched, _ = deleteJSONCPath(patched, "env")
			}
		}
		if !snap.Target.Existed && isJSONObjectEmpty(patched) {
			return removeFilePreservingSymlink(p)
		}
		return writeFileAtomic(p, patched, perm)

	case "opencode":
		var curMap map[string]interface{}
		if err := unmarshalJSONC(currentBytes, &curMap); err != nil {
			return restoreFileSnapshot(snap.Target)
		}
		curModel, _ := curMap["model"].(string)
		stillManaged := strings.HasPrefix(curModel, opencodeProviderKey+"/") || strings.HasPrefix(curModel, legacyOpencodeProviderKey+"/") || strings.HasPrefix(curModel, opencodeDirectProviderKey+"/")
		if !stillManaged {
			if pm, ok := curMap["provider"].(map[string]interface{}); ok && (pm[opencodeProviderKey] != nil || pm[legacyOpencodeProviderKey] != nil || pm[opencodeDirectProviderKey] != nil) {
				stillManaged = true
			}
		}

		patched := currentBytes
		var err error
		for _, k := range []string{"$schema", "model", "baseURL", "apiKey"} {
			if k == "model" && !shouldRestoreModelField("opencode", curModel, stillManaged, snap) {
				continue
			}
			patched, err = restoreJSONCFieldFromStash(patched, snap.FieldStash[k], k)
			if err != nil {
				return err
			}
		}
		patched, err = restoreJSONCFieldFromStash(patched, snap.FieldStash["provider."+opencodeProviderKey], "provider", opencodeProviderKey)
		if err != nil {
			return err
		}
		if fs, ok := snap.FieldStash["provider."+legacyOpencodeProviderKey]; ok {
			patched, err = restoreJSONCFieldFromStash(patched, fs, "provider", legacyOpencodeProviderKey)
			if err != nil {
				return err
			}
		} else {
			patched, _ = deleteJSONCPath(patched, "provider", legacyOpencodeProviderKey)
		}
		patched, err = restoreJSONCFieldFromStash(patched, snap.FieldStash["provider."+opencodeDirectProviderKey], "provider", opencodeDirectProviderKey)
		if err != nil {
			return err
		}
		if isJSONObjectEmpty(patched, "provider") && !snap.FieldStash["has_provider_object"].Existed {
			patched, _ = deleteJSONCPath(patched, "provider")
		}
		var afterMap map[string]interface{}
		_ = unmarshalJSONC(patched, &afterMap)
		if !snap.Target.Existed && (len(afterMap) == 0 || (len(afterMap) == 1 && afterMap["$schema"] != nil)) {
			return removeFilePreservingSymlink(p)
		}
		return writeFileAtomic(p, patched, perm)

	case "agy":
		var check map[string]interface{}
		if err := unmarshalJSONC(currentBytes, &check); err != nil {
			return restoreFileSnapshot(snap.Target)
		}
		patched := currentBytes
		var err error
		for _, topKey := range []string{"model", "modelProvider", "baseUrl"} {
			patched, err = restoreJSONCFieldFromStash(patched, snap.FieldStash[topKey], topKey)
			if err != nil {
				return err
			}
		}
		for _, k := range agyManagedEnvKeys {
			patched, err = restoreJSONCFieldFromStash(patched, snap.FieldStash["env."+k], "env", k)
			if err != nil {
				return err
			}
		}
		if isJSONObjectEmpty(patched, "env") && !snap.FieldStash["has_env_object"].Existed {
			patched, _ = deleteJSONCPath(patched, "env")
		}
		if !snap.Target.Existed && isJSONObjectEmpty(patched) {
			return removeFilePreservingSymlink(p)
		}
		return writeFileAtomic(p, patched, perm)

	case "openclaw":
		var curMap map[string]interface{}
		if err := unmarshalJSONC(currentBytes, &curMap); err != nil {
			return restoreFileSnapshot(snap.Target)
		}
		curPrimary := extractOpenClawPrimaryModel(curMap)
		stillManaged := strings.HasPrefix(curPrimary, openclawProviderKey+"/") || strings.HasPrefix(curPrimary, legacyOpenclawProviderKey+"/") || strings.HasPrefix(curPrimary, openclawDirectProviderKey+"/")
		if !stillManaged {
			if extractOpenClawProviderMap(curMap, openclawProviderKey) != nil || extractOpenClawProviderMap(curMap, legacyOpenclawProviderKey) != nil || extractOpenClawProviderMap(curMap, openclawDirectProviderKey) != nil {
				stillManaged = true
			}
		}

		patched := currentBytes
		var err error
		if shouldRestoreModelField("openclaw", curPrimary, stillManaged, snap) {
			patched, err = restoreJSONCFieldFromStash(patched, snap.FieldStash["agents.defaults.model.primary"], "agents", "defaults", "model", "primary")
			if err != nil {
				return err
			}
		}
		patched, err = restoreJSONCFieldFromStash(patched, snap.FieldStash["models.mode"], "models", "mode")
		if err != nil {
			return err
		}
		patched, err = restoreJSONCFieldFromStash(patched, snap.FieldStash["models.providers."+openclawProviderKey], "models", "providers", openclawProviderKey)
		if err != nil {
			return err
		}
		if fs, ok := snap.FieldStash["models.providers."+legacyOpenclawProviderKey]; ok {
			patched, err = restoreJSONCFieldFromStash(patched, fs, "models", "providers", legacyOpenclawProviderKey)
			if err != nil {
				return err
			}
		} else {
			patched, _ = deleteJSONCPath(patched, "models", "providers", legacyOpenclawProviderKey)
		}
		patched, err = restoreJSONCFieldFromStash(patched, snap.FieldStash["models.providers."+openclawDirectProviderKey], "models", "providers", openclawDirectProviderKey)
		if err != nil {
			return err
		}
		if isJSONObjectEmpty(patched, "models", "providers") && !snap.FieldStash["has_models_providers_object"].Existed {
			patched, _ = deleteJSONCPath(patched, "models", "providers")
		}
		if isJSONObjectEmpty(patched, "models") && !snap.FieldStash["has_models_object"].Existed {
			patched, _ = deleteJSONCPath(patched, "models")
		}
		if isJSONObjectEmpty(patched, "agents", "defaults", "model") && !snap.FieldStash["has_agents_defaults_model_object"].Existed {
			patched, _ = deleteJSONCPath(patched, "agents", "defaults", "model")
		}
		if isJSONObjectEmpty(patched, "agents", "defaults") && !snap.FieldStash["has_agents_defaults_object"].Existed {
			patched, _ = deleteJSONCPath(patched, "agents", "defaults")
		}
		if isJSONObjectEmpty(patched, "agents") && !snap.FieldStash["has_agents_object"].Existed {
			patched, _ = deleteJSONCPath(patched, "agents")
		}
		if !snap.Target.Existed && isJSONObjectEmpty(patched) {
			return removeFilePreservingSymlink(p)
		}
		return writeFileAtomic(p, patched, perm)

	case "hermes":
		curParsed, err := parseHermesModelYAML(currentBytes)
		if err != nil {
			return restoreFileSnapshot(snap.Target)
		}
		stillManaged := curParsed.Provider == "custom" &&
			(curParsed.BaseURL == snap.LastAppliedFields["base_url"] || isLoopbackBaseURL(curParsed.BaseURL))
		if !stillManaged && !curParsed.HasModelSection {
			stillManaged = true
		}
		if !stillManaged {
			return writeFileAtomic(p, currentBytes, perm)
		}

		var patched []byte
		if snap.FieldStash["model_was_scalar"].Existed && len(curParsed.CustomKeys) == 0 {
			patched, err = setHermesModelScalarYAML(currentBytes, snap.FieldStash["model_was_scalar"].StrVal)
			if err != nil {
				return restoreFileSnapshot(snap.Target)
			}
		} else {
			var toRemove []string
			updates := make(map[string]string)
			for _, k := range []string{"default", "provider", "base_url", "api_mode"} {
				if k == "default" && !shouldRestoreModelField("hermes", curParsed.Default, stillManaged, snap) {
					continue
				}
				if sf, ok := snap.FieldStash["model."+k]; ok && sf.Existed {
					updates[k] = sf.StrVal
				} else {
					toRemove = append(toRemove, k)
				}
			}
			patched, err = removeHermesModelKeysYAML(currentBytes, toRemove, !snap.FieldStash["has_model_section"].Existed)
			if err != nil {
				return restoreFileSnapshot(snap.Target)
			}
			if len(updates) > 0 {
				patched, err = patchHermesModelYAML(patched, updates)
				if err != nil {
					return restoreFileSnapshot(snap.Target)
				}
			}
		}
		if !snap.Target.Existed && len(bytes.TrimSpace(patched)) == 0 {
			return removeFilePreservingSymlink(p)
		}
		return writeFileAtomic(p, patched, perm)

	case "pi":
		var curMap map[string]interface{}
		if err := unmarshalJSONC(currentBytes, &curMap); err != nil {
			return restoreFileSnapshot(snap.Target)
		}
		patched := currentBytes
		var err error
		patched, err = restoreJSONCFieldFromStash(patched, snap.FieldStash["providers."+piProviderKey], "providers", piProviderKey)
		if err != nil {
			return err
		}
		if fs, ok := snap.FieldStash["providers."+legacyPiProviderKey]; ok {
			patched, err = restoreJSONCFieldFromStash(patched, fs, "providers", legacyPiProviderKey)
			if err != nil {
				return err
			}
		} else {
			patched, _ = deleteJSONCPath(patched, "providers", legacyPiProviderKey)
		}
		patched, err = restoreJSONCFieldFromStash(patched, snap.FieldStash["providers."+piDirectProviderKey], "providers", piDirectProviderKey)
		if err != nil {
			return err
		}
		if isJSONObjectEmpty(patched, "providers") && !snap.FieldStash["has_providers_object"].Existed {
			patched, _ = deleteJSONCPath(patched, "providers")
		}
		if !snap.Target.Existed && isJSONObjectEmpty(patched) {
			return removeFilePreservingSymlink(p)
		}
		return writeFileAtomic(p, patched, perm)
	}
	return restoreFileSnapshot(snap.Target)
}

func restorePiSettingsExtra(extra fileSnapshot, snap agentSnapshot) error {
	if extra.Path == "" {
		return nil
	}
	if !fileExists(extra.Path) {
		if extra.Existed && !snap.TakenOverWithoutPriorBackup {
			return restoreFileSnapshot(extra)
		}
		return nil
	}
	curBytes, err := os.ReadFile(extra.Path)
	if err != nil {
		if !snap.TakenOverWithoutPriorBackup {
			return restoreFileSnapshot(extra)
		}
		return err
	}
	expectedHash := snap.ExtraAppliedHashes[extra.Path]
	userModified := snap.ExtraUserModified[extra.Path]
	if !snap.TakenOverWithoutPriorBackup && !userModified && expectedHash != "" && sha256Hex(curBytes) == expectedHash {
		return restoreFileSnapshot(extra)
	}
	var curMap map[string]interface{}
	if err := unmarshalJSONC(curBytes, &curMap); err != nil {
		if !snap.TakenOverWithoutPriorBackup {
			return restoreFileSnapshot(extra)
		}
		return nil
	}
	curDP, _ := curMap["defaultProvider"].(string)
	curDP = strings.TrimSpace(curDP)
	curDM, _ := curMap["defaultModel"].(string)
	curDM = strings.TrimSpace(curDM)
	if curDP != "" && curDP != piProviderKey && curDP != legacyPiProviderKey && curDP != piDirectProviderKey {
		return nil
	}
	stillManaged := curDP == piProviderKey || curDP == legacyPiProviderKey || curDP == piDirectProviderKey
	patched := curBytes
	if snap.TakenOverWithoutPriorBackup || len(snap.FieldStash) == 0 {
		if stillManaged {
			patched, _ = deleteJSONCPath(patched, "defaultProvider")
			if shouldRestoreModelField("pi", curDM, stillManaged, snap) {
				patched, _ = deleteJSONCPath(patched, "defaultModel")
			}
		}
	} else {
		patched, err = restoreJSONCFieldFromStash(patched, snap.FieldStash["settings.defaultProvider"], "defaultProvider")
		if err != nil {
			return err
		}
		if shouldRestoreModelField("pi", curDM, stillManaged, snap) {
			patched, err = restoreJSONCFieldFromStash(patched, snap.FieldStash["settings.defaultModel"], "defaultModel")
			if err != nil {
				return err
			}
		}
	}
	if !extra.Existed && isJSONObjectEmpty(patched) {
		return removeFilePreservingSymlink(extra.Path)
	}
	perm := extra.Mode
	if perm == 0 {
		perm = 0600
	}
	return writeFileAtomic(extra.Path, patched, perm)
}

func restoreExtraSnapshotSmart(extra fileSnapshot, expectedHash string, userModified bool, onboardedByGW bool) error {
	if extra.Path == "" {
		return nil
	}
	baseName := filepath.Base(extra.Path)

	// Live credentials take precedence: never delete or overwrite an existing auth.json or oauth_creds.json.
	if baseName == "auth.json" || baseName == "oauth_creds.json" {
		if fileExists(extra.Path) {
			return nil
		}
		if extra.Existed {
			return restoreFileSnapshot(extra)
		}
		return nil
	}

	// Preserve ~/.claude.json if the CLI added sign-in or session state; only roll back hasCompletedOnboarding when injected.
	if baseName == ".claude.json" && fileExists(extra.Path) {
		if curBytes, err := os.ReadFile(extra.Path); err == nil {
			var curMap map[string]interface{}
			curParsed := len(bytes.TrimSpace(curBytes)) > 0 && unmarshalJSONC(curBytes, &curMap) == nil && curMap != nil
			if !extra.Existed {
				hasOtherKeys := false
				for k := range curMap {
					if k != "hasCompletedOnboarding" {
						hasOtherKeys = true
						break
					}
				}
				hasLiveSignIn := curParsed && hasExistingClaudeSignIn(getHomeDir(), curMap)
				if hasLiveSignIn || hasOtherKeys || (!curParsed && len(bytes.TrimSpace(curBytes)) > 0) {
					if !onboardedByGW {
						return nil
					}
					if patched, pErr := deleteJSONCPath(curBytes, "hasCompletedOnboarding"); pErr == nil {
						perm := extra.Mode
						if perm == 0 {
							perm = 0600
						}
						return writeFileAtomic(extra.Path, patched, perm)
					}
					return nil
				}
				if !onboardedByGW {
					return nil
				}
				return removeFilePreservingSymlink(extra.Path)
			}
			if userModified || (expectedHash != "" && sha256Hex(curBytes) != expectedHash) {
				var origMap map[string]interface{}
				if len(bytes.TrimSpace(extra.Content)) > 0 {
					_ = unmarshalJSONC(extra.Content, &origMap)
				}
				var patched []byte
				var pErr error
				if origMap != nil {
					if origVal, exists := origMap["hasCompletedOnboarding"]; exists {
						patched, pErr = setJSONCPath(curBytes, origVal, "hasCompletedOnboarding")
					} else if onboardedByGW {
						patched, pErr = deleteJSONCPath(curBytes, "hasCompletedOnboarding")
					} else {
						return nil
					}
				} else if onboardedByGW {
					patched, pErr = deleteJSONCPath(curBytes, "hasCompletedOnboarding")
				} else {
					return nil
				}
				if pErr == nil {
					perm := extra.Mode
					if perm == 0 {
						perm = 0600
					}
					return writeFileAtomic(extra.Path, patched, perm)
				}
			}
		}
	}

	// Roll back only managed keys in .env if modified mid-session so user-added variables and comments survive.
	if baseName == ".env" && fileExists(extra.Path) {
		if curBytes, err := os.ReadFile(extra.Path); err == nil && (userModified || (expectedHash == "" && !extra.Existed) || (expectedHash != "" && sha256Hex(curBytes) != expectedHash)) {
			origEnv := map[string]string{}
			if extra.Existed && len(extra.Content) > 0 {
				origEnv = parseDotEnvMap(extra.Content)
			}
			managedKeys := []string{
				"GEMINI_API_KEY",
				"GOOGLE_API_KEY",
				"GOOGLE_CLOUD_PROJECT",
				"GOOGLE_CLOUD_LOCATION",
				"GOOGLE_GENAI_USE_VERTEXAI",
				"GOOGLE_APPLICATION_CREDENTIALS",
				"GOOGLE_VERTEX_BASE_URL",
				"GEMINI_MODEL",
			}
			if filepath.Clean(extra.Path) == filepath.Clean(GetHermesEnvPath()) || filepath.Base(filepath.Dir(extra.Path)) == ".hermes" {
				managedKeys = []string{"OPENAI_API_KEY", "ANTHROPIC_API_KEY"}
			}
			updates := make(map[string]string)
			var removeKeys []string
			for _, k := range managedKeys {
				if v, ok := origEnv[k]; ok {
					updates[k] = v
				} else {
					removeKeys = append(removeKeys, k)
				}
			}
			patched := patchDotEnv(curBytes, updates, removeKeys)
			if len(patched) == 0 && !extra.Existed {
				return removeFilePreservingSymlink(extra.Path)
			}
			return writeFileAtomic(extra.Path, patched, 0600)
		}
	}
	return restoreFileSnapshot(extra)
}

func cleanupCodexGatewayArtifacts(codexDir string) {
	authP := filepath.Join(codexDir, "auth.json")
	authStash := filepath.Join(codexDir, "auth.json.gateway_stash")
	if !fileExists(authP) && fileExists(authStash) {
		if raw, err := os.ReadFile(authStash); err == nil {
			_ = renameFileCrossPlatform(authStash, authP, raw, 0600)
		}
	} else if fileExists(authStash) {
		_ = removeFileCrossPlatform(authStash)
	}
	_ = removeFileCrossPlatform(getCodexGatewayCatalogPath())
	_ = removeFileCrossPlatform(getLegacyCodexCatalogPath())
}

func RestoreAgent(agentID string) error {
	agentMu.Lock()
	defer agentMu.Unlock()
	agentID = normalizeAgentID(agentID)
	removeAgentFromQuitStateLocked(agentID)
	return restoreAgentInternalLocked(agentID)
}

// restoreAgentInternalLocked writes restored config files first and removes backup metadata only after all writes succeed.
func restoreAgentInternalLocked(agentID string) (retErr error) {
	agentID = normalizeAgentID(agentID)
	var p string
	switch agentID {
	case "codex":
		p = GetCodexConfigPath()
	case "claude":
		p = GetClaudeConfigPath()
	case "opencode":
		p = resolveOpenCodeActiveTargetPath()
	case "agy":
		p = GetAgyConfigPath()
	case "openclaw":
		p = GetOpenClawConfigPath()
	case "hermes":
		p = GetHermesConfigPath()
	case "pi":
		p = GetPiModelsConfigPath()
	default:
		return fmt.Errorf("unknown agent: %s", agentID)
	}

	centralFile := centralBackupPathFor(agentID)
	legacySnapFile := legacySnapshotPathFor(p)
	legacyBak := p + ".bak"

	defer func() {
		if retErr != nil {
			return
		}
		_ = removeFileCrossPlatform(centralFile)
		_ = removeFileCrossPlatform(legacySnapFile)
		_ = removeFileCrossPlatform(legacyBak)
		_ = removeFileCrossPlatform(activeGCPCredsFilePath(agentID))
		if agentID == "codex" {
			cleanupCodexGatewayArtifacts(filepath.Dir(p))
		}
	}()

	for _, snapCandidate := range []string{centralFile, legacySnapFile} {
		if !fileExists(snapCandidate) {
			continue
		}
		rawSnap, err := os.ReadFile(snapCandidate)
		if err != nil {
			continue
		}
		var snap agentSnapshot
		if json.Unmarshal(rawSnap, &snap) != nil {
			continue
		}
		// Always trust the snapshot's recorded Target.Path to avoid leaving orphaned configs after path changes.
		if snap.Target.Path != "" {
			p = snap.Target.Path
			legacySnapFile = legacySnapshotPathFor(p)
			legacyBak = p + ".bak"
		}

		if snap.TakenOverWithoutPriorBackup {
			for _, extra := range snap.Extras {
				if agentID == "pi" && filepath.Base(extra.Path) == "settings.json" {
					if err := restorePiSettingsExtra(extra, snap); err != nil {
						return err
					}
					continue
				}
				if err := restoreExtraSnapshotSmart(extra, snap.ExtraAppliedHashes[extra.Path], snap.ExtraUserModified[extra.Path], snap.OnboardedByGateway); err != nil {
					return err
				}
			}
			return softDetachAgent(agentID, p)
		}
		if snap.Target.Existed && fileExists(legacyBak) && snapCandidate == legacySnapFile {
			if bakBytes, err := os.ReadFile(legacyBak); err == nil {
				snap.Target.Content = bakBytes
			}
		}

		// Use in-place field rollback if the user modified the file mid-session; otherwise restore byte-for-byte.
		curBytes, curErr := os.ReadFile(p)
		if curErr == nil && len(snap.FieldStash) > 0 && (snap.TargetUserModified || (snap.LastAppliedHash != "" && sha256Hex(curBytes) != snap.LastAppliedHash)) {
			if err := restoreFromFieldStash(agentID, p, curBytes, snap); err != nil {
				return err
			}
		} else {
			if err := restoreFileSnapshot(snap.Target); err != nil {
				return err
			}
		}
		for _, extra := range snap.Extras {
			if agentID == "pi" && filepath.Base(extra.Path) == "settings.json" {
				if err := restorePiSettingsExtra(extra, snap); err != nil {
					return err
				}
				continue
			}
			if err := restoreExtraSnapshotSmart(extra, snap.ExtraAppliedHashes[extra.Path], snap.ExtraUserModified[extra.Path], snap.OnboardedByGateway); err != nil {
				return err
			}
		}
		return nil
	}

	if fileExists(legacyBak) {
		data, err := os.ReadFile(legacyBak)
		if err != nil {
			return err
		}
		return writeFileAtomic(p, data, 0644)
	}

	return softDetachAgent(agentID, p)
}

// RestoreAllOnQuit temporarily restores all gateway-proxied agents on graceful shutdown (never touches config_only agents).
func RestoreAllOnQuit(gatewayURL string) ([]string, error) {
	return RestoreAllOnQuitURLs(gatewayURL)
}

func RestoreAllOnQuitURLs(gatewayURLs ...string) ([]string, error) {
	agentMu.Lock()
	defer agentMu.Unlock()

	if len(gatewayURLs) == 0 {
		gatewayURLs = []string{""}
	}
	seen := make(map[string]bool)
	var entries []quitRestoredEntry
	for _, gwURL := range gatewayURLs {
		agents, err := listAgentsLocked(gwURL)
		if err != nil {
			continue
		}
		for _, ag := range agents {
			if !ag.SupportsProxy || IsConfigOnlyAgent(ag.ID) {
				continue
			}
			if ag.Status == "configured" && ag.ActiveMode == "gateway" && !seen[ag.ID] {
				seen[ag.ID] = true
				entries = append(entries, quitRestoredEntry{
					AgentID:     ag.ID,
					ActiveModel: ag.ActiveModel,
				})
			}
		}
	}
	if len(entries) == 0 {
		return nil, nil
	}

	var restored []string
	var savedEntries []quitRestoredEntry
	for _, entry := range entries {
		if err := restoreAgentInternalLocked(entry.AgentID); err == nil {
			restored = append(restored, entry.AgentID)
			savedEntries = append(savedEntries, entry)
		}
	}
	if len(savedEntries) > 0 {
		merged := make([]quitRestoredEntry, 0, len(savedEntries))
		savedByID := make(map[string]quitRestoredEntry, len(savedEntries))
		for _, entry := range savedEntries {
			savedByID[entry.AgentID] = entry
		}
		if prevRaw, rErr := os.ReadFile(quitStatePath()); rErr == nil {
			var prevSt quitRestoredState
			if json.Unmarshal(prevRaw, &prevSt) == nil {
				for _, prev := range prevSt.Agents {
					if prev.AgentID == "" || IsConfigOnlyAgent(prev.AgentID) {
						continue
					}
					if _, overridden := savedByID[prev.AgentID]; !overridden {
						merged = append(merged, prev)
					}
				}
			}
		}
		merged = append(merged, savedEntries...)
		st := quitRestoredState{
			SavedAt: time.Now().Unix(),
			Agents:  merged,
		}
		if b, mErr := json.MarshalIndent(st, "", "  "); mErr == nil {
			_ = writeFileAtomic(quitStatePath(), b, 0600)
		}
	}
	return restored, nil
}

func isLoopbackBaseURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return false
	}
	h := strings.ToLower(u.Hostname())
	return h == "127.0.0.1" || h == "localhost" || h == "::1"
}

func isHermesManagedBySnapshot(rawCfg []byte, snap agentSnapshot) bool {
	if snap.LastAppliedFields["direct_provider"] != "" {
		return false
	}
	snapBase := strings.TrimSpace(snap.LastAppliedFields["base_url"])
	if snapBase == "" {
		return false
	}
	parsed, err := parseHermesModelYAML(rawCfg)
	if err != nil || parsed.Provider != "custom" {
		return false
	}
	return sameURLHostPort(parsed.BaseURL, snapBase)
}

func isClaudeManagedBySnapshot(rawCfg []byte, snap agentSnapshot) bool {
	if snap.LastAppliedFields["direct_provider"] != "" {
		return false
	}
	snapBase := strings.TrimSpace(snap.LastAppliedFields["base_url"])
	if snapBase == "" {
		return false
	}
	var m map[string]interface{}
	if unmarshalJSONC(rawCfg, &m) != nil || m == nil {
		return false
	}
	envMap, ok := m["env"].(map[string]interface{})
	if !ok || hasClaudeCloudOverride(envMap) {
		return false
	}
	bu, _ := envMap["ANTHROPIC_BASE_URL"].(string)
	return sameURLHostPort(bu, snapBase)
}

// RewireOnStart reconnects agents restored during the previous graceful shutdown (clearing quit_restored.json only after all succeed)
// and recovers agents left pointing at stale ports or rotated keys after an unclean exit.
func RewireOnStart(opts ApplyOptions) ([]string, error) {
	agentMu.Lock()
	defer agentMu.Unlock()

	var rewired []string
	rewiredSet := make(map[string]bool)

	p := quitStatePath()
	if fileExists(p) {
		raw, err := os.ReadFile(p)
		if err == nil {
			var st quitRestoredState
			if json.Unmarshal(raw, &st) == nil && len(st.Agents) > 0 {
				var remaining []quitRestoredEntry
				for _, entry := range st.Agents {
					if IsConfigOnlyAgent(entry.AgentID) {
						continue
					}
					applyOpts := opts
					if strings.TrimSpace(entry.ActiveModel) != "" {
						applyOpts.DefaultModel = strings.TrimSpace(entry.ActiveModel)
					}
					if err := applyAgentWithOptionsLocked(entry.AgentID, applyOpts); err == nil {
						rewired = append(rewired, entry.AgentID)
						rewiredSet[entry.AgentID] = true
					} else {
						remaining = append(remaining, entry)
					}
				}
				if len(remaining) == 0 {
					_ = os.Remove(p)
				} else {
					st.Agents = remaining
					if b, mErr := json.MarshalIndent(st, "", "  "); mErr == nil {
						_ = writeFileAtomic(p, b, 0600)
					}
				}
			} else {
				_ = os.Remove(p)
			}
		}
	}

	// Crash recovery: re-apply if a gateway-managed config still points at a stale port or rotated API key.
	for _, agID := range []string{"codex", "claude", "opencode", "agy", "openclaw", "hermes", "pi"} {
		if rewiredSet[agID] {
			continue
		}
		snap, hasSnap := loadExistingSnapshotLocked(agID)
		if !hasSnap {
			continue
		}
		if snap.LastAppliedFields["direct_provider"] != "" {
			continue
		}
		targetP := snap.Target.Path
		if targetP == "" {
			switch agID {
			case "codex":
				targetP = GetCodexConfigPath()
			case "claude":
				targetP = GetClaudeConfigPath()
			case "opencode":
				targetP = GetOpenCodeConfigPath()
			case "agy":
				targetP = GetAgyConfigPath()
			case "openclaw":
				targetP = GetOpenClawConfigPath()
			case "hermes":
				targetP = GetHermesConfigPath()
			case "pi":
				targetP = GetPiModelsConfigPath()
			}
		}
		if rawCfg, rErr := os.ReadFile(targetP); rErr == nil {
			managed := isAlreadyGatewayManaged(agID, rawCfg, opts.GatewayURL)
			if !managed && agID == "claude" {
				managed = isClaudeManagedBySnapshot(rawCfg, *snap)
			}
			if !managed && agID == "hermes" {
				managed = isHermesManagedBySnapshot(rawCfg, *snap)
			}
			if !managed {
				continue
			}
			pointedAtCurGW := isAgentPointedAtGateway(agID, rawCfg, opts.GatewayURL)
			desiredKey := strings.TrimSpace(opts.APIKey)
			keyRotated := desiredKey != "" && extractConfiguredAgentToken(agID, rawCfg) != desiredKey
			if !pointedAtCurGW || keyRotated {
				applyOpts := opts
				if snap.LastAppliedFields["model"] != "" {
					applyOpts.DefaultModel = normalizeOpenCodeModelName(snap.LastAppliedFields["model"])
				}
				if applyAgentWithOptionsLocked(agID, applyOpts) == nil {
					rewired = append(rewired, agID)
				}
			}
		}
	}

	return rewired, nil
}

func softDetachAgent(agentID, p string) error {
	switch agentID {
	case "codex":
		if !fileExists(p) {
			return nil
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		data, hasBOM := splitUTF8BOM(raw)
		cleaned := removeTopLevelTomlKeys(data, []string{"openai_base_url", "model_provider", "model_catalog_json"})
		cleaned = replaceTomlSection(cleaned, "[model_providers."+codexProviderKey+"]", "")
		cleaned = replaceTomlSection(cleaned, "[model_providers."+legacyCodexProviderAIGateway+"]", "")
		cleaned = replaceTomlSection(cleaned, "[model_providers."+legacyCodexProvider+"]", "")
		cleaned = replaceTomlSection(cleaned, "[model_providers."+codexDirectProviderKey+"]", "")
		trimmed := strings.TrimSpace(cleaned)
		if trimmed == "" || (strings.HasPrefix(trimmed, "model = ") && !strings.Contains(trimmed, "\n")) {
			return removeFilePreservingSymlink(p)
		}
		return writeFileAtomic(p, prependBOMIfNeeded([]byte(cleaned), hasBOM), 0600)

	case "claude":
		if !fileExists(p) {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		var check map[string]interface{}
		if unmarshalJSONC(data, &check) != nil {
			return nil
		}
		patched, _ := deleteJSONCPath(data, "model")
		for _, k := range []string{
			"ANTHROPIC_BASE_URL",
			"ANTHROPIC_AUTH_TOKEN",
			"ANTHROPIC_API_KEY",
			"ANTHROPIC_MODEL",
			"ANTHROPIC_SMALL_FAST_MODEL",
			"ANTHROPIC_DEFAULT_SONNET_MODEL",
			"ANTHROPIC_DEFAULT_OPUS_MODEL",
			"ANTHROPIC_DEFAULT_HAIKU_MODEL",
		} {
			patched, _ = deleteJSONCPath(patched, "env", k)
		}
		if isJSONObjectEmpty(patched, "env") {
			patched, _ = deleteJSONCPath(patched, "env")
		}
		if isJSONObjectEmpty(patched) {
			return removeFilePreservingSymlink(p)
		}
		return writeFileAtomic(p, patched, 0600)

	case "opencode":
		if !fileExists(p) {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		var cfgMap map[string]interface{}
		if unmarshalJSONC(data, &cfgMap) != nil {
			return nil
		}
		patched, _ := deleteJSONCPath(data, "baseURL")
		patched, _ = deleteJSONCPath(patched, "provider", opencodeProviderKey)
		patched, _ = deleteJSONCPath(patched, "provider", legacyOpencodeProviderKey)
		patched, _ = deleteJSONCPath(patched, "provider", opencodeDirectProviderKey)
		if isJSONObjectEmpty(patched, "provider") {
			patched, _ = deleteJSONCPath(patched, "provider")
		}
		if mod, ok := cfgMap["model"].(string); ok && (strings.HasPrefix(mod, opencodeProviderKey+"/") || strings.HasPrefix(mod, legacyOpencodeProviderKey+"/") || strings.HasPrefix(mod, opencodeDirectProviderKey+"/")) {
			patched, _ = deleteJSONCPath(patched, "model")
		}
		var afterMap map[string]interface{}
		_ = unmarshalJSONC(patched, &afterMap)
		if len(afterMap) == 0 || (len(afterMap) == 1 && afterMap["$schema"] != nil) {
			return removeFilePreservingSymlink(p)
		}
		return writeFileAtomic(p, patched, 0600)

	case "agy":
		_ = removeFileCrossPlatform(activeGCPCredsFilePath("agy"))
		if !fileExists(p) {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		var check map[string]interface{}
		if unmarshalJSONC(data, &check) != nil {
			return nil
		}
		patched, _ := deleteJSONCPath(data, "modelProvider")
		patched, _ = deleteJSONCPath(patched, "model")
		patched, _ = deleteJSONCPath(patched, "baseUrl")
		for _, k := range agyManagedEnvKeys {
			patched, _ = deleteJSONCPath(patched, "env", k)
		}
		if isJSONObjectEmpty(patched, "env") {
			patched, _ = deleteJSONCPath(patched, "env")
		}
		if isJSONObjectEmpty(patched) {
			return removeFilePreservingSymlink(p)
		}
		return writeFileAtomic(p, patched, 0600)

	case "openclaw":
		if !fileExists(p) {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		var cfgMap map[string]interface{}
		if unmarshalJSONC(data, &cfgMap) != nil {
			return nil
		}
		patched, _ := deleteJSONCPath(data, "models", "providers", openclawProviderKey)
		patched, _ = deleteJSONCPath(patched, "models", "providers", legacyOpenclawProviderKey)
		patched, _ = deleteJSONCPath(patched, "models", "providers", openclawDirectProviderKey)
		if isJSONObjectEmpty(patched, "models", "providers") {
			patched, _ = deleteJSONCPath(patched, "models", "providers")
			if modelsMap, ok := cfgMap["models"].(map[string]interface{}); ok && len(modelsMap) <= 2 {
				if _, hasMode := modelsMap["mode"]; hasMode {
					patched, _ = deleteJSONCPath(patched, "models", "mode")
				}
			}
		}
		if isJSONObjectEmpty(patched, "models") {
			patched, _ = deleteJSONCPath(patched, "models")
		}
		primary := extractOpenClawPrimaryModel(cfgMap)
		if strings.HasPrefix(primary, openclawProviderKey+"/") || strings.HasPrefix(primary, legacyOpenclawProviderKey+"/") || strings.HasPrefix(primary, openclawDirectProviderKey+"/") {
			patched, _ = deleteJSONCPath(patched, "agents", "defaults", "model", "primary")
			if isJSONObjectEmpty(patched, "agents", "defaults", "model") {
				patched, _ = deleteJSONCPath(patched, "agents", "defaults", "model")
			}
			if isJSONObjectEmpty(patched, "agents", "defaults") {
				patched, _ = deleteJSONCPath(patched, "agents", "defaults")
			}
			if isJSONObjectEmpty(patched, "agents") {
				patched, _ = deleteJSONCPath(patched, "agents")
			}
		}
		if isJSONObjectEmpty(patched) {
			return removeFilePreservingSymlink(p)
		}
		return writeFileAtomic(p, patched, 0600)

	case "hermes":
		if fileExists(p) {
			data, err := os.ReadFile(p)
			if err == nil {
				if parsed, pErr := parseHermesModelYAML(data); pErr == nil {
					keysToRemove := []string{"base_url", "api_mode"}
					if parsed.Provider == "custom" {
						keysToRemove = append(keysToRemove, "provider")
					}
					if patched, rErr := removeHermesModelKeysYAML(data, keysToRemove, true); rErr == nil {
						if len(bytes.TrimSpace(patched)) == 0 {
							if remErr := removeFilePreservingSymlink(p); remErr != nil {
								return remErr
							}
						} else if wErr := writeFileAtomic(p, patched, 0600); wErr != nil {
							return wErr
						}
					}
				}
			}
		}
		envPath := GetHermesEnvPath()
		if fileExists(envPath) {
			if rawEnv, err := os.ReadFile(envPath); err == nil {
				envMap := parseDotEnvMap(rawEnv)
				var removeKeys []string
				if envMap["OPENAI_API_KEY"] == "PROXY_MANAGED" {
					removeKeys = append(removeKeys, "OPENAI_API_KEY")
				}
				if envMap["ANTHROPIC_API_KEY"] == "PROXY_MANAGED" {
					removeKeys = append(removeKeys, "ANTHROPIC_API_KEY")
				}
				if len(removeKeys) > 0 {
					patchedEnv := patchDotEnv(rawEnv, nil, removeKeys)
					if len(patchedEnv) == 0 {
						return removeFilePreservingSymlink(envPath)
					}
					return writeFileAtomic(envPath, patchedEnv, 0600)
				}
			}
		}
		return nil

	case "pi":
		if fileExists(p) {
			data, err := os.ReadFile(p)
			if err == nil {
				var cfgMap map[string]interface{}
				if unmarshalJSONC(data, &cfgMap) == nil {
					patched, _ := deleteJSONCPath(data, "providers", piProviderKey)
					patched, _ = deleteJSONCPath(patched, "providers", legacyPiProviderKey)
					patched, _ = deleteJSONCPath(patched, "providers", piDirectProviderKey)
					if isJSONObjectEmpty(patched, "providers") {
						patched, _ = deleteJSONCPath(patched, "providers")
					}
					if isJSONObjectEmpty(patched) {
						if remErr := removeFilePreservingSymlink(p); remErr != nil {
							return remErr
						}
					} else if wErr := writeFileAtomic(p, patched, 0600); wErr != nil {
						return wErr
					}
				}
			}
		}
		settingsPath := GetPiSettingsConfigPath()
		if fileExists(settingsPath) {
			if rawSettings, err := os.ReadFile(settingsPath); err == nil {
				var settingsMap map[string]interface{}
				if unmarshalJSONC(rawSettings, &settingsMap) == nil && settingsMap != nil {
					dp, _ := settingsMap["defaultProvider"].(string)
					dp = strings.TrimSpace(dp)
					if dp == piProviderKey || dp == legacyPiProviderKey || dp == piDirectProviderKey {
						patchedSettings, _ := deleteJSONCPath(rawSettings, "defaultProvider")
						patchedSettings, _ = deleteJSONCPath(patchedSettings, "defaultModel")
						if isJSONObjectEmpty(patchedSettings) {
							return removeFilePreservingSymlink(settingsPath)
						}
						return writeFileAtomic(settingsPath, patchedSettings, 0600)
					}
				}
			}
		}
		return nil
	}
	return nil
}

func TestAgent(agentID, gatewayURL string) (bool, string, error) {
	return TestAgentWithAuth(agentID, gatewayURL, "")
}

func extractConfiguredAgentToken(agentID string, cfgBytes []byte) string {
	switch agentID {
	case "codex":
		var parsed map[string]interface{}
		if body, _ := splitUTF8BOM(cfgBytes); toml.Unmarshal(body, &parsed) == nil && parsed != nil {
			if provs, ok := parsed["model_providers"].(map[string]interface{}); ok {
				mp, _ := parsed["model_provider"].(string)
				keysToCheck := []string{codexProviderKey, legacyCodexProviderAIGateway, legacyCodexProvider}
				if mp == codexProviderKey || mp == legacyCodexProviderAIGateway || mp == legacyCodexProvider {
					keysToCheck = []string{mp}
				}
				for _, pk := range keysToCheck {
					if gwMap, ok := provs[pk].(map[string]interface{}); ok {
						if tok, _ := gwMap["experimental_bearer_token"].(string); strings.TrimSpace(tok) != "" {
							return strings.TrimSpace(tok)
						}
					}
				}
			}
		}
	case "claude":
		var m map[string]interface{}
		if unmarshalJSONC(cfgBytes, &m) == nil && m != nil {
			if envMap, ok := m["env"].(map[string]interface{}); ok {
				if tok, _ := envMap["ANTHROPIC_AUTH_TOKEN"].(string); tok != "" {
					return tok
				}
			}
		}
	case "opencode":
		var m map[string]interface{}
		if unmarshalJSONC(cfgBytes, &m) == nil && m != nil {
			if provMap, ok := m["provider"].(map[string]interface{}); ok {
				for _, pk := range []string{opencodeProviderKey, legacyOpencodeProviderKey} {
					if gwMap, ok := provMap[pk].(map[string]interface{}); ok {
						if opts, ok := gwMap["options"].(map[string]interface{}); ok {
							if tok, _ := opts["apiKey"].(string); tok != "" {
								return tok
							}
						}
					}
				}
			}
		}
	case "openclaw":
		var m map[string]interface{}
		if unmarshalJSONC(cfgBytes, &m) == nil && m != nil {
			for _, pk := range []string{openclawProviderKey, legacyOpenclawProviderKey} {
				if gwMap := extractOpenClawProviderMap(m, pk); gwMap != nil {
					if tok, _ := gwMap["apiKey"].(string); strings.TrimSpace(tok) != "" {
						return strings.TrimSpace(tok)
					}
				}
			}
		}
	case "hermes":
		if rawEnv, err := os.ReadFile(GetHermesEnvPath()); err == nil {
			envMap := parseDotEnvMap(rawEnv)
			if tok := strings.TrimSpace(envMap["OPENAI_API_KEY"]); tok != "" {
				return tok
			}
		}
	case "pi":
		var m map[string]interface{}
		if unmarshalJSONC(cfgBytes, &m) == nil && m != nil {
			for _, pk := range []string{piProviderKey, legacyPiProviderKey} {
				if gwMap := extractPiProviderMap(m, pk); gwMap != nil {
					if tok, _ := gwMap["apiKey"].(string); strings.TrimSpace(tok) != "" {
						return strings.TrimSpace(tok)
					}
				}
			}
		}
	case "agy":
		var m map[string]interface{}
		if unmarshalJSONC(cfgBytes, &m) == nil && m != nil {
			if envMap, ok := m["env"].(map[string]interface{}); ok {
				if tok := jsonEnvString(envMap, "GEMINI_API_KEY"); tok != "" {
					return tok
				}
				if tok := jsonEnvString(envMap, "GOOGLE_API_KEY"); tok != "" {
					return tok
				}
			}
		}
	}
	return ""
}

func TestAgentWithAuth(agentID, gatewayURL, gatewayAPIKey string) (bool, string, error) {
	agentMu.Lock()
	agentID = normalizeAgentID(agentID)

	if gatewayURL == "" {
		gatewayURL = "http://127.0.0.1:8399"
	}
	cleanGatewayURL := strings.TrimRight(gatewayURL, "/")

	if agentID == "agy" {
		inspect := inspectAgyStateInternal()
		var rawCfg []byte
		if fileExists(inspect.ConfigPath) {
			var err error
			rawCfg, err = os.ReadFile(inspect.ConfigPath)
			if err != nil {
				agentMu.Unlock()
				return false, fmt.Sprintf("failed to read config file: %v", err), nil
			}
			if len(bytes.TrimSpace(rawCfg)) > 0 {
				var m map[string]interface{}
				if err := unmarshalJSONC(rawCfg, &m); err != nil {
					agentMu.Unlock()
					return false, fmt.Sprintf("settings.json syntax error: %v", err), nil
				}
			}
		}
		if len(rawCfg) == 0 || !isAgentPointedAtGateway("agy", rawCfg, cleanGatewayURL) {
			directProv := activeDirectProviderFromSnapshotLocked("agy")
			isDirect := directProv != "" && isAgyPointedAtDirectProviderLocked(inspect, cleanGatewayURL)
			cliPath, cliFound := FindCLI("agy")
			agentMu.Unlock()

			cliMsg := "agy command not found in PATH"
			if cliFound {
				cliMsg = fmt.Sprintf("CLI ready (%s)", cliPath)
			}
			if inspect.AuthMode == "" || !isAgyAuthReadyForMode(inspect) {
				return false, "credentials for the current auth mode are not configured; complete credential settings or connect via local gateway", nil
			}
			if isDirect {
				endpoint := extractLiveAgentBaseURL("agy", rawCfg)
				if endpoint == "" {
					endpoint = "Google official default endpoint"
				}
				modelName := inspect.Model
				if modelName == "" {
					modelName = "default"
				}
				return true, fmt.Sprintf("Direct config valid (bypasses local gateway) · Provider: %s · Model: %s · Endpoint: %s · %s", directProv, modelName, endpoint, cliMsg), nil
			}
			modeDesc := inspect.AuthMode
			if inspect.AuthMode == "gemini-api-key" && inspect.MaskedAPIKey != "" {
				modeDesc = fmt.Sprintf("API Key (%s)", inspect.MaskedAPIKey)
			} else if inspect.AuthMode == "oauth-personal" {
				modeDesc = "Google Account (OAuth)"
			} else if inspect.AuthMode == "vertex-ai" {
				modeDesc = "Google Cloud Vertex AI"
			}
			if customBase := extractLiveAgentBaseURL("agy", rawCfg); customBase != "" {
				modeDesc = fmt.Sprintf("%s · Endpoint: %s", modeDesc, customBase)
			}
			return true, fmt.Sprintf("Config verified · Auth: %s · %s", modeDesc, cliMsg), nil
		}
	}

	var cfgPath string
	var cliName string
	var expectedModel string
	switch agentID {
	case "codex":
		cfgPath = GetCodexConfigPath()
		cliName = "codex"
	case "claude":
		cfgPath = GetClaudeConfigPath()
		cliName = "claude"
	case "opencode":
		cfgPath = resolveOpenCodeActiveTargetPath()
		cliName = "opencode"
	case "agy":
		cfgPath = GetAgyConfigPath()
		cliName = "agy"
	case "openclaw":
		cfgPath = GetOpenClawConfigPath()
		cliName = "openclaw"
	case "hermes":
		cfgPath = GetHermesConfigPath()
		cliName = "hermes"
	case "pi":
		cfgPath = GetPiModelsConfigPath()
		cliName = "pi"
	default:
		agentMu.Unlock()
		return false, fmt.Sprintf("unknown agent: %s", agentID), nil
	}

	if !fileExists(cfgPath) {
		agentMu.Unlock()
		return false, fmt.Sprintf("config file not created yet: %s; apply configuration first", cfgPath), nil
	}

	cfgBytes, err := os.ReadFile(cfgPath)
	directProv := activeDirectProviderFromSnapshotLocked(agentID)
	expectedDirectBase := activeBaseURLFromSnapshotLocked(agentID)
	agentMu.Unlock()
	if err != nil {
		return false, fmt.Sprintf("failed to read config file: %v", err), nil
	}
	if !isAgentPointedAtGateway(agentID, cfgBytes, cleanGatewayURL) {
		if directProv != "" && isAgentPointedAtDirectProvider(agentID, cfgBytes, cleanGatewayURL, expectedDirectBase) {
			return validateDirectAgentConfig(agentID, cliName, cfgPath, cfgBytes, directProv, cleanGatewayURL)
		}
		return false, "config does not point to the current local gateway address; re-apply configuration", nil
	}

	cfgContent := string(cfgBytes)
	if agentID == "codex" {
		expectedModel = extractTopLevelTomlString(cfgContent, "model")
	} else if agentID == "claude" {
		var m map[string]interface{}
		if unmarshalJSONC(cfgBytes, &m) == nil {
			expectedModel = extractClaudeActiveModel(m)
		}
	} else if agentID == "opencode" {
		var m map[string]interface{}
		if unmarshalJSONC(cfgBytes, &m) == nil {
			if mod, ok := m["model"].(string); ok {
				expectedModel = normalizeOpenCodeModelName(mod)
			}
		}
	} else if agentID == "openclaw" {
		var m map[string]interface{}
		if unmarshalJSONC(cfgBytes, &m) == nil {
			expectedModel = normalizeOpenClawModelName(extractOpenClawPrimaryModel(m))
		}
	} else if agentID == "hermes" {
		if parsed, err := parseHermesModelYAML(cfgBytes); err == nil {
			expectedModel = parsed.Default
		}
	} else if agentID == "pi" {
		_, dm := readPiSettingsProviderAndModel(GetPiSettingsConfigPath())
		expectedModel = normalizePiModelName(dm)
	} else if agentID == "agy" {
		var m map[string]interface{}
		if unmarshalJSONC(cfgBytes, &m) == nil && m != nil {
			if mod, ok := m["model"].(string); ok {
				expectedModel = strings.TrimSpace(mod)
			}
		}
	}

	client := &http.Client{Timeout: 3 * time.Second}

	if healthResp, hErr := client.Get(cleanGatewayURL + "/api/health"); hErr == nil {
		var hBody struct {
			Paused bool `json:"paused"`
		}
		_ = json.NewDecoder(healthResp.Body).Decode(&hBody)
		_ = healthResp.Body.Close()
		if hBody.Paused {
			return false, "local gateway is paused (external requests return 503); resume it from the overview page", nil
		}
	}

	tokenToTest := extractConfiguredAgentToken(agentID, cfgBytes)
	if tokenToTest == "" && strings.TrimSpace(gatewayAPIKey) != "" {
		return false, "agent config is missing the gateway API key (auth is enabled); re-apply configuration to sync the key", nil
	}
	req, err := http.NewRequest("GET", cleanGatewayURL+"/v1/models", nil)
	if err != nil {
		return false, fmt.Sprintf("failed to build gateway probe request: %v", err), nil
	}
	if tokenToTest != "" {
		req.Header.Set("Authorization", "Bearer "+tokenToTest)
	}
	resp, err := client.Do(req)
	if err != nil {
		return false, fmt.Sprintf("unable to connect to local gateway (%s): check that the gateway is running", cleanGatewayURL), nil
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized {
		return false, "agent gateway key does not match the active gateway API key (HTTP 401); re-apply configuration to sync", nil
	}
	if resp.StatusCode != http.StatusOK {
		return false, fmt.Sprintf("gateway returned unexpected HTTP status: %d", resp.StatusCode), nil
	}

	var modelsResp struct {
		Data []struct {
			ID        string   `json:"id"`
			Providers []string `json:"providers"`
		} `json:"data"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&modelsResp)

	modelRouteMsg := "gateway model pool ready"
	if expectedModel != "" && expectedModel != "auto" {
		foundModel := false
		var modelProviders []string
		for _, m := range modelsResp.Data {
			if m.ID == expectedModel {
				foundModel = true
				modelProviders = m.Providers
				break
			}
		}
		if foundModel {
			if len(modelProviders) > 0 {
				modelRouteMsg = fmt.Sprintf("model %s served by %s", expectedModel, strings.Join(modelProviders, ","))
			} else {
				modelRouteMsg = fmt.Sprintf("model %s ready", expectedModel)
			}
		} else {
			modelRouteMsg = fmt.Sprintf("note: model %s will use default gateway routing", expectedModel)
		}
	} else if expectedModel == "auto" {
		modelRouteMsg = "auto dynamic routing ready"
	}

	cliPath, cliFound := FindCLI(cliName)
	cliStatusMsg := ""
	if cliFound {
		cliStatusMsg = fmt.Sprintf("CLI ready (%s)", cliPath)
	} else {
		cliStatusMsg = fmt.Sprintf("%s command not found in PATH", cliName)
	}

	summary := fmt.Sprintf("Config active · Gateway reachable · %s · %s", modelRouteMsg, cliStatusMsg)
	return true, summary, nil
}

// SyncCodexModelsCatalog writes the gateway's available models to ~/.lapwing/codex_models_catalog.json without touching ~/.codex caches.
func SyncCodexModelsCatalog(modelNames []string) error {
	agentMu.Lock()
	defer agentMu.Unlock()
	return syncCodexModelsCatalogLocked(modelNames)
}

func syncCodexModelsCatalogLocked(modelNames []string) error {
	catalogPath := getCodexGatewayCatalogPath()

	if len(modelNames) == 0 {
		modelNames = []string{
			"auto",
			"gemini-4-carbon",
			"gemini-4-argon",
			"gemini-3.8-flash",
			"gemini-2.5-pro",
			"gemini-2.5-flash",
		}
	}

	codexDir := filepath.Dir(GetCodexConfigPath())
	var baseInstructions string
	var modelMessages map[string]interface{}
	templateCandidates := []string{
		filepath.Join(codexDir, "models_catalog.json"),
		filepath.Join(codexDir, "models_cache.json"),
		catalogPath,
	}
	for _, cand := range templateCandidates {
		if fileExists(cand) {
			if b, err := os.ReadFile(cand); err == nil {
				var tplRoot struct {
					Models []map[string]interface{} `json:"models"`
				}
				if json.Unmarshal(b, &tplRoot) == nil && len(tplRoot.Models) > 0 {
					if bi, ok := tplRoot.Models[0]["base_instructions"].(string); ok && bi != "" {
						baseInstructions = bi
					}
					if mm, ok := tplRoot.Models[0]["model_messages"].(map[string]interface{}); ok {
						modelMessages = mm
					}
					break
				}
			}
		}
	}
	if baseInstructions == "" {
		baseInstructions = "You are Codex, an expert coding agent. Follow user instructions and deliver reliable, clean code."
	}

	seen := make(map[string]bool)
	var newModels []map[string]interface{}
	for idx, m := range modelNames {
		m = strings.TrimSpace(m)
		if m == "" || seen[m] {
			continue
		}
		seen[m] = true
		desc := "Routed via local AI gateway"
		displayName := m
		if m == "auto" {
			displayName = "auto (Dynamic Routing)"
			desc = "Automatically selects the optimal model and upstream provider based on context and cache affinity"
		}

		item := map[string]interface{}{
			"slug":                             m,
			"display_name":                     displayName,
			"description":                      desc,
			"default_reasoning_level":          "low",
			"default_reasoning_summary":        "none",
			"default_verbosity":                "low",
			"context_window":                   1000000,
			"max_context_window":               1000000,
			"effective_context_window_percent": 95,
			"apply_patch_tool_type":            "freeform",
			"shell_type":                       "shell_command",
			"visibility":                       "list",
			"supported_in_api":                 true,
			"support_verbosity":                true,
			"supports_parallel_tool_calls":     true,
			"supports_image_detail_original":   true,
			"supports_reasoning_summaries":     true,
			"supports_search_tool":             true,
			"priority":                         idx + 1,
			"input_modalities":                 []string{"text", "image"},
			"service_tiers":                    []interface{}{},
			"additional_speed_tiers":           []interface{}{},
			"experimental_supported_tools":     []interface{}{},
			"base_instructions":                baseInstructions,
			"supported_reasoning_levels": []map[string]string{
				{"effort": "low", "description": "Fast responses with lighter reasoning"},
				{"effort": "medium", "description": "Balances speed and reasoning depth for everyday tasks"},
				{"effort": "high", "description": "Greater reasoning depth for complex problems"},
			},
			"truncation_policy": map[string]interface{}{
				"limit": 10000,
				"mode":  "tokens",
			},
			"web_search_tool_type": "text_and_image",
		}
		if modelMessages != nil {
			item["model_messages"] = modelMessages
		}
		newModels = append(newModels, item)
	}

	catalogData := map[string]interface{}{
		"models": newModels,
	}
	catalogBytes, err := json.MarshalIndent(catalogData, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(catalogPath, append(catalogBytes, '\n'), 0600)
}

func SyncCodexModelsCache(modelNames []string) error {
	return SyncCodexModelsCatalog(modelNames)
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}
