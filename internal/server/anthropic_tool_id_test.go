package server

import (
	"regexp"
	"strings"
	"testing"
)

func TestSanitizeAnthropicToolID(t *testing.T) {
	anthropicPattern := regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

	cases := []struct {
		in   string
		want string
	}{
		{"toolu_01ABC-xyz_9", "toolu_01ABC-xyz_9"},
		{"functions.read_file:0", "functions_read_file_0"},
		{"call:123/abc+def=", "call_123_abc_def_"},
	}
	for _, tc := range cases {
		got := sanitizeAnthropicToolID(tc.in)
		if got != tc.want {
			t.Fatalf("sanitizeAnthropicToolID(%q) = %q, want %q", tc.in, got, tc.want)
		}
		if !anthropicPattern.MatchString(got) {
			t.Fatalf("sanitizeAnthropicToolID(%q) = %q does not match Anthropic charset", tc.in, got)
		}
	}

	emptyGot := sanitizeAnthropicToolID("   ")
	if !strings.HasPrefix(emptyGot, "toolu_") || !anthropicPattern.MatchString(emptyGot) {
		t.Fatalf("sanitizeAnthropicToolID(blank) = %q, want toolu_* matching Anthropic charset", emptyGot)
	}
}
