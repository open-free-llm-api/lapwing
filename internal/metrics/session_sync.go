package metrics

import (
	"bufio"
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/open-free-llm-api/lapwing/internal/model"
)

type syncFileState struct {
	modTime    int64
	fileSize   int64
	lastOffset int64
}

type syncedSessionEntry struct {
	ExternalID       string
	Timestamp        time.Time
	Client           string
	Model            string
	PromptTokens     int
	CompletionTokens int
	CachedTokens     int
	ReasoningTokens  int
	DurationMs       int64
}

type antigravityTranscriptLine struct {
	StepIndex       int    `json:"step_index"`
	Type            string `json:"type"`
	CreatedAt       string `json:"created_at"`
	Model           string `json:"model"`
	InputTokens     int    `json:"input_tokens"`
	CacheReadTokens int    `json:"cache_read_tokens"`
	OutputTokens    int    `json:"output_tokens"`
}

type claudeTranscriptLine struct {
	Type      string `json:"type"`
	SessionID string `json:"sessionId"`
	RequestID string `json:"requestId"`
	Timestamp string `json:"timestamp"`
	Message   *struct {
		ID    string `json:"id"`
		Model string `json:"model"`
		Usage *struct {
			InputTokens              int `json:"input_tokens"`
			CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
			CacheReadInputTokens     int `json:"cache_read_input_tokens"`
			OutputTokens             int `json:"output_tokens"`
		} `json:"usage"`
	} `json:"message"`
}

type codexTokenUsage struct {
	InputTokens           int `json:"input_tokens"`
	CachedInputTokens     int `json:"cached_input_tokens"`
	OutputTokens          int `json:"output_tokens"`
	ReasoningOutputTokens int `json:"reasoning_output_tokens"`
	TotalTokens           int `json:"total_tokens"`
}

type codexTranscriptLine struct {
	Type      string          `json:"type"`
	Timestamp string          `json:"timestamp"`
	Payload   json.RawMessage `json:"payload"`
}

type codexMetaOrTurnPayload struct {
	Model string `json:"model"`
}

type codexEventPayload struct {
	Type string `json:"type"`
	Info *struct {
		TotalTokenUsage *codexTokenUsage `json:"total_token_usage"`
		LastTokenUsage  *codexTokenUsage `json:"last_token_usage"`
	} `json:"info"`
}

type opencodeMessageFile struct {
	ID         string `json:"id"`
	Role       string `json:"role"`
	ModelID    string `json:"modelID"`
	ProviderID string `json:"providerID"`
	Model      struct {
		ModelID string `json:"modelID"`
	} `json:"model"`
	Time struct {
		Created   int64 `json:"created"`
		Completed int64 `json:"completed"`
	} `json:"time"`
	Tokens *struct {
		Input     int `json:"input"`
		Output    int `json:"output"`
		Reasoning int `json:"reasoning"`
		Cache     struct {
			Read  int `json:"read"`
			Write int `json:"write"`
		} `json:"cache"`
	} `json:"tokens"`
}

type geminiSessionFile struct {
	SessionID string `json:"sessionId"`
	Messages  []struct {
		ID        string `json:"id"`
		Timestamp string `json:"timestamp"`
		Type      string `json:"type"`
		Model     string `json:"model"`
		Tokens    *struct {
			Input    int `json:"input"`
			Output   int `json:"output"`
			Cached   int `json:"cached"`
			Thoughts int `json:"thoughts"`
		} `json:"tokens"`
	} `json:"messages"`
}

type piTranscriptLine struct {
	Type      string `json:"type"`
	ID        string `json:"id"`
	Timestamp string `json:"timestamp"`
	Message   *struct {
		Role  string `json:"role"`
		Model string `json:"model"`
		Usage *struct {
			Input      int `json:"input"`
			Output     int `json:"output"`
			CacheRead  int `json:"cacheRead"`
			CacheWrite int `json:"cacheWrite"`
		} `json:"usage"`
	} `json:"message"`
}

func expandHomePath(raw, home string) string {
	p := strings.TrimSpace(raw)
	if p == "" {
		return ""
	}
	if p == "~" {
		return filepath.Clean(home)
	}
	if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		return filepath.Clean(filepath.Join(home, p[2:]))
	}
	return filepath.Clean(p)
}

func resolvePiSessionsDir(home string) string {
	if custom := strings.TrimSpace(os.Getenv("PI_CODING_AGENT_SESSION_DIR")); custom != "" {
		return expandHomePath(custom, home)
	}
	agentDir := filepath.Join(home, ".pi", "agent")
	if customAgentDir := strings.TrimSpace(os.Getenv("PI_CODING_AGENT_DIR")); customAgentDir != "" {
		agentDir = expandHomePath(customAgentDir, home)
	}
	return filepath.Join(agentDir, "sessions")
}

// SyncLocalSessionLogs performs a read-only incremental scan of local CLI session logs
// for Antigravity, Claude Code, Codex, OpenCode, and Gemini CLI, importing new token
// usage records idempotently while deduplicating overlapping gateway records.
func (m *Manager) SyncLocalSessionLogs() (model.SessionSyncResult, error) {
	res := model.SessionSyncResult{
		ByClient: make(map[string]int),
	}
	if m == nil || m.db == nil {
		return res, nil
	}

	m.syncMu.Lock()
	defer m.syncMu.Unlock()

	home := strings.TrimSpace(os.Getenv("HOME"))
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	if home == "" {
		return res, nil
	}
	codexHome := strings.TrimSpace(os.Getenv("CODEX_HOME"))
	if codexHome == "" {
		codexHome = filepath.Join(home, ".codex")
	}
	xdgDataHome := strings.TrimSpace(os.Getenv("XDG_DATA_HOME"))
	if xdgDataHome == "" {
		xdgDataHome = filepath.Join(home, ".local", "share")
	}

	prevStates, err := m.loadSyncStates()
	if err != nil {
		return res, fmt.Errorf("load session sync state: %w", err)
	}

	type syncTarget struct {
		client     string
		path       string
		surface    string
		relPath    string
		isJSONL    bool
		info       os.FileInfo
		prevState  syncFileState
		hasPrev    bool
	}

	var targets []syncTarget
	addTarget := func(client, path, surface, relPath string, isJSONL bool) {
		info, statErr := os.Stat(path)
		if statErr != nil || info.IsDir() || info.Size() == 0 {
			return
		}
		res.ScannedFiles++
		modNano := info.ModTime().UnixNano()
		prev, hasPrev := prevStates[path]
		if hasPrev && prev.modTime == modNano && prev.fileSize == info.Size() {
			res.Skipped++
			return
		}
		targets = append(targets, syncTarget{
			client:    client,
			path:      path,
			surface:   surface,
			relPath:   relPath,
			isJSONL:   isJSONL,
			info:      info,
			prevState: prev,
			hasPrev:   hasPrev,
		})
	}

	// 1. Antigravity (antigravity-cli, antigravity, antigravity-ide)
	for _, surface := range []string{"antigravity-cli", "antigravity", "antigravity-ide"} {
		pattern := filepath.Join(home, ".gemini", surface, "brain", "*", ".system_generated", "logs", "transcript.jsonl")
		if matches, globErr := filepath.Glob(pattern); globErr == nil {
			sort.Strings(matches)
			for _, p := range matches {
				addTarget("Antigravity", p, surface, p, true)
			}
		}
	}

	// 2. Claude Code (~/.claude/projects/**/*.jsonl)
	claudeRoot := filepath.Join(home, ".claude", "projects")
	if _, statErr := os.Stat(claudeRoot); statErr == nil {
		_ = filepath.WalkDir(claudeRoot, func(p string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil || d == nil || d.IsDir() {
				return nil
			}
			if strings.HasSuffix(strings.ToLower(d.Name()), ".jsonl") {
				rel, _ := filepath.Rel(claudeRoot, p)
				addTarget("Claude Code", p, "", rel, true)
			}
			return nil
		})
	}

	// 3. Codex (<CODEX_HOME or ~/.codex>/sessions/**/*.jsonl)
	codexRoot := filepath.Join(codexHome, "sessions")
	if _, statErr := os.Stat(codexRoot); statErr == nil {
		_ = filepath.WalkDir(codexRoot, func(p string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil || d == nil || d.IsDir() {
				return nil
			}
			if strings.HasSuffix(strings.ToLower(d.Name()), ".jsonl") {
				rel, _ := filepath.Rel(codexRoot, p)
				addTarget("Codex", p, "", rel, true)
			}
			return nil
		})
	}

	// 4. OpenCode (<XDG_DATA_HOME or ~/.local/share>/opencode/storage/message/**/*.json)
	opencodeRoot := filepath.Join(xdgDataHome, "opencode", "storage", "message")
	if _, statErr := os.Stat(opencodeRoot); statErr == nil {
		_ = filepath.WalkDir(opencodeRoot, func(p string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil || d == nil || d.IsDir() {
				return nil
			}
			if strings.HasSuffix(strings.ToLower(d.Name()), ".json") {
				rel, _ := filepath.Rel(opencodeRoot, p)
				addTarget("OpenCode", p, "", rel, false)
			}
			return nil
		})
	}

	// 5. Gemini CLI (~/.gemini/tmp/*/chats/session-*.json)
	geminiTmpRoot := filepath.Join(home, ".gemini", "tmp")
	geminiPattern := filepath.Join(geminiTmpRoot, "*", "chats", "session-*.json")
	if matches, globErr := filepath.Glob(geminiPattern); globErr == nil {
		sort.Strings(matches)
		for _, p := range matches {
			rel, _ := filepath.Rel(geminiTmpRoot, p)
			addTarget("Gemini CLI", p, "", rel, false)
		}
	}

	// 6. Pi Coding Agent (<PI_CODING_AGENT_SESSION_DIR> or <PI_CODING_AGENT_DIR or ~/.pi/agent>/sessions/**/*.jsonl)
	piRoot := resolvePiSessionsDir(home)
	if _, statErr := os.Stat(piRoot); statErr == nil {
		_ = filepath.WalkDir(piRoot, func(p string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil || d == nil || d.IsDir() {
				return nil
			}
			if strings.HasSuffix(strings.ToLower(d.Name()), ".jsonl") {
				rel, _ := filepath.Rel(piRoot, p)
				addTarget("Pi", p, "", rel, true)
			}
			return nil
		})
	}

	if len(targets) == 0 {
		nowUnix := time.Now().Unix()
		m.lastSyncAt.Store(nowUnix)
		res.LastSyncAt = nowUnix
		return res, nil
	}

	tx, err := m.db.Begin()
	if err != nil {
		return res, fmt.Errorf("begin session sync tx: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	gwCheckStmt, err := tx.Prepare(`
		SELECT completion_tokens, COALESCE(client, '')
		FROM requests
		WHERE source = 'gateway'
		  AND (model = ? OR requested_model = ? OR model = ? OR requested_model = ?)
		  AND timestamp BETWEEN ? AND ?
	`)
	if err != nil {
		return res, fmt.Errorf("prepare gateway dedup query: %w", err)
	}
	defer gwCheckStmt.Close()

	insertStmt, err := tx.Prepare(`
		INSERT OR IGNORE INTO requests (
			timestamp, date, hour, client, requested_model, provider, model,
			prompt_tokens, completion_tokens, cached_tokens, cache_hit, reasoning_tokens,
			total_tokens, duration_ms, ttft_ms, status_code, source, external_id, success, error_msg
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, 0, 'session_log', ?, 1, '')
	`)
	if err != nil {
		return res, fmt.Errorf("prepare session insert stmt: %w", err)
	}
	defer insertStmt.Close()

	stateStmt, err := tx.Prepare(`
		INSERT INTO session_sync_state (file_path, mod_time, file_size, last_offset, updated_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(file_path) DO UPDATE SET
			mod_time = excluded.mod_time,
			file_size = excluded.file_size,
			last_offset = excluded.last_offset,
			updated_at = excluded.updated_at
	`)
	if err != nil {
		return res, fmt.Errorf("prepare sync state stmt: %w", err)
	}
	defer stateStmt.Close()

	nowUnix := time.Now().Unix()

	for _, t := range targets {
		startOffset := int64(0)
		if t.isJSONL && t.hasPrev && t.prevState.lastOffset > 0 && t.info.Size() >= t.prevState.lastOffset {
			startOffset = t.prevState.lastOffset
		}

		var entries []syncedSessionEntry
		newOffset := t.info.Size()
		var parseErr error

		switch t.client {
		case "Antigravity":
			entries, newOffset, parseErr = parseAntigravityTranscript(t.path, t.surface, startOffset, t.info.ModTime())
		case "Claude Code":
			entries, newOffset, parseErr = parseClaudeTranscript(t.path, startOffset, t.info.ModTime())
		case "Codex":
			entries, newOffset, parseErr = parseCodexTranscript(t.path, t.relPath, startOffset, t.info.ModTime())
		case "OpenCode":
			entries, parseErr = parseOpenCodeMessage(t.path, t.info.ModTime())
		case "Gemini CLI":
			entries, parseErr = parseGeminiSession(t.path, t.relPath, t.info.ModTime())
		case "Pi":
			entries, newOffset, parseErr = parsePiTranscript(t.path, t.relPath, startOffset, t.info.ModTime())
		}
		if parseErr != nil {
			continue
		}

		for _, e := range entries {
			if e.Model == "" {
				e.Model = "unknown"
			}
			tsLocal := e.Timestamp.Local()
			tsUTC := e.Timestamp.UTC()

			if hasOverlappingGatewayRecord(gwCheckStmt, e.Client, e.Model, tsUTC, e.CompletionTokens) {
				res.Skipped++
				continue
			}

			cacheHitInt := 0
			if e.CachedTokens > 0 {
				cacheHitInt = 1
			}
			totalTokens := e.PromptTokens + e.CompletionTokens
			execRes, execErr := insertStmt.Exec(
				tsUTC.Format("2006-01-02 15:04:05"),
				tsLocal.Format("2006-01-02"),
				tsLocal.Format("15:00"),
				e.Client,
				e.Model,
				"",
				e.Model,
				e.PromptTokens,
				e.CompletionTokens,
				e.CachedTokens,
				cacheHitInt,
				e.ReasoningTokens,
				totalTokens,
				e.DurationMs,
				e.ExternalID,
			)
			if execErr != nil {
				continue
			}
			if affected, _ := execRes.RowsAffected(); affected > 0 {
				res.Imported++
				res.ByClient[e.Client]++
			} else {
				res.Skipped++
			}
		}

		_, _ = stateStmt.Exec(t.path, t.info.ModTime().UnixNano(), t.info.Size(), newOffset, nowUnix)
	}

	if err := tx.Commit(); err != nil {
		return res, fmt.Errorf("commit session sync tx: %w", err)
	}

	doneUnix := time.Now().Unix()
	m.lastSyncAt.Store(doneUnix)
	res.LastSyncAt = doneUnix
	return res, nil
}

func (m *Manager) loadSyncStates() (map[string]syncFileState, error) {
	states := make(map[string]syncFileState)
	rows, err := m.db.Query(`SELECT file_path, mod_time, file_size, last_offset FROM session_sync_state`)
	if err != nil {
		return states, err
	}
	defer rows.Close()
	for rows.Next() {
		var p string
		var st syncFileState
		if err := rows.Scan(&p, &st.modTime, &st.fileSize, &st.lastOffset); err == nil {
			states[p] = st
		}
	}
	return states, nil
}

func isCompatibleDedupClient(sessionClient, gatewayClient string, completionTokens int) bool {
	sc := strings.ToLower(strings.TrimSpace(sessionClient))
	gc := strings.ToLower(strings.TrimSpace(gatewayClient))
	if sc == gc {
		return true
	}
	if sc == "antigravity" && gc == "antigravity cli" {
		return true
	}
	if completionTokens > 0 {
		switch gc {
		case "", "unknown", "other", "openai", "openai client", "node", "undici", "axios", "go-http-client", "curl":
			return true
		}
	}
	return false
}

func hasOverlappingGatewayRecord(stmt *sql.Stmt, client, modelName string, tsUTC time.Time, completionTokens int) bool {
	winStart := tsUTC.Add(-15 * time.Second).Format("2006-01-02 15:04:05")
	winEnd := tsUTC.Add(15 * time.Second).Format("2006-01-02 15:04:05")
	baseModel := modelName
	if idx := strings.IndexByte(modelName, '/'); idx > 0 && idx < len(modelName)-1 {
		baseModel = modelName[idx+1:]
	}
	rows, err := stmt.Query(modelName, modelName, baseModel, baseModel, winStart, winEnd)
	if err != nil {
		return false
	}
	defer rows.Close()

	tolerance := completionTokens * 5 / 100
	if completionTokens > 0 && tolerance < 1 {
		tolerance = 1
	}

	for rows.Next() {
		var gwOut int
		var gwClient string
		if err := rows.Scan(&gwOut, &gwClient); err == nil {
			if !isCompatibleDedupClient(client, gwClient, completionTokens) {
				continue
			}
			diff := gwOut - completionTokens
			if diff < 0 {
				diff = -diff
			}
			if diff <= tolerance {
				return true
			}
		}
	}
	return false
}

func parseSessionTimestamp(raw string, fallback time.Time) time.Time {
	raw = strings.TrimSpace(raw)
	if raw != "" {
		for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
			if t, err := time.Parse(layout, raw); err == nil {
				return t
			}
		}
	}
	if !fallback.IsZero() {
		return fallback
	}
	return time.Now()
}

func readJSONLLinesFromOffset(path string, startOffset int64, fn func(lineOffset int64, lineNum int, line []byte)) (int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return startOffset, err
	}
	defer f.Close()

	if startOffset > 0 {
		if _, err := f.Seek(startOffset, io.SeekStart); err != nil {
			return startOffset, err
		}
	}

	reader := bufio.NewReaderSize(f, 64*1024)
	curOffset := startOffset
	newOffset := startOffset
	lineNum := 0

	for {
		raw, readErr := reader.ReadBytes('\n')
		if len(raw) > 0 {
			lineNum++
			endsWithNL := raw[len(raw)-1] == '\n'
			trimmed := bytes.TrimSpace(raw)
			if len(trimmed) == 0 {
				if endsWithNL {
					newOffset += int64(len(raw))
				}
			} else {
				if !endsWithNL && readErr == io.EOF && !json.Valid(trimmed) {
					// Partial trailing line still being flushed; stop before it so next sync retries.
					break
				}
				newOffset += int64(len(raw))
				fn(curOffset, lineNum, trimmed)
			}
			curOffset += int64(len(raw))
		}
		if readErr != nil {
			if readErr == io.EOF {
				break
			}
			return newOffset, readErr
		}
	}
	return newOffset, nil
}

func parseAntigravityTranscript(path, surface string, startOffset int64, modTime time.Time) ([]syncedSessionEntry, int64, error) {
	// Path format: ~/.gemini/<surface>/brain/<convID>/.system_generated/logs/transcript.jsonl
	convID := filepath.Base(filepath.Dir(filepath.Dir(filepath.Dir(path))))
	var entries []syncedSessionEntry

	newOffset, err := readJSONLLinesFromOffset(path, startOffset, func(lineOffset int64, lineNum int, line []byte) {
		var rec antigravityTranscriptLine
		if json.Unmarshal(line, &rec) != nil {
			return
		}
		if rec.Type != "PLANNER_RESPONSE" {
			return
		}
		if rec.InputTokens == 0 && rec.OutputTokens == 0 && rec.CacheReadTokens == 0 {
			return
		}
		// In Antigravity transcript.jsonl, input_tokens is uncached/new input and cache_read_tokens is cached input.
		promptTokens := rec.InputTokens + rec.CacheReadTokens
		entries = append(entries, syncedSessionEntry{
			ExternalID:       fmt.Sprintf("antigravity:%s:%s:%d", surface, convID, rec.StepIndex),
			Timestamp:        parseSessionTimestamp(rec.CreatedAt, modTime),
			Client:           "Antigravity",
			Model:            rec.Model,
			PromptTokens:     promptTokens,
			CompletionTokens: rec.OutputTokens,
			CachedTokens:     rec.CacheReadTokens,
		})
	})
	return entries, newOffset, err
}

func parseClaudeTranscript(path string, startOffset int64, modTime time.Time) ([]syncedSessionEntry, int64, error) {
	fallbackSession := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	var entries []syncedSessionEntry
	byExtID := make(map[string]int)

	newOffset, err := readJSONLLinesFromOffset(path, startOffset, func(lineOffset int64, lineNum int, line []byte) {
		var rec claudeTranscriptLine
		if json.Unmarshal(line, &rec) != nil {
			return
		}
		if rec.Type != "assistant" || rec.Message == nil || rec.Message.Usage == nil {
			return
		}
		u := rec.Message.Usage
		if u.InputTokens == 0 && u.CacheCreationInputTokens == 0 && u.CacheReadInputTokens == 0 && u.OutputTokens == 0 {
			return
		}

		sessionID := strings.TrimSpace(rec.SessionID)
		if sessionID == "" {
			sessionID = fallbackSession
		}
		msgID := strings.TrimSpace(rec.Message.ID)
		if msgID == "" {
			msgID = strings.TrimSpace(rec.RequestID)
		}
		if msgID == "" {
			msgID = fmt.Sprintf("off%d", lineOffset)
		}
		extID := "claude:" + sessionID + ":" + msgID

		entry := syncedSessionEntry{
			ExternalID:       extID,
			Timestamp:        parseSessionTimestamp(rec.Timestamp, modTime),
			Client:           "Claude Code",
			Model:            rec.Message.Model,
			PromptTokens:     u.InputTokens + u.CacheCreationInputTokens + u.CacheReadInputTokens,
			CompletionTokens: u.OutputTokens,
			CachedTokens:     u.CacheReadInputTokens,
		}

		if idx, exists := byExtID[extID]; exists {
			if entry.CompletionTokens >= entries[idx].CompletionTokens {
				entries[idx] = entry
			}
			return
		}
		byExtID[extID] = len(entries)
		entries = append(entries, entry)
	})
	return entries, newOffset, err
}

func findLastCodexModelBeforeOffset(path string, limitOffset int64) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()

	reader := bufio.NewReaderSize(io.LimitReader(f, limitOffset), 64*1024)
	var lastModel string
	for {
		raw, readErr := reader.ReadBytes('\n')
		if len(raw) > 0 {
			var rec codexTranscriptLine
			if json.Unmarshal(bytes.TrimSpace(raw), &rec) == nil {
				if rec.Type == "turn_context" || rec.Type == "session_meta" {
					var p codexMetaOrTurnPayload
					if json.Unmarshal(rec.Payload, &p) == nil && p.Model != "" {
						lastModel = p.Model
					}
				}
			}
		}
		if readErr != nil {
			break
		}
	}
	return lastModel
}

func parseCodexTranscript(path, relPath string, startOffset int64, modTime time.Time) ([]syncedSessionEntry, int64, error) {
	var entries []syncedSessionEntry
	var currentModel string
	var prevTotal *codexTokenUsage
	checkedPrefixModel := startOffset == 0
	slashRel := filepath.ToSlash(relPath)

	newOffset, err := readJSONLLinesFromOffset(path, startOffset, func(lineOffset int64, lineNum int, line []byte) {
		var rec codexTranscriptLine
		if json.Unmarshal(line, &rec) != nil {
			return
		}
		switch rec.Type {
		case "session_meta", "turn_context":
			var p codexMetaOrTurnPayload
			if json.Unmarshal(rec.Payload, &p) == nil && p.Model != "" {
				currentModel = p.Model
			}
		case "event_msg":
			var p codexEventPayload
			if json.Unmarshal(rec.Payload, &p) != nil || p.Type != "token_count" || p.Info == nil {
				return
			}

			var usage *codexTokenUsage
			if p.Info.LastTokenUsage != nil {
				if prevTotal != nil && p.Info.TotalTokenUsage != nil && *prevTotal == *p.Info.TotalTokenUsage {
					return
				}
				u := *p.Info.LastTokenUsage
				usage = &u
			} else if p.Info.TotalTokenUsage != nil {
				tot := *p.Info.TotalTokenUsage
				if prevTotal != nil {
					if tot == *prevTotal {
						return
					}
					if tot.InputTokens >= prevTotal.InputTokens && tot.OutputTokens >= prevTotal.OutputTokens {
						usage = &codexTokenUsage{
							InputTokens:           tot.InputTokens - prevTotal.InputTokens,
							CachedInputTokens:     max(0, tot.CachedInputTokens-prevTotal.CachedInputTokens),
							OutputTokens:          tot.OutputTokens - prevTotal.OutputTokens,
							ReasoningOutputTokens: max(0, tot.ReasoningOutputTokens-prevTotal.ReasoningOutputTokens),
						}
					}
				} else {
					usage = &tot
				}
			}
			if p.Info.TotalTokenUsage != nil {
				cp := *p.Info.TotalTokenUsage
				prevTotal = &cp
			}
			if usage == nil {
				return
			}
			if usage.InputTokens == 0 && usage.OutputTokens == 0 && usage.CachedInputTokens == 0 {
				return
			}

			if currentModel == "" && !checkedPrefixModel {
				checkedPrefixModel = true
				currentModel = findLastCodexModelBeforeOffset(path, startOffset)
			}
			mdl := currentModel
			if mdl == "" {
				mdl = "codex"
			}

			entries = append(entries, syncedSessionEntry{
				ExternalID:       fmt.Sprintf("codex:%s:%d:%d", slashRel, lineOffset, lineNum),
				Timestamp:        parseSessionTimestamp(rec.Timestamp, modTime),
				Client:           "Codex",
				Model:            mdl,
				PromptTokens:     usage.InputTokens,
				CompletionTokens: usage.OutputTokens,
				CachedTokens:     usage.CachedInputTokens,
				ReasoningTokens:  usage.ReasoningOutputTokens,
			})
		}
	})
	return entries, newOffset, err
}

func parseOpenCodeMessage(path string, modTime time.Time) ([]syncedSessionEntry, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var msg opencodeMessageFile
	if err := json.Unmarshal(data, &msg); err != nil {
		return nil, err
	}
	if msg.Role != "assistant" || msg.Tokens == nil {
		return nil, nil
	}
	promptTokens := msg.Tokens.Input + msg.Tokens.Cache.Read + msg.Tokens.Cache.Write
	completionTokens := msg.Tokens.Output
	if promptTokens == 0 && completionTokens == 0 {
		return nil, nil
	}

	mdl := msg.ModelID
	if mdl == "" {
		mdl = msg.Model.ModelID
	}
	id := strings.TrimSpace(msg.ID)
	if id == "" {
		id = strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	}
	ts := modTime
	if msg.Time.Created > 0 {
		ts = time.UnixMilli(msg.Time.Created)
	}
	var durMs int64
	if msg.Time.Created > 0 && msg.Time.Completed > msg.Time.Created {
		durMs = msg.Time.Completed - msg.Time.Created
	}

	return []syncedSessionEntry{{
		ExternalID:       "opencode:" + id,
		Timestamp:        ts,
		Client:           "OpenCode",
		Model:            mdl,
		PromptTokens:     promptTokens,
		CompletionTokens: completionTokens,
		CachedTokens:     msg.Tokens.Cache.Read,
		ReasoningTokens:  msg.Tokens.Reasoning,
		DurationMs:       durMs,
	}}, nil
}

func parseGeminiSession(path, relPath string, modTime time.Time) ([]syncedSessionEntry, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var sess geminiSessionFile
	if err := json.Unmarshal(data, &sess); err != nil {
		return nil, err
	}
	slashRel := filepath.ToSlash(relPath)
	var entries []syncedSessionEntry
	for idx, msg := range sess.Messages {
		if msg.Type != "gemini" || msg.Tokens == nil {
			continue
		}
		t := msg.Tokens
		if t.Input == 0 && t.Output == 0 && t.Cached == 0 && t.Thoughts == 0 {
			continue
		}
		msgID := strings.TrimSpace(msg.ID)
		if msgID == "" {
			msgID = strconv.Itoa(idx)
		}
		entries = append(entries, syncedSessionEntry{
			ExternalID:       fmt.Sprintf("gemini:%s:%s", slashRel, msgID),
			Timestamp:        parseSessionTimestamp(msg.Timestamp, modTime),
			Client:           "Gemini CLI",
			Model:            msg.Model,
			PromptTokens:     t.Input,
			CompletionTokens: t.Output + t.Thoughts,
			CachedTokens:     t.Cached,
			ReasoningTokens:  t.Thoughts,
		})
	}
	return entries, nil
}

func parsePiTranscript(path, relPath string, startOffset int64, modTime time.Time) ([]syncedSessionEntry, int64, error) {
	sessionSlug := strings.TrimSuffix(filepath.ToSlash(relPath), filepath.Ext(relPath))
	if sessionSlug == "" || sessionSlug == "." {
		sessionSlug = strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	}
	var entries []syncedSessionEntry

	newOffset, err := readJSONLLinesFromOffset(path, startOffset, func(lineOffset int64, lineNum int, line []byte) {
		var rec piTranscriptLine
		if json.Unmarshal(line, &rec) != nil {
			return
		}
		if rec.Type != "message" || rec.Message == nil || rec.Message.Role != "assistant" || rec.Message.Usage == nil {
			return
		}
		u := rec.Message.Usage
		if u.Input == 0 && u.CacheWrite == 0 && u.CacheRead == 0 && u.Output == 0 {
			return
		}
		entryID := strings.TrimSpace(rec.ID)
		if entryID == "" {
			entryID = fmt.Sprintf("off%d", lineOffset)
		}
		entries = append(entries, syncedSessionEntry{
			ExternalID:       "pi:" + sessionSlug + ":" + entryID,
			Timestamp:        parseSessionTimestamp(rec.Timestamp, modTime),
			Client:           "Pi",
			Model:            strings.TrimSpace(rec.Message.Model),
			PromptTokens:     u.Input + u.CacheWrite + u.CacheRead,
			CompletionTokens: u.Output,
			CachedTokens:     u.CacheRead,
		})
	})
	return entries, newOffset, err
}
