package telemetry

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

func openTestDB(t *testing.T) *sql.DB {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "gateway.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open test sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func clearTelemetryEnv(t *testing.T) {
	t.Helper()
	t.Setenv("DO_NOT_TRACK", "")
	t.Setenv("LAPWING_TELEMETRY", "")
	t.Setenv("LAPWING_TELEMETRY_DEBUG", "")
	t.Setenv("LAPWING_TELEMETRY_ENDPOINT", "")
	t.Setenv("GATEWAY_ENV", "")
}

type recordedRequest struct {
	Path      string
	UserAgent string
	Payload   EventPayload
	RawBody   string
}

func newMockCollector(t *testing.T) (*httptest.Server, *[]recordedRequest, *sync.Mutex, chan recordedRequest) {
	t.Helper()
	var mu sync.Mutex
	var events []recordedRequest
	ch := make(chan recordedRequest, 512)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var payload EventPayload
		_ = json.Unmarshal(body, &payload)
		rec := recordedRequest{
			Path:      r.URL.Path,
			UserAgent: r.Header.Get("User-Agent"),
			Payload:   payload,
			RawBody:   string(body),
		}
		mu.Lock()
		events = append(events, rec)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"ok":true}`))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		select {
		case ch <- rec:
		default:
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &events, &mu, ch
}

func waitForEventCount(t *testing.T, ch <-chan recordedRequest, want int, timeout time.Duration) []recordedRequest {
	t.Helper()
	got := make([]recordedRequest, 0, want)
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for len(got) < want {
		select {
		case ev := <-ch:
			got = append(got, ev)
		case <-timer.C:
			t.Fatalf("timed out waiting for %d telemetry events; got %d", want, len(got))
		}
	}
	return got
}

func TestValidateEndpoint(t *testing.T) {
	valid := []struct {
		in       string
		wantURL  string
		wantHost string
	}{
		{"https://telemetry.freellm.net", "https://telemetry.freellm.net/v1/events", "telemetry.freellm.net"},
		{"https://telemetry.freellm.net/", "https://telemetry.freellm.net/v1/events", "telemetry.freellm.net"},
		{"https://telemetry.freellm.net/v1/events", "https://telemetry.freellm.net/v1/events", "telemetry.freellm.net"},
		{"https://telemetry.freellm.net/prefix", "https://telemetry.freellm.net/prefix/v1/events", "telemetry.freellm.net"},
		{"http://127.0.0.1:8787", "http://127.0.0.1:8787/v1/events", "127.0.0.1:8787"},
		{"http://localhost:8787/", "http://localhost:8787/v1/events", "localhost:8787"},
		{"http://[::1]:8787", "http://[::1]:8787/v1/events", "[::1]:8787"},
	}
	for _, tc := range valid {
		u, h, ok := ValidateEndpoint(tc.in)
		if !ok || u != tc.wantURL || h != tc.wantHost {
			t.Fatalf("ValidateEndpoint(%q) = (%q, %q, %v), want (%q, %q, true)", tc.in, u, h, ok, tc.wantURL, tc.wantHost)
		}
	}

	invalid := []string{
		"",
		"   ",
		"http://telemetry.freellm.net",
		"ftp://telemetry.freellm.net",
		"file:///etc/passwd",
		"https://user:secret@telemetry.freellm.net",
		"https://telemetry.freellm.net?api_key=123",
		"https://telemetry.freellm.net#frag",
		"https://telemetry.freellm.net/bad path",
		"not-a-url",
	}
	for _, raw := range invalid {
		if u, h, ok := ValidateEndpoint(raw); ok {
			t.Fatalf("ValidateEndpoint(%q) unexpectedly accepted: (%q, %q)", raw, u, h)
		}
	}
}

func TestInstallIDPersistenceAndReset(t *testing.T) {
	clearTelemetryEnv(t)
	db := openTestDB(t)

	c1 := New(Options{DB: db, Version: "0.2.0"})
	id1, err := c1.InstallID()
	if err != nil {
		t.Fatalf("InstallID failed: %v", err)
	}
	if !IsValidUUID(id1) {
		t.Fatalf("expected valid UUIDv4, got %q", id1)
	}
	// Verify UUID v4 nibble and RFC 4122 variant nibble.
	if id1[14] != '4' || !strings.ContainsRune("89ab", rune(id1[19])) {
		t.Fatalf("expected RFC 4122 UUIDv4 version/variant bits, got %q", id1)
	}

	// Verify persisted under gateway_secrets key telemetry_install_id.
	var stored string
	if err := db.QueryRow(`SELECT value FROM gateway_secrets WHERE key = 'telemetry_install_id'`).Scan(&stored); err != nil {
		t.Fatalf("read telemetry_install_id from SQLite: %v", err)
	}
	if stored != id1 {
		t.Fatalf("SQLite telemetry_install_id = %q, want %q", stored, id1)
	}

	// A second Client instance backed by the same DB must reuse the same install_id.
	c2 := New(Options{DB: db, Version: "0.2.0"})
	id2, err := c2.InstallID()
	if err != nil {
		t.Fatalf("c2.InstallID failed: %v", err)
	}
	if id2 != id1 {
		t.Fatalf("expected persisted install_id %q, got %q", id1, id2)
	}

	// ResetInstallID must generate and persist a fresh UUIDv4.
	id3, err := c2.ResetInstallID()
	if err != nil {
		t.Fatalf("ResetInstallID failed: %v", err)
	}
	if !IsValidUUID(id3) || id3 == id1 {
		t.Fatalf("expected distinct valid UUIDv4 after reset, got %q (old %q)", id3, id1)
	}
	c3 := New(Options{DB: db, Version: "0.2.0"})
	id4, err := c3.InstallID()
	if err != nil {
		t.Fatalf("c3.InstallID failed: %v", err)
	}
	if id4 != id3 {
		t.Fatalf("expected reset install_id %q after reload, got %q", id3, id4)
	}
}

func TestOptOutAndEnvControls(t *testing.T) {
	cases := []struct {
		name           string
		configEnabled  bool
		version        string
		endpoint       string
		env            map[string]string
		wantEnabled    bool
		wantActive     bool
		wantReason     string
		wantEnvDisable bool
		wantDebug      bool
	}{
		{
			name:          "user opt-out config",
			configEnabled: false,
			version:       "0.2.0",
			endpoint:      "http://127.0.0.1:9999",
			wantEnabled:   false,
			wantActive:    false,
			wantReason:    DisabledReasonUserDisabled,
		},
		{
			name:           "DO_NOT_TRACK=1 disables telemetry",
			configEnabled:  true,
			version:        "0.2.0",
			endpoint:       "http://127.0.0.1:9999",
			env:            map[string]string{"DO_NOT_TRACK": "1"},
			wantEnabled:    false,
			wantActive:     false,
			wantReason:     DisabledReasonEnvDisabled,
			wantEnvDisable: true,
		},
		{
			name:           "DO_NOT_TRACK=true disables telemetry even in debug mode",
			configEnabled:  true,
			version:        "0.2.0",
			endpoint:       "http://127.0.0.1:9999",
			env:            map[string]string{"DO_NOT_TRACK": "TRUE", "LAPWING_TELEMETRY_DEBUG": "1"},
			wantEnabled:    false,
			wantActive:     false,
			wantReason:     DisabledReasonEnvDisabled,
			wantEnvDisable: true,
			wantDebug:      true,
		},
		{
			name:           "LAPWING_TELEMETRY=0 disables telemetry",
			configEnabled:  true,
			version:        "0.2.0",
			endpoint:       "http://127.0.0.1:9999",
			env:            map[string]string{"LAPWING_TELEMETRY": "0"},
			wantEnabled:    false,
			wantActive:     false,
			wantReason:     DisabledReasonEnvDisabled,
			wantEnvDisable: true,
		},
		{
			name:           "LAPWING_TELEMETRY=off disables telemetry",
			configEnabled:  true,
			version:        "0.2.0",
			endpoint:       "http://127.0.0.1:9999",
			env:            map[string]string{"LAPWING_TELEMETRY": "Off"},
			wantEnabled:    false,
			wantActive:     false,
			wantReason:     DisabledReasonEnvDisabled,
			wantEnvDisable: true,
		},
		{
			name:           "LAPWING_TELEMETRY=false disables telemetry",
			configEnabled:  true,
			version:        "0.2.0",
			endpoint:       "http://127.0.0.1:9999",
			env:            map[string]string{"LAPWING_TELEMETRY": "false"},
			wantEnabled:    false,
			wantActive:     false,
			wantReason:     DisabledReasonEnvDisabled,
			wantEnvDisable: true,
		},
		{
			name:          "GATEWAY_ENV=development stays silent",
			configEnabled: true,
			version:       "0.2.0",
			endpoint:      "http://127.0.0.1:9999",
			env:           map[string]string{"GATEWAY_ENV": "development"},
			wantEnabled:   true,
			wantActive:    false,
			wantReason:    DisabledReasonDevBuild,
		},
		{
			name:          "dev version prefix stays silent",
			configEnabled: true,
			version:       "dev-local",
			endpoint:      "http://127.0.0.1:9999",
			wantEnabled:   true,
			wantActive:    false,
			wantReason:    DisabledReasonDevBuild,
		},
		{
			name:          "semver -dev suffix stays silent",
			configEnabled: true,
			version:       "0.1.2-dev",
			endpoint:      "http://127.0.0.1:9999",
			wantEnabled:   true,
			wantActive:    false,
			wantReason:    DisabledReasonDevBuild,
		},
		{
			name:          "release build with no endpoint",
			configEnabled: true,
			version:       "0.2.0",
			endpoint:      "",
			wantEnabled:   true,
			wantActive:    false,
			wantReason:    DisabledReasonNoEndpoint,
		},
		{
			name:          "release build with valid endpoint is active",
			configEnabled: true,
			version:       "0.2.0",
			endpoint:      "https://telemetry.freellm.net",
			wantEnabled:   true,
			wantActive:    true,
			wantReason:    DisabledReasonNone,
		},
		{
			name:          "explicit LAPWING_TELEMETRY_ENDPOINT allows local testing in dev mode",
			configEnabled: true,
			version:       "0.2.0-dev",
			env:           map[string]string{"GATEWAY_ENV": "development", "LAPWING_TELEMETRY_ENDPOINT": "http://127.0.0.1:8787"},
			wantEnabled:   true,
			wantActive:    true,
			wantReason:    DisabledReasonNone,
		},
		{
			name:          "debug mode active without endpoint",
			configEnabled: true,
			version:       "0.2.0-dev",
			env:           map[string]string{"LAPWING_TELEMETRY_DEBUG": "1"},
			wantEnabled:   true,
			wantActive:    true,
			wantReason:    DisabledReasonNone,
			wantDebug:     true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clearTelemetryEnv(t)
			for k, v := range tc.env {
				t.Setenv(k, v)
			}

			srv, events, mu, _ := newMockCollector(t)
			ep := tc.endpoint
			if ep == "http://127.0.0.1:9999" {
				ep = srv.URL
			}

			c := New(Options{
				DB:           openTestDB(t),
				Endpoint:     ep,
				Version:      tc.version,
				AppMode:      "desktop",
				StartupDelay: 5 * time.Millisecond,
				SnapshotFn: func() Snapshot {
					return Snapshot{
						AppMode:       "desktop",
						Version:       tc.version,
						Locale:        "en",
						ConfigEnabled: tc.configEnabled,
					}
				},
				DebugLog: func(string, ...any) {},
			})

			p := c.Preview()
			if p.Enabled != tc.wantEnabled ||
				p.ConfigEnabled != tc.configEnabled ||
				p.EffectiveActive != tc.wantActive ||
				p.DisabledReason != tc.wantReason ||
				p.EnvDisabled != tc.wantEnvDisable ||
				p.DebugMode != tc.wantDebug {
				t.Fatalf("Preview mismatch:\ngot:  %+v\nwant: enabled=%v cfg=%v active=%v reason=%q envDisabled=%v debug=%v",
					p, tc.wantEnabled, tc.configEnabled, tc.wantActive, tc.wantReason, tc.wantEnvDisable, tc.wantDebug)
			}

			if !tc.wantActive {
				c.Start(context.Background())
				c.TrackAgentAction("codex", "connect")
				time.Sleep(40 * time.Millisecond)
				c.Close()

				mu.Lock()
				n := len(*events)
				mu.Unlock()
				if n != 0 {
					t.Fatalf("expected 0 outbound HTTP calls when inactive, got %d", n)
				}
			}
		})
	}
}

func TestDebugModeLogsJSONWithoutOutboundHTTP(t *testing.T) {
	clearTelemetryEnv(t)
	t.Setenv("LAPWING_TELEMETRY_DEBUG", "1")

	srv, events, mu, _ := newMockCollector(t)

	var logMu sync.Mutex
	var logged []string
	logCh := make(chan string, 16)

	c := New(Options{
		DB:           openTestDB(t),
		Endpoint:     srv.URL,
		Version:      "0.2.0",
		AppMode:      "cli",
		StartupDelay: 5 * time.Millisecond,
		SnapshotFn: func() Snapshot {
			return Snapshot{
				AppMode:       "cli",
				Version:       "0.2.0",
				Locale:        "zh",
				ConfigEnabled: true,
			}
		},
		DebugLog: func(format string, args ...any) {
			line := fmt.Sprintf(format, args...)
			logMu.Lock()
			logged = append(logged, line)
			logMu.Unlock()
			select {
			case logCh <- line:
			default:
			}
		},
	})
	c.Start(context.Background())
	defer c.Close()

	c.TrackCloudSync("sync")

	// Wait for at least 3 debug log lines: cloud_sync + app_start + heartbeat.
	deadline := time.After(2 * time.Second)
	for i := 0; i < 3; i++ {
		select {
		case line := <-logCh:
			jsonPart := strings.TrimSpace(strings.TrimPrefix(line, "[Telemetry][DEBUG]"))
			var ev EventPayload
			if err := json.Unmarshal([]byte(jsonPart), &ev); err != nil {
				t.Fatalf("debug log line is not valid JSON: %q (%v)", line, err)
			}
			if !IsAllowedEvent(ev.Event) || !IsValidUUID(ev.DistinctID) {
				t.Fatalf("unexpected debug payload: %+v", ev)
			}
		case <-deadline:
			t.Fatalf("timed out waiting for debug logs")
		}
	}

	c.Close()

	mu.Lock()
	httpCount := len(*events)
	mu.Unlock()
	if httpCount != 0 {
		t.Fatalf("debug mode must never make outbound HTTP requests, got %d", httpCount)
	}
}

func TestHeartbeat24hDeduplication(t *testing.T) {
	clearTelemetryEnv(t)
	db := openTestDB(t)
	srv, _, _, ch := newMockCollector(t)

	var clockMu sync.Mutex
	curTime := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	nowFn := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return curTime
	}

	makeClient := func(hbCheck time.Duration) *Client {
		return New(Options{
			DB:              db,
			Endpoint:        srv.URL,
			Version:         "0.2.0",
			AppMode:         "desktop",
			StartupDelay:    5 * time.Millisecond,
			HeartbeatCheck:  hbCheck,
			HeartbeatPeriod: 24 * time.Hour,
			Now:             nowFn,
			SnapshotFn: func() Snapshot {
				return Snapshot{
					AppMode:       "desktop",
					Version:       "0.2.0",
					Locale:        "en",
					ConfigEnabled: true,
				}
			},
		})
	}

	// Run 1: sends lapwing_app_start + lapwing_heartbeat.
	c1 := makeClient(1 * time.Hour)
	defer c1.Close()
	c1.Start(context.Background())
	evs1 := waitForEventCount(t, ch, 2, 2*time.Second)

	// Wait for telemetry_last_heartbeat_at to be persisted after HTTP 202 is processed.
	persistDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(persistDeadline) {
		var saved string
		if err := db.QueryRow(`SELECT value FROM gateway_secrets WHERE key = 'telemetry_last_heartbeat_at'`).Scan(&saved); err == nil && saved != "" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	c1.Close()

	if evs1[0].Path != "/v1/events" || evs1[1].Path != "/v1/events" {
		t.Fatalf("expected POST /v1/events, got %q and %q", evs1[0].Path, evs1[1].Path)
	}
	if evs1[0].Payload.Event != EventAppStart || evs1[1].Payload.Event != EventHeartbeat {
		t.Fatalf("expected [app_start, heartbeat], got [%s, %s]", evs1[0].Payload.Event, evs1[1].Payload.Event)
	}

	// Run 2 (1 hour later, same DB): sends lapwing_app_start ONLY — heartbeat is deduped.
	clockMu.Lock()
	curTime = curTime.Add(1 * time.Hour)
	clockMu.Unlock()

	c2 := makeClient(1 * time.Hour)
	defer c2.Close()
	c2.Start(context.Background())
	evs2 := waitForEventCount(t, ch, 1, 2*time.Second)
	if evs2[0].Payload.Event != EventAppStart {
		t.Fatalf("expected app_start on restart, got %s", evs2[0].Payload.Event)
	}
	select {
	case extra := <-ch:
		t.Fatalf("unexpected second event within 24h window: %s", extra.Payload.Event)
	case <-time.After(80 * time.Millisecond):
	}
	c2.Close()

	// Run 3 (25 hours after initial heartbeat): heartbeat fires again!
	clockMu.Lock()
	curTime = curTime.Add(24 * time.Hour)
	clockMu.Unlock()

	c3 := makeClient(1 * time.Hour)
	defer c3.Close()
	c3.Start(context.Background())
	evs3 := waitForEventCount(t, ch, 2, 2*time.Second)
	c3.Close()

	if evs3[0].Payload.Event != EventAppStart || evs3[1].Payload.Event != EventHeartbeat {
		t.Fatalf("expected [app_start, heartbeat] after 24h elapsed, got [%s, %s]", evs3[0].Payload.Event, evs3[1].Payload.Event)
	}
}

func TestStrictPrivacyWhitelistNoSecretLeakage(t *testing.T) {
	clearTelemetryEnv(t)

	c := New(Options{
		DB:       openTestDB(t),
		Endpoint: "https://telemetry.freellm.net",
		Version:  "0.2.0",
		AppMode:  "desktop",
		SnapshotFn: func() Snapshot {
			return Snapshot{
				AppMode:          "desktop",
				Version:          "v0.2.0",
				Locale:           "zh-CN",
				Agents:           []string{"claude", "codex", "agy", "secret_custom_agent_sk-999"},
				DirectModeAgents: []string{"claude", "unknown-agent-https://evil.internal"},
				ProviderTypes: map[string]int{
					"google_ai_studio":             2,
					"vertex_ai":                    1,
					"sk-live-secret-provider-type": 5,
					"https://internal.corp/v1":     3,
				},
				ProviderCount:  3,
				RouteCount:     2,
				AffinityPolicy: "secret-policy-value",
				AllowLAN:       false,
				AutoFallback:   true,
				Requests24h:    42,
				ConfigEnabled:  true,
			}
		},
	})

	preview := c.Preview()
	rawBytes, err := json.Marshal(preview.SamplePayload)
	if err != nil {
		t.Fatalf("marshal sample payload: %v", err)
	}
	rawStr := string(rawBytes)

	forbidden := []string{
		"secret_custom_agent",
		"sk-999",
		"evil.internal",
		"sk-live-secret",
		"internal.corp",
		"secret-policy-value",
	}
	for _, needle := range forbidden {
		if strings.Contains(rawStr, needle) {
			t.Fatalf("privacy leak! found %q in payload: %s", needle, rawStr)
		}
	}

	props := preview.SamplePayload.Properties
	if props["locale"] != "zh" {
		t.Fatalf("expected locale=zh, got %v", props["locale"])
	}
	if props["affinity_policy"] != "other" {
		t.Fatalf("expected unknown affinity_policy sanitized to 'other', got %v", props["affinity_policy"])
	}
	if props["requests_24h_bucket"] != "11-100" || props["has_traffic_24h"] != true {
		t.Fatalf("unexpected 24h bucket/traffic: bucket=%v has=%v", props["requests_24h_bucket"], props["has_traffic_24h"])
	}
	if props["has_custom_routes"] != true || props["route_count"] != 2 {
		t.Fatalf("unexpected route properties: count=%v has=%v", props["route_count"], props["has_custom_routes"])
	}

	agents := props["agents"].([]string)
	if strings.Join(agents, ",") != "antigravity,claude_code,codex" {
		t.Fatalf("unexpected normalized agents: %v", agents)
	}
	directAgents := props["direct_mode_agents"].([]string)
	if strings.Join(directAgents, ",") != "claude_code" {
		t.Fatalf("unexpected normalized direct_mode_agents: %v", directAgents)
	}
	ptypes := props["provider_types"].(map[string]int)
	if len(ptypes) != 2 || ptypes["google_ai_studio"] != 2 || ptypes["gcp_vertex_ai"] != 1 {
		t.Fatalf("unexpected sanitized provider_types: %v", ptypes)
	}

	// Verify SanitizeProperties strips any unknown / secret keys unconditionally.
	dirty := map[string]interface{}{
		"app_mode":         "desktop",
		"api_key":          "sk-ant-1234567890",
		"base_url":         "https://private.company.internal/v1",
		"provider_name":    "my-corp-openai",
		"route_id":         "corp-secret-route",
		"model":            "my-private-finetune",
		"prompt":           "confidential user prompt",
		"hostname":         "alice-macbook.local",
		"username":         "alice",
		"ip":               "10.0.0.42",
		"credentials_json": `{"private_key":"-----BEGIN PRIVATE KEY-----"}`,
	}
	clean := SanitizeProperties(EventHeartbeat, dirty)
	if len(clean) != 1 || clean["app_mode"] != "desktop" {
		t.Fatalf("SanitizeProperties failed to strip forbidden keys: %+v", clean)
	}
}

func TestBucketRequests24h(t *testing.T) {
	cases := []struct {
		n    int
		want string
	}{
		{-5, "0"},
		{0, "0"},
		{1, "1-10"},
		{10, "1-10"},
		{11, "11-100"},
		{100, "11-100"},
		{101, "101-1000"},
		{1000, "101-1000"},
		{1001, "1000+"},
		{999999, "1000+"},
	}
	for _, tc := range cases {
		if got := BucketRequests24h(tc.n); got != tc.want {
			t.Fatalf("BucketRequests24h(%d) = %q, want %q", tc.n, got, tc.want)
		}
	}
}

func TestProductEventsAndAllowlistFiltering(t *testing.T) {
	clearTelemetryEnv(t)
	srv, _, _, ch := newMockCollector(t)

	c := New(Options{
		DB:           openTestDB(t),
		Endpoint:     srv.URL,
		Version:      "0.2.0",
		AppMode:      "desktop",
		StartupDelay: 10 * time.Second, // keep startup out of the way while testing product events
		SnapshotFn: func() Snapshot {
			return Snapshot{AppMode: "desktop", Version: "0.2.0", Locale: "en", ConfigEnabled: true}
		},
	})
	c.Start(context.Background())
	defer c.Close()

	// Invalid agent/action values must be silently dropped.
	c.TrackAgentAction("custom-evil-agent", "connect")
	c.TrackAgentAction("codex", "arbitrary-action")
	c.TrackCloudSync("arbitrary-cloud-action")

	// Valid product events must arrive cleanly sanitized.
	c.TrackAgentAction("agy", "connect")
	c.TrackRouteSaved("round_robin", 3)
	c.TrackCloudSync("deeplink_import")

	evs := waitForEventCount(t, ch, 3, 2*time.Second)

	if evs[0].Payload.Event != EventAgentAction ||
		evs[0].Payload.Properties["agent"] != "antigravity" ||
		evs[0].Payload.Properties["action"] != "connect" {
		t.Fatalf("unexpected agent action payload: %+v", evs[0].Payload)
	}
	if evs[1].Payload.Event != EventRouteSaved ||
		evs[1].Payload.Properties["strategy"] != "round_robin" ||
		evs[1].Payload.Properties["target_count"] != float64(3) {
		t.Fatalf("unexpected route saved payload: %+v", evs[1].Payload)
	}
	if evs[2].Payload.Event != EventCloudSync ||
		evs[2].Payload.Properties["action"] != "deeplink_import" {
		t.Fatalf("unexpected cloud sync payload: %+v", evs[2].Payload)
	}
}

type failOnCallTransport struct {
	called atomic.Int32
}

func (f *failOnCallTransport) RoundTrip(*http.Request) (*http.Response, error) {
	f.called.Add(1)
	return nil, fmt.Errorf("outbound network call forbidden in unit tests")
}

func TestGoTestNeverSendsLiveNonLoopbackNetworkTraffic(t *testing.T) {
	clearTelemetryEnv(t)
	tr := &failOnCallTransport{}

	c := New(Options{
		DB:           openTestDB(t),
		HTTPClient:   &http.Client{Transport: tr},
		Endpoint:     "https://telemetry.freellm.net",
		Version:      "0.2.0",
		AppMode:      "cli",
		StartupDelay: 5 * time.Millisecond,
		SnapshotFn: func() Snapshot {
			return Snapshot{AppMode: "cli", Version: "0.2.0", Locale: "en", ConfigEnabled: true}
		},
	})
	c.Start(context.Background())
	c.TrackCloudSync("sync")
	time.Sleep(50 * time.Millisecond)
	c.Close()

	if tr.called.Load() != 0 {
		t.Fatalf("expected 0 non-loopback HTTP calls under go test, got %d", tr.called.Load())
	}
}

func TestCleanShutdownCancelsInFlightAndHasNoGoroutineLeak(t *testing.T) {
	clearTelemetryEnv(t)

	db := openTestDB(t)
	inFlight := make(chan struct{})
	releaseServer := make(chan struct{})
	slowSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		select {
		case inFlight <- struct{}{}:
		default:
		}
		select {
		case <-r.Context().Done():
		case <-releaseServer:
		}
	}))
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseServer) }) }
	defer func() {
		release()
		slowSrv.Close()
	}()

	tr := &http.Transport{DisableKeepAlives: true}
	defer tr.CloseIdleConnections()

	// Allow httptest.Server accept goroutine and SQLite connectionOpener to settle before measuring baseline.
	time.Sleep(20 * time.Millisecond)
	before := runtime.NumGoroutine()

	c := New(Options{
		DB:           db,
		HTTPClient:   &http.Client{Transport: tr},
		Endpoint:     slowSrv.URL,
		Version:      "0.2.0",
		AppMode:      "cli",
		StartupDelay: 5 * time.Millisecond,
		HTTPTimeout:  5 * time.Second,
		SnapshotFn: func() Snapshot {
			return Snapshot{AppMode: "cli", Version: "0.2.0", Locale: "en", ConfigEnabled: true}
		},
	})
	c.Start(context.Background())

	select {
	case <-inFlight:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for in-flight telemetry request")
	}

	startClose := time.Now()
	c.Close()
	c.Close() // Idempotent second Close.
	if elapsed := time.Since(startClose); elapsed > 1*time.Second {
		t.Fatalf("Close() took too long (%v); expected immediate cancellation of in-flight request", elapsed)
	}
	release()

	// Post-close tracking must be a safe non-blocking no-op.
	for i := 0; i < eventQueueCapacity*2; i++ {
		c.TrackAgentAction("codex", "connect")
	}

	tr.CloseIdleConnections()
	deadline := time.Now().Add(1 * time.Second)
	for time.Now().Before(deadline) {
		if runtime.NumGoroutine() <= before {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("possible goroutine leak: before=%d after=%d", before, runtime.NumGoroutine())
}

func TestOSVersionSanitizeParseAndEventInclusion(t *testing.T) {
	clearTelemetryEnv(t)

	// 1. SanitizeOSVersion allowlist, truncation, and privacy filtering.
	cases := []struct {
		in   string
		want string
	}{
		{"15.2", "15.2"},
		{"  10.0.22631 \n", "10.0.22631"},
		{"Ubuntu   24.04.1\tLTS", "Ubuntu 24.04.1 LTS"},
		{"Debian GNU/Linux 12 (bookworm)", "Debian GNU/Linux 12 (bookworm)"},
		{strings.Repeat("a", 80), strings.Repeat("a", 64)},
		{"https://evil.example.com/path", ""},
		{"/Users/alice/secret", ""},
		{`C:\Users\alice`, ""},
		{"alice@macbook.local", ""},
		{"../etc/passwd", ""},
		{"", ""},
	}
	for _, tc := range cases {
		if got := SanitizeOSVersion(tc.in); got != tc.want {
			t.Fatalf("SanitizeOSVersion(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	// 2. Linux /etc/os-release parser.
	pretty := parseLinuxOSRelease("# comment\nNAME=\"Ubuntu\"\nVERSION_ID=\"24.04\"\nPRETTY_NAME=\"Ubuntu 24.04.1 LTS\"\n")
	if pretty != "Ubuntu 24.04.1 LTS" {
		t.Fatalf("parseLinuxOSRelease PRETTY_NAME = %q", pretty)
	}
	fallback := parseLinuxOSRelease("NAME='Alpine Linux'\nVERSION_ID=3.20\n")
	if fallback != "Alpine Linux 3.20" {
		t.Fatalf("parseLinuxOSRelease fallback = %q", fallback)
	}
	longRelease := parseLinuxOSRelease("PRETTY_NAME=\"" + strings.Repeat("x", 96) + "\"\n")
	if len(longRelease) != 64 {
		t.Fatalf("expected truncated length 64, got %d (%q)", len(longRelease), longRelease)
	}

	// 3. Live host detectOSVersion() returns bounded clean value and caches via sync.Once.
	hostVer := detectOSVersion()
	if runtime.GOOS == "darwin" && hostVer == "" {
		t.Fatal("expected non-empty macOS version from sw_vers -productVersion")
	}
	if len(hostVer) > 64 {
		t.Fatalf("detectOSVersion exceeded 64 chars: %q", hostVer)
	}
	if detectOSVersion() != hostVer {
		t.Fatal("detectOSVersion must return stable cached value")
	}

	// 4. SanitizeProperties allows & bounds os_version and drops empty/unsafe values.
	clean := SanitizeProperties(EventHeartbeat, map[string]interface{}{
		"os":         "darwin",
		"os_version": strings.Repeat("9", 72),
	})
	if got, _ := clean["os_version"].(string); len(got) != 64 {
		t.Fatalf("expected SanitizeProperties to cap os_version at 64 chars, got %q (len=%d)", got, len(got))
	}
	dropped := SanitizeProperties(EventHeartbeat, map[string]interface{}{
		"os_version": "https://leak.example.com",
	})
	if _, exists := dropped["os_version"]; exists {
		t.Fatalf("expected unsafe os_version to be omitted, got %+v", dropped)
	}

	// 5. All events (preview, app_start, heartbeat, agent_action, route_saved, cloud_sync) include os_version.
	srv, _, _, ch := newMockCollector(t)
	c := New(Options{
		DB:           openTestDB(t),
		Endpoint:     srv.URL,
		Version:      "0.2.0",
		AppMode:      "desktop",
		OSVersion:    "15.2",
		StartupDelay: 5 * time.Millisecond,
		SnapshotFn: func() Snapshot {
			return Snapshot{
				AppMode:       "desktop",
				Version:       "0.2.0",
				OSVersion:     "15.2",
				Locale:        "zh",
				ConfigEnabled: true,
			}
		},
	})
	preview := c.Preview()
	if preview.SamplePayload.Properties["os_version"] != "15.2" {
		t.Fatalf("expected sample_payload.properties.os_version=15.2, got %v", preview.SamplePayload.Properties["os_version"])
	}

	c.Start(context.Background())
	defer c.Close()
	c.TrackAgentAction("codex", "connect")
	c.TrackRouteSaved("priority", 1)
	c.TrackCloudSync("sync")

	evs := waitForEventCount(t, ch, 5, 2*time.Second)
	seenEvents := make(map[string]bool, 5)
	for _, rec := range evs {
		seenEvents[rec.Payload.Event] = true
		if rec.Payload.Properties["os_version"] != "15.2" {
			t.Fatalf("event %s missing expected os_version=15.2: %+v", rec.Payload.Event, rec.Payload.Properties)
		}
	}
	for _, want := range []string{EventAppStart, EventHeartbeat, EventAgentAction, EventRouteSaved, EventCloudSync} {
		if !seenEvents[want] {
			t.Fatalf("expected event %s in captured events, got %v", want, seenEvents)
		}
	}
}

func TestLLMSanitizersAndErrorClassification(t *testing.T) {
	if len(allowedEvents) != 7 {
		t.Fatalf("expected 7 allowed events, got %d", len(allowedEvents))
	}
	if len(allowedPropertyKeys) != 49 {
		t.Fatalf("expected 49 allowed property keys, got %d", len(allowedPropertyKeys))
	}

	// SanitizeProviderName
	provCases := []struct {
		in   string
		want string
	}{
		{"Google AI Studio", "Google AI Studio"},
		{"  OpenRouter\tProd ", "OpenRouter Prod"},
		{"task-router", "task-router"},
		{"desk-api", "desk-api"},
		{strings.Repeat("p", 80), strings.Repeat("p", 64)},
		{"https://api.openai.com/v1", ""},
		{"user@example.com", ""},
		{"sk-live-secret-1234", ""},
		{"my-sk-1234", ""},
		{"AIzaSyDummyKey12345", ""},
		{"ya29.oauth-token", ""},
		{"ghp_githubtoken123", ""},
		{"phc_posthogtoken123", ""},
		{"Bearer secret-jwt", ""},
	}
	for _, tc := range provCases {
		if got := SanitizeProviderName(tc.in); got != tc.want {
			t.Fatalf("SanitizeProviderName(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	// SanitizeModel
	modelCases := []struct {
		in   string
		want string
	}{
		{"gemini-2.5-pro", "gemini-2.5-pro"},
		{"anthropic/claude-3.5-sonnet:beta", "anthropic/claude-3.5-sonnet:beta"},
		{"claude-3-5-sonnet-v2@20241022", "claude-3-5-sonnet-v2@20241022"},
		{"claude-sonnet-4@20250514", "claude-sonnet-4@20250514"},
		{"publishers/anthropic/models/claude-3-5-sonnet-v2@20241022", "publishers/anthropic/models/claude-3-5-sonnet-v2@20241022"},
		{"ask-gpt", "ask-gpt"},
		{"risk-eval-v2", "risk-eval-v2"},
		{"gemini-2.5-flash?key=secret123#frag", "gemini-2.5-flash"},
		{strings.Repeat("m", 120), strings.Repeat("m", 100)},
		{"https://internal.corp/v1/models/x", ""},
		{"user@example.com", ""},
		{"alice.smith@corp.internal.io", ""},
		{"/etc/passwd", ""},
		{"../secret-model", ""},
		{"sk-secret-model", ""},
		{"my-sk-secret", ""},
		{"AIzaSecretModel", ""},
		{"phc_secretmodel", ""},
	}
	for _, tc := range modelCases {
		if got := SanitizeModel(tc.in); got != tc.want {
			t.Fatalf("SanitizeModel(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	// SanitizeErrorCode
	codeCases := []struct {
		in   string
		want string
	}{
		{"RESOURCE_EXHAUSTED", "RESOURCE_EXHAUSTED"},
		{"rate_limit_exceeded", "rate_limit_exceeded"},
		{"http_503", "http_503"},
		{"grpc:14-unavailable", "grpc:14-unavailable"},
		{"upstream returned 500 internal error for prompt hello", ""},
		{"https://secret.internal/v1", ""},
		{"sk-1234567890", ""},
		{"AIza1234567890", ""},
		{"path/with/slash", ""},
		{strings.Repeat("e", 65), ""},
	}
	for _, tc := range codeCases {
		if got := SanitizeErrorCode(tc.in); got != tc.want {
			t.Fatalf("SanitizeErrorCode(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	// ClassifyLLMError across all categories without leaking raw error prose.
	errCases := []struct {
		name       string
		ctxErr     error
		err        error
		rawStatus  int
		wantCat    string
		wantCode   string
		wantStatus int
	}{
		{"429 resource exhausted", nil, fmt.Errorf("HTTP 429: RESOURCE_EXHAUSTED for key sk-secret https://internal.corp"), 429, ErrorCategoryRateLimit429, "RESOURCE_EXHAUSTED", 429},
		{"quota exceeded", nil, fmt.Errorf("insufficient_quota: billing limit reached"), 429, ErrorCategoryQuotaExceeded, "insufficient_quota", 429},
		{"401 auth", nil, fmt.Errorf("HTTP 401: invalid_api_key sk-secret"), 401, ErrorCategoryAuthError, "invalid_api_key", 401},
		{"403 permission", nil, fmt.Errorf("HTTP 403: PERMISSION_DENIED on project foo"), 403, ErrorCategoryAuthError, "permission_denied", 403},
		{"timeout deadline", context.DeadlineExceeded, fmt.Errorf("Post https://api.example.com: context deadline exceeded"), 502, ErrorCategoryTimeout, "deadline_exceeded", 504},
		{"upstream 503", nil, fmt.Errorf("HTTP 503: Service Unavailable upstream overloaded"), 503, ErrorCategoryUpstream5xx, "overloaded", 503},
		{"upstream 500", nil, fmt.Errorf("HTTP 500: internal server error"), 500, ErrorCategoryUpstream5xx, "http_500", 500},
		{"bad request context length", nil, fmt.Errorf("HTTP 400: prompt exceeds the maximum context_length"), 400, ErrorCategoryBadRequest4xx, "context_length_exceeded", 400},
		{"network dial", nil, fmt.Errorf("dial tcp 10.0.0.1:443: connection refused"), 502, ErrorCategoryNetworkError, "connection_refused", 502},
		{"protocol json", nil, fmt.Errorf("failed to decode upstream response: invalid json"), 502, ErrorCategoryProtocolError, "protocol_error", 502},
		{"no provider", nil, fmt.Errorf("no active provider in [] supports model [gpt-5]"), 502, ErrorCategoryNoProvider, "no_provider_available", 503},
		{"canceled", context.Canceled, context.Canceled, 502, ErrorCategoryCanceled, "context_canceled", 0},
		{"unknown", nil, fmt.Errorf("unexpected failure without code"), 0, ErrorCategoryUnknown, "unknown", 0},
	}
	for _, tc := range errCases {
		t.Run(tc.name, func(t *testing.T) {
			cat, code, st := ClassifyLLMError(tc.ctxErr, tc.err, tc.rawStatus)
			if cat != tc.wantCat || code != tc.wantCode || st != tc.wantStatus {
				t.Fatalf("ClassifyLLMError = (%q, %q, %d), want (%q, %q, %d)", cat, code, st, tc.wantCat, tc.wantCode, tc.wantStatus)
			}
			if SanitizeErrorCode(code) != code {
				t.Fatalf("classified error_code %q failed SanitizeErrorCode", code)
			}
		})
	}

	// SanitizeProperties clamping bounds
	clamped := SanitizeProperties(EventLLMRequest, map[string]interface{}{
		"status_code":    999,
		"input_tokens":   200000000,
		"output_tokens":  -5,
		"cached_tokens":  500,
		"total_tokens":   500000000,
		"duration_ms":    int64(999999999),
		"ttft_ms":        int64(-10),
		"request_count":  200000000,
		"success_count":  -3,
		"error_count":    42,
		"stream_count":   7,
		"failover_count": 2,
		"window_seconds": 999999,
		"protocol":       "custom_proto",
		"provider_name":  "sk-secret-provider",
		"model":          "https://evil.internal/v1",
		"error_code":     "raw error prose with spaces",
		"prompt":         "secret prompt",
	})
	if clamped["status_code"] != 599 ||
		clamped["input_tokens"] != 100000000 ||
		clamped["output_tokens"] != 0 ||
		clamped["cached_tokens"] != 500 ||
		clamped["total_tokens"] != 200000000 ||
		clamped["duration_ms"] != 86400000 ||
		clamped["ttft_ms"] != 0 ||
		clamped["request_count"] != 100000000 ||
		clamped["success_count"] != 0 ||
		clamped["error_count"] != 42 ||
		clamped["stream_count"] != 7 ||
		clamped["failover_count"] != 2 ||
		clamped["window_seconds"] != 86400 ||
		clamped["protocol"] != ProtocolUnknown {
		t.Fatalf("unexpected clamped properties: %+v", clamped)
	}
	for _, stripped := range []string{"provider_name", "model", "error_code", "prompt"} {
		if _, ok := clamped[stripped]; ok {
			t.Fatalf("expected %q to be stripped, got %+v", stripped, clamped)
		}
	}

	// Aggregate count/window keys must be stripped on non-LLM events.
	nonLLM := SanitizeProperties(EventHeartbeat, map[string]interface{}{
		"app_mode":       "desktop",
		"request_count":  10,
		"success_count":  9,
		"error_count":    1,
		"stream_count":   5,
		"failover_count": 1,
		"window_seconds": 3600,
	})
	if len(nonLLM) != 1 || nonLLM["app_mode"] != "desktop" {
		t.Fatalf("expected aggregate LLM keys stripped from heartbeat, got %+v", nonLLM)
	}
}

func TestTrackLLMRequestSuccessErrorAndNonBlockingQueue(t *testing.T) {
	clearTelemetryEnv(t)
	srv, _, _, ch := newMockCollector(t)

	c := New(Options{
		DB:             openTestDB(t),
		Endpoint:       srv.URL,
		Version:        "0.2.0",
		AppMode:        "desktop",
		OSVersion:      "15.2",
		StartupDelay:   10 * time.Second,
		LLMFlushPeriod: 1 * time.Hour,
		SnapshotFn: func() Snapshot {
			return Snapshot{AppMode: "desktop", Version: "0.2.0", OSVersion: "15.2", Locale: "zh", ConfigEnabled: true}
		},
	})
	c.Start(context.Background())
	defer c.Close()

	// 1. Successful request is buffered in memory (no immediate HTTP call) and emits ONLY lapwing_llm_request on flush.
	c.TrackLLMRequest(LLMRequestEvent{
		ProviderName: "Google AI Studio",
		ProviderType: "google_ai_studio",
		Model:        "gemini-2.5-pro",
		Protocol:     ProtocolOpenAIChat,
		IsStream:     true,
		Success:      true,
		StatusCode:   200,
		InputTokens:  1200,
		OutputTokens: 450,
		CachedTokens: 800,
		DurationMs:   2340,
		TTFTMs:       420,
		FailoverUsed: false,
	})
	select {
	case early := <-ch:
		t.Fatalf("expected LLM request to aggregate locally before flush, got immediate event: %s", early.Payload.Event)
	case <-time.After(40 * time.Millisecond):
	}

	c.FlushLLM()
	evs1 := waitForEventCount(t, ch, 1, 2*time.Second)
	if evs1[0].Payload.Event != EventLLMRequest {
		t.Fatalf("expected lapwing_llm_request, got %s", evs1[0].Payload.Event)
	}
	p1 := evs1[0].Payload.Properties
	if p1["provider_name"] != "Google AI Studio" ||
		p1["provider_type"] != "google_ai_studio" ||
		p1["model"] != "gemini-2.5-pro" ||
		p1["protocol"] != "openai_chat" ||
		p1["request_count"] != float64(1) ||
		p1["success_count"] != float64(1) ||
		p1["error_count"] != float64(0) ||
		p1["stream_count"] != float64(1) ||
		p1["failover_count"] != float64(0) ||
		p1["is_stream"] != true ||
		p1["success"] != true ||
		p1["status_code"] != float64(200) ||
		p1["input_tokens"] != float64(1200) ||
		p1["output_tokens"] != float64(450) ||
		p1["cached_tokens"] != float64(800) ||
		p1["total_tokens"] != float64(1650) ||
		p1["duration_ms"] != float64(2340) ||
		p1["ttft_ms"] != float64(420) ||
		p1["failover_used"] != false ||
		p1["os_version"] != "15.2" {
		t.Fatalf("unexpected success LLM event props: %+v", p1)
	}
	if ws, _ := p1["window_seconds"].(float64); ws < 1 {
		t.Fatalf("expected window_seconds >= 1, got %v", p1["window_seconds"])
	}
	select {
	case extra := <-ch:
		t.Fatalf("unexpected extra event after successful LLM request: %s", extra.Payload.Event)
	case <-time.After(60 * time.Millisecond):
	}

	// 2. Failed request emits BOTH lapwing_llm_request AND lapwing_llm_error on flush.
	c.TrackLLMRequest(LLMRequestEvent{
		ProviderName:  "Google AI Studio",
		ProviderType:  "google_ai_studio",
		Model:         "gemini-2.5-pro",
		Protocol:      ProtocolOpenAIChat,
		IsStream:      true,
		Success:       false,
		StatusCode:    429,
		DurationMs:    310,
		ErrorCategory: ErrorCategoryRateLimit429,
		ErrorCode:     "RESOURCE_EXHAUSTED",
		FailoverUsed:  true,
	})
	c.FlushLLM()
	evs2 := waitForEventCount(t, ch, 2, 2*time.Second)
	if evs2[0].Payload.Event != EventLLMRequest || evs2[1].Payload.Event != EventLLMError {
		t.Fatalf("expected [lapwing_llm_request, lapwing_llm_error], got [%s, %s]", evs2[0].Payload.Event, evs2[1].Payload.Event)
	}
	reqProps := evs2[0].Payload.Properties
	if reqProps["request_count"] != float64(1) ||
		reqProps["success_count"] != float64(0) ||
		reqProps["error_count"] != float64(1) ||
		reqProps["failover_count"] != float64(1) ||
		reqProps["status_code"] != float64(429) ||
		reqProps["success"] != false {
		t.Fatalf("unexpected failed lapwing_llm_request props: %+v", reqProps)
	}
	errProps := evs2[1].Payload.Properties
	if errProps["success"] != false ||
		errProps["status_code"] != float64(429) ||
		errProps["error_category"] != "rate_limit_429" ||
		errProps["error_code"] != "RESOURCE_EXHAUSTED" ||
		errProps["error_count"] != float64(1) ||
		errProps["failover_count"] != float64(1) ||
		errProps["failover_used"] != true ||
		errProps["is_stream"] != true ||
		errProps["os_version"] != "15.2" {
		t.Fatalf("unexpected lapwing_llm_error props: %+v", errProps)
	}
	if ws, _ := errProps["window_seconds"].(float64); ws < 1 {
		t.Fatalf("expected error window_seconds >= 1, got %v", errProps["window_seconds"])
	}

	// 3. Non-blocking O(1) aggregation handles bursts cleanly on an unstarted client without blocking.
	unstarted := New(Options{
		DB:       openTestDB(t),
		Endpoint: srv.URL,
		Version:  "0.2.0",
		SnapshotFn: func() Snapshot {
			return Snapshot{Version: "0.2.0", ConfigEnabled: true}
		},
	})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < eventQueueCapacity*4; i++ {
			unstarted.TrackLLMRequest(LLMRequestEvent{
				ProviderName: "test",
				ProviderType: "openai_compatible",
				Model:        "gpt-4.1",
				Protocol:     ProtocolOpenAIChat,
				Success:      true,
				StatusCode:   200,
			})
		}
	}()
	select {
	case <-done:
	case <-time.After(1 * time.Second):
		t.Fatal("TrackLLMRequest blocked on burst recording")
	}
}

func TestLLMAggregationUsageMixedStatusAndErrorDedup(t *testing.T) {
	clearTelemetryEnv(t)
	srv, _, _, ch := newMockCollector(t)

	var clockMu sync.Mutex
	curTime := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	nowFn := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return curTime
	}
	advance := func(d time.Duration) {
		clockMu.Lock()
		curTime = curTime.Add(d)
		clockMu.Unlock()
	}

	c := New(Options{
		DB:             openTestDB(t),
		Endpoint:       srv.URL,
		Version:        "0.2.0",
		AppMode:        "desktop",
		OSVersion:      "15.2",
		StartupDelay:   10 * time.Second,
		LLMFlushPeriod: 1 * time.Hour,
		Now:            nowFn,
		SnapshotFn: func() Snapshot {
			return Snapshot{AppMode: "desktop", Version: "0.2.0", OSVersion: "15.2", Locale: "zh", ConfigEnabled: true}
		},
	})
	defer c.Close()

	// Bucket 1: Google AI Studio / gemini-2.5-pro / openai_chat (2 streaming 200s + 1 non-streaming 429 failover).
	c.TrackLLMRequest(LLMRequestEvent{
		ProviderName: "Google AI Studio",
		ProviderType: "google_ai_studio",
		Model:        "gemini-2.5-pro",
		Protocol:     ProtocolOpenAIChat,
		IsStream:     true,
		Success:      true,
		StatusCode:   200,
		InputTokens:  100,
		OutputTokens: 50,
		CachedTokens: 20,
		DurationMs:   1000,
		TTFTMs:       200,
	})
	advance(10 * time.Second)
	c.TrackLLMRequest(LLMRequestEvent{
		ProviderName: "Google AI Studio",
		ProviderType: "google_ai_studio",
		Model:        "gemini-2.5-pro",
		Protocol:     ProtocolOpenAIChat,
		IsStream:     true,
		Success:      true,
		StatusCode:   200,
		InputTokens:  200,
		OutputTokens: 100,
		CachedTokens: 30,
		DurationMs:   2000,
		TTFTMs:       400,
	})
	advance(50 * time.Second)
	c.TrackLLMRequest(LLMRequestEvent{
		ProviderName:  "Google AI Studio",
		ProviderType:  "google_ai_studio",
		Model:         "gemini-2.5-pro",
		Protocol:      ProtocolOpenAIChat,
		IsStream:      false,
		Success:       false,
		StatusCode:    429,
		DurationMs:    3000,
		TTFTMs:        0,
		ErrorCategory: ErrorCategoryRateLimit429,
		ErrorCode:     "RESOURCE_EXHAUSTED",
		FailoverUsed:  true,
	})

	// Bucket 2: OpenRouter / gpt-4.1 / openai_responses (2 non-streaming 200s -> unmixed status_code=200, ttft_ms=0).
	c.TrackLLMRequest(LLMRequestEvent{
		ProviderName: "OpenRouter",
		ProviderType: "openai_compatible",
		Model:        "gpt-4.1",
		Protocol:     ProtocolOpenAIResponses,
		IsStream:     false,
		Success:      true,
		StatusCode:   200,
		InputTokens:  40,
		OutputTokens: 10,
		DurationMs:   100,
	})
	c.TrackLLMRequest(LLMRequestEvent{
		ProviderName: "OpenRouter",
		ProviderType: "openai_compatible",
		Model:        "gpt-4.1",
		Protocol:     ProtocolOpenAIResponses,
		IsStream:     false,
		Success:      true,
		StatusCode:   200,
		InputTokens:  60,
		OutputTokens: 20,
		DurationMs:   201,
	})

	// Bucket 3: 3 identical 429 errors on primary-429 -> 1 usage event + 1 deduplicated error event (error_count=3).
	for i := 0; i < 3; i++ {
		c.TrackLLMRequest(LLMRequestEvent{
			ProviderName:  "primary-429",
			ProviderType:  "openai_compatible",
			Model:         "gpt-4.1",
			Protocol:      ProtocolOpenAIChat,
			IsStream:      i == 0,
			Success:       false,
			StatusCode:    429,
			DurationMs:    int64(100 * (i + 1)), // 100, 200, 300 -> avg 200
			ErrorCategory: ErrorCategoryRateLimit429,
			ErrorCode:     "RESOURCE_EXHAUSTED",
			FailoverUsed:  i == 2,
		})
	}

	// Advance to 1 hour after the first request and flush.
	advance(3540 * time.Second)
	c.FlushLLM()

	// Expect 3 lapwing_llm_request + 2 lapwing_llm_error = 5 events total.
	evs := waitForEventCount(t, ch, 5, 2*time.Second)
	select {
	case extra := <-ch:
		t.Fatalf("unexpected extra event after flush: %s", extra.Payload.Event)
	case <-time.After(50 * time.Millisecond):
	}

	usageByProv := make(map[string]map[string]interface{})
	errByProv := make(map[string]map[string]interface{})
	for _, rec := range evs {
		prov, _ := rec.Payload.Properties["provider_name"].(string)
		switch rec.Payload.Event {
		case EventLLMRequest:
			usageByProv[prov] = rec.Payload.Properties
		case EventLLMError:
			errByProv[prov] = rec.Payload.Properties
		default:
			t.Fatalf("unexpected event type %q", rec.Payload.Event)
		}
	}

	if len(usageByProv) != 3 || len(errByProv) != 2 {
		t.Fatalf("expected 3 usage + 2 error events, got %d usage + %d error", len(usageByProv), len(errByProv))
	}

	// Verify Bucket 1 (mixed status_code omitted; duration_ms averages successful requests (1000+2000)/2=1500
	// so failed requests don't skew usage latency relative to ttft_ms=(200+400)/2=300).
	g := usageByProv["Google AI Studio"]
	if g["request_count"] != float64(3) ||
		g["success_count"] != float64(2) ||
		g["error_count"] != float64(1) ||
		g["stream_count"] != float64(2) ||
		g["failover_count"] != float64(1) ||
		g["input_tokens"] != float64(300) ||
		g["output_tokens"] != float64(150) ||
		g["cached_tokens"] != float64(50) ||
		g["total_tokens"] != float64(450) ||
		g["duration_ms"] != float64(1500) ||
		g["ttft_ms"] != float64(300) ||
		g["is_stream"] != true ||
		g["success"] != false ||
		g["failover_used"] != true ||
		g["window_seconds"] != float64(3600) {
		t.Fatalf("unexpected aggregated Google AI Studio usage props: %+v", g)
	}
	if _, hasStatus := g["status_code"]; hasStatus {
		t.Fatalf("expected mixed status_code to be omitted from aggregated usage bucket, got %v", g["status_code"])
	}

	// Verify Bucket 2 (unmixed 200 keeps status_code=200, rounded avg duration (100+201)/2 = 151).
	or := usageByProv["OpenRouter"]
	if or["request_count"] != float64(2) ||
		or["success_count"] != float64(2) ||
		or["error_count"] != float64(0) ||
		or["status_code"] != float64(200) ||
		or["duration_ms"] != float64(151) ||
		or["ttft_ms"] != float64(0) ||
		or["is_stream"] != false ||
		or["success"] != true ||
		or["total_tokens"] != float64(130) {
		t.Fatalf("unexpected aggregated OpenRouter usage props: %+v", or)
	}

	// Verify Bucket 3 error dedup (3 identical 429s -> 1 event with error_count=3).
	pErr := errByProv["primary-429"]
	if pErr["error_count"] != float64(3) ||
		pErr["failover_count"] != float64(1) ||
		pErr["failover_used"] != true ||
		pErr["is_stream"] != true ||
		pErr["success"] != false ||
		pErr["status_code"] != float64(429) ||
		pErr["error_category"] != ErrorCategoryRateLimit429 ||
		pErr["error_code"] != "RESOURCE_EXHAUSTED" ||
		pErr["duration_ms"] != float64(200) ||
		pErr["window_seconds"] != float64(3540) {
		t.Fatalf("unexpected deduplicated primary-429 error props: %+v", pErr)
	}
}

func TestLLMAggregationZeroTrafficSilenceAndPeriodicFlush(t *testing.T) {
	clearTelemetryEnv(t)
	srv, events, mu, ch := newMockCollector(t)
	countEvents := func() int {
		mu.Lock()
		defer mu.Unlock()
		return len(*events)
	}

	c := New(Options{
		DB:             openTestDB(t),
		Endpoint:       srv.URL,
		Version:        "0.2.0",
		AppMode:        "cli",
		StartupDelay:   10 * time.Second,
		LLMFlushPeriod: 30 * time.Millisecond,
		SnapshotFn: func() Snapshot {
			return Snapshot{AppMode: "cli", Version: "0.2.0", Locale: "en", ConfigEnabled: true}
		},
	})
	c.Start(context.Background())
	defer c.Close()

	// Zero traffic -> neither periodic ticks nor explicit FlushLLM should emit anything.
	time.Sleep(85 * time.Millisecond)
	c.FlushLLM()
	if got := countEvents(); got != 0 {
		t.Fatalf("expected 0 events with zero LLM traffic, got %d", got)
	}

	// Record 2 requests -> automatic periodic tick must flush exactly 1 aggregated event.
	for i := 0; i < 2; i++ {
		c.TrackLLMRequest(LLMRequestEvent{
			ProviderName: "OpenAI",
			ProviderType: "openai_compatible",
			Model:        "gpt-4.1",
			Protocol:     ProtocolOpenAIChat,
			Success:      true,
			StatusCode:   200,
			InputTokens:  50,
			OutputTokens: 25,
			DurationMs:   400,
		})
	}
	evs := waitForEventCount(t, ch, 1, 2*time.Second)
	if evs[0].Payload.Event != EventLLMRequest || evs[0].Payload.Properties["request_count"] != float64(2) {
		t.Fatalf("expected periodic flush with request_count=2, got %+v", evs[0].Payload)
	}

	// Subsequent empty ticks must remain completely silent.
	time.Sleep(85 * time.Millisecond)
	if got := countEvents(); got != 1 {
		t.Fatalf("expected no further events after bucket drained, got total %d", got)
	}
}

func TestLLMAggregationHardCap64BucketsAndConcurrency(t *testing.T) {
	clearTelemetryEnv(t)

	t.Run("single_provider_100_models_capped_at_64", func(t *testing.T) {
		srv, _, _, ch := newMockCollector(t)
		c := New(Options{
			DB:             openTestDB(t),
			Endpoint:       srv.URL,
			Version:        "0.2.0",
			LLMFlushPeriod: 1 * time.Hour,
			SnapshotFn: func() Snapshot {
				return Snapshot{Version: "0.2.0", ConfigEnabled: true}
			},
		})
		defer c.Close()

		for i := 0; i < 100; i++ {
			c.TrackLLMRequest(LLMRequestEvent{
				ProviderName:  "Google AI Studio",
				ProviderType:  "google_ai_studio",
				Model:         fmt.Sprintf("model-%03d", i),
				Protocol:      ProtocolOpenAIChat,
				Success:       false,
				StatusCode:    429,
				DurationMs:    100,
				ErrorCategory: ErrorCategoryRateLimit429,
				ErrorCode:     fmt.Sprintf("ERR_%03d", i),
			})
		}
		c.FlushLLM()

		// 64 usage buckets + 64 error buckets = 128 events max.
		evs := waitForEventCount(t, ch, 128, 5*time.Second)
		select {
		case extra := <-ch:
			t.Fatalf("exceeded 64-bucket cap! extra event: %s", extra.Payload.Event)
		case <-time.After(50 * time.Millisecond):
		}

		var usageCount, errCount, totalReqSum, totalErrSum int
		var sawUsageOther, sawErrOther bool
		for _, rec := range evs {
			p := rec.Payload.Properties
			switch rec.Payload.Event {
			case EventLLMRequest:
				usageCount++
				rc := int(p["request_count"].(float64))
				totalReqSum += rc
				if p["model"] == "other" {
					sawUsageOther = true
					if p["provider_name"] != "Google AI Studio" || rc != 37 {
						t.Fatalf("unexpected single-provider overflow usage bucket: %+v", p)
					}
				}
			case EventLLMError:
				errCount++
				ec := int(p["error_count"].(float64))
				totalErrSum += ec
				if p["model"] == "other" && p["error_code"] == "OTHER" {
					sawErrOther = true
					if ec != 37 {
						t.Fatalf("unexpected single-provider overflow error bucket: %+v", p)
					}
				}
			}
		}
		if usageCount != maxLLMAggregateBuckets || errCount != maxLLMAggregateBuckets {
			t.Fatalf("expected 64/64 capped buckets, got usage=%d error=%d", usageCount, errCount)
		}
		if totalReqSum != 100 || totalErrSum != 100 {
			t.Fatalf("expected 100/100 preserved request/error sums, got req=%d err=%d", totalReqSum, totalErrSum)
		}
		if !sawUsageOther || !sawErrOther {
			t.Fatalf("expected overflow buckets with model=other (usage=%v error=%v)", sawUsageOther, sawErrOther)
		}
	})

	t.Run("multi_provider_100_keys_capped_at_64", func(t *testing.T) {
		srv, _, _, ch := newMockCollector(t)
		c := New(Options{
			DB:             openTestDB(t),
			Endpoint:       srv.URL,
			Version:        "0.2.0",
			LLMFlushPeriod: 1 * time.Hour,
			SnapshotFn: func() Snapshot {
				return Snapshot{Version: "0.2.0", ConfigEnabled: true}
			},
		})
		defer c.Close()

		for i := 0; i < 100; i++ {
			c.TrackLLMRequest(LLMRequestEvent{
				ProviderName:  fmt.Sprintf("prov-%03d", i),
				ProviderType:  "openai_compatible",
				Model:         fmt.Sprintf("m-%03d", i),
				Protocol:      ProtocolOpenAIChat,
				Success:       false,
				StatusCode:    503,
				DurationMs:    250,
				ErrorCategory: ErrorCategoryUpstream5xx,
				ErrorCode:     fmt.Sprintf("CODE_%03d", i),
			})
		}
		c.FlushLLM()

		evs := waitForEventCount(t, ch, 128, 5*time.Second)
		var usageCount, errCount, totalReqSum, totalErrSum int
		var sawGlobalUsageOther, sawGlobalErrOther bool
		for _, rec := range evs {
			p := rec.Payload.Properties
			switch rec.Payload.Event {
			case EventLLMRequest:
				usageCount++
				rc := int(p["request_count"].(float64))
				totalReqSum += rc
				if p["model"] == "other" && rc == 37 {
					sawGlobalUsageOther = true
					if p["agent"] != "unknown" {
						t.Fatalf("expected global usage overflow bucket to carry agent=unknown, got %+v", p)
					}
				}
			case EventLLMError:
				errCount++
				ec := int(p["error_count"].(float64))
				totalErrSum += ec
				if p["model"] == "other" && p["error_code"] == "OTHER" && ec == 37 {
					sawGlobalErrOther = true
					if p["agent"] != "unknown" {
						t.Fatalf("expected global error overflow bucket to carry agent=unknown, got %+v", p)
					}
				}
			}
		}
		if usageCount != maxLLMAggregateBuckets || errCount != maxLLMAggregateBuckets {
			t.Fatalf("expected 64/64 capped buckets across providers, got usage=%d error=%d", usageCount, errCount)
		}
		if totalReqSum != 100 || totalErrSum != 100 {
			t.Fatalf("expected 100/100 preserved sums across providers, got req=%d err=%d", totalReqSum, totalErrSum)
		}
		if !sawGlobalUsageOther || !sawGlobalErrOther {
			t.Fatalf("expected global overflow bucket with 37 folded items (usage=%v error=%v)", sawGlobalUsageOther, sawGlobalErrOther)
		}
	})

	t.Run("concurrent_record_and_flush_race_free", func(t *testing.T) {
		srv, _, _, ch := newMockCollector(t)
		c := New(Options{
			DB:             openTestDB(t),
			Endpoint:       srv.URL,
			Version:        "0.2.0",
			LLMFlushPeriod: 1 * time.Hour,
			SnapshotFn: func() Snapshot {
				return Snapshot{Version: "0.2.0", ConfigEnabled: true}
			},
		})
		defer c.Close()

		var wg sync.WaitGroup
		const workers = 8
		const perWorker = 50
		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				for i := 0; i < perWorker; i++ {
					c.TrackLLMRequest(LLMRequestEvent{
						ProviderName: "concurrent-prov",
						ProviderType: "openai_compatible",
						Model:        fmt.Sprintf("m-%d", i%5),
						Protocol:     ProtocolOpenAIChat,
						Success:      true,
						StatusCode:   200,
						InputTokens:  10,
						OutputTokens: 5,
						DurationMs:   50,
					})
					if i%25 == 0 {
						c.FlushLLM()
					}
				}
			}(w)
		}
		wg.Wait()
		c.FlushLLM()

		total := 0
		drainDeadline := time.NewTimer(500 * time.Millisecond)
		defer drainDeadline.Stop()
		for {
			select {
			case rec := <-ch:
				if rec.Payload.Event == EventLLMRequest {
					total += int(rec.Payload.Properties["request_count"].(float64))
					if total == workers*perWorker {
						return
					}
				}
			case <-drainDeadline.C:
				t.Fatalf("expected %d total concurrent requests, got %d", workers*perWorker, total)
			}
		}
	})
}

func TestLLMAggregationGracefulCloseFlushOptOutAndOfflineTimeout(t *testing.T) {
	clearTelemetryEnv(t)

	t.Run("close_flushes_pending_buckets", func(t *testing.T) {
		srv, _, _, ch := newMockCollector(t)
		c := New(Options{
			DB:             openTestDB(t),
			Endpoint:       srv.URL,
			Version:        "0.2.0",
			AppMode:        "desktop",
			StartupDelay:   10 * time.Second,
			LLMFlushPeriod: 1 * time.Hour,
			SnapshotFn: func() Snapshot {
				return Snapshot{AppMode: "desktop", Version: "0.2.0", Locale: "en", ConfigEnabled: true}
			},
		})
		c.Start(context.Background())

		c.TrackLLMRequest(LLMRequestEvent{
			ProviderName: "Google AI Studio",
			ProviderType: "google_ai_studio",
			Model:        "gemini-2.5-flash",
			Protocol:     ProtocolGeminiNative,
			Success:      true,
			StatusCode:   200,
			InputTokens:  100,
			OutputTokens: 40,
			DurationMs:   300,
		})
		c.TrackLLMRequest(LLMRequestEvent{
			ProviderName:  "Google AI Studio",
			ProviderType:  "google_ai_studio",
			Model:         "gemini-2.5-flash",
			Protocol:      ProtocolGeminiNative,
			Success:       false,
			StatusCode:    503,
			DurationMs:    500,
			ErrorCategory: ErrorCategoryUpstream5xx,
			ErrorCode:     "overloaded",
		})

		// Close must flush pending buckets synchronously before returning.
		c.Close()
		c.Close() // Idempotent second Close must not duplicate flush.

		evs := waitForEventCount(t, ch, 2, 1*time.Second)
		if evs[0].Payload.Event != EventLLMRequest || evs[0].Payload.Properties["request_count"] != float64(2) {
			t.Fatalf("expected flushed lapwing_llm_request(request_count=2) on Close, got %+v", evs[0].Payload)
		}
		if evs[1].Payload.Event != EventLLMError || evs[1].Payload.Properties["error_count"] != float64(1) {
			t.Fatalf("expected flushed lapwing_llm_error(error_count=1) on Close, got %+v", evs[1].Payload)
		}
		select {
		case extra := <-ch:
			t.Fatalf("unexpected duplicate flush on second Close(): %s", extra.Payload.Event)
		case <-time.After(50 * time.Millisecond):
		}
	})

	t.Run("opt_out_mid_window_drops_pending_buckets_on_close", func(t *testing.T) {
		srv, events, mu, _ := newMockCollector(t)
		var enabled atomic.Bool
		enabled.Store(true)
		c := New(Options{
			DB:             openTestDB(t),
			Endpoint:       srv.URL,
			Version:        "0.2.0",
			StartupDelay:   10 * time.Second,
			LLMFlushPeriod: 1 * time.Hour,
			SnapshotFn: func() Snapshot {
				return Snapshot{Version: "0.2.0", ConfigEnabled: enabled.Load()}
			},
		})
		c.Start(context.Background())

		c.TrackLLMRequest(LLMRequestEvent{
			ProviderName: "OpenAI",
			ProviderType: "openai_compatible",
			Model:        "gpt-4.1",
			Protocol:     ProtocolOpenAIChat,
			Success:      true,
			StatusCode:   200,
		})
		// User disables telemetry before flush/Close -> pending buckets must be discarded silently.
		enabled.Store(false)
		c.Close()

		mu.Lock()
		got := len(*events)
		mu.Unlock()
		if got != 0 {
			t.Fatalf("expected 0 events when user opted out before Close flush, got %d", got)
		}
	})

	t.Run("offline_hanging_endpoint_bounded_by_shutdown_timeout", func(t *testing.T) {
		db := openTestDB(t)
		releaseServer := make(chan struct{})
		hangingSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			select {
			case <-r.Context().Done():
			case <-releaseServer:
			}
		}))
		var releaseOnce sync.Once
		release := func() { releaseOnce.Do(func() { close(releaseServer) }) }
		defer func() {
			release()
			hangingSrv.Close()
		}()

		tr := &http.Transport{DisableKeepAlives: true}
		defer tr.CloseIdleConnections()

		time.Sleep(20 * time.Millisecond)
		before := runtime.NumGoroutine()

		c := New(Options{
			DB:                   db,
			HTTPClient:           &http.Client{Transport: tr},
			Endpoint:             hangingSrv.URL,
			Version:              "0.2.0",
			StartupDelay:         10 * time.Second,
			LLMFlushPeriod:       1 * time.Hour,
			HTTPTimeout:          5 * time.Second,
			ShutdownFlushTimeout: 120 * time.Millisecond,
			SnapshotFn: func() Snapshot {
				return Snapshot{Version: "0.2.0", ConfigEnabled: true}
			},
		})
		c.Start(context.Background())

		c.TrackLLMRequest(LLMRequestEvent{
			ProviderName: "OpenAI",
			ProviderType: "openai_compatible",
			Model:        "gpt-4.1",
			Protocol:     ProtocolOpenAIChat,
			Success:      true,
			StatusCode:   200,
		})

		startClose := time.Now()
		c.Close()
		elapsed := time.Since(startClose)
		if elapsed > 1*time.Second {
			t.Fatalf("Close() took %v; expected bounded shutdown flush near 120ms", elapsed)
		}
		release()
		tr.CloseIdleConnections()

		deadline := time.Now().Add(1 * time.Second)
		for time.Now().Before(deadline) {
			if runtime.NumGoroutine() <= before {
				return
			}
			time.Sleep(15 * time.Millisecond)
		}
		t.Fatalf("possible goroutine leak after bounded Close flush: before=%d after=%d", before, runtime.NumGoroutine())
	})
}

func TestInstallIDCachedInMemoryAndShouldRecordFastGuard(t *testing.T) {
	clearTelemetryEnv(t)
	db := openTestDB(t)

	c := New(Options{
		DB:       db,
		Endpoint: "https://telemetry.freellm.net",
		Version:  "0.2.0",
	})

	if c.ShouldRecord(false, "0.2.0") {
		t.Fatal("ShouldRecord must return false when configEnabled is false")
	}
	if c.ShouldRecord(true, "0.2.0-dev") {
		t.Fatal("ShouldRecord must return false on dev build")
	}
	if !c.ShouldRecord(true, "0.2.0") {
		t.Fatal("ShouldRecord must return true on active release build with valid endpoint")
	}

	id1, err := c.InstallID()
	if err != nil || !IsValidUUID(id1) {
		t.Fatalf("InstallID failed: %q (%v)", id1, err)
	}

	// Mutate SQLite out-of-band; cached hot-path InstallID must return id1 without hitting SQLite.
	otherUUID := "11111111-2222-4333-8444-555555555555"
	if _, err := db.Exec(`UPDATE gateway_secrets SET value = ? WHERE key = 'telemetry_install_id'`, otherUUID); err != nil {
		t.Fatalf("update sqlite directly: %v", err)
	}
	cachedID, err := c.InstallID()
	if err != nil || cachedID != id1 {
		t.Fatalf("expected cached in-memory install_id %q without DB query, got %q (%v)", id1, cachedID, err)
	}

	// AttachDB invalidates the in-memory cache so the DB value is re-read once.
	c.AttachDB(db)
	reloadedID, err := c.InstallID()
	if err != nil || reloadedID != otherUUID {
		t.Fatalf("expected AttachDB to invalidate cache and load %q, got %q (%v)", otherUUID, reloadedID, err)
	}

	// ResetInstallID updates both DB and in-memory cache.
	resetID, err := c.ResetInstallID()
	if err != nil || !IsValidUUID(resetID) || resetID == otherUUID {
		t.Fatalf("ResetInstallID failed: got %q (%v)", resetID, err)
	}
	if afterReset, _ := c.InstallID(); afterReset != resetID {
		t.Fatalf("expected cached reset id %q, got %q", resetID, afterReset)
	}

	// Close causes ShouldRecord to return false immediately.
	c.Close()
	if c.ShouldRecord(true, "0.2.0") {
		t.Fatal("ShouldRecord must return false after Close()")
	}
}

func TestCloudFunnelTelemetryActionsAndSnapshotFields(t *testing.T) {
	clearTelemetryEnv(t)
	srv, _, _, ch := newMockCollector(t)

	c := New(Options{
		DB:           openTestDB(t),
		Endpoint:     srv.URL,
		Version:      "0.2.0",
		AppMode:      "desktop",
		OSVersion:    "15.2",
		StartupDelay: 10 * time.Second,
		SnapshotFn: func() Snapshot {
			return Snapshot{
				AppMode: "desktop",
				Version: "0.2.0",
				Locale:  "zh",
				ProviderSources: map[string]int{
					"manual":           2,
					"freellm_vault":    1,
					"freellm_curated":  3,
					"imported":         1,
					"secret_user_src":  9,
					"user@example.com": 4,
				},
				CloudLoggedIn:       true,
				CloudIsPro:          true,
				CloudAutoSync:       true,
				CloudCatalogClaimed: true,
				ConfigEnabled:       true,
			}
		},
	})

	preview := c.Preview()
	props := preview.SamplePayload.Properties
	if props["cloud_logged_in"] != true ||
		props["cloud_is_pro"] != true ||
		props["cloud_auto_sync"] != true ||
		props["cloud_catalog_claimed"] != true {
		t.Fatalf("expected cloud posture booleans in preview: %+v", props)
	}
	psrc, ok := props["provider_sources"].(map[string]int)
	if !ok || len(psrc) != 4 || psrc["manual"] != 2 || psrc["freellm_vault"] != 1 || psrc["freellm_curated"] != 3 || psrc["imported"] != 1 {
		t.Fatalf("unexpected sanitized provider_sources: %+v", props["provider_sources"])
	}

	c.Start(context.Background())
	defer c.Close()

	validActions := []string{
		"login_started",
		"login_succeeded",
		"login_failed",
		"vault_import",
		"catalog_claim",
		"catalog_update",
		"sync",
		"pro_gate_hit",
		"deeplink_import",
		"logout",
	}
	c.TrackCloudSync("unknown_secret_action_sk-123")
	for _, a := range validActions {
		c.TrackCloudSync(a)
	}

	evs := waitForEventCount(t, ch, len(validActions), 2*time.Second)
	for i, want := range validActions {
		if evs[i].Payload.Event != EventCloudSync || evs[i].Payload.Properties["action"] != want {
			t.Fatalf("event %d: got (%s, %v), want (%s, %s)", i, evs[i].Payload.Event, evs[i].Payload.Properties["action"], EventCloudSync, want)
		}
	}
}

func TestLLMAggregatorTTFTNeverExceedsDuration(t *testing.T) {
	clearTelemetryEnv(t)
	srv, _, _, ch := newMockCollector(t)

	c := New(Options{
		DB:             openTestDB(t),
		Endpoint:       srv.URL,
		Version:        "0.2.0",
		AppMode:        "desktop",
		StartupDelay:   10 * time.Second,
		LLMFlushPeriod: 1 * time.Hour,
		SnapshotFn: func() Snapshot {
			return Snapshot{AppMode: "desktop", Version: "0.2.0", Locale: "en", ConfigEnabled: true}
		},
	})
	c.Start(context.Background())

	// Bucket 1: fast 10ms errors mixed with a slow streaming success (2000ms dur, 1500ms TTFT).
	// Previously avgDuration was (10+10+2000)/3 = 673ms while avgTTFT was 1500ms (ttft_ms > duration_ms!).
	for i := 0; i < 4; i++ {
		c.TrackLLMRequest(LLMRequestEvent{
			ProviderName:  "OpenRouter",
			ProviderType:  "openai_compatible",
			Model:         "stepfun/step-3.5-flash",
			Protocol:      ProtocolOpenAIChat,
			Success:       false,
			StatusCode:    429,
			ErrorCategory: ErrorCategoryRateLimit429,
			DurationMs:    10,
			TTFTMs:        999, // error TTFT must also be ignored
		})
	}
	c.TrackLLMRequest(LLMRequestEvent{
		ProviderName: "OpenRouter",
		ProviderType: "openai_compatible",
		Model:        "stepfun/step-3.5-flash",
		Protocol:     ProtocolOpenAIChat,
		IsStream:     true,
		Success:      true,
		StatusCode:   200,
		DurationMs:   2000,
		TTFTMs:       1500,
	})

	// Bucket 2: fast non-stream success (200ms, TTFT=0) mixed with slow streaming success (1600ms, TTFT=1500ms).
	// Avg success duration = 900ms, raw avg TTFT = 1500ms -> emitted ttft_ms must be clamped <= duration_ms.
	c.TrackLLMRequest(LLMRequestEvent{
		ProviderName: "OpenAI",
		ProviderType: "openai_compatible",
		Model:        "gpt-5-mini",
		Protocol:     ProtocolOpenAIChat,
		IsStream:     false,
		Success:      true,
		StatusCode:   200,
		DurationMs:   200,
		TTFTMs:       0,
	})
	c.TrackLLMRequest(LLMRequestEvent{
		ProviderName: "OpenAI",
		ProviderType: "openai_compatible",
		Model:        "gpt-5-mini",
		Protocol:     ProtocolOpenAIChat,
		IsStream:     true,
		Success:      true,
		StatusCode:   200,
		DurationMs:   1600,
		TTFTMs:       1500,
	})

	// Bucket 3: zero-duration success with spurious non-zero TTFT must emit ttft_ms=0 (never > duration_ms=0).
	c.TrackLLMRequest(LLMRequestEvent{
		ProviderName: "Local",
		ProviderType: "openai_compatible",
		Model:        "fast-local",
		Protocol:     ProtocolOpenAIChat,
		IsStream:     true,
		Success:      true,
		StatusCode:   200,
		DurationMs:   0,
		TTFTMs:       25,
	})

	// Close flushes 3 usage buckets + 1 error bucket (4 events).
	c.Close()
	evs := waitForEventCount(t, ch, 4, 2*time.Second)

	usageByModel := map[string]map[string]interface{}{}
	for _, ev := range evs {
		if ev.Payload.Event == EventLLMRequest {
			if m, ok := ev.Payload.Properties["model"].(string); ok {
				usageByModel[m] = ev.Payload.Properties
			}
		}
	}
	if len(usageByModel) != 3 {
		t.Fatalf("expected 3 usage events, got %d (%+v)", len(usageByModel), usageByModel)
	}

	b1 := usageByModel["stepfun/step-3.5-flash"]
	if dur, ttft := b1["duration_ms"].(float64), b1["ttft_ms"].(float64); dur != 2000 || ttft != 1500 || ttft > dur {
		t.Fatalf("bucket 1 expected duration_ms=2000 ttft_ms=1500, got dur=%v ttft=%v", dur, ttft)
	}

	b2 := usageByModel["gpt-5-mini"]
	if dur, ttft := b2["duration_ms"].(float64), b2["ttft_ms"].(float64); dur != 900 || ttft > dur || ttft != 900 {
		t.Fatalf("bucket 2 expected duration_ms=900 and ttft_ms clamped to 900, got dur=%v ttft=%v", dur, ttft)
	}

	b3 := usageByModel["fast-local"]
	if dur, ttft := b3["duration_ms"].(float64), b3["ttft_ms"].(float64); dur != 0 || ttft != 0 || ttft > dur {
		t.Fatalf("bucket 3 expected duration_ms=0 and ttft_ms=0, got dur=%v ttft=%v", dur, ttft)
	}
}

func TestTelemetryProxyFailureFallsBackToDirect(t *testing.T) {
	clearTelemetryEnv(t)
	srv, _, _, ch := newMockCollector(t)

	// Allocate and immediately close a local port to simulate a dead configured proxy (e.g. 127.0.0.1:7890 down).
	deadLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen dead port: %v", err)
	}
	deadAddr := deadLn.Addr().String()
	_ = deadLn.Close()

	deadProxyURL, _ := url.Parse("http://" + deadAddr)
	tr := &http.Transport{Proxy: http.ProxyURL(deadProxyURL)}
	defer tr.CloseIdleConnections()

	c := New(Options{
		DB:             openTestDB(t),
		HTTPClient:     &http.Client{Transport: tr},
		Endpoint:       srv.URL,
		Version:        "0.2.0",
		AppMode:        "desktop",
		StartupDelay:   10 * time.Second,
		LLMFlushPeriod: 1 * time.Hour,
		HTTPTimeout:    2 * time.Second,
		SnapshotFn: func() Snapshot {
			return Snapshot{AppMode: "desktop", Version: "0.2.0", Locale: "en", ConfigEnabled: true}
		},
	})
	c.Start(context.Background())

	c.TrackCloudSync("catalog_restore")
	c.Close()

	evs := waitForEventCount(t, ch, 1, 2*time.Second)
	if evs[0].Payload.Event != EventCloudSync || evs[0].Payload.Properties["action"] != "catalog_restore" {
		t.Fatalf("expected catalog_restore delivered via direct fallback, got %+v", evs[0].Payload)
	}
}

func TestTelemetryFlushLLMRequeuesFailedBucketsAndRetries(t *testing.T) {
	clearTelemetryEnv(t)
	var failFirst atomic.Bool
	failFirst.Store(true)

	var (
		mu       sync.Mutex
		received []EventPayload
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if failFirst.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		var p EventPayload
		if json.Unmarshal(body, &p) == nil {
			mu.Lock()
			received = append(received, p)
			mu.Unlock()
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	defer srv.Close()

	c := New(Options{
		DB:             openTestDB(t),
		Endpoint:       srv.URL,
		Version:        "0.2.0",
		AppMode:        "desktop",
		StartupDelay:   10 * time.Second,
		LLMFlushPeriod: 1 * time.Hour,
		SnapshotFn: func() Snapshot {
			return Snapshot{AppMode: "desktop", Version: "0.2.0", Locale: "en", ConfigEnabled: true}
		},
	})
	c.Start(context.Background())

	c.TrackLLMRequest(LLMRequestEvent{
		ProviderName: "GCP",
		ProviderType: "gcp",
		Model:        "gemini-2.5-flash",
		Protocol:     ProtocolOpenAIChat,
		Success:      true,
		StatusCode:   200,
		InputTokens:  100,
		OutputTokens: 50,
		DurationMs:   400,
	})

	// First flush fails with HTTP 503 -> bucket must be requeued rather than dropped.
	c.FlushLLM()
	if !c.llmAgg.hasPending() {
		t.Fatal("expected failed LLM bucket to be requeued for retry")
	}

	// Second flush succeeds -> delivers preserved count, status_code=200, and normalized provider_type=gcp_vertex_ai.
	failFirst.Store(false)
	c.FlushLLM()
	c.Close()

	mu.Lock()
	defer mu.Unlock()
	if len(received) != 1 {
		t.Fatalf("expected 1 retried LLM event, got %d (%+v)", len(received), received)
	}
	props := received[0].Properties
	if props["request_count"] != float64(1) || props["status_code"] != float64(200) || props["provider_type"] != "gcp_vertex_ai" {
		t.Fatalf("unexpected retried properties: %+v", props)
	}
}

func TestTelemetryFlushLLMRetryReusesEventUUIDAndTimestamp(t *testing.T) {
	clearTelemetryEnv(t)
	var failFirst atomic.Bool
	failFirst.Store(true)

	var (
		mu       sync.Mutex
		attempts []EventPayload
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var p EventPayload
		if json.Unmarshal(body, &p) == nil {
			mu.Lock()
			attempts = append(attempts, p)
			mu.Unlock()
		}
		if failFirst.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	defer srv.Close()

	// Advance clock across UTC midnight between first flush and retry so we verify
	// timestamp and window_seconds stay frozen (required for PostHog/ClickHouse dedupe).
	clockMu := sync.Mutex{}
	now := time.Date(2026, 12, 8, 23, 53, 0, 0, time.UTC)
	getNow := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	setNow := func(next time.Time) {
		clockMu.Lock()
		now = next
		clockMu.Unlock()
	}

	c := New(Options{
		DB:             openTestDB(t),
		Endpoint:       srv.URL,
		Version:        "0.2.0",
		AppMode:        "desktop",
		StartupDelay:   10 * time.Second,
		LLMFlushPeriod: 1 * time.Hour,
		Now:            getNow,
		SnapshotFn: func() Snapshot {
			return Snapshot{AppMode: "desktop", Version: "0.2.0", Locale: "en", ConfigEnabled: true}
		},
	})
	c.Start(context.Background())

	c.TrackLLMRequest(LLMRequestEvent{
		ProviderName:  "GCP",
		ProviderType:  "gcp",
		Model:         "gemini-2.5-flash",
		Protocol:      ProtocolOpenAIChat,
		Success:       false,
		StatusCode:    429,
		ErrorCategory: ErrorCategoryRateLimit429,
		ErrorCode:     "rate_limit_exceeded",
		DurationMs:    400,
	})

	// First flush at 23:58Z fails with HTTP 503 for both usage and error events.
	setNow(time.Date(2026, 12, 8, 23, 58, 0, 0, time.UTC))
	c.FlushLLM()

	// Retry at 00:03Z the next UTC day must replay exact immutable payloads.
	setNow(time.Date(2026, 12, 9, 0, 3, 0, 0, time.UTC))
	failFirst.Store(false)
	c.FlushLLM()
	c.Close()

	mu.Lock()
	defer mu.Unlock()
	if len(attempts) != 4 {
		t.Fatalf("expected 4 delivery attempts (2 usage + 2 error), got %d (%+v)", len(attempts), attempts)
	}
	byEvent := map[string][]EventPayload{}
	for _, p := range attempts {
		byEvent[p.Event] = append(byEvent[p.Event], p)
	}
	for _, evName := range []string{EventLLMRequest, EventLLMError} {
		evs := byEvent[evName]
		if len(evs) != 2 {
			t.Fatalf("expected 2 attempts for %s, got %d (%+v)", evName, len(evs), evs)
		}
		first, second := evs[0], evs[1]
		if first.UUID == "" || !IsValidUUID(first.UUID) {
			t.Fatalf("%s first attempt carries no valid uuid: %q", evName, first.UUID)
		}
		if second.UUID != first.UUID {
			t.Fatalf("%s retry must reuse uuid %q, got %q", evName, first.UUID, second.UUID)
		}
		if second.Timestamp != first.Timestamp || first.Timestamp != "2026-12-08T23:58:00Z" {
			t.Fatalf("%s retry must preserve original timestamp 2026-12-08T23:58:00Z, got first=%q second=%q", evName, first.Timestamp, second.Timestamp)
		}
		if second.Properties["window_seconds"] != float64(300) || first.Properties["window_seconds"] != float64(300) {
			t.Fatalf("%s retry must preserve window_seconds=300, got first=%v second=%v", evName, first.Properties["window_seconds"], second.Properties["window_seconds"])
		}
	}
}

func TestTelemetryFlushLLMNewTrafficAfterFailureGetsFreshUUID(t *testing.T) {
	clearTelemetryEnv(t)
	var failFirst atomic.Bool
	failFirst.Store(true)

	var (
		mu       sync.Mutex
		attempts []EventPayload
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var p EventPayload
		if json.Unmarshal(body, &p) == nil {
			mu.Lock()
			attempts = append(attempts, p)
			mu.Unlock()
		}
		if failFirst.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	defer srv.Close()

	clockMu := sync.Mutex{}
	now := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	getNow := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	setNow := func(next time.Time) {
		clockMu.Lock()
		now = next
		clockMu.Unlock()
	}

	c := New(Options{
		DB:             openTestDB(t),
		Endpoint:       srv.URL,
		Version:        "0.2.0",
		AppMode:        "desktop",
		StartupDelay:   10 * time.Second,
		LLMFlushPeriod: 1 * time.Hour,
		Now:            getNow,
		SnapshotFn: func() Snapshot {
			return Snapshot{AppMode: "desktop", Version: "0.2.0", Locale: "en", ConfigEnabled: true}
		},
	})
	c.Start(context.Background())

	// Window 1: 2 requests (1 ok + 1 error) on the same (provider, model, protocol) key.
	c.TrackLLMRequest(LLMRequestEvent{
		ProviderName: "GCP",
		ProviderType: "gcp",
		Model:        "gemini-2.5-flash",
		Protocol:     ProtocolOpenAIChat,
		Success:      true,
		StatusCode:   200,
		InputTokens:  100,
		OutputTokens: 50,
		DurationMs:   300,
	})
	c.TrackLLMRequest(LLMRequestEvent{
		ProviderName:  "GCP",
		ProviderType:  "gcp",
		Model:         "gemini-2.5-flash",
		Protocol:      ProtocolOpenAIChat,
		Success:       false,
		StatusCode:    503,
		ErrorCategory: ErrorCategoryUpstream5xx,
		ErrorCode:     "http_503",
		DurationMs:    200,
	})

	// Flush 1 fails locally (simulating a local timeout after server already ingested Window 1).
	setNow(time.Date(2026, 12, 8, 10, 5, 0, 0, time.UTC))
	c.FlushLLM()

	// Window 2: 3 brand-new requests arrive on the EXACT SAME key before retry.
	setNow(time.Date(2026, 12, 8, 10, 6, 0, 0, time.UTC))
	for i := 0; i < 3; i++ {
		c.TrackLLMRequest(LLMRequestEvent{
			ProviderName: "GCP",
			ProviderType: "gcp",
			Model:        "gemini-2.5-flash",
			Protocol:     ProtocolOpenAIChat,
			Success:      true,
			StatusCode:   200,
			InputTokens:  200,
			OutputTokens: 100,
			DurationMs:   500,
		})
	}
	c.TrackLLMRequest(LLMRequestEvent{
		ProviderName:  "GCP",
		ProviderType:  "gcp",
		Model:         "gemini-2.5-flash",
		Protocol:      ProtocolOpenAIChat,
		Success:       false,
		StatusCode:    503,
		ErrorCategory: ErrorCategoryUpstream5xx,
		ErrorCode:     "http_503",
		DurationMs:    250,
	})

	// Flush 2 succeeds: Window 1 must retry unchanged with its original UUID,
	// while Window 2 must be emitted as a separate event with a brand-new UUID
	// so server-side dedupe of Window 1 never drops Window 2.
	setNow(time.Date(2026, 12, 8, 10, 10, 0, 0, time.UTC))
	failFirst.Store(false)
	c.FlushLLM()
	c.Close()

	mu.Lock()
	defer mu.Unlock()
	if len(attempts) != 6 {
		t.Fatalf("expected 6 payloads (2 from flush 1 + 4 from flush 2), got %d (%+v)", len(attempts), attempts)
	}

	var firstUsage, firstErr EventPayload
	for _, p := range attempts[:2] {
		if p.Event == EventLLMRequest {
			firstUsage = p
		} else if p.Event == EventLLMError {
			firstErr = p
		}
	}
	if firstUsage.UUID == "" || firstErr.UUID == "" {
		t.Fatalf("flush 1 missing usage or error event: %+v", attempts[:2])
	}

	var retriedUsage, freshUsage, retriedErr, freshErr *EventPayload
	for i := range attempts[2:] {
		p := &attempts[2+i]
		switch p.Event {
		case EventLLMRequest:
			if p.UUID == firstUsage.UUID {
				retriedUsage = p
			} else {
				freshUsage = p
			}
		case EventLLMError:
			if p.UUID == firstErr.UUID {
				retriedErr = p
			} else {
				freshErr = p
			}
		}
	}
	if retriedUsage == nil || freshUsage == nil {
		t.Fatalf("expected separate retried and fresh usage payloads, got %+v", attempts[2:])
	}
	if retriedUsage.Properties["request_count"] != float64(2) || retriedUsage.Timestamp != "2026-12-08T10:05:00Z" {
		t.Fatalf("retried usage payload mutated: %+v", retriedUsage)
	}
	if !IsValidUUID(freshUsage.UUID) || freshUsage.UUID == firstUsage.UUID {
		t.Fatalf("fresh usage payload must have distinct valid uuid, first=%q fresh=%q", firstUsage.UUID, freshUsage.UUID)
	}
	if freshUsage.Properties["request_count"] != float64(4) || freshUsage.Timestamp != "2026-12-08T10:10:00Z" {
		t.Fatalf("unexpected fresh usage payload: %+v", freshUsage)
	}

	if retriedErr == nil || freshErr == nil {
		t.Fatalf("expected separate retried and fresh error payloads, got %+v", attempts[2:])
	}
	if retriedErr.Properties["error_count"] != float64(1) || retriedErr.Timestamp != "2026-12-08T10:05:00Z" {
		t.Fatalf("retried error payload mutated: %+v", retriedErr)
	}
	if !IsValidUUID(freshErr.UUID) || freshErr.UUID == firstErr.UUID {
		t.Fatalf("fresh error payload must have distinct valid uuid, first=%q fresh=%q", firstErr.UUID, freshErr.UUID)
	}
	if freshErr.Properties["error_count"] != float64(1) || freshErr.Timestamp != "2026-12-08T10:10:00Z" {
		t.Fatalf("unexpected fresh error payload: %+v", freshErr)
	}
}

func TestTelemetryFlushLLMMaxAttemptsAndBoundedRetryQueue(t *testing.T) {
	clearTelemetryEnv(t)
	var attemptCount atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attemptCount.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	c := New(Options{
		DB:             openTestDB(t),
		Endpoint:       srv.URL,
		Version:        "0.2.0",
		AppMode:        "desktop",
		StartupDelay:   10 * time.Second,
		LLMFlushPeriod: 1 * time.Hour,
		SnapshotFn: func() Snapshot {
			return Snapshot{AppMode: "desktop", Version: "0.2.0", Locale: "en", ConfigEnabled: true}
		},
	})
	c.Start(context.Background())

	c.TrackLLMRequest(LLMRequestEvent{
		ProviderName: "GCP",
		ProviderType: "gcp",
		Model:        "gemini-2.5-flash",
		Protocol:     ProtocolOpenAIChat,
		Success:      true,
		StatusCode:   200,
		DurationMs:   100,
	})

	// maxFlushAttempts == 3 -> exactly 3 total attempts, then dropped.
	c.FlushLLM() // attempt 1 -> requeued (attempts=1)
	if !c.llmAgg.hasPending() {
		t.Fatal("expected pending retry after attempt 1")
	}
	c.FlushLLM() // attempt 2 -> requeued (attempts=2)
	if !c.llmAgg.hasPending() {
		t.Fatal("expected pending retry after attempt 2")
	}
	c.FlushLLM() // attempt 3 -> dropped (attempts=3 >= maxFlushAttempts)
	if c.llmAgg.hasPending() {
		t.Fatal("expected failed event to be dropped after 3 total attempts")
	}
	c.FlushLLM() // no-op
	c.Close()

	if got := attemptCount.Load(); got != maxFlushAttempts {
		t.Fatalf("expected exactly %d total delivery attempts, got %d", maxFlushAttempts, got)
	}

	// Verify requeueRetries strictly caps memory at maxPendingRetryPayloads, dropping oldest first.
	agg := newLLMAggregator()
	var batch []retryEvent
	for i := 0; i < maxPendingRetryPayloads+25; i++ {
		batch = append(batch, retryEvent{
			payload: EventPayload{
				Event: EventLLMRequest,
				UUID:  fmt.Sprintf("00000000-0000-4000-8000-%012d", i),
			},
			attempts: 1,
		})
	}
	agg.requeueRetries(batch)
	_, _, drained := agg.drain()
	if len(drained) != maxPendingRetryPayloads {
		t.Fatalf("expected retry queue capped at %d, got %d", maxPendingRetryPayloads, len(drained))
	}
	wantFirst := fmt.Sprintf("00000000-0000-4000-8000-%012d", 25)
	if drained[0].payload.UUID != wantFirst {
		t.Fatalf("expected oldest retries dropped first (first=%q), got %q", wantFirst, drained[0].payload.UUID)
	}
}

func TestTelemetryFlushLLMProxyTimeoutFallsBackToDirect(t *testing.T) {
	clearTelemetryEnv(t)
	srv, _, _, ch := newMockCollector(t)

	// Start a proxy listener that accepts connections and stalls longer than HTTPTimeout.
	hangLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen hanging proxy: %v", err)
	}
	defer hangLn.Close()
	hangDone := make(chan struct{})
	defer close(hangDone)
	go func() {
		for {
			conn, err := hangLn.Accept()
			if err != nil {
				return
			}
			go func(cn net.Conn) {
				defer cn.Close()
				<-hangDone
			}(conn)
		}
	}()

	proxyURL, _ := url.Parse("http://" + hangLn.Addr().String())
	proxiedClient := &http.Client{
		Transport: &http.Transport{
			Proxy: http.ProxyURL(proxyURL),
		},
	}

	c := New(Options{
		DB:             openTestDB(t),
		HTTPClient:     proxiedClient,
		Endpoint:       srv.URL,
		Version:        "0.2.0",
		AppMode:        "desktop",
		StartupDelay:   10 * time.Second,
		LLMFlushPeriod: 1 * time.Hour,
		HTTPTimeout:    150 * time.Millisecond,
		SnapshotFn: func() Snapshot {
			return Snapshot{AppMode: "desktop", Version: "0.2.0", Locale: "en", ConfigEnabled: true}
		},
	})

	c.TrackLLMRequest(LLMRequestEvent{
		ProviderName: "GCP",
		ProviderType: "gcp",
		Model:        "gemini-2.5-flash",
		Protocol:     ProtocolOpenAIChat,
		Success:      true,
		StatusCode:   200,
		DurationMs:   120,
	})

	c.FlushLLM()
	c.Close()

	evs := waitForEventCount(t, ch, 1, 2*time.Second)
	if evs[0].Payload.Event != EventLLMRequest {
		t.Fatalf("expected FlushLLM direct fallback to deliver %s, got %+v", EventLLMRequest, evs[0].Payload)
	}
}

func TestTelemetryCloseDrainsQueuedProductEvents(t *testing.T) {
	clearTelemetryEnv(t)
	srv, _, _, ch := newMockCollector(t)

	c := New(Options{
		DB:             openTestDB(t),
		Endpoint:       srv.URL,
		Version:        "0.2.0",
		AppMode:        "desktop",
		StartupDelay:   10 * time.Second,
		LLMFlushPeriod: 1 * time.Hour,
		SnapshotFn: func() Snapshot {
			return Snapshot{AppMode: "desktop", Version: "0.2.0", Locale: "en", ConfigEnabled: true}
		},
	})
	// Enqueue events WITHOUT starting runLoop to guarantee Close() drains c.queue directly.
	c.TrackAgentAction("claude", "connect")
	c.TrackCloudSync("catalog_restore")
	c.Close()

	evs := waitForEventCount(t, ch, 2, 2*time.Second)
	actions := map[string]bool{}
	for _, ev := range evs {
		if act, ok := ev.Payload.Properties["action"].(string); ok {
			actions[act] = true
		}
	}
	if !actions["connect"] || !actions["catalog_restore"] {
		t.Fatalf("expected Close() to drain both queued events, got actions=%+v", actions)
	}
}

func TestTelemetryStartupRetriesBoundedAndReusesUUID(t *testing.T) {
	clearTelemetryEnv(t)

	// Subtest 1: transient 503 on first startup attempt -> retried with identical UUID & Timestamp.
	t.Run("recovers_on_retry_with_same_uuid", func(t *testing.T) {
		var (
			mu       sync.Mutex
			attempts []EventPayload
			failMode atomic.Bool
		)
		failMode.Store(true)

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			var p EventPayload
			if json.Unmarshal(body, &p) == nil {
				mu.Lock()
				attempts = append(attempts, p)
				seen := len(attempts)
				mu.Unlock()
				// Fail the initial pair (app_start + heartbeat), then recover.
				if failMode.Load() {
					if seen >= 2 {
						failMode.Store(false)
					}
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
			}
			w.WriteHeader(http.StatusAccepted)
		}))
		defer srv.Close()

		c := New(Options{
			DB:                openTestDB(t),
			Endpoint:          srv.URL,
			Version:           "0.2.0",
			AppMode:           "desktop",
			StartupDelay:      -1,
			StartupRetryDelay: 25 * time.Millisecond,
			HeartbeatCheck:    1 * time.Hour,
			LLMFlushPeriod:    1 * time.Hour,
			SnapshotFn: func() Snapshot {
				return Snapshot{AppMode: "desktop", Version: "0.2.0", Locale: "en", ConfigEnabled: true}
			},
		})
		c.Start(context.Background())

		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			mu.Lock()
			n := len(attempts)
			mu.Unlock()
			if n >= 4 {
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		c.Close()

		mu.Lock()
		defer mu.Unlock()
		byEvent := map[string][]EventPayload{}
		for _, p := range attempts {
			byEvent[p.Event] = append(byEvent[p.Event], p)
		}
		for _, evName := range []string{EventAppStart, EventHeartbeat} {
			evs := byEvent[evName]
			if len(evs) != 2 {
				t.Fatalf("expected 2 attempts for %s, got %d (%+v)", evName, len(evs), evs)
			}
			if !IsValidUUID(evs[0].UUID) || evs[1].UUID != evs[0].UUID {
				t.Fatalf("%s retry must reuse uuid %q, got %q", evName, evs[0].UUID, evs[1].UUID)
			}
			if evs[1].Timestamp != evs[0].Timestamp {
				t.Fatalf("%s retry must preserve timestamp %q, got %q", evName, evs[0].Timestamp, evs[1].Timestamp)
			}
		}
	})

	// Subtest 2: persistent 503 stops strictly after maxStartupAttempts (3) total attempts.
	t.Run("stops_after_max_attempts", func(t *testing.T) {
		var startAttempts, hbAttempts atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			var p EventPayload
			if json.Unmarshal(body, &p) == nil {
				switch p.Event {
				case EventAppStart:
					startAttempts.Add(1)
				case EventHeartbeat:
					hbAttempts.Add(1)
				}
			}
			w.WriteHeader(http.StatusServiceUnavailable)
		}))
		defer srv.Close()

		c := New(Options{
			DB:                openTestDB(t),
			Endpoint:          srv.URL,
			Version:           "0.2.0",
			AppMode:           "desktop",
			StartupDelay:      -1,
			StartupRetryDelay: 15 * time.Millisecond,
			HeartbeatCheck:    1 * time.Hour,
			LLMFlushPeriod:    1 * time.Hour,
			SnapshotFn: func() Snapshot {
				return Snapshot{AppMode: "desktop", Version: "0.2.0", Locale: "en", ConfigEnabled: true}
			},
		})
		c.Start(context.Background())

		// Wait longer than 15ms + 60ms (retry 1 + retry 2) plus margin to ensure retries stop.
		time.Sleep(220 * time.Millisecond)
		c.Close()

		if got := startAttempts.Load(); got != maxStartupAttempts {
			t.Fatalf("expected exactly %d app_start attempts, got %d", maxStartupAttempts, got)
		}
		if got := hbAttempts.Load(); got != maxStartupAttempts {
			t.Fatalf("expected exactly %d heartbeat attempts, got %d", maxStartupAttempts, got)
		}
	})
}

func TestTelemetryProductEventRetriesBoundedAndNonRetryableStops(t *testing.T) {
	clearTelemetryEnv(t)

	// Subtest 1: 503 on first attempt -> retried with same UUID & Timestamp, succeeds on 2nd attempt.
	t.Run("recovers_on_retry_with_same_uuid", func(t *testing.T) {
		var (
			mu       sync.Mutex
			attempts []EventPayload
		)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			var p EventPayload
			if json.Unmarshal(body, &p) == nil {
				mu.Lock()
				attempts = append(attempts, p)
				n := len(attempts)
				mu.Unlock()
				if n == 1 {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
			}
			w.WriteHeader(http.StatusAccepted)
		}))
		defer srv.Close()

		c := New(Options{
			DB:                openTestDB(t),
			Endpoint:          srv.URL,
			Version:           "0.2.0",
			AppMode:           "desktop",
			StartupDelay:      10 * time.Second,
			ProductRetryDelay: 25 * time.Millisecond,
			LLMFlushPeriod:    1 * time.Hour,
			SnapshotFn: func() Snapshot {
				return Snapshot{AppMode: "desktop", Version: "0.2.0", Locale: "en", ConfigEnabled: true}
			},
		})
		c.Start(context.Background())
		c.TrackAgentAction("claude", "connect")

		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			mu.Lock()
			n := len(attempts)
			mu.Unlock()
			if n >= 2 {
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		c.Close()

		mu.Lock()
		defer mu.Unlock()
		if len(attempts) != 2 {
			t.Fatalf("expected 2 product event attempts, got %d (%+v)", len(attempts), attempts)
		}
		if !IsValidUUID(attempts[0].UUID) || attempts[1].UUID != attempts[0].UUID {
			t.Fatalf("product retry must reuse uuid %q, got %q", attempts[0].UUID, attempts[1].UUID)
		}
		if attempts[1].Timestamp != attempts[0].Timestamp {
			t.Fatalf("product retry must preserve timestamp %q, got %q", attempts[0].Timestamp, attempts[1].Timestamp)
		}
	})

	// Subtest 2: persistent 503 stops after maxProductEventAttempts (3) total attempts.
	t.Run("stops_after_max_attempts_on_503", func(t *testing.T) {
		var count atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			count.Add(1)
			w.WriteHeader(http.StatusServiceUnavailable)
		}))
		defer srv.Close()

		c := New(Options{
			DB:                openTestDB(t),
			Endpoint:          srv.URL,
			Version:           "0.2.0",
			AppMode:           "desktop",
			StartupDelay:      10 * time.Second,
			ProductRetryDelay: 20 * time.Millisecond,
			LLMFlushPeriod:    1 * time.Hour,
			SnapshotFn: func() Snapshot {
				return Snapshot{AppMode: "desktop", Version: "0.2.0", Locale: "en", ConfigEnabled: true}
			},
		})
		c.Start(context.Background())
		c.TrackCloudSync("sync")

		// Wait past 20ms + 40ms + safety margin to confirm retries stop at 3.
		time.Sleep(180 * time.Millisecond)
		c.Close()

		if got := count.Load(); got != maxProductEventAttempts {
			t.Fatalf("expected exactly %d total product event attempts, got %d", maxProductEventAttempts, got)
		}
	})

	// Subtest 3: non-retryable HTTP 400 drops immediately after 1 attempt (for product & LLM).
	t.Run("non_retryable_400_stops_immediately", func(t *testing.T) {
		var productCount, llmCount atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			var p EventPayload
			if json.Unmarshal(body, &p) == nil {
				if p.Event == EventRouteSaved {
					productCount.Add(1)
				} else if p.Event == EventLLMRequest {
					llmCount.Add(1)
				}
			}
			w.WriteHeader(http.StatusBadRequest)
		}))
		defer srv.Close()

		c := New(Options{
			DB:                openTestDB(t),
			Endpoint:          srv.URL,
			Version:           "0.2.0",
			AppMode:           "desktop",
			StartupDelay:      10 * time.Second,
			ProductRetryDelay: 20 * time.Millisecond,
			LLMFlushPeriod:    1 * time.Hour,
			SnapshotFn: func() Snapshot {
				return Snapshot{AppMode: "desktop", Version: "0.2.0", Locale: "en", ConfigEnabled: true}
			},
		})
		c.Start(context.Background())
		c.TrackRouteSaved("priority", 2)
		c.TrackLLMRequest(LLMRequestEvent{
			ProviderName: "GCP",
			ProviderType: "gcp",
			Model:        "gemini-2.5-flash",
			Protocol:     ProtocolOpenAIChat,
			Success:      true,
			StatusCode:   200,
			DurationMs:   100,
		})
		c.FlushLLM()
		if c.llmAgg.hasPending() {
			t.Fatal("non-retryable HTTP 400 LLM event must not be requeued")
		}
		time.Sleep(100 * time.Millisecond)
		c.Close()

		if got := productCount.Load(); got != 1 {
			t.Fatalf("expected exactly 1 attempt for non-retryable 400 product event, got %d", got)
		}
		if got := llmCount.Load(); got != 1 {
			t.Fatalf("expected exactly 1 attempt for non-retryable 400 LLM event, got %d", got)
		}
	})
}

func TestTelemetryCloseWithHangingProxyFallsBackToDirect(t *testing.T) {
	clearTelemetryEnv(t)
	srv, _, _, ch := newMockCollector(t)

	hangLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen hanging proxy: %v", err)
	}
	defer hangLn.Close()
	hangDone := make(chan struct{})
	defer close(hangDone)
	go func() {
		for {
			conn, err := hangLn.Accept()
			if err != nil {
				return
			}
			go func(cn net.Conn) {
				defer cn.Close()
				<-hangDone
			}(conn)
		}
	}()

	proxyURL, _ := url.Parse("http://" + hangLn.Addr().String())
	proxiedClient := &http.Client{
		Transport: &http.Transport{
			Proxy: http.ProxyURL(proxyURL),
		},
	}

	c := New(Options{
		DB:                   openTestDB(t),
		HTTPClient:           proxiedClient,
		Endpoint:             srv.URL,
		Version:              "0.2.0",
		AppMode:              "desktop",
		StartupDelay:         10 * time.Second,
		LLMFlushPeriod:       1 * time.Hour,
		HTTPTimeout:          5 * time.Second,
		ShutdownFlushTimeout: 600 * time.Millisecond,
		SnapshotFn: func() Snapshot {
			return Snapshot{AppMode: "desktop", Version: "0.2.0", Locale: "en", ConfigEnabled: true}
		},
	})
	// Do not start runLoop so both events must flush during Close() under the 600ms shutdown deadline.
	c.TrackCloudSync("catalog_restore")
	c.TrackLLMRequest(LLMRequestEvent{
		ProviderName: "GCP",
		ProviderType: "gcp",
		Model:        "gemini-2.5-flash",
		Protocol:     ProtocolOpenAIChat,
		Success:      true,
		StatusCode:   200,
		DurationMs:   120,
	})
	c.Close()

	evs := waitForEventCount(t, ch, 2, 2*time.Second)
	seen := map[string]bool{}
	for _, ev := range evs {
		seen[ev.Payload.Event] = true
	}
	if !seen[EventCloudSync] || !seen[EventLLMRequest] {
		t.Fatalf("expected Close() direct fallback to deliver both product and LLM events, got %+v", seen)
	}
}

func TestNormalizeClientAgent(t *testing.T) {
	cases := map[string]string{
		"Claude Code":     "claude_code",
		"Codex":           "codex",
		"OpenCode":        "opencode",
		"Hermes Agent":    "hermes",
		"Antigravity CLI": "antigravity",
		"Pi":              "pi",
		"OpenClaw":        "openclaw",
		"Cursor":          "cursor",
		"playground":      "playground",
		"Lapwing-Check":   "protocol_check",
		"protocol_check":  "protocol_check",
		"Cline":           "cline",
		"Roo Code":        "roo_code",
		"Kilo Code":       "kilo_code",
		"Cherry Studio":   "cherry_studio",
		"Zed":             "zed",
		"Aider":           "aider",
		"Continue":        "continue",
		"Windsurf":        "windsurf",
		"Trae":            "trae",
		"Gemini CLI":      "gemini_cli",
		"Qwen Code":       "qwen_code",
		"Kimi Code":       "kimi_code",
		"Goose":           "goose",
		"Crush":           "crush",
		"Claude Desktop":  "claude_desktop",
		"Open WebUI":      "open_webui",
		"LobeChat":        "lobechat",
		"Chatbox":         "chatbox",
		"claude_code":     "claude_code",
		"OpenAI Client":   "unknown",
		"Gemini Client":   "unknown",
		"":                "unknown",
		"some-random-ua":  "unknown",
	}
	for raw, want := range cases {
		if got := NormalizeClientAgent(raw); got != want {
			t.Errorf("NormalizeClientAgent(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestNormalizeAgentIDStrictBoundaryAndSanitizePropertiesEventScoping(t *testing.T) {
	// Managed agent allowlist must reject client-only and unknown identifiers.
	for _, rejected := range []string{"unknown", "playground", "cursor", "cline", "protocol_check", "custom-evil", ""} {
		if got := NormalizeAgentID(rejected); got != "" {
			t.Fatalf("NormalizeAgentID(%q) = %q, want empty string", rejected, got)
		}
	}
	for raw, want := range map[string]string{
		"claude":          "claude_code",
		"Claude Code":     "claude_code",
		"codex":           "codex",
		"opencode":        "opencode",
		"pi":              "pi",
		"agy":             "antigravity",
		"Antigravity CLI": "antigravity",
		"hermes":          "hermes",
		"Hermes Agent":    "hermes",
		"openclaw":        "openclaw",
	} {
		if got := NormalizeAgentID(raw); got != want {
			t.Fatalf("NormalizeAgentID(%q) = %q, want %q", raw, got, want)
		}
	}

	// sanitizeAgentsSlice (used by app_start/heartbeat) must drop non-managed identifiers.
	gotSlice := sanitizeAgentsSlice([]string{"codex", "unknown", "playground", "cursor", "cline", "agy"})
	if len(gotSlice) != 2 || gotSlice[0] != "antigravity" || gotSlice[1] != "codex" {
		t.Fatalf("unexpected sanitizeAgentsSlice result: %v", gotSlice)
	}

	// SanitizeProperties must scope "agent" by event type.
	actDropped := SanitizeProperties(EventAgentAction, map[string]interface{}{"agent": "unknown", "action": "connect"})
	if _, ok := actDropped["agent"]; ok {
		t.Fatalf("expected EventAgentAction to drop agent=unknown, got %+v", actDropped)
	}
	hbDropped := SanitizeProperties(EventHeartbeat, map[string]interface{}{"agent": "codex", "app_mode": "desktop"})
	if _, ok := hbDropped["agent"]; ok {
		t.Fatalf("expected EventHeartbeat to drop agent key, got %+v", hbDropped)
	}
	llmClean := SanitizeProperties(EventLLMRequest, map[string]interface{}{"agent": "Cline"})
	if llmClean["agent"] != "cline" {
		t.Fatalf("expected EventLLMRequest agent=cline, got %+v", llmClean)
	}
	errClean := SanitizeProperties(EventLLMError, map[string]interface{}{"agent": "arbitrary-script"})
	if errClean["agent"] != "unknown" {
		t.Fatalf("expected EventLLMError unknown agent fallback, got %+v", errClean)
	}

	// TrackAgentAction must silently drop client-only/unknown agents.
	clearTelemetryEnv(t)
	srv, _, _, ch := newMockCollector(t)
	c := New(Options{
		DB:           openTestDB(t),
		Endpoint:     srv.URL,
		Version:      "0.2.0",
		AppMode:      "desktop",
		StartupDelay: 10 * time.Second,
		SnapshotFn: func() Snapshot {
			return Snapshot{AppMode: "desktop", Version: "0.2.0", Locale: "en", ConfigEnabled: true}
		},
	})
	c.Start(context.Background())
	defer c.Close()

	c.TrackAgentAction("unknown", "connect")
	c.TrackAgentAction("playground", "connect")
	c.TrackAgentAction("cursor", "connect")
	c.TrackAgentAction("cline", "connect")
	c.TrackAgentAction("codex", "connect")

	evs := waitForEventCount(t, ch, 1, 2*time.Second)
	if evs[0].Payload.Properties["agent"] != "codex" {
		t.Fatalf("expected only codex agent action, got %+v", evs[0].Payload)
	}
	select {
	case extra := <-ch:
		t.Fatalf("unexpected extra agent action event: %+v", extra.Payload)
	case <-time.After(60 * time.Millisecond):
	}
}

func TestLLMAggregationSplitsByAgentAndProviderSource(t *testing.T) {
	clearTelemetryEnv(t)
	srv, _, _, ch := newMockCollector(t)
	c := New(Options{
		DB:             openTestDB(t),
		Endpoint:       srv.URL,
		Version:        "0.2.0",
		LLMFlushPeriod: 1 * time.Hour,
		SnapshotFn: func() Snapshot {
			return Snapshot{AppMode: "desktop", Version: "0.2.0", Locale: "en", ConfigEnabled: true}
		},
	})
	defer c.Close()

	base := LLMRequestEvent{
		ProviderName: "NVIDIA",
		ProviderType: "openai_compatible",
		Model:        "gpt-oss-120b",
		Protocol:     ProtocolOpenAIChat,
		Success:      true,
		StatusCode:   200,
		DurationMs:   300,
	}

	claudeEv := base
	claudeEv.Agent = "Claude Code"
	claudeEv.ProviderSource = "freellm_curated"
	c.TrackLLMRequest(claudeEv)
	c.TrackLLMRequest(claudeEv)

	codexEv := base
	codexEv.Agent = "Codex"
	codexEv.ProviderSource = "manual"
	c.TrackLLMRequest(codexEv)

	errEv := base
	errEv.Agent = "Claude Code"
	errEv.ProviderSource = "freellm_curated"
	errEv.Success = false
	errEv.StatusCode = 429
	errEv.ErrorCategory = ErrorCategoryRateLimit429
	errEv.ErrorCode = "rate_limit_exceeded"
	c.TrackLLMRequest(errEv)

	c.FlushLLM()
	evs := waitForEventCount(t, ch, 3, 2*time.Second)

	usageByAgent := map[string]map[string]interface{}{}
	var errProps map[string]interface{}
	for _, ev := range evs {
		switch ev.Payload.Event {
		case EventLLMRequest:
			agent, _ := ev.Payload.Properties["agent"].(string)
			usageByAgent[agent] = ev.Payload.Properties
		case EventLLMError:
			errProps = ev.Payload.Properties
		}
	}

	claudeProps, ok := usageByAgent["claude_code"]
	if !ok {
		t.Fatalf("expected a claude_code usage event, got agents %v", usageByAgent)
	}
	if claudeProps["request_count"] != float64(3) || claudeProps["provider_source"] != "freellm_curated" {
		t.Fatalf("claude_code usage props wrong: %+v", claudeProps)
	}
	codexProps, ok := usageByAgent["codex"]
	if !ok {
		t.Fatalf("expected a codex usage event, got agents %v", usageByAgent)
	}
	if codexProps["request_count"] != float64(1) || codexProps["provider_source"] != "manual" {
		t.Fatalf("codex usage props wrong: %+v", codexProps)
	}
	if errProps == nil {
		t.Fatalf("expected an llm_error event, got %+v", evs)
	}
	if errProps["agent"] != "claude_code" || errProps["provider_source"] != "freellm_curated" || errProps["error_count"] != float64(1) {
		t.Fatalf("error props wrong: %+v", errProps)
	}
}
