package adapter

import (
	"bufio"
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

type AnthropicMessagesAdapter struct{}

type anthTurn struct {
	Role    string                   `json:"role"`
	Content []map[string]interface{} `json:"content"`
}

// IsOfficialAnthropicBaseURL reports whether baseURL points to Anthropic's official API
// (or is empty, which defaults to https://api.anthropic.com/v1/messages).
func IsOfficialAnthropicBaseURL(baseURL string) bool {
	trimmed := strings.TrimSpace(baseURL)
	if trimmed == "" {
		return true
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	return host == "api.anthropic.com"
}

func resolveAnthropicMessagesURL(baseURL string) string {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		return "https://api.anthropic.com/v1/messages"
	}
	if strings.HasSuffix(base, "/messages") {
		return base
	}
	if strings.HasSuffix(base, "/v1") {
		return base + "/messages"
	}
	return base + "/v1/messages"
}

func convertPartToAnthropicBlock(part map[string]interface{}) (map[string]interface{}, bool) {
	pType, _ := part["type"].(string)
	switch pType {
	case "thinking":
		th, _ := part["thinking"].(string)
		sig, _ := part["signature"].(string)
		if th != "" && sig != "" {
			return map[string]interface{}{
				"type":      "thinking",
				"thinking":  th,
				"signature": sig,
			}, true
		}
	case "redacted_thinking":
		data, _ := part["data"].(string)
		if data != "" {
			return map[string]interface{}{
				"type": "redacted_thinking",
				"data": data,
			}, true
		}
	case "text", "input_text", "output_text":
		txt, _ := part["text"].(string)
		if txt == "" {
			txt, _ = part["input_text"].(string)
		}
		if strings.TrimSpace(txt) != "" {
			return map[string]interface{}{"type": "text", "text": txt}, true
		}
	case "image_url", "input_image":
		var u string
		if s, ok := part["image_url"].(string); ok {
			u = s
		} else if m, ok := part["image_url"].(map[string]interface{}); ok {
			u, _ = m["url"].(string)
		} else if s, ok := part["url"].(string); ok {
			u = s
		}
		if strings.HasPrefix(u, "data:") {
			header, data, ok := strings.Cut(strings.TrimPrefix(u, "data:"), ",")
			if ok && data != "" {
				mt := strings.TrimSpace(strings.Split(header, ";")[0])
				if mt == "" {
					mt = "image/png"
				}
				return map[string]interface{}{
					"type": "image",
					"source": map[string]interface{}{
						"type":       "base64",
						"media_type": mt,
						"data":       data,
					},
				}, true
			}
		} else if strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://") {
			return map[string]interface{}{
				"type": "image",
				"source": map[string]interface{}{
					"type": "url",
					"url":  u,
				},
			}, true
		}
	case "file", "input_file":
		fileData, _ := part["file_data"].(string)
		fileURL, _ := part["file_url"].(string)
		if fMap, ok := part["file"].(map[string]interface{}); ok {
			if fileData == "" {
				fileData, _ = fMap["file_data"].(string)
			}
			if fileURL == "" {
				fileURL, _ = fMap["file_url"].(string)
			}
		}
		if strings.HasPrefix(fileData, "data:") {
			header, data, ok := strings.Cut(strings.TrimPrefix(fileData, "data:"), ",")
			if ok && data != "" {
				mt := strings.TrimSpace(strings.Split(header, ";")[0])
				if mt == "" {
					mt = "application/pdf"
				}
				if strings.HasPrefix(mt, "image/") {
					return map[string]interface{}{
						"type": "image",
						"source": map[string]interface{}{
							"type":       "base64",
							"media_type": mt,
							"data":       data,
						},
					}, true
				}
				return map[string]interface{}{
					"type": "document",
					"source": map[string]interface{}{
						"type":       "base64",
						"media_type": mt,
						"data":       data,
					},
				}, true
			}
		} else if strings.HasPrefix(fileURL, "http://") || strings.HasPrefix(fileURL, "https://") {
			return map[string]interface{}{
				"type": "document",
				"source": map[string]interface{}{
					"type": "url",
					"url":  fileURL,
				},
			}, true
		}
	}
	return nil, false
}

func buildAnthropicUpstreamPayload(targetModel string, req model.CodexRequest, stream bool) map[string]interface{} {
	return buildAnthropicUpstreamPayloadWithBaseURL("", targetModel, req, stream)
}

func buildAnthropicUpstreamPayloadWithBaseURL(baseURL, targetModel string, req model.CodexRequest, stream bool) map[string]interface{} {
	messages := RequestMessages(req)

	// Pair assistant tool_calls 1:1 with immediately following tool responses to avoid Anthropic 400 on orphans.
	keptCallByMsg := make([]map[int]bool, len(messages))
	keptToolMsg := make([]bool, len(messages))
	for start := 0; start < len(messages); {
		if messages[start].Role != "assistant" {
			start++
			continue
		}
		end := start
		for end < len(messages) && messages[end].Role == "assistant" {
			end++
		}
		toolEnd := end
		for toolEnd < len(messages) && (messages[toolEnd].Role == "tool" || messages[toolEnd].Role == "system" || messages[toolEnd].Role == "developer") {
			toolEnd++
		}
		usedTool := make(map[int]bool)
		for msgIdx := start; msgIdx < end; msgIdx++ {
			if len(messages[msgIdx].ToolCalls) == 0 {
				continue
			}
			cands := make(map[int]bool)
			for tcIdx, tc := range messages[msgIdx].ToolCalls {
				if tc.ID == "" {
					continue
				}
				for tIdx := end; tIdx < toolEnd; tIdx++ {
					if usedTool[tIdx] || messages[tIdx].Role != "tool" {
						continue
					}
					if messages[tIdx].ToolCallID == tc.ID {
						usedTool[tIdx] = true
						keptToolMsg[tIdx] = true
						cands[tcIdx] = true
						break
					}
				}
			}
			if len(cands) > 0 {
				keptCallByMsg[msgIdx] = cands
			}
		}
		start = end
	}

	var sysTexts []string
	var turns []anthTurn

	appendTurn := func(role string, blocks []map[string]interface{}) {
		if len(blocks) == 0 {
			return
		}
		if len(turns) > 0 && turns[len(turns)-1].Role == role {
			turns[len(turns)-1].Content = append(turns[len(turns)-1].Content, blocks...)
			return
		}
		turns = append(turns, anthTurn{Role: role, Content: blocks})
	}

	for msgIdx, m := range messages {
		if m.Role == "system" || m.Role == "developer" {
			txt := strings.TrimSpace(m.Content)
			if txt != "" {
				sysTexts = append(sysTexts, txt)
			}
			continue
		}
		if m.Role == "tool" {
			if !keptToolMsg[msgIdx] {
				txt := m.Content
				if txt == "" {
					txt = "{}"
				}
				appendTurn("user", []map[string]interface{}{
					{"type": "text", "text": fmt.Sprintf("[Tool Result (%s): %s]", m.ToolCallID, txt)},
				})
				continue
			}
			var contentVal interface{} = m.Content
			if len(m.Parts) > 0 {
				var subBlocks []map[string]interface{}
				if strings.TrimSpace(m.Content) != "" {
					subBlocks = append(subBlocks, map[string]interface{}{"type": "text", "text": m.Content})
				}
				for _, p := range m.Parts {
					if blk, ok := convertPartToAnthropicBlock(p); ok {
						subBlocks = append(subBlocks, blk)
					}
				}
				if len(subBlocks) > 0 {
					contentVal = subBlocks
				}
			}
			appendTurn("user", []map[string]interface{}{
				{
					"type":        "tool_result",
					"tool_use_id": m.ToolCallID,
					"content":     contentVal,
				},
			})
			continue
		}

		role := "user"
		if m.Role == "assistant" {
			role = "assistant"
		}
		var blocks []map[string]interface{}
		if len(m.Parts) > 0 {
			for _, p := range m.Parts {
				if blk, ok := convertPartToAnthropicBlock(p); ok {
					blocks = append(blocks, blk)
				}
			}
		} else if strings.TrimSpace(m.Content) != "" {
			blocks = append(blocks, map[string]interface{}{"type": "text", "text": m.Content})
		}

		for tcIdx, tc := range m.ToolCalls {
			fnName := strings.TrimSpace(tc.Function.Name)
			if fnName == "" {
				fnName = "tool_call"
			}
			if keptCallByMsg[msgIdx] == nil || !keptCallByMsg[msgIdx][tcIdx] {
				blocks = append(blocks, map[string]interface{}{
					"type": "text",
					"text": fmt.Sprintf("[Assistant Tool Call: %s(%s)]", fnName, tc.Function.Arguments),
				})
				continue
			}
			var inputObj map[string]interface{}
			if err := json.Unmarshal([]byte(tc.Function.Arguments), &inputObj); err != nil || inputObj == nil {
				inputObj = map[string]interface{}{}
			}
			blocks = append(blocks, map[string]interface{}{
				"type":  "tool_use",
				"id":    tc.ID,
				"name":  fnName,
				"input": inputObj,
			})
		}
		appendTurn(role, blocks)
	}

	if len(turns) == 0 {
		prompt := strings.TrimSpace(ParseInputText(req))
		if prompt == "" {
			prompt = "Hello"
		}
		turns = append(turns, anthTurn{
			Role:    "user",
			Content: []map[string]interface{}{{"type": "text", "text": prompt}},
		})
	} else {
		if turns[0].Role != "user" {
			turns = append([]anthTurn{{
				Role:    "user",
				Content: []map[string]interface{}{{"type": "text", "text": "Continue."}},
			}}, turns...)
		}
		if turns[len(turns)-1].Role == "assistant" {
			turns = append(turns, anthTurn{
				Role:    "user",
				Content: []map[string]interface{}{{"type": "text", "text": "Continue."}},
			})
		}
	}

	// Anthropic requires all tool_result blocks to precede other content blocks within a user message.
	for i := range turns {
		if turns[i].Role == "user" && len(turns[i].Content) > 1 {
			var toolResults []map[string]interface{}
			var otherBlocks []map[string]interface{}
			for _, blk := range turns[i].Content {
				if bType, _ := blk["type"].(string); bType == "tool_result" {
					toolResults = append(toolResults, blk)
				} else {
					otherBlocks = append(otherBlocks, blk)
				}
			}
			if len(toolResults) > 0 && len(otherBlocks) > 0 {
				turns[i].Content = append(toolResults, otherBlocks...)
			}
		}
	}

	maxTokens := req.MaxOutputTokens
	if maxTokens <= 0 {
		maxTokens = req.MaxCompletionTokens
	}
	if maxTokens <= 0 {
		maxTokens = req.MaxTokens
	}
	if maxTokens <= 0 {
		maxTokens = 8192
	}
	if IsProbeRequest(req) && maxTokens > 4 {
		maxTokens = 4
	}

	payload := map[string]interface{}{
		"model":      targetModel,
		"messages":   turns,
		"max_tokens": maxTokens,
		"stream":     stream,
	}
	if len(sysTexts) > 0 {
		payload["system"] = strings.Join(sysTexts, "\n\n")
	}

	forcesToolUse := false
	if len(req.Tools) > 0 {
		var anthTools []map[string]interface{}
		allowWebSearch := IsOfficialAnthropicBaseURL(baseURL)
		seenToolNames := make(map[string]bool)
		for _, t := range req.Tools {
			if t.Type == "web_search" || t.Type == "google_search" || strings.HasPrefix(t.Type, "web_search_preview") {
				if allowWebSearch && !seenToolNames["web_search"] {
					seenToolNames["web_search"] = true
					anthTools = append(anthTools, map[string]interface{}{
						"type": "web_search_20250305",
						"name": "web_search",
					})
				}
				continue
			}
			name := strings.TrimSpace(t.Function.Name)
			if name == "" || seenToolNames[name] {
				continue
			}
			seenToolNames[name] = true
			schema := t.Function.Parameters
			if t.Type == "custom" && schema == nil {
				schema = t.SynthesizedCustomParameters()
			}
			schema = normalizeAnthropicInputSchema(schema)
			tm := map[string]interface{}{
				"name":         name,
				"input_schema": schema,
			}
			if t.Function.Description != "" {
				tm["description"] = t.Function.Description
			}
			anthTools = append(anthTools, tm)
		}
		if len(anthTools) > 0 {
			payload["tools"] = anthTools
			if len(req.ToolChoice) > 0 {
				var choiceStr string
				var choiceObj struct {
					Type     string `json:"type"`
					Name     string `json:"name"`
					Function struct {
						Name string `json:"name"`
					} `json:"function"`
				}
				if json.Unmarshal(req.ToolChoice, &choiceStr) == nil {
					switch choiceStr {
					case "auto":
						payload["tool_choice"] = map[string]interface{}{"type": "auto"}
					case "required":
						payload["tool_choice"] = map[string]interface{}{"type": "any"}
						forcesToolUse = true
					case "none":
						payload["tool_choice"] = map[string]interface{}{"type": "none"}
					}
				} else if json.Unmarshal(req.ToolChoice, &choiceObj) == nil {
					fnName := choiceObj.Name
					if fnName == "" {
						fnName = choiceObj.Function.Name
					}
					if fnName != "" {
						payload["tool_choice"] = map[string]interface{}{"type": "tool", "name": fnName}
						forcesToolUse = true
					} else {
						switch choiceObj.Type {
						case "auto":
							payload["tool_choice"] = map[string]interface{}{"type": "auto"}
						case "required", "any":
							payload["tool_choice"] = map[string]interface{}{"type": "any"}
							forcesToolUse = true
						case "none":
							payload["tool_choice"] = map[string]interface{}{"type": "none"}
						}
					}
				}
			}
		}
	}

	effort := strings.ToLower(strings.TrimSpace(req.ReasoningEffort))
	if effort == "" && len(req.Reasoning) > 0 {
		var rObj struct {
			Effort string `json:"effort"`
		}
		if json.Unmarshal(req.Reasoning, &rObj) == nil && rObj.Effort != "" {
			effort = strings.ToLower(strings.TrimSpace(rObj.Effort))
		}
	}

	thinkingEnabled := false
	if effort != "" && effort != "none" && effort != "off" && effort != "0" && !forcesToolUse && !IsProbeRequest(req) {
		budget := 0
		switch effort {
		case "minimal":
			budget = 1024
		case "low":
			budget = 2048
		case "medium":
			budget = 4096
		case "high":
			budget = 8192
		case "xhigh":
			budget = 16384
		}
		if budget > 0 {
			thinkingEnabled = true
			if maxTokens <= budget {
				maxTokens = budget + 4096
				payload["max_tokens"] = maxTokens
			}
			payload["thinking"] = map[string]interface{}{
				"type":          "enabled",
				"budget_tokens": budget,
			}
		}
	}

	// Disable thinking when prior assistant turns have tool_use without a signed thinking block;
	// otherwise Anthropic rejects the request with HTTP 400.
	if thinkingEnabled {
		hasUnsignedToolUse := false
		for _, t := range turns {
			if t.Role == "assistant" {
				hasToolUse := false
				hasThinking := false
				for idx, blk := range t.Content {
					bType, _ := blk["type"].(string)
					if bType == "tool_use" {
						hasToolUse = true
					}
					if idx == 0 && (bType == "thinking" || bType == "redacted_thinking") {
						hasThinking = true
					}
				}
				if hasToolUse && !hasThinking {
					hasUnsignedToolUse = true
					break
				}
			}
		}
		if hasUnsignedToolUse {
			thinkingEnabled = false
			delete(payload, "thinking")
		}
	}

	// Anthropic disallows temperature/top_p overrides when extended thinking is enabled.
	if !thinkingEnabled {
		if req.Temperature != nil {
			payload["temperature"] = *req.Temperature
		}
		if req.TopP != nil {
			payload["top_p"] = *req.TopP
		}
	}

	var stopSeqs []string
	if len(req.StopSequences) > 0 {
		stopSeqs = append(stopSeqs, req.StopSequences...)
	}
	if len(req.Stop) > 0 {
		var s string
		var arr []string
		if json.Unmarshal(req.Stop, &s) == nil && s != "" {
			stopSeqs = append(stopSeqs, s)
		} else if json.Unmarshal(req.Stop, &arr) == nil {
			stopSeqs = append(stopSeqs, arr...)
		}
	}
	if len(stopSeqs) > 0 {
		payload["stop_sequences"] = stopSeqs
	}

	return payload
}

// normalizeAnthropicInputSchema flattens top-level allOf/anyOf/oneOf combinators that Anthropic Messages rejects with 400.
func normalizeAnthropicInputSchema(schema map[string]interface{}) map[string]interface{} {
	if schema == nil {
		return map[string]interface{}{"type": "object", "properties": map[string]interface{}{}}
	}
	_, hasAllOf := schema["allOf"]
	_, hasAnyOf := schema["anyOf"]
	_, hasOneOf := schema["oneOf"]
	_, hasType := schema["type"]
	if !hasAllOf && !hasAnyOf && !hasOneOf && hasType {
		return schema
	}

	out := make(map[string]interface{}, len(schema)+2)
	for k, v := range schema {
		out[k] = v
	}

	mergeBranches := func(key string, mergeRequired bool) {
		raw, ok := out[key]
		if !ok {
			return
		}
		delete(out, key)
		branches, ok := raw.([]interface{})
		if !ok {
			return
		}
		props, _ := out["properties"].(map[string]interface{})
		var reqSet map[string]bool
		var reqList []string
		if mergeRequired {
			reqSet = make(map[string]bool)
			if existingReq, ok := out["required"].([]interface{}); ok {
				for _, r := range existingReq {
					if rs, ok := r.(string); ok && !reqSet[rs] {
						reqSet[rs] = true
						reqList = append(reqList, rs)
					}
				}
			} else if existingReqStr, ok := out["required"].([]string); ok {
				for _, rs := range existingReqStr {
					if !reqSet[rs] {
						reqSet[rs] = true
						reqList = append(reqList, rs)
					}
				}
			}
		}

		for _, br := range branches {
			bm, ok := br.(map[string]interface{})
			if !ok {
				continue
			}
			if bProps, ok := bm["properties"].(map[string]interface{}); ok {
				if props == nil {
					props = make(map[string]interface{}, len(bProps))
				} else {
					// copy on first write so we don't mutate caller's nested map
					clonedProps := make(map[string]interface{}, len(props)+len(bProps))
					for pk, pv := range props {
						clonedProps[pk] = pv
					}
					props = clonedProps
				}
				for pk, pv := range bProps {
					if _, exists := props[pk]; !exists {
						props[pk] = pv
					}
				}
			}
			if mergeRequired {
				if bReq, ok := bm["required"].([]interface{}); ok {
					for _, r := range bReq {
						if rs, ok := r.(string); ok && !reqSet[rs] {
							reqSet[rs] = true
							reqList = append(reqList, rs)
						}
					}
				} else if bReqStr, ok := bm["required"].([]string); ok {
					for _, rs := range bReqStr {
						if !reqSet[rs] {
							reqSet[rs] = true
							reqList = append(reqList, rs)
						}
					}
				}
			}
		}
		if props != nil {
			out["properties"] = props
		}
		if mergeRequired && len(reqList) > 0 {
			out["required"] = reqList
		}
	}

	mergeBranches("allOf", true)
	mergeBranches("anyOf", false)
	mergeBranches("oneOf", false)

	if t, _ := out["type"].(string); strings.TrimSpace(t) == "" {
		out["type"] = "object"
	}
	if _, hasProps := out["properties"]; !hasProps {
		out["properties"] = map[string]interface{}{}
	}
	return out
}

func mapAnthropicStopReason(stopReason string, hasTools bool) string {
	switch strings.ToLower(strings.TrimSpace(stopReason)) {
	case "tool_use":
		return "tool_calls"
	case "max_tokens":
		return "max_tokens"
	case "refusal":
		return "content_filter"
	default:
		if hasTools {
			return "tool_calls"
		}
		return "stop"
	}
}

func (a *AnthropicMessagesAdapter) Execute(ctx context.Context, client *http.Client, prov config.ProviderConfig, targetModel string, req model.CodexRequest) (*model.ModelResult, error) {
	targetURL := resolveAnthropicMessagesURL(prov.BaseURL)
	payload := buildAnthropicUpstreamPayloadWithBaseURL(prov.BaseURL, targetModel, req, false)
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("anthropic-version", "2023-06-01")
	if strings.TrimSpace(prov.APIKey) != "" {
		httpReq.Header.Set("x-api-key", strings.TrimSpace(prov.APIKey))
	}
	applyForwardUserAgent(ctx, httpReq)
	applyForwardAnthropicBeta(ctx, httpReq)
	ApplyOpenCodeGoHeaders(ctx, httpReq)

	resp, err := client.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("[%s] Anthropic Messages API returned HTTP %d: %s", prov.Name, resp.StatusCode, readUpstreamErrorBody(resp.Body))
	}
	respBytes, err := readUpstreamBody(resp.Body, maxUpstreamResponseBytes)
	if err != nil {
		return nil, fmt.Errorf("[%s] failed to read Anthropic response: %w", prov.Name, err)
	}
	if err := checkUpstreamJSON(respBytes); err != nil {
		return nil, err
	}

	var anthResp struct {
		StopReason string `json:"stop_reason"`
		Content    []struct {
			Type     string          `json:"type"`
			Text     string          `json:"text"`
			Thinking string          `json:"thinking"`
			ID       string          `json:"id"`
			Name     string          `json:"name"`
			Input    json.RawMessage `json:"input"`
		} `json:"content"`
		Usage struct {
			InputTokens              int `json:"input_tokens"`
			OutputTokens             int `json:"output_tokens"`
			CacheReadInputTokens     int `json:"cache_read_input_tokens"`
			CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(respBytes, &anthResp); err != nil {
		return nil, fmt.Errorf("failed to parse [%s] Anthropic response: %w", prov.Name, err)
	}

	totalInput := anthResp.Usage.InputTokens + anthResp.Usage.CacheReadInputTokens + anthResp.Usage.CacheCreationInputTokens
	res := &model.ModelResult{
		InputTokens:  totalInput,
		OutputTokens: anthResp.Usage.OutputTokens,
		CachedTokens: anthResp.Usage.CacheReadInputTokens,
		CacheHit:     anthResp.Usage.CacheReadInputTokens > 0,
		ProviderUsed: prov.Name,
	}

	for _, blk := range anthResp.Content {
		switch blk.Type {
		case "thinking":
			res.ReasoningText += blk.Thinking
		case "text":
			res.Text += blk.Text
		case "tool_use":
			callID := blk.ID
			if callID == "" {
				callID = nextCallID()
			}
			argsStr := strings.TrimSpace(string(blk.Input))
			if argsStr == "" || argsStr == "null" {
				argsStr = "{}"
			}
			res.ToolCalls = append(res.ToolCalls, model.OpenAIToolCall{
				ID:   callID,
				Type: "function",
				Function: model.OpenAIFunctionCallDesc{
					Name:      blk.Name,
					Arguments: argsStr,
				},
			})
		}
	}
	res.FinishReason = mapAnthropicStopReason(anthResp.StopReason, len(res.ToolCalls) > 0)
	return res, nil
}

func (a *AnthropicMessagesAdapter) ExecuteStream(ctx context.Context, client *http.Client, prov config.ProviderConfig, targetModel string, req model.CodexRequest, onChunk func(chunk model.StreamChunk) error) (*model.ModelResult, error) {
	targetURL := resolveAnthropicMessagesURL(prov.BaseURL)
	payload := buildAnthropicUpstreamPayloadWithBaseURL(prov.BaseURL, targetModel, req, true)
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")
	httpReq.Header.Set("anthropic-version", "2023-06-01")
	if strings.TrimSpace(prov.APIKey) != "" {
		httpReq.Header.Set("x-api-key", strings.TrimSpace(prov.APIKey))
	}
	applyForwardUserAgent(ctx, httpReq)
	applyForwardAnthropicBeta(ctx, httpReq)
	ApplyOpenCodeGoHeaders(ctx, httpReq)

	resp, err := client.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("[%s] Anthropic Messages API stream returned HTTP %d: %s", prov.Name, resp.StatusCode, readUpstreamErrorBody(resp.Body))
	}

	res := &model.ModelResult{
		ProviderUsed: prov.Name,
	}
	var fullText strings.Builder
	var fullReasoning strings.Builder
	var uncachedIn, cacheReadIn, cacheCreateIn int
	var stopReason string
	completed := false
	currentEvent := ""

	type pendingToolBlock struct {
		id      string
		name    string
		initial string
		partial strings.Builder
		emitted bool
	}
	toolBlocks := map[int]*pendingToolBlock{}
	var toolOrder []int

	emitTool := func(tb *pendingToolBlock) error {
		if tb == nil || tb.emitted {
			return nil
		}
		tb.emitted = true
		callID := tb.id
		if callID == "" {
			callID = nextCallID()
		}
		argsStr := strings.TrimSpace(tb.partial.String())
		if argsStr == "" {
			if tb.initial != "" && tb.initial != "{}" && tb.initial != "null" {
				argsStr = tb.initial
			} else {
				argsStr = "{}"
			}
		}
		if !json.Valid([]byte(argsStr)) {
			return fmt.Errorf("upstream returned an incomplete tool call")
		}
		tc := model.OpenAIToolCall{
			Index: len(res.ToolCalls),
			ID:    callID,
			Type:  "function",
			Function: model.OpenAIFunctionCallDesc{
				Name:      tb.name,
				Arguments: argsStr,
			},
		}
		res.ToolCalls = append(res.ToolCalls, tc)
		if onChunk != nil {
			return onChunk(model.StreamChunk{
				ToolCalls:    []model.OpenAIToolCall{tc},
				InputTokens:  uncachedIn + cacheReadIn + cacheCreateIn,
				CachedTokens: cacheReadIn,
			})
		}
		return nil
	}

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		if strings.TrimSpace(line) == "" {
			currentEvent = ""
			continue
		}
		if strings.HasPrefix(line, "event:") {
			currentEvent = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
			continue
		}
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		raw := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if raw == "" || raw == "[DONE]" {
			continue
		}

		var ev struct {
			Type  string `json:"type"`
			Index int    `json:"index"`
			Error *struct {
				Type    string `json:"type"`
				Message string `json:"message"`
			} `json:"error"`
			Message struct {
				Usage struct {
					InputTokens              int `json:"input_tokens"`
					OutputTokens             int `json:"output_tokens"`
					CacheReadInputTokens     int `json:"cache_read_input_tokens"`
					CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
				} `json:"usage"`
			} `json:"message"`
			ContentBlock struct {
				Type  string          `json:"type"`
				ID    string          `json:"id"`
				Name  string          `json:"name"`
				Text  string          `json:"text"`
				Input json.RawMessage `json:"input"`
			} `json:"content_block"`
			Delta struct {
				Type        string `json:"type"`
				Text        string `json:"text"`
				Thinking    string `json:"thinking"`
				PartialJSON string `json:"partial_json"`
				StopReason  string `json:"stop_reason"`
			} `json:"delta"`
			Usage struct {
				InputTokens              *int `json:"input_tokens"`
				OutputTokens             *int `json:"output_tokens"`
				CacheReadInputTokens     *int `json:"cache_read_input_tokens"`
				CacheCreationInputTokens *int `json:"cache_creation_input_tokens"`
			} `json:"usage"`
		}
		if err := json.Unmarshal([]byte(raw), &ev); err != nil {
			continue
		}
		evType := ev.Type
		if evType == "" {
			evType = currentEvent
		}

		switch evType {
		case "error":
			msg := "upstream anthropic stream error"
			if ev.Error != nil && ev.Error.Message != "" {
				msg = ev.Error.Message
			}
			return nil, fmt.Errorf("[%s] %s", prov.Name, msg)
		case "message_start":
			uncachedIn = ev.Message.Usage.InputTokens
			cacheReadIn = ev.Message.Usage.CacheReadInputTokens
			cacheCreateIn = ev.Message.Usage.CacheCreationInputTokens
			if ev.Message.Usage.OutputTokens > 0 {
				res.OutputTokens = ev.Message.Usage.OutputTokens
			}
		case "content_block_start":
			if ev.ContentBlock.Type == "tool_use" {
				tb := &pendingToolBlock{
					id:      ev.ContentBlock.ID,
					name:    ev.ContentBlock.Name,
					initial: strings.TrimSpace(string(ev.ContentBlock.Input)),
				}
				toolBlocks[ev.Index] = tb
				toolOrder = append(toolOrder, ev.Index)
			} else if ev.ContentBlock.Type == "text" && ev.ContentBlock.Text != "" {
				fullText.WriteString(ev.ContentBlock.Text)
				if onChunk != nil {
					if err := onChunk(model.StreamChunk{
						Text:         ev.ContentBlock.Text,
						InputTokens:  uncachedIn + cacheReadIn + cacheCreateIn,
						CachedTokens: cacheReadIn,
					}); err != nil {
						return nil, err
					}
				}
			}
		case "content_block_delta":
			switch ev.Delta.Type {
			case "thinking_delta":
				if ev.Delta.Thinking != "" {
					fullReasoning.WriteString(ev.Delta.Thinking)
					if onChunk != nil {
						if err := onChunk(model.StreamChunk{
							ReasoningText: ev.Delta.Thinking,
							InputTokens:   uncachedIn + cacheReadIn + cacheCreateIn,
							CachedTokens:  cacheReadIn,
						}); err != nil {
							return nil, err
						}
					}
				}
			case "text_delta":
				if ev.Delta.Text != "" {
					fullText.WriteString(ev.Delta.Text)
					if onChunk != nil {
						if err := onChunk(model.StreamChunk{
							Text:         ev.Delta.Text,
							InputTokens:  uncachedIn + cacheReadIn + cacheCreateIn,
							CachedTokens: cacheReadIn,
						}); err != nil {
							return nil, err
						}
					}
				}
			case "input_json_delta":
				if tb, ok := toolBlocks[ev.Index]; ok {
					tb.partial.WriteString(ev.Delta.PartialJSON)
				}
			}
		case "content_block_stop":
			if tb, ok := toolBlocks[ev.Index]; ok {
				if err := emitTool(tb); err != nil {
					return nil, err
				}
			}
		case "message_delta":
			if ev.Delta.StopReason != "" {
				stopReason = ev.Delta.StopReason
			}
			if ev.Usage.InputTokens != nil {
				uncachedIn = *ev.Usage.InputTokens
			}
			if ev.Usage.OutputTokens != nil {
				res.OutputTokens = *ev.Usage.OutputTokens
			}
			if ev.Usage.CacheReadInputTokens != nil {
				cacheReadIn = *ev.Usage.CacheReadInputTokens
			}
			if ev.Usage.CacheCreationInputTokens != nil {
				cacheCreateIn = *ev.Usage.CacheCreationInputTokens
			}
		case "message_stop":
			completed = true
		}
		currentEvent = ""
	}

	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if !completed {
		return nil, fmt.Errorf("upstream stream ended before message_stop")
	}
	for _, idx := range toolOrder {
		if tb := toolBlocks[idx]; tb != nil && !tb.emitted {
			if err := emitTool(tb); err != nil {
				return nil, err
			}
		}
	}

	res.InputTokens = uncachedIn + cacheReadIn + cacheCreateIn
	res.CachedTokens = cacheReadIn
	res.CacheHit = cacheReadIn > 0
	res.Text = fullText.String()
	res.ReasoningText = fullReasoning.String()
	res.FinishReason = mapAnthropicStopReason(stopReason, len(res.ToolCalls) > 0)
	return res, nil
}
