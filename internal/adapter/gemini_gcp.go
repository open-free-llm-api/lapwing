package adapter

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/model"
)

type GCPVertexAIAdapter struct{}

var (
	gcpOAuthTokenEndpoint = "https://oauth2.googleapis.com/token"
	gcpNow                = time.Now

	gcpLocationRegex  = regexp.MustCompile(`^[a-z]+(-[a-z0-9]+)*$`)
	gcpProjectIDRegex = regexp.MustCompile(`^[a-z0-9][a-z0-9.:-]*[a-z0-9]$`)
)

type gcpCredentials struct {
	Type           string `json:"type"`
	ProjectID      string `json:"project_id"`
	QuotaProjectID string `json:"quota_project_id"`
	ClientEmail    string `json:"client_email"`
	PrivateKey     string `json:"private_key"`
	ClientID       string `json:"client_id"`
	ClientSecret   string `json:"client_secret"`
	RefreshToken   string `json:"refresh_token"`
	UniverseDomain string `json:"universe_domain"`
}

type gcpTokenEntry struct {
	lock               chan struct{}
	dataMu             sync.RWMutex
	accessToken        string
	expiresAtUnixMilli int64
	refreshAtUnixMilli int64
	attemptSeq         atomic.Int64
	lastErrSeq         int64
	lastErr            error
}

func (e *gcpTokenEntry) isValidAt(nowMs int64) bool {
	e.dataMu.RLock()
	defer e.dataMu.RUnlock()
	return e.accessToken != "" && nowMs < e.refreshAtUnixMilli
}

type gcpTokenCache struct {
	mu      sync.Mutex
	entries map[string]*gcpTokenEntry
}

var globalGCPTokenCache = &gcpTokenCache{
	entries: make(map[string]*gcpTokenEntry),
}

func (c *gcpTokenCache) getOrCreate(key string) *gcpTokenEntry {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[string]*gcpTokenEntry)
	}
	entry, ok := c.entries[key]
	if !ok {
		entry = &gcpTokenEntry{
			lock: make(chan struct{}, 1),
		}
		c.entries[key] = entry
	}
	return entry
}

func (c *gcpTokenCache) reset() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries = make(map[string]*gcpTokenEntry)
}

func (c *gcpTokenCache) getToken(ctx context.Context, client *http.Client, rawCredsJSON string, creds gcpCredentials) (string, error) {
	sum := sha256.Sum256([]byte(strings.TrimSpace(rawCredsJSON)))
	cacheKey := hex.EncodeToString(sum[:])
	entry := c.getOrCreate(cacheKey)

	if entry.isValidAt(gcpNow().UnixMilli()) {
		entry.dataMu.RLock()
		tok := entry.accessToken
		entry.dataMu.RUnlock()
		return tok, nil
	}

	seenSeq := entry.attemptSeq.Load()
	select {
	case entry.lock <- struct{}{}:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	defer func() { <-entry.lock }()

	if entry.isValidAt(gcpNow().UnixMilli()) {
		entry.dataMu.RLock()
		tok := entry.accessToken
		entry.dataMu.RUnlock()
		return tok, nil
	}

	curSeq := entry.attemptSeq.Load()
	entry.dataMu.RLock()
	lastErr := entry.lastErr
	lastErrSeq := entry.lastErrSeq
	entry.dataMu.RUnlock()
	if curSeq > seenSeq && lastErr != nil && lastErrSeq == curSeq {
		return "", lastErr
	}

	token, expiresIn, err := exchangeGCPOAuthToken(ctx, client, creds)
	if err != nil {
		if ctx.Err() == nil {
			newSeq := entry.attemptSeq.Add(1)
			entry.dataMu.Lock()
			entry.lastErr = err
			entry.lastErrSeq = newSeq
			entry.dataMu.Unlock()
		}
		return "", err
	}

	nowMs := gcpNow().UnixMilli()
	expiresAtMs := nowMs + expiresIn*1000
	leadMs := int64(5 * 60 * 1000)
	if expiresIn <= 300 {
		leadMs = (expiresIn * 1000) / 2
	}

	_ = entry.attemptSeq.Add(1)
	entry.dataMu.Lock()
	entry.accessToken = token
	entry.expiresAtUnixMilli = expiresAtMs
	entry.refreshAtUnixMilli = expiresAtMs - leadMs
	entry.lastErr = nil
	entry.lastErrSeq = 0
	entry.dataMu.Unlock()

	return token, nil
}

func validateGCPCredentials(prov config.ProviderConfig) error {
	if strings.TrimSpace(prov.APIKey) == "" {
		return fmt.Errorf("GCP Vertex AI HTTP 401: provider %q has no API key configured; set valid Vertex AI credentials in provider settings and retry (this adapter does not auto-read gcloud/ADC credentials)", prov.Name)
	}
	return nil
}

func parseAndValidateGCPCredentials(provName, rawJSON string) (gcpCredentials, error) {
	trimmed := strings.TrimSpace(rawJSON)
	if trimmed == "" {
		return gcpCredentials{}, fmt.Errorf("GCP Vertex AI HTTP 401: provider %q has no Credentials JSON configured; set valid GCP service account or ADC credentials in provider settings and retry", provName)
	}
	var creds gcpCredentials
	if err := json.Unmarshal([]byte(trimmed), &creds); err != nil {
		return gcpCredentials{}, fmt.Errorf("GCP Vertex AI HTTP 400: failed to parse Credentials JSON for provider %q: %w", provName, err)
	}
	if ud := strings.TrimSpace(creds.UniverseDomain); ud != "" && ud != "googleapis.com" {
		return gcpCredentials{}, fmt.Errorf("GCP Vertex AI HTTP 400: provider %q has unsupported universe_domain %q (only googleapis.com is supported)", provName, ud)
	}

	credType := strings.TrimSpace(creds.Type)
	switch credType {
	case "service_account":
		if strings.TrimSpace(creds.ClientEmail) == "" {
			return gcpCredentials{}, fmt.Errorf("GCP Vertex AI HTTP 400: provider %q service_account credentials missing client_email", provName)
		}
		if strings.TrimSpace(creds.PrivateKey) == "" {
			return gcpCredentials{}, fmt.Errorf("GCP Vertex AI HTTP 400: provider %q service_account credentials missing private_key", provName)
		}
		if _, err := parseRSAPrivateKeyPEM(creds.PrivateKey); err != nil {
			return gcpCredentials{}, fmt.Errorf("GCP Vertex AI HTTP 400: provider %q has invalid private_key: %w", provName, err)
		}
	case "authorized_user":
		if strings.TrimSpace(creds.ClientID) == "" || strings.TrimSpace(creds.ClientSecret) == "" || strings.TrimSpace(creds.RefreshToken) == "" {
			return gcpCredentials{}, fmt.Errorf("GCP Vertex AI HTTP 400: provider %q authorized_user credentials missing client_id, client_secret, or refresh_token", provName)
		}
	default:
		return gcpCredentials{}, fmt.Errorf("GCP Vertex AI HTTP 400: provider %q has unsupported credential type %q (only service_account or authorized_user is supported)", provName, credType)
	}
	creds.Type = credType
	return creds, nil
}

type LocalGCPCredentialsInfo struct {
	Found           bool   `json:"found"`
	Type            string `json:"type,omitempty"`
	ProjectID       string `json:"project_id,omitempty"`
	ClientEmail     string `json:"client_email,omitempty"`
	DisplayPath     string `json:"display_path,omitempty"`
	CredentialsJSON string `json:"-"`
}

func DiscoverLocalGCPCredentials() LocalGCPCredentialsInfo {
	homeDir, _ := os.UserHomeDir()
	var candidates []struct {
		filePath  string
		gcloudDir string
	}
	if envPath := strings.TrimSpace(os.Getenv("GOOGLE_APPLICATION_CREDENTIALS")); envPath != "" {
		candidates = append(candidates, struct {
			filePath  string
			gcloudDir string
		}{filePath: envPath})
	}
	if cfgDir := strings.TrimSpace(os.Getenv("CLOUDSDK_CONFIG")); cfgDir != "" {
		candidates = append(candidates, struct {
			filePath  string
			gcloudDir string
		}{
			filePath:  filepath.Join(cfgDir, "application_default_credentials.json"),
			gcloudDir: cfgDir,
		})
	} else if runtime.GOOS == "windows" {
		if appData := strings.TrimSpace(os.Getenv("APPDATA")); appData != "" {
			dir := filepath.Join(appData, "gcloud")
			candidates = append(candidates, struct {
				filePath  string
				gcloudDir string
			}{
				filePath:  filepath.Join(dir, "application_default_credentials.json"),
				gcloudDir: dir,
			})
		}
	} else if homeDir != "" {
		dir := filepath.Join(homeDir, ".config", "gcloud")
		candidates = append(candidates, struct {
			filePath  string
			gcloudDir string
		}{
			filePath:  filepath.Join(dir, "application_default_credentials.json"),
			gcloudDir: dir,
		})
	}

	for _, cand := range candidates {
		info, err := os.Stat(cand.filePath)
		if err != nil || info.IsDir() || info.Size() <= 0 || info.Size() > 64*1024 {
			continue
		}
		raw, err := os.ReadFile(cand.filePath)
		if err != nil {
			continue
		}
		creds, err := parseAndValidateGCPCredentials("local_adc", string(raw))
		if err != nil {
			continue
		}
		projectID := strings.TrimSpace(creds.ProjectID)
		if projectID == "" {
			projectID = strings.TrimSpace(creds.QuotaProjectID)
		}
		if projectID == "" && cand.gcloudDir != "" {
			projectID = readGcloudDefaultProject(cand.gcloudDir)
		}
		display := cand.filePath
		if homeDir != "" && strings.HasPrefix(display, homeDir+string(filepath.Separator)) {
			display = "~" + strings.TrimPrefix(display, homeDir)
		}
		return LocalGCPCredentialsInfo{
			Found:           true,
			Type:            creds.Type,
			ProjectID:       projectID,
			ClientEmail:     strings.TrimSpace(creds.ClientEmail),
			DisplayPath:     display,
			CredentialsJSON: strings.TrimSpace(string(raw)),
		}
	}
	return LocalGCPCredentialsInfo{Found: false}
}

func readGcloudDefaultProject(gcloudDir string) string {
	configName := "default"
	if envCfg := strings.TrimSpace(os.Getenv("CLOUDSDK_ACTIVE_CONFIG_NAME")); envCfg != "" && !strings.ContainsAny(envCfg, "/\\") && envCfg != "." && envCfg != ".." {
		configName = envCfg
	} else if activeBytes, err := os.ReadFile(filepath.Join(gcloudDir, "active_config")); err == nil {
		if active := strings.TrimSpace(string(activeBytes)); active != "" && !strings.ContainsAny(active, "/\\") && active != "." && active != ".." {
			configName = active
		}
	}

	candidates := []string{filepath.Join(gcloudDir, "configurations", "config_"+configName)}
	if configName != "default" {
		candidates = append(candidates, filepath.Join(gcloudDir, "configurations", "config_default"))
	}

	for _, cfgPath := range candidates {
		info, err := os.Stat(cfgPath)
		if err != nil || info.IsDir() || info.Size() <= 0 || info.Size() > 16*1024 {
			continue
		}
		data, err := os.ReadFile(cfgPath)
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(data), "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, ";") {
				continue
			}
			key, val, ok := strings.Cut(trimmed, "=")
			if !ok || strings.TrimSpace(key) != "project" {
				continue
			}
			proj := strings.ToLower(strings.TrimSpace(val))
			if gcpProjectIDRegex.MatchString(proj) {
				return proj
			}
		}
	}
	return ""
}

func parseRSAPrivateKeyPEM(pemStr string) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(pemStr))
	if block == nil {
		return nil, fmt.Errorf("invalid PEM block")
	}
	if parsed, err8 := x509.ParsePKCS8PrivateKey(block.Bytes); err8 == nil {
		rsaKey, ok := parsed.(*rsa.PrivateKey)
		if !ok {
			return nil, fmt.Errorf("PKCS#8 private key is not RSA")
		}
		return rsaKey, nil
	} else if rsaKey, err1 := x509.ParsePKCS1PrivateKey(block.Bytes); err1 == nil {
		return rsaKey, nil
	} else {
		return nil, fmt.Errorf("parse RSA private key failed (PKCS#8: %v; PKCS#1: %v)", err8, err1)
	}
}

func buildServiceAccountJWT(creds gcpCredentials, now time.Time) (string, error) {
	rsaKey, err := parseRSAPrivateKeyPEM(creds.PrivateKey)
	if err != nil {
		return "", err
	}
	headerBytes, err := json.Marshal(map[string]string{
		"alg": "RS256",
		"typ": "JWT",
	})
	if err != nil {
		return "", err
	}
	iat := now.Add(-10 * time.Second).Unix()
	exp := iat + 3600
	claimsBytes, err := json.Marshal(map[string]interface{}{
		"iss":   strings.TrimSpace(creds.ClientEmail),
		"scope": "https://www.googleapis.com/auth/cloud-platform",
		"aud":   "https://oauth2.googleapis.com/token",
		"iat":   iat,
		"exp":   exp,
	})
	if err != nil {
		return "", err
	}

	signingInput := base64.RawURLEncoding.EncodeToString(headerBytes) + "." + base64.RawURLEncoding.EncodeToString(claimsBytes)
	sum := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, rsaKey, crypto.SHA256, sum[:])
	if err != nil {
		return "", err
	}
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

func exchangeGCPOAuthToken(ctx context.Context, client *http.Client, creds gcpCredentials) (string, int64, error) {
	mintCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	form := url.Values{}
	switch creds.Type {
	case "service_account":
		assertion, err := buildServiceAccountJWT(creds, gcpNow())
		if err != nil {
			return "", 0, fmt.Errorf("GCP Vertex AI HTTP 400: failed to build service account JWT: %w", err)
		}
		form.Set("grant_type", "urn:ietf:params:oauth:grant-type:jwt-bearer")
		form.Set("assertion", assertion)
	case "authorized_user":
		form.Set("grant_type", "refresh_token")
		form.Set("client_id", strings.TrimSpace(creds.ClientID))
		form.Set("client_secret", strings.TrimSpace(creds.ClientSecret))
		form.Set("refresh_token", strings.TrimSpace(creds.RefreshToken))
	default:
		return "", 0, fmt.Errorf("GCP Vertex AI HTTP 400: unsupported credential type %q", creds.Type)
	}

	httpReq, err := http.NewRequestWithContext(mintCtx, http.MethodPost, gcpOAuthTokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return "", 0, err
	}
	httpReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	httpClient := client
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	resp, err := httpClient.Do(httpReq)
	if err != nil {
		return "", 0, fmt.Errorf("GCP OAuth2 token exchange failed: %w", err)
	}
	defer resp.Body.Close()

	respBytes, err := readUpstreamBody(resp.Body, maxUpstreamErrorBytes)
	if err != nil {
		return "", 0, fmt.Errorf("GCP OAuth2 token response read failed: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return "", 0, fmt.Errorf("GCP Vertex AI HTTP %d: OAuth2 token exchange failed: %s", resp.StatusCode, string(respBytes))
	}

	var tokenResp struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int64  `json:"expires_in"`
	}
	if err := json.Unmarshal(respBytes, &tokenResp); err != nil {
		return "", 0, fmt.Errorf("GCP OAuth2 token response parse failed: %w", err)
	}
	if strings.TrimSpace(tokenResp.AccessToken) == "" {
		return "", 0, fmt.Errorf("GCP Vertex AI HTTP 401: OAuth2 token response missing access_token")
	}
	expiresIn := tokenResp.ExpiresIn
	if expiresIn <= 0 {
		expiresIn = 3600
	}
	return tokenResp.AccessToken, expiresIn, nil
}

func resolveGCPLocation(prov config.ProviderConfig) (string, error) {
	loc := strings.TrimSpace(prov.Location)
	if loc == "" {
		loc = "global"
	}
	if !gcpLocationRegex.MatchString(loc) {
		return "", fmt.Errorf("GCP Vertex AI HTTP 400: invalid location %q", loc)
	}
	return loc, nil
}

func vertexAIHostForLocation(location string) string {
	switch location {
	case "global":
		return "https://aiplatform.googleapis.com"
	case "us", "eu":
		return "https://aiplatform." + location + ".rep.googleapis.com"
	default:
		return "https://" + location + "-aiplatform.googleapis.com"
	}
}

func isOfficialVertexHost(host string) bool {
	if host == "aiplatform.googleapis.com" {
		return true
	}
	if strings.HasSuffix(host, "-aiplatform.googleapis.com") {
		prefix := strings.TrimSuffix(host, "-aiplatform.googleapis.com")
		return prefix != "" && gcpLocationRegex.MatchString(prefix)
	}
	if strings.HasPrefix(host, "aiplatform.") && strings.HasSuffix(host, ".rep.googleapis.com") {
		region := strings.TrimSuffix(strings.TrimPrefix(host, "aiplatform."), ".rep.googleapis.com")
		return region == "us" || region == "eu"
	}
	return false
}

func validateOfficialVertexBaseURL(rawBaseURL string) (string, error) {
	trimmed := strings.TrimSpace(rawBaseURL)
	u, err := url.Parse(trimmed)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.User != nil {
		return "", fmt.Errorf("GCP Vertex AI HTTP 400: refusing to send Google OAuth Bearer token to non-official BaseURL %q", rawBaseURL)
	}
	if port := u.Port(); port != "" && port != "443" {
		return "", fmt.Errorf("GCP Vertex AI HTTP 400: refusing to send Google OAuth Bearer token to non-official BaseURL %q", rawBaseURL)
	}
	host := strings.ToLower(u.Hostname())
	if !isOfficialVertexHost(host) {
		return "", fmt.Errorf("GCP Vertex AI HTTP 400: refusing to send Google OAuth Bearer token to non-official BaseURL %q", rawBaseURL)
	}
	return "https://" + strings.ToLower(u.Host), nil
}

func buildGCPAPIKeyTargetURL(prov config.ProviderConfig, cleanModel string, stream bool) (string, error) {
	location, err := resolveGCPLocation(prov)
	if err != nil {
		return "", err
	}
	action := "generateContent"
	escapedKey := url.QueryEscape(prov.APIKey)
	query := "key=" + escapedKey
	if stream {
		action = "streamGenerateContent"
		query = "alt=sse&key=" + escapedKey
	}
	projectID := strings.TrimSpace(prov.ProjectID)
	if projectID != "" && !gcpProjectIDRegex.MatchString(strings.ToLower(projectID)) {
		return "", fmt.Errorf("GCP Vertex AI HTTP 400: invalid project_id %q", projectID)
	}
	if base := strings.TrimRight(strings.TrimSpace(prov.BaseURL), "/"); base != "" {
		if strings.Contains(base, "/models") {
			return fmt.Sprintf("%s/%s:%s?%s", base, cleanModel, action, query), nil
		}
		if projectID == "" {
			return fmt.Sprintf("%s/v1/publishers/google/models/%s:%s?%s", base, cleanModel, action, query), nil
		}
		return fmt.Sprintf("%s/v1/projects/%s/locations/%s/publishers/google/models/%s:%s?%s",
			base, projectID, location, cleanModel, action, query), nil
	}
	host := vertexAIHostForLocation(location)
	if projectID == "" {
		return fmt.Sprintf(
			"%s/v1/publishers/google/models/%s:%s?%s",
			host, cleanModel, action, query,
		), nil
	}
	return fmt.Sprintf(
		"%s/v1/projects/%s/locations/%s/publishers/google/models/%s:%s?%s",
		host, projectID, location, cleanModel, action, query,
	), nil
}

func prepareGCPRequest(ctx context.Context, client *http.Client, prov config.ProviderConfig, cleanModel string, stream bool) (targetURL, bearerToken, userProject string, err error) {
	if prov.EffectiveAuthType() == "credentials_json" {
		location, locErr := resolveGCPLocation(prov)
		if locErr != nil {
			return "", "", "", locErr
		}
		creds, credErr := parseAndValidateGCPCredentials(prov.Name, prov.CredentialsJSON)
		if credErr != nil {
			return "", "", "", credErr
		}

		host := vertexAIHostForLocation(location)
		if strings.TrimSpace(prov.BaseURL) != "" {
			validatedHost, urlErr := validateOfficialVertexBaseURL(prov.BaseURL)
			if urlErr != nil {
				return "", "", "", urlErr
			}
			if validatedHost != "https://aiplatform.googleapis.com" {
				host = validatedHost
			}
		}

		projectID := strings.TrimSpace(prov.ProjectID)
		if projectID == "" {
			projectID = strings.TrimSpace(creds.ProjectID)
		}
		if projectID == "" {
			projectID = strings.TrimSpace(creds.QuotaProjectID)
		}
		if projectID == "" {
			return "", "", "", fmt.Errorf("GCP Vertex AI HTTP 400: provider %q is missing project_id (set it in provider settings or Credentials JSON)", prov.Name)
		}
		projectID = strings.ToLower(projectID)
		if !gcpProjectIDRegex.MatchString(projectID) {
			return "", "", "", fmt.Errorf("GCP Vertex AI HTTP 400: invalid project_id %q", projectID)
		}

		token, tokErr := globalGCPTokenCache.getToken(ctx, client, prov.CredentialsJSON, creds)
		if tokErr != nil {
			return "", "", "", tokErr
		}

		action := "generateContent"
		suffix := ""
		if stream {
			action = "streamGenerateContent"
			suffix = "?alt=sse"
		}
		targetURL = fmt.Sprintf("%s/v1/projects/%s/locations/%s/publishers/google/models/%s:%s%s",
			host, projectID, location, cleanModel, action, suffix)

		if creds.Type == "authorized_user" {
			up := strings.TrimSpace(prov.ProjectID)
			if up == "" {
				up = strings.TrimSpace(creds.QuotaProjectID)
			}
			userProject = up
		}
		return targetURL, token, userProject, nil
	}

	if err := validateGCPCredentials(prov); err != nil {
		return "", "", "", err
	}
	targetURL, err = buildGCPAPIKeyTargetURL(prov, cleanModel, stream)
	if err != nil {
		return "", "", "", err
	}
	return targetURL, "", "", nil
}

// IsProbeRequest reports whether req is a minimal connectivity or model availability probe.
func IsProbeRequest(req model.CodexRequest) bool {
	switch strings.ToLower(strings.TrimSpace(req.Client)) {
	case "provider_test", "model_test", "health_check":
		return true
	default:
		return false
	}
}

func isOpenAIReasoningModelName(modelName string) bool {
	m := strings.ToLower(strings.TrimSpace(modelName))
	if idx := strings.LastIndex(m, "/"); idx != -1 {
		m = m[idx+1:]
	}
	return strings.HasPrefix(m, "o1") ||
		strings.HasPrefix(m, "o3") ||
		strings.HasPrefix(m, "o4") ||
		strings.HasPrefix(m, "gpt-5") ||
		strings.Contains(m, "codex")
}

func applyGCPProbeOptimization(gReq *model.GeminiRequest, cleanModel string, req model.CodexRequest) {
	if !IsProbeRequest(req) {
		return
	}
	if gReq.GenerationConfig == nil {
		gReq.GenerationConfig = map[string]interface{}{}
	}
	gReq.GenerationConfig["maxOutputTokens"] = 16
	lower := strings.ToLower(cleanModel)
	isNonThinkingSpecial := strings.Contains(lower, "gemma") ||
		strings.Contains(lower, "image") ||
		strings.Contains(lower, "imagen") ||
		strings.Contains(lower, "tts") ||
		strings.Contains(lower, "embedding")
	if isNonThinkingSpecial {
		return
	}
	tc, _ := gReq.GenerationConfig["thinkingConfig"].(map[string]interface{})
	if strings.Contains(lower, "gemini-2.5-pro") {
		if tc == nil {
			tc = map[string]interface{}{}
		}
		tc["thinkingBudget"] = 128
		delete(tc, "includeThoughts")
		gReq.GenerationConfig["thinkingConfig"] = tc
	} else if strings.Contains(lower, "gemini-2.5") {
		if tc == nil {
			tc = map[string]interface{}{}
		}
		tc["thinkingBudget"] = 0
		delete(tc, "includeThoughts")
		gReq.GenerationConfig["thinkingConfig"] = tc
	} else if strings.Contains(lower, "gemini-3") || strings.Contains(lower, "gemini-4") {
		if tc == nil {
			tc = map[string]interface{}{}
		}
		tc["thinkingLevel"] = "LOW"
		delete(tc, "includeThoughts")
		gReq.GenerationConfig["thinkingConfig"] = tc
	}
}

func (a *GCPVertexAIAdapter) Execute(ctx context.Context, client *http.Client, prov config.ProviderConfig, targetModel string, req model.CodexRequest) (*model.ModelResult, error) {
	cleanModel := NormalizeModel(targetModel)
	targetURL, bearerToken, userProject, err := prepareGCPRequest(ctx, client, prov, cleanModel, false)
	if err != nil {
		return nil, err
	}

	gReq, nameMap := BuildGeminiRequestForProvider(req, cleanModel, true, prov.Name)
	applyGCPProbeOptimization(&gReq, cleanModel, req)
	bodyBytes, err := json.Marshal(gReq)
	if err != nil {
		return nil, err
	}

	httpReq, err := http.NewRequestWithContext(ctx, "POST", targetURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, redactQueryKeyErr(err, prov.APIKey)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("x-goog-api-client", "vertex-agent-studio-getcode/1")
	if bearerToken != "" {
		httpReq.Header.Set("Authorization", "Bearer "+bearerToken)
	}
	if userProject != "" {
		httpReq.Header.Set("x-goog-user-project", userProject)
	}
	applyForwardUserAgent(ctx, httpReq)

	resp, err := client.Do(httpReq)
	if err != nil {
		return nil, redactQueryKeyErr(err, prov.APIKey)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GCP Vertex AI returned HTTP %d: %s", resp.StatusCode, readUpstreamErrorBody(resp.Body))
	}
	respBytes, err := readUpstreamBody(resp.Body, maxUpstreamResponseBytes)
	if err != nil {
		return nil, fmt.Errorf("GCP Vertex AI failed to read response: %w", err)
	}

	return ParseGeminiResponseWithOrigin(respBytes, prov.Name, cleanModel, nameMap)
}

func (a *GCPVertexAIAdapter) ExecuteStream(ctx context.Context, client *http.Client, prov config.ProviderConfig, targetModel string, req model.CodexRequest, onChunk func(chunk model.StreamChunk) error) (*model.ModelResult, error) {
	cleanModel := NormalizeModel(targetModel)
	targetURL, bearerToken, userProject, err := prepareGCPRequest(ctx, client, prov, cleanModel, true)
	if err != nil {
		return nil, err
	}

	gReq, nameMap := BuildGeminiRequestForProvider(req, cleanModel, true, prov.Name)
	applyGCPProbeOptimization(&gReq, cleanModel, req)
	bodyBytes, err := json.Marshal(gReq)
	if err != nil {
		return nil, err
	}

	httpReq, err := http.NewRequestWithContext(ctx, "POST", targetURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, redactQueryKeyErr(err, prov.APIKey)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("x-goog-api-client", "vertex-agent-studio-getcode/1")
	if bearerToken != "" {
		httpReq.Header.Set("Authorization", "Bearer "+bearerToken)
	}
	if userProject != "" {
		httpReq.Header.Set("x-goog-user-project", userProject)
	}
	applyForwardUserAgent(ctx, httpReq)

	resp, err := client.Do(httpReq)
	if err != nil {
		return nil, redactQueryKeyErr(err, prov.APIKey)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GCP Vertex AI returned HTTP %d: %s", resp.StatusCode, readUpstreamErrorBody(resp.Body))
	}

	return ParseGeminiSSEStreamWithOrigin(resp.Body, prov.Name, cleanModel, nameMap, onChunk)
}
