package agent

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// DirectProviderOptions configures direct upstream credentials and base URL in an agent's native config
// (bypassing the local gateway). Only protocol-compatible providers are allowed, and at most one provider
// is active per agent at a time.
type DirectProviderOptions struct {
	ProviderName    string
	ProviderType    string // "gcp_vertex_ai" | "google_ai_studio" | "openai_responses" | "openai_chat" | "openai_compatible" | "anthropic"
	AuthType        string // "api_key" | "credentials_json"
	APIKey          string
	CredentialsJSON string
	BaseURL         string // Optional custom base URL; empty uses the official default endpoint.
	CustomBaseURL   bool   // True when BaseURL was overridden specifically for this agent.
	ProviderBaseURL string // Provider base URL at apply time, used to detect upstream URL rotation during sync.
	GatewayURL      string // Local gateway URL, rejected as a direct target.
	ProjectID       string
	Location        string
	Model           string
	Models          []string
}

func agentManagedCredsDir() string {
	dir := filepath.Join(getGatewayPrivateDir(), "agent_creds")
	_ = os.MkdirAll(dir, 0700)
	_ = os.Chmod(dir, 0700)
	return dir
}

func activeGCPCredsFilePath(agentID string) string {
	return filepath.Join(agentManagedCredsDir(), fmt.Sprintf("%s_active_gcp_creds.json", normalizeAgentID(agentID)))
}

func isVertexType(t string) bool {
	tl := strings.ToLower(strings.TrimSpace(t))
	return tl == "gcp_vertex_ai" || tl == "vertex_ai" || tl == "gcp"
}

func isAIStudioType(t string) bool {
	tl := strings.ToLower(strings.TrimSpace(t))
	return tl == "google_ai_studio" || tl == "ai_studio"
}

func isOpenAIResponsesType(t string) bool {
	tl := strings.ToLower(strings.TrimSpace(t))
	return tl == "openai_responses" || tl == "responses"
}

func isOpenAIChatCompatibleType(t string) bool {
	tl := strings.ToLower(strings.TrimSpace(t))
	switch tl {
	case "openai_chat", "openai_compatible", "openrouter", "nvidia":
		return true
	default:
		return false
	}
}

func isAnthropicType(t string) bool {
	tl := strings.ToLower(strings.TrimSpace(t))
	return tl == "anthropic" || tl == "anthropic_messages" || tl == "anthropic_compatible"
}

// IsDirectCompatible reports whether the agent natively speaks the provider's protocol.
func IsDirectCompatible(agentID, providerType string) bool {
	switch normalizeAgentID(agentID) {
	case "codex":
		return isOpenAIResponsesType(providerType)
	case "opencode":
		return isOpenAIChatCompatibleType(providerType)
	case "claude":
		return isAnthropicType(providerType)
	case "agy":
		return isVertexType(providerType) || isAIStudioType(providerType)
	case "openclaw", "hermes":
		return isOpenAIChatCompatibleType(providerType) || isAnthropicType(providerType)
	case "pi":
		return isOpenAIChatCompatibleType(providerType) || isOpenAIResponsesType(providerType) || isAnthropicType(providerType)
	default:
		return false
	}
}

func validateDirectBaseURL(rawBaseURL, gatewayURL string) (string, error) {
	trimmed := strings.TrimSpace(rawBaseURL)
	if trimmed == "" {
		return "", nil
	}
	u, err := url.Parse(trimmed)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || strings.TrimSpace(u.Host) == "" {
		return "", fmt.Errorf("invalid direct base URL (%s): must start with http:// or https:// and include a valid host", trimmed)
	}
	if sameURLHostPort(trimmed, gatewayURL) {
		return "", fmt.Errorf("direct base URL cannot point to the local gateway (%s); switch to gateway mode instead", trimmed)
	}
	return strings.TrimRight(trimmed, "/"), nil
}

func normalizeOpenAIV1BaseURL(cleanURL string, defaultOfficialURL string) string {
	if cleanURL == "" {
		return defaultOfficialURL
	}
	if u, err := url.Parse(cleanURL); err == nil && (u.Path == "" || u.Path == "/") {
		return cleanURL + "/v1"
	}
	return cleanURL
}

func normalizeAnthropicDirectBaseURL(cleanURL string) string {
	if cleanURL == "" {
		return ""
	}
	cleanURL = strings.TrimSuffix(cleanURL, "/v1/messages")
	cleanURL = strings.TrimSuffix(cleanURL, "/v1")
	return strings.TrimRight(cleanURL, "/")
}

func validateGCPCredsJSONBasic(rawJSON string) (extractedProjectID string, err error) {
	trimmed := strings.TrimSpace(rawJSON)
	if trimmed == "" {
		return "", fmt.Errorf("provider has no valid GCP JSON credentials configured")
	}
	var parsed struct {
		Type           string `json:"type"`
		ProjectID      string `json:"project_id"`
		QuotaProjectID string `json:"quota_project_id"`
		ClientEmail    string `json:"client_email"`
		PrivateKey     string `json:"private_key"`
		RefreshToken   string `json:"refresh_token"`
	}
	if err := json.Unmarshal([]byte(trimmed), &parsed); err != nil {
		return "", fmt.Errorf("failed to parse GCP JSON credentials: %w", err)
	}
	switch parsed.Type {
	case "service_account":
		if strings.TrimSpace(parsed.ClientEmail) == "" || strings.TrimSpace(parsed.PrivateKey) == "" {
			return "", fmt.Errorf("service_account credentials missing client_email or private_key")
		}
	case "authorized_user":
		if strings.TrimSpace(parsed.RefreshToken) == "" {
			return "", fmt.Errorf("authorized_user credentials missing refresh_token")
		}
	default:
		return "", fmt.Errorf("unsupported GCP JSON credentials type: %s", parsed.Type)
	}
	proj := strings.TrimSpace(parsed.ProjectID)
	if proj == "" {
		proj = strings.TrimSpace(parsed.QuotaProjectID)
	}
	return proj, nil
}

// ApplyDirectProvider writes a single protocol-compatible provider directly into the agent's native config.
func ApplyDirectProvider(agentID string, opts DirectProviderOptions) error {
	agentMu.Lock()
	defer agentMu.Unlock()

	agentID = normalizeAgentID(agentID)
	provName := strings.TrimSpace(opts.ProviderName)
	if provName == "" {
		return fmt.Errorf("provider name is required")
	}
	if !IsConfigOnlyAgent(agentID) {
		cleanURL, err := validateDirectBaseURL(opts.BaseURL, opts.GatewayURL)
		if err != nil {
			return err
		}
		opts.BaseURL = cleanURL
	}
	removeAgentFromQuitStateLocked(agentID)

	switch agentID {
	case "agy":
		return applyDirectProviderToAgyLocked(opts)
	case "claude":
		return applyDirectProviderToClaudeLocked(opts)
	case "codex":
		return applyDirectProviderToCodexLocked(opts)
	case "opencode":
		return applyDirectProviderToOpenCodeLocked(opts)
	case "openclaw":
		return applyDirectProviderToOpenClawLocked(opts)
	case "hermes":
		return applyDirectProviderToHermesLocked(opts)
	case "pi":
		return applyDirectProviderToPiLocked(opts)
	default:
		return fmt.Errorf("unknown agent: %s", agentID)
	}
}

func applyDirectProviderToAgyLocked(opts DirectProviderOptions) error {
	if !IsDirectCompatible("agy", opts.ProviderType) {
		return fmt.Errorf("Antigravity CLI (agy) direct mode only supports Google AI Studio or Google Cloud Vertex AI providers; provider [%s] (%s) is incompatible, use gateway mode instead", opts.ProviderName, opts.ProviderType)
	}

	cfgPath := GetAgyConfigPath()

	var rawSettings []byte
	preTargetHash := ""
	if fileExists(cfgPath) {
		b, err := os.ReadFile(cfgPath)
		if err != nil {
			return err
		}
		rawSettings = b
		preTargetHash = sha256Hex(rawSettings)
		body, _ := splitUTF8BOM(rawSettings)
		if len(bytes.TrimSpace(body)) > 0 {
			var check map[string]interface{}
			if err := unmarshalJSONC(rawSettings, &check); err != nil {
				return fmt.Errorf("failed to parse existing %s; aborted write to protect original file: %w", cfgPath, err)
			}
		}
	}

	if err := os.MkdirAll(filepath.Dir(cfgPath), 0700); err != nil {
		return err
	}
	if err := ensureSnapshot("agy", cfgPath, opts.GatewayURL); err != nil {
		return fmt.Errorf("failed to create Antigravity CLI (agy) config backup: %w", err)
	}

	patchedSettings := rawSettings
	var err error
	patchedSettings, _ = deleteJSONCPath(patchedSettings, "baseUrl")
	for _, legacyKey := range []string{"GEMINI_BASE_URL", "GOOGLE_VERTEX_BASE_URL"} {
		patchedSettings, _ = deleteJSONCPath(patchedSettings, "env", legacyKey)
	}

	patchedSettings, err = setJSONCPath(patchedSettings, "gemini", "modelProvider")
	if err != nil {
		return err
	}

	var authMode string
	appliedBaseURL := ""
	if isAIStudioType(opts.ProviderType) {
		if strings.TrimSpace(opts.APIKey) == "" {
			return fmt.Errorf("selected provider [%s] has no API key configured", opts.ProviderName)
		}
		authMode = "gemini-api-key"
		patchedSettings, err = setJSONCPath(patchedSettings, strings.TrimSpace(opts.APIKey), "env", "GEMINI_API_KEY")
		if err != nil {
			return err
		}
		customBase := strings.TrimRight(strings.TrimSpace(opts.BaseURL), "/")
		if customBase != "" && !strings.EqualFold(customBase, "https://generativelanguage.googleapis.com") {
			patchedSettings, err = setJSONCPath(patchedSettings, customBase, "env", "GOOGLE_GEMINI_BASE_URL")
			if err != nil {
				return err
			}
			appliedBaseURL = customBase
		} else {
			patchedSettings, _ = deleteJSONCPath(patchedSettings, "env", "GOOGLE_GEMINI_BASE_URL")
		}
		for _, rk := range []string{
			"GOOGLE_API_KEY",
			"GOOGLE_CLOUD_PROJECT",
			"GOOGLE_CLOUD_LOCATION",
			"GOOGLE_APPLICATION_CREDENTIALS",
			"GOOGLE_GENAI_USE_VERTEXAI",
		} {
			patchedSettings, _ = deleteJSONCPath(patchedSettings, "env", rk)
		}
	} else {
		authMode = "vertex-ai"
		patchedSettings, _ = deleteJSONCPath(patchedSettings, "env", "GOOGLE_GEMINI_BASE_URL")
		patchedSettings, err = setJSONCPath(patchedSettings, "true", "env", "GOOGLE_GENAI_USE_VERTEXAI")
		if err != nil {
			return err
		}
		proj := strings.TrimSpace(opts.ProjectID)
		loc := strings.TrimSpace(opts.Location)
		if loc == "" {
			loc = "global"
		}
		patchedSettings, err = setJSONCPath(patchedSettings, loc, "env", "GOOGLE_CLOUD_LOCATION")
		if err != nil {
			return err
		}

		if strings.EqualFold(strings.TrimSpace(opts.AuthType), "credentials_json") {
			detectedProj, err := validateGCPCredsJSONBasic(opts.CredentialsJSON)
			if err != nil {
				return err
			}
			if proj == "" {
				proj = detectedProj
			}
			if proj == "" {
				return fmt.Errorf("selected GCP provider [%s] is missing Project ID", opts.ProviderName)
			}
			credsPath := activeGCPCredsFilePath("agy")
			if err := writeFileAtomic(credsPath, []byte(strings.TrimSpace(opts.CredentialsJSON)+"\n"), 0600); err != nil {
				return fmt.Errorf("failed to write GCP credentials file: %w", err)
			}
			patchedSettings, err = setJSONCPath(patchedSettings, proj, "env", "GOOGLE_CLOUD_PROJECT")
			if err != nil {
				return err
			}
			patchedSettings, err = setJSONCPath(patchedSettings, credsPath, "env", "GOOGLE_APPLICATION_CREDENTIALS")
			if err != nil {
				return err
			}
			patchedSettings, _ = deleteJSONCPath(patchedSettings, "env", "GEMINI_API_KEY")
			patchedSettings, _ = deleteJSONCPath(patchedSettings, "env", "GOOGLE_API_KEY")
		} else {
			if strings.TrimSpace(opts.APIKey) == "" {
				return fmt.Errorf("selected GCP provider [%s] has no API key configured", opts.ProviderName)
			}
			patchedSettings, err = setJSONCPath(patchedSettings, strings.TrimSpace(opts.APIKey), "env", "GOOGLE_API_KEY")
			if err != nil {
				return err
			}
			if proj != "" {
				patchedSettings, err = setJSONCPath(patchedSettings, proj, "env", "GOOGLE_CLOUD_PROJECT")
				if err != nil {
					return err
				}
			} else {
				patchedSettings, _ = deleteJSONCPath(patchedSettings, "env", "GOOGLE_CLOUD_PROJECT")
			}
			patchedSettings, _ = deleteJSONCPath(patchedSettings, "env", "GEMINI_API_KEY")
			patchedSettings, _ = deleteJSONCPath(patchedSettings, "env", "GOOGLE_APPLICATION_CREDENTIALS")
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

	var verify map[string]interface{}
	if err := unmarshalJSONC(patchedSettings, &verify); err != nil {
		return fmt.Errorf("generated Antigravity CLI (agy) config failed JSONC validation: %w", err)
	}

	if err := writeFileAtomic(cfgPath, patchedSettings, 0600); err != nil {
		return err
	}
	if !isVertexType(opts.ProviderType) || !strings.EqualFold(strings.TrimSpace(opts.AuthType), "credentials_json") {
		_ = removeFileCrossPlatform(activeGCPCredsFilePath("agy"))
	}

	customFlag := ""
	if opts.CustomBaseURL {
		customFlag = "1"
	}
	appliedFields := map[string]string{
		"auth_mode":         authMode,
		"model":             modelName,
		"direct_provider":   opts.ProviderName,
		"base_url":          appliedBaseURL,
		"custom_base_url":   customFlag,
		"provider_base_url": strings.TrimRight(strings.TrimSpace(opts.ProviderBaseURL), "/"),
	}
	updateSnapshotAppliedState("agy", "-", appliedFields, nil, preTargetHash, patchedSettings, nil, nil)
	return nil
}

func applyDirectProviderToClaudeLocked(opts DirectProviderOptions) error {
	if !IsDirectCompatible("claude", opts.ProviderType) {
		return fmt.Errorf("Claude Code direct mode only supports Anthropic Messages providers; provider [%s] (%s) is incompatible, use gateway mode instead", opts.ProviderName, opts.ProviderType)
	}
	if strings.TrimSpace(opts.APIKey) == "" {
		return fmt.Errorf("selected provider [%s] has no API key configured", opts.ProviderName)
	}

	p := GetClaudeConfigPath()
	onboardingPath := getClaudeOnboardingStatePath()
	if err := ensureSnapshot("claude", p, opts.GatewayURL, onboardingPath); err != nil {
		return fmt.Errorf("failed to create Claude Code config backup: %w", err)
	}

	var rawBytes []byte
	preTargetHash := ""
	if fileExists(p) {
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rawBytes = b
		preTargetHash = sha256Hex(rawBytes)
		if len(bytes.TrimSpace(rawBytes)) > 0 {
			var check map[string]interface{}
			if err := unmarshalJSONC(rawBytes, &check); err != nil {
				return fmt.Errorf("failed to parse existing %s: %w", p, err)
			}
		}
	}

	patched := rawBytes
	var err error
	for _, k := range claudeManagedEnvKeys {
		patched, _ = deleteJSONCPath(patched, "env", k)
	}

	appliedBaseURL := normalizeAnthropicDirectBaseURL(opts.BaseURL)
	isOfficialAnthropic := appliedBaseURL == ""
	if !isOfficialAnthropic {
		if u, uErr := url.Parse(appliedBaseURL); uErr == nil && strings.EqualFold(u.Hostname(), "api.anthropic.com") {
			isOfficialAnthropic = true
			appliedBaseURL = ""
		}
	}
	if !isOfficialAnthropic {
		// Use ANTHROPIC_AUTH_TOKEN (Bearer auth) for third-party relays to avoid Claude Code prompts and dual-credential conflicts.
		patched, err = setJSONCPath(patched, strings.TrimSpace(opts.APIKey), "env", "ANTHROPIC_AUTH_TOKEN")
		if err != nil {
			return err
		}
		patched, err = setJSONCPath(patched, appliedBaseURL, "env", "ANTHROPIC_BASE_URL")
		if err != nil {
			return err
		}
	} else {
		// Official api.anthropic.com uses ANTHROPIC_API_KEY (x-api-key).
		patched, err = setJSONCPath(patched, strings.TrimSpace(opts.APIKey), "env", "ANTHROPIC_API_KEY")
		if err != nil {
			return err
		}
	}

	modelName := strings.TrimSpace(opts.Model)
	if modelName != "" {
		patched, err = setJSONCPath(patched, modelName, "model")
		if err != nil {
			return err
		}
		for _, tierKey := range []string{
			"ANTHROPIC_SMALL_FAST_MODEL",
			"ANTHROPIC_DEFAULT_SONNET_MODEL",
			"ANTHROPIC_DEFAULT_OPUS_MODEL",
			"ANTHROPIC_DEFAULT_HAIKU_MODEL",
		} {
			patched, err = setJSONCPath(patched, modelName, "env", tierKey)
			if err != nil {
				return err
			}
		}
	} else {
		// Clear stale top-level model (e.g. "auto") so direct mode uses the upstream default.
		patched, err = deleteJSONCPath(patched, "model")
		if err != nil {
			return err
		}
	}

	var verify map[string]interface{}
	if err := unmarshalJSONC(patched, &verify); err != nil {
		return fmt.Errorf("generated Claude Code config failed JSONC validation: %w", err)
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
		"model":             modelName,
		"direct_provider":   opts.ProviderName,
		"base_url":          appliedBaseURL,
		"custom_base_url":   boolFlagStr(opts.CustomBaseURL),
		"provider_base_url": strings.TrimRight(strings.TrimSpace(opts.ProviderBaseURL), "/"),
	}
	updateSnapshotAppliedState("claude", "-", appliedFields, &injectedOnboarding, preTargetHash, patched, preExtraHashes, extraHashes)
	return nil
}

func applyDirectProviderToCodexLocked(opts DirectProviderOptions) error {
	if !IsDirectCompatible("codex", opts.ProviderType) {
		return fmt.Errorf("Codex direct mode only supports OpenAI Responses (openai_responses) providers; provider [%s] (%s) is incompatible, use gateway mode instead", opts.ProviderName, opts.ProviderType)
	}
	if strings.TrimSpace(opts.APIKey) == "" {
		return fmt.Errorf("selected provider [%s] has no API key configured", opts.ProviderName)
	}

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
	if err := ensureSnapshot("codex", p, opts.GatewayURL, authP); err != nil {
		return fmt.Errorf("failed to create Codex config backup: %w", err)
	}

	// Never touch ~/.codex/auth.json here so the user's ChatGPT OAuth session stays intact.
	cleaned := removeTopLevelTomlKeys(existingContent, []string{"model_provider", "model_catalog_json", "openai_base_url"})
	cleaned = replaceTomlSection(cleaned, "[model_providers."+codexProviderKey+"]", "")
	cleaned = replaceTomlSection(cleaned, "[model_providers."+legacyCodexProviderAIGateway+"]", "")
	cleaned = replaceTomlSection(cleaned, "[model_providers."+legacyCodexProvider+"]", "")
	cleaned = replaceTomlSection(cleaned, "[model_providers."+codexDirectProviderKey+"]", "")

	effectiveBaseURL := normalizeOpenAIV1BaseURL(opts.BaseURL, "https://api.openai.com/v1")
	modelName := strings.TrimSpace(opts.Model)
	if modelName == "" {
		modelName = "gpt-5-codex"
	}

	updates := map[string]string{
		"model":          modelName,
		"model_provider": codexDirectProviderKey,
	}
	patched := patchTomlConfig([]byte(cleaned), updates)

	// Codex CLI >= 0.169 only supports wire_api = "responses".
	providerTable := fmt.Sprintf(
		"[model_providers.%s]\nname = %s\nbase_url = %s\nwire_api = \"responses\"\nexperimental_bearer_token = %s\n",
		codexDirectProviderKey,
		strconv.Quote(opts.ProviderName),
		strconv.Quote(effectiveBaseURL),
		strconv.Quote(strings.TrimSpace(opts.APIKey)),
	)
	patched = replaceTomlSection(patched, "[model_providers."+codexDirectProviderKey+"]", providerTable)

	var verify map[string]interface{}
	if err := toml.Unmarshal([]byte(patched), &verify); err != nil {
		return fmt.Errorf("generated Codex TOML config failed validation; write aborted: %w", err)
	}

	finalBytes := prependBOMIfNeeded([]byte(patched), hasBOM)
	if err := writeFileAtomic(p, finalBytes, 0600); err != nil {
		return err
	}

	appliedFields := map[string]string{
		"model":             modelName,
		"model_provider":    codexDirectProviderKey,
		"direct_provider":   opts.ProviderName,
		"base_url":          effectiveBaseURL,
		"custom_base_url":   boolFlagStr(opts.CustomBaseURL),
		"provider_base_url": strings.TrimRight(strings.TrimSpace(opts.ProviderBaseURL), "/"),
	}
	updateSnapshotAppliedState("codex", "-", appliedFields, nil, preTargetHash, finalBytes, nil, nil)
	return nil
}

func applyDirectProviderToOpenCodeLocked(opts DirectProviderOptions) error {
	if !IsDirectCompatible("opencode", opts.ProviderType) {
		return fmt.Errorf("OpenCode direct mode only supports OpenAI-compatible providers (openai_chat / openai_compatible); provider [%s] (%s) is incompatible, use gateway mode instead", opts.ProviderName, opts.ProviderType)
	}
	if strings.TrimSpace(opts.APIKey) == "" {
		return fmt.Errorf("selected provider [%s] has no API key configured", opts.ProviderName)
	}

	p := resolveOpenCodeActiveTargetPath()
	isStrictJSONTarget := strings.HasSuffix(strings.ToLower(p), ".json")
	if err := ensureSnapshot("opencode", p, opts.GatewayURL); err != nil {
		return fmt.Errorf("failed to create OpenCode config backup: %w", err)
	}

	var rawBytes []byte
	var existingMap map[string]interface{}
	preTargetHash := ""
	if fileExists(p) {
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rawBytes = b
		preTargetHash = sha256Hex(rawBytes)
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

	if snap, ok := loadExistingSnapshotLocked("opencode"); !ok || !snap.FieldStash["provider."+opencodeProviderKey].Existed {
		patched, _ = deleteJSONCPath(patched, "provider", opencodeProviderKey)
		patched, _ = deleteJSONCPath(patched, "provider", legacyOpencodeProviderKey)
	}
	if existingMap != nil {
		if _, hasLegacyBase := existingMap["baseURL"]; hasLegacyBase {
			patched, _ = deleteJSONCPath(patched, "baseURL")
		}
		if _, hasLegacyKey := existingMap["apiKey"]; hasLegacyKey {
			patched, _ = deleteJSONCPath(patched, "apiKey")
		}
	}

	effectiveBaseURL := normalizeOpenAIV1BaseURL(opts.BaseURL, "https://api.openai.com/v1")
	cleanModel := normalizeOpenCodeModelName(opts.Model)
	if cleanModel == "" && len(opts.Models) > 0 {
		cleanModel = normalizeOpenCodeModelName(opts.Models[0])
	}
	if cleanModel == "" {
		cleanModel = "gpt-4o"
	}

	modelsObj := make(map[string]interface{})
	allModels := append([]string{cleanModel}, opts.Models...)
	for _, m := range allModels {
		mName := normalizeOpenCodeModelName(m)
		if mName == "" {
			continue
		}
		if _, exists := modelsObj[mName]; !exists {
			modelsObj[mName] = map[string]interface{}{
				"name": mName,
				"modalities": map[string]interface{}{
					"input":  modelInputModalities(mName),
					"output": []string{"text"},
				},
			}
		}
	}

	directProvObj := map[string]interface{}{
		"npm":  "@ai-sdk/openai-compatible",
		"name": opts.ProviderName,
		"options": map[string]interface{}{
			"baseURL": effectiveBaseURL,
			"apiKey":  strings.TrimSpace(opts.APIKey),
		},
		"models": modelsObj,
	}

	patched, err = setJSONCPath(patched, directProvObj, "provider", opencodeDirectProviderKey)
	if err != nil {
		return err
	}
	fullModel := opencodeDirectProviderKey + "/" + cleanModel
	patched, err = setJSONCPath(patched, fullModel, "model")
	if err != nil {
		return err
	}

	if isStrictJSONTarget {
		body, hasBOM := splitUTF8BOM(patched)
		var normMap map[string]interface{}
		if json.Unmarshal(body, &normMap) != nil && unmarshalJSONC(body, &normMap) == nil {
			body = stripJSONC(body)
			patched = prependBOMIfNeeded(body, hasBOM)
		}
		if err := json.Unmarshal(body, &normMap); err != nil {
			return fmt.Errorf("generated OpenCode JSON config failed validation: %w", err)
		}
	}

	if err := writeFileAtomic(p, patched, 0600); err != nil {
		return err
	}
	appliedFields := map[string]string{
		"model":             fullModel,
		"direct_provider":   opts.ProviderName,
		"base_url":          effectiveBaseURL,
		"custom_base_url":   boolFlagStr(opts.CustomBaseURL),
		"provider_base_url": strings.TrimRight(strings.TrimSpace(opts.ProviderBaseURL), "/"),
	}
	updateSnapshotAppliedState("opencode", "-", appliedFields, nil, preTargetHash, patched, nil, nil)
	return nil
}

func applyDirectProviderToOpenClawLocked(opts DirectProviderOptions) error {
	if !IsDirectCompatible("openclaw", opts.ProviderType) {
		return fmt.Errorf("OpenClaw direct mode only supports OpenAI-compatible or Anthropic providers; provider [%s] (%s) is incompatible, use gateway mode instead", opts.ProviderName, opts.ProviderType)
	}
	if strings.TrimSpace(opts.APIKey) == "" {
		return fmt.Errorf("selected provider [%s] has no API key configured", opts.ProviderName)
	}

	p := GetOpenClawConfigPath()
	var rawBytes []byte
	var existingMap map[string]interface{}
	preTargetHash := ""
	if fileExists(p) {
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rawBytes = b
		preTargetHash = sha256Hex(rawBytes)
		body, _ := splitUTF8BOM(rawBytes)
		if len(strings.TrimSpace(string(body))) > 0 {
			if err := unmarshalJSONC(rawBytes, &existingMap); err != nil {
				return fmt.Errorf("failed to parse existing %s; aborted write to protect original file: %w", p, err)
			}
		}
	}

	if err := ensureSnapshot("openclaw", p, opts.GatewayURL); err != nil {
		return fmt.Errorf("failed to create OpenClaw config backup: %w", err)
	}

	var apiType, effectiveBaseURL, defaultModel string
	if isAnthropicType(opts.ProviderType) {
		apiType = "anthropic-messages"
		effectiveBaseURL = normalizeAnthropicDirectBaseURL(opts.BaseURL)
		if effectiveBaseURL == "" {
			effectiveBaseURL = "https://api.anthropic.com"
		}
		defaultModel = "claude-sonnet-4-5"
	} else {
		apiType = "openai-completions"
		effectiveBaseURL = normalizeOpenAIV1BaseURL(opts.BaseURL, "https://api.openai.com/v1")
		defaultModel = "gpt-4o"
	}

	cleanModel := normalizeOpenClawModelName(opts.Model)
	if cleanModel == "" && len(opts.Models) > 0 {
		cleanModel = normalizeOpenClawModelName(opts.Models[0])
	}
	if cleanModel == "" {
		cleanModel = defaultModel
	}

	seenModels := make(map[string]bool)
	var modelsArr []map[string]interface{}
	for _, m := range append([]string{cleanModel}, opts.Models...) {
		mName := normalizeOpenClawModelName(m)
		if mName == "" || seenModels[mName] {
			continue
		}
		seenModels[mName] = true
		modelsArr = append(modelsArr, buildPiModelEntry(mName))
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

	if snap, ok := loadExistingSnapshotLocked("openclaw"); !ok || !snap.FieldStash["models.providers."+openclawProviderKey].Existed {
		patched, _ = deleteJSONCPath(patched, "models", "providers", openclawProviderKey)
		patched, _ = deleteJSONCPath(patched, "models", "providers", legacyOpenclawProviderKey)
	}

	directProvObj := map[string]interface{}{
		"baseUrl": effectiveBaseURL,
		"apiKey":  strings.TrimSpace(opts.APIKey),
		"api":     apiType,
		"models":  modelsArr,
	}
	patched, err = setJSONCPath(patched, directProvObj, "models", "providers", openclawDirectProviderKey)
	if err != nil {
		return err
	}

	fullModel := openclawDirectProviderKey + "/" + cleanModel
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
		"direct_provider":   opts.ProviderName,
		"base_url":          effectiveBaseURL,
		"custom_base_url":   boolFlagStr(opts.CustomBaseURL),
		"provider_base_url": strings.TrimRight(strings.TrimSpace(opts.ProviderBaseURL), "/"),
	}
	updateSnapshotAppliedState("openclaw", "-", appliedFields, nil, preTargetHash, patched, nil, nil)
	return nil
}

func applyDirectProviderToHermesLocked(opts DirectProviderOptions) error {
	if !IsDirectCompatible("hermes", opts.ProviderType) {
		return fmt.Errorf("Hermes Agent direct mode only supports OpenAI-compatible or Anthropic providers; provider [%s] (%s) is incompatible, use gateway mode instead", opts.ProviderName, opts.ProviderType)
	}
	if strings.TrimSpace(opts.APIKey) == "" {
		return fmt.Errorf("selected provider [%s] has no API key configured", opts.ProviderName)
	}

	cfgPath := GetHermesConfigPath()
	envPath := GetHermesEnvPath()

	var rawCfg []byte
	preTargetHash := ""
	if fileExists(cfgPath) {
		b, err := os.ReadFile(cfgPath)
		if err != nil {
			return err
		}
		rawCfg = b
		preTargetHash = sha256Hex(rawCfg)
		if err := validateSimpleYAMLIndentation(rawCfg); err != nil {
			return fmt.Errorf("failed to parse existing %s; aborted write to protect original file: %w", cfgPath, err)
		}
	}

	if err := ensureSnapshot("hermes", cfgPath, opts.GatewayURL, envPath); err != nil {
		return fmt.Errorf("failed to create Hermes Agent config backup: %w", err)
	}

	var apiMode, effectiveBaseURL, envKeyName, otherEnvKey, defaultModel string
	if isAnthropicType(opts.ProviderType) {
		apiMode = "anthropic_messages"
		effectiveBaseURL = normalizeAnthropicDirectBaseURL(opts.BaseURL)
		if effectiveBaseURL == "" {
			effectiveBaseURL = "https://api.anthropic.com"
		}
		envKeyName = "ANTHROPIC_API_KEY"
		otherEnvKey = "OPENAI_API_KEY"
		defaultModel = "claude-sonnet-4-5"
	} else {
		apiMode = "chat_completions"
		effectiveBaseURL = normalizeOpenAIV1BaseURL(opts.BaseURL, "https://api.openai.com/v1")
		envKeyName = "OPENAI_API_KEY"
		otherEnvKey = "ANTHROPIC_API_KEY"
		defaultModel = "gpt-4o"
	}

	modelName := normalizeOpenClawModelName(opts.Model)
	if modelName == "" && len(opts.Models) > 0 {
		modelName = normalizeOpenClawModelName(opts.Models[0])
	}
	if modelName == "" {
		modelName = defaultModel
	}

	patchedCfg, err := patchHermesModelYAML(rawCfg, map[string]string{
		"default":  modelName,
		"provider": "custom",
		"base_url": effectiveBaseURL,
		"api_mode": apiMode,
	})
	if err != nil {
		return fmt.Errorf("failed to generate Hermes Agent YAML config: %w", err)
	}
	if err := writeFileAtomic(cfgPath, patchedCfg, 0600); err != nil {
		return err
	}

	var rawEnv []byte
	preExtraHashes := map[string]string{}
	var removeKeys []string
	if fileExists(envPath) {
		if b, rErr := os.ReadFile(envPath); rErr == nil {
			rawEnv = b
			preExtraHashes[envPath] = sha256Hex(rawEnv)
			if parseDotEnvMap(rawEnv)[otherEnvKey] == "PROXY_MANAGED" {
				removeKeys = append(removeKeys, otherEnvKey)
			}
		}
	}
	patchedEnv := patchDotEnv(rawEnv, map[string]string{
		envKeyName: strings.TrimSpace(opts.APIKey),
	}, removeKeys)
	if err := writeFileAtomic(envPath, patchedEnv, 0600); err != nil {
		return err
	}

	extraHashes := map[string]string{
		envPath: sha256Hex(patchedEnv),
	}
	appliedFields := map[string]string{
		"model":             modelName,
		"direct_provider":   opts.ProviderName,
		"base_url":          effectiveBaseURL,
		"custom_base_url":   boolFlagStr(opts.CustomBaseURL),
		"provider_base_url": strings.TrimRight(strings.TrimSpace(opts.ProviderBaseURL), "/"),
		"api_mode":          apiMode,
	}
	updateSnapshotAppliedState("hermes", "-", appliedFields, nil, preTargetHash, patchedCfg, preExtraHashes, extraHashes)
	return nil
}

func applyDirectProviderToPiLocked(opts DirectProviderOptions) error {
	if !IsDirectCompatible("pi", opts.ProviderType) {
		return fmt.Errorf("Pi direct mode only supports OpenAI Chat Completions, OpenAI Responses, or Anthropic providers; provider [%s] (%s) is incompatible, use gateway mode instead", opts.ProviderName, opts.ProviderType)
	}
	if strings.TrimSpace(opts.APIKey) == "" {
		return fmt.Errorf("selected provider [%s] has no API key configured", opts.ProviderName)
	}

	modelsPath := GetPiModelsConfigPath()
	settingsPath := GetPiSettingsConfigPath()

	var rawModels []byte
	preTargetHash := ""
	if fileExists(modelsPath) {
		b, err := os.ReadFile(modelsPath)
		if err != nil {
			return err
		}
		rawModels = b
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
		b, err := os.ReadFile(settingsPath)
		if err != nil {
			return err
		}
		rawSettings = b
		preSettingsHash = sha256Hex(rawSettings)
		body, _ := splitUTF8BOM(rawSettings)
		if len(strings.TrimSpace(string(body))) > 0 {
			var check map[string]interface{}
			if err := unmarshalJSONC(rawSettings, &check); err != nil {
				return fmt.Errorf("failed to parse existing %s; aborted write to protect original file: %w", settingsPath, err)
			}
		}
	}

	if err := ensureSnapshot("pi", modelsPath, opts.GatewayURL, settingsPath); err != nil {
		return fmt.Errorf("failed to create Pi config backup: %w", err)
	}

	var apiType, effectiveBaseURL, defaultModel string
	switch {
	case isAnthropicType(opts.ProviderType):
		apiType = "anthropic-messages"
		effectiveBaseURL = normalizeAnthropicDirectBaseURL(opts.BaseURL)
		if effectiveBaseURL == "" {
			effectiveBaseURL = "https://api.anthropic.com"
		}
		defaultModel = "claude-sonnet-4-5"
	case isOpenAIResponsesType(opts.ProviderType):
		apiType = "openai-responses"
		effectiveBaseURL = normalizeOpenAIV1BaseURL(opts.BaseURL, "https://api.openai.com/v1")
		defaultModel = "gpt-5.1-codex"
	default:
		apiType = "openai-completions"
		effectiveBaseURL = normalizeOpenAIV1BaseURL(opts.BaseURL, "https://api.openai.com/v1")
		defaultModel = "gpt-4o"
	}

	cleanModel := normalizePiModelName(opts.Model)
	if cleanModel == "" && len(opts.Models) > 0 {
		cleanModel = normalizePiModelName(opts.Models[0])
	}
	if cleanModel == "" {
		cleanModel = defaultModel
	}

	seenModels := make(map[string]bool)
	var modelsArr []map[string]interface{}
	for _, m := range append([]string{cleanModel}, opts.Models...) {
		mName := normalizePiModelName(m)
		if mName == "" || seenModels[mName] {
			continue
		}
		seenModels[mName] = true
		modelsArr = append(modelsArr, buildPiModelEntry(mName))
	}

	patchedModels := rawModels
	if snap, ok := loadExistingSnapshotLocked("pi"); !ok || !snap.FieldStash["providers."+piProviderKey].Existed {
		patchedModels, _ = deleteJSONCPath(patchedModels, "providers", piProviderKey)
		patchedModels, _ = deleteJSONCPath(patchedModels, "providers", legacyPiProviderKey)
	}

	directProvObj := map[string]interface{}{
		"baseUrl": effectiveBaseURL,
		"apiKey":  strings.TrimSpace(opts.APIKey),
		"api":     apiType,
		"models":  modelsArr,
	}
	var err error
	patchedModels, err = setJSONCPath(patchedModels, directProvObj, "providers", piDirectProviderKey)
	if err != nil {
		return err
	}
	var verifyModels map[string]interface{}
	if err := unmarshalJSONC(patchedModels, &verifyModels); err != nil {
		return fmt.Errorf("generated Pi models.json failed JSON/JSONC validation: %w", err)
	}
	if err := writeFileAtomic(modelsPath, patchedModels, 0600); err != nil {
		return err
	}

	patchedSettings, err := setJSONCPath(rawSettings, piDirectProviderKey, "defaultProvider")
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
		"direct_provider":   opts.ProviderName,
		"base_url":          effectiveBaseURL,
		"custom_base_url":   boolFlagStr(opts.CustomBaseURL),
		"provider_base_url": strings.TrimRight(strings.TrimSpace(opts.ProviderBaseURL), "/"),
	}
	updateSnapshotAppliedState("pi", "-", appliedFields, nil, preTargetHash, patchedModels, preExtraHashes, extraHashes)
	return nil
}

func boolFlagStr(v bool) string {
	if v {
		return "1"
	}
	return ""
}

func isTruthyEnvFlag(envMap map[string]interface{}, key string) bool {
	if envMap == nil {
		return false
	}
	switch v := envMap[key].(type) {
	case bool:
		return v
	case string:
		s := strings.ToLower(strings.TrimSpace(v))
		return s == "1" || s == "true" || s == "yes"
	case float64:
		return v != 0
	}
	return false
}

func hasClaudeCloudOverride(envMap map[string]interface{}) bool {
	return isTruthyEnvFlag(envMap, "CLAUDE_CODE_USE_VERTEX") ||
		isTruthyEnvFlag(envMap, "CLAUDE_CODE_USE_BEDROCK") ||
		isTruthyEnvFlag(envMap, "CLAUDE_CODE_USE_FOUNDRY")
}

func sameDirectBaseURL(liveURL, expectedURL string) bool {
	a := strings.TrimRight(strings.TrimSpace(liveURL), "/")
	b := strings.TrimRight(strings.TrimSpace(expectedURL), "/")
	if a == b {
		return true
	}
	ua, err1 := url.Parse(a)
	ub, err2 := url.Parse(b)
	if err1 != nil || err2 != nil || ua.Host == "" || ub.Host == "" {
		return strings.EqualFold(a, b)
	}
	return strings.EqualFold(ua.Scheme, ub.Scheme) &&
		strings.EqualFold(ua.Host, ub.Host) &&
		strings.TrimRight(ua.Path, "/") == strings.TrimRight(ub.Path, "/") &&
		ua.RawQuery == ub.RawQuery
}

// ResolveSyncedDirectBaseURL returns the base URL to use when syncing a direct-mode agent.
// Preserves an agent-specific custom base URL unless the upstream provider's own base URL changed.
func ResolveSyncedDirectBaseURL(agentID, currentProviderBaseURL string) (effectiveBaseURL string, preserveCustom bool, providerBase string) {
	agentMu.Lock()
	defer agentMu.Unlock()

	curProv := strings.TrimRight(strings.TrimSpace(currentProviderBaseURL), "/")
	snap, ok := loadExistingSnapshotLocked(normalizeAgentID(agentID))
	if !ok || snap.LastAppliedFields == nil {
		return currentProviderBaseURL, false, curProv
	}
	if snap.LastAppliedFields["custom_base_url"] == "1" {
		savedProv := strings.TrimRight(strings.TrimSpace(snap.LastAppliedFields["provider_base_url"]), "/")
		if sameDirectBaseURL(curProv, savedProv) {
			return snap.LastAppliedFields["base_url"], true, savedProv
		}
	}
	return currentProviderBaseURL, false, curProv
}

func validateDirectAgentConfig(agentID, cliName, cfgPath string, cfgBytes []byte, directProv, gatewayURL string) (bool, string, error) {
	body, _ := splitUTF8BOM(cfgBytes)
	endpointDesc := "official default endpoint"
	modelName := ""

	switch agentID {
	case "codex":
		var parsed map[string]interface{}
		if err := toml.Unmarshal(body, &parsed); err != nil {
			return false, fmt.Sprintf("Codex config.toml syntax error: %v", err), nil
		}
		modelName, _ = parsed["model"].(string)
		mp, _ := parsed["model_provider"].(string)
		if mp != codexDirectProviderKey {
			return false, "Codex config does not point to the managed direct provider; re-apply direct configuration", nil
		}
		provs, _ := parsed["model_providers"].(map[string]interface{})
		pMap, _ := provs[codexDirectProviderKey].(map[string]interface{})
		if pMap == nil {
			return false, "Codex direct config is missing [model_providers] definition; re-save direct configuration", nil
		}
		wire, _ := pMap["wire_api"].(string)
		if wire != "responses" {
			return false, fmt.Sprintf("Codex does not support wire_api=%q (only responses is supported); re-apply direct configuration", wire), nil
		}
		bu, _ := pMap["base_url"].(string)
		if strings.TrimSpace(bu) == "" {
			return false, "Codex direct config is missing a valid base_url", nil
		}
		if sameURLHostPort(bu, gatewayURL) {
			return false, "direct base_url points to the local gateway; update it to an independent upstream endpoint", nil
		}
		tok, _ := pMap["experimental_bearer_token"].(string)
		if strings.TrimSpace(tok) == "" {
			return false, "Codex direct config is missing a valid API key", nil
		}
		endpointDesc = strings.TrimSpace(bu)

	case "claude":
		var m map[string]interface{}
		if err := unmarshalJSONC(body, &m); err != nil {
			return false, fmt.Sprintf("Claude settings.json syntax error: %v", err), nil
		}
		modelName = extractClaudeActiveModel(m)
		envMap, _ := m["env"].(map[string]interface{})
		if envMap == nil {
			return false, "Claude direct config is missing env auth fields; re-save direct configuration", nil
		}
		if hasClaudeCloudOverride(envMap) {
			return false, "Claude config uses Vertex/Bedrock/Foundry cloud mode instead of direct Anthropic; re-apply configuration", nil
		}
		apiKey, _ := envMap["ANTHROPIC_API_KEY"].(string)
		authTok, _ := envMap["ANTHROPIC_AUTH_TOKEN"].(string)
		if strings.TrimSpace(apiKey) == "" && strings.TrimSpace(authTok) == "" {
			return false, "Claude direct config is missing ANTHROPIC_API_KEY or ANTHROPIC_AUTH_TOKEN", nil
		}
		if bu, _ := envMap["ANTHROPIC_BASE_URL"].(string); strings.TrimSpace(bu) != "" {
			if sameURLHostPort(bu, gatewayURL) {
				return false, "direct ANTHROPIC_BASE_URL points to the local gateway; update it to an independent upstream endpoint", nil
			}
			endpointDesc = strings.TrimSpace(bu)
		} else {
			endpointDesc = "https://api.anthropic.com (official default)"
		}

	case "opencode":
		var m map[string]interface{}
		if strings.HasSuffix(strings.ToLower(cfgPath), ".json") {
			if err := json.Unmarshal(body, &m); err != nil {
				return false, fmt.Sprintf("OpenCode opencode.json syntax error: %v", err), nil
			}
		} else {
			if err := unmarshalJSONC(body, &m); err != nil {
				return false, fmt.Sprintf("OpenCode config syntax error: %v", err), nil
			}
		}
		rawMod, _ := m["model"].(string)
		if !strings.HasPrefix(strings.TrimSpace(rawMod), opencodeDirectProviderKey+"/") {
			return false, "OpenCode model does not point to the managed direct provider; re-save direct configuration", nil
		}
		modelName = normalizeOpenCodeModelName(rawMod)
		provMap, _ := m["provider"].(map[string]interface{})
		dpMap, _ := provMap[opencodeDirectProviderKey].(map[string]interface{})
		if dpMap == nil {
			return false, "OpenCode direct config is missing provider.direct_provider; re-save direct configuration", nil
		}
		opts, _ := dpMap["options"].(map[string]interface{})
		apiKey, _ := opts["apiKey"].(string)
		bu, _ := opts["baseURL"].(string)
		if strings.TrimSpace(apiKey) == "" {
			return false, "OpenCode direct config is missing a valid apiKey", nil
		}
		if strings.TrimSpace(bu) == "" {
			return false, "OpenCode direct config is missing a valid baseURL", nil
		}
		if sameURLHostPort(bu, gatewayURL) {
			return false, "direct baseURL points to the local gateway; update it to an independent upstream endpoint", nil
		}
		endpointDesc = strings.TrimSpace(bu)

	case "openclaw":
		var m map[string]interface{}
		if err := unmarshalJSONC(body, &m); err != nil {
			return false, fmt.Sprintf("OpenClaw openclaw.json syntax error: %v", err), nil
		}
		primary := extractOpenClawPrimaryModel(m)
		if !strings.HasPrefix(primary, openclawDirectProviderKey+"/") {
			return false, "OpenClaw model does not point to the managed direct provider; re-save direct configuration", nil
		}
		modelName = normalizeOpenClawModelName(primary)
		dpMap := extractOpenClawProviderMap(m, openclawDirectProviderKey)
		if dpMap == nil {
			return false, "OpenClaw direct config is missing models.providers.direct_provider; re-save direct configuration", nil
		}
		apiKey, _ := dpMap["apiKey"].(string)
		bu, _ := dpMap["baseUrl"].(string)
		if strings.TrimSpace(apiKey) == "" {
			return false, "OpenClaw direct config is missing a valid apiKey", nil
		}
		if strings.TrimSpace(bu) == "" {
			return false, "OpenClaw direct config is missing a valid baseUrl", nil
		}
		if sameURLHostPort(bu, gatewayURL) {
			return false, "direct baseUrl points to the local gateway; update it to an independent upstream endpoint", nil
		}
		endpointDesc = strings.TrimSpace(bu)

	case "hermes":
		parsed, err := parseHermesModelYAML(body)
		if err != nil {
			return false, fmt.Sprintf("Hermes config.yaml syntax error: %v", err), nil
		}
		if parsed.Provider != "custom" {
			return false, "Hermes model.provider is not set to custom; re-save direct configuration", nil
		}
		modelName = parsed.Default
		if strings.TrimSpace(parsed.BaseURL) == "" {
			return false, "Hermes direct config is missing a valid model.base_url", nil
		}
		if sameURLHostPort(parsed.BaseURL, gatewayURL) {
			return false, "direct model.base_url points to the local gateway; update it to an independent upstream endpoint", nil
		}
		envKey := "OPENAI_API_KEY"
		if parsed.APIMode == "anthropic_messages" {
			envKey = "ANTHROPIC_API_KEY"
		}
		rawEnv, envErr := os.ReadFile(GetHermesEnvPath())
		if envErr != nil || strings.TrimSpace(parseDotEnvMap(rawEnv)[envKey]) == "" {
			return false, fmt.Sprintf("Hermes .env is missing a valid %s credential", envKey), nil
		}
		endpointDesc = strings.TrimSpace(parsed.BaseURL)

	case "pi":
		var m map[string]interface{}
		if err := unmarshalJSONC(body, &m); err != nil {
			return false, fmt.Sprintf("Pi models.json syntax error: %v", err), nil
		}
		dp, dm := readPiSettingsProviderAndModel(GetPiSettingsConfigPath())
		if dp != piDirectProviderKey {
			return false, "Pi settings.json defaultProvider does not point to the managed direct provider; re-save direct configuration", nil
		}
		modelName = normalizePiModelName(dm)
		dpMap := extractPiProviderMap(m, piDirectProviderKey)
		if dpMap == nil {
			return false, "Pi direct config is missing providers.direct_provider; re-save direct configuration", nil
		}
		apiKey, _ := dpMap["apiKey"].(string)
		bu, _ := dpMap["baseUrl"].(string)
		if strings.TrimSpace(apiKey) == "" {
			return false, "Pi direct config is missing a valid apiKey", nil
		}
		if strings.TrimSpace(bu) == "" {
			return false, "Pi direct config is missing a valid baseUrl", nil
		}
		if sameURLHostPort(bu, gatewayURL) {
			return false, "direct baseUrl points to the local gateway; update it to an independent upstream endpoint", nil
		}
		endpointDesc = strings.TrimSpace(bu)
	}

	cliPath, cliFound := FindCLI(cliName)
	cliMsg := fmt.Sprintf("%s command not found in PATH", cliName)
	if cliFound {
		cliMsg = fmt.Sprintf("CLI ready (%s)", cliPath)
	}
	if modelName == "" {
		modelName = "default"
	}
	return true, fmt.Sprintf("Direct config valid (bypasses local gateway) · Provider: %s · Model: %s · Endpoint: %s · %s", directProv, modelName, endpointDesc, cliMsg), nil
}

// isAgyPointedAtDirectProviderLocked verifies that the on-disk agy settings still match the last applied direct provider.
func isAgyPointedAtDirectProviderLocked(agyInspect ConfigOnlyInspect, gatewayURL string) bool {
	snap, ok := loadExistingSnapshotLocked("agy")
	if !ok || snap.LastAppliedFields == nil || strings.TrimSpace(snap.LastAppliedFields["direct_provider"]) == "" {
		return false
	}
	if !fileExists(agyInspect.ConfigPath) {
		return false
	}
	expectedAuth := strings.TrimSpace(snap.LastAppliedFields["auth_mode"])
	if expectedAuth != "gemini-api-key" && expectedAuth != "vertex-ai" {
		return false
	}
	if strings.TrimSpace(agyInspect.AuthMode) != expectedAuth {
		return false
	}
	rawCfg, err := os.ReadFile(agyInspect.ConfigPath)
	if err != nil {
		return false
	}
	if isAgentPointedAtGateway("agy", rawCfg, gatewayURL) {
		return false
	}
	var m map[string]interface{}
	if unmarshalJSONC(rawCfg, &m) != nil || m == nil {
		return false
	}
	mp, _ := m["modelProvider"].(string)
	if !strings.EqualFold(strings.TrimSpace(mp), "gemini") {
		return false
	}
	envMap, _ := m["env"].(map[string]interface{})
	expectedBase := strings.TrimSpace(snap.LastAppliedFields["base_url"])
	liveBase := jsonEnvString(envMap, "GOOGLE_GEMINI_BASE_URL")
	if expectedBase != "" {
		if !sameDirectBaseURL(liveBase, expectedBase) {
			return false
		}
	} else if liveBase != "" && isLoopbackBaseURL(liveBase) {
		return false
	}
	switch expectedAuth {
	case "gemini-api-key":
		return jsonEnvString(envMap, "GEMINI_API_KEY") != ""
	case "vertex-ai":
		if !isTruthyEnvFlag(envMap, "GOOGLE_GENAI_USE_VERTEXAI") {
			return false
		}
		if jsonEnvString(envMap, "GOOGLE_API_KEY") != "" {
			return true
		}
		credsPath := jsonEnvString(envMap, "GOOGLE_APPLICATION_CREDENTIALS")
		return credsPath != "" &&
			filepath.Clean(credsPath) == filepath.Clean(activeGCPCredsFilePath("agy")) &&
			fileExists(credsPath)
	default:
		return false
	}
}

// isAgentPointedAtDirectProvider checks on-disk config to verify the agent still uses direct mode.
func isAgentPointedAtDirectProvider(agentID string, data []byte, gatewayURL string, expectedBaseURL string) bool {
	if len(bytes.TrimSpace(data)) == 0 {
		return false
	}
	if isAgentPointedAtGateway(agentID, data, gatewayURL) {
		return false
	}
	body, _ := splitUTF8BOM(data)
	expBase := strings.TrimRight(strings.TrimSpace(expectedBaseURL), "/")
	switch normalizeAgentID(agentID) {
	case "codex":
		var parsed map[string]interface{}
		if toml.Unmarshal(body, &parsed) != nil || parsed == nil {
			return false
		}
		mp, _ := parsed["model_provider"].(string)
		if mp != codexDirectProviderKey {
			return false
		}
		provs, _ := parsed["model_providers"].(map[string]interface{})
		pMap, _ := provs[codexDirectProviderKey].(map[string]interface{})
		if pMap == nil {
			return false
		}
		if wire, _ := pMap["wire_api"].(string); wire != "responses" {
			return false
		}
		tok, _ := pMap["experimental_bearer_token"].(string)
		if strings.TrimSpace(tok) == "" {
			return false
		}
		bu, _ := pMap["base_url"].(string)
		bu = strings.TrimRight(strings.TrimSpace(bu), "/")
		if bu == "" || sameURLHostPort(bu, gatewayURL) {
			return false
		}
		if expBase != "" && !sameDirectBaseURL(bu, expBase) {
			return false
		}
		return true
	case "claude":
		var m map[string]interface{}
		if unmarshalJSONC(body, &m) != nil || m == nil {
			return false
		}
		envMap, _ := m["env"].(map[string]interface{})
		if envMap == nil {
			return false
		}
		if hasClaudeCloudOverride(envMap) {
			return false
		}
		apiKey, _ := envMap["ANTHROPIC_API_KEY"].(string)
		authTok, _ := envMap["ANTHROPIC_AUTH_TOKEN"].(string)
		if strings.TrimSpace(apiKey) == "" && strings.TrimSpace(authTok) == "" {
			return false
		}
		liveBase, _ := envMap["ANTHROPIC_BASE_URL"].(string)
		liveBase = strings.TrimRight(strings.TrimSpace(liveBase), "/")
		if sameURLHostPort(liveBase, gatewayURL) {
			return false
		}
		if expBase != "" {
			if !sameDirectBaseURL(liveBase, expBase) {
				return false
			}
		} else {
			if liveBase != "" && !sameDirectBaseURL(liveBase, "https://api.anthropic.com") {
				return false
			}
			// Official api.anthropic.com direct mode writes ANTHROPIC_API_KEY; token-only means external drift.
			if strings.TrimSpace(apiKey) == "" {
				return false
			}
		}
		return true
	case "opencode":
		var m map[string]interface{}
		if unmarshalJSONC(body, &m) != nil || m == nil {
			return false
		}
		provMap, _ := m["provider"].(map[string]interface{})
		dpMap, _ := provMap[opencodeDirectProviderKey].(map[string]interface{})
		if dpMap == nil {
			return false
		}
		opts, _ := dpMap["options"].(map[string]interface{})
		apiKey, _ := opts["apiKey"].(string)
		if strings.TrimSpace(apiKey) == "" {
			return false
		}
		bu, _ := opts["baseURL"].(string)
		bu = strings.TrimRight(strings.TrimSpace(bu), "/")
		if bu == "" || sameURLHostPort(bu, gatewayURL) {
			return false
		}
		if expBase != "" && !sameDirectBaseURL(bu, expBase) {
			return false
		}
		mod, _ := m["model"].(string)
		if !strings.HasPrefix(strings.TrimSpace(mod), opencodeDirectProviderKey+"/") {
			return false
		}
		return true
	case "openclaw":
		var m map[string]interface{}
		if unmarshalJSONC(body, &m) != nil || m == nil {
			return false
		}
		primary := extractOpenClawPrimaryModel(m)
		if !strings.HasPrefix(primary, openclawDirectProviderKey+"/") {
			return false
		}
		dpMap := extractOpenClawProviderMap(m, openclawDirectProviderKey)
		if dpMap == nil {
			return false
		}
		apiKey, _ := dpMap["apiKey"].(string)
		if strings.TrimSpace(apiKey) == "" {
			return false
		}
		bu, _ := dpMap["baseUrl"].(string)
		bu = strings.TrimRight(strings.TrimSpace(bu), "/")
		if bu == "" || sameURLHostPort(bu, gatewayURL) {
			return false
		}
		if expBase != "" && !sameDirectBaseURL(bu, expBase) {
			return false
		}
		return true
	case "hermes":
		parsed, err := parseHermesModelYAML(body)
		if err != nil || parsed.Provider != "custom" {
			return false
		}
		if parsed.APIMode != "chat_completions" && parsed.APIMode != "anthropic_messages" {
			return false
		}
		bu := strings.TrimRight(strings.TrimSpace(parsed.BaseURL), "/")
		if bu == "" || sameURLHostPort(bu, gatewayURL) {
			return false
		}
		if expBase != "" && !sameDirectBaseURL(bu, expBase) {
			return false
		}
		envKey := "OPENAI_API_KEY"
		if parsed.APIMode == "anthropic_messages" {
			envKey = "ANTHROPIC_API_KEY"
		}
		rawEnv, envErr := os.ReadFile(GetHermesEnvPath())
		if envErr != nil || strings.TrimSpace(parseDotEnvMap(rawEnv)[envKey]) == "" {
			return false
		}
		return true
	case "pi":
		var m map[string]interface{}
		if unmarshalJSONC(body, &m) != nil || m == nil {
			return false
		}
		dp, _ := readPiSettingsProviderAndModel(GetPiSettingsConfigPath())
		if dp != piDirectProviderKey {
			return false
		}
		dpMap := extractPiProviderMap(m, piDirectProviderKey)
		if dpMap == nil {
			return false
		}
		apiKey, _ := dpMap["apiKey"].(string)
		if strings.TrimSpace(apiKey) == "" {
			return false
		}
		bu, _ := dpMap["baseUrl"].(string)
		bu = strings.TrimRight(strings.TrimSpace(bu), "/")
		if bu == "" || sameURLHostPort(bu, gatewayURL) {
			return false
		}
		if expBase != "" && !sameDirectBaseURL(bu, expBase) {
			return false
		}
		return true
	}
	return false
}
