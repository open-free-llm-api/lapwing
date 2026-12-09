package server

import (
	"net/http/httptest"
	"testing"
)

func TestExtractSessionIdentity(t *testing.T) {
	t.Run("claude code session and subagent headers", func(t *testing.T) {
		req := httptest.NewRequest("POST", "/v1/messages", nil)
		req.Header.Set("X-Claude-Code-Session-Id", "cc-sess-123")
		req.Header.Set("X-Claude-Code-Agent-Id", "agent-explore-9")

		sid, sub := extractSessionIdentity(req, map[string]any{
			"user_id": "user_abc_account_def_session_fallback",
		})
		if sid != "cc-sess-123" {
			t.Fatalf("expected header session id cc-sess-123, got %q", sid)
		}
		if sub != "agent-explore-9" {
			t.Fatalf("expected subagent id agent-explore-9, got %q", sub)
		}
	})

	t.Run("opencode and codex headers", func(t *testing.T) {
		reqOC := httptest.NewRequest("POST", "/v1/messages", nil)
		reqOC.Header.Set("x-opencode-session", "oc-42")
		if sid, _ := extractSessionIdentity(reqOC, nil); sid != "oc-42" {
			t.Fatalf("expected oc-42, got %q", sid)
		}

		reqCodex := httptest.NewRequest("POST", "/v1/responses", nil)
		reqCodex.Header.Set("session_id", "codex-thread-7")
		if sid, _ := extractSessionIdentity(reqCodex, nil); sid != "codex-thread-7" {
			t.Fatalf("expected codex-thread-7, got %q", sid)
		}
	})

	t.Run("metadata user_id json and legacy formats", func(t *testing.T) {
		req := httptest.NewRequest("POST", "/v1/messages", nil)
		if sid, _ := extractSessionIdentity(req, map[string]any{
			"user_id": `{"device_id":"d1","session_id":"json-sess-99"}`,
		}); sid != "json-sess-99" {
			t.Fatalf("expected json-sess-99, got %q", sid)
		}

		if sid, _ := extractSessionIdentity(req, map[string]any{
			"user_id": "user_deadbeef_account_1234_session_legacy-uuid-77",
		}); sid != "legacy-uuid-77" {
			t.Fatalf("expected legacy-uuid-77, got %q", sid)
		}
	})

	t.Run("body client_metadata codex turn thread_id", func(t *testing.T) {
		body := []byte(`{"model":"auto","client_metadata":{"x-codex-turn-metadata":"{\"thread_id\":\"thr-555\",\"turn_id\":\"t1\"}"}}`)
		meta := extractBodyMetadata(body)
		if sid, _ := extractSessionIdentity(nil, meta); sid != "thr-555" {
			t.Fatalf("expected thr-555, got %q", sid)
		}
	})

	t.Run("body metadata without session_id still falls back to client_metadata", func(t *testing.T) {
		body := []byte(`{"model":"auto","metadata":{"env":"dev"},"client_metadata":{"thread_id":"thr-888"}}`)
		meta := extractBodyMetadata(body)
		if sid, _ := extractSessionIdentity(nil, meta); sid != "thr-888" {
			t.Fatalf("expected thr-888, got %q", sid)
		}
	})
}
