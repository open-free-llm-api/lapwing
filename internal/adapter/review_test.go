package adapter

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/model"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type reviewTransport func(*http.Request) (*http.Response, error)

func (f reviewTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestStreamRejectsTruncatedToolArguments(t *testing.T) {
	body := `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","function":{"name":"read","arguments":"{"}}]},"finish_reason":"length"}]}` + "\n\ndata: [DONE]\n\n"
	client := &http.Client{Transport: reviewTransport(func(request *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
	})}
	emitted := false
	_, err := (&OpenAICompatibleAdapter{}).ExecuteStream(context.Background(), client, config.ProviderConfig{}, "test", model.CodexRequest{}, func(chunk model.StreamChunk) error {
		emitted = emitted || len(chunk.ToolCalls) > 0
		return nil
	})
	if err == nil || emitted {
		t.Fatalf("truncated tool accepted: err=%v emitted=%v", err, emitted)
	}
}
func TestReviewUpstreamStreamError(t *testing.T) {
	client := &http.Client{Transport: reviewTransport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("data: {\"error\":{\"message\":\"provider failed\"}}\n\ndata: [DONE]\n\n")), Header: make(http.Header)}, nil
	})}
	_, err := (&OpenAICompatibleAdapter{}).ExecuteStream(context.Background(), client, config.ProviderConfig{}, "test", model.CodexRequest{}, nil)
	if err == nil {
		t.Fatal("upstream error silently reported as success")
	}
}
func TestReviewStreamToolFragments(t *testing.T) {
	body := `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"read","arguments":"{"}}]}}]}` + "\n\n" + `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"}"}}]}}]}` + "\n\ndata: [DONE]\n\n"
	client := &http.Client{Transport: reviewTransport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
	})}
	res, err := (&OpenAICompatibleAdapter{}).ExecuteStream(context.Background(), client, config.ProviderConfig{}, "test", model.CodexRequest{}, nil)
	if err != nil || len(res.ToolCalls) != 1 || res.ToolCalls[0].Function.Arguments != "{}" {
		t.Fatalf("fragment merge: %+v %v", res, err)
	}
}

func TestReasoningNotUsedAsAnswer(t *testing.T) {
	client := &http.Client{Transport: reviewTransport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"choices":[{"message":{"content":null,"reasoning_content":"internal reasoning"}}]}`)), Header: make(http.Header)}, nil
	})}
	res, err := (&OpenAICompatibleAdapter{}).Execute(context.Background(), client, config.ProviderConfig{}, "test", model.CodexRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != "" {
		t.Fatalf("reasoning returned as answer: %q", res.Text)
	}
	if res.ReasoningText != "internal reasoning" {
		t.Fatalf("expected reasoning captured, got: %q", res.ReasoningText)
	}
}

func TestBuildGeminiRequest_NoEmptyPartsAndAlternatingRoles(t *testing.T) {
	req := model.CodexRequest{
		Messages: []model.ChatMessage{
			{Role: "user", Content: "hello"},
			{
				Role:    "assistant",
				Content: "",
				ToolCalls: []model.OpenAIToolCall{
					{
						ID:   "call_123",
						Type: "function",
						Function: model.OpenAIFunctionCallDesc{
							Name:      "read_file",
							Arguments: `{"path":"foo.txt"}`,
						},
					},
				},
			},
			{
				Role:       "tool",
				ToolCallID: "call_123",
				Content:    "file contents",
			},
			{
				Role: "user",
				Parts: []map[string]interface{}{
					{"type": "text", "text": ""},
					{"type": "text", "text": "   "},
				},
			},
			{
				Role:    "user",
				Content: "what next?",
			},
		},
	}

	geminiReq := BuildGeminiRequest(req)

	if len(geminiReq.Contents) == 0 {
		t.Fatal("geminiReq contents is empty")
	}

	for i, c := range geminiReq.Contents {
		if len(c.Parts) == 0 {
			t.Fatalf("content[%d] has 0 parts", i)
		}
		for j, p := range c.Parts {
			if !isValidGeminiPart(p) {
				t.Fatalf("content[%d].parts[%d] is an invalid/empty part! %+v", i, j, p)
			}
		}
		if i > 0 && geminiReq.Contents[i-1].Role == c.Role {
			t.Fatalf("content[%d] has same role %s as content[%d]", i, c.Role, i-1)
		}
	}

	if geminiReq.Contents[len(geminiReq.Contents)-1].Role != "user" {
		t.Fatalf("last turn must be user, got: %s", geminiReq.Contents[len(geminiReq.Contents)-1].Role)
	}
}

func TestGeminiStreamRequiresFinish(t *testing.T) {
	for _, body := range []string{"", "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"partial\"}]}}]}\n\n"} {
		if _, err := ParseGeminiSSEStream(strings.NewReader(body), "test", nil); err == nil {
			t.Fatal("truncated stream accepted")
		}
	}
}

func TestStreamZeroArgumentToolCallNormalizedToEmptyObject(t *testing.T) {
	for _, finishReason := range []string{"tool_calls", "function_call"} {
		body := `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_zero","type":"function","function":{"name":"list_files","arguments":""}}]},"finish_reason":"` + finishReason + `"}]}` + "\n\ndata: [DONE]\n\n"
		client := &http.Client{Transport: reviewTransport(func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
		})}
		var streamedCalls []model.OpenAIToolCall
		res, err := (&OpenAICompatibleAdapter{}).ExecuteStream(context.Background(), client, config.ProviderConfig{}, "test", model.CodexRequest{}, func(chunk model.StreamChunk) error {
			streamedCalls = append(streamedCalls, chunk.ToolCalls...)
			return nil
		})
		if err != nil {
			t.Fatalf("finish_reason=%s zero-arg tool call failed: %v", finishReason, err)
		}
		if len(res.ToolCalls) != 1 || res.ToolCalls[0].Function.Arguments != "{}" {
			t.Fatalf("finish_reason=%s expected normalized '{}', got %+v", finishReason, res.ToolCalls)
		}
		if len(streamedCalls) != 1 || streamedCalls[0].Function.Arguments != "{}" {
			t.Fatalf("finish_reason=%s expected streamed '{}', got %+v", finishReason, streamedCalls)
		}
	}
}

func TestGeminiStreamIntermediateFinishReasonUnspecifiedDoesNotDropTail(t *testing.T) {
	sse := "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"Hello \"}]},\"finishReason\":\"FINISH_REASON_UNSPECIFIED\"}]}\n\n" +
		"data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"World\"}]},\"finishReason\":\"STOP\"}]}\n\n"
	res, err := ParseGeminiSSEStream(strings.NewReader(sse), "gcp", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Text != "Hello World" {
		t.Fatalf("expected full text 'Hello World', got %q", res.Text)
	}
}

func TestOpenAICompatibleThoughtSignatureOriginIsolation(t *testing.T) {
	rememberGeminiCallWithOrigin("call_sig_origin", model.GeminiPart{
		ThoughtSignature: "sig-from-gcp",
		FunctionCall:     &model.GeminiFunctionCall{ID: "call_sig_origin", Name: "ping"},
	}, "gcp", "gemini-2.5-pro")

	var sentBody string
	client := &http.Client{Transport: reviewTransport(func(r *http.Request) (*http.Response, error) {
		b, _ := io.ReadAll(r.Body)
		sentBody = string(b)
		return &http.Response{
			StatusCode: 200,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(`{"choices":[{"message":{"content":"done"},"finish_reason":"stop"}]}`)),
		}, nil
	})}

	req := model.CodexRequest{
		Messages: []model.ChatMessage{
			{Role: "user", Content: "hi"},
			{
				Role: "assistant",
				ToolCalls: []model.OpenAIToolCall{
					{ID: "call_sig_origin", Type: "function", Function: model.OpenAIFunctionCallDesc{Name: "ping", Arguments: "{}"}},
				},
			},
			{Role: "tool", ToolCallID: "call_sig_origin", Content: "pong"},
		},
	}

	_, err := (&OpenAICompatibleAdapter{}).Execute(context.Background(), client, config.ProviderConfig{Name: "deepseek", BaseURL: "https://api.deepseek.com/v1"}, "deepseek-chat", req)
	if err != nil {
		t.Fatalf("execute on deepseek failed: %v", err)
	}
	if strings.Contains(sentBody, "thought_signature") || strings.Contains(sentBody, "sig-from-gcp") {
		t.Fatalf("leaked foreign thought_signature to deepseek: %s", sentBody)
	}

	_, err = (&OpenAICompatibleAdapter{}).Execute(context.Background(), client, config.ProviderConfig{Name: "gcp", BaseURL: "https://generativelanguage.googleapis.com/v1beta/openai"}, "gemini-2.5-pro", req)
	if err != nil {
		t.Fatalf("execute on gcp failed: %v", err)
	}
	if !strings.Contains(sentBody, "sig-from-gcp") {
		t.Fatalf("expected same-origin thought_signature to be replayed, got: %s", sentBody)
	}
}

func TestOpenAIResponsesAdapterMidStreamUntypedError(t *testing.T) {
	sse := "event: response.output_text.delta\n" +
		"data: {\"type\":\"response.output_text.delta\",\"delta\":\"partial\"}\n\n" +
		"data: {\"error\":{\"message\":\"upstream overloaded\"}}\n\n"
	client := &http.Client{Transport: reviewTransport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(sse)), Header: make(http.Header)}, nil
	})}
	_, err := (&OpenAIResponsesAdapter{}).ExecuteStream(
		context.Background(),
		client,
		config.ProviderConfig{Name: "oai", BaseURL: "https://api.openai.com/v1", APIKey: "sk-test"},
		"gpt-5",
		model.CodexRequest{Messages: []model.ChatMessage{{Role: "user", Content: "hi"}}},
		nil,
	)
	if err == nil || !strings.Contains(err.Error(), "upstream overloaded") {
		t.Fatalf("expected mid-stream untyped error to fail, got: %v", err)
	}
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("broken stream read") }
func (errReader) Close() error             { return nil }

func TestOpenAIReasoningPayloadsCleanEOFAndToolCallID(t *testing.T) {
	temp := 0.7
	chatPayload := buildOpenAIChatPayload("o3-mini", model.CodexRequest{
		Model:       "o3-mini",
		Temperature: &temp,
		MaxTokens:   100,
		Messages:    []model.ChatMessage{{Role: "user", Content: "hi"}},
	}, false)
	if _, hasTemp := chatPayload["temperature"]; hasTemp {
		t.Fatalf("reasoning model o3-mini must omit temperature: %+v", chatPayload)
	}
	if _, hasMaxTok := chatPayload["max_tokens"]; hasMaxTok {
		t.Fatalf("reasoning model o3-mini must omit max_tokens: %+v", chatPayload)
	}
	if chatPayload["max_completion_tokens"] != 100 {
		t.Fatalf("expected max_completion_tokens=100, got %+v", chatPayload)
	}

	respPayload := buildOpenAIResponsesPayload("gpt-5", model.CodexRequest{
		Model:       "gpt-5",
		Temperature: &temp,
		Client:      "model_test",
		Messages:    []model.ChatMessage{{Role: "user", Content: "ping"}},
	}, false)
	if _, hasTemp := respPayload["temperature"]; hasTemp {
		t.Fatalf("responses reasoning model gpt-5 must omit temperature: %+v", respPayload)
	}

	// Clean EOF with valid finish_reason (no [DONE]) + missing tool call ID auto-generated
	sseNoDone := `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"name":"read_file","arguments":"{\"path\":\"a.go\"}"}}]},"finish_reason":"tool_calls"}]}` + "\n\n"
	client := &http.Client{Transport: reviewTransport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(sseNoDone)), Header: make(http.Header)}, nil
	})}
	res, err := (&OpenAICompatibleAdapter{}).ExecuteStream(context.Background(), client, config.ProviderConfig{Name: "oai", BaseURL: "https://api.openai.com/v1"}, "gpt-4o", model.CodexRequest{Messages: []model.ChatMessage{{Role: "user", Content: "hi"}}}, nil)
	if err != nil {
		t.Fatalf("expected clean EOF with finish_reason=tool_calls to succeed without [DONE], got: %v", err)
	}
	if len(res.ToolCalls) != 1 || res.ToolCalls[0].ID == "" {
		t.Fatalf("expected auto-generated tool call ID, got: %+v", res.ToolCalls)
	}

	// Non-streaming adapter checks io.ReadAll error instead of discarding it
	errClient := &http.Client{Transport: reviewTransport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: errReader{}, Header: make(http.Header)}, nil
	})}
	if _, err := (&OpenAICompatibleAdapter{}).Execute(context.Background(), errClient, config.ProviderConfig{Name: "oai"}, "gpt-4o", model.CodexRequest{}); err == nil || !strings.Contains(err.Error(), "broken stream read") {
		t.Fatalf("expected read error to propagate, got: %v", err)
	}
}

func TestGCPActiveConfigCustomOfficialBaseURLAndKeyRedaction(t *testing.T) {
	gcloudDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(gcloudDir, "active_config"), []byte("work\n"), 0o600)
	_ = os.MkdirAll(filepath.Join(gcloudDir, "configurations"), 0o700)
	_ = os.WriteFile(filepath.Join(gcloudDir, "configurations", "config_default"), []byte("[core]\nproject = default-proj\n"), 0o600)
	_ = os.WriteFile(filepath.Join(gcloudDir, "configurations", "config_work"), []byte("[core]\nproject = active-work-proj\n"), 0o600)
	if proj := readGcloudDefaultProject(gcloudDir); proj != "active-work-proj" {
		t.Fatalf("expected project from active_config (active-work-proj), got %q", proj)
	}

	oauthSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"ya29.custom-base","expires_in":3600}`))
	}))
	defer oauthSrv.Close()
	withMockGCPTestEnv(t, oauthSrv.URL)

	var seenURL string
	client := &http.Client{Transport: reviewTransport(func(r *http.Request) (*http.Response, error) {
		if strings.HasPrefix(r.URL.String(), oauthSrv.URL) {
			return http.DefaultTransport.RoundTrip(r)
		}
		seenURL = r.URL.String()
		return &http.Response{
			StatusCode: 200,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(`{"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":"ok"}]}}]}`)),
		}, nil
	})}
	prov := config.ProviderConfig{
		Name:            "gcp",
		Type:            "gcp_vertex_ai",
		AuthType:        "credentials_json",
		BaseURL:         "https://europe-west4-aiplatform.googleapis.com",
		Location:        "us-central1",
		CredentialsJSON: `{"type":"authorized_user","client_id":"c","client_secret":"s","refresh_token":"r","quota_project_id":"demo-proj"}`,
	}
	if _, err := (&GCPVertexAIAdapter{}).Execute(context.Background(), client, prov, "gemini-2.5-flash", model.CodexRequest{Input: json.RawMessage(`"hi"`)}); err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	if !strings.HasPrefix(seenURL, "https://europe-west4-aiplatform.googleapis.com/") {
		t.Fatalf("expected custom official BaseURL to be respected, got %s", seenURL)
	}

	secretKey := "AIzaSySuperSecretKey12345"
	badProv := config.ProviderConfig{
		Name:    "gcp",
		Type:    "gcp_vertex_ai",
		BaseURL: "http://[::1",
		APIKey:  secretKey,
	}
	_, reqErr := (&GCPVertexAIAdapter{}).Execute(context.Background(), client, badProv, "gemini-2.5-flash", model.CodexRequest{})
	if reqErr == nil || strings.Contains(reqErr.Error(), secretKey) {
		t.Fatalf("expected redacted error on NewRequestWithContext failure, got: %v", reqErr)
	}
}
