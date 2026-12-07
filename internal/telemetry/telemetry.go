package telemetry

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"flag"
	"io"
	"log"
	"net/http"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"
)

// DefaultEndpoint is injected at release build time via -ldflags
// (-X github.com/open-free-llm-api/lapwing/internal/telemetry.DefaultEndpoint=...).
// It remains empty in local/dev builds so development and test runs stay silent.
var DefaultEndpoint = ""

const (
	defaultStartupDelay    = 5 * time.Second
	defaultHeartbeatCheck  = 1 * time.Hour
	defaultHeartbeatPeriod = 24 * time.Hour
	defaultHTTPTimeout     = 5 * time.Second
	eventQueueCapacity     = 128
)

// Snapshot contains only privacy-safe aggregate runtime metadata collected from the local gateway.
type Snapshot struct {
	AppMode             string
	Version             string
	OSVersion           string
	Locale              string
	Agents              []string
	DirectModeAgents    []string
	ProviderTypes       map[string]int
	ProviderSources     map[string]int
	ProviderCount       int
	RouteCount          int
	AffinityPolicy      string
	AllowLAN            bool
	AutoFallback        bool
	Requests24h         int
	CloudLoggedIn       bool
	CloudIsPro          bool
	CloudAutoSync       bool
	CloudCatalogClaimed bool
	ConfigEnabled       bool
}

// SnapshotFunc returns the current privacy-safe gateway snapshot.
type SnapshotFunc func() Snapshot

// EventPayload is the exact JSON schema sent to POST <endpoint>/v1/events.
type EventPayload struct {
	Event      string                 `json:"event"`
	DistinctID string                 `json:"distinct_id"`
	Timestamp  string                 `json:"timestamp"`
	Properties map[string]interface{} `json:"properties"`
}

// Preview is returned by GET /api/telemetry/preview and POST /api/telemetry/reset-id.
type Preview struct {
	Enabled            bool         `json:"enabled"`
	ConfigEnabled      bool         `json:"config_enabled"`
	EffectiveActive    bool         `json:"effective_active"`
	DisabledReason     string       `json:"disabled_reason"`
	EndpointConfigured bool         `json:"endpoint_configured"`
	EndpointHost       string       `json:"endpoint_host"`
	EnvDisabled        bool         `json:"env_disabled"`
	DebugMode          bool         `json:"debug_mode"`
	InstallID          string       `json:"install_id"`
	SamplePayload      EventPayload `json:"sample_payload"`
}

// Options configures a telemetry Client.
type Options struct {
	DB                   *sql.DB
	HTTPClient           *http.Client
	Endpoint             string
	AppMode              string
	Version              string
	OSVersion            string
	SnapshotFn           SnapshotFunc
	LiteSnapshotFn       SnapshotFunc
	StartupDelay         time.Duration
	HeartbeatCheck       time.Duration
	HeartbeatPeriod      time.Duration
	LLMFlushPeriod       time.Duration
	ShutdownFlushTimeout time.Duration
	HTTPTimeout          time.Duration
	Now                  func() time.Time
	DebugLog             func(format string, args ...any)
}

type effectiveState struct {
	enabled            bool
	configEnabled      bool
	effectiveActive    bool
	disabledReason     string
	endpointConfigured bool
	endpointHost       string
	postURL            string
	envDisabled        bool
	debugMode          bool
}

// Client manages anonymous, privacy-first telemetry emission and local preview.
type Client struct {
	store                *store
	llmAgg               *llmAggregator
	httpClient           *http.Client
	endpoint             string
	snapshotFn           SnapshotFunc
	liteSnapshotFn       SnapshotFunc
	startupDelay         time.Duration
	heartbeatCheck       time.Duration
	heartbeatPeriod      time.Duration
	llmFlushPeriod       time.Duration
	shutdownFlushTimeout time.Duration
	httpTimeout          time.Duration
	now                  func() time.Time
	debugLog             func(format string, args ...any)

	metaMu    sync.RWMutex
	appMode   string
	version   string
	osVersion string

	queue    chan EventPayload
	stopCh   chan struct{}
	stopOnce sync.Once

	lifeMu  sync.Mutex
	started bool
	closed  bool
	cancel  context.CancelFunc
	wg      sync.WaitGroup
}

// New creates a telemetry Client. Call Start(ctx) to enable background delivery and Close() on shutdown.
func New(opts Options) *Client {
	startupDelay := opts.StartupDelay
	if startupDelay == 0 {
		startupDelay = defaultStartupDelay
	} else if startupDelay < 0 {
		startupDelay = 0
	}

	hbCheck := opts.HeartbeatCheck
	if hbCheck <= 0 {
		hbCheck = defaultHeartbeatCheck
	}

	hbPeriod := opts.HeartbeatPeriod
	if hbPeriod <= 0 {
		hbPeriod = defaultHeartbeatPeriod
	}

	llmFlushPeriod := opts.LLMFlushPeriod
	if llmFlushPeriod <= 0 {
		llmFlushPeriod = defaultLLMFlushPeriod
	}

	shutdownFlushTimeout := opts.ShutdownFlushTimeout
	if shutdownFlushTimeout <= 0 {
		shutdownFlushTimeout = defaultShutdownFlushTimeout
	}

	httpTimeout := opts.HTTPTimeout
	if httpTimeout <= 0 {
		httpTimeout = defaultHTTPTimeout
	}

	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	debugLog := opts.DebugLog
	if debugLog == nil {
		debugLog = log.Printf
	}

	// Reuse the gateway's http.RoundTripper (e.g. DynamicTransport for hot proxy swaps)
	// while enforcing a short timeout exclusively for telemetry requests.
	client := &http.Client{Timeout: httpTimeout}
	if opts.HTTPClient != nil && opts.HTTPClient.Transport != nil {
		client.Transport = opts.HTTPClient.Transport
	}

	return &Client{
		store:                newStore(opts.DB),
		llmAgg:               newLLMAggregator(),
		httpClient:           client,
		endpoint:             strings.TrimSpace(opts.Endpoint),
		snapshotFn:           opts.SnapshotFn,
		liteSnapshotFn:       opts.LiteSnapshotFn,
		startupDelay:         startupDelay,
		heartbeatCheck:       hbCheck,
		heartbeatPeriod:      hbPeriod,
		llmFlushPeriod:       llmFlushPeriod,
		shutdownFlushTimeout: shutdownFlushTimeout,
		httpTimeout:          httpTimeout,
		now:                  nowFn,
		debugLog:             debugLog,
		appMode:              NormalizeAppMode(opts.AppMode),
		version:              SanitizeVersion(opts.Version),
		osVersion:            SanitizeOSVersion(opts.OSVersion),
		queue:                make(chan EventPayload, eventQueueCapacity),
		stopCh:               make(chan struct{}),
	}
}

// AttachDB attaches or replaces the SQLite handle used for persistent install_id and heartbeat dedup.
func (c *Client) AttachDB(db *sql.DB) {
	if c == nil {
		return
	}
	c.store.attachDB(db)
}

// SetAppMode updates the runtime mode ("desktop" or "cli").
func (c *Client) SetAppMode(mode string) {
	if c == nil {
		return
	}
	c.metaMu.Lock()
	c.appMode = NormalizeAppMode(mode)
	c.metaMu.Unlock()
}

// SetVersion updates the reported application version.
func (c *Client) SetVersion(version string) {
	if c == nil {
		return
	}
	c.metaMu.Lock()
	c.version = SanitizeVersion(version)
	c.metaMu.Unlock()
}

func (c *Client) getAppMode() string {
	c.metaMu.RLock()
	defer c.metaMu.RUnlock()
	return c.appMode
}

func (c *Client) getVersion() string {
	c.metaMu.RLock()
	defer c.metaMu.RUnlock()
	return c.version
}

func (c *Client) resolveOSVersion(snapOSVersion string) string {
	if clean := SanitizeOSVersion(snapOSVersion); clean != "" {
		return clean
	}
	c.metaMu.RLock()
	ov := c.osVersion
	c.metaMu.RUnlock()
	if ov != "" {
		return ov
	}
	return detectOSVersion()
}

func (c *Client) takeSnapshot() Snapshot {
	snap := Snapshot{
		AppMode:       c.getAppMode(),
		Version:       c.getVersion(),
		Locale:        "en",
		ConfigEnabled: true,
	}
	if c.snapshotFn != nil {
		snap = c.snapshotFn()
		if strings.TrimSpace(snap.AppMode) == "" {
			snap.AppMode = c.getAppMode()
		}
		if strings.TrimSpace(snap.Version) == "" {
			snap.Version = c.getVersion()
		}
	}
	return snap
}

func (c *Client) takeLiteSnapshot() Snapshot {
	if c.liteSnapshotFn != nil {
		snap := c.liteSnapshotFn()
		if strings.TrimSpace(snap.AppMode) == "" {
			snap.AppMode = c.getAppMode()
		}
		if strings.TrimSpace(snap.Version) == "" {
			snap.Version = c.getVersion()
		}
		return snap
	}
	return c.takeSnapshot()
}

func (c *Client) evaluateState(configEnabled bool, version string) effectiveState {
	envDisabled := IsEnvDisabled()
	debugMode := IsDebugMode()

	var postURL, host string
	var endpointConfigured bool
	var hasEnvEndpointOverride bool

	if envRaw := strings.TrimSpace(os.Getenv("LAPWING_TELEMETRY_ENDPOINT")); envRaw != "" {
		if u, h, ok := ValidateEndpoint(envRaw); ok {
			postURL, host, endpointConfigured = u, h, true
			hasEnvEndpointOverride = true
		}
	} else {
		base := c.endpoint
		if base == "" {
			base = strings.TrimSpace(DefaultEndpoint)
		}
		if u, h, ok := ValidateEndpoint(base); ok {
			postURL, host, endpointConfigured = u, h, true
		}
	}

	isDev := IsDevEnvironment() || IsDevVersion(version)

	st := effectiveState{
		enabled:            configEnabled && !envDisabled,
		configEnabled:      configEnabled,
		endpointConfigured: endpointConfigured,
		endpointHost:       host,
		postURL:            postURL,
		envDisabled:        envDisabled,
		debugMode:          debugMode,
	}

	switch {
	case envDisabled:
		st.effectiveActive = false
		st.disabledReason = DisabledReasonEnvDisabled
	case !configEnabled:
		st.effectiveActive = false
		st.disabledReason = DisabledReasonUserDisabled
	case debugMode:
		st.effectiveActive = true
		st.disabledReason = DisabledReasonNone
	case isDev && !hasEnvEndpointOverride:
		st.effectiveActive = false
		st.disabledReason = DisabledReasonDevBuild
	case !endpointConfigured:
		st.effectiveActive = false
		st.disabledReason = DisabledReasonNoEndpoint
	default:
		st.effectiveActive = true
		st.disabledReason = DisabledReasonNone
	}

	return st
}

func (c *Client) buildSnapshotProperties(snap Snapshot) map[string]interface{} {
	providerTypes := sanitizeProviderTypesMap(snap.ProviderTypes)
	providerSources := sanitizeProviderSourcesMap(snap.ProviderSources)
	providerCount := snap.ProviderCount
	if providerCount < 0 {
		providerCount = 0
	}
	routeCount := snap.RouteCount
	if routeCount < 0 {
		routeCount = 0
	}
	raw := map[string]interface{}{
		"app_mode":              NormalizeAppMode(snap.AppMode),
		"version":               SanitizeVersion(snap.Version),
		"os":                    runtime.GOOS,
		"arch":                  runtime.GOARCH,
		"locale":                NormalizeLocale(snap.Locale),
		"agents":                sanitizeAgentsSlice(snap.Agents),
		"direct_mode_agents":    sanitizeAgentsSlice(snap.DirectModeAgents),
		"provider_types":        providerTypes,
		"provider_sources":      providerSources,
		"provider_count":        providerCount,
		"route_count":           routeCount,
		"has_custom_routes":     routeCount > 0,
		"affinity_policy":       NormalizeAffinityPolicy(snap.AffinityPolicy),
		"allow_lan":             snap.AllowLAN,
		"auto_fallback":         snap.AutoFallback,
		"has_traffic_24h":       snap.Requests24h > 0,
		"requests_24h_bucket":   BucketRequests24h(snap.Requests24h),
		"cloud_logged_in":       snap.CloudLoggedIn,
		"cloud_is_pro":          snap.CloudIsPro,
		"cloud_auto_sync":       snap.CloudAutoSync,
		"cloud_catalog_claimed": snap.CloudCatalogClaimed,
	}
	if osVer := c.resolveOSVersion(snap.OSVersion); osVer != "" {
		raw["os_version"] = osVer
	}
	return SanitizeProperties(EventHeartbeat, raw)
}

func (c *Client) buildBaseProperties(snap Snapshot) map[string]interface{} {
	props := map[string]interface{}{
		"app_mode": NormalizeAppMode(snap.AppMode),
		"version":  SanitizeVersion(snap.Version),
		"os":       runtime.GOOS,
		"arch":     runtime.GOARCH,
		"locale":   NormalizeLocale(snap.Locale),
	}
	if osVer := c.resolveOSVersion(snap.OSVersion); osVer != "" {
		props["os_version"] = osVer
	}
	return props
}

// InstallID returns the current persistent random UUIDv4, generating one if needed.
func (c *Client) InstallID() (string, error) {
	if c == nil {
		return "", nil
	}
	return c.store.getOrCreateInstallID(c.now().UTC().Unix())
}

// ShouldRecord reports whether telemetry is currently active for the provided config flag and version.
// Used as a zero-allocation hot-path guard before collecting per-request metadata.
func (c *Client) ShouldRecord(configEnabled bool, version string) bool {
	if c == nil {
		return false
	}
	select {
	case <-c.stopCh:
		return false
	default:
	}
	if strings.TrimSpace(version) == "" {
		version = c.getVersion()
	}
	return c.evaluateState(configEnabled, version).effectiveActive
}

// ResetInstallID generates and persists a brand-new random UUIDv4.
func (c *Client) ResetInstallID() (string, error) {
	if c == nil {
		return "", nil
	}
	return c.store.resetInstallID(c.now().UTC().Unix())
}

// Preview builds a live, transparent telemetry status and sample payload for the Settings UI.
func (c *Client) Preview() Preview {
	if c == nil {
		return Preview{
			DisabledReason: DisabledReasonNoEndpoint,
		}
	}
	now := c.now().UTC()
	snap := c.takeSnapshot()
	st := c.evaluateState(snap.ConfigEnabled, snap.Version)
	installID, _ := c.store.getOrCreateInstallID(now.Unix())

	sample := EventPayload{
		Event:      EventHeartbeat,
		DistinctID: installID,
		Timestamp:  now.Format(time.RFC3339),
		Properties: c.buildSnapshotProperties(snap),
	}

	return Preview{
		Enabled:            st.enabled,
		ConfigEnabled:      st.configEnabled,
		EffectiveActive:    st.effectiveActive,
		DisabledReason:     st.disabledReason,
		EndpointConfigured: st.endpointConfigured,
		EndpointHost:       st.endpointHost,
		EnvDisabled:        st.envDisabled,
		DebugMode:          st.debugMode,
		InstallID:          installID,
		SamplePayload:      sample,
	}
}

// Start launches the single background worker goroutine that emits startup, periodic 24h heartbeat,
// and queued product events. Safe to call once; subsequent calls are no-ops.
func (c *Client) Start(ctx context.Context) {
	if c == nil {
		return
	}
	c.lifeMu.Lock()
	if c.started || c.closed {
		c.lifeMu.Unlock()
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	runCtx, cancel := context.WithCancel(ctx)
	c.cancel = cancel
	c.started = true
	c.wg.Add(1)
	c.lifeMu.Unlock()

	go c.runLoop(runCtx)
}

// Close stops the background goroutine cleanly, cancels any in-flight telemetry HTTP request,
// flushes pending aggregated LLM usage/error buckets within a short bounded timeout,
// and waits for shutdown to complete. Safe to call multiple times.
func (c *Client) Close() {
	if c == nil {
		return
	}
	c.lifeMu.Lock()
	c.closed = true
	cancel := c.cancel
	c.lifeMu.Unlock()

	if cancel != nil {
		cancel()
	}
	c.stopOnce.Do(func() {
		close(c.stopCh)
	})
	c.wg.Wait()

	if c.llmAgg != nil && c.llmAgg.hasPending() {
		flushCtx, flushCancel := context.WithTimeout(context.Background(), c.shutdownFlushTimeout)
		defer flushCancel()
		c.flushLLM(flushCtx)
	}
}

func (c *Client) runLoop(ctx context.Context) {
	defer c.wg.Done()

	var startupCh <-chan time.Time
	var startupTimer *time.Timer
	if c.startupDelay <= 0 {
		ch := make(chan time.Time, 1)
		ch <- c.now()
		startupCh = ch
	} else {
		startupTimer = time.NewTimer(c.startupDelay)
		defer startupTimer.Stop()
		startupCh = startupTimer.C
	}

	hbTicker := time.NewTicker(c.heartbeatCheck)
	defer hbTicker.Stop()

	llmTicker := time.NewTicker(c.llmFlushPeriod)
	defer llmTicker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-c.stopCh:
			return
		case ev := <-c.queue:
			c.deliverEvent(ctx, ev)
		case <-startupCh:
			startupCh = nil
			c.sendStartupAndMaybeHeartbeat(ctx)
		case <-hbTicker.C:
			c.maybeSendHeartbeat(ctx)
		case <-llmTicker.C:
			c.flushLLM(ctx)
		}
	}
}

func (c *Client) sendStartupAndMaybeHeartbeat(ctx context.Context) {
	now := c.now().UTC()
	snap := c.takeSnapshot()
	st := c.evaluateState(snap.ConfigEnabled, snap.Version)
	if !st.effectiveActive {
		return
	}

	installID, err := c.store.getOrCreateInstallID(now.Unix())
	if err != nil || installID == "" {
		return
	}

	startPayload := EventPayload{
		Event:      EventAppStart,
		DistinctID: installID,
		Timestamp:  now.Format(time.RFC3339),
		Properties: c.buildSnapshotProperties(snap),
	}
	c.deliverWithState(ctx, st, startPayload)

	if ctx.Err() != nil {
		return
	}
	c.maybeSendHeartbeatWithSnapshot(ctx, now, snap, st, installID)
}

func (c *Client) maybeSendHeartbeat(ctx context.Context) {
	now := c.now().UTC()
	snap := c.takeSnapshot()
	st := c.evaluateState(snap.ConfigEnabled, snap.Version)
	if !st.effectiveActive {
		return
	}
	installID, err := c.store.getOrCreateInstallID(now.Unix())
	if err != nil || installID == "" {
		return
	}
	c.maybeSendHeartbeatWithSnapshot(ctx, now, snap, st, installID)
}

func (c *Client) maybeSendHeartbeatWithSnapshot(ctx context.Context, now time.Time, snap Snapshot, st effectiveState, installID string) {
	lastAt := c.store.getLastHeartbeatAt()
	if lastAt > 0 && now.Sub(time.Unix(lastAt, 0)) < c.heartbeatPeriod {
		return
	}

	hbPayload := EventPayload{
		Event:      EventHeartbeat,
		DistinctID: installID,
		Timestamp:  now.Format(time.RFC3339),
		Properties: c.buildSnapshotProperties(snap),
	}
	if c.deliverWithState(ctx, st, hbPayload) {
		_ = c.store.setLastHeartbeatAt(now.Unix())
	}
}

// TrackAgentAction non-blockingly enqueues a sanitized lapwing_agent_action event.
func (c *Client) TrackAgentAction(agentID, action string) {
	if c == nil {
		return
	}
	normAgent := NormalizeAgentID(agentID)
	normAction := NormalizeAgentAction(action)
	if normAgent == "" || normAction == "" {
		return
	}
	c.enqueueEvent(EventAgentAction, map[string]interface{}{
		"agent":  normAgent,
		"action": normAction,
	})
}

// TrackRouteSaved non-blockingly enqueues a sanitized lapwing_route_saved event (strategy + target count only).
func (c *Client) TrackRouteSaved(strategy string, targetCount int) {
	if c == nil {
		return
	}
	if targetCount < 0 {
		targetCount = 0
	}
	c.enqueueEvent(EventRouteSaved, map[string]interface{}{
		"strategy":     NormalizeRouteStrategy(strategy),
		"target_count": targetCount,
	})
}

// TrackCloudSync non-blockingly enqueues a sanitized lapwing_cloud_sync funnel event
// (see NormalizeCloudAction for supported actions).
func (c *Client) TrackCloudSync(action string) {
	if c == nil {
		return
	}
	normAction := NormalizeCloudAction(action)
	if normAction == "" {
		return
	}
	c.enqueueEvent(EventCloudSync, map[string]interface{}{
		"action": normAction,
	})
}

// TrackLLMRequest records a proxied LLM request into the bounded in-memory aggregator (O(1),
// non-blocking, zero SQLite/network I/O on the proxy hot path). Aggregated lapwing_llm_request
// and lapwing_llm_error events are flushed hourly, on explicit FlushLLM(), or on Close().
func (c *Client) TrackLLMRequest(ev LLMRequestEvent) {
	if c == nil || c.llmAgg == nil {
		return
	}
	select {
	case <-c.stopCh:
		return
	default:
	}
	snap := c.takeLiteSnapshot()
	st := c.evaluateState(snap.ConfigEnabled, snap.Version)
	if !st.effectiveActive {
		return
	}
	c.llmAgg.record(c.now().UTC(), ev)
}

// FlushLLM immediately flushes any pending aggregated LLM usage and error buckets.
// No-op when no LLM requests were recorded since the previous flush.
func (c *Client) FlushLLM() {
	if c == nil || c.llmAgg == nil || !c.llmAgg.hasPending() {
		return
	}
	timeout := c.httpTimeout
	if timeout < c.shutdownFlushTimeout {
		timeout = c.shutdownFlushTimeout
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	c.flushLLM(ctx)
}

func (c *Client) flushLLM(ctx context.Context) {
	if c == nil || c.llmAgg == nil {
		return
	}
	usageEntries, errorEntries := c.llmAgg.drain()
	if len(usageEntries) == 0 && len(errorEntries) == 0 {
		return
	}

	now := c.now().UTC()
	snap := c.takeLiteSnapshot()
	st := c.evaluateState(snap.ConfigEnabled, snap.Version)
	if !st.effectiveActive {
		return
	}
	installID, err := c.store.getOrCreateInstallID(now.Unix())
	if err != nil || installID == "" {
		return
	}

	ts := now.Format(time.RFC3339)

	for _, entry := range usageEntries {
		if ctx.Err() != nil {
			return
		}
		k := entry.key
		b := entry.bucket
		props := c.buildBaseProperties(snap)
		if k.ProviderName != "" {
			props["provider_name"] = k.ProviderName
		}
		if k.ProviderType != "" {
			props["provider_type"] = k.ProviderType
		}
		if k.Model != "" {
			props["model"] = k.Model
		}
		props["protocol"] = k.Protocol
		props["request_count"] = b.requestCount
		props["success_count"] = b.successCount
		props["error_count"] = b.errorCount
		props["stream_count"] = b.streamCount
		props["failover_count"] = b.failoverCount
		props["input_tokens"] = clampInt64ToInt(b.inputTokens, 0, maxSingleTokens)
		props["output_tokens"] = clampInt64ToInt(b.outputTokens, 0, maxSingleTokens)
		props["cached_tokens"] = clampInt64ToInt(b.cachedTokens, 0, maxSingleTokens)
		props["total_tokens"] = clampInt64ToInt(b.totalTokens, 0, maxTotalTokens)
		avgDur := roundedAvgInt64(b.durationSumMs, b.requestCount)
		if b.successCount > 0 {
			avgDur = roundedAvgInt64(b.successDurationSumMs, b.successCount)
		}
		props["duration_ms"] = avgDur
		if b.ttftCount > 0 {
			avgTTFT := roundedAvgInt64(b.ttftSumMs, b.ttftCount)
			if avgTTFT > avgDur {
				avgTTFT = avgDur
			}
			props["ttft_ms"] = avgTTFT
		} else {
			props["ttft_ms"] = 0
		}
		props["is_stream"] = b.streamCount > 0
		props["success"] = b.errorCount == 0
		props["failover_used"] = b.failoverCount > 0
		if !b.mixedStatusCode {
			props["status_code"] = b.statusCode
		}
		props["window_seconds"] = computeWindowSeconds(b.windowStartedAt, now)

		payload := EventPayload{
			Event:      EventLLMRequest,
			DistinctID: installID,
			Timestamp:  ts,
			Properties: SanitizeProperties(EventLLMRequest, props),
		}
		c.deliverWithState(ctx, st, payload)
	}

	for _, entry := range errorEntries {
		if ctx.Err() != nil {
			return
		}
		k := entry.key
		b := entry.bucket
		props := c.buildBaseProperties(snap)
		if k.ProviderName != "" {
			props["provider_name"] = k.ProviderName
		}
		if k.ProviderType != "" {
			props["provider_type"] = k.ProviderType
		}
		if k.Model != "" {
			props["model"] = k.Model
		}
		props["protocol"] = k.Protocol
		props["error_category"] = k.ErrorCategory
		if k.ErrorCode != "" {
			props["error_code"] = k.ErrorCode
		}
		props["status_code"] = k.StatusCode
		props["error_count"] = b.errorCount
		props["failover_count"] = b.failoverCount
		props["failover_used"] = b.failoverCount > 0
		props["is_stream"] = b.streamCount > 0
		props["success"] = false
		props["duration_ms"] = roundedAvgInt64(b.durationSumMs, b.errorCount)
		props["window_seconds"] = computeWindowSeconds(b.windowStartedAt, now)

		payload := EventPayload{
			Event:      EventLLMError,
			DistinctID: installID,
			Timestamp:  ts,
			Properties: SanitizeProperties(EventLLMError, props),
		}
		c.deliverWithState(ctx, st, payload)
	}
}

func (c *Client) enqueueEvent(event string, extra map[string]interface{}) {
	if !IsAllowedEvent(event) {
		return
	}
	select {
	case <-c.stopCh:
		return
	default:
	}
	now := c.now().UTC()
	snap := c.takeLiteSnapshot()
	st := c.evaluateState(snap.ConfigEnabled, snap.Version)
	if !st.effectiveActive {
		return
	}
	installID, err := c.store.getOrCreateInstallID(now.Unix())
	if err != nil || installID == "" {
		return
	}

	props := c.buildBaseProperties(snap)
	for k, v := range extra {
		props[k] = v
	}
	payload := EventPayload{
		Event:      event,
		DistinctID: installID,
		Timestamp:  now.Format(time.RFC3339),
		Properties: SanitizeProperties(event, props),
	}

	select {
	case <-c.stopCh:
		return
	case c.queue <- payload:
	default:
		// Drop silently when queue is full; telemetry must never block caller paths.
	}
}

func (c *Client) deliverEvent(ctx context.Context, payload EventPayload) {
	snap := c.takeLiteSnapshot()
	st := c.evaluateState(snap.ConfigEnabled, snap.Version)
	if !st.effectiveActive {
		return
	}
	c.deliverWithState(ctx, st, payload)
}

func isRunningUnderGoTest() bool {
	return flag.Lookup("test.v") != nil
}

func (c *Client) deliverWithState(ctx context.Context, st effectiveState, payload EventPayload) bool {
	if !st.effectiveActive || !IsAllowedEvent(payload.Event) || !IsValidUUID(payload.DistinctID) {
		return false
	}
	payload.Properties = SanitizeProperties(payload.Event, payload.Properties)

	body, err := json.Marshal(payload)
	if err != nil {
		return false
	}

	if st.debugMode {
		c.debugLog("[Telemetry][DEBUG] %s", string(body))
		return true
	}

	if !st.endpointConfigured || st.postURL == "" {
		return false
	}

	// Hard test isolation guard: go test must never emit live traffic to non-loopback hosts.
	if isRunningUnderGoTest() && !isLoopbackURL(st.postURL) {
		return false
	}

	reqCtx, cancel := context.WithTimeout(ctx, c.httpTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, st.postURL, bytes.NewReader(body))
	if err != nil {
		return false
	}
	uaVersion := c.getVersion()
	if pv, ok := payload.Properties["version"].(string); ok && pv != "" {
		uaVersion = pv
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Lapwing/"+uaVersion)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))

	return resp.StatusCode >= 200 && resp.StatusCode < 300
}
