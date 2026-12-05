package adapter

import (
	"testing"

	"github.com/open-free-llm-api/lapwing/internal/model"
)

func testRescueTools() []model.OpenAITool {
	return []model.OpenAITool{
		{Type: "function", Function: model.OpenAIFunction{Name: "read_file"}},
		{Type: "function", Function: model.OpenAIFunction{Name: "run_cmd"}},
	}
}

func TestRescueInlineToolCallsDialects(t *testing.T) {
	tools := testRescueTools()

	cases := []struct {
		name      string
		input     string
		wantName  string
		wantArgs  string
		wantClean string
	}{
		{
			name:      "kimi_deepseek",
			input:     `<|tool_calls_section_begin|><|tool_call_begin|>functions.read_file:0<|tool_call_argument_begin|>{"path":"main.go"}<|tool_call_end|><|tool_calls_section_end|>`,
			wantName:  "read_file",
			wantArgs:  `{"path":"main.go"}`,
			wantClean: "",
		},
		{
			name:      "llama_groq",
			input:     `Let me inspect that. <function=read_file>{"path":"go.mod"}</function>`,
			wantName:  "read_file",
			wantArgs:  `{"path":"go.mod"}`,
			wantClean: "Let me inspect that.",
		},
		{
			name:      "qwen_hermes",
			input:     `<tool_call>{"name":"run_cmd","arguments":{"cmd":"go test"}}</tool_call>`,
			wantName:  "run_cmd",
			wantArgs:  `{"cmd":"go test"}`,
			wantClean: "",
		},
		{
			name:      "fenced_json",
			input:     "```json\n{\"name\":\"read_file\",\"arguments\":{\"path\":\"README.md\"}}\n```",
			wantName:  "read_file",
			wantArgs:  `{"path":"README.md"}`,
			wantClean: "",
		},
		{
			name:      "dots_xml",
			input:     `<dots_function_call><invoke name="run_cmd"><parameter name="cmd">ls</parameter><parameter name="timeout">30</parameter></invoke></dots_function_call>`,
			wantName:  "run_cmd",
			wantArgs:  `{"cmd":"ls","timeout":30}`,
			wantClean: "",
		},
		{
			name:      "claude_xml",
			input:     `<function_calls><invoke name="read_file"><parameter name="path">app.ts</parameter></invoke></function_calls>`,
			wantName:  "read_file",
			wantArgs:  `{"path":"app.ts"}`,
			wantClean: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := RescueInlineToolCalls(tc.input, tools)
			if !got.Detected || len(got.Calls) != 1 {
				t.Fatalf("expected 1 rescued call, got %+v", got)
			}
			if got.Calls[0].Function.Name != tc.wantName || got.Calls[0].Function.Arguments != tc.wantArgs {
				t.Fatalf("got call (%s, %s), want (%s, %s)", got.Calls[0].Function.Name, got.Calls[0].Function.Arguments, tc.wantName, tc.wantArgs)
			}
			if got.CleanText != tc.wantClean {
				t.Fatalf("CleanText = %q, want %q", got.CleanText, tc.wantClean)
			}
		})
	}
}

func TestRescueInlineToolCallsSchemaGateAndDeadTurn(t *testing.T) {
	tools := testRescueTools()

	// Normal JSON answer whose name is not a declared tool must NOT be rewritten.
	proseJSON := `{"name":"unknown_tool","arguments":{"x":1}}`
	got := RescueInlineToolCalls(proseJSON, tools)
	if got.Detected || len(got.Calls) != 0 || got.CleanText != proseJSON {
		t.Fatalf("undeclared JSON should remain untouched, got %+v", got)
	}

	// Explicit dialect marker with broken JSON is flagged as detected with 0 calls (dead turn).
	dead := RescueInlineToolCalls(`<tool_call>not valid json</tool_call>`, tools)
	if !dead.Detected || len(dead.Calls) != 0 {
		t.Fatalf("expected dead turn (detected=true, calls=0), got %+v", dead)
	}
}

func TestToolCallRescueStreamFragmentedAndProsePassthrough(t *testing.T) {
	tools := testRescueTools()

	// 1. Fragmented dialect chunks should be held and emitted as structured tool_calls at Finish.
	var emitted []model.StreamChunk
	s := NewToolCallRescueStream(tools, func(c model.StreamChunk) error {
		emitted = append(emitted, c)
		return nil
	})
	for _, frag := range []string{"<tool_", "call>", `{"name":"read_file",`, `"arguments":{"path":"a.go"}}`, "</tool_call>"} {
		if err := s.OnChunk(model.StreamChunk{Text: frag, ProviderUsed: "p1"}); err != nil {
			t.Fatal(err)
		}
	}
	if len(emitted) != 0 {
		t.Fatalf("expected dialect stream to stay held until finish, got %d chunks", len(emitted))
	}
	res := &model.ModelResult{}
	rescued, dead, err := s.Finish(res, true)
	if err != nil || dead || len(rescued.Calls) != 1 || len(emitted) != 1 || len(emitted[0].ToolCalls) != 1 {
		t.Fatalf("unexpected finish result: rescued=%+v dead=%v err=%v emitted=%+v", rescued, dead, err, emitted)
	}
	if res.FinishReason != "tool_calls" {
		t.Fatalf("expected finish_reason=tool_calls, got %q", res.FinishReason)
	}

	// 2. Normal prose flushes immediately without waiting for Finish.
	var proseEmitted []model.StreamChunk
	s2 := NewToolCallRescueStream(tools, func(c model.StreamChunk) error {
		proseEmitted = append(proseEmitted, c)
		return nil
	})
	if err := s2.OnChunk(model.StreamChunk{Text: "Hello world"}); err != nil {
		t.Fatal(err)
	}
	if len(proseEmitted) != 1 || proseEmitted[0].Text != "Hello world" {
		t.Fatalf("expected normal prose to flush immediately, got %+v", proseEmitted)
	}
}
