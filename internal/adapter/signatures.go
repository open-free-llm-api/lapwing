package adapter

import (
	"context"
	"database/sql"
	"github.com/open-free-llm-api/lapwing/internal/model"
	"github.com/open-free-llm-api/lapwing/internal/trace"
	"log"
	"sync"
)

var sigStore signatureStore

type signatureEntry struct {
	Part     model.GeminiPart
	Provider string
	Model    string
}

type signatureStore struct {
	mu      sync.RWMutex
	entries map[string]signatureEntry // L1 in-memory cache
	db      *sql.DB
	ready   bool
}

// InitSignatureStore creates the thought_signatures table and loads existing
// entries into the L1 cache. Call once at startup after the DB is ready.
func InitSignatureStore(db *sql.DB) {
	sigStore.mu.Lock()
	defer sigStore.mu.Unlock()
	sigStore.db = db
	sigStore.entries = make(map[string]signatureEntry)
	sigStore.ready = true

	if db == nil {
		return
	}

	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS thought_signatures (
		call_id    TEXT PRIMARY KEY,
		signature  TEXT NOT NULL DEFAULT '',
		fn_name    TEXT NOT NULL DEFAULT '',
		fn_id      TEXT NOT NULL DEFAULT '',
		provider   TEXT NOT NULL DEFAULT '',
		model      TEXT NOT NULL DEFAULT '',
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP
	)`)
	if err != nil {
		log.Printf("[Signatures] failed to create thought_signatures table: %v", err)
		return
	}
	// Backfill columns for legacy schemas.
	_, _ = db.Exec(`ALTER TABLE thought_signatures ADD COLUMN provider TEXT NOT NULL DEFAULT ''`)
	_, _ = db.Exec(`ALTER TABLE thought_signatures ADD COLUMN model TEXT NOT NULL DEFAULT ''`)
	_, _ = db.Exec(`DELETE FROM thought_signatures WHERE created_at < datetime('now', '-7 days')`)

	rows, err := db.Query(`SELECT call_id, signature, fn_name, fn_id, provider, model FROM thought_signatures ORDER BY created_at DESC LIMIT 5000`)
	if err != nil {
		return
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var id, sig, name, fnID, prov, mdl string
		if err := rows.Scan(&id, &sig, &name, &fnID, &prov, &mdl); err == nil {
			sigStore.entries[id] = signatureEntry{
				Part: model.GeminiPart{
					ThoughtSignature: sig,
					FunctionCall:     &model.GeminiFunctionCall{ID: fnID, Name: name},
				},
				Provider: prov,
				Model:    mdl,
			}
			n++
		}
	}
	if n > 0 {
		log.Printf("[Signatures] loaded %d cached thought signatures from SQLite", n)
	}
}

func rememberGeminiCall(id string, part model.GeminiPart) {
	rememberGeminiCallWithOrigin(id, part, "", "")
}

func rememberGeminiCallWithProvider(id string, part model.GeminiPart, provider string) {
	rememberGeminiCallWithOrigin(id, part, provider, "")
}

func rememberGeminiCallWithOrigin(id string, part model.GeminiPart, provider, modelName string) {
	if part.FunctionCall == nil {
		return
	}
	entry := signatureEntry{
		Part: model.GeminiPart{
			ThoughtSignature: part.ThoughtSignature,
			FunctionCall:     &model.GeminiFunctionCall{ID: part.FunctionCall.ID, Name: part.FunctionCall.Name},
		},
		Provider: provider,
		Model:    NormalizeModel(modelName),
	}

	sigStore.mu.Lock()
	if sigStore.entries == nil {
		sigStore.entries = make(map[string]signatureEntry)
	}
	if len(sigStore.entries) >= 5000 {
		for k := range sigStore.entries {
			delete(sigStore.entries, k)
			break
		}
	}
	sigStore.entries[id] = entry
	db := sigStore.db
	sigStore.mu.Unlock()

	if db != nil {
		_, _ = db.Exec(
			`INSERT OR REPLACE INTO thought_signatures (call_id, signature, fn_name, fn_id, provider, model) VALUES (?, ?, ?, ?, ?, ?)`,
			id, part.ThoughtSignature, part.FunctionCall.Name, part.FunctionCall.ID, provider, entry.Model,
		)
	}
}

func recalledGeminiCall(id string) model.GeminiPart {
	part, _, _ := recalledGeminiCallWithOrigin(id)
	return part
}

// RecalledThoughtSignature returns the cached thoughtSignature for a Gemini tool call ID, if any.
func RecalledThoughtSignature(id string) string {
	if id == "" {
		return ""
	}
	return recalledGeminiCall(id).ThoughtSignature
}

func recalledGeminiCallWithOrigin(id string) (model.GeminiPart, string, string) {
	sigStore.mu.RLock()
	entry, ok := sigStore.entries[id]
	db := sigStore.db
	sigStore.mu.RUnlock()
	if ok {
		return entry.Part, entry.Provider, entry.Model
	}

	if db != nil {
		var sig, name, fnID, prov, mdl string
		if err := db.QueryRow(
			`SELECT signature, fn_name, fn_id, provider, model FROM thought_signatures WHERE call_id = ?`, id,
		).Scan(&sig, &name, &fnID, &prov, &mdl); err == nil {
			entry = signatureEntry{
				Part: model.GeminiPart{
					ThoughtSignature: sig,
					FunctionCall:     &model.GeminiFunctionCall{ID: fnID, Name: name},
				},
				Provider: prov,
				Model:    mdl,
			}
			sigStore.mu.Lock()
			if sigStore.entries == nil {
				sigStore.entries = make(map[string]signatureEntry)
			}
			if len(sigStore.entries) >= 5000 {
				for k := range sigStore.entries {
					delete(sigStore.entries, k)
					break
				}
			}
			sigStore.entries[id] = entry
			sigStore.mu.Unlock()
			return entry.Part, entry.Provider, entry.Model
		}
	}
	return model.GeminiPart{}, "", ""
}

func TraceToolHistory(ctx context.Context, req model.CodexRequest) {
	for _, m := range RequestMessages(req) {
		for _, tc := range m.ToolCalls {
			saved := recalledGeminiCall(tc.ID)
			trace.Event(ctx, "tool.history", map[string]interface{}{"call_id": tc.ID, "signature_cache_hit": saved.FunctionCall != nil, "signature_present": saved.ThoughtSignature != ""})
		}
		if m.ToolCallID != "" {
			trace.Event(ctx, "tool.result", map[string]interface{}{"call_id": m.ToolCallID})
		}
	}
}
