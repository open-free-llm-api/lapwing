package adapter

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/model"
)

type GoogleAIStudioAdapter struct{}

func buildAIStudioTargetURL(prov config.ProviderConfig, cleanModel string, stream bool) string {
	action := "generateContent"
	escapedKey := url.QueryEscape(prov.APIKey)
	query := "key=" + escapedKey
	if stream {
		action = "streamGenerateContent"
		query = "alt=sse&key=" + escapedKey
	}
	base := strings.TrimRight(strings.TrimSpace(prov.BaseURL), "/")
	if base == "" {
		base = "https://generativelanguage.googleapis.com"
	}
	if strings.Contains(base, "/models") {
		return fmt.Sprintf("%s/%s:%s?%s", base, cleanModel, action, query)
	}
	if strings.HasSuffix(base, "/v1beta") || strings.HasSuffix(base, "/v1") {
		return fmt.Sprintf("%s/models/%s:%s?%s", base, cleanModel, action, query)
	}
	return fmt.Sprintf("%s/v1beta/models/%s:%s?%s", base, cleanModel, action, query)
}

func redactQueryKeyErr(err error, apiKey string) error {
	if err == nil || apiKey == "" {
		return err
	}
	msg := strings.ReplaceAll(err.Error(), apiKey, "[REDACTED]")
	if esc := url.QueryEscape(apiKey); esc != apiKey {
		msg = strings.ReplaceAll(msg, esc, "[REDACTED]")
	}
	if msg == err.Error() {
		return err
	}
	return fmt.Errorf("%s", msg)
}

func (a *GoogleAIStudioAdapter) Execute(ctx context.Context, client *http.Client, prov config.ProviderConfig, targetModel string, req model.CodexRequest) (*model.ModelResult, error) {
	cleanModel := NormalizeModel(targetModel)
	targetURL := buildAIStudioTargetURL(prov, cleanModel, false)

	gReq, nameMap := BuildGeminiRequestForProvider(req, cleanModel, false, prov.Name)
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
	applyForwardUserAgent(ctx, httpReq)
	ApplyOpenCodeGoHeaders(ctx, httpReq)

	resp, err := client.Do(httpReq)
	if err != nil {
		return nil, redactQueryKeyErr(err, prov.APIKey)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("AI Studio returned HTTP %d: %s", resp.StatusCode, readUpstreamErrorBody(resp.Body))
	}
	respBytes, err := readUpstreamBody(resp.Body, maxUpstreamResponseBytes)
	if err != nil {
		return nil, fmt.Errorf("AI Studio failed to read response: %w", err)
	}

	return ParseGeminiResponseWithOrigin(respBytes, prov.Name, cleanModel, nameMap)
}

func (a *GoogleAIStudioAdapter) ExecuteStream(ctx context.Context, client *http.Client, prov config.ProviderConfig, targetModel string, req model.CodexRequest, onChunk func(chunk model.StreamChunk) error) (*model.ModelResult, error) {
	cleanModel := NormalizeModel(targetModel)
	targetURL := buildAIStudioTargetURL(prov, cleanModel, true)

	gReq, nameMap := BuildGeminiRequestForProvider(req, cleanModel, false, prov.Name)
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
	applyForwardUserAgent(ctx, httpReq)
	ApplyOpenCodeGoHeaders(ctx, httpReq)

	resp, err := client.Do(httpReq)
	if err != nil {
		return nil, redactQueryKeyErr(err, prov.APIKey)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("AI Studio returned HTTP %d: %s", resp.StatusCode, readUpstreamErrorBody(resp.Body))
	}

	return ParseGeminiSSEStreamWithOrigin(resp.Body, prov.Name, cleanModel, nameMap, onChunk)
}
