package model

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

type CodexRequest struct {
	MaxTokens           int             `json:"max_tokens,omitempty"`
	MaxCompletionTokens int             `json:"max_completion_tokens,omitempty"`
	MaxOutputTokens     int             `json:"max_output_tokens,omitempty"`
	TopP            *float64        `json:"top_p,omitempty"`
	ToolChoice      json.RawMessage `json:"tool_choice,omitempty"`
	Reasoning       json.RawMessage `json:"reasoning,omitempty"`
	ReasoningEffort string          `json:"reasoning_effort,omitempty"`
	ResponseFormat  json.RawMessage `json:"response_format,omitempty"`
	Text            json.RawMessage `json:"text,omitempty"`
	Stop            json.RawMessage `json:"stop,omitempty"`
	StopSequences   []string        `json:"stop_sequences,omitempty"`
	Client          string          `json:"client,omitempty"`
	SessionID       string          `json:"-"`
	SubagentID      string          `json:"-"`
	TargetProvider  string          `json:"target_provider,omitempty"`
	Provider        string          `json:"provider,omitempty"`
	NoFallback      bool            `json:"no_fallback,omitempty"`

	Instructions string          `json:"instructions,omitempty"`
	Model        string          `json:"model"`
	Input        json.RawMessage `json:"input"`
	Messages     []ChatMessage   `json:"messages"`
	Tools        []OpenAITool    `json:"tools,omitempty"`
	Temperature  *float64        `json:"temperature,omitempty"`
	Stream       bool            `json:"stream,omitempty"`
}

type ChatMessage struct {
	Parts      []map[string]interface{} `json:"-"`
	Role       string                   `json:"role"`
	Content    string                   `json:"content"`
	ToolCalls  []OpenAIToolCall         `json:"tool_calls,omitempty"`
	ToolCallID string                   `json:"tool_call_id,omitempty"`
}

func (m *ChatMessage) UnmarshalJSON(data []byte) error {
	type rawMessage struct {
		Role       string           `json:"role"`
		Content    json.RawMessage  `json:"content"`
		ToolCalls  []OpenAIToolCall `json:"tool_calls,omitempty"`
		ToolCallID string           `json:"tool_call_id,omitempty"`
	}
	var raw rawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	m.Role = raw.Role
	m.ToolCalls = raw.ToolCalls
	m.ToolCallID = raw.ToolCallID

	if len(raw.Content) > 0 {
		var s string
		if err := json.Unmarshal(raw.Content, &s); err == nil {
			m.Content = s
		} else {
			var arr []map[string]interface{}
			if err := json.Unmarshal(raw.Content, &arr); err == nil {
				m.Parts = arr
				var parts []string
				for _, part := range arr {
					if t, ok := part["text"].(string); ok {
						parts = append(parts, t)
					} else if t, ok := part["input_text"].(string); ok {
						parts = append(parts, t)
					}
				}
				m.Content = strings.Join(parts, "\n")
			} else {
				m.Content = string(raw.Content)
			}
		}
	}
	return nil
}

type OpenAICustomToolFormat struct {
	Type       string `json:"type,omitempty"`
	Syntax     string `json:"syntax,omitempty"`
	Definition string `json:"definition,omitempty"`
}

type OpenAITool struct {
	Type     string                  `json:"type"`
	Function OpenAIFunction          `json:"function"`
	Format   *OpenAICustomToolFormat `json:"format,omitempty"`
}

func (t OpenAITool) SynthesizedCustomParameters() map[string]interface{} {
	desc := "Raw text input for this custom tool."
	if t.Format != nil && strings.TrimSpace(t.Format.Definition) != "" {
		syntax := strings.TrimSpace(t.Format.Syntax)
		if syntax != "" {
			desc = fmt.Sprintf("Raw text input formatted according to %s grammar:\n%s", syntax, t.Format.Definition)
		} else {
			desc = fmt.Sprintf("Raw text input formatted according to grammar:\n%s", t.Format.Definition)
		}
	}
	return map[string]interface{}{
		"type": "object",
		"properties": map[string]interface{}{
			"input": map[string]interface{}{
				"type":        "string",
				"description": desc,
			},
		},
		"required": []string{"input"},
	}
}

// UnmarshalJSON accepts nested OpenAI Chat tool definitions and flat Responses/Codex function or custom tools.
func (t *OpenAITool) UnmarshalJSON(data []byte) error {
	type rawTool struct {
		Type        string                  `json:"type"`
		Name        string                  `json:"name"`
		Description string                  `json:"description"`
		Parameters  map[string]interface{}  `json:"parameters"`
		InputSchema map[string]interface{}  `json:"input_schema"`
		Format      *OpenAICustomToolFormat `json:"format"`
		Function    *OpenAIFunction         `json:"function"`
	}
	var raw rawTool
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	t.Type = raw.Type
	if t.Type == "" {
		t.Type = "function"
	}
	t.Format = raw.Format

	if raw.Function != nil && raw.Function.Name != "" {
		t.Function = *raw.Function
	} else {
		params := raw.Parameters
		if params == nil {
			params = raw.InputSchema
		}
		t.Function = OpenAIFunction{
			Name:        raw.Name,
			Description: raw.Description,
			Parameters:  params,
		}
	}
	return nil
}

func (t OpenAITool) MarshalJSON() ([]byte, error) {
	return json.Marshal(map[string]interface{}{
		"type": "function",
		"function": map[string]interface{}{
			"name":        t.Function.Name,
			"description": t.Function.Description,
			"parameters":  t.Function.Parameters,
		},
	})
}

type OpenAIFunction struct {
	Name        string                 `json:"name"`
	Description string                 `json:"description,omitempty"`
	Parameters  map[string]interface{} `json:"parameters,omitempty"`
}

type OpenAIToolCall struct {
	Index        int                    `json:"index"`
	ID           string                 `json:"id"`
	Type         string                 `json:"type"`
	Function     OpenAIFunctionCallDesc `json:"function"`
	ExtraContent map[string]interface{} `json:"extra_content,omitempty"`
}

type OpenAIFunctionCallDesc struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type ResponsesResponse struct {
	ID                string             `json:"id"`
	Object            string             `json:"object"`
	CreatedAt         int64              `json:"created_at"`
	Model             string             `json:"model"`
	Status            string             `json:"status"`
	IncompleteDetails *IncompleteDetails `json:"incomplete_details,omitempty"`
	Output            []ResponseOutput   `json:"output"`
	Usage             ResponseUsage      `json:"usage"`
}

type IncompleteDetails struct {
	Reason string `json:"reason"`
}

type ResponseOutput struct {
	CallID    string          `json:"call_id,omitempty"`
	ID        string          `json:"id"`
	Type      string          `json:"type"`
	Role      string          `json:"role,omitempty"`
	Status    string          `json:"status,omitempty"`
	Content   []OutputContent `json:"content,omitempty"`
	Summary   []OutputContent `json:"summary,omitempty"`
	Name      string          `json:"name,omitempty"`
	Arguments string          `json:"arguments,omitempty"`
	Input     string          `json:"input,omitempty"`
}

type OutputContent struct {
	Type        string         `json:"type"`
	Text        string         `json:"text"`
	Annotations *[]interface{} `json:"annotations,omitempty"`
}

type ResponseUsage struct {
	InputTokens        int                 `json:"input_tokens"`
	OutputTokens       int                 `json:"output_tokens"`
	TotalTokens        int                 `json:"total_tokens"`
	InputTokenDetails  *InputTokenDetails  `json:"input_tokens_details,omitempty"`
	OutputTokenDetails *OutputTokenDetails `json:"output_tokens_details,omitempty"`
}

type OutputTokenDetails struct {
	ReasoningTokens int `json:"reasoning_tokens"`
}

type InputTokenDetails struct {
	CachedTokens int `json:"cached_tokens"`
}

type ModelResult struct {
	Text            string
	ReasoningText   string
	ToolCalls       []OpenAIToolCall
	InputTokens     int
	OutputTokens    int
	CachedTokens    int
	ReasoningTokens int
	CacheHit        bool
	FinishReason    string
	ProviderUsed    string
	ExecutedModel   string
	FailoverUsed    bool
}

type StreamChunk struct {
	Text            string
	ReasoningText   string
	ToolCalls       []OpenAIToolCall
	InputTokens     int
	OutputTokens    int
	CachedTokens    int
	ReasoningTokens int
	FinishReason    string
	ProviderUsed    string
}

type GeminiRequest struct {
	ToolConfig        map[string]interface{} `json:"toolConfig,omitempty"`
	GenerationConfig  map[string]interface{} `json:"generationConfig,omitempty"`
	SystemInstruction *GeminiContent         `json:"systemInstruction,omitempty"`
	Contents          []GeminiContent        `json:"contents"`
	Tools             []GeminiTool           `json:"tools,omitempty"`
}

type GeminiContent struct {
	Role  string       `json:"role,omitempty"`
	Parts []GeminiPart `json:"parts"`
}

type GeminiPart struct {
	Thought          bool                    `json:"thought,omitempty"`
	ThoughtSignature string                  `json:"thoughtSignature,omitempty"`
	InlineData       map[string]string       `json:"inlineData,omitempty"`
	FileData         map[string]string       `json:"fileData,omitempty"`
	Text             string                  `json:"text,omitempty"`
	FunctionCall     *GeminiFunctionCall     `json:"functionCall,omitempty"`
	FunctionResponse *GeminiFunctionResponse `json:"functionResponse,omitempty"`
}

type GeminiGoogleSearch struct{}

type GeminiTool struct {
	FunctionDeclarations []OpenAIFunction    `json:"functionDeclarations,omitempty"`
	GoogleSearch         *GeminiGoogleSearch `json:"googleSearch,omitempty"`
}

func (t GeminiTool) MarshalJSON() ([]byte, error) {
	m := make(map[string]interface{})
	if len(t.FunctionDeclarations) > 0 {
		m["functionDeclarations"] = t.FunctionDeclarations
	}
	if t.GoogleSearch != nil {
		m["googleSearch"] = map[string]interface{}{}
	}
	return json.Marshal(m)
}

type GeminiFunctionCall struct {
	ID   string                 `json:"id,omitempty"`
	Name string                 `json:"name"`
	Args map[string]interface{} `json:"args"`
}

type GeminiFunctionResponse struct {
	ID       string                 `json:"id,omitempty"`
	Name     string                 `json:"name"`
	Response map[string]interface{} `json:"response"`
}

type GeminiResponse struct {
	PromptFeedback *struct {
		BlockReason string `json:"blockReason"`
	} `json:"promptFeedback,omitempty"`
	Candidates []struct {
		FinishReason string `json:"finishReason"`
		Content      struct {
			Role  string       `json:"role"`
			Parts []GeminiPart `json:"parts"`
		} `json:"content"`
	} `json:"candidates"`
	UsageMetadata struct {
		PromptTokenCount        int `json:"promptTokenCount"`
		CandidatesTokenCount    int `json:"candidatesTokenCount"`
		TotalTokenCount         int `json:"totalTokenCount"`
		CachedContentTokenCount int `json:"cachedContentTokenCount"`
		ThoughtsTokenCount      int `json:"thoughtsTokenCount"`
		CandidatesTokensDetails []struct {
			Modality   string `json:"modality"`
			TokenCount int    `json:"tokenCount"`
		} `json:"candidatesTokensDetails"`
	} `json:"usageMetadata"`
}

type AttemptRecord struct {
	Ordinal      int    `json:"ordinal"`
	Provider     string `json:"provider"`
	Model        string `json:"model"`
	Outcome      string `json:"outcome"`
	StatusCode   int    `json:"status_code,omitempty"`
	DurationMs   int64  `json:"duration_ms"`
	ErrorSummary string `json:"error_summary,omitempty"`
}

type RequestMetric struct {
	ID                  int64           `json:"id"`
	Timestamp           time.Time       `json:"timestamp"`
	Date                string          `json:"date"`
	Hour                string          `json:"hour"`
	Client              string          `json:"client"`
	RequestedModel      string          `json:"requested_model"`
	Provider            string          `json:"provider"`
	Model               string          `json:"model"`
	PromptTokens        int             `json:"prompt_tokens"`
	UncachedInputTokens int             `json:"uncached_input_tokens"`
	CompletionTokens    int             `json:"completion_tokens"`
	ReasoningTokens     int             `json:"reasoning_tokens"`
	TotalTokens         int             `json:"total_tokens"`
	CachedTokens        int             `json:"cached_tokens"`
	CacheHit            bool            `json:"cache_hit"`
	DurationMs          int64           `json:"duration_ms"`
	TTFTMs              int64           `json:"ttft_ms,omitempty"`
	OutputTPS           float64         `json:"output_tps,omitempty"`
	StatusCode          int             `json:"status_code,omitempty"`
	Source              string          `json:"source,omitempty"` // "gateway" | "session_log"
	Success             bool            `json:"success"`
	ErrorMsg            string          `json:"error_msg,omitempty"`
	Attempts            []AttemptRecord `json:"attempts,omitempty"`
}

type LogsQueryResult struct {
	Total    int             `json:"total"`
	Page     int             `json:"page"`
	PageSize int             `json:"page_size"`
	Items    []RequestMetric `json:"items"`
	Clients  []string        `json:"clients"`
}

type UsageSummary struct {
	TotalRequests       int     `json:"total_requests"`
	SuccessRequests     int     `json:"success_requests"`
	SuccessRate         float64 `json:"success_rate"`
	TotalTokens         int     `json:"total_tokens"`
	PromptTokens        int     `json:"prompt_tokens"`
	UncachedInputTokens int     `json:"uncached_input_tokens"`
	CompletionTokens    int     `json:"completion_tokens"`
	CachedTokens        int     `json:"cached_tokens"`
	ReasoningTokens     int     `json:"reasoning_tokens"`
	CacheHitRate        float64 `json:"cache_hit_rate"`
	AvgTPS              float64 `json:"avg_tps"`
	AvgTTFTMs           int64   `json:"avg_ttft_ms"`
}

type UsageSeriesPoint struct {
	Label           string  `json:"label"`
	Requests        int     `json:"requests"`
	SuccessRequests int     `json:"success_requests"`
	SuccessRate     float64 `json:"success_rate"`
	Tokens          int     `json:"tokens"`
	PromptTokens    int     `json:"prompt_tokens"`
	CachedTokens    int     `json:"cached_tokens"`
	CacheHitRate    float64 `json:"cache_hit_rate"`
}

type ClientUsageStat struct {
	Client          string  `json:"client"`
	Requests        int     `json:"requests"`
	SuccessRequests int     `json:"success_requests"`
	SuccessRate     float64 `json:"success_rate"`
	TotalTokens     int     `json:"total_tokens"`
	PromptTokens    int     `json:"prompt_tokens"`
	CachedTokens    int     `json:"cached_tokens"`
	CacheHitRate    float64 `json:"cache_hit_rate"`
	AvgTPS          float64 `json:"avg_tps"`
	AvgTTFTMs       int64   `json:"avg_ttft_ms"`
}

type ProviderUsageStat struct {
	Provider        string  `json:"provider"`
	Requests        int     `json:"requests"`
	SuccessRequests int     `json:"success_requests"`
	SuccessRate     float64 `json:"success_rate"`
	TotalTokens     int     `json:"total_tokens"`
	PromptTokens    int     `json:"prompt_tokens"`
	CachedTokens    int     `json:"cached_tokens"`
	CacheHitRate    float64 `json:"cache_hit_rate"`
	AvgTPS          float64 `json:"avg_tps"`
	AvgTTFTMs       int64   `json:"avg_ttft_ms"`
}

type ModelUsageStat struct {
	Model           string  `json:"model"`
	Requests        int     `json:"requests"`
	SuccessRequests int     `json:"success_requests"`
	SuccessRate     float64 `json:"success_rate"`
	TotalTokens     int     `json:"total_tokens"`
	PromptTokens    int     `json:"prompt_tokens"`
	CachedTokens    int     `json:"cached_tokens"`
	CacheHitRate    float64 `json:"cache_hit_rate"`
	AvgTPS          float64 `json:"avg_tps"`
	AvgTTFTMs       int64   `json:"avg_ttft_ms"`
}

type LogsAnalyticsFilters struct {
	Clients     []string `json:"clients"`
	Providers   []string `json:"providers"`
	Models      []string `json:"models"`
	StatusCodes []int    `json:"status_codes"`
}

type LogsAnalyticsResult struct {
	Summary    UsageSummary         `json:"summary"`
	Series     []UsageSeriesPoint   `json:"series"`
	Clients    []ClientUsageStat    `json:"clients"`
	Providers  []ProviderUsageStat  `json:"providers"`
	Models     []ModelUsageStat     `json:"models"`
	Filters    LogsAnalyticsFilters `json:"filters"`
	LastSyncAt int64                `json:"last_sync_at"`
}

type SessionSyncResult struct {
	Imported     int            `json:"imported"`
	Skipped      int            `json:"skipped"`
	ScannedFiles int            `json:"scanned_files"`
	LastSyncAt   int64          `json:"last_sync_at"`
	ByClient     map[string]int `json:"by_client,omitempty"`
}

type AgentInfo struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	ConfigPath      string `json:"config_path"`
	Status          string `json:"status"`           // "configured", "unconfigured", "not_installed"
	IntegrationMode string `json:"integration_mode"` // "proxy" | "config_only"
	SupportsProxy   bool   `json:"supports_proxy"`
	ActiveMode      string `json:"active_mode,omitempty"`     // "gateway" | "direct_provider" | "config_only" | "none"
	ActiveProvider  string `json:"active_provider,omitempty"` // active provider name in direct_provider mode
	ActiveModel     string `json:"active_model,omitempty"`
	ActiveBaseURL   string `json:"active_base_url,omitempty"`
	AuthConfigured  bool   `json:"auth_configured,omitempty"`
	AuthMode        string `json:"auth_mode,omitempty"` // e.g. "gemini-api-key", "oauth-personal", "vertex-ai"
	MaskedAPIKey    string `json:"masked_api_key,omitempty"`
	BackupExists    bool   `json:"backup_exists"`
	CliInstalled    bool   `json:"cli_installed"`
	CliPath         string `json:"cli_path,omitempty"`
	RunningSessions int    `json:"running_sessions,omitempty"`
	HostOS          string `json:"host_os,omitempty"` // "darwin" | "windows" | "linux"
	InstallCommand  string `json:"install_command,omitempty"`
	InstallAlt      string `json:"install_alt,omitempty"`
	InstallURL      string `json:"install_url,omitempty"`
}

type DailySummary struct {
	Date         string         `json:"date"`
	TotalCalls   int            `json:"total_calls"`
	SuccessCalls int            `json:"success_calls"`
	SuccessRate  float64        `json:"success_rate"`
	InputTokens  int            `json:"input_tokens"`
	OutputTokens int            `json:"output_tokens"`
	CachedTokens int            `json:"cached_tokens"`
	CacheHits    int            `json:"cache_hits"`
	CacheHitRate float64        `json:"cache_hit_rate"`
	TotalTokens  int            `json:"total_tokens"`
	AvgLatencyMs int64          `json:"avg_latency_ms"`
	ByProvider   map[string]int `json:"by_provider"`
}

type HourlyPoint struct {
	Hour         string `json:"hour"`
	TotalCalls   int    `json:"total_calls"`
	TotalTokens  int    `json:"total_tokens"`
	CachedTokens int    `json:"cached_tokens"`
	AvgLatencyMs int64  `json:"avg_latency_ms"`
}

type ProviderHealth struct {
	Name         string   `json:"name"`
	Type         string   `json:"type"`
	Active       bool     `json:"active"`
	Status       string   `json:"status"`
	TotalCalls   int      `json:"total_calls"`
	SuccessCalls int      `json:"success_calls"`
	SuccessRate  float64  `json:"success_rate"`
	CachedTokens int      `json:"cached_tokens"`
	CacheHits    int      `json:"cache_hits"`
	CacheHitRate float64  `json:"cache_hit_rate"`
	AvgLatencyMs int64    `json:"avg_latency_ms"`
	LastLatency  int64    `json:"last_latency_ms"`
	LastCheck    string   `json:"last_check"`
	LastError    string   `json:"last_error,omitempty"`
	Models       []string `json:"models"`
}

type ChartPoint struct {
	PromptTokens int `json:"prompt_tokens"`
	FailedCalls int `json:"failed_calls"`
	DurationSumMs int64 `json:"duration_sum_ms"`
	TimedCalls int `json:"timed_calls"`
	Label        string         `json:"label"`
	TotalCalls   int            `json:"total_calls"`
	TotalTokens  int            `json:"total_tokens"`
	CachedTokens int            `json:"cached_tokens"`
	AvgLatencyMs int64          `json:"avg_latency_ms"`
	ByProvider   map[string]int `json:"by_provider"`
	ByModel      map[string]int `json:"by_model"`
}

type ChartData struct {
	Range        string       `json:"range"`
	Points       []ChartPoint `json:"points"`
	AllProviders []string     `json:"all_providers"`
	AllModels    []string     `json:"all_models"`
}

type SetupActivity struct {
	PlaygroundSucceeded bool `json:"playground_succeeded"`
	ClientSucceeded     bool `json:"client_succeeded"`
}

type DashboardData struct {
	PromptTokensToday int `json:"prompt_tokens_today"`
	GatewayRequests int `json:"gateway_requests"`
	SetupActivity *SetupActivity `json:"setup_activity,omitempty"`
	TotalRequests   int              `json:"total_requests"`
	TotalTokens     int              `json:"total_tokens"`
	RequestsToday     int              `json:"requests_today"`
	TokensToday       int              `json:"tokens_today"`
	CachedTokensToday int              `json:"cached_tokens_today"`
	CachedTokens      int              `json:"cached_tokens"`
	ReasoningTokens int              `json:"reasoning_tokens"`
	CacheHits       int              `json:"cache_hits"`
	CacheHitRate  float64          `json:"cache_hit_rate"`
	AvgLatencyMs  int64            `json:"avg_latency_ms"`
	SuccessRate   float64          `json:"success_rate"`
	Providers     []ProviderHealth `json:"providers"`
	DailyStats    []DailySummary   `json:"daily_stats"`
	HourlyStats   []HourlyPoint    `json:"hourly_stats"`
	Chart         ChartData        `json:"chart"`
	RecentLogs    []RequestMetric  `json:"recent_logs"`
}

func (m ChatMessage) MarshalJSON() ([]byte, error) {
	type alias ChatMessage
	if len(m.Parts) == 0 || m.Role == "tool" {
		return json.Marshal(alias(m))
	}
	if m.Role == "assistant" || m.Role == "system" || m.Role == "developer" {
		allText := true
		for _, p := range m.Parts {
			pt, _ := p["type"].(string)
			if pt != "text" && pt != "input_text" && pt != "output_text" {
				allText = false
				break
			}
		}
		if allText {
			return json.Marshal(alias(m))
		}
	}
	parts := make([]map[string]interface{}, 0, len(m.Parts))
	for _, p := range m.Parts {
		pType, _ := p["type"].(string)
		switch pType {
		case "input_text", "output_text", "text":
			textVal := ""
			if t, ok := p["text"].(string); ok {
				textVal = t
			} else if t, ok := p["input_text"].(string); ok {
				textVal = t
			}
			parts = append(parts, map[string]interface{}{"type": "text", "text": textVal})
		case "input_image", "image_url":
			var urlStr string
			if u, ok := p["image_url"].(string); ok {
				urlStr = u
			} else if uMap, ok := p["image_url"].(map[string]interface{}); ok {
				urlStr, _ = uMap["url"].(string)
			} else if u, ok := p["url"].(string); ok {
				urlStr = u
			}
			parts = append(parts, map[string]interface{}{
				"type": "image_url",
				"image_url": map[string]interface{}{
					"url": urlStr,
				},
			})
		case "input_file":
			filename, _ := p["filename"].(string)
			fileDataStr, _ := p["file_data"].(string)
			fileID, _ := p["file_id"].(string)
			fileURL, _ := p["file_url"].(string)
			if fMap, ok := p["file"].(map[string]interface{}); ok {
				if filename == "" {
					filename, _ = fMap["filename"].(string)
				}
				if fileDataStr == "" {
					fileDataStr, _ = fMap["file_data"].(string)
				}
				if fileID == "" {
					fileID, _ = fMap["file_id"].(string)
				}
				if fileURL == "" {
					fileURL, _ = fMap["file_url"].(string)
				}
			}
			if filename == "" {
				filename = "attachment"
			}
			if strings.HasPrefix(fileDataStr, "data:image/") {
				parts = append(parts, map[string]interface{}{
					"type":      "image_url",
					"image_url": map[string]interface{}{"url": fileDataStr},
				})
			} else if fileDataStr != "" {
				if !strings.HasPrefix(fileDataStr, "data:") && !strings.HasPrefix(fileDataStr, "http://") && !strings.HasPrefix(fileDataStr, "https://") {
					fileDataStr = "data:application/octet-stream;base64," + fileDataStr
				}
				if strings.HasPrefix(fileDataStr, "data:") {
					parts = append(parts, map[string]interface{}{
						"type": "file",
						"file": map[string]interface{}{
							"filename":  filename,
							"file_data": fileDataStr,
						},
					})
				} else {
					parts = append(parts, map[string]interface{}{
						"type": "text",
						"text": fmt.Sprintf("[Attached File: %s]", fileDataStr),
					})
				}
			} else if fileID != "" {
				parts = append(parts, map[string]interface{}{
					"type": "file",
					"file": map[string]interface{}{"file_id": fileID},
				})
			} else if strings.HasPrefix(fileURL, "data:") {
				parts = append(parts, map[string]interface{}{
					"type": "file",
					"file": map[string]interface{}{
						"filename":  filename,
						"file_data": fileURL,
					},
				})
			} else if fileURL != "" {
				parts = append(parts, map[string]interface{}{
					"type": "text",
					"text": fmt.Sprintf("[Attached File: %s]", fileURL),
				})
			}
		default:
			parts = append(parts, p)
		}
	}
	return json.Marshal(struct {
		alias
		Content interface{} `json:"content"`
	}{alias(m), parts})
}

// Tool call indices belong to streaming deltas, not persisted messages.
func (t OpenAIToolCall) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		ID           string                 `json:"id"`
		Type         string                 `json:"type"`
		Function     OpenAIFunctionCallDesc `json:"function"`
		ExtraContent map[string]interface{} `json:"extra_content,omitempty"`
	}{t.ID, t.Type, t.Function, t.ExtraContent})
}
