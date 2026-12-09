package adapter

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/open-free-llm-api/lapwing/internal/model"
)

const (
	// DefaultMaxReasoningHoldBytes caps how much leading reasoning is buffered before
	// committing the stream when failover candidates exist.
	DefaultMaxReasoningHoldBytes = 32 * 1024
	// DefaultMaxReasoningHoldDuration caps how long leading reasoning is held before
	// committing the stream so slow-thinking models do not appear stalled.
	DefaultMaxReasoningHoldDuration = 15 * time.Second
)

type ToolCallRescueResult struct {
	Detected  bool
	Calls     []model.OpenAIToolCall
	CleanText string
}

var dialectMarkers = []string{
	"<|tool_calls_section_begin|>",
	"<|tool_call_begin|>",
	"<tool_call>",
	"<function=",
	"<dots_function_call>",
	"<function_calls>",
}

var (
	reKimiSection   = regexp.MustCompile(`(?s)<\|tool_calls_section_begin\|>.*?<\|tool_calls_section_end\|>`)
	reKimiCall      = regexp.MustCompile(`(?s)<\|tool_call_begin\|>\s*(?:functions\.)?([A-Za-z0-9_.-]+?)(?::\d+)?\s*<\|tool_call_argument_begin\|>\s*(.*?)\s*<\|tool_call_end\|>`)
	reLlamaFunc     = regexp.MustCompile(`(?s)<function=([A-Za-z0-9_.-]+)\s*>?\s*(\{.*?\})\s*</function>`)
	reQwenToolCall  = regexp.MustCompile(`(?s)<tool_call>\s*(.*?)\s*</tool_call>`)
	reXMLWrapper    = regexp.MustCompile(`(?s)<(?:dots_function_call|function_calls)>(.*?)</(?:dots_function_call|function_calls)>`)
	reXMLInvoke     = regexp.MustCompile(`(?s)<invoke\s+name="([^"]+)"\s*>(.*?)</invoke>`)
	reXMLParam      = regexp.MustCompile(`(?s)<parameter\s+name="([^"]+)"\s*>(.*?)</parameter>`)
	reJSONFenceHead = regexp.MustCompile("^```(?:json)?\\s*")
)

func buildAllowedToolSet(tools []model.OpenAITool) map[string]struct{} {
	allowed := make(map[string]struct{}, len(tools))
	for _, t := range tools {
		if name := strings.TrimSpace(t.Function.Name); name != "" {
			allowed[name] = struct{}{}
		}
	}
	return allowed
}

func containsDialectMarker(text string) bool {
	for _, m := range dialectMarkers {
		if strings.Contains(text, m) {
			return true
		}
	}
	return false
}

func startsWithDialectMarker(text string) bool {
	t := strings.TrimLeft(text, " \t\r\n")
	for _, m := range dialectMarkers {
		if strings.HasPrefix(t, m) {
			return true
		}
	}
	return false
}

func couldBecomeDialectMarker(text string) bool {
	t := strings.TrimLeft(text, " \t\r\n")
	if t == "" {
		return true
	}
	for _, m := range dialectMarkers {
		if strings.HasPrefix(m, t) && len(t) < len(m) {
			return true
		}
	}
	return false
}

func startsWithJSONToolShape(text string) bool {
	t := strings.TrimLeft(text, " \t\r\n")
	if strings.HasPrefix(t, "{") {
		return true
	}
	if loc := reJSONFenceHead.FindStringIndex(t); loc != nil && loc[1] < len(t) && t[loc[1]] == '{' {
		return true
	}
	return false
}

func couldBecomeJSONToolShape(text string) bool {
	t := strings.TrimLeft(text, " \t\r\n")
	if t == "" {
		return true
	}
	if strings.HasPrefix("```json", t) {
		return true
	}
	if loc := reJSONFenceHead.FindStringIndex(t); loc != nil && loc[1] == len(t) {
		return true
	}
	return false
}

func normalizeToolArgsJSON(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "{}", true
	}
	var obj map[string]interface{}
	if err := json.Unmarshal([]byte(trimmed), &obj); err != nil || obj == nil {
		return "", false
	}
	encoded, err := json.Marshal(obj)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

func decodeXMLParamValue(raw string) interface{} {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	// Preserve JSON primitives/containers when valid; fall back to plain string.
	if trimmed == "true" || trimmed == "false" || trimmed == "null" ||
		strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") ||
		(trimmed[0] >= '0' && trimmed[0] <= '9') || trimmed[0] == '-' {
		var v interface{}
		if err := json.Unmarshal([]byte(trimmed), &v); err == nil {
			return v
		}
	}
	return trimmed
}

func parseJSONCallPayload(raw string, allowed map[string]struct{}) (string, string, bool) {
	var payload struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(raw)), &payload); err != nil {
		return "", "", false
	}
	name := strings.TrimSpace(payload.Name)
	if _, ok := allowed[name]; !ok || len(payload.Arguments) == 0 {
		return "", "", false
	}
	var argsStr string
	if err := json.Unmarshal(payload.Arguments, &argsStr); err == nil {
		norm, ok := normalizeToolArgsJSON(argsStr)
		return name, norm, ok
	}
	norm, ok := normalizeToolArgsJSON(string(payload.Arguments))
	return name, norm, ok
}

// RescueInlineToolCalls detects plain-text tool-call dialects emitted by upstream models
// and converts valid calls into structured OpenAI tool_calls, strictly gated by req tools.
func RescueInlineToolCalls(text string, tools []model.OpenAITool) ToolCallRescueResult {
	if len(tools) == 0 || strings.TrimSpace(text) == "" {
		return ToolCallRescueResult{CleanText: text}
	}
	allowed := buildAllowedToolSet(tools)
	if len(allowed) == 0 {
		return ToolCallRescueResult{CleanText: text}
	}

	detected := containsDialectMarker(text)
	var calls []model.OpenAIToolCall
	clean := text
	appendCall := func(name, args string) {
		idx := len(calls)
		calls = append(calls, model.OpenAIToolCall{
			Index: idx,
			ID:    fmt.Sprintf("call_rescue_%d", idx+1),
			Type:  "function",
			Function: model.OpenAIFunctionCallDesc{
				Name:      name,
				Arguments: args,
			},
		})
	}

	// Dialect 1: Kimi / DeepSeek special-token tool calls.
	if strings.Contains(clean, "<|tool_call_begin|>") {
		for _, m := range reKimiCall.FindAllStringSubmatch(clean, -1) {
			name := strings.TrimSpace(m[1])
			if _, ok := allowed[name]; !ok {
				continue
			}
			if norm, ok := normalizeToolArgsJSON(m[2]); ok {
				appendCall(name, norm)
			}
		}
		if len(calls) > 0 {
			clean = reKimiSection.ReplaceAllString(clean, "")
			clean = reKimiCall.ReplaceAllString(clean, "")
			clean = strings.ReplaceAll(clean, "<|tool_calls_section_begin|>", "")
			clean = strings.ReplaceAll(clean, "<|tool_calls_section_end|>", "")
			return ToolCallRescueResult{Detected: true, Calls: calls, CleanText: strings.TrimSpace(clean)}
		}
	}

	// Dialect 2: Llama / Groq <function=NAME>{...}</function>.
	if strings.Contains(clean, "<function=") {
		for _, m := range reLlamaFunc.FindAllStringSubmatch(clean, -1) {
			name := strings.TrimSpace(m[1])
			if _, ok := allowed[name]; !ok {
				continue
			}
			if norm, ok := normalizeToolArgsJSON(m[2]); ok {
				appendCall(name, norm)
			}
		}
		if len(calls) > 0 {
			clean = reLlamaFunc.ReplaceAllString(clean, "")
			return ToolCallRescueResult{Detected: true, Calls: calls, CleanText: strings.TrimSpace(clean)}
		}
	}

	// Dialect 3: Qwen / Hermes <tool_call>{...}</tool_call>.
	if strings.Contains(clean, "<tool_call>") {
		for _, m := range reQwenToolCall.FindAllStringSubmatch(clean, -1) {
			if name, args, ok := parseJSONCallPayload(m[1], allowed); ok {
				appendCall(name, args)
			}
		}
		if len(calls) > 0 {
			clean = reQwenToolCall.ReplaceAllString(clean, "")
			return ToolCallRescueResult{Detected: true, Calls: calls, CleanText: strings.TrimSpace(clean)}
		}
	}

	// Dialect 5 & 6: Dots / Claude XML <function_calls><invoke name="...">...</invoke></function_calls>.
	if strings.Contains(clean, "<dots_function_call>") || strings.Contains(clean, "<function_calls>") {
		for _, wrapper := range reXMLWrapper.FindAllStringSubmatch(clean, -1) {
			for _, inv := range reXMLInvoke.FindAllStringSubmatch(wrapper[1], -1) {
				name := strings.TrimSpace(inv[1])
				if _, ok := allowed[name]; !ok {
					continue
				}
				params := make(map[string]interface{})
				for _, pm := range reXMLParam.FindAllStringSubmatch(inv[2], -1) {
					params[pm[1]] = decodeXMLParamValue(pm[2])
				}
				encoded, err := json.Marshal(params)
				if err == nil {
					appendCall(name, string(encoded))
				}
			}
		}
		if len(calls) > 0 {
			clean = reXMLWrapper.ReplaceAllString(clean, "")
			return ToolCallRescueResult{Detected: true, Calls: calls, CleanText: strings.TrimSpace(clean)}
		}
	}

	// Dialect 4: Bare or ```json-fenced single tool-call JSON object (strictly schema-gated).
	if !detected {
		trimmed := strings.TrimSpace(text)
		candidate := trimmed
		if strings.HasPrefix(candidate, "```") {
			candidate = reJSONFenceHead.ReplaceAllString(candidate, "")
			if strings.HasSuffix(candidate, "```") {
				candidate = strings.TrimSpace(strings.TrimSuffix(candidate, "```"))
			}
		}
		if strings.HasPrefix(candidate, "{") && strings.HasSuffix(candidate, "}") {
			if name, args, ok := parseJSONCallPayload(candidate, allowed); ok {
				appendCall(name, args)
				return ToolCallRescueResult{Detected: true, Calls: calls, CleanText: ""}
			}
		}
	}

	return ToolCallRescueResult{Detected: detected, Calls: nil, CleanText: text}
}

// ToolCallRescueStream wraps a streaming chunk emitter. For normal prose it flushes immediately
// once the leading bytes cannot match an inline tool-call marker; when a marker is detected it
// buffers until stream completion and emits structured tool_calls instead of raw dialect text.
// When holdReasoning is enabled (while failover candidates remain), leading ReasoningText chunks
// are also held until the first non-reasoning payload (or a safety threshold) so an upstream
// that emits reasoning and then dies with an in-band error can still fail over cleanly.
type ToolCallRescueStream struct {
	tools               []model.OpenAITool
	emit                func(model.StreamChunk) error
	passthrough         bool
	holding             bool
	holdReasoning       bool
	maxReasoningBytes   int
	maxReasoningHold    time.Duration
	now                 func() time.Time
	providerUsed        string
	buf                 strings.Builder
	reasoningBuf        strings.Builder
	reasoningStart      time.Time
	heldInputTokens     int
	heldOutputTokens    int
	heldCachedTokens    int
	heldReasoningTokens int
	emittedAnyText      bool
}

func NewToolCallRescueStream(tools []model.OpenAITool, emit func(model.StreamChunk) error) *ToolCallRescueStream {
	return NewStreamCommitRescue(tools, false, emit)
}

func NewStreamCommitRescue(tools []model.OpenAITool, holdReasoning bool, emit func(model.StreamChunk) error) *ToolCallRescueStream {
	return &ToolCallRescueStream{
		tools:             tools,
		emit:              emit,
		passthrough:       len(buildAllowedToolSet(tools)) == 0,
		holdReasoning:     holdReasoning,
		maxReasoningBytes: DefaultMaxReasoningHoldBytes,
		maxReasoningHold:  DefaultMaxReasoningHoldDuration,
		now:               time.Now,
	}
}

func (s *ToolCallRescueStream) EmittedPayload() bool {
	return s.emittedAnyText
}

func (s *ToolCallRescueStream) flushReasoning() error {
	if s.reasoningBuf.Len() == 0 {
		return nil
	}
	reasoning := s.reasoningBuf.String()
	s.reasoningBuf.Reset()
	s.holdReasoning = false
	s.emittedAnyText = true
	inTok, outTok, cachedTok, reasonTok := s.heldInputTokens, s.heldOutputTokens, s.heldCachedTokens, s.heldReasoningTokens
	s.heldInputTokens, s.heldOutputTokens, s.heldCachedTokens, s.heldReasoningTokens = 0, 0, 0, 0
	if s.emit != nil {
		return s.emit(model.StreamChunk{
			ReasoningText:   reasoning,
			ProviderUsed:    s.providerUsed,
			InputTokens:     inTok,
			OutputTokens:    outTok,
			CachedTokens:    cachedTok,
			ReasoningTokens: reasonTok,
		})
	}
	return nil
}

func (s *ToolCallRescueStream) OnChunk(chunk model.StreamChunk) error {
	if chunk.ProviderUsed != "" {
		s.providerUsed = chunk.ProviderUsed
	}
	if s.holdReasoning && !s.emittedAnyText {
		if chunk.InputTokens > s.heldInputTokens {
			s.heldInputTokens = chunk.InputTokens
		}
		if chunk.OutputTokens > s.heldOutputTokens {
			s.heldOutputTokens = chunk.OutputTokens
		}
		if chunk.CachedTokens > s.heldCachedTokens {
			s.heldCachedTokens = chunk.CachedTokens
		}
		if chunk.ReasoningTokens > s.heldReasoningTokens {
			s.heldReasoningTokens = chunk.ReasoningTokens
		}
	}

	// Defer committing leading reasoning chunks while failover candidates exist.
	if chunk.ReasoningText != "" && s.holdReasoning && !s.emittedAnyText {
		if s.reasoningStart.IsZero() {
			s.reasoningStart = s.now()
		}
		s.reasoningBuf.WriteString(chunk.ReasoningText)
		chunk.ReasoningText = ""
		if chunk.Text == "" && len(chunk.ToolCalls) == 0 {
			if (s.maxReasoningBytes > 0 && s.reasoningBuf.Len() >= s.maxReasoningBytes) ||
				(s.maxReasoningHold > 0 && s.now().Sub(s.reasoningStart) >= s.maxReasoningHold) {
				return s.flushReasoning()
			}
			return nil
		}
	}

	if s.passthrough {
		hasPayload := chunk.Text != "" || chunk.ReasoningText != "" || len(chunk.ToolCalls) > 0
		if !hasPayload && s.holdReasoning && !s.emittedAnyText {
			return nil
		}
		if hasPayload {
			if err := s.flushReasoning(); err != nil {
				return err
			}
			s.holdReasoning = false
			s.emittedAnyText = true
		}
		if s.emit != nil {
			return s.emit(chunk)
		}
		return nil
	}

	// Native tool calls pass through; flush any buffered reasoning and text first.
	if len(chunk.ToolCalls) > 0 {
		if err := s.flushReasoning(); err != nil {
			return err
		}
		if err := s.flushRawBuffer(); err != nil {
			return err
		}
		s.passthrough = true
		s.holdReasoning = false
		s.emittedAnyText = true
		if s.emit != nil {
			return s.emit(chunk)
		}
		return nil
	}

	if chunk.Text == "" {
		if chunk.ReasoningText != "" {
			s.emittedAnyText = true
			if s.emit != nil {
				return s.emit(chunk)
			}
			return nil
		}
		if s.holdReasoning && !s.emittedAnyText {
			return nil
		}
		if s.emit != nil {
			return s.emit(chunk)
		}
		return nil
	}

	// Preserve non-held reasoning if an upstream delivers reasoning and text in the same chunk.
	if chunk.ReasoningText != "" {
		s.emittedAnyText = true
		if s.emit != nil {
			if err := s.emit(model.StreamChunk{
				ReasoningText:   chunk.ReasoningText,
				ProviderUsed:    s.providerUsed,
				InputTokens:     chunk.InputTokens,
				OutputTokens:    chunk.OutputTokens,
				CachedTokens:    chunk.CachedTokens,
				ReasoningTokens: chunk.ReasoningTokens,
			}); err != nil {
				return err
			}
		}
	}

	s.buf.WriteString(chunk.Text)
	cur := s.buf.String()

	if !s.holding {
		if startsWithDialectMarker(cur) || startsWithJSONToolShape(cur) {
			s.holding = true
			return nil
		}
		if couldBecomeDialectMarker(cur) || couldBecomeJSONToolShape(cur) {
			return nil
		}
		// Ordinary prose: flush buffered reasoning + prefix and switch to zero-overhead passthrough.
		if err := s.flushReasoning(); err != nil {
			return err
		}
		s.holdReasoning = false
		s.passthrough = true
		return s.flushRawBuffer()
	}

	return nil
}

func (s *ToolCallRescueStream) flushRawBuffer() error {
	if s.buf.Len() == 0 {
		return nil
	}
	text := s.buf.String()
	s.buf.Reset()
	s.emittedAnyText = true
	if s.emit != nil {
		return s.emit(model.StreamChunk{Text: text, ProviderUsed: s.providerUsed})
	}
	return nil
}

// Finish resolves any held buffer at stream end. It returns the rescue result and whether a
// dead (unparseable) dialect turn was detected before any payload reached the client.
func (s *ToolCallRescueStream) Finish(res *model.ModelResult, allowFailover bool) (ToolCallRescueResult, bool, error) {
	if s.buf.Len() > 0 {
		buffered := s.buf.String()
		s.buf.Reset()

		rescued := RescueInlineToolCalls(buffered, s.tools)
		if len(rescued.Calls) > 0 {
			if err := s.flushReasoning(); err != nil {
				return rescued, false, err
			}
			if rescued.CleanText != "" {
				s.emittedAnyText = true
				if s.emit != nil {
					if err := s.emit(model.StreamChunk{Text: rescued.CleanText, ProviderUsed: s.providerUsed}); err != nil {
						return rescued, false, err
					}
				}
			}
			s.emittedAnyText = true
			if s.emit != nil {
				if err := s.emit(model.StreamChunk{ToolCalls: rescued.Calls, ProviderUsed: s.providerUsed}); err != nil {
					return rescued, false, err
				}
			}
			if res != nil {
				res.Text = rescued.CleanText
				res.ToolCalls = rescued.Calls
				res.FinishReason = "tool_calls"
			}
			return rescued, false, nil
		}

		// Unparseable dialect turn: let router fail over when nothing has been sent to the client yet.
		if rescued.Detected && !s.emittedAnyText && allowFailover {
			s.reasoningBuf.Reset()
			return rescued, true, nil
		}

		// Ordinary JSON or non-recoverable text: deliver reasoning + text as-is.
		if err := s.flushReasoning(); err != nil {
			return rescued, false, err
		}
		s.emittedAnyText = true
		if s.emit != nil {
			if err := s.emit(model.StreamChunk{Text: buffered, ProviderUsed: s.providerUsed}); err != nil {
				return rescued, false, err
			}
		}
		return rescued, false, nil
	}

	if s.reasoningBuf.Len() > 0 {
		if err := s.flushReasoning(); err != nil {
			return ToolCallRescueResult{}, false, err
		}
	}
	return ToolCallRescueResult{}, false, nil
}
