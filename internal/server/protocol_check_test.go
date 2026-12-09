package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/open-free-llm-api/lapwing/internal/adapter"
	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/router"
)

func TestAPIGatewayProtocolCheck_AllFourProtocolsWithAuth(t *testing.T) {
	const gwKey = "lw-test-master-secret-123"
	cfg := &config.Config{
		APIKey:          gwKey,
		DefaultModel:    "gemini-2.5-flash",
		ActiveProviders: []string{"aistudio"},
		Providers: []config.ProviderConfig{
			{
				Name:   "aistudio",
				Type:   "google_ai_studio",
				APIKey: "studio-upstream-key",
				Models: []string{"gemini-2.5-flash"},
				ModelStatus: map[string]config.ModelHealth{
					"gemini-2.5-flash": {Available: true},
				},
			},
		},
	}

	var calls atomic.Int32
	client := &http.Client{Transport: responseTransport(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		rawBody, _ := io.ReadAll(r.Body)
		var parsed map[string]interface{}
		_ = json.Unmarshal(rawBody, &parsed)
		if gc, ok := parsed["generationConfig"].(map[string]interface{}); ok {
			if maxOut, ok := gc["maxOutputTokens"].(float64); !ok || maxOut != float64(protocolCheckMaxTokens) {
				t.Errorf("expected maxOutputTokens=%d, got %v", protocolCheckMaxTokens, gc["maxOutputTokens"])
			}
		}
		respJSON := `{"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":"ok"}]}}],"usageMetadata":{"promptTokenCount":2,"candidatesTokenCount":1,"thoughtsTokenCount":4,"totalTokenCount":7}}`
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(respJSON)),
			Header:     make(http.Header),
		}, nil
	})}

	s := NewServer(cfg, router.NewRouter(cfg, client, nil, adapter.NewRegistry()), nil, client, nil, "")
	handler := s.Routes()

	req := httptest.NewRequest(http.MethodPost, "/api/gateway/protocol-check", strings.NewReader(`{"model":"auto"}`))
	req.RemoteAddr = "127.0.0.1:54321"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), gwKey) {
		t.Fatalf("response must never echo gateway master key")
	}

	var resp protocolCheckResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if !resp.OK || resp.Passed != 4 || resp.Total != 4 {
		t.Fatalf("expected all 4 protocols to pass, got %+v", resp)
	}
	if !resp.AuthEnabled || resp.Paused {
		t.Fatalf("expected auth_enabled=true paused=false, got %+v", resp)
	}
	if resp.TotalTokens != 28 {
		t.Fatalf("expected 4 * (2+1+4) = 28 total tokens (including thoughts), got %d", resp.TotalTokens)
	}
	if calls.Load() != 4 {
		t.Fatalf("expected exactly 4 upstream probe calls, got %d", calls.Load())
	}

	wantOrder := []string{"openai_chat", "openai_responses", "anthropic_messages", "gemini_native"}
	for i, want := range wantOrder {
		if resp.Results[i].Protocol != want || !resp.Results[i].OK || resp.Results[i].StatusCode != http.StatusOK {
			t.Fatalf("protocol %d mismatch: %+v", i, resp.Results[i])
		}
		if resp.Results[i].Provider != "aistudio" {
			t.Fatalf("expected provider aistudio for %s, got %q", want, resp.Results[i].Provider)
		}
	}
}

func TestAPIGatewayProtocolCheck_PausedFastFailZeroTokens(t *testing.T) {
	cfg := &config.Config{
		ActiveProviders: []string{"aistudio"},
		Providers: []config.ProviderConfig{
			{Name: "aistudio", Type: "google_ai_studio", APIKey: "k", Models: []string{"gemini-2.5-flash"}},
		},
	}

	var calls atomic.Int32
	client := &http.Client{Transport: responseTransport(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{}`)), Header: make(http.Header)}, nil
	})}

	s := NewServer(cfg, router.NewRouter(cfg, client, nil, adapter.NewRegistry()), nil, client, nil, "")
	s.paused = true
	handler := s.Routes()

	req := httptest.NewRequest(http.MethodPost, "/api/gateway/protocol-check", strings.NewReader(`{"model":"auto"}`))
	req.RemoteAddr = "127.0.0.1:54321"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 JSON payload when paused, got %d", rec.Code)
	}
	var resp protocolCheckResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode error: %v", err)
	}
	if resp.OK || !resp.Paused || resp.Passed != 0 || resp.TotalTokens != 0 {
		t.Fatalf("expected fast-fail paused response with 0 tokens, got %+v", resp)
	}
	if calls.Load() != 0 {
		t.Fatalf("expected 0 upstream calls when paused, got %d", calls.Load())
	}
}

func TestAPIGatewayProtocolCheck_NonLoopbackBlockedAndSecretRedacted(t *testing.T) {
	const gwKey = "lw-super-secret-token"
	cfg := &config.Config{
		APIKey:          gwKey,
		ActiveProviders: []string{"aistudio"},
		Providers: []config.ProviderConfig{
			{Name: "aistudio", Type: "google_ai_studio", APIKey: "k", Models: []string{"gemini-2.5-flash"}},
		},
	}

	client := &http.Client{Transport: responseTransport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusBadGateway,
			Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"upstream failure echoing ` + gwKey + `"}}`)),
			Header:     make(http.Header),
		}, nil
	})}

	s := NewServer(cfg, router.NewRouter(cfg, client, nil, adapter.NewRegistry()), nil, client, nil, "")
	handler := s.Routes()

	// Non-loopback caller must be rejected by localhost admin guard.
	remoteReq := httptest.NewRequest(http.MethodPost, "/api/gateway/protocol-check", strings.NewReader(`{}`))
	remoteReq.RemoteAddr = "203.0.113.10:5555"
	remoteRec := httptest.NewRecorder()
	handler.ServeHTTP(remoteRec, remoteReq)
	if remoteRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-loopback caller, got %d", remoteRec.Code)
	}

	// Loopback caller gets redacted error without leaking gwKey.
	localReq := httptest.NewRequest(http.MethodPost, "/api/gateway/protocol-check", strings.NewReader(`{"model":"gemini-2.5-flash"}`))
	localReq.RemoteAddr = "127.0.0.1:54321"
	localRec := httptest.NewRecorder()
	handler.ServeHTTP(localRec, localReq)
	if localRec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", localRec.Code)
	}
	if strings.Contains(localRec.Body.String(), gwKey) {
		t.Fatalf("error body leaked gateway secret: %s", localRec.Body.String())
	}
	var resp protocolCheckResponse
	_ = json.Unmarshal(localRec.Body.Bytes(), &resp)
	if resp.OK || resp.Passed != 0 {
		t.Fatalf("expected 0 passed on upstream 502, got %+v", resp)
	}
}

func TestAPIGatewayProtocolCheck_SingleProtocolAndClipboardEndpoint(t *testing.T) {
	cfg := &config.Config{
		ActiveProviders: []string{"aistudio"},
		Providers: []config.ProviderConfig{
			{
				Name:   "aistudio",
				Type:   "google_ai_studio",
				APIKey: "k",
				Models: []string{"gemini-2.5-flash"},
				ModelStatus: map[string]config.ModelHealth{
					"gemini-2.5-flash": {Available: true},
				},
			},
		},
	}

	var calls atomic.Int32
	client := &http.Client{Transport: responseTransport(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		respJSON := `{"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":"ok"}]}}],"usageMetadata":{"promptTokenCount":2,"candidatesTokenCount":1}}`
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(respJSON)), Header: make(http.Header)}, nil
	})}

	s := NewServer(cfg, router.NewRouter(cfg, client, nil, adapter.NewRegistry()), nil, client, nil, "")
	var copied string
	s.SetClipboardWriter(func(text string) error {
		copied = text
		return nil
	})
	handler := s.Routes()

	// Single protocol check runs exactly 1 probe.
	req := httptest.NewRequest(http.MethodPost, "/api/gateway/protocol-check", strings.NewReader(`{"model":"auto","protocol":"anthropic_messages"}`))
	req.RemoteAddr = "127.0.0.1:54321"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp protocolCheckResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if !resp.OK || resp.Total != 1 || resp.Passed != 1 || len(resp.Results) != 1 || resp.Results[0].Protocol != "anthropic_messages" {
		t.Fatalf("unexpected single-protocol response: %+v", resp)
	}
	if calls.Load() != 1 {
		t.Fatalf("expected 1 upstream call, got %d", calls.Load())
	}

	// Unsupported protocol returns 400.
	badReq := httptest.NewRequest(http.MethodPost, "/api/gateway/protocol-check", strings.NewReader(`{"protocol":"unknown"}`))
	badReq.RemoteAddr = "127.0.0.1:54321"
	badRec := httptest.NewRecorder()
	handler.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for unknown protocol, got %d", badRec.Code)
	}

	// Native clipboard endpoint works on loopback and blocks remote callers.
	clipRemote := httptest.NewRequest(http.MethodPost, "/api/clipboard", strings.NewReader(`{"text":"hello"}`))
	clipRemote.RemoteAddr = "203.0.113.10:5555"
	clipRemoteRec := httptest.NewRecorder()
	handler.ServeHTTP(clipRemoteRec, clipRemote)
	if clipRemoteRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-loopback clipboard write, got %d", clipRemoteRec.Code)
	}

	clipLocal := httptest.NewRequest(http.MethodPost, "/api/clipboard", strings.NewReader(`{"text":"hello lapwing"}`))
	clipLocal.RemoteAddr = "127.0.0.1:54321"
	clipLocalRec := httptest.NewRecorder()
	handler.ServeHTTP(clipLocalRec, clipLocal)
	if clipLocalRec.Code != http.StatusOK || copied != "hello lapwing" {
		t.Fatalf("expected clipboard write success, code=%d copied=%q", clipLocalRec.Code, copied)
	}
}
