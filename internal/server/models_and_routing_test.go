package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/open-free-llm-api/lapwing/internal/adapter"
	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/metrics"
	"github.com/open-free-llm-api/lapwing/internal/router"
)

func TestModelsMultiProviderAggregation(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "models_test_*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)

	cfg := &config.Config{
		Port:            "8088",
		DefaultModel:    "gemini-3.8-flash",
		ActiveProviders: []string{"gcp", "aistudio"},
		Providers: []config.ProviderConfig{
			{
				Name:   "gcp",
				Type:   "gcp_vertex_ai",
				Models: []string{"gemini-3.8-flash", "gemini-4-carbon"},
			},
			{
				Name:   "aistudio",
				Type:   "google_ai_studio",
				Models: []string{"gemini-3.8-flash", "gemini-2.5-pro"},
			},
			{
				Name:   "inactive-prov",
				Type:   "openai_compatible",
				Models: []string{"gpt-4o"},
			},
		},
	}

	mgr, _ := metrics.InitMetrics(filepath.Join(tmpDir, "test.db"))
	defer mgr.Close()

	r := router.NewRouter(cfg, http.DefaultClient, mgr, adapter.NewRegistry())
	srv := NewServer(cfg, r, mgr, http.DefaultClient, nil, "")
	handler := srv.Routes()

	w := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/v1/models", nil)
	handler.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}

	var res struct {
		Object string                   `json:"object"`
		Data   []map[string]interface{} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}

	foundShared := false
	for _, m := range res.Data {
		if m["id"] == "gemini-3.8-flash" {
			foundShared = true
			provs, ok := m["providers"].([]interface{})
			if !ok {
				t.Fatalf("expected providers array, got %v", m["providers"])
			}
			if len(provs) != 2 || provs[0] != "gcp" || provs[1] != "aistudio" {
				t.Fatalf("unexpected providers list for shared model: %v", provs)
			}
		}
		if m["id"] == "gpt-4o" {
			t.Fatalf("inactive provider model should not appear in default /v1/models")
		}
	}
	if !foundShared {
		t.Fatalf("gemini-3.8-flash not found in models list")
	}

	wAll := httptest.NewRecorder()
	reqAll := httptest.NewRequest("GET", "/v1/models?all=true", nil)
	handler.ServeHTTP(wAll, reqAll)
	var resAll struct {
		Data []map[string]interface{} `json:"data"`
	}
	_ = json.Unmarshal(wAll.Body.Bytes(), &resAll)
	foundInactive := false
	for _, m := range resAll.Data {
		if m["id"] == "gpt-4o" {
			foundInactive = true
			break
		}
	}
	if !foundInactive {
		t.Fatalf("expected gpt-4o with all=true")
	}

	wSingle := httptest.NewRecorder()
	reqSingle := httptest.NewRequest("GET", "/v1/models/gemini-3.8-flash", nil)
	handler.ServeHTTP(wSingle, reqSingle)
	if wSingle.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", wSingle.Code)
	}
	var singleModel map[string]interface{}
	_ = json.Unmarshal(wSingle.Body.Bytes(), &singleModel)
	provs, ok := singleModel["providers"].([]interface{})
	if !ok || len(provs) != 2 {
		t.Fatalf("single model lookup providers mismatch: %v", singleModel["providers"])
	}
}

type mockTransport struct {
	roundTripFunc func(req *http.Request) (*http.Response, error)
}

func (m *mockTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return m.roundTripFunc(req)
}

func TestForcedRoutingWithHeader(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "routing_test_*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)

	var p1Calls int32
	var p2Calls int32

	mockClient := &http.Client{
		Transport: &mockTransport{
			roundTripFunc: func(req *http.Request) (*http.Response, error) {
				urlStr := req.URL.String()
				if bytes.Contains([]byte(urlStr), []byte("mock-p1")) {
					atomic.AddInt32(&p1Calls, 1)
					respBody := `{"id":"chat-p1","choices":[{"message":{"role":"assistant","content":"from p1"}}]}`
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     make(http.Header),
						Body:       io.NopCloser(bytes.NewBufferString(respBody)),
					}, nil
				}
				if bytes.Contains([]byte(urlStr), []byte("mock-p2")) {
					atomic.AddInt32(&p2Calls, 1)
					respBody := `{"id":"chat-p2","choices":[{"message":{"role":"assistant","content":"from p2"}}]}`
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     make(http.Header),
						Body:       io.NopCloser(bytes.NewBufferString(respBody)),
					}, nil
				}
				if bytes.Contains([]byte(urlStr), []byte("mock-fail")) {
					return &http.Response{
						StatusCode: http.StatusInternalServerError,
						Header:     make(http.Header),
						Body:       io.NopCloser(bytes.NewBufferString(`{"error":"mock fail"}`)),
					}, nil
				}
				return &http.Response{
					StatusCode: http.StatusNotFound,
					Header:     make(http.Header),
					Body:       io.NopCloser(bytes.NewBufferString("not found")),
				}, nil
			},
		},
	}

	cfg := &config.Config{
		Port:            "8088",
		DefaultModel:    "m1",
		ActiveProviders: []string{"provider1", "provider2"},
		Providers: []config.ProviderConfig{
			{
				Name:    "provider1",
				Type:    "openai_compatible",
				BaseURL: "http://mock-p1",
				Models:  []string{"m1"},
			},
			{
				Name:    "provider2",
				Type:    "openai_compatible",
				BaseURL: "http://mock-p2",
				Models:  []string{"m1", "m2"},
			},
		},
	}

	mgr, _ := metrics.InitMetrics(filepath.Join(tmpDir, "test.db"))
	defer mgr.Close()

	r := router.NewRouter(cfg, mockClient, mgr, adapter.NewRegistry())
	srv := NewServer(cfg, r, mgr, mockClient, nil, "")
	handler := srv.Routes()

	// Default routing hits provider1 (first in active_providers).
	body := bytes.NewBufferString(`{"model":"m1","messages":[{"role":"user","content":"hi"}]}`)
	w := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/v1/chat/completions", body)
	handler.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if atomic.LoadInt32(&p1Calls) != 1 || atomic.LoadInt32(&p2Calls) != 0 {
		t.Fatalf("expected 1 call to p1, 0 to p2, got p1=%d p2=%d", p1Calls, p2Calls)
	}

	body2 := bytes.NewBufferString(`{"model":"m1","messages":[{"role":"user","content":"hi"}]}`)
	w2 := httptest.NewRecorder()
	req2 := httptest.NewRequest("POST", "/v1/chat/completions", body2)
	req2.Header.Set("X-Target-Provider", "provider2")
	handler.ServeHTTP(w2, req2)
	if w2.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w2.Code, w2.Body.String())
	}
	if atomic.LoadInt32(&p1Calls) != 1 || atomic.LoadInt32(&p2Calls) != 1 {
		t.Fatalf("expected 1 call to p1, 1 to p2, got p1=%d p2=%d", p1Calls, p2Calls)
	}

	body3 := bytes.NewBufferString(`{"model":"m1","input":"hi"}`)
	w3 := httptest.NewRecorder()
	req3 := httptest.NewRequest("POST", "/v1/responses", body3)
	req3.Header.Set("X-Provider", "provider2")
	handler.ServeHTTP(w3, req3)
	if w3.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w3.Code, w3.Body.String())
	}
	if atomic.LoadInt32(&p2Calls) != 2 {
		t.Fatalf("expected 2 calls to p2, got %d", p2Calls)
	}

	body4 := bytes.NewBufferString(`{"model":"m1","messages":[{"role":"user","content":"hi"}]}`)
	w4 := httptest.NewRecorder()
	req4 := httptest.NewRequest("POST", "/v1/chat/completions", body4)
	req4.Header.Set("X-Target-Provider", "not-exist")
	handler.ServeHTTP(w4, req4)
	if w4.Code == http.StatusOK {
		t.Fatalf("expected error for non-existent target provider, got 200")
	}

	// Explicit target provider errors must not fall back.
	cfg.Providers = append(cfg.Providers, config.ProviderConfig{
		Name:    "failing-prov",
		Type:    "openai_compatible",
		BaseURL: "http://mock-fail",
		Models:  []string{"m1"},
	})
	p1Before := atomic.LoadInt32(&p1Calls)
	body5 := bytes.NewBufferString(`{"model":"m1","messages":[{"role":"user","content":"hi"}]}`)
	w5 := httptest.NewRecorder()
	req5 := httptest.NewRequest("POST", "/v1/chat/completions", body5)
	req5.Header.Set("X-Target-Provider", "failing-prov")
	handler.ServeHTTP(w5, req5)
	if w5.Code == http.StatusOK {
		t.Fatalf("expected error from failing provider, got 200")
	}
	if atomic.LoadInt32(&p1Calls) != p1Before {
		t.Fatalf("fallback was triggered even though X-Target-Provider was specified!")
	}

	// Playground must not fall back on unknown models or target provider errors.
	body6 := bytes.NewBufferString(`{"model":"non-existent-model","messages":[{"role":"user","content":"hi"}]}`)
	w6 := httptest.NewRecorder()
	req6 := httptest.NewRequest("POST", "/api/playground/chat", body6)
	req6.RemoteAddr = "127.0.0.1:54321"
	handler.ServeHTTP(w6, req6)
	if w6.Code == http.StatusOK {
		t.Fatalf("playground unexpectedly fell back for unknown model and returned 200: %s", w6.Body.String())
	}

	p1CallsBefore := atomic.LoadInt32(&p1Calls)
	body7 := bytes.NewBufferString(`{"model":"m1","messages":[{"role":"user","content":"hi"}]}`)
	w7 := httptest.NewRecorder()
	req7 := httptest.NewRequest("POST", "/api/playground/chat", body7)
	req7.RemoteAddr = "127.0.0.1:54321"
	req7.Header.Set("X-Target-Provider", "failing-prov")
	handler.ServeHTTP(w7, req7)
	if w7.Code == http.StatusOK {
		t.Fatalf("playground should not return 200 when target provider fails")
	}
	if atomic.LoadInt32(&p1Calls) != p1CallsBefore {
		t.Fatalf("playground fell back to p1 when target provider failed")
	}
}
