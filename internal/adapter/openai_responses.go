package adapter

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/model"
)

type OpenAIResponsesAdapter struct{}

func resolveResponsesURL(baseURL string) string {
	if baseURL == "" {
		baseURL = "https://api.openai.com/v1"
	}
	baseURL = strings.TrimRight(baseURL, "/")
	if strings.HasSuffix(baseURL, "/responses") {
		return baseURL
	}
	if strings.HasSuffix(baseURL, "/v1") {
		return baseURL + "/responses"
	}
	if strings.Contains(baseURL, "/v1/") {
		return baseURL + "/responses"
	}
	return baseURL + "/v1/responses"
}

func convertPartsToResponsesInputContent(parts []map[string]interface{}) []map[string]interface{} {
	contentParts := make([]map[string]interface{}, 0, len(parts))
	for _, p := range parts {
		pType, _ := p["type"].(string)
		switch pType {
		case "text", "input_text", "output_text":
			txt, _ := p["text"].(string)
			if txt == "" {
				txt, _ = p["input_text"].(string)
			}
			contentParts = append(contentParts, map[string]interface{}{
				"type": "input_text",
				"text": txt,
			})
		case "image_url", "input_image":
			var urlStr string
			if u, ok := p["image_url"].(string); ok {
				urlStr = u
			} else if uMap, ok := p["image_url"].(map[string]interface{}); ok {
				urlStr, _ = uMap["url"].(string)
			} else if u, ok := p["url"].(string); ok {
				urlStr = u
			}
			if urlStr != "" {
				contentParts = append(contentParts, map[string]interface{}{
					"type":      "input_image",
					"image_url": urlStr,
				})
			}
		case "file", "input_file":
			filename, _ := p["filename"].(string)
			fileData, _ := p["file_data"].(string)
			fileURL, _ := p["file_url"].(string)
			fileID, _ := p["file_id"].(string)
			if fMap, ok := p["file"].(map[string]interface{}); ok {
				if filename == "" {
					filename, _ = fMap["filename"].(string)
				}
				if fileData == "" {
					fileData, _ = fMap["file_data"].(string)
				}
				if fileID == "" {
					fileID, _ = fMap["file_id"].(string)
				}
				if fileURL == "" {
					fileURL, _ = fMap["file_url"].(string)
				}
			}
			if fileData == "" && fileURL == "" && fileID == "" {
				continue
			}
			part := map[string]interface{}{"type": "input_file"}
			if filename != "" {
				part["filename"] = filename
			}
			if fileData != "" {
				part["file_data"] = fileData
			} else if fileURL != "" {
				part["file_url"] = fileURL
			} else if fileID != "" {
				part["file_id"] = fileID
			}
			contentParts = append(contentParts, part)
		default:
			contentParts = append(contentParts, p)
		}
	}
	return contentParts
}

func convertMessagesToResponsesInput(messages []model.ChatMessage) []map[string]interface{} {
	items := make([]map[string]interface{}, 0, len(messages))
	for _, m := range messages {
		switch m.Role {
		case "system", "developer":
			if m.Content != "" {
				items = append(items, map[string]interface{}{
					"role":    m.Role,
					"content": m.Content,
				})
			}
		case "user":
			if len(m.Parts) == 0 {
				items = append(items, map[string]interface{}{
					"role":    "user",
					"content": m.Content,
				})
				continue
			}
			contentParts := convertPartsToResponsesInputContent(m.Parts)
			items = append(items, map[string]interface{}{
				"role":    "user",
				"content": contentParts,
			})
		case "assistant":
			assistantText := m.Content
			if assistantText == "" && len(m.Parts) > 0 {
				var texts []string
				for _, p := range m.Parts {
					if t, ok := p["text"].(string); ok && t != "" {
						texts = append(texts, t)
					} else if t, ok := p["input_text"].(string); ok && t != "" {
						texts = append(texts, t)
					}
				}
				assistantText = strings.Join(texts, "\n")
			}
			if assistantText != "" || (len(m.Parts) > 0 && len(m.ToolCalls) == 0) {
				items = append(items, map[string]interface{}{
					"role": "assistant",
					"content": []map[string]interface{}{
						{"type": "output_text", "text": assistantText},
					},
				})
			}
			for _, tc := range m.ToolCalls {
				callID := tc.ID
				if callID == "" {
					callID = nextCallID()
				}
				args := tc.Function.Arguments
				if strings.TrimSpace(args) == "" {
					args = "{}"
				}
				items = append(items, map[string]interface{}{
					"type":      "function_call",
					"call_id":   callID,
					"name":      tc.Function.Name,
					"arguments": args,
				})
			}
		case "tool":
			var outputVal interface{} = m.Content
			if len(m.Parts) > 0 {
				var outParts []map[string]interface{}
				if m.Content != "" {
					outParts = append(outParts, map[string]interface{}{
						"type": "input_text",
						"text": m.Content,
					})
				}
				outParts = append(outParts, convertPartsToResponsesInputContent(m.Parts)...)
				if len(outParts) > 0 {
					outputVal = outParts
				}
			}
			items = append(items, map[string]interface{}{
				"type":    "function_call_output",
				"call_id": m.ToolCallID,
				"output":  outputVal,
			})
		}
	}
	return items
}

// sanitizeResponsesInput strips statelessly incompatible fields from replayed Responses input:
// synthetic reasoning items lacking encrypted_content, plus gateway-generated item id/status fields.
func sanitizeResponsesInput(rawInput interface{}) interface{} {
	arr, ok := rawInput.([]interface{})
	if !ok {
		return rawInput
	}
	cleaned := make([]interface{}, 0, len(arr))
	for _, elem := range arr {
		m, isMap := elem.(map[string]interface{})
		if !isMap {
			cleaned = append(cleaned, elem)
			continue
		}
		itemType, _ := m["type"].(string)
		if itemType == "reasoning" {
			enc, _ := m["encrypted_content"].(string)
			if strings.TrimSpace(enc) == "" {
				continue
			}
		}
		cp := make(map[string]interface{}, len(m))
		for k, v := range m {
			if k == "id" || k == "status" {
				continue
			}
			cp[k] = v
		}
		cleaned = append(cleaned, cp)
	}
	return cleaned
}

func buildOpenAIResponsesPayload(targetModel string, req model.CodexRequest, stream bool) map[string]interface{} {
	payload := map[string]interface{}{
		"model":  targetModel,
		"stream": stream,
	}
	if req.Instructions != "" {
		payload["instructions"] = req.Instructions
	}

	if len(req.Input) > 0 && strings.TrimSpace(string(req.Input)) != "null" {
		var rawInput interface{}
		if json.Unmarshal(req.Input, &rawInput) == nil {
			payload["input"] = sanitizeResponsesInput(rawInput)
		}
	} else if len(req.Messages) > 0 {
		payload["input"] = convertMessagesToResponsesInput(req.Messages)
	}
	if _, ok := payload["input"]; !ok {
		payload["input"] = ""
	}

	if len(req.Tools) > 0 {
		respTools := make([]map[string]interface{}, 0, len(req.Tools))
		customToolNames := make(map[string]bool)
		for _, t := range req.Tools {
			if t.Type == "web_search" || strings.HasPrefix(t.Type, "web_search_preview") {
				respTools = append(respTools, map[string]interface{}{"type": t.Type})
				continue
			}
			name := strings.TrimSpace(t.Function.Name)
			if name == "" {
				continue
			}
			if t.Type == "custom" {
				customToolNames[name] = true
				tm := map[string]interface{}{
					"type": "custom",
					"name": name,
				}
				if t.Function.Description != "" {
					tm["description"] = t.Function.Description
				}
				if t.Format != nil {
					tm["format"] = t.Format
				}
				respTools = append(respTools, tm)
				continue
			}
			params := t.Function.Parameters
			if params == nil {
				params = map[string]interface{}{
					"type":       "object",
					"properties": map[string]interface{}{},
				}
			}
			tm := map[string]interface{}{
				"type":       "function",
				"name":       name,
				"parameters": params,
			}
			if t.Function.Description != "" {
				tm["description"] = t.Function.Description
			}
			respTools = append(respTools, tm)
		}
		if len(respTools) > 0 {
			payload["tools"] = respTools
			if len(req.ToolChoice) > 0 {
				var choiceObj struct {
					Type     string `json:"type"`
					Name     string `json:"name"`
					Function *struct {
						Name string `json:"name"`
					} `json:"function"`
				}
				if json.Unmarshal(req.ToolChoice, &choiceObj) == nil && choiceObj.Type != "" {
					fnName := choiceObj.Name
					if fnName == "" && choiceObj.Function != nil {
						fnName = choiceObj.Function.Name
					}
					if fnName != "" {
						tcType := "function"
						if choiceObj.Type == "custom" || customToolNames[fnName] {
							tcType = "custom"
						}
						payload["tool_choice"] = map[string]interface{}{
							"type": tcType,
							"name": fnName,
						}
					} else if choiceObj.Type == "auto" || choiceObj.Type == "none" || choiceObj.Type == "required" {
						payload["tool_choice"] = choiceObj.Type
					} else {
						payload["tool_choice"] = req.ToolChoice
					}
				} else {
					payload["tool_choice"] = req.ToolChoice
				}
			}
		}
	}

	maxOut := req.MaxOutputTokens
	if maxOut <= 0 {
		maxOut = req.MaxCompletionTokens
	}
	if maxOut <= 0 {
		maxOut = req.MaxTokens
	}
	if IsProbeRequest(req) {
		maxOut = 16
	}
	if maxOut > 0 {
		payload["max_output_tokens"] = maxOut
	}

	if req.Temperature != nil && !isOpenAIReasoningModelName(targetModel) {
		payload["temperature"] = *req.Temperature
	}
	if req.TopP != nil {
		payload["top_p"] = *req.TopP
	}

	if IsProbeRequest(req) {
		if isOpenAIReasoningModelName(targetModel) || len(req.Reasoning) > 0 || strings.TrimSpace(req.ReasoningEffort) != "" {
			payload["reasoning"] = map[string]interface{}{"effort": "low"}
		}
	} else if len(req.Reasoning) > 0 {
		var rObj interface{}
		if json.Unmarshal(req.Reasoning, &rObj) == nil && rObj != nil {
			payload["reasoning"] = rObj
		}
	} else if effort := strings.ToLower(strings.TrimSpace(req.ReasoningEffort)); effort != "" {
		payload["reasoning"] = map[string]interface{}{"effort": effort}
	}

	if len(req.Text) > 0 {
		var tObj interface{}
		if json.Unmarshal(req.Text, &tObj) == nil && tObj != nil {
			payload["text"] = tObj
		}
	} else if len(req.ResponseFormat) > 0 {
		var rf struct {
			Type       string                 `json:"type"`
			JSONSchema map[string]interface{} `json:"json_schema"`
		}
		if json.Unmarshal(req.ResponseFormat, &rf) == nil && rf.Type != "" {
			switch rf.Type {
			case "json_object", "text":
				payload["text"] = map[string]interface{}{
					"format": map[string]interface{}{"type": rf.Type},
				}
			case "json_schema":
				fmtObj := map[string]interface{}{"type": "json_schema"}
				for _, k := range []string{"name", "schema", "strict", "description"} {
					if v, ok := rf.JSONSchema[k]; ok {
						fmtObj[k] = v
					}
				}
				if _, ok := fmtObj["name"]; !ok {
					fmtObj["name"] = "response"
				}
				payload["text"] = map[string]interface{}{"format": fmtObj}
			}
		}
	}

	return payload
}

type responsesUsagePayload struct {
	InputTokens         int `json:"input_tokens"`
	OutputTokens        int `json:"output_tokens"`
	TotalTokens         int `json:"total_tokens"`
	InputTokensDetails  struct {
		CachedTokens int `json:"cached_tokens"`
	} `json:"input_tokens_details"`
	OutputTokensDetails struct {
		ReasoningTokens int `json:"reasoning_tokens"`
	} `json:"output_tokens_details"`
	LegacyInputDetails  struct {
		CachedTokens int `json:"cached_tokens"`
	} `json:"input_token_details"`
	LegacyOutputDetails struct {
		ReasoningTokens int `json:"reasoning_tokens"`
	} `json:"output_token_details"`
}

func (u responsesUsagePayload) cachedTokens() int {
	if u.InputTokensDetails.CachedTokens > 0 {
		return u.InputTokensDetails.CachedTokens
	}
	return u.LegacyInputDetails.CachedTokens
}

func (u responsesUsagePayload) reasoningTokens() int {
	if u.OutputTokensDetails.ReasoningTokens > 0 {
		return u.OutputTokensDetails.ReasoningTokens
	}
	return u.LegacyOutputDetails.ReasoningTokens
}

func (a *OpenAIResponsesAdapter) Execute(ctx context.Context, client *http.Client, prov config.ProviderConfig, targetModel string, req model.CodexRequest) (*model.ModelResult, error) {
	targetURL := resolveResponsesURL(prov.BaseURL)

	payload := buildOpenAIResponsesPayload(targetModel, req, false)
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}

	httpReq, err := http.NewRequestWithContext(ctx, "POST", targetURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(prov.APIKey) != "" {
		httpReq.Header.Set("Authorization", "Bearer "+strings.TrimSpace(prov.APIKey))
	}
	httpReq.Header.Set("Content-Type", "application/json")
	applyForwardUserAgent(ctx, httpReq)
	ApplyOpenCodeGoHeaders(ctx, httpReq)

	resp, err := client.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("[%s] Responses API returned HTTP %d: %s", prov.Name, resp.StatusCode, readUpstreamErrorBody(resp.Body))
	}
	respBytes, err := readUpstreamBody(resp.Body, maxUpstreamResponseBytes)
	if err != nil {
		return nil, fmt.Errorf("[%s] failed to read Responses response: %w", prov.Name, err)
	}
	if err := checkUpstreamJSON(respBytes); err != nil {
		return nil, err
	}

	var respObj struct {
		ID                string `json:"id"`
		Status            string `json:"status"`
		IncompleteDetails *struct {
			Reason string `json:"reason"`
		} `json:"incomplete_details"`
		Error *struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
		Output []struct {
			Type      string `json:"type"`
			Role      string `json:"role"`
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
			Input     string `json:"input"`
			CallID    string `json:"call_id"`
			Summary   []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"summary"`
			Content []struct {
				Type    string `json:"type"`
				Text    string `json:"text"`
				Refusal string `json:"refusal"`
			} `json:"content"`
		} `json:"output"`
		Usage responsesUsagePayload `json:"usage"`
	}

	if err := json.Unmarshal(respBytes, &respObj); err != nil {
		return nil, fmt.Errorf("failed to parse [%s] Responses response: %w", prov.Name, err)
	}
	if respObj.Status == "failed" {
		msg := "response failed"
		if respObj.Error != nil && respObj.Error.Message != "" {
			msg = respObj.Error.Message
		}
		return nil, fmt.Errorf("[%s] Responses API failed: %s", prov.Name, msg)
	}

	cached := respObj.Usage.cachedTokens()
	reasoningToks := respObj.Usage.reasoningTokens()
	result := &model.ModelResult{
		InputTokens:     respObj.Usage.InputTokens,
		OutputTokens:    respObj.Usage.OutputTokens,
		CachedTokens:    cached,
		ReasoningTokens: reasoningToks,
		CacheHit:        cached > 0,
		ProviderUsed:    prov.Name,
	}

	var textParts []string
	var reasoningParts []string
	hasRefusal := false
	for _, item := range respObj.Output {
		switch item.Type {
		case "reasoning":
			for _, s := range item.Summary {
				if s.Text != "" {
					reasoningParts = append(reasoningParts, s.Text)
				}
			}
			for _, c := range item.Content {
				if c.Text != "" {
					reasoningParts = append(reasoningParts, c.Text)
				}
			}
		case "message":
			for _, c := range item.Content {
				if c.Type == "refusal" {
					hasRefusal = true
					if c.Refusal != "" {
						textParts = append(textParts, c.Refusal)
					}
				}
				if c.Text != "" {
					textParts = append(textParts, c.Text)
				}
			}
		case "function_call":
			callID := item.CallID
			if callID == "" {
				callID = nextCallID()
			}
			args := item.Arguments
			if strings.TrimSpace(args) == "" {
				args = "{}"
			}
			result.ToolCalls = append(result.ToolCalls, model.OpenAIToolCall{
				ID:   callID,
				Type: "function",
				Function: model.OpenAIFunctionCallDesc{
					Name:      item.Name,
					Arguments: args,
				},
			})
		case "custom_tool_call":
			callID := item.CallID
			if callID == "" {
				callID = nextCallID()
			}
			argsBytes, _ := json.Marshal(map[string]string{"input": item.Input})
			result.ToolCalls = append(result.ToolCalls, model.OpenAIToolCall{
				ID:   callID,
				Type: "function",
				Function: model.OpenAIFunctionCallDesc{
					Name:      item.Name,
					Arguments: string(argsBytes),
				},
			})
		}
	}
	result.Text = strings.Join(textParts, "")
	result.ReasoningText = strings.Join(reasoningParts, "")

	switch {
	case respObj.Status == "incomplete":
		if respObj.IncompleteDetails != nil && respObj.IncompleteDetails.Reason == "content_filter" {
			result.FinishReason = "content_filter"
		} else {
			result.FinishReason = "length"
		}
	case hasRefusal && len(result.ToolCalls) == 0:
		result.FinishReason = "content_filter"
	case len(result.ToolCalls) > 0:
		result.FinishReason = "tool_calls"
	default:
		result.FinishReason = "stop"
	}

	return result, nil
}

func (a *OpenAIResponsesAdapter) ExecuteStream(ctx context.Context, client *http.Client, prov config.ProviderConfig, targetModel string, req model.CodexRequest, onChunk func(chunk model.StreamChunk) error) (*model.ModelResult, error) {
	targetURL := resolveResponsesURL(prov.BaseURL)

	payload := buildOpenAIResponsesPayload(targetModel, req, true)
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}

	httpReq, err := http.NewRequestWithContext(ctx, "POST", targetURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(prov.APIKey) != "" {
		httpReq.Header.Set("Authorization", "Bearer "+strings.TrimSpace(prov.APIKey))
	}
	httpReq.Header.Set("Content-Type", "application/json")
	applyForwardUserAgent(ctx, httpReq)
	ApplyOpenCodeGoHeaders(ctx, httpReq)
	httpReq.Header.Set("Accept", "text/event-stream")

	resp, err := client.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("[%s] Responses API stream returned HTTP %d: %s", prov.Name, resp.StatusCode, readUpstreamErrorBody(resp.Body))
	}

	result := &model.ModelResult{
		ProviderUsed: prov.Name,
	}
	var fullText strings.Builder
	var fullReasoning strings.Builder
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)

	type pendingCall struct {
		id     string
		callID string
		typ    string
		name   string
		args   strings.Builder
		input  strings.Builder
		done   bool
	}
	var callOrder []string
	callsByItemID := map[string]*pendingCall{}

	emitCompletedCall := func(pc *pendingCall) error {
		if pc == nil || pc.done {
			return nil
		}
		pc.done = true
		callID := pc.callID
		if callID == "" {
			callID = nextCallID()
		}
		argsStr := pc.args.String()
		if pc.typ == "custom_tool_call" {
			b, _ := json.Marshal(map[string]string{"input": pc.input.String()})
			argsStr = string(b)
		} else {
			if strings.TrimSpace(argsStr) == "" {
				argsStr = "{}"
			}
			if !json.Valid([]byte(argsStr)) {
				return fmt.Errorf("upstream returned an incomplete tool call")
			}
		}
		tc := model.OpenAIToolCall{
			Index: len(result.ToolCalls),
			ID:    callID,
			Type:  "function",
			Function: model.OpenAIFunctionCallDesc{
				Name:      pc.name,
				Arguments: argsStr,
			},
		}
		result.ToolCalls = append(result.ToolCalls, tc)
		if onChunk != nil {
			if err := onChunk(model.StreamChunk{ToolCalls: []model.OpenAIToolCall{tc}}); err != nil {
				return err
			}
		}
		return nil
	}

	var currentEvent string
	completed := false
	isIncomplete := false
	incompleteReason := ""
	hasRefusal := false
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

		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "[DONE]" {
			break
		}
		if data == "" {
			continue
		}

		var eventPayload struct {
			Type   string `json:"type"`
			ItemID string `json:"item_id"`
			Delta  string `json:"delta"`
			Error  *struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
			Item struct {
				ID        string `json:"id"`
				CallID    string `json:"call_id"`
				Type      string `json:"type"`
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
				Input     string `json:"input"`
			} `json:"item"`
			Response struct {
				Status            string `json:"status"`
				IncompleteDetails *struct {
					Reason string `json:"reason"`
				} `json:"incomplete_details"`
				Error *struct {
					Code    string `json:"code"`
					Message string `json:"message"`
				} `json:"error"`
				Output []struct {
					ID        string `json:"id"`
					CallID    string `json:"call_id"`
					Type      string `json:"type"`
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
					Input     string `json:"input"`
					Summary   []struct {
						Text string `json:"text"`
					} `json:"summary"`
					Content []struct {
						Type    string `json:"type"`
						Text    string `json:"text"`
						Refusal string `json:"refusal"`
					} `json:"content"`
				} `json:"output"`
				Usage responsesUsagePayload `json:"usage"`
			} `json:"response"`
		}
		if err := json.Unmarshal([]byte(data), &eventPayload); err != nil {
			continue
		}

		evType := eventPayload.Type
		if evType == "" {
			evType = currentEvent
		}
		if evType == "" && (eventPayload.Error != nil || eventPayload.Response.Error != nil) {
			evType = "error"
		}

		switch evType {
		case "response.output_text.delta":
			if eventPayload.Delta != "" {
				fullText.WriteString(eventPayload.Delta)
				if onChunk != nil {
					if err := onChunk(model.StreamChunk{Text: eventPayload.Delta}); err != nil {
						return nil, err
					}
				}
			}
		case "response.refusal.delta":
			hasRefusal = true
			if eventPayload.Delta != "" {
				fullText.WriteString(eventPayload.Delta)
				if onChunk != nil {
					if err := onChunk(model.StreamChunk{Text: eventPayload.Delta}); err != nil {
						return nil, err
					}
				}
			}
		case "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
			if eventPayload.Delta != "" {
				fullReasoning.WriteString(eventPayload.Delta)
				if onChunk != nil {
					if err := onChunk(model.StreamChunk{ReasoningText: eventPayload.Delta}); err != nil {
						return nil, err
					}
				}
			}
		case "response.output_item.added":
			it := eventPayload.Item
			if (it.Type == "function_call" || it.Type == "custom_tool_call") && it.ID != "" {
				pc := &pendingCall{
					id:     it.ID,
					callID: it.CallID,
					typ:    it.Type,
					name:   it.Name,
				}
				if it.Arguments != "" {
					pc.args.WriteString(it.Arguments)
				}
				if it.Input != "" {
					pc.input.WriteString(it.Input)
				}
				callsByItemID[it.ID] = pc
				callOrder = append(callOrder, it.ID)
			}
		case "response.function_call_arguments.delta":
			if pc, ok := callsByItemID[eventPayload.ItemID]; ok && eventPayload.Delta != "" {
				pc.args.WriteString(eventPayload.Delta)
			}
		case "response.custom_tool_call_input.delta":
			if pc, ok := callsByItemID[eventPayload.ItemID]; ok && eventPayload.Delta != "" {
				pc.input.WriteString(eventPayload.Delta)
			}
		case "response.output_item.done":
			it := eventPayload.Item
			if it.Type == "function_call" || it.Type == "custom_tool_call" {
				pc, ok := callsByItemID[it.ID]
				if !ok {
					pc = &pendingCall{
						id:     it.ID,
						callID: it.CallID,
						typ:    it.Type,
						name:   it.Name,
					}
					if it.ID != "" {
						callsByItemID[it.ID] = pc
						callOrder = append(callOrder, it.ID)
					}
				}
				if it.CallID != "" {
					pc.callID = it.CallID
				}
				if it.Name != "" {
					pc.name = it.Name
				}
				if it.Arguments != "" {
					pc.args.Reset()
					pc.args.WriteString(it.Arguments)
				}
				if it.Input != "" {
					pc.input.Reset()
					pc.input.WriteString(it.Input)
				}
				if err := emitCompletedCall(pc); err != nil {
					return nil, err
				}
			}
		case "response.failed", "error":
			msg := "upstream response stream failed"
			if eventPayload.Response.Error != nil && eventPayload.Response.Error.Message != "" {
				msg = eventPayload.Response.Error.Message
			} else if eventPayload.Error != nil && eventPayload.Error.Message != "" {
				msg = eventPayload.Error.Message
			}
			return nil, fmt.Errorf("[%s] %s", prov.Name, msg)
		case "response.completed", "response.incomplete":
			completed = true
			if evType == "response.incomplete" || eventPayload.Response.Status == "incomplete" {
				isIncomplete = true
				if eventPayload.Response.IncompleteDetails != nil {
					incompleteReason = eventPayload.Response.IncompleteDetails.Reason
				}
			}
			// Fallback for upstreams that emit output only in the final completed snapshot without prior deltas.
			if len(eventPayload.Response.Output) > 0 {
				needReasoningFallback := fullReasoning.Len() == 0
				needTextFallback := fullText.Len() == 0
				for outIdx, outItem := range eventPayload.Response.Output {
					switch outItem.Type {
					case "reasoning":
						if needReasoningFallback {
							for _, s := range outItem.Summary {
								if s.Text != "" {
									fullReasoning.WriteString(s.Text)
									if onChunk != nil {
										if err := onChunk(model.StreamChunk{ReasoningText: s.Text}); err != nil {
											return nil, err
										}
									}
								}
							}
						}
					case "message":
						if needTextFallback {
							for _, c := range outItem.Content {
								if c.Type == "refusal" {
									hasRefusal = true
									if c.Refusal != "" {
										fullText.WriteString(c.Refusal)
										if onChunk != nil {
											if err := onChunk(model.StreamChunk{Text: c.Refusal}); err != nil {
												return nil, err
											}
										}
									}
								}
								if c.Text != "" {
									fullText.WriteString(c.Text)
									if onChunk != nil {
										if err := onChunk(model.StreamChunk{Text: c.Text}); err != nil {
											return nil, err
										}
									}
								}
							}
						}
					case "function_call", "custom_tool_call":
						alreadyTracked := false
						if outItem.ID != "" {
							_, alreadyTracked = callsByItemID[outItem.ID]
						}
						if !alreadyTracked && outItem.CallID != "" {
							for _, existing := range callsByItemID {
								if existing != nil && existing.callID == outItem.CallID {
									alreadyTracked = true
									break
								}
							}
						}
						if alreadyTracked {
							continue
						}
						key := outItem.ID
						if key == "" {
							key = outItem.CallID
						}
						if key == "" {
							key = fmt.Sprintf("completed_call_%d", outIdx)
						}
						if key != "" {
							if _, seen := callsByItemID[key]; !seen {
								pc := &pendingCall{
									id:     key,
									callID: outItem.CallID,
									typ:    outItem.Type,
									name:   outItem.Name,
								}
								pc.args.WriteString(outItem.Arguments)
								pc.input.WriteString(outItem.Input)
								callsByItemID[key] = pc
								callOrder = append(callOrder, key)
							}
						}
					}
				}
			}
		}

		u := eventPayload.Response.Usage
		if u.InputTokens > 0 {
			result.InputTokens = u.InputTokens
		}
		if u.OutputTokens > 0 {
			result.OutputTokens = u.OutputTokens
		}
		if cached := u.cachedTokens(); cached > 0 {
			result.CachedTokens = cached
			result.CacheHit = true
		}
		if rToks := u.reasoningTokens(); rToks > 0 {
			result.ReasoningTokens = rToks
		}
		currentEvent = ""
	}

	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if !completed {
		return nil, fmt.Errorf("upstream stream ended before response.completed")
	}
	for _, id := range callOrder {
		if pc := callsByItemID[id]; pc != nil && !pc.done {
			if err := emitCompletedCall(pc); err != nil {
				return nil, err
			}
		}
	}
	switch {
	case isIncomplete:
		if incompleteReason == "content_filter" {
			result.FinishReason = "content_filter"
		} else {
			result.FinishReason = "length"
		}
	case hasRefusal && len(result.ToolCalls) == 0:
		result.FinishReason = "content_filter"
	case len(result.ToolCalls) > 0:
		result.FinishReason = "tool_calls"
	default:
		result.FinishReason = "stop"
	}

	result.Text = fullText.String()
	result.ReasoningText = fullReasoning.String()
	return result, nil
}
