package metrics

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"math"

	"github.com/open-free-llm-api/lapwing/internal/adapter"
	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/model"
)

func TestQueryLogsFilteringAndPagination(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "metrics_logs_*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)

	dbPath := filepath.Join(tmpDir, "test_logs.db")
	mgr, err := InitMetrics(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	mgr.RecordWithDetails("Codex", "gemini-4-argon", "gcp", "gemini-4-argon", 100, 50, 20, 10, 500*time.Millisecond, nil)
	mgr.RecordWithDetails("Claude Code", "claude-3-sonnet", "openrouter", "claude-3-sonnet", 200, 80, 0, 0, 800*time.Millisecond, nil)
	mgr.RecordWithDetails("OpenCode", "gpt-4o", "nvidia", "nemotron-3.5", 300, 120, 50, 30, 1200*time.Millisecond, os.ErrNotExist)

	time.Sleep(300 * time.Millisecond)

	res := mgr.QueryLogs(1, 10, "", "", "", "", "all", "")
	if res.Total < 3 {
		t.Fatalf("expected total >= 3, got %d", res.Total)
	}
	if len(res.Clients) < 3 {
		t.Fatalf("expected at least 3 distinct clients, got %v", res.Clients)
	}

	codexLogs := mgr.QueryLogs(1, 10, "Codex", "", "", "", "all", "")
	if len(codexLogs.Items) != 1 || codexLogs.Items[0].Client != "Codex" {
		t.Fatalf("expected 1 codex log, got %d", len(codexLogs.Items))
	}
	if codexLogs.Items[0].RequestedModel != "gemini-4-argon" {
		t.Fatalf("expected requested_model gemini-4-argon, got %s", codexLogs.Items[0].RequestedModel)
	}

	failedLogs := mgr.QueryLogs(1, 10, "", "", "", "failed", "all", "")
	if len(failedLogs.Items) != 1 || failedLogs.Items[0].Success {
		t.Fatalf("expected 1 failed log, got %d", len(failedLogs.Items))
	}

	kwLogs := mgr.QueryLogs(1, 10, "", "", "", "", "all", "nemotron")
	if len(kwLogs.Items) != 1 || kwLogs.Items[0].Model != "nemotron-3.5" {
		t.Fatalf("expected 1 keyword match, got %d", len(kwLogs.Items))
	}

	targetID := strconv.FormatInt(codexLogs.Items[0].ID, 10)
	idLogs := mgr.QueryLogs(1, 10, "", "", "", "", "all", targetID)
	if len(idLogs.Items) != 1 || idLogs.Items[0].ID != codexLogs.Items[0].ID {
		t.Fatalf("expected 1 match searching by ID %s, got %+v", targetID, idLogs.Items)
	}

	dash := mgr.GetDashboardData(&config.Config{})
	if dash.ReasoningTokens != 40 {
		t.Fatalf("expected ReasoningTokens=40 (10+30), got %d", dash.ReasoningTokens)
	}
}

func Test24hAnd3dChartBucketingAndLatencyErrorExclusion(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "chart_test.db")
	mgr, err := InitMetrics(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	now := time.Now()
	curHour := time.Date(now.Year(), now.Month(), now.Day(), now.Hour(), 15, 0, 0, now.Location())
	yesterdaySameHour := curHour.Add(-24 * time.Hour)
	twoHoursAgo := curHour.Add(-2 * time.Hour)
	earliest3d := curHour.Add(-71 * time.Hour)

	insertRow := func(ts time.Time, prov string, tokens int) {
		_, err := mgr.DB().Exec(`
			INSERT INTO requests (timestamp, date, hour, client, requested_model, provider, model, prompt_tokens, completion_tokens, cached_tokens, cache_hit, reasoning_tokens, total_tokens, duration_ms, success, error_msg)
			VALUES (?, ?, ?, 'Codex', 'm1', ?, 'm1', ?, 0, 0, 0, 0, ?, 100, 1, '')
		`, ts.UTC().Format("2006-01-02 15:04:05"), ts.Format("2006-01-02"), ts.Format("15:00"), prov, tokens, tokens)
		if err != nil {
			t.Fatal(err)
		}
	}

	insertRow(yesterdaySameHour, "p1", 999) // Must not merge into today's current hour bucket.
	insertRow(curHour, "p1", 111)
	insertRow(twoHoursAgo, "p1", 222)
	insertRow(earliest3d, "p1", 333)

	chart24 := mgr.GetChartData("24h", "all", "all", nil, false)
	if len(chart24.Points) != 24 {
		t.Fatalf("expected 24 points in 24h chart, got %d", len(chart24.Points))
	}
	lastPt := chart24.Points[23]
	if lastPt.Label != curHour.Format("15:00") || lastPt.TotalCalls != 1 || lastPt.TotalTokens != 111 {
		t.Fatalf("expected current hour bucket (%s) to have 1 call / 111 tokens without yesterday merge, got %+v", curHour.Format("15:00"), lastPt)
	}

	chart3d := mgr.GetChartData("3d", "all", "all", nil, false)
	if len(chart3d.Points) != 72 {
		t.Fatalf("expected 72 points in 3d chart, got %d", len(chart3d.Points))
	}
	if chart3d.Points[0].Label != earliest3d.Format("01-02 15:00") || chart3d.Points[0].TotalCalls != 1 || chart3d.Points[0].TotalTokens != 333 {
		t.Fatalf("expected 3d first bucket (%s) to align chronologically with 1 call, got %+v", earliest3d.Format("01-02 15:00"), chart3d.Points[0])
	}

	insertRow(curHour, "local-session", 400)
	if _, err := mgr.DB().Exec("UPDATE requests SET source='session_log' WHERE provider='local-session'"); err != nil {
		t.Fatal(err)
	}
	insertRow(curHour, "failed-route", 0)
	if _, err := mgr.DB().Exec("UPDATE requests SET success=0, duration_ms=0 WHERE provider='failed-route'"); err != nil {
		t.Fatal(err)
	}
	gateway := mgr.GetChartData("24h", "all", "all", nil, true).Points[23]
	if gateway.TotalCalls != 2 || gateway.FailedCalls != 1 || gateway.TotalTokens != 111 || gateway.PromptTokens != 111 || gateway.TimedCalls != 1 || gateway.DurationSumMs != 100 {
		t.Fatalf("unexpected gateway-only totals: %+v", gateway)
	}

	dashboard := mgr.GetDashboardData(nil)
	if dashboard.GatewayRequests != 5 || dashboard.TotalRequests != 6 {
		t.Fatalf("gateway total = %d, all sources = %d", dashboard.GatewayRequests, dashboard.TotalRequests)
	}

	// Failed requests must not overwrite LastLatency so fast-failing nodes are not ranked first.
	mgr.RecordWithDetails("Codex", "m1", "healthy-slow", "m1", 10, 10, 0, 0, 300*time.Millisecond, nil)
	mgr.RecordWithDetails("Codex", "m1", "broken-fast", "m1", 0, 0, 0, 0, 5*time.Millisecond, errors.New("connection refused"))
	if lat := mgr.GetProviderLatencyMs("broken-fast"); lat != 0 {
		t.Fatalf("expected failed provider latency=0, got %d", lat)
	}
	mgr.RecordWithDetails("Codex", "m1", "healthy-slow", "m1", 0, 0, 0, 0, 2*time.Millisecond, errors.New("transient"))
	mgr.mu.RLock()
	lastLat := mgr.healthMap["healthy-slow"].LastLatency
	mgr.mu.RUnlock()
	if lastLat != 300 {
		t.Fatalf("expected failed request not to overwrite LastLatency=300, got %d", lastLat)
	}
}

type slowHealthAdapter struct {
	delay time.Duration
}

func (a *slowHealthAdapter) Execute(ctx context.Context, _ *http.Client, prov config.ProviderConfig, _ string, _ model.CodexRequest) (*model.ModelResult, error) {
	select {
	case <-time.After(a.delay):
		return &model.ModelResult{Text: "ok", ProviderUsed: prov.Name}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (a *slowHealthAdapter) ExecuteStream(ctx context.Context, _ *http.Client, _ config.ProviderConfig, _ string, _ model.CodexRequest, _ func(model.StreamChunk) error) (*model.ModelResult, error) {
	return nil, nil
}

func TestWarmupRetainsLastProviderResult(t *testing.T) {
	mgr, err := InitMetrics(filepath.Join(t.TempDir(), "health.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	// Equal timestamps are common with second-resolution storage. ID breaks the tie.
	_, err = mgr.DB().Exec(`INSERT INTO requests (timestamp, date, hour, model, provider, duration_ms, success, error_msg)
		VALUES ('2026-01-01 12:00:00', '2026-01-01', '12:00', 'm', 'route', 100, 1, ''),
		       ('2026-01-01 12:00:00', '2026-01-01', '12:00', 'm', 'route', 400, 1, ''),
		       ('2026-01-01 12:00:00', '2026-01-01', '12:00', 'm', 'route', 10, 0, 'timeout')`)
	if err != nil {
		t.Fatal(err)
	}
	mgr.warmupHealthMap()
	h := mgr.healthMap["route"]
	if h == nil || h.Status != "degraded" || h.LastError != "timeout" || h.LastLatency != 400 || h.AvgLatencyMs != 250 {
		t.Fatalf("unexpected restored health: %+v", h)
	}
}

func TestTriggerHealthCheckConcurrentAndBatchCommitRetention(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "health_concurrent.db")
	mgr, err := InitMetrics(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	cfg := &config.Config{
		ActiveProviders: []string{"p1", "p2", "p3"},
		Providers: []config.ProviderConfig{
			{Name: "p1", Type: "slow_mock", Models: []string{"m1"}},
			{Name: "p2", Type: "slow_mock", Models: []string{"m1"}},
			{Name: "p3", Type: "slow_mock", Models: []string{"m1"}},
		},
	}
	adapters := map[string]adapter.UpstreamAdapter{
		"slow_mock": &slowHealthAdapter{delay: 120 * time.Millisecond},
	}

	start := time.Now()
	res := mgr.TriggerHealthCheck(context.Background(), cfg, nil, adapters)
	elapsed := time.Since(start)
	if elapsed >= 300*time.Millisecond {
		t.Fatalf("expected concurrent health check (<300ms for 3x120ms), took %v", elapsed)
	}
	for _, p := range []string{"p1", "p2", "p3"} {
		if !strings.HasPrefix(res[p], "HEALTHY") {
			t.Fatalf("expected HEALTHY for %s, got %q", p, res[p])
		}
	}

	_, _ = json.Marshal(res)
	if _, err := mgr.DB().Exec("PRAGMA locking_mode = EXCLUSIVE"); err == nil {
		mgr.RecordWithDetails("Codex", "m1", "p1", "m1", 10, 5, 0, 0, 10*time.Millisecond, nil)
		time.Sleep(280 * time.Millisecond)
		q := mgr.QueryLogs(1, 10, "", "p1", "", "", "all", "")
		if q.Total < 1 {
			t.Fatalf("expected flushed metric in DB, got total=%d", q.Total)
		}
	}
}

func TestClearLogsSynchronizesPendingBatchAndConcurrentDashboardData(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "test_clear_race.db")
	mgr, err := InitMetrics(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	// Queue writes before the 200ms flush interval, then clear immediately.
	for i := 0; i < 15; i++ {
		mgr.RecordWithDetails("Codex", "gpt-5", "openai", "gpt-5", 10, 20, 5, 0, 120*time.Millisecond, nil)
	}
	if err := mgr.ClearLogs(); err != nil {
		t.Fatalf("ClearLogs failed: %v", err)
	}

	// Wait past one flush cycle to verify no buffered rows resurface.
	time.Sleep(320 * time.Millisecond)
	afterClear := mgr.QueryLogs(1, 50, "", "", "", "", "all", "")
	if afterClear.Total != 0 || len(afterClear.Items) != 0 {
		t.Fatalf("expected 0 logs after ClearLogs + batch tick, got total=%d items=%d", afterClear.Total, len(afterClear.Items))
	}

	cfg := &config.Config{
		ActiveProviders: []string{"openai"},
		Providers: []config.ProviderConfig{
			{Name: "openai", Type: "openai_responses", Models: []string{"gpt-5"}},
		},
	}
	var wg sync.WaitGroup
	for g := 0; g < 6; g++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				mgr.RecordWithDetails("Codex", "gpt-5", "openai", "gpt-5", 50, 50, 10, 0, 200*time.Millisecond, nil)
			}
		}()
		go func() {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				dash := mgr.GetDashboardData(cfg)
				if len(dash.Providers) != 1 {
					t.Errorf("expected 1 provider in dashboard, got %d", len(dash.Providers))
				}
			}
		}()
	}
	wg.Wait()
}

func TestRecordWithOptionsTTFTStatusCodeAndAnalytics(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "analytics_test.db")
	mgr, err := InitMetrics(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	if code := extractHTTPStatusCode(nil); code != 200 {
		t.Fatalf("expected 200 for nil err, got %d", code)
	}
	if code := extractHTTPStatusCode(errors.New("[p1] HTTP 429: too many requests")); code != 429 {
		t.Fatalf("expected 429, got %d", code)
	}
	if code := extractHTTPStatusCode(errors.New("dial tcp: connection refused")); code != 502 {
		t.Fatalf("expected 502 fallback, got %d", code)
	}
	if tps := computeOutputTPS(100, 300, 150); tps != 0 {
		t.Fatalf("expected 0 TPS when generation window < 200ms, got %v", tps)
	}

	// 1. Streaming request with valid TTFT + output TPS
	mgr.RecordWithOptions(RecordOptions{
		Client:           "Codex",
		RequestedModel:   "gpt-5.3-codex",
		Provider:         "prov-a",
		Model:            "gpt-5.3-codex",
		PromptTokens:     1000,
		CompletionTokens: 100,
		CachedTokens:     600,
		ReasoningTokens:  20,
		Duration:         1200 * time.Millisecond,
		TTFTMs:           200,
		StatusCode:       200,
	})

	// 2. Non-streaming request (ttft_ms = 0 -> output_tps = 0)
	mgr.RecordWithOptions(RecordOptions{
		Client:           "Claude Code",
		RequestedModel:   "claude-sonnet-4",
		Provider:         "prov-b",
		Model:            "claude-sonnet-4",
		PromptTokens:     500,
		CompletionTokens: 50,
		CachedTokens:     0,
		Duration:         500 * time.Millisecond,
		TTFTMs:           0,
		StatusCode:       200,
	})

	// 3. Failed 429 request
	mgr.RecordWithOptions(RecordOptions{
		Client:         "Codex",
		RequestedModel: "gpt-5.3-codex",
		Provider:       "prov-a",
		Model:          "gpt-5.3-codex",
		Duration:       150 * time.Millisecond,
		Err:            errors.New("[prov-a] HTTP 429: rate limit exceeded"),
	})

	time.Sleep(320 * time.Millisecond)

	// Verify QueryLogsWithStatusCode
	logs429 := mgr.QueryLogsWithStatusCode(1, 20, "", "", "", "", "429", "today", "")
	if logs429.Total != 1 || len(logs429.Items) != 1 || logs429.Items[0].StatusCode != 429 || logs429.Items[0].Success {
		t.Fatalf("expected 1 429 log, got %+v", logs429)
	}

	logsCodexOK := mgr.QueryLogsWithStatusCode(1, 20, "Codex", "", "", "", "2xx", "today", "")
	if logsCodexOK.Total != 1 || len(logsCodexOK.Items) != 1 {
		t.Fatalf("expected 1 successful Codex log, got %+v", logsCodexOK)
	}
	item := logsCodexOK.Items[0]
	if item.UncachedInputTokens != 400 {
		t.Fatalf("expected uncached_input_tokens=400, got %d", item.UncachedInputTokens)
	}
	if math.Abs(item.OutputTPS-100.0) > 0.01 {
		t.Fatalf("expected output_tps=100.0, got %v", item.OutputTPS)
	}
	if item.Source != "gateway" {
		t.Fatalf("expected source=gateway, got %q", item.Source)
	}

	// Verify QueryLogsAnalytics for today
	an := mgr.QueryLogsAnalytics("", "", "", "", "", "today", "")
	if an.Summary.TotalRequests != 3 || an.Summary.SuccessRequests != 2 {
		t.Fatalf("unexpected summary counts: %+v", an.Summary)
	}
	if an.Summary.PromptTokens != 1500 || an.Summary.CachedTokens != 600 || an.Summary.UncachedInputTokens != 900 || an.Summary.CompletionTokens != 150 || an.Summary.ReasoningTokens != 20 {
		t.Fatalf("unexpected summary token breakdown: %+v", an.Summary)
	}
	if math.Abs(an.Summary.CacheHitRate-40.0) > 0.01 {
		t.Fatalf("expected token-level cache_hit_rate=40.0, got %v", an.Summary.CacheHitRate)
	}
	if math.Abs(an.Summary.AvgTPS-100.0) > 0.01 || an.Summary.AvgTTFTMs != 200 {
		t.Fatalf("expected avg_tps=100.0 avg_ttft_ms=200, got tps=%v ttft=%d", an.Summary.AvgTPS, an.Summary.AvgTTFTMs)
	}
	if len(an.Series) != time.Now().Hour()+1 {
		t.Fatalf("expected %d hourly series buckets for today, got %d", time.Now().Hour()+1, len(an.Series))
	}
	if len(an.Providers) != 2 || an.Providers[0].Provider != "prov-a" || an.Providers[0].Requests != 2 {
		t.Fatalf("unexpected providers rollup: %+v", an.Providers)
	}
	if len(an.Models) != 2 || an.Models[0].Model != "gpt-5.3-codex" {
		t.Fatalf("unexpected models rollup: %+v", an.Models)
	}
	if len(an.Filters.StatusCodes) != 2 {
		t.Fatalf("expected 2 distinct status codes [200, 429], got %v", an.Filters.StatusCodes)
	}

	// Verify 24h and 7d series bucket counts
	an24 := mgr.QueryLogsAnalytics("", "", "", "", "", "24h", "")
	if len(an24.Series) != 24 {
		t.Fatalf("expected 24 series buckets for 24h, got %d", len(an24.Series))
	}
	an7d := mgr.QueryLogsAnalytics("", "", "", "", "", "7d", "")
	if len(an7d.Series) < 7 {
		t.Fatalf("expected at least 7 series buckets for 7d, got %d", len(an7d.Series))
	}
}

func TestSyncLocalSessionLogsAllFiveClientsAndDedup(t *testing.T) {
	tmpHome := t.TempDir()
	codexHome := filepath.Join(tmpHome, "custom-codex")
	xdgData := filepath.Join(tmpHome, "custom-xdg")
	t.Setenv("HOME", tmpHome)
	t.Setenv("CODEX_HOME", codexHome)
	t.Setenv("XDG_DATA_HOME", xdgData)
	t.Setenv("PI_CODING_AGENT_DIR", "")
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", "")

	dbPath := filepath.Join(t.TempDir(), "sync_test.db")
	mgr, err := InitMetrics(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	nowUTC := time.Now().UTC()
	ts1 := nowUTC.Add(-2 * time.Minute).Format(time.RFC3339)
	ts2 := nowUTC.Add(-1 * time.Minute).Format(time.RFC3339)
	tsGateway := nowUTC.Add(-30 * time.Second)

	// Pre-insert a gateway record for Codex to verify ±15s + completion_tokens dedup
	_, err = mgr.DB().Exec(`
		INSERT INTO requests (timestamp, date, hour, client, requested_model, provider, model, prompt_tokens, completion_tokens, cached_tokens, cache_hit, reasoning_tokens, total_tokens, duration_ms, ttft_ms, status_code, source, success, error_msg)
		VALUES (?, ?, ?, 'Codex', 'gpt-5.3-codex', 'openai', 'gpt-5.3-codex', 400, 99, 300, 1, 0, 499, 800, 100, 200, 'gateway', 1, '')
	`, tsGateway.Format("2006-01-02 15:04:05"), tsGateway.Local().Format("2006-01-02"), tsGateway.Local().Format("15:00"))
	if err != nil {
		t.Fatal(err)
	}

	// 1. Antigravity transcript.jsonl
	agPath := filepath.Join(tmpHome, ".gemini", "antigravity-cli", "brain", "conv-123", ".system_generated", "logs", "transcript.jsonl")
	if err := os.MkdirAll(filepath.Dir(agPath), 0755); err != nil {
		t.Fatal(err)
	}
	agContent := strings.Join([]string{
		`{"step_index":0,"type":"SYSTEM_MESSAGE","created_at":"` + ts1 + `"}`,
		`{"step_index":1,"type":"PLANNER_RESPONSE","created_at":"` + ts1 + `","model":"gemini-4-hydrogen-high","input_tokens":2500,"cache_read_tokens":7500,"output_tokens":300}`,
	}, "\n") + "\n"
	if err := os.WriteFile(agPath, []byte(agContent), 0644); err != nil {
		t.Fatal(err)
	}

	// 2. Claude Code projects/*.jsonl (with streaming duplicate chunk)
	claudePath := filepath.Join(tmpHome, ".claude", "projects", "demo-proj", "sess-1.jsonl")
	if err := os.MkdirAll(filepath.Dir(claudePath), 0755); err != nil {
		t.Fatal(err)
	}
	claudeContent := strings.Join([]string{
		`{"type":"assistant","sessionId":"sess-1","timestamp":"` + ts1 + `","message":{"id":"msg_1","model":"claude-sonnet-4","usage":{"input_tokens":100,"cache_creation_input_tokens":200,"cache_read_input_tokens":700,"output_tokens":50}}}`,
		`{"type":"assistant","sessionId":"sess-1","timestamp":"` + ts1 + `","message":{"id":"msg_1","model":"claude-sonnet-4","usage":{"input_tokens":100,"cache_creation_input_tokens":200,"cache_read_input_tokens":700,"output_tokens":180}}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(claudePath, []byte(claudeContent), 0644); err != nil {
		t.Fatal(err)
	}

	// 3. Codex sessions/*.jsonl (with duplicate total_token_usage + 1 gateway-overlapping turn)
	codexPath := filepath.Join(codexHome, "sessions", "2026", "11", "20", "rollout-1.jsonl")
	if err := os.MkdirAll(filepath.Dir(codexPath), 0755); err != nil {
		t.Fatal(err)
	}
	codexContent := strings.Join([]string{
		`{"type":"turn_context","timestamp":"` + ts1 + `","payload":{"model":"gpt-5.3-codex"}}`,
		`{"type":"event_msg","timestamp":"` + ts1 + `","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":400,"cached_input_tokens":300,"output_tokens":120,"reasoning_output_tokens":40},"total_token_usage":{"input_tokens":400,"cached_input_tokens":300,"output_tokens":120,"reasoning_output_tokens":40}}}}`,
		`{"type":"event_msg","timestamp":"` + ts1 + `","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":400,"cached_input_tokens":300,"output_tokens":120,"reasoning_output_tokens":40},"total_token_usage":{"input_tokens":400,"cached_input_tokens":300,"output_tokens":120,"reasoning_output_tokens":40}}}}`,
		`{"type":"event_msg","timestamp":"` + tsGateway.Add(3*time.Second).Format(time.RFC3339) + `","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":400,"cached_input_tokens":300,"output_tokens":99,"reasoning_output_tokens":0},"total_token_usage":{"input_tokens":800,"cached_input_tokens":600,"output_tokens":219,"reasoning_output_tokens":40}}}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(codexPath, []byte(codexContent), 0644); err != nil {
		t.Fatal(err)
	}

	// 4. OpenCode storage/message/*.json
	ocPath := filepath.Join(xdgData, "opencode", "storage", "message", "ses1", "msg_oc1.json")
	if err := os.MkdirAll(filepath.Dir(ocPath), 0755); err != nil {
		t.Fatal(err)
	}
	ocContent := `{"id":"msg_oc1","role":"assistant","modelID":"claude-sonnet-4","time":{"created":` + strconv.FormatInt(nowUTC.Add(-90*time.Second).UnixMilli(), 10) + `},"tokens":{"input":300,"output":90,"reasoning":15,"cache":{"read":200,"write":50}}}`
	if err := os.WriteFile(ocPath, []byte(ocContent), 0644); err != nil {
		t.Fatal(err)
	}

	// 5. Gemini CLI tmp/*/chats/session-*.json
	gemPath := filepath.Join(tmpHome, ".gemini", "tmp", "projhash", "chats", "session-1.json")
	if err := os.MkdirAll(filepath.Dir(gemPath), 0755); err != nil {
		t.Fatal(err)
	}
	gemContent := `{"sessionId":"g1","messages":[{"id":"u1","type":"user"},{"id":"g-msg-1","timestamp":"` + ts1 + `","type":"gemini","model":"gemini-2.5-pro","tokens":{"input":800,"output":150,"cached":500,"thoughts":25}}]}`
	if err := os.WriteFile(gemPath, []byte(gemContent), 0644); err != nil {
		t.Fatal(err)
	}

	// 1st sync: should import 5 entries (1 per client) and skip duplicate Codex + gateway-overlapping Codex
	sync1, err := mgr.SyncLocalSessionLogs()
	if err != nil {
		t.Fatalf("1st sync failed: %v", err)
	}
	if sync1.ScannedFiles != 5 || sync1.Imported != 5 || sync1.LastSyncAt == 0 {
		t.Fatalf("unexpected 1st sync result: %+v", sync1)
	}
	for _, c := range []string{"Antigravity", "Claude Code", "Codex", "OpenCode", "Gemini CLI"} {
		if sync1.ByClient[c] != 1 {
			t.Fatalf("expected ByClient[%s]=1, got %+v", c, sync1.ByClient)
		}
	}

	// 2nd sync (unchanged files): all 5 skipped incrementally
	sync2, err := mgr.SyncLocalSessionLogs()
	if err != nil {
		t.Fatalf("2nd sync failed: %v", err)
	}
	if sync2.Imported != 0 || sync2.ScannedFiles != 5 || sync2.Skipped != 5 {
		t.Fatalf("expected 2nd sync to skip all 5 unchanged files, got %+v", sync2)
	}

	// Append 1 new line to Antigravity and 1 new turn to Codex
	fAg, err := os.OpenFile(agPath, os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fAg.WriteString(`{"step_index":2,"type":"PLANNER_RESPONSE","created_at":"` + ts2 + `","model":"gemini-4-hydrogen-high","input_tokens":500,"cache_read_tokens":1500,"output_tokens":80}` + "\n")
	_ = fAg.Close()

	fCx, err := os.OpenFile(codexPath, os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fCx.WriteString(`{"type":"event_msg","timestamp":"` + ts2 + `","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":250,"cached_input_tokens":100,"output_tokens":60,"reasoning_output_tokens":10},"total_token_usage":{"input_tokens":1050,"cached_input_tokens":700,"output_tokens":279,"reasoning_output_tokens":50}}}}` + "\n")
	_ = fCx.Close()

	// 3rd sync: should import only the 2 newly appended lines
	sync3, err := mgr.SyncLocalSessionLogs()
	if err != nil {
		t.Fatalf("3rd sync failed: %v", err)
	}
	if sync3.Imported != 2 || sync3.ByClient["Antigravity"] != 1 || sync3.ByClient["Codex"] != 1 {
		t.Fatalf("expected 2 newly appended imports, got %+v", sync3)
	}

	// Verify Antigravity token math (input_tokens=2500 uncached + cache_read_tokens=7500 -> PromptTokens=10000, CachedTokens=7500, UncachedInputTokens=2500)
	agLogs := mgr.QueryLogs(1, 10, "Antigravity", "", "", "", "all", "")
	if agLogs.Total != 2 {
		t.Fatalf("expected 2 Antigravity logs, got %d", agLogs.Total)
	}
	// Earlier versions wrote a synthetic HTTP 200 for these records.
	if _, err := mgr.DB().Exec("UPDATE requests SET status_code=200 WHERE source='session_log'"); err != nil {
		t.Fatal(err)
	}
	for _, code := range []string{"200", "2xx"} {
		if got := mgr.QueryLogsWithStatusCode(1, 10, "Antigravity", "", "", "", code, "all", ""); got.Total != 0 {
			t.Fatalf("session records matched HTTP filter %s", code)
		}
	}
	agLogs = mgr.QueryLogs(1, 10, "Antigravity", "", "", "", "all", "")
	if agLogs.Items[0].StatusCode != 0 {
		t.Fatal("legacy session record exposed a synthetic HTTP status")
	}
	if agLogs.Items[0].Source != "session_log" || agLogs.Items[0].Provider != "" {
		t.Fatalf("unexpected Antigravity source/provider: %+v", agLogs.Items[0])
	}
}

func TestClientOtherBucketFilteringAndNormalization(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "test_client_other.db")
	mgr, err := InitMetrics(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	if !isKnownAgentClient("codex") || !isKnownAgentClient("Hermes Agent") || !isKnownAgentClient("Pi") || isKnownAgentClient("Playground") {
		t.Fatalf("unexpected isKnownAgentClient results")
	}

	knownAgents := []string{"Codex", "Claude Code", "Antigravity", "OpenCode", "OpenClaw", "Hermes Agent", "Pi"}
	nonAgents := []string{"Go-http-client", "Playground", "OpenAI Client", "Unknown", "Gemini CLI"}

	nowUTC := time.Now().UTC()
	insertClientRow := func(client string, tokens int) {
		_, err := mgr.DB().Exec(`
			INSERT INTO requests (timestamp, date, hour, client, requested_model, provider, model, prompt_tokens, completion_tokens, cached_tokens, cache_hit, reasoning_tokens, total_tokens, duration_ms, success, error_msg)
			VALUES (?, ?, ?, ?, 'm1', 'gcp', 'm1', ?, 0, 0, 0, 0, ?, 100, 1, '')
		`, nowUTC.Format("2006-01-02 15:04:05"), nowUTC.Format("2006-01-02"), nowUTC.Format("15:00"), client, tokens, tokens)
		if err != nil {
			t.Fatal(err)
		}
	}

	for _, c := range knownAgents {
		insertClientRow(c, 100)
	}
	for _, c := range nonAgents {
		insertClientRow(c, 10)
	}

	// 1. QueryLogs with client="other" returns ONLY the non-agent rows and preserves real item.Client names
	otherLogs := mgr.QueryLogs(1, 50, "other", "", "", "", "all", "")
	if otherLogs.Total != len(nonAgents) || len(otherLogs.Items) != len(nonAgents) {
		t.Fatalf("expected %d non-agent logs, got total=%d len=%d", len(nonAgents), otherLogs.Total, len(otherLogs.Items))
	}
	gotNonAgentSet := make(map[string]bool)
	for _, item := range otherLogs.Items {
		if isKnownAgentClient(item.Client) {
			t.Fatalf("expected known agent %q to be excluded from client=other", item.Client)
		}
		gotNonAgentSet[item.Client] = true
	}
	for _, expected := range nonAgents {
		if !gotNonAgentSet[expected] {
			t.Fatalf("expected non-agent %q in client=other items, got %v", expected, gotNonAgentSet)
		}
	}

	// 2. QueryLogsAnalytics with client="other" returns ONLY non-agent totals
	otherAnalytics := mgr.QueryLogsAnalytics("other", "", "", "", "", "all", "")
	if otherAnalytics.Summary.TotalRequests != len(nonAgents) {
		t.Fatalf("expected analytics TotalRequests=%d for client=other, got %d", len(nonAgents), otherAnalytics.Summary.TotalRequests)
	}
	if otherAnalytics.Summary.TotalTokens != len(nonAgents)*10 {
		t.Fatalf("expected analytics TotalTokens=%d for client=other, got %d", len(nonAgents)*10, otherAnalytics.Summary.TotalTokens)
	}

	// 3. QueryLogs with client="Codex" still returns only Codex
	codexLogs := mgr.QueryLogs(1, 50, "Codex", "", "", "", "all", "")
	if codexLogs.Total != 1 || len(codexLogs.Items) != 1 || codexLogs.Items[0].Client != "Codex" {
		t.Fatalf("expected 1 Codex log, got total=%d items=%+v", codexLogs.Total, codexLogs.Items)
	}

	// 4. res.Clients and analytics.Filters.Clients contain known agents + single "Other", no raw non-agent entries
	assertNormalizedClients := func(label string, clients []string) {
		t.Helper()
		seen := make(map[string]int)
		for _, c := range clients {
			seen[c]++
		}
		if seen["Other"] != 1 {
			t.Fatalf("%s: expected single 'Other' entry, got clients=%v", label, clients)
		}
		for _, known := range knownAgents {
			if seen[known] != 1 {
				t.Fatalf("%s: expected known agent %q once, got clients=%v", label, known, clients)
			}
		}
		for _, rawNonAgent := range nonAgents {
			if seen[rawNonAgent] != 0 {
				t.Fatalf("%s: expected raw non-agent %q to be omitted, got clients=%v", label, rawNonAgent, clients)
			}
		}
		if len(clients) != len(knownAgents)+1 {
			t.Fatalf("%s: expected %d normalized clients, got %d: %v", label, len(knownAgents)+1, len(clients), clients)
		}
	}

	assertNormalizedClients("QueryLogs.Clients", otherLogs.Clients)
	assertNormalizedClients("QueryLogsAnalytics.Filters.Clients", otherAnalytics.Filters.Clients)
}

func TestSyncLocalSessionLogsPiAndDedup(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)
	t.Setenv("CODEX_HOME", filepath.Join(tmpHome, "no-codex"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(tmpHome, "no-xdg"))
	t.Setenv("PI_CODING_AGENT_DIR", "")
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", "")

	dbPath := filepath.Join(t.TempDir(), "pi_sync_test.db")
	mgr, err := InitMetrics(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	nowUTC := time.Now().UTC()
	ts1 := nowUTC.Add(-2 * time.Minute).Format(time.RFC3339)
	tsGateway := nowUTC.Add(-30 * time.Second)
	ts2 := nowUTC.Add(-10 * time.Second).Format(time.RFC3339)

	// Pre-insert a gateway record for Pi to verify ±15s + completion_tokens dedup
	_, err = mgr.DB().Exec(`
		INSERT INTO requests (timestamp, date, hour, client, requested_model, provider, model, prompt_tokens, completion_tokens, cached_tokens, cache_hit, reasoning_tokens, total_tokens, duration_ms, ttft_ms, status_code, source, success, error_msg)
		VALUES (?, ?, ?, 'Pi', 'claude-sonnet-4', 'anthropic', 'claude-sonnet-4', 1000, 88, 200, 1, 0, 1088, 500, 90, 200, 'gateway', 1, '')
	`, tsGateway.Format("2006-01-02 15:04:05"), tsGateway.Local().Format("2006-01-02"), tsGateway.Local().Format("15:00"))
	if err != nil {
		t.Fatal(err)
	}

	piSessionPath := filepath.Join(tmpHome, ".pi", "agent", "sessions", "demo-proj", "2026-11-20_sess-1.jsonl")
	if err := os.MkdirAll(filepath.Dir(piSessionPath), 0755); err != nil {
		t.Fatal(err)
	}
	piContent := strings.Join([]string{
		`{"type":"session","id":"sess-1","timestamp":"` + ts1 + `"}`,
		`{"type":"message","id":"u1","timestamp":"` + ts1 + `","message":{"role":"user"}}`,
		`{"type":"message","id":"a0","timestamp":"` + ts1 + `","message":{"role":"assistant","model":"claude-sonnet-4","usage":{"input":0,"output":0,"cacheRead":0,"cacheWrite":0}}}`,
		`{"type":"message","id":"a1","timestamp":"` + ts1 + `","message":{"role":"assistant","model":"claude-sonnet-4","usage":{"input":100,"output":55,"cacheRead":300,"cacheWrite":50}}}`,
		`{"type":"message","id":"a2","timestamp":"` + tsGateway.Add(2*time.Second).Format(time.RFC3339) + `","message":{"role":"assistant","model":"claude-sonnet-4","usage":{"input":700,"output":88,"cacheRead":200,"cacheWrite":100}}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(piSessionPath, []byte(piContent), 0644); err != nil {
		t.Fatal(err)
	}

	sync1, err := mgr.SyncLocalSessionLogs()
	if err != nil {
		t.Fatalf("1st Pi sync failed: %v", err)
	}
	if sync1.ScannedFiles != 1 || sync1.Imported != 1 || sync1.ByClient["Pi"] != 1 {
		t.Fatalf("unexpected 1st Pi sync result: %+v", sync1)
	}

	piLogs := mgr.QueryLogs(1, 10, "Pi", "", "", "", "all", "")
	if piLogs.Total != 2 {
		t.Fatalf("expected 2 Pi logs (1 gateway + 1 synced), got %d", piLogs.Total)
	}
	var syncedItem *model.RequestMetric
	for i := range piLogs.Items {
		if piLogs.Items[i].Source == "session_log" {
			syncedItem = &piLogs.Items[i]
			break
		}
	}
	if syncedItem == nil {
		t.Fatalf("expected synced Pi log item, got %+v", piLogs.Items)
	}
	// PromptTokens = input(100) + cacheWrite(50) + cacheRead(300) = 450, CachedTokens = 300, CompletionTokens = 55
	if syncedItem.PromptTokens != 450 || syncedItem.CachedTokens != 300 || syncedItem.CompletionTokens != 55 || syncedItem.Provider != "" {
		t.Fatalf("unexpected synced Pi token counts: %+v", *syncedItem)
	}

	// Append 1 new assistant turn and re-sync incrementally
	fPi, err := os.OpenFile(piSessionPath, os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fPi.WriteString(`{"type":"message","timestamp":"` + ts2 + `","message":{"role":"assistant","model":"gpt-4o","usage":{"input":200,"output":40,"cacheRead":0,"cacheWrite":0}}}` + "\n")
	_ = fPi.Close()

	sync2, err := mgr.SyncLocalSessionLogs()
	if err != nil {
		t.Fatalf("2nd Pi sync failed: %v", err)
	}
	if sync2.Imported != 1 || sync2.ByClient["Pi"] != 1 {
		t.Fatalf("expected 1 incrementally appended Pi entry, got %+v", sync2)
	}

	// Also verify PI_CODING_AGENT_DIR with ~/ expansion
	t.Setenv("PI_CODING_AGENT_DIR", "~/custom-pi")
	customPiSession := filepath.Join(tmpHome, "custom-pi", "sessions", "proj2", "sess.jsonl")
	if err := os.MkdirAll(filepath.Dir(customPiSession), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(customPiSession, []byte(`{"type":"message","id":"c1","timestamp":"`+ts2+`","message":{"role":"assistant","model":"gpt-4o","usage":{"input":120,"output":30,"cacheRead":0,"cacheWrite":0}}}`+"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	sync3, err := mgr.SyncLocalSessionLogs()
	if err != nil {
		t.Fatalf("3rd Pi sync with custom PI_CODING_AGENT_DIR failed: %v", err)
	}
	if sync3.Imported != 1 || sync3.ByClient["Pi"] != 1 {
		t.Fatalf("expected 1 imported Pi entry from ~/custom-pi/sessions, got %+v", sync3)
	}

	// Verify provider/model prefixed Pi session log deduplicates against stripped gateway model
	prefixedSession := filepath.Join(tmpHome, "custom-pi", "sessions", "proj3", "sess-prefixed.jsonl")
	if err := os.MkdirAll(filepath.Dir(prefixedSession), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(prefixedSession, []byte(`{"type":"message","id":"p1","timestamp":"`+tsGateway.Add(1*time.Second).Format(time.RFC3339)+`","message":{"role":"assistant","model":"gcp/claude-sonnet-4","usage":{"input":1000,"output":88,"cacheRead":200,"cacheWrite":0}}}`+"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	sync4, err := mgr.SyncLocalSessionLogs()
	if err != nil {
		t.Fatalf("4th Pi sync (prefixed model dedup) failed: %v", err)
	}
	if sync4.Imported != 0 {
		t.Fatalf("expected prefixed model gcp/claude-sonnet-4 to dedup against gateway claude-sonnet-4, got imported=%d", sync4.Imported)
	}
}

func TestIsCompatibleDedupClient(t *testing.T) {
	if !isCompatibleDedupClient("Pi", "OpenAI", 88) {
		t.Fatal("expected Pi session log to dedup against generic OpenAI gateway record when completion_tokens > 0")
	}
	if !isCompatibleDedupClient("Antigravity", "Antigravity CLI", 120) {
		t.Fatal("expected Antigravity session log to dedup against Antigravity CLI gateway record")
	}
	if isCompatibleDedupClient("Pi", "Claude Code", 88) {
		t.Fatal("must not dedup Pi against distinct named client Claude Code")
	}
}

func TestPruneOldLogs(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "test_prune.db")
	mgr, err := InitMetrics(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	oldTS := time.Now().UTC().AddDate(0, 0, -100).Format("2006-01-02 15:04:05")
	newTS := time.Now().UTC().AddDate(0, 0, -5).Format("2006-01-02 15:04:05")
	_, err = mgr.DB().Exec(`
		INSERT INTO requests (timestamp, date, hour, client, requested_model, provider, model, prompt_tokens, completion_tokens, total_tokens, duration_ms, success, source)
		VALUES
		(?, '2026-01-01', '00:00', 'Pi', 'm1', 'gcp', 'm1', 10, 5, 15, 100, 1, 'gateway'),
		(?, '2026-11-16', '00:00', 'Pi', 'm1', 'gcp', 'm1', 20, 10, 30, 100, 1, 'gateway')
	`, oldTS, newTS)
	if err != nil {
		t.Fatal(err)
	}

	deleted, err := mgr.PruneOldLogs(90)
	if err != nil {
		t.Fatalf("PruneOldLogs(90) failed: %v", err)
	}
	if deleted != 1 {
		t.Fatalf("expected 1 old row pruned, got %d", deleted)
	}

	var remaining int
	if err := mgr.DB().QueryRow(`SELECT COUNT(*) FROM requests`).Scan(&remaining); err != nil {
		t.Fatal(err)
	}
	if remaining != 1 {
		t.Fatalf("expected 1 remaining row after prune, got %d", remaining)
	}
}

func TestDashboardSetupActivity(t *testing.T) {
	mgr, err := InitMetrics(filepath.Join(t.TempDir(), "setup.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	check := func(playground, client bool) {
		t.Helper()
		got := mgr.GetDashboardData(&config.Config{}).SetupActivity
		if got == nil || got.PlaygroundSucceeded != playground || got.ClientSucceeded != client {
			t.Fatalf("expected playground=%t client=%t, got %+v", playground, client, got)
		}
	}
	insert := func(client, source string, success bool) {
		t.Helper()
		_, err := mgr.DB().Exec(`INSERT INTO requests
			(timestamp, date, hour, provider, model, client, source, success)
			VALUES (CURRENT_TIMESTAMP, CURRENT_DATE, '00:00', 'provider', 'model', ?, ?, ?)`, client, source, success)
		if err != nil {
			t.Fatal(err)
		}
	}
	check(false, false)
	insert("Codex", "session_log", true)
	insert("Codex", "gateway", false)
	insert("health_check", "gateway", true)
	check(false, false)
	insert("playground", "gateway", true)
	check(true, false)
	insert("Codex", "gateway", true)
	check(true, true)
}
