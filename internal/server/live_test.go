package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/open-free-llm-api/lapwing/internal/adapter"
	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/model"
	"github.com/open-free-llm-api/lapwing/internal/router"
)

func TestLiveResponsesProviders(t *testing.T) {
	if os.Getenv("LIVE_PROVIDER_TESTS") != "1" {
		t.Skip("set LIVE_PROVIDER_TESTS=1 to use config.toml credentials")
	}
	cfg, err := config.LoadConfig("../../config.toml")
	if err != nil {
		t.Fatal(err)
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	defer transport.CloseIdleConnections()
	if cfg.ProxyURL != "" {
		proxyURL, parseErr := url.Parse(cfg.ProxyURL)
		if parseErr != nil {
			t.Fatal("invalid proxy URL")
		}
		transport.Proxy = http.ProxyURL(proxyURL)
	}
	client := &http.Client{Transport: transport, Timeout: 120 * time.Second}
	for _, provider := range cfg.Providers {
		for _, modelName := range provider.Models {
			t.Run(provider.Name+"/"+modelName, func(t *testing.T) {
				isolated := *cfg
				isolated.Providers = []config.ProviderConfig{provider}
				isolated.ActiveProviders = []string{provider.Name}
				registry := adapter.NewRegistry()
				handler := NewServer(&isolated, router.NewRouter(&isolated, client, nil, registry), nil, client, registry, "").Routes()
				invoke := func(t *testing.T, input interface{}, stream bool, tools bool) model.ResponsesResponse {
					t.Helper()
					payload := map[string]interface{}{"model": modelName, "input": input, "stream": stream, "max_output_tokens": 4096}
					if tools {
						payload["tools"] = []interface{}{map[string]interface{}{"type": "function", "name": "lookup_code", "description": "Return the secret code for the supplied key.", "parameters": map[string]interface{}{"type": "object", "properties": map[string]interface{}{"key": map[string]string{"type": "string"}}, "required": []string{"key"}}}}
					}
					body, marshalErr := json.Marshal(payload)
					if marshalErr != nil {
						t.Fatal(marshalErr)
					}
					request := httptest.NewRequest("POST", "/v1/responses", strings.NewReader(string(body)))
					request.Header.Set("Authorization", "Bearer "+cfg.APIKey)
					recorder := httptest.NewRecorder()
					handler.ServeHTTP(recorder, request)
					var response model.ResponsesResponse
					if recorder.Code != http.StatusOK {
						t.Fatalf("HTTP %d (response body omitted)", recorder.Code)
					}
					if !stream {
						if decodeErr := json.Unmarshal(recorder.Body.Bytes(), &response); decodeErr != nil {
							t.Fatal(decodeErr)
						}
					} else {
						completed := 0
						sequence := 0
						for _, line := range strings.Split(recorder.Body.String(), "\n") {
							if !strings.HasPrefix(line, "data: ") {
								continue
							}
							var event struct {
								Type     string                  `json:"type"`
								Sequence int                     `json:"sequence_number"`
								Response model.ResponsesResponse `json:"response"`
							}
							if decodeErr := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &event); decodeErr != nil {
								t.Fatal(decodeErr)
							}
							if event.Sequence != sequence {
								t.Fatal("noncontiguous event sequence")
							}
							sequence++
							if event.Type == "response.failed" {
								t.Fatal("upstream failed; inspect redacted request logs")
							}
							if event.Type == "response.completed" {
								completed++
								response = event.Response
							}
						}
						if completed != 1 {
							t.Fatalf("completed events: %d", completed)
						}
					}
					if response.Status != "completed" || len(response.Output) == 0 {
						t.Fatal("missing completed output")
					}
					return response
				}
				for _, stream := range []bool{false, true} {
					t.Run(fmt.Sprintf("stream=%v", stream), func(t *testing.T) {
						plain := invoke(t, "Reply exactly OK.", stream, false)
						if len(plain.Output[0].Content) == 0 || strings.TrimSpace(plain.Output[0].Content[0].Text) == "" {
							t.Fatal("empty answer")
						}
						history := []interface{}{map[string]interface{}{"role": "user", "content": "Call lookup_code with key alpha, then repeat its returned secret code. Do not guess."}}
						first := invoke(t, history, stream, true)
						calls := 0
						for _, item := range first.Output {
							history = append(history, item)
						}
						for _, item := range first.Output {
							if item.Type != "function_call" {
								continue
							}
							calls++
							if item.CallID == "" || item.Name != "lookup_code" || !json.Valid([]byte(item.Arguments)) {
								t.Fatal("invalid tool call")
							}
							history = append(history, map[string]interface{}{"type": "function_call_output", "call_id": item.CallID, "output": "CODE-73921"})
						}
						if calls == 0 {
							t.Fatal("model did not call requested tool")
						}
						second := invoke(t, history, stream, true)
						encoded, _ := json.Marshal(second.Output)
						if !strings.Contains(string(encoded), "CODE-73921") {
							t.Fatal("tool result missing from final answer")
						}
					})
				}
			})
		}
	}
}
