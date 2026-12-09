package telemetry

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"flag"
	"io"
	"log"
	"net"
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
	defaultStartupDelay      = 5 * time.Second
	defaultStartupRetryDelay = 30 * time.Second
	defaultProductRetryDelay = 30 * time.Second
	defaultHeartbeatCheck    = 1 * time.Hour
	defaultHeartbeatPeriod   = 24 * time.Hour
	defaultHTTPTimeout       = 10 * time.Second
	eventQueueCapacity       = 128
	llmFlushConcurrency      = 4
	maxStartupAttempts       = 3
	maxProductEventAttempts  = 3
	maxPendingProductRetries = 64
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
	Event      string `json:"event"`
	DistinctID string `json:"distinct_id"`
	// UUID is the stable per-event identifier (ingestion insert_id). Retries
	// of the same logical event reuse it so the pipeline can deduplicate
	// deliveries that timed out locally but were already received.
	UUID       string                 `json:"uuid,omitempty"`
	Timestamp  string                 `json:"timestamp"`
	Properties map[string]interface{} `json:"properties"`
}

// newEventUUID returns a fresh random UUID for a new logical event, or ""
// when the entropy source fails (the event is then sent without a dedupe
// key, matching pre-uuid behavior).
func newEventUUID() string {
	id, err := NewUUIDv4()
	if err != nil {
		return ""
	}
	return id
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
	StartupRetryDelay    time.Duration
	ProductRetryDelay    time.Duration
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
	directMu             sync.Mutex
	directClient         *http.Client
	directTransport      *http.Transport
	endpoint             string
	snapshotFn           SnapshotFunc
	liteSnapshotFn       SnapshotFunc
	startupDelay         time.Duration
	startupRetryDelay    time.Duration
	productRetryDelay    time.Duration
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

	queue          chan EventPayload
	stopCh         chan struct{}
	stopOnce       sync.Once
	canceledMu     sync.Mutex
	canceledEvents []EventPayload
	productRetries []retryEvent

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

	startupRetryDelay := opts.StartupRetryDelay
	if startupRetryDelay <= 0 {
		startupRetryDelay = defaultStartupRetryDelay
	}

	productRetryDelay := opts.ProductRetryDelay
	if productRetryDelay <= 0 {
		productRetryDelay = defaultProductRetryDelay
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
		startupRetryDelay:    startupRetryDelay,
		productRetryDelay:    productRetryDelay,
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
		UUID:       newEventUUID(),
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
// drains queued product events and flushes pending aggregated LLM usage/error buckets within
// a short bounded timeout, and waits for shutdown to complete. Safe to call multiple times.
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

	queued := c.drainQueue()
	hasLLM := c.llmAgg != nil && c.llmAgg.hasPending()
	if len(queued) > 0 || hasLLM {
		flushCtx, flushCancel := context.WithTimeout(context.Background(), c.shutdownFlushTimeout)
		defer flushCancel()
		if len(queued) > 0 {
			c.flushQueuedEvents(flushCtx, queued)
		}
		if hasLLM && flushCtx.Err() == nil {
			c.flushLLM(flushCtx, false)
		}
	}

	c.directMu.Lock()
	if c.directTransport != nil {
		c.directTransport.CloseIdleConnections()
	}
	c.directMu.Unlock()
}

func (c *Client) drainQueue() []EventPayload {
	c.canceledMu.Lock()
	out := c.canceledEvents
	c.canceledEvents = nil
	retries := c.productRetries
	c.productRetries = nil
	c.canceledMu.Unlock()
	for _, r := range retries {
		out = append(out, r.payload)
	}
	for {
		select {
		case ev := <-c.queue:
			out = append(out, ev)
		default:
			return out
		}
	}
}

func (c *Client) enqueueProductRetries(entries []retryEvent) {
	if len(entries) == 0 {
		return
	}
	c.canceledMu.Lock()
	defer c.canceledMu.Unlock()
	for _, entry := range entries {
		if entry.attempts >= maxProductEventAttempts {
			continue
		}
		c.productRetries = append(c.productRetries, entry)
	}
	if overflow := len(c.productRetries) - maxPendingProductRetries; overflow > 0 {
		copy(c.productRetries, c.productRetries[overflow:])
		for i := maxPendingProductRetries; i < len(c.productRetries); i++ {
			c.productRetries[i] = retryEvent{}
		}
		c.productRetries = c.productRetries[:maxPendingProductRetries]
	}
}

func (c *Client) popProductRetries() []retryEvent {
	c.canceledMu.Lock()
	out := c.productRetries
	c.productRetries = nil
	c.canceledMu.Unlock()
	return out
}

func (c *Client) appendCanceledEvents(events ...EventPayload) {
	if len(events) == 0 {
		return
	}
	c.canceledMu.Lock()
	c.canceledEvents = append(c.canceledEvents, events...)
	c.canceledMu.Unlock()
}

func (c *Client) flushQueuedEvents(ctx context.Context, events []EventPayload) {
	if len(events) == 0 {
		return
	}
	snap := c.takeLiteSnapshot()
	st := c.evaluateState(snap.ConfigEnabled, snap.Version)
	if !st.effectiveActive {
		return
	}
	workers := llmFlushConcurrency
	if len(events) < workers {
		workers = len(events)
	}
	jobs := make(chan EventPayload, len(events))
	for _, ev := range events {
		jobs <- ev
	}
	close(jobs)

	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func() {
			defer wg.Done()
			for ev := range jobs {
				if ctx.Err() != nil {
					return
				}
				c.deliverWithState(ctx, st, ev)
			}
		}()
	}
	wg.Wait()
}

type startupRetryState struct {
	attempts     int
	startPending *EventPayload
	hbPending    *EventPayload
	hbTimestamp  int64
}

func (c *Client) startupRetryDelayFor(completedAttempts int) time.Duration {
	if completedAttempts <= 1 {
		return c.startupRetryDelay
	}
	return c.startupRetryDelay * 4
}

func (c *Client) productRetryDelayFor(completedAttempts int) time.Duration {
	if completedAttempts <= 1 {
		return c.productRetryDelay
	}
	return c.productRetryDelay * 2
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

	var (
		startupState      startupRetryState
		startupRetryTimer *time.Timer
		startupRetryCh    <-chan time.Time
	)
	stopStartupRetry := func() {
		if startupRetryTimer != nil {
			startupRetryTimer.Stop()
			startupRetryTimer = nil
		}
		startupRetryCh = nil
	}
	defer stopStartupRetry()
	armStartupRetry := func() {
		if (startupState.startPending == nil && startupState.hbPending == nil) ||
			startupState.attempts >= maxStartupAttempts ||
			ctx.Err() != nil {
			startupState.startPending = nil
			startupState.hbPending = nil
			stopStartupRetry()
			return
		}
		stopStartupRetry()
		startupRetryTimer = time.NewTimer(c.startupRetryDelayFor(startupState.attempts))
		startupRetryCh = startupRetryTimer.C
	}

	var (
		productRetryTimer *time.Timer
		productRetryCh    <-chan time.Time
	)
	stopProductRetry := func() {
		if productRetryTimer != nil {
			productRetryTimer.Stop()
			productRetryTimer = nil
		}
		productRetryCh = nil
	}
	defer stopProductRetry()
	armProductRetry := func(completedAttempts int) {
		if productRetryTimer != nil || ctx.Err() != nil {
			return
		}
		productRetryTimer = time.NewTimer(c.productRetryDelayFor(completedAttempts))
		productRetryCh = productRetryTimer.C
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
			ok, retryable := c.deliverEventResult(ctx, ev)
			if !ok {
				if ctx.Err() != nil {
					c.appendCanceledEvents(ev)
				} else if retryable && maxProductEventAttempts > 1 {
					c.enqueueProductRetries([]retryEvent{{payload: ev, attempts: 1}})
					armProductRetry(1)
				}
			}
		case <-productRetryCh:
			stopProductRetry()
			if nextAttempt := c.flushProductRetries(ctx); nextAttempt > 0 {
				armProductRetry(nextAttempt)
			}
		case <-startupCh:
			startupCh = nil
			c.attemptStartupAndMaybeHeartbeat(ctx, &startupState)
			armStartupRetry()
		case <-startupRetryCh:
			stopStartupRetry()
			c.attemptStartupAndMaybeHeartbeat(ctx, &startupState)
			armStartupRetry()
		case <-hbTicker.C:
			c.maybeSendHeartbeat(ctx)
		case <-llmTicker.C:
			c.flushLLM(ctx, true)
		}
	}
}

func (c *Client) flushProductRetries(ctx context.Context) int {
	batch := c.popProductRetries()
	if len(batch) == 0 {
		return 0
	}
	snap := c.takeLiteSnapshot()
	st := c.evaluateState(snap.ConfigEnabled, snap.Version)
	if !st.effectiveActive {
		return 0
	}

	var (
		remaining   []retryEvent
		maxAttempts int
	)
	flushCanceled := func(pending []retryEvent) {
		for _, r := range remaining {
			c.appendCanceledEvents(r.payload)
		}
		for _, rest := range pending {
			c.appendCanceledEvents(rest.payload)
		}
	}

	for i, item := range batch {
		if ctx.Err() != nil {
			flushCanceled(batch[i:])
			return 0
		}
		ok, retryable := c.deliverWithStateResult(ctx, st, item.payload)
		if ok {
			continue
		}
		if ctx.Err() != nil {
			flushCanceled(batch[i:])
			return 0
		}
		nextAttempts := item.attempts + 1
		if retryable && nextAttempts < maxProductEventAttempts {
			remaining = append(remaining, retryEvent{
				payload:  item.payload,
				attempts: nextAttempts,
			})
			if nextAttempts > maxAttempts {
				maxAttempts = nextAttempts
			}
		}
	}

	if len(remaining) > 0 {
		c.enqueueProductRetries(remaining)
	}
	return maxAttempts
}

func (c *Client) attemptStartupAndMaybeHeartbeat(ctx context.Context, state *startupRetryState) {
	now := c.now().UTC()
	snap := c.takeSnapshot()
	st := c.evaluateState(snap.ConfigEnabled, snap.Version)
	if !st.effectiveActive {
		state.startPending = nil
		state.hbPending = nil
		return
	}

	if state.attempts == 0 {
		installID, err := c.store.getOrCreateInstallID(now.Unix())
		if err != nil || installID == "" {
			return
		}
		props := c.buildSnapshotProperties(snap)
		startPayload := EventPayload{
			Event:      EventAppStart,
			DistinctID: installID,
			UUID:       newEventUUID(),
			Timestamp:  now.Format(time.RFC3339),
			Properties: props,
		}
		state.startPending = &startPayload

		lastAt := c.store.getLastHeartbeatAt()
		if lastAt <= 0 || now.Sub(time.Unix(lastAt, 0)) >= c.heartbeatPeriod {
			hbPayload := EventPayload{
				Event:      EventHeartbeat,
				DistinctID: installID,
				UUID:       newEventUUID(),
				Timestamp:  now.Format(time.RFC3339),
				Properties: props,
			}
			state.hbPending = &hbPayload
			state.hbTimestamp = now.Unix()
		}
	}

	state.attempts++

	if state.startPending != nil {
		ok, retryable := c.deliverWithStateResult(ctx, st, *state.startPending)
		if ok || !retryable || state.attempts >= maxStartupAttempts {
			state.startPending = nil
		}
	}

	if ctx.Err() != nil {
		return
	}

	if state.hbPending != nil {
		lastAt := c.store.getLastHeartbeatAt()
		if lastAt > 0 && now.Sub(time.Unix(lastAt, 0)) < c.heartbeatPeriod {
			state.hbPending = nil
			return
		}
		ok, retryable := c.deliverWithStateResult(ctx, st, *state.hbPending)
		if ok {
			_ = c.store.setLastHeartbeatAt(state.hbTimestamp)
			state.hbPending = nil
		} else if !retryable || state.attempts >= maxStartupAttempts {
			state.hbPending = nil
		}
	}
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
		UUID:       newEventUUID(),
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
	// Allow enough budget for a proxy timeout plus a single direct fallback attempt.
	timeout := c.httpTimeout * 2
	if timeout < c.shutdownFlushTimeout {
		timeout = c.shutdownFlushTimeout
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	c.flushLLM(ctx, true)
}

func (c *Client) flushLLM(ctx context.Context, requeueOnFailure bool) {
	if c == nil || c.llmAgg == nil {
		return
	}
	usageEntries, errorEntries, pendingRetries := c.llmAgg.drain()
	if len(usageEntries) == 0 && len(errorEntries) == 0 && len(pendingRetries) == 0 {
		return
	}

	now := c.now().UTC()
	snap := c.takeLiteSnapshot()
	st := c.evaluateState(snap.ConfigEnabled, snap.Version)
	if !st.effectiveActive {
		return
	}

	var installID string
	if len(usageEntries) > 0 || len(errorEntries) > 0 {
		var err error
		installID, err = c.store.getOrCreateInstallID(now.Unix())
		if err != nil || installID == "" {
			usageEntries = nil
			errorEntries = nil
			if len(pendingRetries) == 0 {
				return
			}
		}
	}

	ts := now.Format(time.RFC3339)

	type flushJob struct {
		payload  EventPayload
		attempts int
	}
	usageJobs := make([]flushJob, 0, len(usageEntries)+len(pendingRetries))
	errorJobs := make([]flushJob, 0, len(errorEntries))

	// Replay failed immutable payloads first with their original uuid, timestamp,
	// distinct_id, and window properties intact.
	for _, r := range pendingRetries {
		job := flushJob{
			payload:  r.payload,
			attempts: r.attempts,
		}
		if r.payload.Event == EventLLMError {
			errorJobs = append(errorJobs, job)
		} else {
			usageJobs = append(usageJobs, job)
		}
	}

	for _, entry := range usageEntries {
		k := entry.key
		b := entry.bucket
		props := c.buildBaseProperties(snap)
		if k.ProviderName != "" {
			props["provider_name"] = k.ProviderName
		}
		if k.ProviderType != "" {
			props["provider_type"] = k.ProviderType
		}
		if k.ProviderSource != "" {
			props["provider_source"] = k.ProviderSource
		}
		if k.Agent != "" {
			props["agent"] = k.Agent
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

		usageJobs = append(usageJobs, flushJob{
			payload: EventPayload{
				Event:      EventLLMRequest,
				DistinctID: installID,
				UUID:       newEventUUID(),
				Timestamp:  ts,
				Properties: SanitizeProperties(EventLLMRequest, props),
			},
		})
	}

	for _, entry := range errorEntries {
		k := entry.key
		b := entry.bucket
		props := c.buildBaseProperties(snap)
		if k.ProviderName != "" {
			props["provider_name"] = k.ProviderName
		}
		if k.ProviderType != "" {
			props["provider_type"] = k.ProviderType
		}
		if k.ProviderSource != "" {
			props["provider_source"] = k.ProviderSource
		}
		if k.Agent != "" {
			props["agent"] = k.Agent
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

		errorJobs = append(errorJobs, flushJob{
			payload: EventPayload{
				Event:      EventLLMError,
				DistinctID: installID,
				UUID:       newEventUUID(),
				Timestamp:  ts,
				Properties: SanitizeProperties(EventLLMError, props),
			},
		})
	}

	var failedRetries []retryEvent

	runPhase := func(phaseJobs []flushJob) {
		if len(phaseJobs) == 0 {
			return
		}
		if ctx.Err() != nil {
			if requeueOnFailure {
				for _, j := range phaseJobs {
					if j.attempts < maxFlushAttempts {
						failedRetries = append(failedRetries, retryEvent{
							payload:  j.payload,
							attempts: j.attempts,
						})
					}
				}
			}
			return
		}

		delivered := make([]bool, len(phaseJobs))
		attempted := make([]bool, len(phaseJobs))
		nonRetryable := make([]bool, len(phaseJobs))
		workers := llmFlushConcurrency
		if len(phaseJobs) < workers {
			workers = len(phaseJobs)
		}
		type indexedJob struct {
			idx int
			job flushJob
		}
		jobCh := make(chan indexedJob, len(phaseJobs))
		for i, j := range phaseJobs {
			jobCh <- indexedJob{idx: i, job: j}
		}
		close(jobCh)

		var wg sync.WaitGroup
		wg.Add(workers)
		for i := 0; i < workers; i++ {
			go func() {
				defer wg.Done()
				for item := range jobCh {
					if ctx.Err() != nil {
						continue
					}
					attempted[item.idx] = true
					ok, retryable := c.deliverWithStateResult(ctx, st, item.job.payload)
					if ok {
						delivered[item.idx] = true
					} else if !retryable {
						nonRetryable[item.idx] = true
					}
				}
			}()
		}
		wg.Wait()

		if requeueOnFailure {
			for i, j := range phaseJobs {
				if delivered[i] || nonRetryable[i] {
					continue
				}
				nextAttempts := j.attempts
				if attempted[i] {
					nextAttempts++
				}
				if nextAttempts < maxFlushAttempts {
					failedRetries = append(failedRetries, retryEvent{
						payload:  j.payload,
						attempts: nextAttempts,
					})
				}
			}
		}
	}

	runPhase(usageJobs)
	runPhase(errorJobs)

	if requeueOnFailure && len(failedRetries) > 0 {
		c.llmAgg.requeueRetries(failedRetries)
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
		UUID:       newEventUUID(),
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

func (c *Client) deliverEventResult(ctx context.Context, payload EventPayload) (ok bool, retryable bool) {
	snap := c.takeLiteSnapshot()
	st := c.evaluateState(snap.ConfigEnabled, snap.Version)
	if !st.effectiveActive {
		return true, false
	}
	return c.deliverWithStateResult(ctx, st, payload)
}

func isRetryableHTTPStatus(statusCode int) bool {
	return statusCode == http.StatusRequestTimeout ||
		statusCode == http.StatusTooManyRequests ||
		statusCode >= http.StatusInternalServerError
}

func isRunningUnderGoTest() bool {
	return flag.Lookup("test.v") != nil
}

func usesConfiguredProxy(tr http.RoundTripper, req *http.Request) bool {
	if req == nil {
		return false
	}
	var ht *http.Transport
	switch t := tr.(type) {
	case *http.Transport:
		ht = t
	case interface{ Current() *http.Transport }:
		ht = t.Current()
	}
	if ht == nil || ht.Proxy == nil {
		return false
	}
	pURL, err := ht.Proxy(req)
	return err == nil && pURL != nil
}

func (c *Client) directHTTPClient() *http.Client {
	c.directMu.Lock()
	defer c.directMu.Unlock()
	if c.directClient == nil {
		c.directTransport = &http.Transport{
			Proxy: nil,
			DialContext: (&net.Dialer{
				Timeout:   5 * time.Second,
				KeepAlive: 30 * time.Second,
			}).DialContext,
			ForceAttemptHTTP2:   true,
			IdleConnTimeout:     30 * time.Second,
			TLSHandshakeTimeout: 8 * time.Second,
		}
		c.directClient = &http.Client{
			Transport: c.directTransport,
			Timeout:   c.httpTimeout,
		}
	}
	return c.directClient
}

func (c *Client) deliverWithState(ctx context.Context, st effectiveState, payload EventPayload) bool {
	ok, _ := c.deliverWithStateResult(ctx, st, payload)
	return ok
}

func (c *Client) deliverWithStateResult(ctx context.Context, st effectiveState, payload EventPayload) (ok bool, retryable bool) {
	if !st.effectiveActive || !IsAllowedEvent(payload.Event) || !IsValidUUID(payload.DistinctID) {
		return false, false
	}
	payload.Properties = SanitizeProperties(payload.Event, payload.Properties)

	body, err := json.Marshal(payload)
	if err != nil {
		return false, false
	}

	if st.debugMode {
		c.debugLog("[Telemetry][DEBUG] %s", string(body))
		return true, false
	}

	if !st.endpointConfigured || st.postURL == "" {
		return false, false
	}

	// Hard test isolation guard: go test must never emit live traffic to non-loopback hosts.
	if isRunningUnderGoTest() && !isLoopbackURL(st.postURL) {
		return false, false
	}

	uaVersion := c.getVersion()
	if pv, ok := payload.Properties["version"].(string); ok && pv != "" {
		uaVersion = pv
	}

	buildReq := func(rctx context.Context) (*http.Request, error) {
		req, reqErr := http.NewRequestWithContext(rctx, http.MethodPost, st.postURL, bytes.NewReader(body))
		if reqErr != nil {
			return nil, reqErr
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", "Lapwing/"+uaVersion)
		return req, nil
	}

	attemptTimeout := c.httpTimeout
	usingProxy := false
	if probeReq, probeErr := buildReq(ctx); probeErr == nil {
		usingProxy = usesConfiguredProxy(c.httpClient.Transport, probeReq)
	}
	if usingProxy {
		// When the parent context has a tight deadline (such as Close()'s 3s shutdown flush),
		// cap the proxied attempt to half the remaining budget so a hanging proxy still
		// leaves room for the single direct fallback attempt.
		if deadline, hasDeadline := ctx.Deadline(); hasDeadline {
			if remaining := time.Until(deadline); remaining > 0 && remaining <= attemptTimeout {
				if half := remaining / 2; half >= 50*time.Millisecond {
					attemptTimeout = half
				}
			}
		}
	}

	reqCtx, cancel := context.WithTimeout(ctx, attemptTimeout)
	defer cancel()

	req, err := buildReq(reqCtx)
	if err != nil {
		return false, false
	}

	resp, err := c.httpClient.Do(req)
	if err != nil && ctx.Err() == nil && usingProxy {
		// If a configured/system proxy is unreachable or timed out while the parent
		// context is still active, fall back once to a direct connection.
		directCtx, directCancel := context.WithTimeout(ctx, c.httpTimeout)
		defer directCancel()
		if directReq, reqErr := buildReq(directCtx); reqErr == nil {
			resp, err = c.directHTTPClient().Do(directReq)
		}
	}
	if err != nil {
		return false, true
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return true, false
	}
	return false, isRetryableHTTPStatus(resp.StatusCode)
}
