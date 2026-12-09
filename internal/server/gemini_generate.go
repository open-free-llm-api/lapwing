package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/open-free-llm-api/lapwing/internal/adapter"
	"github.com/open-free-llm-api/lapwing/internal/model"
	"github.com/open-free-llm-api/lapwing/internal/telemetry"
)

type geminiInboundRequest struct {
	SystemInstruction    *geminiInboundContent `json:"systemInstruction,omitempty"`
	SystemInstructionSnk *geminiInboundContent `json:"system_instruction,omitempty"`
	Contents             []geminiInboundContent `json:"contents"`
	Tools                []geminiInboundTool    `json:"tools,omitempty"`
	ToolConfig           *geminiInboundToolCfg  `json:"toolConfig,omitempty"`
	ToolConfigSnk        *geminiInboundToolCfg  `json:"tool_config,omitempty"`
	GenerationConfig     *geminiInboundGenCfg   `json:"generationConfig,omitempty"`
	GenerationConfigSnk  *geminiInboundGenCfg   `json:"generation_config,omitempty"`
}

func (r *geminiInboundRequest) effectiveSystemInstruction() *geminiInboundContent {
	if r.SystemInstruction != nil {
		return r.SystemInstruction
	}
	return r.SystemInstructionSnk
}

func (r *geminiInboundRequest) effectiveToolConfig() *geminiInboundToolCfg {
	if r.ToolConfig != nil {
		return r.ToolConfig
	}
	return r.ToolConfigSnk
}

func (r *geminiInboundRequest) effectiveGenerationConfig() *geminiInboundGenCfg {
	if r.GenerationConfig != nil {
		return r.GenerationConfig
	}
	return r.GenerationConfigSnk
}

type geminiInboundContent struct {
	Role  string              `json:"role,omitempty"`
	Parts []geminiInboundPart `json:"parts"`
}

type geminiInboundInlineData struct {
	MimeType    string `json:"mimeType,omitempty"`
	MimeTypeSnk string `json:"mime_type,omitempty"`
	Data        string `json:"data,omitempty"`
}

func (d *geminiInboundInlineData) effectiveMimeType() string {
	if d.MimeType != "" {
		return d.MimeType
	}
	return d.MimeTypeSnk
}

type geminiInboundFileData struct {
	MimeType    string `json:"mimeType,omitempty"`
	MimeTypeSnk string `json:"mime_type,omitempty"`
	FileURI     string `json:"fileUri,omitempty"`
	FileURISnk  string `json:"file_uri,omitempty"`
}

func (d *geminiInboundFileData) effectiveMimeType() string {
	if d.MimeType != "" {
		return d.MimeType
	}
	return d.MimeTypeSnk
}

func (d *geminiInboundFileData) effectiveFileURI() string {
	if d.FileURI != "" {
		return d.FileURI
	}
	return d.FileURISnk
}

type geminiInboundFunctionCall struct {
	ID   string                 `json:"id,omitempty"`
	Name string                 `json:"name"`
	Args map[string]interface{} `json:"args,omitempty"`
}

type geminiInboundFunctionResponse struct {
	ID       string                 `json:"id,omitempty"`
	Name     string                 `json:"name"`
	Response map[string]interface{} `json:"response,omitempty"`
	Parts    []geminiInboundPart    `json:"parts,omitempty"`
}

type geminiInboundPart struct {
	Text                string                         `json:"text,omitempty"`
	Thought             bool                           `json:"thought,omitempty"`
	ThoughtSignature    string                         `json:"thoughtSignature,omitempty"`
	ThoughtSignatureSnk string                         `json:"thought_signature,omitempty"`
	InlineData          *geminiInboundInlineData       `json:"inlineData,omitempty"`
	InlineDataSnk       *geminiInboundInlineData       `json:"inline_data,omitempty"`
	FileData            *geminiInboundFileData         `json:"fileData,omitempty"`
	FileDataSnk         *geminiInboundFileData         `json:"file_data,omitempty"`
	FunctionCall        *geminiInboundFunctionCall     `json:"functionCall,omitempty"`
	FunctionCallSnk     *geminiInboundFunctionCall     `json:"function_call,omitempty"`
	FunctionResponse    *geminiInboundFunctionResponse `json:"functionResponse,omitempty"`
	FunctionResponseSnk *geminiInboundFunctionResponse `json:"function_response,omitempty"`
}

func (p *geminiInboundPart) effectiveThoughtSignature() string {
	if p.ThoughtSignature != "" {
		return p.ThoughtSignature
	}
	return p.ThoughtSignatureSnk
}

func (p *geminiInboundPart) effectiveInlineData() *geminiInboundInlineData {
	if p.InlineData != nil {
		return p.InlineData
	}
	return p.InlineDataSnk
}

func (p *geminiInboundPart) effectiveFileData() *geminiInboundFileData {
	if p.FileData != nil {
		return p.FileData
	}
	return p.FileDataSnk
}

func (p *geminiInboundPart) effectiveFunctionCall() *geminiInboundFunctionCall {
	if p.FunctionCall != nil {
		return p.FunctionCall
	}
	return p.FunctionCallSnk
}

func (p *geminiInboundPart) effectiveFunctionResponse() *geminiInboundFunctionResponse {
	if p.FunctionResponse != nil {
		return p.FunctionResponse
	}
	return p.FunctionResponseSnk
}

type geminiInboundFuncDecl struct {
	Name                    string                 `json:"name"`
	Description             string                 `json:"description,omitempty"`
	Parameters              map[string]interface{} `json:"parameters,omitempty"`
	ParametersJSONSchema    map[string]interface{} `json:"parametersJsonSchema,omitempty"`
	ParametersJSONSchemaSnk map[string]interface{} `json:"parameters_json_schema,omitempty"`
}

func (d *geminiInboundFuncDecl) effectiveParameters() map[string]interface{} {
	if d.Parameters != nil {
		return d.Parameters
	}
	if d.ParametersJSONSchema != nil {
		return d.ParametersJSONSchema
	}
	return d.ParametersJSONSchemaSnk
}

type geminiInboundTool struct {
	FunctionDeclarations    []geminiInboundFuncDecl `json:"functionDeclarations,omitempty"`
	FunctionDeclarationsSnk []geminiInboundFuncDecl `json:"function_declarations,omitempty"`
	GoogleSearch            json.RawMessage         `json:"googleSearch,omitempty"`
	GoogleSearchSnk         json.RawMessage         `json:"google_search,omitempty"`
	GoogleSearchRet         json.RawMessage         `json:"googleSearchRetrieval,omitempty"`
	GoogleSearchRetSnk      json.RawMessage         `json:"google_search_retrieval,omitempty"`
}

func (t *geminiInboundTool) effectiveFunctionDeclarations() []geminiInboundFuncDecl {
	if len(t.FunctionDeclarations) > 0 {
		return t.FunctionDeclarations
	}
	return t.FunctionDeclarationsSnk
}

func (t *geminiInboundTool) hasGoogleSearch() bool {
	for _, raw := range []json.RawMessage{t.GoogleSearch, t.GoogleSearchSnk, t.GoogleSearchRet, t.GoogleSearchRetSnk} {
		s := strings.TrimSpace(string(raw))
		if s != "" && s != "null" {
			return true
		}
	}
	return false
}

type geminiInboundFuncCallingCfg struct {
	Mode                    string   `json:"mode,omitempty"`
	AllowedFunctionNames    []string `json:"allowedFunctionNames,omitempty"`
	AllowedFunctionNamesSnk []string `json:"allowed_function_names,omitempty"`
}

func (c *geminiInboundFuncCallingCfg) effectiveAllowedNames() []string {
	if len(c.AllowedFunctionNames) > 0 {
		return c.AllowedFunctionNames
	}
	return c.AllowedFunctionNamesSnk
}

type geminiInboundToolCfg struct {
	FunctionCallingConfig    *geminiInboundFuncCallingCfg `json:"functionCallingConfig,omitempty"`
	FunctionCallingConfigSnk *geminiInboundFuncCallingCfg `json:"function_calling_config,omitempty"`
}

func (c *geminiInboundToolCfg) effectiveFunctionCallingConfig() *geminiInboundFuncCallingCfg {
	if c.FunctionCallingConfig != nil {
		return c.FunctionCallingConfig
	}
	return c.FunctionCallingConfigSnk
}

type geminiInboundThinkingCfg struct {
	ThinkingBudget     *int   `json:"thinkingBudget,omitempty"`
	ThinkingBudgetSnk  *int   `json:"thinking_budget,omitempty"`
	ThinkingLevel      string `json:"thinkingLevel,omitempty"`
	ThinkingLevelSnk   string `json:"thinking_level,omitempty"`
	IncludeThoughts    *bool  `json:"includeThoughts,omitempty"`
	IncludeThoughtsSnk *bool  `json:"include_thoughts,omitempty"`
}

func (t *geminiInboundThinkingCfg) effectiveBudget() *int {
	if t.ThinkingBudget != nil {
		return t.ThinkingBudget
	}
	return t.ThinkingBudgetSnk
}

func (t *geminiInboundThinkingCfg) effectiveLevel() string {
	if t.ThinkingLevel != "" {
		return t.ThinkingLevel
	}
	return t.ThinkingLevelSnk
}

type geminiInboundGenCfg struct {
	Temperature         *float64                  `json:"temperature,omitempty"`
	TopP                *float64                  `json:"topP,omitempty"`
	TopPSnk             *float64                  `json:"top_p,omitempty"`
	MaxOutputTokens     int                       `json:"maxOutputTokens,omitempty"`
	MaxOutputTokensSnk  int                       `json:"max_output_tokens,omitempty"`
	StopSequences       []string                  `json:"stopSequences,omitempty"`
	StopSequencesSnk    []string                  `json:"stop_sequences,omitempty"`
	ResponseMimeType    string                    `json:"responseMimeType,omitempty"`
	ResponseMimeTypeSnk string                    `json:"response_mime_type,omitempty"`
	ResponseSchema      json.RawMessage           `json:"responseSchema,omitempty"`
	ResponseSchemaSnk   json.RawMessage           `json:"response_schema,omitempty"`
	ThinkingConfig      *geminiInboundThinkingCfg `json:"thinkingConfig,omitempty"`
	ThinkingConfigSnk   *geminiInboundThinkingCfg `json:"thinking_config,omitempty"`
}

func (g *geminiInboundGenCfg) effectiveTopP() *float64 {
	if g.TopP != nil {
		return g.TopP
	}
	return g.TopPSnk
}

func (g *geminiInboundGenCfg) effectiveMaxOutputTokens() int {
	if g.MaxOutputTokens > 0 {
		return g.MaxOutputTokens
	}
	return g.MaxOutputTokensSnk
}

func (g *geminiInboundGenCfg) effectiveStopSequences() []string {
	if len(g.StopSequences) > 0 {
		return g.StopSequences
	}
	return g.StopSequencesSnk
}

func (g *geminiInboundGenCfg) effectiveResponseMimeType() string {
	if g.ResponseMimeType != "" {
		return g.ResponseMimeType
	}
	return g.ResponseMimeTypeSnk
}

func (g *geminiInboundGenCfg) effectiveResponseSchema() json.RawMessage {
	if len(g.ResponseSchema) > 0 {
		return g.ResponseSchema
	}
	return g.ResponseSchemaSnk
}

func (g *geminiInboundGenCfg) effectiveThinkingConfig() *geminiInboundThinkingCfg {
	if g.ThinkingConfig != nil {
		return g.ThinkingConfig
	}
	return g.ThinkingConfigSnk
}

func grpcStatusForHTTP(status int) string {
	switch status {
	case http.StatusBadRequest, http.StatusMethodNotAllowed:
		return "INVALID_ARGUMENT"
	case http.StatusUnauthorized:
		return "UNAUTHENTICATED"
	case http.StatusForbidden:
		return "PERMISSION_DENIED"
	case http.StatusNotFound:
		return "NOT_FOUND"
	case http.StatusTooManyRequests:
		return "RESOURCE_EXHAUSTED"
	case http.StatusServiceUnavailable, http.StatusBadGateway:
		return "UNAVAILABLE"
	default:
		return "INTERNAL"
	}
}

func writeGeminiError(w http.ResponseWriter, status int, grpcStatus, message string) {
	if grpcStatus == "" {
		grpcStatus = grpcStatusForHTTP(status)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"error": map[string]interface{}{
			"code":    status,
			"message": message,
			"status":  grpcStatus,
		},
	})
}

func parseGeminiModelAndAction(reqPath string) (modelName string, action string, ok bool) {
	var rem string
	switch {
	case strings.HasPrefix(reqPath, "/v1beta/models/"):
		rem = strings.TrimPrefix(reqPath, "/v1beta/models/")
	case strings.HasPrefix(reqPath, "/v1/models/"):
		rem = strings.TrimPrefix(reqPath, "/v1/models/")
	case strings.HasPrefix(reqPath, "/models/"):
		rem = strings.TrimPrefix(reqPath, "/models/")
	default:
		return "", "", false
	}

	colonIdx := strings.LastIndex(rem, ":")
	if colonIdx < 0 {
		return "", "", false
	}
	modelPart := strings.TrimSpace(rem[:colonIdx])
	act := strings.TrimSpace(rem[colonIdx+1:])
	switch act {
	case "generateContent", "streamGenerateContent", "countTokens":
	default:
		return "", "", false
	}
	modelPart = strings.TrimPrefix(modelPart, "models/")
	modelPart = strings.Trim(modelPart, "/")
	return modelPart, act, true
}

func detectGeminiClient(r *http.Request) string {
	ua := strings.ToLower(r.UserAgent())
	googClient := strings.ToLower(r.Header.Get("X-Goog-Api-Client"))
	if strings.Contains(ua, "antigravity") || strings.Contains(ua, "agy") ||
		strings.Contains(googClient, "antigravity") || strings.Contains(googClient, "agy") {
		return "Antigravity CLI"
	}
	client := detectClient(r, false)
	if client == "" || client == "OpenAI Client" {
		return "Gemini Client"
	}
	return client
}

func convertGeminiMediaPartToMap(p geminiInboundPart) map[string]interface{} {
	if id := p.effectiveInlineData(); id != nil && id.Data != "" {
		mt := strings.TrimSpace(id.effectiveMimeType())
		if mt == "" {
			mt = "image/png"
		}
		dataURL := fmt.Sprintf("data:%s;base64,%s", mt, id.Data)
		if strings.HasPrefix(strings.ToLower(mt), "image/") {
			return map[string]interface{}{
				"type": "image_url",
				"image_url": map[string]interface{}{
					"url": dataURL,
				},
			}
		}
		return map[string]interface{}{
			"type":      "input_file",
			"file_data": dataURL,
		}
	}
	if fd := p.effectiveFileData(); fd != nil && fd.effectiveFileURI() != "" {
		uri := strings.TrimSpace(fd.effectiveFileURI())
		mt := strings.ToLower(strings.TrimSpace(fd.effectiveMimeType()))
		if strings.HasPrefix(mt, "image/") {
			return map[string]interface{}{
				"type": "image_url",
				"image_url": map[string]interface{}{
					"url": uri,
				},
			}
		}
		return map[string]interface{}{
			"type":     "input_file",
			"file_url": uri,
		}
	}
	return nil
}

func convertGeminiToCodexRequest(req geminiInboundRequest, targetModel, defaultModel string) model.CodexRequest {
	cleanModel := strings.TrimSpace(targetModel)
	cleanModel = strings.TrimPrefix(cleanModel, "models/")
	cleanModel = strings.Trim(cleanModel, "/")
	if cleanModel == "" {
		cleanModel = strings.TrimSpace(defaultModel)
	}
	if cleanModel == "" {
		cleanModel = "gemini-3.8-flash"
	}

	var chatMsgs []model.ChatMessage
	if sysInst := req.effectiveSystemInstruction(); sysInst != nil {
		var sysParts []string
		for _, p := range sysInst.Parts {
			if p.Thought {
				continue
			}
			if strings.TrimSpace(p.Text) != "" {
				sysParts = append(sysParts, p.Text)
			}
		}
		if len(sysParts) > 0 {
			chatMsgs = append(chatMsgs, model.ChatMessage{
				Role:    "system",
				Content: strings.Join(sysParts, "\n\n"),
			})
		}
	}

	pendingCallsByName := make(map[string][]string)

	for _, c := range req.Contents {
		rawRole := strings.ToLower(strings.TrimSpace(c.Role))
		role := "user"
		switch rawRole {
		case "model", "assistant":
			role = "assistant"
		case "system", "developer":
			role = "system"
		case "function", "tool":
			role = "tool"
		}

		var textParts []string
		var rawParts []map[string]interface{}
		hasMedia := false
		hasThinking := false
		var toolCalls []model.OpenAIToolCall
		var toolResultMsgs []model.ChatMessage

		for _, p := range c.Parts {
			if p.Thought {
				hasThinking = true
				continue
			}
			if p.Text != "" {
				textParts = append(textParts, p.Text)
				rawParts = append(rawParts, map[string]interface{}{
					"type": "text",
					"text": p.Text,
				})
			}
			if mp := convertGeminiMediaPartToMap(p); mp != nil {
				hasMedia = true
				rawParts = append(rawParts, mp)
			}
			if fc := p.effectiveFunctionCall(); fc != nil {
				callID := strings.TrimSpace(fc.ID)
				fnName := strings.TrimSpace(fc.Name)
				if callID == "" {
					callID = nextResponseItemID("call")
				}
				if fnName != "" {
					pendingCallsByName[fnName] = append(pendingCallsByName[fnName], callID)
				}
				argsStr := "{}"
				if fc.Args != nil {
					if b, err := json.Marshal(fc.Args); err == nil {
						argsStr = string(b)
					}
				}
				var extra map[string]interface{}
				if sig := p.effectiveThoughtSignature(); sig != "" {
					extra = map[string]interface{}{
						"google": map[string]interface{}{
							"thought_signature": sig,
						},
					}
				}
				toolCalls = append(toolCalls, model.OpenAIToolCall{
					ID:   callID,
					Type: "function",
					Function: model.OpenAIFunctionCallDesc{
						Name:      fnName,
						Arguments: argsStr,
					},
					ExtraContent: extra,
				})
			}
			if fr := p.effectiveFunctionResponse(); fr != nil {
				callID := strings.TrimSpace(fr.ID)
				fnName := strings.TrimSpace(fr.Name)
				if callID == "" && fnName != "" && len(pendingCallsByName[fnName]) > 0 {
					callID = pendingCallsByName[fnName][0]
					pendingCallsByName[fnName] = pendingCallsByName[fnName][1:]
				}
				if callID == "" {
					callID = nextResponseItemID("call")
				}
				resText := ""
				if len(fr.Response) == 1 {
					if s, ok := fr.Response["result"].(string); ok {
						resText = s
					} else if s, ok := fr.Response["output"].(string); ok {
						resText = s
					}
				}
				if resText == "" && fr.Response != nil {
					if b, err := json.Marshal(fr.Response); err == nil {
						resText = string(b)
					}
				}
				var resMedia []map[string]interface{}
				for _, sub := range fr.Parts {
					if smp := convertGeminiMediaPartToMap(sub); smp != nil {
						resMedia = append(resMedia, smp)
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
				chatMsgs = append(chatMsgs, model.ChatMessage{
					Role:    "assistant",
					Content: "[Assistant response interrupted]",
				})
			}
		} else if role != "tool" && (len(textParts) > 0 || hasMedia || len(toolResultMsgs) == 0) {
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
	for _, t := range req.Tools {
		for _, fd := range t.effectiveFunctionDeclarations() {
			if strings.TrimSpace(fd.Name) == "" {
				continue
			}
			params := fd.effectiveParameters()
			if params == nil {
				params = map[string]interface{}{"type": "object", "properties": map[string]interface{}{}}
			}
			tools = append(tools, model.OpenAITool{
				Type: "function",
				Function: model.OpenAIFunction{
					Name:        fd.Name,
					Description: fd.Description,
					Parameters:  params,
				},
			})
		}
		if t.hasGoogleSearch() {
			tools = append(tools, model.OpenAITool{Type: "web_search"})
		}
	}

	var toolChoiceRaw json.RawMessage
	if tc := req.effectiveToolConfig(); tc != nil {
		if fcc := tc.effectiveFunctionCallingConfig(); fcc != nil {
			var mapped interface{}
			switch strings.ToUpper(strings.TrimSpace(fcc.Mode)) {
			case "AUTO", "VALIDATED":
				mapped = "auto"
			case "NONE":
				mapped = "none"
			case "ANY":
				allowed := fcc.effectiveAllowedNames()
				if len(allowed) == 1 && strings.TrimSpace(allowed[0]) != "" {
					mapped = map[string]interface{}{
						"type":     "function",
						"function": map[string]interface{}{"name": strings.TrimSpace(allowed[0])},
					}
				} else {
					mapped = "required"
				}
			}
			if mapped != nil {
				if b, err := json.Marshal(mapped); err == nil {
					toolChoiceRaw = b
				}
			}
		}
	}

	codexReq := model.CodexRequest{
		Model:      cleanModel,
		Messages:   chatMsgs,
		Tools:      tools,
		ToolChoice: toolChoiceRaw,
	}

	if gc := req.effectiveGenerationConfig(); gc != nil {
		codexReq.Temperature = gc.Temperature
		codexReq.TopP = gc.effectiveTopP()
		codexReq.MaxOutputTokens = gc.effectiveMaxOutputTokens()
		codexReq.StopSequences = gc.effectiveStopSequences()

		if strings.EqualFold(strings.TrimSpace(gc.effectiveResponseMimeType()), "application/json") {
			schemaRaw := gc.effectiveResponseSchema()
			if len(schemaRaw) > 0 && strings.TrimSpace(string(schemaRaw)) != "null" {
				var schemaObj interface{}
				if json.Unmarshal(schemaRaw, &schemaObj) == nil && schemaObj != nil {
					if b, err := json.Marshal(map[string]interface{}{
						"type": "json_schema",
						"json_schema": map[string]interface{}{
							"name":   "gemini_response",
							"schema": schemaObj,
						},
					}); err == nil {
						codexReq.ResponseFormat = b
					}
				}
			} else {
				codexReq.ResponseFormat = json.RawMessage(`{"type":"json_object"}`)
			}
		}

		if th := gc.effectiveThinkingConfig(); th != nil {
			if lvl := strings.ToLower(strings.TrimSpace(th.effectiveLevel())); lvl != "" {
				switch lvl {
				case "minimal", "low", "medium", "high":
					codexReq.ReasoningEffort = lvl
				case "none", "off":
					codexReq.ReasoningEffort = "none"
				}
			} else if budget := th.effectiveBudget(); budget != nil {
				b := *budget
				switch {
				case b == 0:
					codexReq.ReasoningEffort = "none"
				case b < 0:
					codexReq.ReasoningEffort = "medium"
				case b <= 512:
					codexReq.ReasoningEffort = "minimal"
				case b <= 2048:
					codexReq.ReasoningEffort = "low"
				case b <= 8192:
					codexReq.ReasoningEffort = "medium"
				default:
					codexReq.ReasoningEffort = "high"
				}
			}
		}
	}

	return codexReq
}

func mapFinishReasonToGemini(finishReason string) string {
	switch strings.ToLower(strings.TrimSpace(finishReason)) {
	case "length", "max_tokens":
		return "MAX_TOKENS"
	case "content_filter":
		return "SAFETY"
	default:
		return "STOP"
	}
}

func extractToolCallThoughtSignature(tc model.OpenAIToolCall) string {
	if len(tc.ExtraContent) > 0 {
		if gMap, ok := tc.ExtraContent["google"].(map[string]interface{}); ok {
			if sig, ok := gMap["thought_signature"].(string); ok && sig != "" {
				return sig
			}
			if sig, ok := gMap["thoughtSignature"].(string); ok && sig != "" {
				return sig
			}
		}
		if sig, ok := tc.ExtraContent["thought_signature"].(string); ok && sig != "" {
			return sig
		}
		if sig, ok := tc.ExtraContent["thoughtSignature"].(string); ok && sig != "" {
			return sig
		}
	}
	return adapter.RecalledThoughtSignature(tc.ID)
}

func parseToolArgsMap(rawArgs string) map[string]interface{} {
	trimmed := strings.TrimSpace(rawArgs)
	if trimmed == "" {
		return map[string]interface{}{}
	}
	var parsed map[string]interface{}
	if json.Unmarshal([]byte(trimmed), &parsed) == nil && parsed != nil {
		return parsed
	}
	return map[string]interface{}{"input": rawArgs}
}

func buildGeminiFunctionCallPart(tc model.OpenAIToolCall) map[string]interface{} {
	fc := map[string]interface{}{
		"name": tc.Function.Name,
		"args": parseToolArgsMap(tc.Function.Arguments),
	}
	if tc.ID != "" {
		fc["id"] = tc.ID
	}
	part := map[string]interface{}{
		"functionCall": fc,
	}
	if sig := extractToolCallThoughtSignature(tc); sig != "" {
		part["thoughtSignature"] = sig
	}
	return part
}

func buildGeminiUsageMetadata(inTok, outTok, cachedTok, reasoningTok int) map[string]interface{} {
	candidatesTok := outTok
	if reasoningTok > 0 && outTok >= reasoningTok {
		candidatesTok = outTok - reasoningTok
	}
	u := map[string]interface{}{
		"promptTokenCount":     inTok,
		"candidatesTokenCount": candidatesTok,
		"totalTokenCount":      inTok + outTok,
	}
	if cachedTok > 0 {
		u["cachedContentTokenCount"] = cachedTok
	}
	if reasoningTok > 0 {
		u["thoughtsTokenCount"] = reasoningTok
	}
	return u
}

func estimateGeminiPartTokens(p geminiInboundPart) int {
	toks := 0
	if p.Text != "" {
		toks += estimateTextTokens(p.Text)
	}
	if id := p.effectiveInlineData(); id != nil && id.Data != "" {
		if strings.HasPrefix(strings.ToLower(id.effectiveMimeType()), "image/") {
			toks += 1600
		} else {
			toks += 2500
		}
	}
	if fd := p.effectiveFileData(); fd != nil && fd.effectiveFileURI() != "" {
		toks += 1600
	}
	if fc := p.effectiveFunctionCall(); fc != nil {
		toks += 12 + estimateTextTokens(fc.Name)
		if fc.Args != nil {
			if b, err := json.Marshal(fc.Args); err == nil {
				toks += estimateTextTokens(string(b))
			}
		}
	}
	if fr := p.effectiveFunctionResponse(); fr != nil {
		toks += 8 + estimateTextTokens(fr.Name)
		if fr.Response != nil {
			if b, err := json.Marshal(fr.Response); err == nil {
				toks += estimateTextTokens(string(b))
			}
		}
		for _, sub := range fr.Parts {
			toks += estimateGeminiPartTokens(sub)
		}
	}
	return toks
}

func estimateGeminiInputTokens(bodyBytes []byte) int {
	var wrapper struct {
		GenerateContentRequest *geminiInboundRequest `json:"generateContentRequest,omitempty"`
	}
	_ = json.Unmarshal(bodyBytes, &wrapper)

	var req geminiInboundRequest
	if wrapper.GenerateContentRequest != nil {
		req = *wrapper.GenerateContentRequest
	} else if err := json.Unmarshal(bodyBytes, &req); err != nil {
		est := (len(bodyBytes) + 3) / 4
		if est < 1 {
			return 1
		}
		return est
	}

	total := 0
	if sysInst := req.effectiveSystemInstruction(); sysInst != nil {
		total += 4
		for _, p := range sysInst.Parts {
			total += estimateGeminiPartTokens(p)
		}
	}
	for _, c := range req.Contents {
		total += 4
		for _, p := range c.Parts {
			total += estimateGeminiPartTokens(p)
		}
	}
	for _, t := range req.Tools {
		for _, fd := range t.effectiveFunctionDeclarations() {
			total += 12 + estimateTextTokens(fd.Name) + estimateTextTokens(fd.Description)
			if params := fd.effectiveParameters(); params != nil {
				if b, err := json.Marshal(params); err == nil {
					total += estimateTextTokens(string(b))
				}
			}
		}
	}
	if total < 1 {
		total = 1
	}
	return total
}

func (s *Server) handleGeminiEndpoint(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := parseGeminiModelAndAction(r.URL.Path); ok {
		s.handleGeminiGenerate(w, r)
		return
	}
	s.handleModels(w, r)
}

func (s *Server) handleGeminiGenerate(w http.ResponseWriter, r *http.Request) {
	urlModel, action, ok := parseGeminiModelAndAction(r.URL.Path)
	if !ok {
		writeGeminiError(w, http.StatusNotFound, "NOT_FOUND", "Unknown Gemini model endpoint")
		return
	}

	if action != "countTokens" && s.isPaused() {
		writeGeminiError(w, http.StatusServiceUnavailable, "UNAVAILABLE", "Gateway is currently paused. Resume service from dashboard.")
		return
	}
	if !s.authenticate(r) {
		writeGeminiError(w, http.StatusUnauthorized, "UNAUTHENTICATED", "Invalid API key")
		return
	}
	if r.Method != http.MethodPost {
		writeGeminiError(w, http.StatusMethodNotAllowed, "INVALID_ARGUMENT", "Method not allowed")
		return
	}

	bodyBytes, err := readBoundedBody(w, r, MaxRequestBodyBytes)
	if err != nil {
		writeGeminiError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "Failed to read or decompress request body: "+err.Error())
		return
	}

	if action == "countTokens" {
		est := estimateGeminiInputTokens(bodyBytes)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"totalTokens": est,
		})
		return
	}

	var gReq geminiInboundRequest
	if err := json.Unmarshal(bodyBytes, &gReq); err != nil {
		writeGeminiError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "Invalid JSON: "+err.Error())
		return
	}

	cfg := s.GetConfig()
	codexReq := convertGeminiToCodexRequest(gReq, urlModel, cfg.DefaultModel)
	codexReq.Client = detectGeminiClient(r)
	codexReq.SessionID, codexReq.SubagentID = extractSessionIdentity(r, nil)
	codexReq.Stream = action == "streamGenerateContent"

	if strings.EqualFold(r.Header.Get("X-No-Fallback"), "true") || strings.EqualFold(r.Header.Get("X-Test"), "true") {
		codexReq.NoFallback = true
	}
	if targetProv := resolveTargetProvider(r, "", ""); targetProv != "" {
		codexReq.TargetProvider = targetProv
	}

	if codexReq.Stream {
		s.handleGeminiStream(w, r, codexReq)
		return
	}

	res, err := s.executeLLMWithTelemetry(r.Context(), telemetry.ProtocolGeminiNative, codexReq)
	if err != nil {
		statusCode, _, _ := classifyUpstreamError(err)
		writeGeminiError(w, statusCode, grpcStatusForHTTP(statusCode), err.Error())
		return
	}

	if res.ProviderUsed != "" {
		w.Header().Set("X-Provider", res.ProviderUsed)
		w.Header().Set("X-Gateway-Upstream", res.ProviderUsed)
	}

	var parts []map[string]interface{}
	if res.ReasoningText != "" {
		parts = append(parts, map[string]interface{}{
			"thought": true,
			"text":    res.ReasoningText,
		})
	}
	if res.Text != "" || (len(parts) == 0 && len(res.ToolCalls) == 0) {
		parts = append(parts, map[string]interface{}{
			"text": res.Text,
		})
	}
	for _, tc := range res.ToolCalls {
		parts = append(parts, buildGeminiFunctionCallPart(tc))
	}

	respObj := map[string]interface{}{
		"candidates": []map[string]interface{}{
			{
				"content": map[string]interface{}{
					"role":  "model",
					"parts": parts,
				},
				"finishReason": mapFinishReasonToGemini(res.FinishReason),
				"index":        0,
			},
		},
		"usageMetadata": buildGeminiUsageMetadata(res.InputTokens, res.OutputTokens, res.CachedTokens, res.ReasoningTokens),
		"modelVersion":  codexReq.Model,
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(respObj)
}

func (s *Server) handleGeminiStream(w http.ResponseWriter, r *http.Request, codexReq model.CodexRequest) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeGeminiError(w, http.StatusInternalServerError, "INTERNAL", "Streaming not supported")
		return
	}

	useSSE := strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("alt")), "sse") ||
		strings.Contains(strings.ToLower(r.Header.Get("Accept")), "text/event-stream")

	var streamMu sync.Mutex
	started := false
	streamFinished := false
	emittedContent := false
	emittedToolIDs := make(map[string]bool)
	streamedToolCount := 0

	if useSSE {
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
			ticker := time.NewTicker(2 * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-stopKeepAlive:
					return
				case <-r.Context().Done():
					return
				case <-ticker.C:
					streamMu.Lock()
					if started && !streamFinished {
						fmt.Fprint(w, ": keep-alive\n\n")
						flusher.Flush()
					}
					streamMu.Unlock()
				}
			}
		}()
	}

	ensureStartedLocked := func(provider string) {
		if started {
			return
		}
		started = true
		if provider == "" {
			provider = codexReq.TargetProvider
		}
		if provider != "" {
			w.Header().Set("X-Provider", provider)
			w.Header().Set("X-Gateway-Upstream", provider)
		}
		if useSSE {
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("Cache-Control", "no-cache")
			w.Header().Set("Connection", "keep-alive")
			w.Header().Set("X-Accel-Buffering", "no")
		} else {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-cache")
			fmt.Fprint(w, "[")
		}
	}

	chunkWritten := false
	writeChunkLocked := func(payload interface{}) {
		b, _ := json.Marshal(payload)
		if useSSE {
			fmt.Fprintf(w, "data: %s\n\n", string(b))
		} else {
			if chunkWritten {
				fmt.Fprint(w, ",")
			}
			fmt.Fprint(w, string(b))
		}
		chunkWritten = true
		flusher.Flush()
	}

	res, err := s.executeLLMStreamWithTelemetry(r.Context(), telemetry.ProtocolGeminiNative, codexReq, func(chunk model.StreamChunk) error {
		streamMu.Lock()
		defer streamMu.Unlock()

		var parts []map[string]interface{}
		if chunk.ReasoningText != "" {
			parts = append(parts, map[string]interface{}{
				"thought": true,
				"text":    chunk.ReasoningText,
			})
		}
		if chunk.Text != "" {
			parts = append(parts, map[string]interface{}{
				"text": chunk.Text,
			})
		}
		for _, tc := range chunk.ToolCalls {
			streamedToolCount++
			if tc.ID != "" {
				emittedToolIDs[tc.ID] = true
			}
			parts = append(parts, buildGeminiFunctionCallPart(tc))
		}
		if len(parts) == 0 {
			return nil
		}

		ensureStartedLocked(chunk.ProviderUsed)
		emittedContent = true
		payload := map[string]interface{}{
			"candidates": []map[string]interface{}{
				{
					"content": map[string]interface{}{
						"role":  "model",
						"parts": parts,
					},
					"index": 0,
				},
			},
			"modelVersion": codexReq.Model,
		}
		if chunk.InputTokens > 0 || chunk.OutputTokens > 0 {
			payload["usageMetadata"] = buildGeminiUsageMetadata(chunk.InputTokens, chunk.OutputTokens, chunk.CachedTokens, chunk.ReasoningTokens)
		}
		writeChunkLocked(payload)
		return nil
	})

	if err != nil {
		streamMu.Lock()
		wasStarted := started
		statusCode, _, _ := classifyUpstreamError(err)
		if wasStarted {
			errPayload := map[string]interface{}{
				"error": map[string]interface{}{
					"code":    statusCode,
					"message": err.Error(),
					"status":  grpcStatusForHTTP(statusCode),
				},
			}
			writeChunkLocked(errPayload)
			if !useSSE {
				fmt.Fprint(w, "]")
				flusher.Flush()
			}
		}
		streamMu.Unlock()
		if !wasStarted {
			writeGeminiError(w, statusCode, grpcStatusForHTTP(statusCode), err.Error())
		}
		return
	}

	streamMu.Lock()
	defer streamMu.Unlock()

	providerUsed := ""
	if res != nil {
		providerUsed = res.ProviderUsed
	}
	ensureStartedLocked(providerUsed)

	var tailParts []map[string]interface{}
	if !emittedContent && res != nil {
		if res.ReasoningText != "" {
			tailParts = append(tailParts, map[string]interface{}{
				"thought": true,
				"text":    res.ReasoningText,
			})
		}
		if res.Text != "" || len(res.ToolCalls) == 0 {
			tailParts = append(tailParts, map[string]interface{}{
				"text": res.Text,
			})
		}
	}
	if res != nil {
		for i, tc := range res.ToolCalls {
			if (tc.ID != "" && emittedToolIDs[tc.ID]) || (tc.ID == "" && i < streamedToolCount) {
				continue
			}
			tailParts = append(tailParts, buildGeminiFunctionCallPart(tc))
		}
	}

	inTok, outTok, cachedTok, reasonTok := 0, 0, 0, 0
	finishReason := ""
	if res != nil {
		inTok = res.InputTokens
		outTok = res.OutputTokens
		cachedTok = res.CachedTokens
		reasonTok = res.ReasoningTokens
		finishReason = res.FinishReason
	}

	cand := map[string]interface{}{
		"finishReason": mapFinishReasonToGemini(finishReason),
		"index":        0,
	}
	if len(tailParts) > 0 {
		cand["content"] = map[string]interface{}{
			"role":  "model",
			"parts": tailParts,
		}
	}
	finalPayload := map[string]interface{}{
		"candidates":    []map[string]interface{}{cand},
		"usageMetadata": buildGeminiUsageMetadata(inTok, outTok, cachedTok, reasonTok),
		"modelVersion":  codexReq.Model,
	}
	writeChunkLocked(finalPayload)

	if !useSSE {
		fmt.Fprint(w, "]")
		flusher.Flush()
	}
}
