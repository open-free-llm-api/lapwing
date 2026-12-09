package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
)

const (
	maxSessionIDLen  = 256
	maxSubagentIDLen = 128
)

var explicitSessionHeaders = []string{
	"X-Claude-Code-Session-Id",
	"Claude-Code-Session-Id",
	"x-opencode-session",
	"session_id",
	"X-Session-Id",
	"session-id",
	"thread-id",
	"X-Thread-Id",
}

func sanitizeSessionToken(raw string, maxLen int) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if len(s) > maxLen {
		s = s[:maxLen]
	}
	return s
}

func extractSessionFromMetadataMap(meta map[string]any) string {
	if len(meta) == 0 {
		return ""
	}
	if sid, ok := meta["session_id"].(string); ok {
		if cleaned := sanitizeSessionToken(sid, maxSessionIDLen); cleaned != "" {
			return cleaned
		}
	}
	if tid, ok := meta["thread_id"].(string); ok {
		if cleaned := sanitizeSessionToken(tid, maxSessionIDLen); cleaned != "" {
			return cleaned
		}
	}
	if uid, ok := meta["user_id"].(string); ok {
		uid = strings.TrimSpace(uid)
		if uid != "" {
			// Newer Claude Code sends JSON string in metadata.user_id, e.g. {"session_id":"..."}.
			if strings.HasPrefix(uid, "{") {
				var parsed map[string]any
				if json.Unmarshal([]byte(uid), &parsed) == nil {
					if sid, ok := parsed["session_id"].(string); ok {
						if cleaned := sanitizeSessionToken(sid, maxSessionIDLen); cleaned != "" {
							return cleaned
						}
					}
				}
			}
			// Legacy Claude Code format: user_<hash>_account_<id>_session_<uuid>.
			if idx := strings.LastIndex(uid, "_session_"); idx >= 0 {
				if cleaned := sanitizeSessionToken(uid[idx+len("_session_"):], maxSessionIDLen); cleaned != "" {
					return cleaned
				}
			}
		}
	}
	// Codex client_metadata may embed x-codex-turn-metadata JSON string with thread_id.
	if rawTurn, ok := meta["x-codex-turn-metadata"].(string); ok && strings.HasPrefix(strings.TrimSpace(rawTurn), "{") {
		var turnMeta map[string]any
		if json.Unmarshal([]byte(rawTurn), &turnMeta) == nil {
			if tid, ok := turnMeta["thread_id"].(string); ok {
				if cleaned := sanitizeSessionToken(tid, maxSessionIDLen); cleaned != "" {
					return cleaned
				}
			}
		}
	}
	return ""
}

// extractBodyMetadata extracts top-level metadata/client_metadata maps from raw request JSON
// without re-decoding full message arrays unless metadata keys are present.
func extractBodyMetadata(bodyBytes []byte) map[string]any {
	if len(bodyBytes) == 0 || (!bytes.Contains(bodyBytes, []byte(`"metadata"`)) && !bytes.Contains(bodyBytes, []byte(`"client_metadata"`))) {
		return nil
	}
	var env struct {
		Metadata       map[string]any `json:"metadata"`
		ClientMetadata map[string]any `json:"client_metadata"`
	}
	if json.Unmarshal(bodyBytes, &env) != nil {
		return nil
	}
	if len(env.Metadata) == 0 {
		return env.ClientMetadata
	}
	if len(env.ClientMetadata) == 0 {
		return env.Metadata
	}
	merged := make(map[string]any, len(env.Metadata)+len(env.ClientMetadata))
	for k, v := range env.ClientMetadata {
		merged[k] = v
	}
	for k, v := range env.Metadata {
		merged[k] = v
	}
	return merged
}

// extractSessionIdentity extracts an explicit client session ID (and optional subagent ID)
// from request headers and metadata so multi-turn conversations and side-queries stay pinned
// to the same upstream route even when prompts or history change.
func extractSessionIdentity(r *http.Request, metadata map[string]any) (sessionID, subagentID string) {
	if r != nil {
		subagentID = sanitizeSessionToken(r.Header.Get("X-Claude-Code-Agent-Id"), maxSubagentIDLen)
		for _, h := range explicitSessionHeaders {
			if val := sanitizeSessionToken(r.Header.Get(h), maxSessionIDLen); val != "" {
				return val, subagentID
			}
		}
	}
	if sid := extractSessionFromMetadataMap(metadata); sid != "" {
		return sid, subagentID
	}
	return "", subagentID
}
