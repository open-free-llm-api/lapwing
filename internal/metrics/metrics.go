package metrics

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/open-free-llm-api/lapwing/internal/adapter"
	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/model"
	"github.com/open-free-llm-api/lapwing/internal/trace"

	_ "modernc.org/sqlite"
)

type Manager struct {
	db            *sql.DB
	dbPath        string
	mu            sync.RWMutex
	healthMap     map[string]*model.ProviderHealth
	batchChan     chan *model.RequestMetric
	clearChan     chan chan error
	stopChan      chan struct{}
	doneChan      chan struct{}
	syncDoneChan  chan struct{}
	closeOnce     sync.Once
	queueMu       sync.RWMutex
	closed        bool
	syncMu        sync.Mutex
	lastSyncAt    atomic.Int64
	retentionDays atomic.Int64
}

type RecordOptions struct {
	Client           string
	RequestedModel   string
	Provider         string
	Model            string
	PromptTokens     int
	CompletionTokens int
	CachedTokens     int
	ReasoningTokens  int
	Duration         time.Duration
	TTFTMs           int64
	StatusCode       int
	Source           string
	Err              error
	Attempts         []model.AttemptRecord
}

func InitMetrics(dbPath string) (*Manager, error) {
	if dbPath == "" {
		dbPath = config.GetDefaultDBPath()
	}

	if dir := filepath.Dir(dbPath); dir != "." && dir != "" {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return nil, fmt.Errorf("create database directory: %w", err)
		}
		_ = os.Chmod(dir, 0700)
	}

	// Migrate legacy relative data/gateway.db (including WAL) via VACUUM INTO on first run.
	if _, err := os.Stat(dbPath); os.IsNotExist(err) && dbPath != "data/gateway.db" && filepath.Base(filepath.Dir(dbPath)) == config.DefaultDirName {
		if _, legacyErr := os.Stat("data/gateway.db"); legacyErr == nil {
			if legacyDB, openErr := sql.Open("sqlite", "data/gateway.db"); openErr == nil {
				escaped := strings.ReplaceAll(dbPath, "'", "''")
				_, _ = legacyDB.Exec(fmt.Sprintf("VACUUM INTO '%s'", escaped))
				_ = legacyDB.Close()
			}
		}
	}

	isInMemory := dbPath == ":memory:" || strings.HasPrefix(dbPath, "file::memory:")
	dsn := dbPath
	if !isInMemory {
		sep := "?"
		if strings.Contains(dsn, "?") {
			sep = "&"
		}
		dsn = dsn + sep + "_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=busy_timeout(5000)"
	}

	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open SQLite database: %w", err)
	}

	_, _ = db.Exec("PRAGMA journal_mode=WAL; PRAGMA synchronous=NORMAL; PRAGMA busy_timeout=5000;")
	if isInMemory {
		db.SetMaxOpenConns(1)
		db.SetMaxIdleConns(1)
	} else {
		_ = os.Chmod(dbPath, 0600)
		db.SetMaxOpenConns(25)
		db.SetMaxIdleConns(25)
		db.SetConnMaxLifetime(5 * time.Minute)
	}

	schema := `
	CREATE TABLE IF NOT EXISTS requests (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		timestamp DATETIME NOT NULL,
		date TEXT NOT NULL,
		hour TEXT NOT NULL,
		provider TEXT NOT NULL,
		model TEXT NOT NULL,
		prompt_tokens INTEGER DEFAULT 0,
		completion_tokens INTEGER DEFAULT 0,
		cached_tokens INTEGER DEFAULT 0,
		cache_hit INTEGER DEFAULT 0,
		reasoning_tokens INTEGER DEFAULT 0,
		total_tokens INTEGER DEFAULT 0,
		duration_ms INTEGER DEFAULT 0,
		success INTEGER NOT NULL,
		error_msg TEXT
	);
	`
	if _, err := db.Exec(schema); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("create SQLite tables: %w", err)
	}

	_, _ = db.Exec("ALTER TABLE requests ADD COLUMN cached_tokens INTEGER DEFAULT 0;")
	_, _ = db.Exec("ALTER TABLE requests ADD COLUMN cache_hit INTEGER DEFAULT 0;")
	_, _ = db.Exec("ALTER TABLE requests ADD COLUMN reasoning_tokens INTEGER DEFAULT 0;")
	_, _ = db.Exec("ALTER TABLE requests ADD COLUMN client TEXT DEFAULT 'Unknown';")
	_, _ = db.Exec("ALTER TABLE requests ADD COLUMN requested_model TEXT DEFAULT '';")
	_, _ = db.Exec("ALTER TABLE requests ADD COLUMN ttft_ms INTEGER DEFAULT 0;")
	_, _ = db.Exec("ALTER TABLE requests ADD COLUMN status_code INTEGER DEFAULT 0;")
	_, _ = db.Exec("ALTER TABLE requests ADD COLUMN source TEXT DEFAULT 'gateway';")
	_, _ = db.Exec("ALTER TABLE requests ADD COLUMN external_id TEXT DEFAULT '';")
	_, _ = db.Exec("ALTER TABLE requests ADD COLUMN attempts_json TEXT DEFAULT '';")

	indexes := `
	CREATE INDEX IF NOT EXISTS idx_requests_date ON requests(date);
	CREATE INDEX IF NOT EXISTS idx_requests_timestamp ON requests(timestamp);
	CREATE INDEX IF NOT EXISTS idx_requests_provider ON requests(provider);
	CREATE INDEX IF NOT EXISTS idx_requests_cache ON requests(cache_hit);
	CREATE INDEX IF NOT EXISTS idx_requests_client ON requests(client);
	CREATE INDEX IF NOT EXISTS idx_requests_model ON requests(model);
	CREATE UNIQUE INDEX IF NOT EXISTS idx_requests_external_id ON requests(external_id) WHERE external_id != '';
	CREATE INDEX IF NOT EXISTS idx_requests_source ON requests(source);
	CREATE TABLE IF NOT EXISTS session_sync_state (
		file_path TEXT PRIMARY KEY,
		mod_time INTEGER NOT NULL,
		file_size INTEGER NOT NULL,
		last_offset INTEGER NOT NULL DEFAULT 0,
		updated_at INTEGER NOT NULL
	);
	`
	_, _ = db.Exec(indexes)
	_, _ = db.Exec(`UPDATE requests SET provider = '' WHERE source = 'session_log' AND provider != ''`)
	_, _ = db.Exec(`
		DELETE FROM requests
		WHERE source = 'session_log'
		  AND EXISTS (
			SELECT 1 FROM requests gw
			WHERE gw.source = 'gateway'
			  AND gw.completion_tokens = requests.completion_tokens
			  AND ABS(strftime('%s', gw.timestamp) - strftime('%s', requests.timestamp)) <= 15
			  AND (
				LOWER(COALESCE(gw.client, '')) = LOWER(COALESCE(requests.client, ''))
				OR (LOWER(COALESCE(requests.client, '')) = 'antigravity' AND LOWER(COALESCE(gw.client, '')) = 'antigravity cli')
				OR LOWER(COALESCE(gw.client, '')) IN ('', 'unknown', 'other', 'openai', 'openai client', 'node', 'undici', 'axios', 'go-http-client', 'curl')
			  )
			  AND (
				(gw.model != '' AND (gw.model = requests.model OR requests.model LIKE '%/' || gw.model))
				OR (gw.requested_model != '' AND (gw.requested_model = requests.model OR requests.model LIKE '%/' || gw.requested_model))
			  )
		  )
	`)

	m := &Manager{
		db:           db,
		dbPath:       dbPath,
		healthMap:    make(map[string]*model.ProviderHealth),
		batchChan:    make(chan *model.RequestMetric, 20000),
		clearChan:    make(chan chan error),
		stopChan:     make(chan struct{}),
		doneChan:     make(chan struct{}),
		syncDoneChan: make(chan struct{}),
	}
	m.retentionDays.Store(365)
	m.warmupHealthMap()
	go m.startBatchFlusher()
	go m.startSessionSyncWorker(60 * time.Second)
	log.Printf("[Metrics] SQLite ready at %s (WAL mode, batch writer enabled)", dbPath)
	return m, nil
}

func (m *Manager) SetRetentionDays(days int) {
	if m == nil {
		return
	}
	if days < 0 {
		days = 0
	}
	m.retentionDays.Store(int64(days))
}

// PruneOldLogs deletes request records older than retentionDays (0 disables auto-pruning).
func (m *Manager) PruneOldLogs(retentionDays int) (int64, error) {
	if m == nil || m.db == nil || retentionDays <= 0 {
		return 0, nil
	}
	cutoff := time.Now().UTC().AddDate(0, 0, -retentionDays).Format("2006-01-02 15:04:05")
	res, err := m.db.Exec(`DELETE FROM requests WHERE timestamp < ?`, cutoff)
	if err != nil {
		return 0, err
	}
	affected, _ := res.RowsAffected()
	if affected > 0 {
		_, _ = m.db.Exec("PRAGMA wal_checkpoint(TRUNCATE)")
	}
	return affected, nil
}

func (m *Manager) startSessionSyncWorker(interval time.Duration) {
	defer close(m.syncDoneChan)
	if interval <= 0 {
		interval = 60 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	lastPrune := time.Now()

	for {
		select {
		case <-m.stopChan:
			return
		case <-ticker.C:
			m.queueMu.RLock()
			closed := m.closed
			m.queueMu.RUnlock()
			if closed {
				return
			}
			_, _ = m.SyncLocalSessionLogs()
			if time.Since(lastPrune) >= 24*time.Hour {
				lastPrune = time.Now()
				if days := int(m.retentionDays.Load()); days > 0 {
					_, _ = m.PruneOldLogs(days)
				}
			}
		}
	}
}

func (m *Manager) startBatchFlusher() {
	defer close(m.doneChan)
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()

	var batch []*model.RequestMetric
	const maxBatchSize = 100
	const maxRetainedOnErr = 2000

	flush := func() {
		if len(batch) == 0 || m.db == nil {
			return
		}
		tx, err := m.db.Begin()
		if err != nil {
			log.Printf("[Metrics] failed to begin batch flush transaction: %v", err)
			if len(batch) > maxRetainedOnErr {
				batch = batch[len(batch)-maxRetainedOnErr:]
			}
			return
		}

		stmt, err := tx.Prepare(`
			INSERT INTO requests (timestamp, date, hour, client, requested_model, provider, model, prompt_tokens, completion_tokens, cached_tokens, cache_hit, reasoning_tokens, total_tokens, duration_ms, success, error_msg, ttft_ms, status_code, source, attempts_json)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		`)
		if err != nil {
			_ = tx.Rollback()
			log.Printf("[Metrics] failed to prepare batch insert statement: %v", err)
			if len(batch) > maxRetainedOnErr {
				batch = batch[len(batch)-maxRetainedOnErr:]
			}
			return
		}

		for _, r := range batch {
			succInt := 0
			if r.Success {
				succInt = 1
			}
			cacheHitInt := 0
			if r.CacheHit {
				cacheHitInt = 1
			}
			clientVal := r.Client
			if clientVal == "" {
				clientVal = "Unknown"
			}
			sourceVal := r.Source
			if sourceVal == "" {
				sourceVal = "gateway"
			}
			statusCode := r.StatusCode
			if sourceVal == "session_log" {
				statusCode = 0
			} else if statusCode == 0 {
				if r.Success {
					statusCode = 200
				} else {
					statusCode = 502
				}
			}
			attemptsJSON := ""
			if len(r.Attempts) > 0 {
				if raw, err := json.Marshal(r.Attempts); err == nil {
					attemptsJSON = string(raw)
				}
			}
			tsStr := r.Timestamp.UTC().Format("2006-01-02 15:04:05")
			if _, execErr := stmt.Exec(tsStr, r.Date, r.Hour, clientVal, r.RequestedModel, r.Provider, r.Model, r.PromptTokens, r.CompletionTokens, r.CachedTokens, cacheHitInt, r.ReasoningTokens, r.PromptTokens+r.CompletionTokens, r.DurationMs, succInt, r.ErrorMsg, r.TTFTMs, statusCode, sourceVal, attemptsJSON); execErr != nil {
				log.Printf("[Metrics] failed to insert request metric (client=%s provider=%s model=%s): %v", clientVal, r.Provider, r.Model, execErr)
			}
		}
		_ = stmt.Close()

		if err := tx.Commit(); err != nil {
			_ = tx.Rollback()
			log.Printf("[Metrics] failed to commit batch flush transaction: %v", err)
			if len(batch) > maxRetainedOnErr {
				batch = batch[len(batch)-maxRetainedOnErr:]
			}
			return
		}
		batch = batch[:0]
	}

	for {
		select {
		case <-m.stopChan:
			for {
				select {
				case r := <-m.batchChan:
					batch = append(batch, r)
				default:
					flush()
					return
				}
			}
		case reply := <-m.clearChan:
			for {
				select {
				case <-m.batchChan:
				default:
					goto clearedChan
				}
			}
		clearedChan:
			batch = batch[:0]
			var clearErr error
			if m.db != nil {
				_, clearErr = m.db.Exec("DELETE FROM requests")
				if clearErr == nil {
					_, _ = m.db.Exec("DELETE FROM session_sync_state")
					_, _ = m.db.Exec("DELETE FROM sqlite_sequence WHERE name='requests'")
					_, _ = m.db.Exec("PRAGMA wal_checkpoint(TRUNCATE)")
				}
			}
			reply <- clearErr
		case r := <-m.batchChan:
			batch = append(batch, r)
			if len(batch) >= maxBatchSize {
				flush()
			}
		case <-ticker.C:
			flush()
		}
	}
}

func parseSQLiteTimestamp(raw string) time.Time {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}
	}
	if idx := strings.Index(raw, " m="); idx != -1 {
		raw = strings.TrimSpace(raw[:idx])
	}
	layouts := []string{
		"2006-01-02 15:04:05",
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02 15:04:05.999999999 -0700 MST",
		"2006-01-02 15:04:05 -0700 MST",
		"2006-01-02 15:04:05.999999999-07:00",
		"2006-01-02 15:04:05-07:00",
	}
	for _, layout := range layouts {
		if layout == "2006-01-02 15:04:05" {
			if t, err := time.ParseInLocation(layout, raw, time.UTC); err == nil {
				return t.Local()
			}
			continue
		}
		if t, err := time.Parse(layout, raw); err == nil {
			return t.Local()
		}
	}
	return time.Time{}
}

func (m *Manager) DB() *sql.DB    { return m.db }
func (m *Manager) DBPath() string { return m.dbPath }

func (m *Manager) Close() {
	m.closeOnce.Do(func() {
		m.queueMu.Lock()
		m.closed = true
		close(m.stopChan)
		m.queueMu.Unlock()
		<-m.doneChan
		if m.syncDoneChan != nil {
			<-m.syncDoneChan
		}
		if m.db != nil {
			_ = m.db.Close()
		}
	})
}

func (m *Manager) warmupHealthMap() {
	if m.db == nil {
		return
	}
	rows, err := m.db.Query(`
		WITH ranked AS (
			SELECT provider, success, cached_tokens, cache_hit, duration_ms, timestamp, error_msg,
			       ROW_NUMBER() OVER (PARTITION BY provider ORDER BY timestamp DESC, id DESC) AS recent,
			       ROW_NUMBER() OVER (PARTITION BY provider, success ORDER BY timestamp DESC, id DESC) AS recent_result
			FROM requests WHERE COALESCE(source, 'gateway') != 'session_log' AND provider != ''
		)
		SELECT provider, COUNT(*), SUM(CASE WHEN success=1 THEN 1 ELSE 0 END),
		       COALESCE(SUM(cached_tokens), 0), COALESCE(SUM(cache_hit), 0),
		       CAST(COALESCE(AVG(CASE WHEN success=1 THEN duration_ms END), 0) AS INTEGER),
		       MAX(timestamp), MAX(CASE WHEN recent=1 THEN success END),
		       COALESCE(MAX(CASE WHEN recent=1 AND success=0 THEN error_msg END), ''),
		       COALESCE(MAX(CASE WHEN recent_result=1 AND success=1 THEN duration_ms END), 0)
		FROM ranked
		GROUP BY provider
	`)
	if err != nil {
		return
	}
	defer rows.Close()

	m.mu.Lock()
	defer m.mu.Unlock()

	for rows.Next() {
		var prov, lastTimeRaw, lastError string
		var lastSuccess bool
		var lastLatency int64
		var total, success, cached, hits int
		var avgLatency int64
		if err := rows.Scan(&prov, &total, &success, &cached, &hits, &avgLatency, &lastTimeRaw, &lastSuccess, &lastError, &lastLatency); err == nil {
			lastTime := parseSQLiteTimestamp(lastTimeRaw)
			rate := 100.0
			var cacheRate float64
			if total > 0 {
				rate = float64(success) * 100 / float64(total)
				cacheRate = float64(hits) * 100 / float64(total)
			}
			status := "healthy"
			if !lastSuccess {
				status = "degraded"
			}
			m.healthMap[prov] = &model.ProviderHealth{
				Name:         prov,
				Status:       status,
				LastError:    lastError,
				TotalCalls:   total,
				SuccessCalls: success,
				SuccessRate:  rate,
				CachedTokens: cached,
				CacheHits:    hits,
				CacheHitRate: cacheRate,
				AvgLatencyMs: avgLatency,
				LastLatency:  lastLatency,
				LastCheck:    lastTime.Format("15:04:05"),
			}
		}
	}
}

var (
	httpStatusHeaderRegex   = regexp.MustCompile(`(?i)\b(?:http(?:\s+status)?|status(?:\s+code)?)\s*[:=]?\s*(400|401|403|404|408|413|429|500|502|503|504)\b`)
	httpStatusFallbackRegex = regexp.MustCompile(`\b(400|401|403|404|408|413|429|500|502|503|504)\b`)
)

// ExtractHTTPStatusCode returns 200 when err is nil, otherwise extracts a bounded HTTP status code or defaults to 502.
func ExtractHTTPStatusCode(err error) int {
	return extractHTTPStatusCode(err)
}

func extractHTTPStatusCode(err error) int {
	if err == nil {
		return http.StatusOK
	}
	msg := err.Error()
	if m := httpStatusHeaderRegex.FindStringSubmatch(msg); len(m) == 2 {
		if code, convErr := strconv.Atoi(m[1]); convErr == nil {
			return code
		}
	}
	if m := httpStatusFallbackRegex.FindStringSubmatch(msg); len(m) == 2 {
		if code, convErr := strconv.Atoi(m[1]); convErr == nil {
			return code
		}
	}
	return http.StatusBadGateway
}

func computeOutputTPS(completionTokens int, durationMs, ttftMs int64) float64 {
	if completionTokens <= 0 || ttftMs <= 0 {
		return 0
	}
	genMs := durationMs - ttftMs
	if genMs < 200 {
		return 0
	}
	return float64(completionTokens) * 1000.0 / float64(genMs)
}

func populateDerivedMetricFields(r *model.RequestMetric) {
	if r == nil {
		return
	}
	r.TotalTokens = r.PromptTokens + r.CompletionTokens
	uncached := r.PromptTokens - r.CachedTokens
	if uncached < 0 {
		uncached = 0
	}
	r.UncachedInputTokens = uncached
	if r.Source == "session_log" {
		r.StatusCode = 0
	} else if r.StatusCode == 0 {
		if r.Success {
			r.StatusCode = http.StatusOK
		} else {
			r.StatusCode = http.StatusInternalServerError
		}
	}
	if r.Source == "" {
		r.Source = "gateway"
	}
	r.OutputTPS = computeOutputTPS(r.CompletionTokens, r.DurationMs, r.TTFTMs)
}

func (m *Manager) LastSyncAt() int64 {
	if m == nil {
		return 0
	}
	return m.lastSyncAt.Load()
}

func (m *Manager) Record(provider, modelName string, inTokens, outTokens, cachedTokens int, dur time.Duration, err error) {
	m.RecordWithDetails("Unknown", modelName, provider, modelName, inTokens, outTokens, cachedTokens, 0, dur, err)
}

func (m *Manager) RecordWithReasoning(provider, modelName string, inTokens, outTokens, cachedTokens, reasoningTokens int, dur time.Duration, err error) {
	m.RecordWithDetails("Unknown", modelName, provider, modelName, inTokens, outTokens, cachedTokens, reasoningTokens, dur, err)
}

func (m *Manager) RecordWithDetails(client, reqModel, provider, modelName string, inTokens, outTokens, cachedTokens, reasoningTokens int, dur time.Duration, err error) {
	m.RecordWithOptions(RecordOptions{
		Client:           client,
		RequestedModel:   reqModel,
		Provider:         provider,
		Model:            modelName,
		PromptTokens:     inTokens,
		CompletionTokens: outTokens,
		CachedTokens:     cachedTokens,
		ReasoningTokens:  reasoningTokens,
		Duration:         dur,
		Err:              err,
	})
}

func (m *Manager) RecordWithOptions(opt RecordOptions) {
	if m == nil {
		return
	}
	m.queueMu.RLock()
	defer m.queueMu.RUnlock()
	if m.closed {
		return
	}
	now := time.Now()
	durMs := opt.Duration.Milliseconds()
	succ := opt.Err == nil
	cacheHit := opt.CachedTokens > 0
	errMsg := ""
	if opt.Err != nil {
		errMsg = opt.Err.Error()
	}
	statusCode := opt.StatusCode
	if statusCode == 0 {
		statusCode = extractHTTPStatusCode(opt.Err)
	}
	source := opt.Source
	if source == "" {
		source = "gateway"
	}
	ttftMs := opt.TTFTMs
	if ttftMs < 0 {
		ttftMs = 0
	}

	dateStr := now.Format("2006-01-02")
	hourStr := now.Format("15:00")
	client := opt.Client
	if client == "" {
		client = "Unknown"
	}
	reqModel := opt.RequestedModel
	if reqModel == "" {
		reqModel = opt.Model
	}

	if m.batchChan != nil {
		var attemptsCopy []model.AttemptRecord
		if len(opt.Attempts) > 0 {
			attemptsCopy = make([]model.AttemptRecord, len(opt.Attempts))
			copy(attemptsCopy, opt.Attempts)
		}
		rec := &model.RequestMetric{
			Timestamp:        now,
			Date:             dateStr,
			Hour:             hourStr,
			Client:           client,
			RequestedModel:   reqModel,
			Provider:         opt.Provider,
			Model:            opt.Model,
			PromptTokens:     opt.PromptTokens,
			CompletionTokens: opt.CompletionTokens,
			CachedTokens:     opt.CachedTokens,
			CacheHit:         cacheHit,
			ReasoningTokens:  opt.ReasoningTokens,
			DurationMs:       durMs,
			TTFTMs:           ttftMs,
			StatusCode:       statusCode,
			Source:           source,
			Success:          succ,
			ErrorMsg:         errMsg,
			Attempts:         attemptsCopy,
		}
		populateDerivedMetricFields(rec)
		select {
		case m.batchChan <- rec:
		default:
			log.Printf("[Metrics] write queue full, dropping metric to protect request path")
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	h, exists := m.healthMap[opt.Provider]
	if !exists {
		h = &model.ProviderHealth{
			Name:   opt.Provider,
			Status: "healthy",
		}
		m.healthMap[opt.Provider] = h
	}

	h.TotalCalls++
	h.CachedTokens += opt.CachedTokens
	if cacheHit {
		h.CacheHits++
	}
	if succ {
		h.SuccessCalls++
		h.Status = "healthy"
		h.LastError = ""
		h.LastLatency = durMs
		h.AvgLatencyMs = ((h.AvgLatencyMs * int64(h.SuccessCalls-1)) + durMs) / int64(h.SuccessCalls)
	} else {
		h.Status = "degraded"
		h.LastError = errMsg
	}
	h.LastCheck = now.Format("15:04:05")
	if h.TotalCalls > 0 {
		h.SuccessRate = float64(h.SuccessCalls) * 100 / float64(h.TotalCalls)
		h.CacheHitRate = float64(h.CacheHits) * 100 / float64(h.TotalCalls)
	}
}

func (m *Manager) GetDashboardData(cfg *config.Config) model.DashboardData {
	var data model.DashboardData
	if m.db == nil {
		return data
	}

	var avgLat float64
	var activity model.SetupActivity
	err := m.db.QueryRow(`
		SELECT COUNT(*), COUNT(CASE WHEN COALESCE(NULLIF(source, ''), 'gateway')='gateway' THEN 1 END),
		       COALESCE(SUM(total_tokens), 0), 
		       COALESCE(SUM(cached_tokens), 0), 
		       COALESCE(SUM(reasoning_tokens), 0),
		       COALESCE(SUM(cache_hit), 0),
		       COALESCE(SUM(cache_hit)*100.0/NULLIF(COUNT(*), 0), 0.0),
		       COALESCE(AVG(CASE WHEN duration_ms > 0 THEN duration_ms END), 0.0),
		       COALESCE(SUM(CASE WHEN success=1 THEN 1 ELSE 0 END)*100.0/NULLIF(COUNT(*), 0), 100.0),
		       COALESCE(MAX(CASE WHEN success=1 AND source='gateway' AND client='playground' THEN 1 ELSE 0 END), 0),
		       COALESCE(MAX(CASE WHEN success=1 AND source='gateway' AND client NOT IN
		           ('playground', 'health_check', 'provider_test', 'model_test') THEN 1 ELSE 0 END), 0)
		FROM requests
	`).Scan(&data.TotalRequests, &data.GatewayRequests, &data.TotalTokens, &data.CachedTokens, &data.ReasoningTokens, &data.CacheHits, &data.CacheHitRate, &avgLat, &data.SuccessRate, &activity.PlaygroundSucceeded, &activity.ClientSucceeded)
	if err != nil {
		log.Printf("[Metrics] GetDashboardData scan error: %v", err)
	} else {
		if cfg != nil && cfg.SetupCompleted {
			activity.ClientSucceeded = true
		}
		data.SetupActivity = &activity
	}
	data.AvgLatencyMs = int64(avgLat)

	todayStr := time.Now().Format("2006-01-02")
	_ = m.db.QueryRow(`
		SELECT COUNT(*), COALESCE(SUM(total_tokens), 0), COALESCE(SUM(cached_tokens), 0), COALESCE(SUM(prompt_tokens), 0)
		FROM requests
		WHERE date = ?
	`, todayStr).Scan(&data.RequestsToday, &data.TokensToday, &data.CachedTokensToday, &data.PromptTokensToday)

	dailyRows, err := m.db.Query(`
		SELECT date, 
		       COUNT(*), 
		       COALESCE(SUM(CASE WHEN success=1 THEN 1 ELSE 0 END), 0),
		       COALESCE(SUM(CASE WHEN success=1 THEN 1 ELSE 0 END)*100.0/NULLIF(COUNT(*), 0), 100.0),
		       COALESCE(SUM(prompt_tokens), 0),
		       COALESCE(SUM(completion_tokens), 0),
		       COALESCE(SUM(cached_tokens), 0),
		       COALESCE(SUM(cache_hit), 0),
		       COALESCE(SUM(cache_hit)*100.0/NULLIF(COUNT(*), 0), 0.0),
		       COALESCE(SUM(total_tokens), 0),
		       COALESCE(AVG(CASE WHEN duration_ms > 0 THEN duration_ms END), 0.0)
		FROM requests
		GROUP BY date
		ORDER BY date DESC
		LIMIT 30
	`)
	if err == nil {
		defer dailyRows.Close()
		for dailyRows.Next() {
			var ds model.DailySummary
			ds.ByProvider = make(map[string]int)
			var dAvgLat float64
			if err := dailyRows.Scan(&ds.Date, &ds.TotalCalls, &ds.SuccessCalls, &ds.SuccessRate, &ds.InputTokens, &ds.OutputTokens, &ds.CachedTokens, &ds.CacheHits, &ds.CacheHitRate, &ds.TotalTokens, &dAvgLat); err == nil {
				ds.AvgLatencyMs = int64(dAvgLat)
				data.DailyStats = append(data.DailyStats, ds)
			}
		}
	}

	provRows, err := m.db.Query(`SELECT date, provider, COUNT(*) FROM requests GROUP BY date, provider`)
	if err == nil {
		defer provRows.Close()
		provMap := make(map[string]map[string]int)
		for provRows.Next() {
			var d, p string
			var count int
			if err := provRows.Scan(&d, &p, &count); err == nil {
				if provMap[d] == nil {
					provMap[d] = make(map[string]int)
				}
				provMap[d][p] = count
			}
		}
		for i := range data.DailyStats {
			data.DailyStats[i].ByProvider = provMap[data.DailyStats[i].Date]
		}
	}

	// Group the past 24 hours by date+hour so yesterday's same hour never merges into today's bucket.
	now := time.Now()
	currentHourStart := time.Date(now.Year(), now.Month(), now.Day(), now.Hour(), 0, 0, 0, now.Location())
	start24h := currentHourStart.Add(-23 * time.Hour)
	hourlyMap := make(map[string]*model.HourlyPoint)
	for i := 23; i >= 0; i-- {
		slotTime := currentHourStart.Add(-time.Duration(i) * time.Hour)
		slotKey := slotTime.Format("2006-01-02 15:00")
		hourlyMap[slotKey] = &model.HourlyPoint{Hour: slotTime.Format("15:00")}
	}

	hourRows, err := m.db.Query(`
		SELECT COALESCE(strftime('%Y-%m-%d %H:00', timestamp, 'localtime'), date || ' ' || hour),
		       COUNT(*),
		       COALESCE(SUM(total_tokens), 0),
		       COALESCE(SUM(cached_tokens), 0),
		       CAST(COALESCE(AVG(duration_ms), 0) AS INTEGER)
		FROM requests
		WHERE timestamp >= ?
		GROUP BY 1
	`, start24h.UTC().Format("2006-01-02 15:04:05"))
	if err == nil {
		defer hourRows.Close()
		for hourRows.Next() {
			var hKey string
			var calls, tokens, cached int
			var avgLat int64
			if err := hourRows.Scan(&hKey, &calls, &tokens, &cached, &avgLat); err == nil {
				if hp, exists := hourlyMap[hKey]; exists {
					hp.TotalCalls = calls
					hp.TotalTokens = tokens
					hp.CachedTokens = cached
					hp.AvgLatencyMs = avgLat
				}
			}
		}
	}

	for i := 23; i >= 0; i-- {
		slotKey := currentHourStart.Add(-time.Duration(i) * time.Hour).Format("2006-01-02 15:00")
		data.HourlyStats = append(data.HourlyStats, *hourlyMap[slotKey])
	}

	data.Chart = m.GetChartData("today", "all", "all", cfg, false)

	// Copy ProviderHealth by value under RLock to avoid mutating shared pointers concurrently.
	if cfg != nil {
		m.mu.RLock()
		for _, prov := range cfg.Providers {
			var hp model.ProviderHealth
			if h, exists := m.healthMap[prov.Name]; exists && h != nil {
				hp = *h
			} else {
				hp = deriveProviderHealthFromModelStatus(prov)
			}
			hp.Type = prov.Type
			hp.Active = cfg.IsProviderNameActive(prov.Name)
			hp.Models = prov.Models
			data.Providers = append(data.Providers, hp)
		}
		m.mu.RUnlock()
	}

	logRows, err := m.db.Query(`
		SELECT id, timestamp, date, hour, COALESCE(client, 'Unknown'), COALESCE(requested_model, ''), provider, model, prompt_tokens, completion_tokens, cached_tokens, cache_hit, reasoning_tokens, duration_ms, success, COALESCE(error_msg, ''), COALESCE(ttft_ms, 0), COALESCE(status_code, 0), COALESCE(NULLIF(source, ''), 'gateway')
		FROM requests
		ORDER BY timestamp DESC, id DESC
		LIMIT 30
	`)
	if err == nil {
		defer logRows.Close()
		for logRows.Next() {
			var r model.RequestMetric
			var tsRaw string
			var cacheHitInt, succInt int
			if err := logRows.Scan(&r.ID, &tsRaw, &r.Date, &r.Hour, &r.Client, &r.RequestedModel, &r.Provider, &r.Model, &r.PromptTokens, &r.CompletionTokens, &r.CachedTokens, &cacheHitInt, &r.ReasoningTokens, &r.DurationMs, &succInt, &r.ErrorMsg, &r.TTFTMs, &r.StatusCode, &r.Source); err == nil {
				r.Timestamp = parseSQLiteTimestamp(tsRaw)
				r.CacheHit = cacheHitInt == 1
				r.Success = succInt == 1
				populateDerivedMetricFields(&r)
				data.RecentLogs = append(data.RecentLogs, r)
			}
		}
	}

	return data
}

var knownAgentClients = []string{
	"Claude Code",
	"Codex",
	"Antigravity",
	"OpenCode",
	"OpenClaw",
	"Hermes Agent",
	"Pi",
}

func canonicalAgentClient(client string) (string, bool) {
	trimmed := strings.TrimSpace(client)
	for _, known := range knownAgentClients {
		if strings.EqualFold(trimmed, known) {
			return known, true
		}
	}
	return "", false
}

func isKnownAgentClient(client string) bool {
	_, ok := canonicalAgentClient(client)
	return ok
}

func normalizeClientFilterList(raw []string) []string {
	seen := make(map[string]struct{}, len(knownAgentClients))
	out := make([]string, 0, len(knownAgentClients)+1)
	hasOther := false
	for _, c := range raw {
		trimmed := strings.TrimSpace(c)
		if trimmed == "" {
			continue
		}
		if canonical, ok := canonicalAgentClient(trimmed); ok {
			if _, exists := seen[canonical]; !exists {
				seen[canonical] = struct{}{}
				out = append(out, canonical)
			}
			continue
		}
		hasOther = true
	}
	if hasOther {
		out = append(out, "Other")
	}
	return out
}

func appendWhereCondition(baseWhere, cond string) string {
	if strings.TrimSpace(baseWhere) == "" {
		return " WHERE " + cond
	}
	return baseWhere + " AND " + cond
}

func buildLogsWhereClause(clientFilter, provFilter, modelFilter, statusFilter, statusCodeFilter, timeRange, keyword string) (string, []interface{}) {
	var whereClauses []string
	var args []interface{}

	switch strings.ToLower(strings.TrimSpace(timeRange)) {
	case "today":
		whereClauses = append(whereClauses, "date = date('now', 'localtime')")
	case "1h":
		whereClauses = append(whereClauses, "timestamp >= datetime('now', '-1 hours')")
	case "24h":
		whereClauses = append(whereClauses, "timestamp >= datetime('now', '-24 hours')")
	case "7d":
		whereClauses = append(whereClauses, "timestamp >= datetime('now', '-7 days')")
	case "30d":
		whereClauses = append(whereClauses, "timestamp >= datetime('now', '-30 days')")
	}

	if clientFilter != "" && clientFilter != "all" {
		if strings.EqualFold(strings.TrimSpace(clientFilter), "other") {
			placeholders := make([]string, len(knownAgentClients))
			for i, known := range knownAgentClients {
				placeholders[i] = "?"
				args = append(args, strings.ToLower(known))
			}
			whereClauses = append(whereClauses, fmt.Sprintf("LOWER(COALESCE(client, '')) NOT IN (%s)", strings.Join(placeholders, ", ")))
		} else {
			whereClauses = append(whereClauses, "client = ?")
			args = append(args, clientFilter)
		}
	}

	if provFilter != "" && provFilter != "all" {
		whereClauses = append(whereClauses, "provider = ?")
		args = append(args, provFilter)
	}

	if modelFilter != "" && modelFilter != "all" {
		whereClauses = append(whereClauses, "(model = ? OR requested_model = ?)")
		args = append(args, modelFilter, modelFilter)
	}

	if statusFilter == "success" || statusFilter == "200" {
		whereClauses = append(whereClauses, "success = 1")
	} else if statusFilter == "failed" || statusFilter == "error" {
		whereClauses = append(whereClauses, "success = 0")
	}

	sc := strings.ToLower(strings.TrimSpace(statusCodeFilter))
	if sc != "" && sc != "all" {
		if code, _ := strconv.Atoi(sc); sc == "2xx" || sc == "4xx" || sc == "5xx" || code > 0 {
			whereClauses = append(whereClauses, "COALESCE(source, 'gateway') != 'session_log'")
		}
		switch sc {
		case "2xx":
			whereClauses = append(whereClauses, "((status_code BETWEEN 200 AND 299) OR (COALESCE(status_code, 0) = 0 AND success = 1))")
		case "4xx":
			whereClauses = append(whereClauses, "(status_code BETWEEN 400 AND 499)")
		case "5xx":
			whereClauses = append(whereClauses, "((status_code BETWEEN 500 AND 599) OR (COALESCE(status_code, 0) = 0 AND success = 0))")
		case "success":
			whereClauses = append(whereClauses, "success = 1")
		case "failed", "error":
			whereClauses = append(whereClauses, "success = 0")
		default:
			if code, err := strconv.Atoi(sc); err == nil && code > 0 {
				whereClauses = append(whereClauses, "COALESCE(NULLIF(status_code, 0), CASE WHEN success=1 THEN 200 ELSE 500 END) = ?")
				args = append(args, code)
			}
		}
	}

	if strings.TrimSpace(keyword) != "" {
		kw := "%" + strings.TrimSpace(keyword) + "%"
		whereClauses = append(whereClauses, "(CAST(id AS TEXT) LIKE ? OR model LIKE ? OR requested_model LIKE ? OR error_msg LIKE ? OR client LIKE ?)")
		args = append(args, kw, kw, kw, kw, kw)
	}

	if len(whereClauses) == 0 {
		return "", args
	}
	return " WHERE " + strings.Join(whereClauses, " AND "), args
}

func (m *Manager) QueryLogs(page, pageSize int, clientFilter, provFilter, modelFilter, statusFilter, timeRange, keyword string) model.LogsQueryResult {
	return m.QueryLogsWithStatusCode(page, pageSize, clientFilter, provFilter, modelFilter, statusFilter, "", timeRange, keyword)
}

func (m *Manager) QueryLogsWithStatusCode(page, pageSize int, clientFilter, provFilter, modelFilter, statusFilter, statusCodeFilter, timeRange, keyword string) model.LogsQueryResult {
	res := model.LogsQueryResult{
		Page:     page,
		PageSize: pageSize,
		Items:    make([]model.RequestMetric, 0),
		Clients:  make([]string, 0),
	}
	if m == nil || m.db == nil {
		return res
	}
	if res.Page <= 0 {
		res.Page = 1
	}
	if res.PageSize <= 0 {
		res.PageSize = 20
	} else if res.PageSize > 100 {
		res.PageSize = 100
	}

	var rawClients []string
	if cRows, err := m.db.Query("SELECT DISTINCT client FROM requests WHERE client IS NOT NULL AND client != '' ORDER BY client ASC"); err == nil {
		defer cRows.Close()
		for cRows.Next() {
			var c string
			if err := cRows.Scan(&c); err == nil && c != "" {
				rawClients = append(rawClients, c)
			}
		}
	}
	res.Clients = normalizeClientFilterList(rawClients)

	whereSQL, args := buildLogsWhereClause(clientFilter, provFilter, modelFilter, statusFilter, statusCodeFilter, timeRange, keyword)

	countQuery := "SELECT COUNT(*) FROM requests" + whereSQL
	_ = m.db.QueryRow(countQuery, args...).Scan(&res.Total)

	offset := (res.Page - 1) * res.PageSize
	querySQL := fmt.Sprintf(`
		SELECT id, timestamp, date, hour, COALESCE(client, 'Unknown'), COALESCE(requested_model, ''), provider, model, prompt_tokens, completion_tokens, cached_tokens, cache_hit, reasoning_tokens, duration_ms, success, COALESCE(error_msg, ''), COALESCE(ttft_ms, 0), COALESCE(status_code, 0), COALESCE(NULLIF(source, ''), 'gateway'), COALESCE(attempts_json, '')
		FROM requests
		%s
		ORDER BY timestamp DESC, id DESC
		LIMIT ? OFFSET ?
	`, whereSQL)

	queryArgs := append(args, res.PageSize, offset)
	rows, err := m.db.Query(querySQL, queryArgs...)
	if err != nil {
		return res
	}
	defer rows.Close()

	for rows.Next() {
		var r model.RequestMetric
		var tsRaw, attemptsRaw string
		var cacheHitInt, succInt int
		if err := rows.Scan(&r.ID, &tsRaw, &r.Date, &r.Hour, &r.Client, &r.RequestedModel, &r.Provider, &r.Model, &r.PromptTokens, &r.CompletionTokens, &r.CachedTokens, &cacheHitInt, &r.ReasoningTokens, &r.DurationMs, &succInt, &r.ErrorMsg, &r.TTFTMs, &r.StatusCode, &r.Source, &attemptsRaw); err == nil {
			r.Timestamp = parseSQLiteTimestamp(tsRaw)
			r.CacheHit = cacheHitInt == 1
			r.Success = succInt == 1
			if attemptsRaw != "" {
				var attempts []model.AttemptRecord
				if err := json.Unmarshal([]byte(attemptsRaw), &attempts); err == nil && len(attempts) > 0 {
					r.Attempts = attempts
				}
			}
			populateDerivedMetricFields(&r)
			res.Items = append(res.Items, r)
		}
	}

	return res
}

func (m *Manager) QueryLogsAnalytics(clientFilter, provFilter, modelFilter, statusFilter, statusCodeFilter, timeRange, keyword string) model.LogsAnalyticsResult {
	res := model.LogsAnalyticsResult{
		Series:    make([]model.UsageSeriesPoint, 0),
		Clients:   make([]model.ClientUsageStat, 0),
		Providers: make([]model.ProviderUsageStat, 0),
		Models:    make([]model.ModelUsageStat, 0),
		Filters: model.LogsAnalyticsFilters{
			Clients:     make([]string, 0),
			Providers:   make([]string, 0),
			Models:      make([]string, 0),
			StatusCodes: make([]int, 0),
		},
		LastSyncAt: m.LastSyncAt(),
	}
	if m == nil || m.db == nil {
		return res
	}

	// 1. Filters within selected timeRange
	timeWhereSQL, timeArgs := buildLogsWhereClause("", "", "", "", "", timeRange, "")
	var rawClients []string
	if cRows, err := m.db.Query("SELECT DISTINCT client FROM requests"+appendWhereCondition(timeWhereSQL, "client IS NOT NULL AND client != ''")+" ORDER BY client ASC", timeArgs...); err == nil {
		defer cRows.Close()
		for cRows.Next() {
			var v string
			if err := cRows.Scan(&v); err == nil && v != "" {
				rawClients = append(rawClients, v)
			}
		}
	}
	res.Filters.Clients = normalizeClientFilterList(rawClients)
	if pRows, err := m.db.Query("SELECT DISTINCT provider FROM requests"+appendWhereCondition(timeWhereSQL, "provider IS NOT NULL AND provider != ''")+" ORDER BY provider ASC", timeArgs...); err == nil {
		defer pRows.Close()
		for pRows.Next() {
			var v string
			if err := pRows.Scan(&v); err == nil && v != "" {
				res.Filters.Providers = append(res.Filters.Providers, v)
			}
		}
	}
	if mRows, err := m.db.Query("SELECT DISTINCT model FROM requests"+appendWhereCondition(timeWhereSQL, "model IS NOT NULL AND model != ''")+" ORDER BY model ASC", timeArgs...); err == nil {
		defer mRows.Close()
		for mRows.Next() {
			var v string
			if err := mRows.Scan(&v); err == nil && v != "" {
				res.Filters.Models = append(res.Filters.Models, v)
			}
		}
	}
	if sRows, err := m.db.Query("SELECT DISTINCT COALESCE(NULLIF(status_code, 0), CASE WHEN success=1 THEN 200 ELSE 500 END) AS sc FROM requests"+appendWhereCondition(timeWhereSQL, "COALESCE(source, 'gateway') != 'session_log'")+" ORDER BY sc ASC", timeArgs...); err == nil {
		defer sRows.Close()
		for sRows.Next() {
			var code int
			if err := sRows.Scan(&code); err == nil && code > 0 {
				res.Filters.StatusCodes = append(res.Filters.StatusCodes, code)
			}
		}
	}

	whereSQL, args := buildLogsWhereClause(clientFilter, provFilter, modelFilter, statusFilter, statusCodeFilter, timeRange, keyword)

	// 2. Summary aggregation
	var validOutTokens int64
	var validGenMs int64
	var avgTTFT float64
	summaryQuery := `
		SELECT COUNT(*),
		       COALESCE(SUM(CASE WHEN success=1 THEN 1 ELSE 0 END), 0),
		       COALESCE(SUM(total_tokens), 0),
		       COALESCE(SUM(prompt_tokens), 0),
		       COALESCE(SUM(CASE WHEN prompt_tokens > cached_tokens THEN prompt_tokens - cached_tokens ELSE 0 END), 0),
		       COALESCE(SUM(completion_tokens), 0),
		       COALESCE(SUM(cached_tokens), 0),
		       COALESCE(SUM(reasoning_tokens), 0),
		       COALESCE(SUM(CASE WHEN completion_tokens > 0 AND ttft_ms > 0 AND (duration_ms - ttft_ms) >= 200 THEN completion_tokens ELSE 0 END), 0),
		       COALESCE(SUM(CASE WHEN completion_tokens > 0 AND ttft_ms > 0 AND (duration_ms - ttft_ms) >= 200 THEN (duration_ms - ttft_ms) ELSE 0 END), 0),
		       COALESCE(AVG(CASE WHEN ttft_ms > 0 THEN ttft_ms END), 0.0)
		FROM requests` + whereSQL
	if err := m.db.QueryRow(summaryQuery, args...).Scan(
		&res.Summary.TotalRequests,
		&res.Summary.SuccessRequests,
		&res.Summary.TotalTokens,
		&res.Summary.PromptTokens,
		&res.Summary.UncachedInputTokens,
		&res.Summary.CompletionTokens,
		&res.Summary.CachedTokens,
		&res.Summary.ReasoningTokens,
		&validOutTokens,
		&validGenMs,
		&avgTTFT,
	); err == nil {
		if res.Summary.TotalRequests > 0 {
			res.Summary.SuccessRate = float64(res.Summary.SuccessRequests) * 100.0 / float64(res.Summary.TotalRequests)
		}
		if res.Summary.PromptTokens > 0 {
			res.Summary.CacheHitRate = float64(res.Summary.CachedTokens) * 100.0 / float64(res.Summary.PromptTokens)
		}
		if validOutTokens > 0 && validGenMs > 0 {
			res.Summary.AvgTPS = float64(validOutTokens) * 1000.0 / float64(validGenMs)
		}
		res.Summary.AvgTTFTMs = int64(math.Round(avgTTFT))
	}

	// 3. Time series buckets
	now := time.Now()
	currentHourStart := time.Date(now.Year(), now.Month(), now.Day(), now.Hour(), 0, 0, 0, now.Location())
	normRange := strings.ToLower(strings.TrimSpace(timeRange))

	var bucketExpr string
	var slotKeys []string
	pointMap := make(map[string]*model.UsageSeriesPoint)

	switch normRange {
	case "today":
		bucketExpr = "COALESCE(strftime('%H:00', timestamp, 'localtime'), hour)"
		for h := 0; h <= now.Hour(); h++ {
			lbl := fmt.Sprintf("%02d:00", h)
			slotKeys = append(slotKeys, lbl)
			pointMap[lbl] = &model.UsageSeriesPoint{Label: lbl}
		}
	case "24h":
		bucketExpr = "COALESCE(strftime('%Y-%m-%d %H:00', timestamp, 'localtime'), date || ' ' || hour)"
		for i := 23; i >= 0; i-- {
			slotTime := currentHourStart.Add(-time.Duration(i) * time.Hour)
			key := slotTime.Format("2006-01-02 15:00")
			slotKeys = append(slotKeys, key)
			pointMap[key] = &model.UsageSeriesPoint{Label: slotTime.Format("15:00")}
		}
	case "1h":
		bucketExpr = "COALESCE(strftime('%Y-%m-%d %H:00', timestamp, 'localtime'), date || ' ' || hour)"
		oneHourAgo := now.Add(-1 * time.Hour)
		startHour := time.Date(oneHourAgo.Year(), oneHourAgo.Month(), oneHourAgo.Day(), oneHourAgo.Hour(), 0, 0, 0, now.Location())
		for t := startHour; !t.After(currentHourStart); t = t.Add(time.Hour) {
			key := t.Format("2006-01-02 15:00")
			slotKeys = append(slotKeys, key)
			pointMap[key] = &model.UsageSeriesPoint{Label: t.Format("15:00")}
		}
	case "7d":
		bucketExpr = "COALESCE(strftime('%Y-%m-%d', timestamp, 'localtime'), date)"
		for i := 6; i >= 0; i-- {
			lbl := now.AddDate(0, 0, -i).Format("2006-01-02")
			slotKeys = append(slotKeys, lbl)
			pointMap[lbl] = &model.UsageSeriesPoint{Label: lbl}
		}
	case "30d":
		bucketExpr = "COALESCE(strftime('%Y-%m-%d', timestamp, 'localtime'), date)"
		for i := 29; i >= 0; i-- {
			lbl := now.AddDate(0, 0, -i).Format("2006-01-02")
			slotKeys = append(slotKeys, lbl)
			pointMap[lbl] = &model.UsageSeriesPoint{Label: lbl}
		}
	default: // "all" or ""
		bucketExpr = "COALESCE(strftime('%Y-%m-%d', timestamp, 'localtime'), date)"
	}

	seriesSQL := fmt.Sprintf(`
		SELECT %s AS bucket,
		       COUNT(*),
		       COALESCE(SUM(CASE WHEN success=1 THEN 1 ELSE 0 END), 0),
		       COALESCE(SUM(total_tokens), 0),
		       COALESCE(SUM(prompt_tokens), 0),
		       COALESCE(SUM(cached_tokens), 0)
		FROM requests
		%s
		GROUP BY bucket
		ORDER BY bucket ASC
	`, bucketExpr, whereSQL)

	extraBuckets := false
	if sRows, err := m.db.Query(seriesSQL, args...); err == nil {
		defer sRows.Close()
		for sRows.Next() {
			var bucket string
			var reqs, succReqs, toks, promptToks, cachedToks int
			if err := sRows.Scan(&bucket, &reqs, &succReqs, &toks, &promptToks, &cachedToks); err == nil {
				pt, exists := pointMap[bucket]
				if !exists {
					lbl := bucket
					if (normRange == "24h" || normRange == "1h") && len(bucket) >= 16 {
						lbl = bucket[11:16]
					}
					pt = &model.UsageSeriesPoint{Label: lbl}
					pointMap[bucket] = pt
					slotKeys = append(slotKeys, bucket)
					extraBuckets = true
				}
				pt.Requests += reqs
				pt.SuccessRequests += succReqs
				pt.Tokens += toks
				pt.PromptTokens += promptToks
				pt.CachedTokens += cachedToks
			}
		}
	}
	if extraBuckets {
		sort.Strings(slotKeys)
	}
	for _, key := range slotKeys {
		pt := pointMap[key]
		if pt == nil {
			continue
		}
		if pt.Requests > 0 {
			pt.SuccessRate = float64(pt.SuccessRequests) * 100.0 / float64(pt.Requests)
		}
		if pt.PromptTokens > 0 {
			pt.CacheHitRate = float64(pt.CachedTokens) * 100.0 / float64(pt.PromptTokens)
		}
		res.Series = append(res.Series, *pt)
	}

	// 4. Client (Agent) rollups (includes both gateway and local session_log)
	clientSQL := fmt.Sprintf(`
		SELECT COALESCE(NULLIF(client, ''), 'Other'),
		       COUNT(*),
		       COALESCE(SUM(CASE WHEN success=1 THEN 1 ELSE 0 END), 0),
		       COALESCE(SUM(total_tokens), 0),
		       COALESCE(SUM(prompt_tokens), 0),
		       COALESCE(SUM(cached_tokens), 0),
		       COALESCE(SUM(CASE WHEN completion_tokens > 0 AND ttft_ms > 0 AND (duration_ms - ttft_ms) >= 200 THEN completion_tokens ELSE 0 END), 0),
		       COALESCE(SUM(CASE WHEN completion_tokens > 0 AND ttft_ms > 0 AND (duration_ms - ttft_ms) >= 200 THEN (duration_ms - ttft_ms) ELSE 0 END), 0),
		       COALESCE(AVG(CASE WHEN ttft_ms > 0 THEN ttft_ms END), 0.0)
		FROM requests
		%s
		GROUP BY COALESCE(NULLIF(client, ''), 'Other')
		ORDER BY COUNT(*) DESC, COALESCE(SUM(total_tokens), 0) DESC
	`, whereSQL)
	if cRows, err := m.db.Query(clientSQL, args...); err == nil {
		defer cRows.Close()
		for cRows.Next() {
			var st model.ClientUsageStat
			var cValidOut, cValidGenMs int64
			var cAvgTTFT float64
			if err := cRows.Scan(&st.Client, &st.Requests, &st.SuccessRequests, &st.TotalTokens, &st.PromptTokens, &st.CachedTokens, &cValidOut, &cValidGenMs, &cAvgTTFT); err == nil {
				if st.Requests > 0 {
					st.SuccessRate = float64(st.SuccessRequests) * 100.0 / float64(st.Requests)
				}
				if st.PromptTokens > 0 {
					st.CacheHitRate = float64(st.CachedTokens) * 100.0 / float64(st.PromptTokens)
				}
				if cValidOut > 0 && cValidGenMs > 0 {
					st.AvgTPS = float64(cValidOut) * 1000.0 / float64(cValidGenMs)
				}
				st.AvgTTFTMs = int64(math.Round(cAvgTTFT))
				res.Clients = append(res.Clients, st)
			}
		}
	}

	// 5. Provider rollups (gateway requests with real providers only)
	provWhere := whereSQL
	if provWhere == "" {
		provWhere = "WHERE source != 'session_log' AND provider != ''"
	} else {
		provWhere += " AND source != 'session_log' AND provider != ''"
	}
	provSQL := fmt.Sprintf(`
		SELECT provider,
		       COUNT(*),
		       COALESCE(SUM(CASE WHEN success=1 THEN 1 ELSE 0 END), 0),
		       COALESCE(SUM(total_tokens), 0),
		       COALESCE(SUM(prompt_tokens), 0),
		       COALESCE(SUM(cached_tokens), 0),
		       COALESCE(SUM(CASE WHEN completion_tokens > 0 AND ttft_ms > 0 AND (duration_ms - ttft_ms) >= 200 THEN completion_tokens ELSE 0 END), 0),
		       COALESCE(SUM(CASE WHEN completion_tokens > 0 AND ttft_ms > 0 AND (duration_ms - ttft_ms) >= 200 THEN (duration_ms - ttft_ms) ELSE 0 END), 0),
		       COALESCE(AVG(CASE WHEN ttft_ms > 0 THEN ttft_ms END), 0.0)
		FROM requests
		%s
		GROUP BY provider
		ORDER BY COUNT(*) DESC, COALESCE(SUM(total_tokens), 0) DESC
	`, provWhere)
	if pRows, err := m.db.Query(provSQL, args...); err == nil {
		defer pRows.Close()
		for pRows.Next() {
			var st model.ProviderUsageStat
			var pValidOut, pValidGenMs int64
			var pAvgTTFT float64
			if err := pRows.Scan(&st.Provider, &st.Requests, &st.SuccessRequests, &st.TotalTokens, &st.PromptTokens, &st.CachedTokens, &pValidOut, &pValidGenMs, &pAvgTTFT); err == nil {
				if st.Requests > 0 {
					st.SuccessRate = float64(st.SuccessRequests) * 100.0 / float64(st.Requests)
				}
				if st.PromptTokens > 0 {
					st.CacheHitRate = float64(st.CachedTokens) * 100.0 / float64(st.PromptTokens)
				}
				if pValidOut > 0 && pValidGenMs > 0 {
					st.AvgTPS = float64(pValidOut) * 1000.0 / float64(pValidGenMs)
				}
				st.AvgTTFTMs = int64(math.Round(pAvgTTFT))
				res.Providers = append(res.Providers, st)
			}
		}
	}

	// 5. Model rollups
	modelSQL := fmt.Sprintf(`
		SELECT COALESCE(NULLIF(model, ''), 'unknown'),
		       COUNT(*),
		       COALESCE(SUM(CASE WHEN success=1 THEN 1 ELSE 0 END), 0),
		       COALESCE(SUM(total_tokens), 0),
		       COALESCE(SUM(prompt_tokens), 0),
		       COALESCE(SUM(cached_tokens), 0),
		       COALESCE(SUM(CASE WHEN completion_tokens > 0 AND ttft_ms > 0 AND (duration_ms - ttft_ms) >= 200 THEN completion_tokens ELSE 0 END), 0),
		       COALESCE(SUM(CASE WHEN completion_tokens > 0 AND ttft_ms > 0 AND (duration_ms - ttft_ms) >= 200 THEN (duration_ms - ttft_ms) ELSE 0 END), 0),
		       COALESCE(AVG(CASE WHEN ttft_ms > 0 THEN ttft_ms END), 0.0)
		FROM requests
		%s
		GROUP BY COALESCE(NULLIF(model, ''), 'unknown')
		ORDER BY COUNT(*) DESC, COALESCE(SUM(total_tokens), 0) DESC
	`, whereSQL)
	if mRows, err := m.db.Query(modelSQL, args...); err == nil {
		defer mRows.Close()
		for mRows.Next() {
			var st model.ModelUsageStat
			var mValidOut, mValidGenMs int64
			var mAvgTTFT float64
			if err := mRows.Scan(&st.Model, &st.Requests, &st.SuccessRequests, &st.TotalTokens, &st.PromptTokens, &st.CachedTokens, &mValidOut, &mValidGenMs, &mAvgTTFT); err == nil {
				if st.Requests > 0 {
					st.SuccessRate = float64(st.SuccessRequests) * 100.0 / float64(st.Requests)
				}
				if st.PromptTokens > 0 {
					st.CacheHitRate = float64(st.CachedTokens) * 100.0 / float64(st.PromptTokens)
				}
				if mValidOut > 0 && mValidGenMs > 0 {
					st.AvgTPS = float64(mValidOut) * 1000.0 / float64(mValidGenMs)
				}
				st.AvgTTFTMs = int64(math.Round(mAvgTTFT))
				res.Models = append(res.Models, st)
			}
		}
	}

	return res
}

func (m *Manager) GetChartData(rangeType, providerFilter, modelFilter string, cfg *config.Config, gatewayOnly bool) model.ChartData {
	if rangeType == "" {
		rangeType = "today"
	}

	chart := model.ChartData{
		Range:        rangeType,
		Points:       make([]model.ChartPoint, 0),
		AllProviders: make([]string, 0),
		AllModels:    make([]string, 0),
	}

	if m.db == nil {
		return chart
	}

	provSet := make(map[string]bool)
	modelSet := make(map[string]bool)
	if cfg != nil {
		for _, p := range cfg.Providers {
			provSet[p.Name] = true
			for _, mdl := range p.Models {
				modelSet[mdl] = true
			}
		}
	}
	pRows, _ := m.db.Query("SELECT DISTINCT provider FROM requests")
	if pRows != nil {
		defer pRows.Close()
		for pRows.Next() {
			var p string
			if err := pRows.Scan(&p); err == nil && p != "" {
				provSet[p] = true
			}
		}
	}
	mRows, _ := m.db.Query("SELECT DISTINCT model FROM requests")
	if mRows != nil {
		defer mRows.Close()
		for mRows.Next() {
			var mdl string
			if err := mRows.Scan(&mdl); err == nil && mdl != "" {
				modelSet[mdl] = true
			}
		}
	}

	for p := range provSet {
		chart.AllProviders = append(chart.AllProviders, p)
	}
	sort.Strings(chart.AllProviders)

	for mdl := range modelSet {
		chart.AllModels = append(chart.AllModels, mdl)
	}
	sort.Strings(chart.AllModels)

	var dateFilter string
	var groupColumn string
	var slotKeys []string
	var slotLabels []string
	args := make([]interface{}, 0)

	now := time.Now()
	currentHourStart := time.Date(now.Year(), now.Month(), now.Day(), now.Hour(), 0, 0, 0, now.Location())

	switch rangeType {
	case "yesterday":
		dateFilter = "date = date('now', 'localtime', '-1 day')"
		groupColumn = "hour"
		for h := 0; h < 24; h++ {
			lbl := fmt.Sprintf("%02d:00", h)
			slotKeys = append(slotKeys, lbl)
			slotLabels = append(slotLabels, lbl)
		}
	case "3d":
		start3d := currentHourStart.Add(-71 * time.Hour)
		dateFilter = "timestamp >= ?"
		args = append(args, start3d.UTC().Format("2006-01-02 15:04:05"))
		groupColumn = "COALESCE(strftime('%m-%d %H:00', timestamp, 'localtime'), substr(date, 6, 5) || ' ' || hour)"
		for i := 71; i >= 0; i-- {
			lbl := currentHourStart.Add(-time.Duration(i) * time.Hour).Format("01-02 15:00")
			slotKeys = append(slotKeys, lbl)
			slotLabels = append(slotLabels, lbl)
		}
	case "7d":
		dateFilter = "date >= date('now', 'localtime', '-6 days')"
		groupColumn = "date"
		for i := 6; i >= 0; i-- {
			lbl := now.AddDate(0, 0, -i).Format("2006-01-02")
			slotKeys = append(slotKeys, lbl)
			slotLabels = append(slotLabels, lbl)
		}
	case "30d":
		dateFilter = "date >= date('now', 'localtime', '-29 days')"
		groupColumn = "date"
		for i := 29; i >= 0; i-- {
			lbl := now.AddDate(0, 0, -i).Format("2006-01-02")
			slotKeys = append(slotKeys, lbl)
			slotLabels = append(slotLabels, lbl)
		}
	case "24h":
		start24h := currentHourStart.Add(-23 * time.Hour)
		dateFilter = "timestamp >= ?"
		args = append(args, start24h.UTC().Format("2006-01-02 15:04:05"))
		groupColumn = "COALESCE(strftime('%Y-%m-%d %H:00', timestamp, 'localtime'), date || ' ' || hour)"
		for i := 23; i >= 0; i-- {
			slotTime := currentHourStart.Add(-time.Duration(i) * time.Hour)
			slotKeys = append(slotKeys, slotTime.Format("2006-01-02 15:00"))
			slotLabels = append(slotLabels, slotTime.Format("15:00"))
		}
	default: // "today"
		dateFilter = "date = date('now', 'localtime')"
		groupColumn = "hour"
		currentHour := now.Hour()
		for h := 0; h <= currentHour; h++ {
			lbl := fmt.Sprintf("%02d:00", h)
			slotKeys = append(slotKeys, lbl)
			slotLabels = append(slotLabels, lbl)
		}
	}

	whereClause := dateFilter
	if gatewayOnly {
		whereClause += " AND COALESCE(NULLIF(source, ''), 'gateway') = 'gateway'"
	}

	if providerFilter != "" && providerFilter != "all" {
		whereClause += " AND provider = ?"
		args = append(args, providerFilter)
	}
	if modelFilter != "" && modelFilter != "all" {
		whereClause += " AND model = ?"
		args = append(args, modelFilter)
	}

	pointMap := make(map[string]*model.ChartPoint)
	for i, key := range slotKeys {
		pointMap[key] = &model.ChartPoint{
			Label:      slotLabels[i],
			ByProvider: make(map[string]int),
			ByModel:    make(map[string]int),
		}
	}

	query := fmt.Sprintf(`
		SELECT %s, provider, model, COUNT(*), COALESCE(SUM(total_tokens), 0), COALESCE(SUM(cached_tokens), 0), CAST(COALESCE(AVG(duration_ms), 0) AS INTEGER), SUM(CASE WHEN success=0 THEN 1 ELSE 0 END), SUM(CASE WHEN duration_ms>0 THEN duration_ms ELSE 0 END), COUNT(CASE WHEN duration_ms>0 THEN 1 END), COALESCE(SUM(prompt_tokens), 0)
		FROM requests
		WHERE %s
		GROUP BY %s, provider, model
	`, groupColumn, whereClause, groupColumn)

	rows, err := m.db.Query(query, args...)
	latencySumMap := make(map[string]int64)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var slot, prov, mdl string
			var calls, tokens, cached, failed, timed, prompt int
			var durationSum int64
			var avgLat int64
			if err := rows.Scan(&slot, &prov, &mdl, &calls, &tokens, &cached, &avgLat, &failed, &durationSum, &timed, &prompt); err == nil {
				pt, exists := pointMap[slot]
				if !exists {
					pt = &model.ChartPoint{
						Label:      slot,
						ByProvider: make(map[string]int),
						ByModel:    make(map[string]int),
					}
					pointMap[slot] = pt
					slotKeys = append(slotKeys, slot)
				}
				pt.PromptTokens += prompt
				pt.TotalCalls += calls
				pt.FailedCalls += failed
				pt.DurationSumMs += durationSum
				pt.TimedCalls += timed
				pt.TotalTokens += tokens
				pt.CachedTokens += cached
				latencySumMap[slot] += avgLat * int64(calls)
				pt.ByProvider[prov] += calls
				pt.ByModel[mdl] += calls
			}
		}
	}

	for _, key := range slotKeys {
		if pt, ok := pointMap[key]; ok {
			if pt.TotalCalls > 0 {
				pt.AvgLatencyMs = latencySumMap[key] / int64(pt.TotalCalls)
			}
			chart.Points = append(chart.Points, *pt)
		}
	}

	return chart
}

// GetProviderLatencyMs returns the last observed latency in ms for provider, or 0 if degraded/unknown.
func (m *Manager) GetProviderLatencyMs(provider string) int64 {
	if m == nil {
		return 0
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if h, ok := m.healthMap[provider]; ok {
		if h.Status == "degraded" {
			return 0
		}
		if h.LastLatency > 0 {
			return h.LastLatency
		}
		return h.AvgLatencyMs
	}
	return 0
}

// ClearLogs empties request history and coordinates with the batch flusher via clearChan to prevent stale rows from reappearing.
func (m *Manager) ClearLogs() error {
	if m == nil || m.db == nil {
		return nil
	}
	m.queueMu.RLock()
	closed := m.closed
	m.queueMu.RUnlock()

	if !closed && m.clearChan != nil {
		reply := make(chan error, 1)
		select {
		case m.clearChan <- reply:
			if err := <-reply; err != nil {
				return err
			}
		case <-m.doneChan:
			if _, err := m.db.Exec("DELETE FROM requests"); err != nil {
				return err
			}
			_, _ = m.db.Exec("DELETE FROM session_sync_state")
		}
	} else {
		if _, err := m.db.Exec("DELETE FROM requests"); err != nil {
			return err
		}
		_, _ = m.db.Exec("DELETE FROM session_sync_state")
		_, _ = m.db.Exec("DELETE FROM sqlite_sequence WHERE name='requests'")
		_, _ = m.db.Exec("PRAGMA wal_checkpoint(TRUNCATE)")
	}
	m.lastSyncAt.Store(0)
	m.mu.Lock()
	m.healthMap = make(map[string]*model.ProviderHealth)
	m.mu.Unlock()
	return nil
}

func deriveProviderHealthFromModelStatus(prov config.ProviderConfig) model.ProviderHealth {
	hp := model.ProviderHealth{
		Name:        prov.Name,
		Status:      "idle",
		SuccessRate: 100.0,
		LastCheck:   "-",
	}
	if len(prov.ModelStatus) == 0 || len(prov.Models) == 0 {
		return hp
	}
	anyHealthy := false
	anyError := false
	var minHealthyLat int64
	var latestErr string
	var latestUpdated int64
	var latestErrUpdated int64
	for _, mdl := range prov.Models {
		st, ok := prov.ModelStatus[mdl]
		if !ok {
			continue
		}
		if !st.Available && strings.HasPrefix(st.Error, "cloud_deprecated:") {
			continue
		}
		if st.UpdatedAt > latestUpdated {
			latestUpdated = st.UpdatedAt
		}
		if st.Available {
			anyHealthy = true
			if st.LatencyMs > 0 && (minHealthyLat == 0 || st.LatencyMs < minHealthyLat) {
				minHealthyLat = st.LatencyMs
			}
		} else {
			anyError = true
			if st.Error != "" && (latestErr == "" || st.UpdatedAt >= latestErrUpdated) {
				latestErr = st.Error
				latestErrUpdated = st.UpdatedAt
			}
		}
	}
	if anyHealthy {
		hp.Status = "healthy"
		hp.LastLatency = minHealthyLat
		hp.LastError = ""
	} else if anyError {
		hp.Status = "degraded"
		hp.LastError = latestErr
	}
	if latestUpdated > 0 {
		hp.LastCheck = time.Unix(latestUpdated, 0).Format("15:04:05")
	}
	return hp
}

// RecordProbeStatus updates the in-memory provider health map from an explicit
// manual probe without polluting request traffic metrics.
func (m *Manager) RecordProbeStatus(provider string, dur time.Duration, err error) {
	if m == nil || strings.TrimSpace(provider) == "" {
		return
	}
	m.recordProbeStatus(provider, dur, err)
}

// ClearProviderHealth drops cached runtime health state for a provider (for
// example after its credentials or base URL are edited) so stale auth errors
// do not linger until the next request.
func (m *Manager) ClearProviderHealth(provider string) {
	if m == nil || strings.TrimSpace(provider) == "" {
		return
	}
	m.mu.Lock()
	delete(m.healthMap, provider)
	m.mu.Unlock()
}

func (m *Manager) recordProbeStatus(provider string, dur time.Duration, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	h, exists := m.healthMap[provider]
	if !exists {
		h = &model.ProviderHealth{
			Name:        provider,
			Status:      "healthy",
			SuccessRate: 100,
		}
		m.healthMap[provider] = h
	}
	if err == nil {
		h.Status = "healthy"
		h.LastError = ""
		h.LastLatency = dur.Milliseconds()
	} else {
		h.Status = "degraded"
		h.LastError = err.Error()
	}
	h.LastCheck = time.Now().Format("15:04:05")
}

func (m *Manager) TriggerHealthCheck(ctx context.Context, cfg *config.Config, client *http.Client, adapters map[string]adapter.UpstreamAdapter) map[string]string {
	results := make(map[string]string)
	if cfg == nil {
		return results
	}
	var resMu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)

	for _, prov := range cfg.Providers {
		active := cfg.IsProviderNameActive(prov.Name)
		if !active || len(prov.Models) == 0 {
			resMu.Lock()
			results[prov.Name] = "SKIPPED (inactive or no available models)"
			resMu.Unlock()
			continue
		}

		wg.Add(1)
		go func(prov config.ProviderConfig) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			modelName := prov.Models[0]
			for _, candM := range prov.Models {
				if prov.ModelStatus != nil {
					if st, ok := prov.ModelStatus[candM]; ok && !st.Available {
						continue
					}
				}
				modelName = candM
				break
			}
			adp, ok := adapters[prov.Type]
			if !ok {
				adp = &adapter.OpenAICompatibleAdapter{}
			}

			pingReq := model.CodexRequest{
				Model:      modelName,
				Input:      json.RawMessage(`"hi"`),
				MaxTokens:  4,
				Client:     "health_check",
				NoFallback: true,
			}

			start := time.Now()
			c, cancel := context.WithTimeout(ctx, 8*time.Second)
			res, err := adp.Execute(c, client, prov, modelName, pingReq)
			cancel()
			dur := time.Since(start)
			if err != nil && prov.APIKey != "" {
				err = trace.Redact(err, prov.APIKey, url.QueryEscape(prov.APIKey))
			}

			cachedTok := 0
			if res != nil {
				cachedTok = res.CachedTokens
			}
			// Update health map only; skip writing health probes to the requests traffic table.
			m.recordProbeStatus(prov.Name, dur, err)
			resMu.Lock()
			if err == nil {
				results[prov.Name] = fmt.Sprintf("HEALTHY (%dms, cached=%d)", dur.Milliseconds(), cachedTok)
			} else {
				results[prov.Name] = fmt.Sprintf("FAILED: %v", err)
			}
			resMu.Unlock()
		}(prov)
	}
	wg.Wait()
	return results
}
