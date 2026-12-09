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

type OpenAICompatibleAdapter struct{}

// IsGroqGPTOSS reports whether the upstream target is an OpenAI gpt-oss model on Groq,
// which natively supports Groq's server-side {"type":"browser_search"} built-in tool.
func IsGroqGPTOSS(baseURL, targetModel string) bool {
	if !strings.Contains(strings.ToLower(strings.TrimSpace(targetModel)), "gpt-oss") {
		return false
	}
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	return host == "api.groq.com" || strings.HasSuffix(host, ".groq.com")
}

func resolveChatCompletionsURL(baseURL string) string {
	if baseURL == "" {
		baseURL = "https://api.openai.com/v1"
	}
	baseURL = strings.TrimRight(baseURL, "/")
	if strings.HasSuffix(baseURL, "/chat/completions") {
		return baseURL
	}
	return baseURL + "/chat/completions"
}

func extractThoughtSignatureFromExtra(extra map[string]interface{}) string {
	if len(extra) == 0 {
		return ""
	}
	if googleMap, ok := extra["google"].(map[string]interface{}); ok {
		if sig, ok := googleMap["thought_signature"].(string); ok && sig != "" {
			return sig
		}
		if sig, ok := googleMap["thoughtSignature"].(string); ok && sig != "" {
			return sig
		}
	}
	if sig, ok := extra["thought_signature"].(string); ok && sig != "" {
		return sig
	}
	return ""
}

func mergeExtraContent(dst, src map[string]interface{}) map[string]interface{} {
	if len(src) == 0 {
		return dst
	}
	if dst == nil {
		dst = make(map[string]interface{}, len(src))
	}
	for k, v := range src {
		if srcSub, ok := v.(map[string]interface{}); ok {
			dstSub, _ := dst[k].(map[string]interface{})
			dst[k] = mergeExtraContent(dstSub, srcSub)
			continue
		}
		dst[k] = v
	}
	return dst
}

func rememberOpenAICompatToolSignatures(calls []model.OpenAIToolCall, providerName, modelName string) {
	for _, tc := range calls {
		if tc.ID == "" {
			continue
		}
		if sig := extractThoughtSignatureFromExtra(tc.ExtraContent); sig != "" {
			rememberGeminiCallWithOrigin(tc.ID, model.GeminiPart{
				ThoughtSignature: sig,
				FunctionCall: &model.GeminiFunctionCall{
					ID:   tc.ID,
					Name: tc.Function.Name,
				},
			}, providerName, modelName)
		}
	}
}

func SanitizeOpenAIFunctionName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return "fn_unnamed"
	}
	var b strings.Builder
	for i, r := range name {
		isAlpha := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
		isDigit := (r >= '0' && r <= '9')
		isAllowedSpecial := r == '_' || r == '-'

		if i == 0 {
			if isAlpha || r == '_' {
				b.WriteRune(r)
			} else if isDigit || isAllowedSpecial {
				b.WriteString("fn_")
				b.WriteRune(r)
			} else {
				b.WriteString("fn_")
			}
		} else {
			if isAlpha || isDigit || isAllowedSpecial {
				b.WriteRune(r)
			} else {
				b.WriteRune('_')
			}
		}
	}
	res := b.String()
	if len(res) > 64 {
		res = res[:64]
	}
	return res
}

func normalizeOpenAIChatMessages(rawMsgs []model.ChatMessage, targetModel string) []model.ChatMessage {
	return normalizeOpenAIChatMessagesForProvider(rawMsgs, "", targetModel, nil)
}

func normalizeOpenAIChatMessagesForProvider(rawMsgs []model.ChatMessage, providerName, targetModel string, origToSanitized map[string]string) []model.ChatMessage {
	if len(rawMsgs) == 0 {
		return rawMsgs
	}
	cleanTarget := NormalizeModel(targetModel)
	isGeminiTarget := strings.Contains(strings.ToLower(targetModel), "gemini")
	merged := make([]model.ChatMessage, 0, len(rawMsgs))
	for _, m := range rawMsgs {
		msg := m
		if len(msg.ToolCalls) > 0 {
			copiedCalls := make([]model.OpenAIToolCall, len(msg.ToolCalls))
			copy(copiedCalls, msg.ToolCalls)
			if isGeminiTarget {
				for i := range copiedCalls {
					if extractThoughtSignatureFromExtra(copiedCalls[i].ExtraContent) != "" {
						continue
					}
					saved, savedProv, savedMdl := recalledGeminiCallWithOrigin(copiedCalls[i].ID)
					sameOrigin := (providerName == "" || savedProv == "" || savedProv == providerName) &&
						(savedMdl == "" || savedMdl == cleanTarget)
					if sameOrigin && saved.ThoughtSignature != "" {
						copiedCalls[i].ExtraContent = map[string]interface{}{
							"google": map[string]interface{}{
								"thought_signature": saved.ThoughtSignature,
							},
						}
					}
				}
			} else {
				for i := range copiedCalls {
					copiedCalls[i].ExtraContent = nil
				}
			}
			if len(origToSanitized) > 0 {
				for i := range copiedCalls {
					if san, ok := origToSanitized[copiedCalls[i].Function.Name]; ok {
						copiedCalls[i].Function.Name = san
					}
				}
			}
			msg.ToolCalls = copiedCalls
		}

		// Merge adjacent assistant turns when either carries tool_calls so tool responses immediately follow.
		if len(merged) > 0 &&
			merged[len(merged)-1].Role == "assistant" &&
			msg.Role == "assistant" &&
			(len(merged[len(merged)-1].ToolCalls) > 0 || len(msg.ToolCalls) > 0) {
			prev := &merged[len(merged)-1]
			if msg.Content != "" {
				if prev.Content == "" {
					prev.Content = msg.Content
				} else {
					prev.Content = prev.Content + "\n" + msg.Content
				}
			}
			if len(msg.Parts) > 0 {
				prev.Parts = append(prev.Parts, msg.Parts...)
			}
			if len(msg.ToolCalls) > 0 {
				prev.ToolCalls = append(prev.ToolCalls, msg.ToolCalls...)
			}
			continue
		}

		// Merge adjacent multimodal user turns split from flat Responses API input.
		if len(merged) > 0 &&
			merged[len(merged)-1].Role == "user" &&
			msg.Role == "user" &&
			len(merged[len(merged)-1].Parts) > 0 &&
			len(msg.Parts) > 0 {
			prev := &merged[len(merged)-1]
			prev.Parts = append(prev.Parts, msg.Parts...)
			if msg.Content != "" {
				if prev.Content == "" {
					prev.Content = msg.Content
				} else {
					prev.Content = prev.Content + "\n" + msg.Content
				}
			}
			continue
		}
		merged = append(merged, msg)
	}
	return merged
}

func buildOpenAIChatPayload(targetModel string, req model.CodexRequest, stream bool) map[string]interface{} {
	return buildOpenAIChatPayloadForProvider("", targetModel, req, stream)
}

func buildOpenAIChatPayloadForProvider(providerName, targetModel string, req model.CodexRequest, stream bool) map[string]interface{} {
	payload, _ := buildOpenAIChatPayloadWithOptions(providerName, targetModel, req, stream)
	return payload
}

func buildOpenAIChatPayloadWithOptions(providerName, targetModel string, req model.CodexRequest, stream bool) (map[string]interface{}, map[string]string) {
	return buildOpenAIChatPayloadWithTarget(providerName, "", targetModel, req, stream)
}

func buildOpenAIChatPayloadWithTarget(providerName, baseURL, targetModel string, req model.CodexRequest, stream bool) (map[string]interface{}, map[string]string) {
	origToSanitized := make(map[string]string)
	sanitizedToOrig := make(map[string]string)
	usedSanitized := make(map[string]bool)

	for _, t := range req.Tools {
		fnName := strings.TrimSpace(t.Function.Name)
		if fnName == "" {
			continue
		}
		if _, exists := origToSanitized[fnName]; exists {
			continue
		}
		san := SanitizeOpenAIFunctionName(fnName)
		if usedSanitized[san] {
			for suffix := 2; ; suffix++ {
				cand := fmt.Sprintf("%s_%d", san, suffix)
				if len(cand) > 64 {
					cand = fmt.Sprintf("%.*s_%d", 64-len(fmt.Sprintf("_%d", suffix)), san, suffix)
				}
				if !usedSanitized[cand] {
					san = cand
					break
				}
			}
		}
		usedSanitized[san] = true
		origToSanitized[fnName] = san
		sanitizedToOrig[san] = fnName
	}

	messages := normalizeOpenAIChatMessagesForProvider(RequestMessages(req), providerName, targetModel, origToSanitized)

	payload := map[string]interface{}{
		"model":    targetModel,
		"messages": messages,
		"stream":   stream,
	}
	if stream {
		payload["stream_options"] = map[string]interface{}{
			"include_usage": true,
		}
	}

	isReasoning := isOpenAIReasoningModelName(targetModel)
	if req.MaxOutputTokens > 0 {
		if isReasoning {
			payload["max_completion_tokens"] = req.MaxOutputTokens
		} else {
			payload["max_tokens"] = req.MaxOutputTokens
		}
	} else if req.MaxCompletionTokens > 0 {
		payload["max_completion_tokens"] = req.MaxCompletionTokens
	} else if req.MaxTokens > 0 {
		if isReasoning {
			payload["max_completion_tokens"] = req.MaxTokens
		} else {
			payload["max_tokens"] = req.MaxTokens
		}
	}
	if IsProbeRequest(req) {
		if isReasoning {
			delete(payload, "max_tokens")
			payload["max_completion_tokens"] = 16
		} else {
			delete(payload, "max_completion_tokens")
			payload["max_tokens"] = 4
		}
	}

	if req.TopP != nil {
		payload["top_p"] = *req.TopP
	}

	if len(req.Tools) > 0 {
		var validTools []model.OpenAITool
		hasWebSearch := false
		for _, t := range req.Tools {
			if t.Type == "web_search" || t.Type == "google_search" || strings.HasPrefix(t.Type, "web_search_preview") {
				hasWebSearch = true
				continue
			}
			if strings.TrimSpace(t.Function.Name) == "" {
				continue
			}
			cleanTool := t
			if san, ok := origToSanitized[cleanTool.Function.Name]; ok {
				cleanTool.Function.Name = san
			}
			if cleanTool.Type == "custom" && cleanTool.Function.Parameters == nil {
				cleanTool.Function.Parameters = cleanTool.SynthesizedCustomParameters()
			} else if cleanTool.Function.Parameters == nil {
				cleanTool.Function.Parameters = map[string]interface{}{
					"type":       "object",
					"properties": map[string]interface{}{},
				}
			}
			validTools = append(validTools, cleanTool)
		}
		if len(validTools) > 0 {
			payload["tools"] = validTools
			if len(req.ToolChoice) > 0 {
				var choice struct {
					Type     string `json:"type"`
					Name     string `json:"name"`
					Function *struct {
						Name string `json:"name"`
					} `json:"function"`
				}
				if json.Unmarshal(req.ToolChoice, &choice) == nil && choice.Type != "" {
					chosenName := choice.Name
					if chosenName == "" && choice.Function != nil {
						chosenName = choice.Function.Name
					}
					if chosenName != "" {
						if san, ok := origToSanitized[chosenName]; ok {
							chosenName = san
						}
						payload["tool_choice"] = map[string]interface{}{
							"type":     "function",
							"function": map[string]string{"name": chosenName},
						}
					} else if choice.Function == nil && (choice.Type == "auto" || choice.Type == "none" || choice.Type == "required") {
						payload["tool_choice"] = choice.Type
					} else {
						payload["tool_choice"] = req.ToolChoice
					}
				} else {
					payload["tool_choice"] = req.ToolChoice
				}
			}
		} else if hasWebSearch && IsGroqGPTOSS(baseURL, targetModel) && len(req.ResponseFormat) == 0 && len(req.Text) == 0 {
			// Groq gpt-oss models support server-side browser_search (incompatible with response_format).
			// Honor explicit tool_choice="none" by leaving tools omitted; otherwise send browser_search
			// so Groq does not reject a search prompt with "Tool choice is none, but model called a tool".
			explicitNone := false
			forwardedChoice := ""
			if len(req.ToolChoice) > 0 {
				var choiceStr string
				var choiceObj struct {
					Type string `json:"type"`
				}
				if json.Unmarshal(req.ToolChoice, &choiceStr) == nil {
					switch choiceStr {
					case "none":
						explicitNone = true
					case "auto", "required":
						forwardedChoice = choiceStr
					}
				} else if json.Unmarshal(req.ToolChoice, &choiceObj) == nil {
					switch choiceObj.Type {
					case "none":
						explicitNone = true
					case "auto", "required":
						forwardedChoice = choiceObj.Type
					}
				}
			}
			if !explicitNone {
				payload["tools"] = []map[string]interface{}{{"type": "browser_search"}}
				if forwardedChoice != "" {
					payload["tool_choice"] = forwardedChoice
				}
			}
		}
	}

	if req.Temperature != nil && !isReasoning {
		payload["temperature"] = *req.Temperature
	}

	if len(req.ResponseFormat) > 0 {
		var rf interface{}
		if json.Unmarshal(req.ResponseFormat, &rf) == nil && rf != nil {
			payload["response_format"] = rf
		}
	} else if len(req.Text) > 0 {
		var textCfg struct {
			Format map[string]interface{} `json:"format"`
		}
		if json.Unmarshal(req.Text, &textCfg) == nil && textCfg.Format != nil {
			fType, _ := textCfg.Format["type"].(string)
			switch fType {
			case "json_object", "text":
				payload["response_format"] = map[string]interface{}{"type": fType}
			case "json_schema":
				jsObj := map[string]interface{}{}
				for _, k := range []string{"name", "schema", "strict", "description"} {
					if v, ok := textCfg.Format[k]; ok {
						jsObj[k] = v
					}
				}
				if _, ok := jsObj["name"]; !ok {
					jsObj["name"] = "response"
				}
				payload["response_format"] = map[string]interface{}{
					"type":        "json_schema",
					"json_schema": jsObj,
				}
			}
		}
	}

	if len(req.StopSequences) > 0 {
		payload["stop"] = req.StopSequences
	} else if len(req.Stop) > 0 {
		var st interface{}
		if json.Unmarshal(req.Stop, &st) == nil && st != nil {
			payload["stop"] = st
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
	if IsProbeRequest(req) {
		if isOpenAIReasoningModelName(targetModel) || effort != "" {
			effort = "low"
		}
	}
	if effort != "" {
		payload["reasoning_effort"] = effort
	}

	return payload, sanitizedToOrig
}

func (a *OpenAICompatibleAdapter) Execute(ctx context.Context, client *http.Client, prov config.ProviderConfig, targetModel string, req model.CodexRequest) (*model.ModelResult, error) {
	targetURL := resolveChatCompletionsURL(prov.BaseURL)

	payload, nameMap := buildOpenAIChatPayloadWithTarget(prov.Name, prov.BaseURL, targetModel, req, false)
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
		return nil, fmt.Errorf("[%s] returned HTTP %d: %s", prov.Name, resp.StatusCode, readUpstreamErrorBody(resp.Body))
	}
	respBytes, err := readUpstreamBody(resp.Body, maxUpstreamResponseBytes)
	if err != nil {
		return nil, fmt.Errorf("[%s] failed to read response: %w", prov.Name, err)
	}

	if err := checkUpstreamJSON(respBytes); err != nil {
		return nil, err
	}
	var chatResp struct {
		Choices []struct {
			FinishReason string `json:"finish_reason"`
			Message      struct {
				Role             string                 `json:"role"`
				Content          string                 `json:"content"`
				ReasoningContent string                 `json:"reasoning_content"`
				Reasoning        string                 `json:"reasoning"`
				ToolCalls        []model.OpenAIToolCall `json:"tool_calls"`
			} `json:"message"`
		} `json:"choices"`
		Usage struct {
			PromptTokens            int `json:"prompt_tokens"`
			CompletionTokens        int `json:"completion_tokens"`
			PromptTokensDetails     struct {
				CachedTokens int `json:"cached_tokens"`
			} `json:"prompt_tokens_details"`
			CompletionTokensDetails struct {
				ReasoningTokens int `json:"reasoning_tokens"`
			} `json:"completion_tokens_details"`
		} `json:"usage"`
	}

	if err := json.Unmarshal(respBytes, &chatResp); err != nil {
		return nil, fmt.Errorf("failed to parse [%s] response: %w", prov.Name, err)
	}

	result := &model.ModelResult{
		InputTokens:     chatResp.Usage.PromptTokens,
		OutputTokens:    chatResp.Usage.CompletionTokens,
		CachedTokens:    chatResp.Usage.PromptTokensDetails.CachedTokens,
		ReasoningTokens: chatResp.Usage.CompletionTokensDetails.ReasoningTokens,
		CacheHit:        chatResp.Usage.PromptTokensDetails.CachedTokens > 0,
		ProviderUsed:    prov.Name,
	}

	if len(chatResp.Choices) > 0 {
		msg := chatResp.Choices[0].Message
		result.Text = msg.Content
		if msg.ReasoningContent != "" {
			result.ReasoningText = msg.ReasoningContent
		} else if msg.Reasoning != "" {
			result.ReasoningText = msg.Reasoning
		}
		for i := range msg.ToolCalls {
			if orig, ok := nameMap[msg.ToolCalls[i].Function.Name]; ok {
				msg.ToolCalls[i].Function.Name = orig
			}
			if msg.ToolCalls[i].ID == "" {
				msg.ToolCalls[i].ID = nextCallID()
			}
			if msg.ToolCalls[i].Type == "" {
				msg.ToolCalls[i].Type = "function"
			}
			if strings.TrimSpace(msg.ToolCalls[i].Function.Arguments) == "" {
				msg.ToolCalls[i].Function.Arguments = "{}"
			}
		}
		result.ToolCalls = msg.ToolCalls
		rememberOpenAICompatToolSignatures(result.ToolCalls, prov.Name, targetModel)
		if chatResp.Choices[0].FinishReason != "" {
			rLower := strings.ToLower(chatResp.Choices[0].FinishReason)
			if rLower == "function_call" {
				rLower = "tool_calls"
			}
			result.FinishReason = rLower
		}
		if len(result.ToolCalls) > 0 && (result.FinishReason == "" || result.FinishReason == "stop") {
			result.FinishReason = "tool_calls"
		}
	}

	return result, nil
}

func (a *OpenAICompatibleAdapter) ExecuteStream(ctx context.Context, client *http.Client, prov config.ProviderConfig, targetModel string, req model.CodexRequest, onChunk func(chunk model.StreamChunk) error) (*model.ModelResult, error) {
	targetURL := resolveChatCompletionsURL(prov.BaseURL)

	payload, nameMap := buildOpenAIChatPayloadWithTarget(prov.Name, prov.BaseURL, targetModel, req, true)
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
		return nil, fmt.Errorf("[%s] returned HTTP %d: %s", prov.Name, resp.StatusCode, readUpstreamErrorBody(resp.Body))
	}

	finalRes := &model.ModelResult{
		ProviderUsed: prov.Name,
	}

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 4096), 16*1024*1024)
	positions := map[int]int{}
	completed := false
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		raw := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if raw == "[DONE]" {
			completed = true
			break
		}
		if raw == "" {
			continue
		}

		if err := checkUpstreamJSON([]byte(raw)); err != nil {
			return nil, err
		}
		var chunk struct {
			Choices []struct {
				FinishReason string `json:"finish_reason"`
				Delta        struct {
					Content          string                 `json:"content"`
					ReasoningContent string                 `json:"reasoning_content"`
					Reasoning        string                 `json:"reasoning"`
					ToolCalls        []model.OpenAIToolCall `json:"tool_calls"`
				} `json:"delta"`
			} `json:"choices"`
			Usage *struct {
				PromptTokens            int `json:"prompt_tokens"`
				CompletionTokens        int `json:"completion_tokens"`
				PromptTokensDetails     struct {
					CachedTokens int `json:"cached_tokens"`
				} `json:"prompt_tokens_details"`
				CompletionTokensDetails struct {
					ReasoningTokens int `json:"reasoning_tokens"`
				} `json:"completion_tokens_details"`
			} `json:"usage"`
		}

		if err := json.Unmarshal([]byte(raw), &chunk); err == nil {
			deltaChunk := model.StreamChunk{}
			if len(chunk.Choices) > 0 {
				if reason := chunk.Choices[0].FinishReason; reason != "" {
					rLower := strings.ToLower(reason)
					switch rLower {
					case "function_call":
						rLower = "tool_calls"
					case "end_turn", "stop_sequence", "eos":
						rLower = "stop"
					}
					finalRes.FinishReason = rLower
					if rLower != "stop" && rLower != "tool_calls" && rLower != "length" && rLower != "max_tokens" && rLower != "content_filter" {
						return nil, fmt.Errorf("upstream stopped: %s", reason)
					}
				}
				rDelta := chunk.Choices[0].Delta.ReasoningContent
				if rDelta == "" {
					rDelta = chunk.Choices[0].Delta.Reasoning
				}
				if rDelta != "" {
					deltaChunk.ReasoningText = rDelta
					finalRes.ReasoningText += deltaChunk.ReasoningText
				}
				if chunk.Choices[0].Delta.Content != "" {
					deltaChunk.Text = chunk.Choices[0].Delta.Content
					finalRes.Text += deltaChunk.Text
				}
				if len(chunk.Choices[0].Delta.ToolCalls) > 0 {
					deltaChunk.ToolCalls = chunk.Choices[0].Delta.ToolCalls
					for _, tc := range deltaChunk.ToolCalls {
						pos, ok := positions[tc.Index]
						if !ok {
							pos = len(finalRes.ToolCalls)
							positions[tc.Index] = pos
							finalRes.ToolCalls = append(finalRes.ToolCalls, model.OpenAIToolCall{Index: tc.Index})
						}
						dst := &finalRes.ToolCalls[pos]
						if tc.ID != "" {
							dst.ID = tc.ID
						}
						if tc.Type != "" {
							dst.Type = tc.Type
						}
						dst.Function.Name += tc.Function.Name
						dst.Function.Arguments += tc.Function.Arguments
						if len(tc.ExtraContent) > 0 {
							dst.ExtraContent = mergeExtraContent(dst.ExtraContent, tc.ExtraContent)
						}
					}
				}
			}
			if chunk.Usage != nil {
				finalRes.InputTokens = chunk.Usage.PromptTokens
				finalRes.OutputTokens = chunk.Usage.CompletionTokens
				finalRes.CachedTokens = chunk.Usage.PromptTokensDetails.CachedTokens
				finalRes.ReasoningTokens = chunk.Usage.CompletionTokensDetails.ReasoningTokens
				finalRes.CacheHit = finalRes.CachedTokens > 0
			}
			deltaChunk.ToolCalls = nil // Emit complete calls after all argument fragments arrive.
			if (deltaChunk.Text != "" || deltaChunk.ReasoningText != "" || len(deltaChunk.ToolCalls) > 0) && onChunk != nil {
				if err := onChunk(deltaChunk); err != nil {
					return nil, err
				}
			}
		}
	}

	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if !completed && finalRes.FinishReason == "" {
		return nil, fmt.Errorf("upstream stream ended before [DONE]")
	}
	for i := range finalRes.ToolCalls {
		if orig, ok := nameMap[finalRes.ToolCalls[i].Function.Name]; ok {
			finalRes.ToolCalls[i].Function.Name = orig
		}
		if finalRes.ToolCalls[i].ID == "" {
			finalRes.ToolCalls[i].ID = nextCallID()
		}
		if finalRes.ToolCalls[i].Type == "" {
			finalRes.ToolCalls[i].Type = "function"
		}
		if strings.TrimSpace(finalRes.ToolCalls[i].Function.Arguments) == "" {
			finalRes.ToolCalls[i].Function.Arguments = "{}"
		}
		call := finalRes.ToolCalls[i]
		if strings.TrimSpace(call.Function.Name) == "" || !json.Valid([]byte(call.Function.Arguments)) {
			return nil, fmt.Errorf("upstream returned an incomplete tool call")
		}
	}
	if len(finalRes.ToolCalls) > 0 && (finalRes.FinishReason == "" || finalRes.FinishReason == "stop") {
		finalRes.FinishReason = "tool_calls"
	}
	rememberOpenAICompatToolSignatures(finalRes.ToolCalls, prov.Name, targetModel)
	if len(finalRes.ToolCalls) > 0 && onChunk != nil {
		if err := onChunk(model.StreamChunk{ToolCalls: finalRes.ToolCalls}); err != nil {
			return nil, err
		}
	}
	return finalRes, nil
}
