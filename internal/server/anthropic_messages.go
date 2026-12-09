package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/open-free-llm-api/lapwing/internal/model"
	"github.com/open-free-llm-api/lapwing/internal/telemetry"
)

type anthropicMessagesRequest struct {
	Model         string             `json:"model"`
	Messages      []anthropicMessage `json:"messages"`
	System        json.RawMessage    `json:"system,omitempty"`
	MaxTokens     int                `json:"max_tokens,omitempty"`
	Stream        bool               `json:"stream,omitempty"`
	Temperature   *float64           `json:"temperature,omitempty"`
	TopP          *float64           `json:"top_p,omitempty"`
	StopSequences []string           `json:"stop_sequences,omitempty"`
	Tools         []anthropicTool    `json:"tools,omitempty"`
	ToolChoice    json.RawMessage    `json:"tool_choice,omitempty"`
	Thinking      *anthropicThinking `json:"thinking,omitempty"`
	Metadata      map[string]any     `json:"metadata,omitempty"`
}

type anthropicThinking struct {
	Type         string `json:"type"`
	BudgetTokens int    `json:"budget_tokens,omitempty"`
}

type anthropicTool struct {
	Type        string          `json:"type,omitempty"`
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"input_schema,omitempty"`
}

type anthropicMessage struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

func writeAnthropicError(w http.ResponseWriter, status int, errType, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"type": "error",
		"error": map[string]interface{}{
			"type":    errType,
			"message": message,
		},
	})
}

func extractAnthropicSystemText(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var str string
	if json.Unmarshal(raw, &str) == nil {
		return str
	}
	var blocks []map[string]interface{}
	if json.Unmarshal(raw, &blocks) == nil {
		var parts []string
		for _, b := range blocks {
			if txt, ok := b["text"].(string); ok && txt != "" {
				parts = append(parts, txt)
			}
		}
		return strings.Join(parts, "\n\n")
	}
	return ""
}

const anthropicBridgedSignature = "gateway-bridged-thinking"

func convertAnthropicBlockToMediaOrText(blk map[string]interface{}) (mediaPart map[string]interface{}, textDoc string) {
	bType, _ := blk["type"].(string)
	switch bType {
	case "image":
		if src, ok := blk["source"].(map[string]interface{}); ok {
			srcType, _ := src["type"].(string)
			if srcType == "base64" {
				mt, _ := src["media_type"].(string)
				if mt == "" {
					mt = "image/png"
				}
				data, _ := src["data"].(string)
				if data != "" {
					return map[string]interface{}{
						"type": "image_url",
						"image_url": map[string]interface{}{
							"url": fmt.Sprintf("data:%s;base64,%s", mt, data),
						},
					}, ""
				}
			} else if srcType == "url" {
				u, _ := src["url"].(string)
				if u != "" {
					return map[string]interface{}{
						"type": "image_url",
						"image_url": map[string]interface{}{
							"url": u,
						},
					}, ""
				}
			}
		}
	case "document":
		title, _ := blk["title"].(string)
		if src, ok := blk["source"].(map[string]interface{}); ok {
			srcType, _ := src["type"].(string)
			switch srcType {
			case "base64":
				mt, _ := src["media_type"].(string)
				if mt == "" {
					mt = "application/pdf"
				}
				data, _ := src["data"].(string)
				if data != "" {
					fileObj := map[string]interface{}{
						"file_data": fmt.Sprintf("data:%s;base64,%s", mt, data),
					}
					if title != "" {
						fileObj["filename"] = title
					}
					return map[string]interface{}{
						"type": "file",
						"file": fileObj,
					}, ""
				}
			case "url":
				u, _ := src["url"].(string)
				if u != "" {
					fileObj := map[string]interface{}{
						"file_url": u,
					}
					if title != "" {
						fileObj["filename"] = title
					}
					return map[string]interface{}{
						"type": "file",
						"file": fileObj,
					}, ""
				}
			case "text":
				data, _ := src["data"].(string)
				if data != "" {
					return nil, data
				}
			case "content":
				if subArr, ok := src["content"].([]interface{}); ok {
					var subTexts []string
					for _, sub := range subArr {
						if sm, ok := sub.(map[string]interface{}); ok {
							if txt, ok := sm["text"].(string); ok && txt != "" {
								subTexts = append(subTexts, txt)
							}
						}
					}
					if len(subTexts) > 0 {
						return nil, strings.Join(subTexts, "\n")
					}
				}
			}
		}
	}
	return nil, ""
}

func extractAnthropicToolResultPayload(raw interface{}) (string, []map[string]interface{}) {
	switch v := raw.(type) {
	case string:
		return v, nil
	case []interface{}:
		var texts []string
		var mediaParts []map[string]interface{}
		for _, item := range v {
			m, ok := item.(map[string]interface{})
			if !ok {
				continue
			}
			bType, _ := m["type"].(string)
			switch bType {
			case "text":
				if txt, ok := m["text"].(string); ok && txt != "" {
					texts = append(texts, txt)
				}
			case "image", "document":
				mp, td := convertAnthropicBlockToMediaOrText(m)
				if mp != nil {
					mediaParts = append(mediaParts, mp)
				}
				if td != "" {
					texts = append(texts, td)
				}
			default:
				if txt, ok := m["text"].(string); ok && txt != "" {
					texts = append(texts, txt)
				} else if b, err := json.Marshal(m); err == nil {
					texts = append(texts, string(b))
				}
			}
		}
		joined := strings.Join(texts, "\n")
		if joined == "" && len(mediaParts) > 0 {
			joined = "[Media attached in tool output]"
		}
		return joined, mediaParts
	case nil:
		return "", nil
	default:
		if b, err := json.Marshal(v); err == nil {
			return string(b), nil
		}
		return fmt.Sprintf("%v", v), nil
	}
}

func anthropicUsagePayload(totalInputTokens, outputTokens, cachedTokens int, omitZeroCache bool) map[string]interface{} {
	// Anthropic Messages defines input_tokens as uncached input only; subtract cached tokens to avoid double-counting.
	uncachedInput := totalInputTokens - cachedTokens
	if uncachedInput < 0 {
		uncachedInput = 0
	}
	u := map[string]interface{}{
		"input_tokens":  uncachedInput,
		"output_tokens": outputTokens,
	}
	if !omitZeroCache || cachedTokens > 0 {
		u["cache_read_input_tokens"] = cachedTokens
	}
	return u
}

func convertAnthropicToCodexRequest(anthReq anthropicMessagesRequest, defaultModel string) model.CodexRequest {
	targetModel := strings.TrimSpace(anthReq.Model)
	if targetModel == "" {
		targetModel = defaultModel
	}
	if targetModel == "" {
		targetModel = "gemini-3.8-flash"
	}

	var chatMsgs []model.ChatMessage
	if sysText := extractAnthropicSystemText(anthReq.System); sysText != "" {
		chatMsgs = append(chatMsgs, model.ChatMessage{
			Role:    "system",
			Content: sysText,
		})
	}

	for _, m := range anthReq.Messages {
		role := strings.TrimSpace(m.Role)
		if role == "" {
			role = "user"
		}
		if len(m.Content) == 0 || string(m.Content) == "null" {
			chatMsgs = append(chatMsgs, model.ChatMessage{Role: role, Content: ""})
			continue
		}

		var plainStr string
		if json.Unmarshal(m.Content, &plainStr) == nil {
			chatMsgs = append(chatMsgs, model.ChatMessage{Role: role, Content: plainStr})
			continue
		}

		var blocks []map[string]interface{}
		if json.Unmarshal(m.Content, &blocks) != nil {
			chatMsgs = append(chatMsgs, model.ChatMessage{Role: role, Content: string(m.Content)})
			continue
		}

		var textParts []string
		var rawParts []map[string]interface{}
		hasMedia := false
		hasThinking := false
		var toolCalls []model.OpenAIToolCall
		var toolResultMsgs []model.ChatMessage

		for _, blk := range blocks {
			bType, _ := blk["type"].(string)
			switch bType {
			case "thinking", "redacted_thinking":
				hasThinking = true
			case "text":
				txt, _ := blk["text"].(string)
				if txt != "" {
					textParts = append(textParts, txt)
					rawParts = append(rawParts, map[string]interface{}{
						"type": "text",
						"text": txt,
					})
				}
			case "image", "document":
				mp, td := convertAnthropicBlockToMediaOrText(blk)
				if mp != nil {
					hasMedia = true
					rawParts = append(rawParts, mp)
				}
				if td != "" {
					textParts = append(textParts, td)
					rawParts = append(rawParts, map[string]interface{}{
						"type": "text",
						"text": td,
					})
				}
			case "tool_use":
				id, _ := blk["id"].(string)
				if id == "" {
					id = nextResponseItemID("toolu")
				}
				name, _ := blk["name"].(string)
				argsStr := "{}"
				if inp, exists := blk["input"]; exists && inp != nil {
					if b, err := json.Marshal(inp); err == nil {
						argsStr = string(b)
					}
				}
				toolCalls = append(toolCalls, model.OpenAIToolCall{
					ID:   id,
					Type: "function",
					Function: model.OpenAIFunctionCallDesc{
						Name:      name,
						Arguments: argsStr,
					},
				})
			case "tool_result":
				callID, _ := blk["tool_use_id"].(string)
				resText, resMedia := extractAnthropicToolResultPayload(blk["content"])
				if isErr, ok := blk["is_error"].(bool); ok && isErr {
					if resText != "" {
						resText = "Error: " + resText
					} else {
						resText = "Error: tool execution failed"
					}
				}
				toolResultMsgs = append(toolResultMsgs, model.ChatMessage{
					Role:       "tool",
					ToolCallID: callID,
					Content:    resText,
					Parts:      resMedia,
				})
			}
		}

		// Emit tool_result messages immediately after the prior assistant tool_calls, before user text or media.
		if len(toolResultMsgs) > 0 {
			chatMsgs = append(chatMsgs, toolResultMsgs...)
		}

		if role == "assistant" {
			if len(textParts) > 0 || len(toolCalls) > 0 {
				chatMsgs = append(chatMsgs, model.ChatMessage{
					Role:      "assistant",
					Content:   strings.Join(textParts, "\n"),
					ToolCalls: toolCalls,
				})
			} else if hasThinking {
				// Preserve a placeholder for assistant turns interrupted during thinking so adjacent user turns do not merge.
				chatMsgs = append(chatMsgs, model.ChatMessage{
					Role:    "assistant",
					Content: "[Assistant response interrupted]",
				})
			}
		} else if len(textParts) > 0 || hasMedia || len(toolResultMsgs) == 0 {
			cm := model.ChatMessage{
				Role:    role,
				Content: strings.Join(textParts, "\n"),
			}
			if hasMedia && len(rawParts) > 0 {
				cm.Parts = rawParts
			}
			chatMsgs = append(chatMsgs, cm)
		}
	}

	var tools []model.OpenAITool
	for _, t := range anthReq.Tools {
		if strings.HasPrefix(t.Type, "web_search") || t.Name == "web_search" {
			tools = append(tools, model.OpenAITool{Type: "web_search"})
			continue
		}
		if t.Name == "" {
			continue
		}
		var params map[string]interface{}
		if len(t.InputSchema) > 0 {
			_ = json.Unmarshal(t.InputSchema, &params)
		}
		if params == nil {
			params = map[string]interface{}{"type": "object", "properties": map[string]interface{}{}}
		}
		tools = append(tools, model.OpenAITool{
			Type: "function",
			Function: model.OpenAIFunction{
				Name:        t.Name,
				Description: t.Description,
				Parameters:  params,
			},
		})
	}

	var toolChoiceRaw json.RawMessage
	if len(anthReq.ToolChoice) > 0 && string(anthReq.ToolChoice) != "null" {
		var tcMap map[string]interface{}
		if json.Unmarshal(anthReq.ToolChoice, &tcMap) == nil {
			var mapped interface{}
			switch tcMap["type"] {
			case "auto":
				mapped = "auto"
			case "any":
				mapped = "required"
			case "none":
				mapped = "none"
			case "tool":
				if name, ok := tcMap["name"].(string); ok && name != "" {
					mapped = map[string]interface{}{
						"type":     "function",
						"function": map[string]interface{}{"name": name},
					}
				}
			}
			if mapped != nil {
				if b, err := json.Marshal(mapped); err == nil {
					toolChoiceRaw = b
				}
			}
		}
	}

	reasoningEffort := ""
	if anthReq.Thinking != nil {
		switch anthReq.Thinking.Type {
		case "enabled":
			switch {
			case anthReq.Thinking.BudgetTokens <= 0:
				reasoningEffort = "medium"
			case anthReq.Thinking.BudgetTokens <= 2048:
				reasoningEffort = "low"
			case anthReq.Thinking.BudgetTokens <= 8192:
				reasoningEffort = "medium"
			default:
				reasoningEffort = "high"
			}
		case "adaptive":
			reasoningEffort = "medium"
		case "disabled":
			reasoningEffort = "none"
		}
	}

	return model.CodexRequest{
		Model:           targetModel,
		Messages:        chatMsgs,
		Tools:           tools,
		ToolChoice:      toolChoiceRaw,
		Stream:          anthReq.Stream,
		Temperature:     anthReq.Temperature,
		TopP:            anthReq.TopP,
		MaxTokens:       anthReq.MaxTokens,
		StopSequences:   anthReq.StopSequences,
		ReasoningEffort: reasoningEffort,
	}
}

func mapFinishReasonToAnthropic(finishReason string, hasTools bool) string {
	if hasTools || finishReason == "tool_calls" {
		return "tool_use"
	}
	switch finishReason {
	case "length", "max_tokens":
		return "max_tokens"
	case "content_filter":
		return "refusal"
	default:
		return "end_turn"
	}
}

func estimateTextTokens(s string) int {
	if s == "" {
		return 0
	}
	asciiBytes := 0
	nonASCIIRunes := 0
	for i := 0; i < len(s); {
		b := s[i]
		if b < utf8.RuneSelf {
			asciiBytes++
			i++
			continue
		}
		_, width := utf8.DecodeRuneInString(s[i:])
		nonASCIIRunes++
		i += width
	}
	return (asciiBytes+3)/4 + (nonASCIIRunes*3+1)/2
}

func estimateAnthropicBlockTokens(blk map[string]interface{}) int {
	bType, _ := blk["type"].(string)
	switch bType {
	case "text":
		txt, _ := blk["text"].(string)
		return estimateTextTokens(txt)
	case "thinking":
		thinking, _ := blk["thinking"].(string)
		return estimateTextTokens(thinking)
	case "redacted_thinking":
		return 32
	case "image":
		// Estimate images as a fixed vision block so large base64 payloads do not trigger premature context compaction.
		return 1600
	case "document":
		if src, ok := blk["source"].(map[string]interface{}); ok {
			srcType, _ := src["type"].(string)
			if srcType == "text" {
				data, _ := src["data"].(string)
				return estimateTextTokens(data)
			}
		}
		return 2500
	case "tool_use":
		name, _ := blk["name"].(string)
		toks := 12 + estimateTextTokens(name)
		if inp, exists := blk["input"]; exists && inp != nil {
			if b, err := json.Marshal(inp); err == nil {
				toks += estimateTextTokens(string(b))
			}
		}
		return toks
	case "tool_result":
		toks := 8
		switch c := blk["content"].(type) {
		case string:
			toks += estimateTextTokens(c)
		case []interface{}:
			for _, item := range c {
				if sub, ok := item.(map[string]interface{}); ok {
					toks += estimateAnthropicBlockTokens(sub)
				}
			}
		default:
			if c != nil {
				if b, err := json.Marshal(c); err == nil {
					toks += estimateTextTokens(string(b))
				}
			}
		}
		return toks
	default:
		if txt, ok := blk["text"].(string); ok && txt != "" {
			return estimateTextTokens(txt)
		}
		return 16
	}
}

func estimateAnthropicInputTokens(bodyBytes []byte) int {
	var anthReq anthropicMessagesRequest
	if err := json.Unmarshal(bodyBytes, &anthReq); err != nil {
		est := (len(bodyBytes) + 3) / 4
		if est < 1 {
			return 1
		}
		return est
	}

	total := 0
	if sysText := extractAnthropicSystemText(anthReq.System); sysText != "" {
		total += 4 + estimateTextTokens(sysText)
	}
	for _, msg := range anthReq.Messages {
		total += 4
		if len(msg.Content) == 0 {
			continue
		}
		var contentStr string
		if err := json.Unmarshal(msg.Content, &contentStr); err == nil {
			total += estimateTextTokens(contentStr)
			continue
		}
		var blocks []map[string]interface{}
		if err := json.Unmarshal(msg.Content, &blocks); err == nil {
			for _, blk := range blocks {
				total += estimateAnthropicBlockTokens(blk)
			}
			continue
		}
		total += estimateTextTokens(string(msg.Content))
	}
	for _, tool := range anthReq.Tools {
		total += 12 + estimateTextTokens(tool.Name) + estimateTextTokens(tool.Description)
		if len(tool.InputSchema) > 0 {
			total += estimateTextTokens(string(tool.InputSchema))
		}
	}
	if total < 1 {
		total = 1
	}
	return total
}

func (s *Server) handleAnthropicCountTokens(w http.ResponseWriter, r *http.Request) {
	if !s.authenticate(r) {
		writeAnthropicError(w, http.StatusUnauthorized, "authentication_error", "Invalid API key")
		return
	}
	if r.Method != http.MethodPost {
		writeAnthropicError(w, http.StatusMethodNotAllowed, "invalid_request_error", "Method not allowed")
		return
	}
	bodyBytes, err := readBoundedBody(w, r, MaxRequestBodyBytes)
	if err != nil {
		writeAnthropicError(w, http.StatusBadRequest, "invalid_request_error", "Failed to read or decompress request body: "+err.Error())
		return
	}
	est := estimateAnthropicInputTokens(bodyBytes)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"input_tokens": est,
	})
}

func (s *Server) handleAnthropicMessages(w http.ResponseWriter, r *http.Request) {
	if s.isPaused() {
		writeAnthropicError(w, http.StatusServiceUnavailable, "overloaded_error", "Gateway is currently paused. Resume service from dashboard.")
		return
	}
	if !s.authenticate(r) {
		writeAnthropicError(w, http.StatusUnauthorized, "authentication_error", "Invalid API key")
		return
	}
	if r.Method != http.MethodPost {
		writeAnthropicError(w, http.StatusMethodNotAllowed, "invalid_request_error", "Method not allowed")
		return
	}

	bodyBytes, err := readBoundedBody(w, r, MaxRequestBodyBytes)
	if err != nil {
		writeAnthropicError(w, http.StatusBadRequest, "invalid_request_error", "Failed to read or decompress body: "+err.Error())
		return
	}

	var anthReq anthropicMessagesRequest
	if err := json.Unmarshal(bodyBytes, &anthReq); err != nil {
		writeAnthropicError(w, http.StatusBadRequest, "invalid_request_error", "Invalid JSON: "+err.Error())
		return
	}

	cfg := s.GetConfig()
	codexReq := convertAnthropicToCodexRequest(anthReq, cfg.DefaultModel)
	codexReq.Client = detectClient(r, false)
	if codexReq.Client == "OpenAI Client" || codexReq.Client == "" {
		codexReq.Client = "Claude Code"
	}
	codexReq.SessionID, codexReq.SubagentID = extractSessionIdentity(r, anthReq.Metadata)

	if strings.EqualFold(r.Header.Get("X-No-Fallback"), "true") || strings.EqualFold(r.Header.Get("X-Test"), "true") {
		codexReq.NoFallback = true
	}
	targetProv := strings.TrimSpace(r.Header.Get("X-Target-Provider"))
	if targetProv == "" {
		targetProv = strings.TrimSpace(r.Header.Get("X-Provider"))
	}
	if targetProv == "" {
		targetProv = strings.TrimSpace(r.Header.Get("X-Gateway-Provider"))
	}
	if targetProv != "" && !strings.EqualFold(targetProv, "auto") {
		codexReq.TargetProvider = targetProv
	}

	if anthReq.Stream {
		s.handleAnthropicStream(w, r, codexReq, anthReq.Model)
		return
	}

	res, err := s.executeLLMWithTelemetry(r.Context(), telemetry.ProtocolAnthropicMessages, codexReq)
	if err != nil {
		statusCode, errType, _ := classifyUpstreamError(err)
		writeAnthropicError(w, statusCode, errType, err.Error())
		return
	}

	if res.ProviderUsed != "" {
		w.Header().Set("X-Provider", res.ProviderUsed)
		w.Header().Set("X-Gateway-Upstream", res.ProviderUsed)
	}

	var contentBlocks []map[string]interface{}
	if res.ReasoningText != "" {
		contentBlocks = append(contentBlocks, map[string]interface{}{
			"type":      "thinking",
			"thinking":  res.ReasoningText,
			"signature": anthropicBridgedSignature,
		})
	}
	if res.Text != "" || (len(contentBlocks) == 0 && len(res.ToolCalls) == 0) {
		contentBlocks = append(contentBlocks, map[string]interface{}{
			"type": "text",
			"text": res.Text,
		})
	}
	for _, tc := range res.ToolCalls {
		callID := sanitizeAnthropicToolID(tc.ID)
		var inputObj interface{} = map[string]interface{}{}
		if strings.TrimSpace(tc.Function.Arguments) != "" {
			var parsed map[string]interface{}
			if json.Unmarshal([]byte(tc.Function.Arguments), &parsed) == nil && parsed != nil {
				inputObj = parsed
			} else {
				inputObj = map[string]interface{}{"input": tc.Function.Arguments}
			}
		}
		contentBlocks = append(contentBlocks, map[string]interface{}{
			"type":  "tool_use",
			"id":    callID,
			"name":  tc.Function.Name,
			"input": inputObj,
		})
	}

	respModel := anthReq.Model
	if respModel == "" {
		respModel = codexReq.Model
	}
	stopReason := mapFinishReasonToAnthropic(res.FinishReason, len(res.ToolCalls) > 0)

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"id":            nextResponseItemID("msg"),
		"type":          "message",
		"role":          "assistant",
		"model":         respModel,
		"content":       contentBlocks,
		"stop_reason":   stopReason,
		"stop_sequence": nil,
		"usage":         anthropicUsagePayload(res.InputTokens, res.OutputTokens, res.CachedTokens, false),
	})
}

var anthropicKeepAliveInterval = 2 * time.Second

func normalizeAnthropicToolArgsJSON(rawArgs string) string {
	trimmed := strings.TrimSpace(rawArgs)
	if trimmed == "" {
		return "{}"
	}
	var parsed map[string]interface{}
	if json.Unmarshal([]byte(trimmed), &parsed) == nil && parsed != nil {
		return trimmed
	}
	wrapped, err := json.Marshal(map[string]interface{}{"input": rawArgs})
	if err != nil {
		return "{}"
	}
	return string(wrapped)
}

func (s *Server) handleAnthropicStream(w http.ResponseWriter, r *http.Request, codexReq model.CodexRequest, requestedModel string) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeAnthropicError(w, http.StatusInternalServerError, "api_error", "Streaming not supported")
		return
	}

	msgID := nextResponseItemID("msg")
	respModel := requestedModel
	if respModel == "" {
		respModel = codexReq.Model
	}

	var streamMu sync.Mutex
	sseStarted := false
	streamFinished := false
	nextBlockIdx := 0
	openBlockType := "" // "", "thinking", "text"
	openBlockIdx := -1
	hasToolCalls := false
	emittedToolIDs := make(map[string]bool)
	streamedToolCount := 0

	sendSSELocked := func(eventName string, payload interface{}) {
		b, _ := json.Marshal(payload)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", eventName, string(b))
		flusher.Flush()
	}

	ensureStartedLocked := func(provider string, initialInputTok, initialCachedTok int) {
		if sseStarted {
			return
		}
		sseStarted = true
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		w.Header().Set("X-Accel-Buffering", "no")
		if provider == "" {
			provider = codexReq.TargetProvider
		}
		if provider != "" {
			w.Header().Set("X-Provider", provider)
			w.Header().Set("X-Gateway-Upstream", provider)
		}
		usageObj := anthropicUsagePayload(initialInputTok, 0, initialCachedTok, true)
		sendSSELocked("message_start", map[string]interface{}{
			"type": "message_start",
			"message": map[string]interface{}{
				"id":            msgID,
				"type":          "message",
				"role":          "assistant",
				"model":         respModel,
				"content":       []interface{}{},
				"stop_reason":   nil,
				"stop_sequence": nil,
				"usage":         usageObj,
			},
		})
	}

	closeOpenBlockLocked := func() {
		if openBlockType == "" || openBlockIdx < 0 {
			return
		}
		if openBlockType == "thinking" {
			sendSSELocked("content_block_delta", map[string]interface{}{
				"type":  "content_block_delta",
				"index": openBlockIdx,
				"delta": map[string]interface{}{
					"type":      "signature_delta",
					"signature": anthropicBridgedSignature,
				},
			})
		}
		sendSSELocked("content_block_stop", map[string]interface{}{
			"type":  "content_block_stop",
			"index": openBlockIdx,
		})
		openBlockType = ""
		openBlockIdx = -1
	}

	openBlockLocked := func(blockType string, blockObj map[string]interface{}) int {
		if openBlockType == blockType && openBlockIdx >= 0 {
			return openBlockIdx
		}
		closeOpenBlockLocked()
		idx := nextBlockIdx
		nextBlockIdx++
		openBlockType = blockType
		openBlockIdx = idx
		sendSSELocked("content_block_start", map[string]interface{}{
			"type":          "content_block_start",
			"index":         idx,
			"content_block": blockObj,
		})
		return idx
	}

	emitToolUseBlockLocked := func(tc model.OpenAIToolCall) {
		hasToolCalls = true
		closeOpenBlockLocked()
		callID := sanitizeAnthropicToolID(tc.ID)
		emittedToolIDs[callID] = true
		idx := nextBlockIdx
		nextBlockIdx++
		sendSSELocked("content_block_start", map[string]interface{}{
			"type":  "content_block_start",
			"index": idx,
			"content_block": map[string]interface{}{
				"type":  "tool_use",
				"id":    callID,
				"name":  tc.Function.Name,
				"input": map[string]interface{}{},
			},
		})
		argsJSON := normalizeAnthropicToolArgsJSON(tc.Function.Arguments)
		sendSSELocked("content_block_delta", map[string]interface{}{
			"type":  "content_block_delta",
			"index": idx,
			"delta": map[string]interface{}{
				"type":         "input_json_delta",
				"partial_json": argsJSON,
			},
		})
		sendSSELocked("content_block_stop", map[string]interface{}{
			"type":  "content_block_stop",
			"index": idx,
		})
	}

	stopKeepAlive := make(chan struct{})
	keepAliveDone := make(chan struct{})
	defer func() {
		streamMu.Lock()
		streamFinished = true
		streamMu.Unlock()
		close(stopKeepAlive)
		<-keepAliveDone
	}()
	go func() {
		defer close(keepAliveDone)
		interval := anthropicKeepAliveInterval
		if interval <= 0 {
			interval = 2 * time.Second
		}
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-stopKeepAlive:
				return
			case <-r.Context().Done():
				return
			case <-ticker.C:
				streamMu.Lock()
				if sseStarted && !streamFinished {
					sendSSELocked("ping", map[string]interface{}{"type": "ping"})
				}
				streamMu.Unlock()
			}
		}
	}()

	res, err := s.executeLLMStreamWithTelemetry(r.Context(), telemetry.ProtocolAnthropicMessages, codexReq, func(chunk model.StreamChunk) error {
		streamMu.Lock()
		defer streamMu.Unlock()

		ensureStartedLocked(chunk.ProviderUsed, chunk.InputTokens, chunk.CachedTokens)

		if chunk.ReasoningText != "" {
			idx := openBlockLocked("thinking", map[string]interface{}{
				"type":      "thinking",
				"thinking":  "",
				"signature": "",
			})
			sendSSELocked("content_block_delta", map[string]interface{}{
				"type":  "content_block_delta",
				"index": idx,
				"delta": map[string]interface{}{
					"type":     "thinking_delta",
					"thinking": chunk.ReasoningText,
				},
			})
		}

		if chunk.Text != "" {
			idx := openBlockLocked("text", map[string]interface{}{
				"type": "text",
				"text": "",
			})
			sendSSELocked("content_block_delta", map[string]interface{}{
				"type":  "content_block_delta",
				"index": idx,
				"delta": map[string]interface{}{
					"type": "text_delta",
					"text": chunk.Text,
				},
			})
		}

		for _, tc := range chunk.ToolCalls {
			streamedToolCount++
			emitToolUseBlockLocked(tc)
		}

		return nil
	})

	if err != nil {
		streamMu.Lock()
		started := sseStarted
		if started {
			streamFinished = true
			closeOpenBlockLocked()
			_, errType, _ := classifyUpstreamError(err)
			sendSSELocked("error", map[string]interface{}{
				"type": "error",
				"error": map[string]interface{}{
					"type":    errType,
					"message": err.Error(),
				},
			})
		}
		streamMu.Unlock()
		if !started {
			statusCode, errType, _ := classifyUpstreamError(err)
			writeAnthropicError(w, statusCode, errType, err.Error())
		}
		return
	}

	streamMu.Lock()
	defer streamMu.Unlock()

	providerUsed := ""
	initInTok, initCachedTok := 0, 0
	if res != nil {
		providerUsed = res.ProviderUsed
		initInTok = res.InputTokens
		initCachedTok = res.CachedTokens
	}
	ensureStartedLocked(providerUsed, initInTok, initCachedTok)

	if nextBlockIdx == 0 && res != nil {
		if res.ReasoningText != "" {
			idx := openBlockLocked("thinking", map[string]interface{}{"type": "thinking", "thinking": "", "signature": ""})
			sendSSELocked("content_block_delta", map[string]interface{}{
				"type":  "content_block_delta",
				"index": idx,
				"delta": map[string]interface{}{"type": "thinking_delta", "thinking": res.ReasoningText},
			})
		}
		if res.Text != "" || len(res.ToolCalls) == 0 {
			idx := openBlockLocked("text", map[string]interface{}{"type": "text", "text": ""})
			if res.Text != "" {
				sendSSELocked("content_block_delta", map[string]interface{}{
					"type":  "content_block_delta",
					"index": idx,
					"delta": map[string]interface{}{"type": "text_delta", "text": res.Text},
				})
			}
		}
	}

	if res != nil {
		for i, tc := range res.ToolCalls {
			if (tc.ID != "" && emittedToolIDs[tc.ID]) || (tc.ID == "" && i < streamedToolCount) {
				continue
			}
			emitToolUseBlockLocked(tc)
		}
	}

	closeOpenBlockLocked()

	inTok, outTok, cachedTok := 0, 0, 0
	finishReason := ""
	if res != nil {
		inTok = res.InputTokens
		outTok = res.OutputTokens
		cachedTok = res.CachedTokens
		finishReason = res.FinishReason
		if len(res.ToolCalls) > 0 {
			hasToolCalls = true
		}
	}
	stopReason := mapFinishReasonToAnthropic(finishReason, hasToolCalls)

	sendSSELocked("message_delta", map[string]interface{}{
		"type": "message_delta",
		"delta": map[string]interface{}{
			"stop_reason":   stopReason,
			"stop_sequence": nil,
		},
		"usage": anthropicUsagePayload(inTok, outTok, cachedTok, false),
	})
	sendSSELocked("message_stop", map[string]interface{}{
		"type": "message_stop",
	})
	streamFinished = true
}

// sanitizeAnthropicToolID ensures upstream tool_use IDs conform to Anthropic's ^[a-zA-Z0-9_-]+$ charset.
func sanitizeAnthropicToolID(id string) string {
	id = strings.TrimSpace(id)
	if id == "" {
		return nextResponseItemID("toolu")
	}
	var b strings.Builder
	b.Grow(len(id))
	valid := true
	for i := 0; i < len(id); i++ {
		c := id[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-' {
			b.WriteByte(c)
		} else {
			b.WriteByte('_')
			valid = false
		}
	}
	if valid {
		return id
	}
	out := b.String()
	if out == "" {
		return nextResponseItemID("toolu")
	}
	return out
}
