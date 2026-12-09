package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	protocolCheckPrompt    = "Reply ok"
	protocolCheckMaxTokens = 64
	protocolCheckTimeout   = 25 * time.Second
)

type protocolCheckResult struct {
	Protocol      string `json:"protocol"`
	Label         string `json:"label"`
	Endpoint      string `json:"endpoint"`
	OK            bool   `json:"ok"`
	StatusCode    int    `json:"status_code"`
	LatencyMs     int64  `json:"latency_ms"`
	Provider      string `json:"provider,omitempty"`
	ResolvedModel string `json:"resolved_model,omitempty"`
	InputTokens   int    `json:"input_tokens,omitempty"`
	OutputTokens  int    `json:"output_tokens,omitempty"`
	Error         string `json:"error,omitempty"`
}

type protocolCheckResponse struct {
	OK          bool                  `json:"ok"`
	Passed      int                   `json:"passed"`
	Total       int                   `json:"total"`
	Model       string                `json:"model"`
	Paused      bool                  `json:"paused"`
	AuthEnabled bool                  `json:"auth_enabled"`
	TotalTokens int                   `json:"total_tokens"`
	DurationMs  int64                 `json:"duration_ms"`
	Results     []protocolCheckResult `json:"results"`
}

type protocolProbeSpec struct {
	protocol string
	label    string
	endpoint string
	buildReq func(ctx context.Context, modelName, apiKey string) (*http.Request, error)
	validate func(body []byte) (resolvedModel string, inTok, outTok int, errMsg string)
}

type bufferedResponseWriter struct {
	header http.Header
	body   bytes.Buffer
	status int
}

func newBufferedResponseWriter() *bufferedResponseWriter {
	return &bufferedResponseWriter{
		header: make(http.Header),
		status: http.StatusOK,
	}
}

func (b *bufferedResponseWriter) Header() http.Header {
	return b.header
}

func (b *bufferedResponseWriter) WriteHeader(code int) {
	b.status = code
}

func (b *bufferedResponseWriter) Write(p []byte) (int, error) {
	return b.body.Write(p)
}

func newLocalProbeRequest(ctx context.Context, path string, payload interface{}) (*http.Request, error) {
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req := &http.Request{
		Method: http.MethodPost,
		URL: &url.URL{
			Scheme: "http",
			Host:   "127.0.0.1",
			Path:   path,
		},
		Host:          "127.0.0.1",
		RemoteAddr:    "127.0.0.1:0",
		Proto:         "HTTP/1.1",
		ProtoMajor:    1,
		ProtoMinor:    1,
		Header:        make(http.Header),
		Body:          io.NopCloser(bytes.NewReader(bodyBytes)),
		ContentLength: int64(len(bodyBytes)),
	}
	req = req.WithContext(ctx)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Lapwing-Check/1.0")
	return req, nil
}

func extractProtocolErrorMessage(body []byte, statusCode int, secret string) string {
	msg := ""
	var envelope map[string]interface{}
	if json.Unmarshal(body, &envelope) == nil {
		if errObj, ok := envelope["error"].(map[string]interface{}); ok {
			if m, ok := errObj["message"].(string); ok && strings.TrimSpace(m) != "" {
				msg = strings.TrimSpace(m)
			}
		} else if errStr, ok := envelope["error"].(string); ok && strings.TrimSpace(errStr) != "" {
			msg = strings.TrimSpace(errStr)
		} else if m, ok := envelope["message"].(string); ok && strings.TrimSpace(m) != "" {
			msg = strings.TrimSpace(m)
		}
	}
	if msg == "" {
		raw := strings.TrimSpace(string(body))
		if raw != "" {
			msg = raw
		} else {
			msg = fmt.Sprintf("HTTP %d", statusCode)
		}
	}
	if secret != "" {
		msg = strings.ReplaceAll(msg, secret, "[REDACTED]")
	}
	if runes := []rune(msg); len(runes) > 220 {
		msg = string(runes[:220]) + "..."
	}
	return msg
}

func (s *Server) handleAPIGatewayProtocolCheck(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}

	var req struct {
		Model    string `json:"model"`
		Protocol string `json:"protocol"`
	}
	if r.Body != nil {
		bodyBytes, err := readBoundedBody(w, r, 64*1024)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "Failed to read request body")
			return
		}
		if len(bytes.TrimSpace(bodyBytes)) > 0 {
			if err := json.Unmarshal(bodyBytes, &req); err != nil {
				writeJSONError(w, http.StatusBadRequest, "Invalid JSON: "+err.Error())
				return
			}
		}
	}

	modelName := strings.TrimSpace(req.Model)
	if modelName == "" {
		modelName = "auto"
	}
	if strings.ContainsAny(modelName, "\r\n?#") {
		writeJSONError(w, http.StatusBadRequest, "Invalid model name")
		return
	}

	cfg := s.GetConfig()
	apiKey := ""
	if cfg != nil {
		apiKey = strings.TrimSpace(cfg.APIKey)
	}

	geminiEndpoint := fmt.Sprintf("/v1beta/models/%s:generateContent", modelName)
	allSpecs := []protocolProbeSpec{
		{
			protocol: "openai_chat",
			label:    "OpenAI Chat",
			endpoint: "/v1/chat/completions",
			buildReq: func(ctx context.Context, modelID, key string) (*http.Request, error) {
				httpReq, err := newLocalProbeRequest(ctx, "/v1/chat/completions", map[string]interface{}{
					"model":      modelID,
					"messages":   []map[string]string{{"role": "user", "content": protocolCheckPrompt}},
					"max_tokens": protocolCheckMaxTokens,
					"stream":     false,
				})
				if err != nil {
					return nil, err
				}
				if key != "" {
					httpReq.Header.Set("Authorization", "Bearer "+key)
				}
				return httpReq, nil
			},
			validate: func(body []byte) (string, int, int, string) {
				var resp struct {
					Model   string            `json:"model"`
					Choices []json.RawMessage `json:"choices"`
					Usage   struct {
						PromptTokens     int `json:"prompt_tokens"`
						CompletionTokens int `json:"completion_tokens"`
					} `json:"usage"`
				}
				if err := json.Unmarshal(body, &resp); err != nil {
					return "", 0, 0, "Invalid OpenAI Chat JSON response"
				}
				if len(resp.Choices) == 0 {
					return resp.Model, resp.Usage.PromptTokens, resp.Usage.CompletionTokens, "Empty choices in OpenAI Chat response"
				}
				return resp.Model, resp.Usage.PromptTokens, resp.Usage.CompletionTokens, ""
			},
		},
		{
			protocol: "openai_responses",
			label:    "OpenAI Responses",
			endpoint: "/v1/responses",
			buildReq: func(ctx context.Context, modelID, key string) (*http.Request, error) {
				httpReq, err := newLocalProbeRequest(ctx, "/v1/responses", map[string]interface{}{
					"model":             modelID,
					"input":             protocolCheckPrompt,
					"max_output_tokens": protocolCheckMaxTokens,
					"stream":            false,
				})
				if err != nil {
					return nil, err
				}
				if key != "" {
					httpReq.Header.Set("Authorization", "Bearer "+key)
				}
				return httpReq, nil
			},
			validate: func(body []byte) (string, int, int, string) {
				var resp struct {
					ID     string            `json:"id"`
					Object string            `json:"object"`
					Model  string            `json:"model"`
					Output []json.RawMessage `json:"output"`
					Usage  struct {
						InputTokens  int `json:"input_tokens"`
						OutputTokens int `json:"output_tokens"`
					} `json:"usage"`
				}
				if err := json.Unmarshal(body, &resp); err != nil {
					return "", 0, 0, "Invalid OpenAI Responses JSON response"
				}
				if resp.Object != "response" && resp.ID == "" {
					return resp.Model, resp.Usage.InputTokens, resp.Usage.OutputTokens, "Missing response envelope in OpenAI Responses output"
				}
				return resp.Model, resp.Usage.InputTokens, resp.Usage.OutputTokens, ""
			},
		},
		{
			protocol: "anthropic_messages",
			label:    "Anthropic Messages",
			endpoint: "/v1/messages",
			buildReq: func(ctx context.Context, modelID, key string) (*http.Request, error) {
				httpReq, err := newLocalProbeRequest(ctx, "/v1/messages", map[string]interface{}{
					"model":      modelID,
					"max_tokens": protocolCheckMaxTokens,
					"messages":   []map[string]string{{"role": "user", "content": protocolCheckPrompt}},
					"stream":     false,
				})
				if err != nil {
					return nil, err
				}
				httpReq.Header.Set("anthropic-version", "2023-06-01")
				if key != "" {
					httpReq.Header.Set("x-api-key", key)
				}
				return httpReq, nil
			},
			validate: func(body []byte) (string, int, int, string) {
				var resp struct {
					Type    string            `json:"type"`
					Model   string            `json:"model"`
					Content []json.RawMessage `json:"content"`
					Usage   struct {
						InputTokens  int `json:"input_tokens"`
						OutputTokens int `json:"output_tokens"`
					} `json:"usage"`
				}
				if err := json.Unmarshal(body, &resp); err != nil {
					return "", 0, 0, "Invalid Anthropic Messages JSON response"
				}
				if resp.Type != "message" && len(resp.Content) == 0 {
					return resp.Model, resp.Usage.InputTokens, resp.Usage.OutputTokens, "Missing message payload in Anthropic response"
				}
				return resp.Model, resp.Usage.InputTokens, resp.Usage.OutputTokens, ""
			},
		},
		{
			protocol: "gemini_native",
			label:    "Gemini Native",
			endpoint: geminiEndpoint,
			buildReq: func(ctx context.Context, modelID, key string) (*http.Request, error) {
				path := fmt.Sprintf("/v1beta/models/%s:generateContent", modelID)
				httpReq, err := newLocalProbeRequest(ctx, path, map[string]interface{}{
					"contents": []map[string]interface{}{
						{
							"role":  "user",
							"parts": []map[string]string{{"text": protocolCheckPrompt}},
						},
					},
					"generationConfig": map[string]interface{}{
						"maxOutputTokens": protocolCheckMaxTokens,
					},
				})
				if err != nil {
					return nil, err
				}
				if key != "" {
					httpReq.Header.Set("x-goog-api-key", key)
				}
				return httpReq, nil
			},
			validate: func(body []byte) (string, int, int, string) {
				var resp struct {
					ModelVersion  string            `json:"modelVersion"`
					Candidates    []json.RawMessage `json:"candidates"`
					UsageMetadata struct {
						PromptTokenCount     int `json:"promptTokenCount"`
						CandidatesTokenCount int `json:"candidatesTokenCount"`
						ThoughtsTokenCount   int `json:"thoughtsTokenCount"`
						TotalTokenCount      int `json:"totalTokenCount"`
					} `json:"usageMetadata"`
				}
				if err := json.Unmarshal(body, &resp); err != nil {
					return "", 0, 0, "Invalid Gemini Native JSON response"
				}
				inTok := resp.UsageMetadata.PromptTokenCount
				outTok := resp.UsageMetadata.CandidatesTokenCount + resp.UsageMetadata.ThoughtsTokenCount
				if resp.UsageMetadata.TotalTokenCount > inTok+outTok {
					outTok = resp.UsageMetadata.TotalTokenCount - inTok
				}
				if len(resp.Candidates) == 0 {
					return resp.ModelVersion, inTok, outTok, "Empty candidates in Gemini response"
				}
				return resp.ModelVersion, inTok, outTok, ""
			},
		},
	}

	requestedProtocol := strings.TrimSpace(req.Protocol)
	specs := allSpecs
	if requestedProtocol != "" {
		specs = nil
		for _, sp := range allSpecs {
			if sp.protocol == requestedProtocol {
				specs = append(specs, sp)
				break
			}
		}
		if len(specs) == 0 {
			writeJSONError(w, http.StatusBadRequest, "Unsupported protocol: "+requestedProtocol)
			return
		}
	}

	overallStart := time.Now()
	results := make([]protocolCheckResult, len(specs))

	// Fast-fail with 0 tokens spent when gateway is paused.
	if s.isPaused() {
		for i, sp := range specs {
			results[i] = protocolCheckResult{
				Protocol:   sp.protocol,
				Label:      sp.label,
				Endpoint:   sp.endpoint,
				OK:         false,
				StatusCode: http.StatusServiceUnavailable,
				Error:      "Gateway is currently paused",
			}
		}
		_ = json.NewEncoder(w).Encode(protocolCheckResponse{
			OK:          false,
			Passed:      0,
			Total:       len(specs),
			Model:       modelName,
			Paused:      true,
			AuthEnabled: apiKey != "",
			TotalTokens: 0,
			DurationMs:  time.Since(overallStart).Milliseconds(),
			Results:     results,
		})
		return
	}

	handler := s.Routes()
	var wg sync.WaitGroup
	for i, sp := range specs {
		wg.Add(1)
		go func(idx int, spec protocolProbeSpec) {
			defer wg.Done()
			probeCtx, cancel := context.WithTimeout(r.Context(), protocolCheckTimeout)
			defer cancel()

			start := time.Now()
			probeReq, err := spec.buildReq(probeCtx, modelName, apiKey)
			if err != nil {
				results[idx] = protocolCheckResult{
					Protocol:  spec.protocol,
					Label:     spec.label,
					Endpoint:  spec.endpoint,
					OK:        false,
					LatencyMs: time.Since(start).Milliseconds(),
					Error:     err.Error(),
				}
				return
			}

			rec := newBufferedResponseWriter()
			handler.ServeHTTP(rec, probeReq)
			elapsed := time.Since(start).Milliseconds()

			res := protocolCheckResult{
				Protocol:   spec.protocol,
				Label:      spec.label,
				Endpoint:   spec.endpoint,
				StatusCode: rec.status,
				LatencyMs:  elapsed,
				Provider:   strings.TrimSpace(rec.header.Get("X-Provider")),
			}

			if rec.status != http.StatusOK {
				res.OK = false
				res.Error = extractProtocolErrorMessage(rec.body.Bytes(), rec.status, apiKey)
				results[idx] = res
				return
			}

			resolvedModel, inTok, outTok, errMsg := spec.validate(rec.body.Bytes())
			res.ResolvedModel = resolvedModel
			res.InputTokens = inTok
			res.OutputTokens = outTok
			if errMsg != "" {
				res.OK = false
				res.Error = errMsg
			} else {
				res.OK = true
			}
			results[idx] = res
		}(i, sp)
	}
	wg.Wait()

	passed := 0
	totalTokens := 0
	for _, item := range results {
		if item.OK {
			passed++
		}
		totalTokens += item.InputTokens + item.OutputTokens
	}

	_ = json.NewEncoder(w).Encode(protocolCheckResponse{
		OK:          passed == len(results) && len(results) > 0,
		Passed:      passed,
		Total:       len(results),
		Model:       modelName,
		Paused:      false,
		AuthEnabled: apiKey != "",
		TotalTokens: totalTokens,
		DurationMs:  time.Since(overallStart).Milliseconds(),
		Results:     results,
	})
}
