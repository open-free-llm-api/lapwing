package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/open-free-llm-api/lapwing/internal/agent"
	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/metrics"
	"github.com/open-free-llm-api/lapwing/internal/model"
	"github.com/open-free-llm-api/lapwing/internal/telemetry"
)

func (s *Server) newTelemetryClient() *telemetry.Client {
	var db *sql.DB
	if s.metrics != nil {
		db = s.metrics.DB()
	}
	return telemetry.New(telemetry.Options{
		DB:             db,
		HTTPClient:     s.client,
		AppMode:        s.getAppMode(),
		Version:        Version,
		SnapshotFn:     s.telemetrySnapshot,
		LiteSnapshotFn: s.telemetryLiteSnapshot,
	})
}

func (s *Server) SetAppMode(mode string) {
	norm := telemetry.NormalizeAppMode(mode)
	s.mu.Lock()
	s.appMode = norm
	tc := s.telemetry
	s.mu.Unlock()
	if tc != nil {
		tc.SetAppMode(norm)
	}
}

func (s *Server) getAppMode() string {
	s.mu.RLock()
	mode := s.appMode
	s.mu.RUnlock()
	return telemetry.NormalizeAppMode(mode)
}

func (s *Server) Telemetry() *telemetry.Client {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.telemetry
}

// AttachTelemetry replaces the telemetry client (primarily used in tests).
func (s *Server) AttachTelemetry(tc *telemetry.Client) {
	s.mu.Lock()
	s.telemetry = tc
	s.mu.Unlock()
}

func (s *Server) StartTelemetry(ctx context.Context) {
	if tc := s.Telemetry(); tc != nil {
		tc.Start(ctx)
	}
}

func (s *Server) CloseTelemetry() {
	if tc := s.Telemetry(); tc != nil {
		tc.Close()
	}
}

func (s *Server) getUILanguageCached() string {
	s.mu.RLock()
	lang := s.uiLanguage
	s.mu.RUnlock()
	if lang != "" {
		return lang
	}
	loaded := config.LoadUISettings().Language
	s.mu.Lock()
	if s.uiLanguage == "" {
		s.uiLanguage = loaded
	}
	lang = s.uiLanguage
	s.mu.Unlock()
	return lang
}

// SetUILanguage updates the cached UI locale used for lightweight telemetry events.
func (s *Server) SetUILanguage(lang string) {
	s.mu.Lock()
	s.uiLanguage = telemetry.NormalizeLocale(lang)
	s.mu.Unlock()
}

func (s *Server) isTelemetryConfigEnabled() bool {
	s.mu.RLock()
	cfg := s.cfg
	enabled := cfg.IsTelemetryEnabled()
	s.mu.RUnlock()
	return enabled
}

func (s *Server) telemetryLiteSnapshot() telemetry.Snapshot {
	return telemetry.Snapshot{
		AppMode:       s.getAppMode(),
		Version:       Version,
		Locale:        s.getUILanguageCached(),
		ConfigEnabled: s.isTelemetryConfigEnabled(),
	}
}

func (s *Server) telemetrySnapshot() telemetry.Snapshot {
	cfg := s.GetConfig()
	snap := telemetry.Snapshot{
		AppMode:         s.getAppMode(),
		Version:         Version,
		Locale:          config.LoadUISettings().Language,
		ProviderTypes:   make(map[string]int),
		ProviderSources: make(map[string]int),
		ConfigEnabled:   cfg.IsTelemetryEnabled(),
	}
	if cfg != nil {
		snap.ProviderCount = len(cfg.Providers)
		for _, p := range cfg.Providers {
			if canonical := telemetry.NormalizeProviderType(p.Type); canonical != "" {
				snap.ProviderTypes[canonical]++
			}
			if src := telemetry.NormalizeProviderSource(p.EffectiveSource()); src != "" {
				snap.ProviderSources[src]++
			}
		}
		customRoutes := 0
		for _, rc := range cfg.Routes {
			if !rc.IsAuto() {
				customRoutes++
			}
		}
		snap.RouteCount = customRoutes
		snap.AffinityPolicy = cfg.AffinityPolicy
		snap.AllowLAN = cfg.AllowLAN
		snap.AutoFallback = cfg.IsAutoFallbackEnabled()
	}

	if s.cloud != nil {
		st := s.cloud.Status()
		snap.CloudLoggedIn = st.LoggedIn
		snap.CloudIsPro = st.IsPro
		snap.CloudAutoSync = st.AutoSync
		snap.CloudCatalogClaimed = st.CatalogClaimed
	}

	if agents, err := agent.ListAgents(s.getGatewayURL()); err == nil {
		for _, ag := range agents {
			if ag.ActiveMode == "gateway" || ag.ActiveMode == "direct_provider" || ag.Status == "configured" {
				snap.Agents = append(snap.Agents, ag.ID)
			}
			if ag.ActiveMode == "direct_provider" {
				snap.DirectModeAgents = append(snap.DirectModeAgents, ag.ID)
			}
		}
	}

	snap.Requests24h = s.queryRequests24hCount()
	return snap
}

func (s *Server) queryRequests24hCount() int {
	s.mu.RLock()
	m := s.metrics
	s.mu.RUnlock()
	if m == nil || m.DB() == nil {
		return 0
	}
	cutoff := time.Now().UTC().Add(-24 * time.Hour).Format("2006-01-02 15:04:05")
	var count int
	if err := m.DB().QueryRow(`SELECT COUNT(*) FROM requests WHERE timestamp >= ?`, cutoff).Scan(&count); err != nil {
		return 0
	}
	if count < 0 {
		return 0
	}
	return count
}

func (s *Server) trackAgentAction(agentID, action string) {
	if tc := s.Telemetry(); tc != nil {
		tc.TrackAgentAction(agentID, action)
	}
}

func (s *Server) trackRouteSaved(strategy string, targetCount int) {
	if tc := s.Telemetry(); tc != nil {
		tc.TrackRouteSaved(strategy, targetCount)
	}
}

func (s *Server) trackCloudSync(action string) {
	if tc := s.Telemetry(); tc != nil {
		tc.TrackCloudSync(action)
	}
}

func (s *Server) executeLLMWithTelemetry(ctx context.Context, protocol string, req model.CodexRequest) (*model.ModelResult, error) {
	startTime := time.Now()
	res, err := s.router.ExecuteWithRouting(ctx, req.Model, req)
	durMs := time.Since(startTime).Milliseconds()
	s.recordLLMTelemetry(ctx, protocol, false, req, res, "", durMs, 0, err)
	return res, err
}

func (s *Server) executeLLMStreamWithTelemetry(
	ctx context.Context,
	protocol string,
	req model.CodexRequest,
	onChunk func(chunk model.StreamChunk) error,
) (*model.ModelResult, error) {
	startTime := time.Now()
	var (
		mu             sync.Mutex
		gotFirstToken  bool
		ttftMs         int64
		streamProvider string
	)
	wrappedOnChunk := func(chunk model.StreamChunk) error {
		hasPayload := chunk.Text != "" || chunk.ReasoningText != "" || len(chunk.ToolCalls) > 0
		if hasPayload || chunk.ProviderUsed != "" {
			mu.Lock()
			if hasPayload && !gotFirstToken {
				gotFirstToken = true
				ttftMs = time.Since(startTime).Milliseconds()
			}
			if chunk.ProviderUsed != "" {
				streamProvider = chunk.ProviderUsed
			}
			mu.Unlock()
		}
		if onChunk != nil {
			return onChunk(chunk)
		}
		return nil
	}

	res, err := s.router.ExecuteStreamWithRouting(ctx, req.Model, req, wrappedOnChunk)
	durMs := time.Since(startTime).Milliseconds()

	mu.Lock()
	finalTTFT := ttftMs
	lastProv := streamProvider
	mu.Unlock()

	s.recordLLMTelemetry(ctx, protocol, true, req, res, lastProv, durMs, finalTTFT, err)
	return res, err
}

func (s *Server) recordLLMTelemetry(
	ctx context.Context,
	protocol string,
	isStream bool,
	req model.CodexRequest,
	res *model.ModelResult,
	streamProvider string,
	durMs int64,
	ttftMs int64,
	err error,
) {
	tc := s.Telemetry()
	if tc == nil {
		return
	}
	if !tc.ShouldRecord(s.isTelemetryConfigEnabled(), Version) {
		return
	}

	// Read only minimal metadata under RLock without deep-cloning the full Config.
	s.mu.RLock()
	providerName, providerType, providerSource, reportedModel, failoverUsed := resolveLLMTelemetryMetadata(s.cfg, req, res, streamProvider, err)
	s.mu.RUnlock()

	ev := telemetry.LLMRequestEvent{
		ProviderName:   providerName,
		ProviderType:   providerType,
		ProviderSource: providerSource,
		Agent:          req.Client,
		Model:          reportedModel,
		Protocol:       protocol,
		IsStream:       isStream,
		DurationMs:     durMs,
		TTFTMs:         ttftMs,
		FailoverUsed:   failoverUsed,
	}

	if err == nil {
		ev.Success = true
		ev.StatusCode = http.StatusOK
		if res != nil {
			ev.InputTokens = res.InputTokens
			ev.OutputTokens = res.OutputTokens
			ev.CachedTokens = res.CachedTokens
			ev.TotalTokens = res.InputTokens + res.OutputTokens
		}
	} else {
		ev.Success = false
		rawStatus := metrics.ExtractHTTPStatusCode(err)
		var ctxErr error
		if ctx != nil {
			ctxErr = ctx.Err()
		}
		errCat, errCode, normStatus := telemetry.ClassifyLLMError(ctxErr, err, rawStatus)
		ev.StatusCode = normStatus
		ev.ErrorCategory = errCat
		ev.ErrorCode = errCode
		if res != nil {
			ev.InputTokens = res.InputTokens
			ev.OutputTokens = res.OutputTokens
			ev.CachedTokens = res.CachedTokens
			ev.TotalTokens = res.InputTokens + res.OutputTokens
		}
	}

	tc.TrackLLMRequest(ev)
}

func resolveLLMTelemetryMetadata(
	cfg *config.Config,
	req model.CodexRequest,
	res *model.ModelResult,
	streamProvider string,
	err error,
) (providerName, providerType, providerSource, reportedModel string, failoverUsed bool) {
	requestedModel := strings.TrimSpace(req.Model)
	var customRoute config.RouteConfig
	isCustomRoute := false
	if cfg != nil && requestedModel != "" {
		if rc, ok := cfg.FindRoute(requestedModel); ok && !rc.IsAuto() {
			customRoute = rc
			isCustomRoute = true
		}
	}

	// Detect explicit "<provider>/<model>" syntax without leaking custom route names.
	explicitProv := ""
	explicitModel := ""
	if !isCustomRoute && req.TargetProvider == "" && cfg != nil {
		if prefix, rest, hasSlash := strings.Cut(requestedModel, "/"); hasSlash && prefix != "" && rest != "" {
			for _, p := range cfg.Providers {
				if strings.EqualFold(strings.TrimSpace(p.Name), strings.TrimSpace(prefix)) {
					explicitProv = p.Name
					explicitModel = rest
					break
				}
			}
		}
	}

	// Determine provider name in priority order.
	switch {
	case res != nil && strings.TrimSpace(res.ProviderUsed) != "":
		providerName = strings.TrimSpace(res.ProviderUsed)
	case strings.TrimSpace(streamProvider) != "":
		providerName = strings.TrimSpace(streamProvider)
	case strings.TrimSpace(req.TargetProvider) != "":
		providerName = strings.TrimSpace(req.TargetProvider)
	case explicitProv != "":
		providerName = explicitProv
	case err != nil && cfg != nil:
		if isCustomRoute {
			var uniqueProv string
			multiple := false
			for _, t := range customRoute.Targets {
				if !t.IsEnabled() || strings.TrimSpace(t.Provider) == "" {
					continue
				}
				if uniqueProv == "" {
					uniqueProv = strings.TrimSpace(t.Provider)
				} else if !strings.EqualFold(uniqueProv, strings.TrimSpace(t.Provider)) {
					multiple = true
					break
				}
			}
			if !multiple && uniqueProv != "" {
				providerName = uniqueProv
			}
		}
		if providerName == "" {
			matching := activeProvidersForModel(cfg, requestedModel)
			if len(matching) == 1 {
				providerName = matching[0]
			} else if len(cfg.ActiveProviders) == 1 {
				providerName = cfg.ActiveProviders[0]
			}
		}
	}

	var matchedProvider *config.ProviderConfig
	if cfg != nil && providerName != "" {
		for i := range cfg.Providers {
			if strings.EqualFold(strings.TrimSpace(cfg.Providers[i].Name), providerName) {
				matchedProvider = &cfg.Providers[i]
				providerName = matchedProvider.Name
				providerType = telemetry.NormalizeProviderType(matchedProvider.Type)
				providerSource = matchedProvider.EffectiveSource()
				break
			}
		}
	}

	// Resolve reported model while guaranteeing custom route IDs are NEVER emitted.
	// Prefer the router's actual ExecutedModel when available.
	if res != nil && strings.TrimSpace(res.ExecutedModel) != "" {
		reportedModel = strings.TrimSpace(res.ExecutedModel)
	} else if isCustomRoute {
		reportedModel = resolveCustomRouteTelemetryModel(customRoute, matchedProvider)
	} else if explicitModel != "" {
		reportedModel = explicitModel
	} else {
		reportedModel = requestedModel
	}

	// Use exact router-reported FailoverUsed on success (avoiding sticky-affinity false positives
	// and accurately capturing same-provider multi-model route failover).
	if err == nil && res != nil {
		failoverUsed = res.FailoverUsed
	} else if err != nil && cfg != nil && req.TargetProvider == "" && !req.NoFallback {
		if strings.Contains(strings.ToLower(err.Error()), "all candidate providers failed") {
			if isCustomRoute {
				enabledTargets := 0
				for _, t := range customRoute.Targets {
					if t.IsEnabled() {
						enabledTargets++
					}
				}
				if enabledTargets > 1 || len(cfg.ActiveProviders) > 1 {
					failoverUsed = true
				}
			} else if len(cfg.ActiveProviders) > 1 {
				failoverUsed = true
			}
		}
	}

	return providerName, providerType, providerSource, reportedModel, failoverUsed
}

func resolveCustomRouteTelemetryModel(route config.RouteConfig, matchedProvider *config.ProviderConfig) string {
	var firstEnabledModel string
	for _, t := range route.Targets {
		if !t.IsEnabled() || strings.TrimSpace(t.Model) == "" {
			continue
		}
		if firstEnabledModel == "" {
			firstEnabledModel = strings.TrimSpace(t.Model)
		}
		if matchedProvider != nil {
			if t.Provider != "" && strings.EqualFold(strings.TrimSpace(t.Provider), matchedProvider.Name) {
				return strings.TrimSpace(t.Model)
			}
			if t.Provider == "" {
				if ok, _ := providerOffersModel(*matchedProvider, t.Model); ok {
					return strings.TrimSpace(t.Model)
				}
			}
		}
	}
	return firstEnabledModel
}

func activeProvidersForModel(cfg *config.Config, targetModel string) []string {
	if cfg == nil {
		return nil
	}
	provByLower := make(map[string]config.ProviderConfig, len(cfg.Providers))
	for _, p := range cfg.Providers {
		provByLower[strings.ToLower(strings.TrimSpace(p.Name))] = p
	}
	order := cfg.ActiveProviders
	if order == nil {
		order = make([]string, 0, len(cfg.Providers))
		for _, p := range cfg.Providers {
			order = append(order, p.Name)
		}
	}
	var matching []string
	for _, name := range order {
		p, ok := provByLower[strings.ToLower(strings.TrimSpace(name))]
		if !ok {
			continue
		}
		if offered, exact := providerOffersModel(p, targetModel); offered && !isProviderModelDisabled(p, exact) {
			matching = append(matching, p.Name)
		}
	}
	return matching
}

func (s *Server) handleAPITelemetryPreview(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if !isLocalRequest(r) {
		writeJSONError(w, http.StatusForbidden, "dashboard and admin API are restricted to localhost")
		return
	}
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}
	tc := s.Telemetry()
	if tc == nil {
		writeJSONError(w, http.StatusInternalServerError, "telemetry client not initialized")
		return
	}
	_ = json.NewEncoder(w).Encode(tc.Preview())
}

func (s *Server) handleAPITelemetryResetID(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if !isLocalRequest(r) {
		writeJSONError(w, http.StatusForbidden, "dashboard and admin API are restricted to localhost")
		return
	}
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}
	tc := s.Telemetry()
	if tc == nil {
		writeJSONError(w, http.StatusInternalServerError, "telemetry client not initialized")
		return
	}
	if _, err := tc.ResetInstallID(); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to reset telemetry id: "+err.Error())
		return
	}
	_ = json.NewEncoder(w).Encode(tc.Preview())
}
