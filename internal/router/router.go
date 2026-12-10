package router

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/open-free-llm-api/lapwing/internal/adapter"
	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/metrics"
	"github.com/open-free-llm-api/lapwing/internal/model"
	"github.com/open-free-llm-api/lapwing/internal/trace"
)

// AffinityRecord binds a session fingerprint to its recently used provider and model.
type AffinityRecord struct {
	ProviderName string
	ModelName    string
	UpdatedAt    time.Time
}

type Router struct {
	cfgMu       sync.RWMutex
	cfg         *config.Config
	client      *http.Client
	metrics     *metrics.Manager
	adapters    map[string]adapter.UpstreamAdapter
	pool        *poolState
	affinityMu  sync.RWMutex
	affinityMap map[string]AffinityRecord
	rrCounter   uint64
	routeRRMu   sync.Mutex
	routeRR     map[string]uint64
}

func NewRouter(cfg *config.Config, client *http.Client, m *metrics.Manager, adapters map[string]adapter.UpstreamAdapter) *Router {
	return &Router{
		cfg:         cfg.Clone(),
		client:      client,
		metrics:     m,
		adapters:    adapters,
		pool:        newPoolState(),
		affinityMap: make(map[string]AffinityRecord),
		routeRR:     make(map[string]uint64),
	}
}

func (r *Router) UpdateConfig(cfg *config.Config) {
	r.cfgMu.Lock()
	r.cfg = cfg.Clone()
	r.cfgMu.Unlock()
	if r.pool != nil {
		r.pool.clearProviderCooldowns()
	}
}

func (r *Router) getConfig() *config.Config {
	r.cfgMu.RLock()
	defer r.cfgMu.RUnlock()
	return r.cfg
}

func fnv32(s string) uint32 {
	var h uint32 = 2166136261
	if len(s) <= 65536 {
		for i := 0; i < len(s); i++ {
			h ^= uint32(s[i])
			h *= 16777619
		}
		return h
	}
	// For inputs >64KB, sample head 32KB, length, and tail 32KB to stay O(1) while preserving tail entropy.
	for i := 0; i < 32768; i++ {
		h ^= uint32(s[i])
		h *= 16777619
	}
	h ^= uint32(len(s))
	h *= 16777619
	for i := len(s) - 32768; i < len(s); i++ {
		h ^= uint32(s[i])
		h *= 16777619
	}
	return h
}

func extractFirstUserFromInput(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var str string
	if json.Unmarshal(raw, &str) == nil && strings.TrimSpace(str) != "" {
		return str
	}
	var items []map[string]interface{}
	if json.Unmarshal(raw, &items) == nil {
		for _, item := range items {
			role, _ := item["role"].(string)
			if role != "" && role != "user" {
				continue
			}
			if cStr, ok := item["content"].(string); ok && strings.TrimSpace(cStr) != "" {
				return cStr
			}
			if cArr, ok := item["content"].([]interface{}); ok {
				var parts []string
				for _, part := range cArr {
					if pm, ok := part.(map[string]interface{}); ok {
						if txt, ok := pm["text"].(string); ok && txt != "" {
							parts = append(parts, txt)
						} else if txt, ok := pm["input_text"].(string); ok && txt != "" {
							parts = append(parts, txt)
						}
					}
				}
				if len(parts) > 0 {
					return strings.Join(parts, "\n")
				}
			}
		}
	}
	return ""
}

// computeAffinityKey prefers an explicit client session ID when provided, and
// otherwise hashes system instructions and the first user message separately
// so long system prompts (>8KB) do not collide across distinct sessions.
func computeAffinityKey(req model.CodexRequest) string {
	key, _ := computeAffinityKeys(req)
	return key
}

func computeAffinityKeys(req model.CodexRequest) (affinityKey, leadKey string) {
	baseKey := ""
	if sid := strings.TrimSpace(req.SessionID); sid != "" {
		baseKey = fmt.Sprintf("%s:sid:%s", req.Client, sid)
		if sub := strings.TrimSpace(req.SubagentID); sub != "" {
			leadKey = baseKey
			baseKey = fmt.Sprintf("%s:sub:%s", baseKey, sub)
		}
	} else {
		var firstUser string
		for _, m := range req.Messages {
			if m.Role == "user" && len(m.Content) > 0 {
				firstUser = m.Content
				break
			}
		}
		if firstUser == "" && len(req.Input) > 0 {
			firstUser = extractFirstUserFromInput(req.Input)
		}

		if len(req.Instructions) > 20 {
			hInst := fnv32(req.Instructions)
			hUser := fnv32(firstUser)
			baseKey = fmt.Sprintf("%s:inst:%x:%x", req.Client, hInst, hUser)
		} else {
			for _, m := range req.Messages {
				if m.Role == "system" && len(m.Content) > 20 {
					hSys := fnv32(m.Content)
					hUser := fnv32(firstUser)
					baseKey = fmt.Sprintf("%s:sys:%x:%x", req.Client, hSys, hUser)
					break
				}
			}
		}
		if baseKey == "" {
			if firstUser != "" {
				h := fnv32(firstUser)
				baseKey = fmt.Sprintf("%s:first:%x", req.Client, h)
			} else if len(req.Input) > 2 {
				rawInput := strings.TrimSpace(string(req.Input))
				if rawInput != "" && rawInput != "null" {
					h := fnv32(rawInput)
					baseKey = fmt.Sprintf("%s:in:%x", req.Client, h)
				}
			}
		}
		if baseKey == "" {
			if req.Client != "" {
				baseKey = "client:" + req.Client
			} else {
				baseKey = "default"
			}
		}
	}

	// Keep pure web_search side-queries in a dedicated affinity bucket so routing a search
	// turn to a search-capable provider never evicts the main session's prompt-cache affinity,
	// while still inheriting the lead session's provider when that provider already supports search.
	if requestHasWebSearch(req) && !requestHasFunctionTools(req) {
		if leadKey == "" {
			leadKey = baseKey
		}
		return baseKey + ":search", leadKey
	}
	return baseKey, leadKey
}

func (r *Router) lookupAffinity(affinityKey, leadKey string) (AffinityRecord, bool) {
	if affinityKey != "" {
		if rec, ok := r.getAffinity(affinityKey); ok {
			return rec, true
		}
	}
	if leadKey != "" && leadKey != affinityKey {
		if rec, ok := r.getAffinity(leadKey); ok {
			return rec, true
		}
	}
	return AffinityRecord{}, false
}

func (r *Router) getAffinity(key string) (AffinityRecord, bool) {
	r.affinityMu.RLock()
	defer r.affinityMu.RUnlock()
	if r.affinityMap == nil {
		return AffinityRecord{}, false
	}
	rec, exists := r.affinityMap[key]
	if !exists {
		return AffinityRecord{}, false
	}
	if time.Since(rec.UpdatedAt) > 1*time.Hour {
		return AffinityRecord{}, false
	}
	return rec, true
}

func (r *Router) recordAffinity(key, providerName, modelName string) {
	if key == "" || providerName == "" {
		return
	}
	r.affinityMu.Lock()
	defer r.affinityMu.Unlock()
	if r.affinityMap == nil {
		r.affinityMap = make(map[string]AffinityRecord)
	}
	if len(r.affinityMap) > 5000 {
		for k := range r.affinityMap {
			delete(r.affinityMap, k)
			break
		}
	}
	r.affinityMap[key] = AffinityRecord{
		ProviderName: providerName,
		ModelName:    modelName,
		UpdatedAt:    time.Now(),
	}
}

func (r *Router) estimateProviderLatency(cand config.ProviderConfig, targetModel string) int64 {
	if r.metrics != nil {
		if lat := r.metrics.GetProviderLatencyMs(cand.Name); lat > 0 {
			return lat
		}
	}
	if cand.ModelStatus != nil {
		if st, ok := cand.ModelStatus[targetModel]; ok && st.LatencyMs > 0 {
			return st.LatencyMs
		}
		cleanModel := adapter.NormalizeModel(targetModel)
		if st, ok := cand.ModelStatus[cleanModel]; ok && st.LatencyMs > 0 {
			return st.LatencyMs
		}
	}
	return 0
}

// applyPolicyToCandidates orders candidate providers by the configured routing policy (sticky, lowest_latency, or round_robin).
func (r *Router) applyPolicyToCandidates(cfg *config.Config, candidates []config.ProviderConfig, targetModel, affinityKey string) []config.ProviderConfig {
	return r.applyPolicyToCandidatesWithLead(cfg, candidates, targetModel, affinityKey, "")
}

func (r *Router) applyPolicyToCandidatesWithLead(cfg *config.Config, candidates []config.ProviderConfig, targetModel, affinityKey, leadAffinityKey string) []config.ProviderConfig {
	if len(candidates) <= 1 {
		return candidates
	}
	policy := "sticky"
	if cfg != nil && cfg.AffinityPolicy != "" {
		policy = strings.ToLower(strings.TrimSpace(cfg.AffinityPolicy))
	}

	switch policy {
	case "round_robin":
		idx := int((atomic.AddUint64(&r.rrCounter, 1) - 1) % uint64(len(candidates)))
		if idx == 0 {
			return candidates
		}
		reordered := make([]config.ProviderConfig, 0, len(candidates))
		reordered = append(reordered, candidates[idx:]...)
		reordered = append(reordered, candidates[:idx]...)
		if cfg != nil && cfg.VerboseLogging {
			log.Printf("[Router] round-robin selected primary provider=%s", reordered[0].Name)
		}
		return reordered

	case "lowest_latency":
		reordered := make([]config.ProviderConfig, len(candidates))
		copy(reordered, candidates)
		sort.SliceStable(reordered, func(i, j int) bool {
			li := r.estimateProviderLatency(reordered[i], targetModel)
			lj := r.estimateProviderLatency(reordered[j], targetModel)
			if li > 0 && lj > 0 {
				return li < lj
			}
			// Prefer measured latency over unmeasured providers.
			if li > 0 && lj == 0 {
				return true
			}
			return false
		})
		if cfg != nil && cfg.VerboseLogging {
			log.Printf("[Router] lowest-latency selected primary provider=%s", reordered[0].Name)
		}
		return reordered

	default: // "sticky"
		if affinityKey == "" && leadAffinityKey == "" {
			return candidates
		}
		rec, ok := r.lookupAffinity(affinityKey, leadAffinityKey)
		if !ok {
			return candidates
		}
		hitIndex := -1
		for i, c := range candidates {
			if c.Name == rec.ProviderName {
				hitIndex = i
				break
			}
		}
		if hitIndex > 0 {
			reordered := make([]config.ProviderConfig, 0, len(candidates))
			reordered = append(reordered, candidates[hitIndex])
			for i, c := range candidates {
				if i != hitIndex {
					reordered = append(reordered, c)
				}
			}
			log.Printf("[Router] cache affinity hit key=%s provider=%s", affinityKey, rec.ProviderName)
			return reordered
		}
		return candidates
	}
}

func isModelDisabledOnProvider(prov config.ProviderConfig, candidates ...string) bool {
	if prov.ModelStatus == nil {
		return false
	}
	for _, m := range candidates {
		if m == "" {
			continue
		}
		if st, ok := prov.ModelStatus[m]; ok && !st.Available {
			return true
		}
		norm := adapter.NormalizeModel(m)
		if norm != m {
			if st, ok := prov.ModelStatus[norm]; ok && !st.Available {
				return true
			}
		}
	}
	return false
}

// isModelVerifiedAvailableOnProvider reports whether a model has an explicit
// health probe status with Available == true. Untested models (absent from
// ModelStatus) return false and are never admitted into the smart auto pool.
func isModelVerifiedAvailableOnProvider(prov config.ProviderConfig, candidates ...string) bool {
	if prov.ModelStatus == nil {
		return false
	}
	for _, m := range candidates {
		if m == "" {
			continue
		}
		if st, ok := prov.ModelStatus[m]; ok {
			return st.Available
		}
		norm := adapter.NormalizeModel(m)
		if norm != m {
			if st, ok := prov.ModelStatus[norm]; ok {
				return st.Available
			}
		}
	}
	return false
}

func providerExplicitlyOrImplicitlySupports(prov config.ProviderConfig, targetModel, cleanModel string) (bool, string) {
	for _, m := range prov.Models {
		if m == targetModel || adapter.NormalizeModel(m) == cleanModel {
			return true, m
		}
	}
	if len(prov.Models) > 0 {
		return false, ""
	}
	lowerName := strings.ToLower(prov.Name)
	if (prov.Type == "gcp_vertex_ai" || lowerName == "gcp" || strings.HasPrefix(lowerName, "gcp-")) && (strings.Contains(cleanModel, "gemini-4") || cleanModel == "gemini-3.8-flash") {
		return true, targetModel
	}
	if (prov.Type == "google_ai_studio" || lowerName == "aistudio" || strings.HasPrefix(lowerName, "aistudio-")) && (strings.Contains(cleanModel, "gemini-2.5") || strings.Contains(cleanModel, "gemini-3")) {
		return true, targetModel
	}
	return false, ""
}

func effectiveActiveNames(cfg *config.Config) []string {
	if cfg == nil {
		return nil
	}
	if cfg.ActiveProviders == nil {
		out := make([]string, 0, len(cfg.Providers))
		for _, p := range cfg.Providers {
			out = append(out, p.Name)
		}
		return out
	}
	byLower := make(map[string]string, len(cfg.Providers))
	for _, p := range cfg.Providers {
		byLower[strings.ToLower(strings.TrimSpace(p.Name))] = p.Name
	}
	seen := make(map[string]bool, len(cfg.ActiveProviders))
	out := make([]string, 0, len(cfg.ActiveProviders))
	for _, raw := range cfg.ActiveProviders {
		key := strings.ToLower(strings.TrimSpace(raw))
		canon, ok := byLower[key]
		if !ok || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, canon)
	}
	return out
}

func isExplicitDiagnosticProbeClient(client string) bool {
	c := strings.ToLower(strings.TrimSpace(client))
	return c == "model_test" || c == "provider_test" || c == "health_check"
}

// providerMissingRequiredCredentials reports whether a cloud-curated provider
// lacks credentials. (Config boot, POST /api/config, backup import, and cloud
// sync all enforce HasRequiredCredentials() on ActiveProviders for every
// provider type; this check provides additional defense-in-depth in routing.)
func providerMissingRequiredCredentials(p config.ProviderConfig) bool {
	return p.EffectiveSource() == config.SourceFreeLLMCurated &&
		strings.TrimSpace(p.APIKey) == "" &&
		strings.TrimSpace(p.CredentialsJSON) == ""
}

func (r *Router) findCandidatesForModel(cfg *config.Config, targetModel, cleanModel string, includeDisabled bool) []config.ProviderConfig {
	providerByName := make(map[string]config.ProviderConfig)
	for _, p := range cfg.Providers {
		providerByName[p.Name] = p
	}

	var candidates []config.ProviderConfig

	// Match providers in active_providers order; nil means all providers, empty slice means none.
	activeNames := effectiveActiveNames(cfg)
	for _, name := range activeNames {
		prov, exists := providerByName[name]
		if !exists || providerMissingRequiredCredentials(prov) {
			continue
		}

		supports, matchedModel := providerExplicitlyOrImplicitlySupports(prov, targetModel, cleanModel)
		if supports && !includeDisabled && isModelDisabledOnProvider(prov, matchedModel, targetModel, cleanModel) {
			supports = false
		}

		if supports {
			candidates = append(candidates, prov)
		}
	}
	return candidates
}

func (r *Router) ResolveRouteWithAffinity(targetModel string) ([]config.ProviderConfig, error) {
	return r.ResolveRoute(targetModel, false)
}

func (r *Router) selectAutoPoolCandidates(cfg *config.Config, activeNames []string, providerByName map[string]config.ProviderConfig, preferredTarget string) ([]config.ProviderConfig, string) {
	return r.selectAutoPoolCandidatesForOptions(cfg, activeNames, providerByName, preferredTarget, routeOptions{})
}

func (r *Router) selectAutoPoolCandidatesForOptions(cfg *config.Config, activeNames []string, providerByName map[string]config.ProviderConfig, preferredTarget string, opts routeOptions) ([]config.ProviderConfig, string) {
	pooled := r.rankPoolChoicesForOptions(cfg, activeNames, providerByName, preferredTarget, opts)
	if len(pooled) == 0 {
		return nil, ""
	}
	primaryModel := pooled[0].Model
	cands := r.findCandidatesForModel(cfg, primaryModel, adapter.NormalizeModel(primaryModel), false)
	ordered := make([]config.ProviderConfig, 0, len(pooled))
	seen := make(map[string]bool)
	for _, pc := range pooled {
		if pc.Model == primaryModel && !seen[pc.Provider.Name] {
			seen[pc.Provider.Name] = true
			ordered = append(ordered, pc.Provider)
		}
	}
	normPrimary := adapter.NormalizeModel(primaryModel)
	for _, c := range cands {
		if !seen[c.Name] && isModelVerifiedAvailableOnProvider(c, primaryModel, normPrimary) {
			seen[c.Name] = true
			ordered = append(ordered, c)
		}
	}
	if len(ordered) == 0 {
		return nil, ""
	}
	ordered = r.orderProvidersByCapabilities(ordered, primaryModel, opts)
	ordered = r.deprioritizeCooledDown(ordered, primaryModel)
	return ordered, primaryModel
}

func (r *Router) ResolveRouteWithAffinityKey(targetModel string, noFallback bool, affinityKey string) ([]config.ProviderConfig, string, error) {
	return r.resolveRouteWithOptions(targetModel, noFallback, affinityKey, routeOptions{})
}

func (r *Router) resolveRouteWithOptions(targetModel string, noFallback bool, affinityKey string, opts routeOptions) ([]config.ProviderConfig, string, error) {
	cfg := r.getConfig()
	activeNames := effectiveActiveNames(cfg)
	providerByName := make(map[string]config.ProviderConfig, len(cfg.Providers))
	for _, p := range cfg.Providers {
		providerByName[p.Name] = p
	}

	if strings.EqualFold(targetModel, "auto") {
		autoTarget := strings.TrimSpace(cfg.DefaultModel)
		if strings.EqualFold(autoTarget, "auto") {
			autoTarget = ""
		}

		if cfg.AffinityPolicy == "" || strings.EqualFold(cfg.AffinityPolicy, "sticky") {
			rec, hasAff := r.lookupAffinity(affinityKey, opts.leadAffinityKey)
			if hasAff && rec.ProviderName != "" && rec.ModelName != "" {
				isActive := false
				for _, ap := range activeNames {
					if ap == rec.ProviderName {
						isActive = true
						break
					}
				}
				if isActive {
					if p, exists := providerByName[rec.ProviderName]; exists && !providerMissingRequiredCredentials(p) {
						cleanRec := adapter.NormalizeModel(rec.ModelName)
						supports, matchedM := providerExplicitlyOrImplicitlySupports(p, rec.ModelName, cleanRec)
						now := time.Now()
						if supports && isChatCapableModelName(matchedM) && isModelVerifiedAvailableOnProvider(p, matchedM, rec.ModelName, cleanRec) && r.pool.cooldownRemaining(p.Name, rec.ModelName, now) == 0 {
							skipSticky := false
							needsBetterSearch := opts.wantWebSearch && !supportsNativeWebSearch(p, matchedM)
							needsUnbenchedTools := opts.wantTools && r.pool.isToolBenched(p.Name, rec.ModelName, now)
							if needsBetterSearch || needsUnbenchedTools {
								pooled := r.rankPoolChoicesForOptions(cfg, activeNames, providerByName, autoTarget, opts)
								for _, pc := range pooled {
									if pc.Cooldown > 0 {
										continue
									}
									if needsBetterSearch && pc.WebSearchCapable {
										skipSticky = true
										break
									}
									if needsUnbenchedTools && !pc.ToolBenched {
										skipSticky = true
										break
									}
								}
							}
							if !skipSticky {
								log.Printf("[Router] auto affinity hit provider=%s model=%s", rec.ProviderName, rec.ModelName)
								allCands := r.findCandidatesForModel(cfg, rec.ModelName, cleanRec, false)
								ordered := []config.ProviderConfig{p}
								for _, c := range allCands {
									if c.Name != p.Name && isModelVerifiedAvailableOnProvider(c, rec.ModelName, cleanRec) {
										ordered = append(ordered, c)
									}
								}
								ordered = r.deprioritizeCooledDown(ordered, rec.ModelName)
								return ordered, rec.ModelName, nil
							}
						}
					}
				}
			}
		}

		// Rank active providers and models by capability, quota headroom, in-flight load, cooldown, and latency.
		if ordered, primaryModel := r.selectAutoPoolCandidatesForOptions(cfg, activeNames, providerByName, autoTarget, opts); len(ordered) > 0 {
			log.Printf("[Router] auto pool selected model=%s primary_provider=%s", primaryModel, ordered[0].Name)
			return ordered, primaryModel, nil
		}

		return nil, autoTarget, fmt.Errorf("no verified available model across active providers %v for auto routing; test models in Providers first", activeNames)
	}

	cleanModel := adapter.NormalizeModel(targetModel)
	candidates := r.findCandidatesForModel(cfg, targetModel, cleanModel, noFallback)
	if len(candidates) > 0 {
		candidates = r.applyPolicyToCandidatesWithLead(cfg, candidates, targetModel, affinityKey, opts.leadAffinityKey)
		candidates = r.orderProvidersByCapabilities(candidates, targetModel, opts)
		candidates = r.deprioritizeCooledDown(candidates, targetModel)
		return candidates, targetModel, nil
	}

	if noFallback || !cfg.IsAutoFallbackEnabled() {
		return nil, targetModel, fmt.Errorf("no active provider in %v supports model [%s]", activeNames, targetModel)
	}

	cheapFallback := cfg.EffectiveFallbackModel()
	var deferredCheapCands []config.ProviderConfig

	if cheapFallback != "" && targetModel != cheapFallback && cleanModel != adapter.NormalizeModel(cheapFallback) {
		fbCandidates := r.findCandidatesForModel(cfg, cheapFallback, adapter.NormalizeModel(cheapFallback), false)
		if len(fbCandidates) > 0 {
			fbCandidates = r.applyPolicyToCandidatesWithLead(cfg, fbCandidates, cheapFallback, affinityKey, opts.leadAffinityKey)
			fbCandidates = r.orderProvidersByCapabilities(fbCandidates, cheapFallback, opts)
			fbCandidates = r.deprioritizeCooledDown(fbCandidates, cheapFallback)
			if !opts.wantWebSearch || supportsNativeWebSearch(fbCandidates[0], cheapFallback) {
				log.Printf("[Router] unavailable model=%s, falling back to model=%s provider=%s", targetModel, cheapFallback, fbCandidates[0].Name)
				return fbCandidates, cheapFallback, nil
			}
			deferredCheapCands = fbCandidates
		}
	}

	// Delegate unknown-model fallback to the live auto pool across active providers
	// rather than assuming a hardcoded vendor model exists.
	if ordered, poolModel := r.selectAutoPoolCandidatesForOptions(cfg, activeNames, providerByName, cheapFallback, opts); len(ordered) > 0 {
		if len(deferredCheapCands) == 0 || supportsNativeWebSearch(ordered[0], poolModel) {
			log.Printf("[Router] unknown model=%s, falling back via auto pool to provider=%s model=%s", targetModel, ordered[0].Name, poolModel)
			return ordered, poolModel, nil
		}
	}

	if len(deferredCheapCands) > 0 {
		log.Printf("[Router] unavailable model=%s, falling back to model=%s provider=%s", targetModel, cheapFallback, deferredCheapCands[0].Name)
		return deferredCheapCands, cheapFallback, nil
	}

	for _, name := range activeNames {
		if firstProv, ok := providerByName[name]; ok && !providerMissingRequiredCredentials(firstProv) {
			if fallbackModel, okM := r.getCheapFallbackAvailableModel(cfg, firstProv); okM {
				log.Printf("[Router] unknown model=%s, falling back to provider=%s model=%s", targetModel, firstProv.Name, fallbackModel)
				return []config.ProviderConfig{firstProv}, fallbackModel, nil
			}
		}
	}

	return nil, targetModel, fmt.Errorf("no active provider in %v supports model [%s] or all models are disabled", activeNames, targetModel)
}

func (r *Router) ResolveRoute(targetModel string, noFallback bool) ([]config.ProviderConfig, error) {
	cands, _, err := r.ResolveRouteWithAffinityKey(targetModel, noFallback, "")
	return cands, err
}

var http429Regex = regexp.MustCompile(`(?i)\b(?:http(?:\s+status)?|status(?:\s+code)?|err(?:or)?)\s*[:=]?\s*429\b|\b429\s+too\s+many\s+requests\b`)

func isQuotaExhausted(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	lower := strings.ToLower(msg)
	return http429Regex.MatchString(msg) ||
		strings.Contains(lower, "too many requests") ||
		strings.Contains(lower, "resource_exhausted") ||
		strings.Contains(lower, "resource exhausted") ||
		strings.Contains(lower, "rate limit") ||
		strings.Contains(lower, "rate_limit") ||
		strings.Contains(lower, "quota")
}

func isNonRetryableClientError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "blocked prompt") ||
		strings.Contains(msg, "content_filter") ||
		strings.Contains(msg, "context_length") ||
		strings.Contains(msg, "exceeds the maximum") ||
		strings.Contains(msg, "too many tokens") ||
		strings.Contains(msg, "token count exceeds")
}

func (r *Router) getInProviderFallbackModel(cand config.ProviderConfig, currentModel string, verifiedOnly bool) string {
	cleanCurrent := adapter.NormalizeModel(currentModel)
	var flashCandidate string
	var hydrogenCandidate string
	var otherCandidate string

	for _, m := range cand.Models {
		cleanM := adapter.NormalizeModel(m)
		if cleanM == cleanCurrent {
			continue
		}
		if verifiedOnly {
			if !isChatCapableModelName(m) || !isModelVerifiedAvailableOnProvider(cand, m, cleanM) {
				continue
			}
		} else if cand.ModelStatus != nil {
			if st, ok := cand.ModelStatus[m]; ok && !st.Available {
				continue
			}
			if st, ok := cand.ModelStatus[cleanM]; ok && !st.Available {
				continue
			}
		}
		if strings.Contains(cleanM, "flash") {
			if flashCandidate == "" {
				flashCandidate = m
			}
		} else if strings.Contains(cleanM, "hydrogen") {
			if hydrogenCandidate == "" {
				hydrogenCandidate = m
			}
		} else if otherCandidate == "" {
			otherCandidate = m
		}
	}

	// Step down to hydrogen first from higher tiers, then to flash when hydrogen is rate-limited.
	if !strings.Contains(cleanCurrent, "hydrogen") && hydrogenCandidate != "" {
		return hydrogenCandidate
	}
	if flashCandidate != "" {
		return flashCandidate
	}
	if hydrogenCandidate != "" {
		return hydrogenCandidate
	}
	return otherCandidate
}

// getCheapFallbackAvailableModel returns the lightest enabled model on cand, or ("", false) if all are disabled.
func (r *Router) getCheapFallbackAvailableModel(cfg *config.Config, cand config.ProviderConfig) (string, bool) {
	preferredTarget := ""
	if cfg != nil {
		preferredTarget = cfg.EffectiveFallbackModel()
	}
	defProv, defModel := splitExplicitProviderModel(cfg, preferredTarget)
	if defModel != "" && (defProv == "" || cand.Name == defProv) {
		for _, m := range cand.Models {
			if (m == defModel || adapter.NormalizeModel(m) == adapter.NormalizeModel(defModel)) && !isModelDisabledOnProvider(cand, m, defModel) {
				return m, true
			}
		}
	}
	for _, m := range cand.Models {
		if isModelDisabledOnProvider(cand, m) {
			continue
		}
		lower := strings.ToLower(m)
		if strings.Contains(lower, "flash") || strings.Contains(lower, "free") || strings.Contains(lower, "mini") {
			return m, true
		}
	}
	for i := len(cand.Models) - 1; i >= 0; i-- {
		m := cand.Models[i]
		if !isModelDisabledOnProvider(cand, m) {
			return m, true
		}
	}
	if len(cand.Models) == 0 && preferredTarget != "" && !isModelDisabledOnProvider(cand, preferredTarget) {
		return preferredTarget, true
	}
	return "", false
}

func (r *Router) getCheapFallbackModel(cfg *config.Config, cand config.ProviderConfig) string {
	if m, ok := r.getCheapFallbackAvailableModel(cfg, cand); ok {
		return m
	}
	if cfg != nil {
		if preferred := cfg.EffectiveFallbackModel(); preferred != "" {
			return preferred
		}
	}
	if len(cand.Models) > 0 {
		return cand.Models[0]
	}
	return ""
}

func isEmptyModelResult(res *model.ModelResult) bool {
	return res == nil || (strings.TrimSpace(res.Text) == "" && strings.TrimSpace(res.ReasoningText) == "" && len(res.ToolCalls) == 0)
}

func (r *Router) mapToSupportedModel(cfg *config.Config, cand config.ProviderConfig, targetModel string) string {
	if strings.EqualFold(targetModel, "auto") || targetModel == "" {
		return r.getCheapFallbackModel(cfg, cand)
	}
	cleanModel := adapter.NormalizeModel(targetModel)
	for _, m := range cand.Models {
		if (m == targetModel || adapter.NormalizeModel(m) == cleanModel) && !isModelDisabledOnProvider(cand, m, targetModel, cleanModel) {
			return m
		}
	}
	if len(cand.Models) > 0 {
		return r.getCheapFallbackModel(cfg, cand)
	}
	lowerName := strings.ToLower(cand.Name)
	if cand.Type == "gcp_vertex_ai" || lowerName == "gcp" || strings.HasPrefix(lowerName, "gcp-") {
		if (strings.Contains(cleanModel, "gemini-4") || cleanModel == "gemini-3.8-flash") && !isModelDisabledOnProvider(cand, targetModel, cleanModel) {
			return targetModel
		}
		return r.getCheapFallbackModel(cfg, cand)
	} else if cand.Type == "google_ai_studio" || lowerName == "aistudio" || strings.HasPrefix(lowerName, "aistudio-") {
		if (strings.Contains(cleanModel, "gemini-2.5") || strings.Contains(cleanModel, "gemini-3")) && !isModelDisabledOnProvider(cand, targetModel, cleanModel) {
			return targetModel
		}
		return r.getCheapFallbackModel(cfg, cand)
	}
	return r.getCheapFallbackModel(cfg, cand)
}

// getVerifiedFallbackAvailableModel returns the preferred verified chat model on cand,
// or ("", false) if cand has no verified available chat models.
func (r *Router) getVerifiedFallbackAvailableModel(cfg *config.Config, cand config.ProviderConfig) (string, bool) {
	preferredTarget := ""
	if cfg != nil {
		preferredTarget = cfg.EffectiveFallbackModel()
	}
	defProv, defModel := splitExplicitProviderModel(cfg, preferredTarget)
	if defModel != "" && (defProv == "" || cand.Name == defProv) {
		for _, m := range cand.Models {
			if (m == defModel || adapter.NormalizeModel(m) == adapter.NormalizeModel(defModel)) && isChatCapableModelName(m) && isModelVerifiedAvailableOnProvider(cand, m, defModel) {
				return m, true
			}
		}
	}
	for _, m := range cand.Models {
		if !isChatCapableModelName(m) || !isModelVerifiedAvailableOnProvider(cand, m) {
			continue
		}
		lower := strings.ToLower(m)
		if strings.Contains(lower, "flash") || strings.Contains(lower, "free") || strings.Contains(lower, "mini") {
			return m, true
		}
	}
	for i := len(cand.Models) - 1; i >= 0; i-- {
		m := cand.Models[i]
		if isChatCapableModelName(m) && isModelVerifiedAvailableOnProvider(cand, m) {
			return m, true
		}
	}
	return "", false
}

func (r *Router) getFallbackCandidates(cfg *config.Config, tried map[string]bool, verifiedOnly bool) []config.ProviderConfig {
	var remaining []config.ProviderConfig
	for _, provName := range effectiveActiveNames(cfg) {
		if tried[provName] {
			continue
		}
		for _, p := range cfg.Providers {
			if p.Name == provName {
				if providerMissingRequiredCredentials(p) {
					break
				}
				if verifiedOnly {
					if _, ok := r.getVerifiedFallbackAvailableModel(cfg, p); ok {
						remaining = append(remaining, p)
					}
				} else if _, ok := r.getCheapFallbackAvailableModel(cfg, p); ok {
					remaining = append(remaining, p)
				}
				break
			}
		}
	}
	return remaining
}

func (r *Router) getFallbackCandidatesForOptions(cfg *config.Config, tried map[string]bool, verifiedOnly bool, opts routeOptions) []resolvedCandidate {
	raw := r.getFallbackCandidates(cfg, tried, verifiedOnly)
	if len(raw) == 0 {
		return nil
	}
	now := time.Now()
	type scoredFallback struct {
		rc          resolvedCandidate
		cooldown    time.Duration
		webSearchOK bool
		toolBenched bool
	}
	items := make([]scoredFallback, 0, len(raw))
	for _, p := range raw {
		var modelName string
		if verifiedOnly {
			var ok bool
			modelName, ok = r.getVerifiedFallbackAvailableModel(cfg, p)
			if !ok {
				continue
			}
		} else {
			modelName = r.getCheapFallbackModel(cfg, p)
		}
		if opts.wantWebSearch && !supportsNativeWebSearch(p, modelName) {
			for _, m := range p.Models {
				if !supportsNativeWebSearch(p, m) {
					continue
				}
				if verifiedOnly {
					if !isChatCapableModelName(m) || !isModelVerifiedAvailableOnProvider(p, m) {
						continue
					}
				} else if isModelDisabledOnProvider(p, m) {
					continue
				}
				modelName = m
				break
			}
		}
		items = append(items, scoredFallback{
			rc:          resolvedCandidate{Provider: p, Model: modelName, FromRoute: false},
			cooldown:    r.pool.cooldownRemaining(p.Name, modelName, now),
			webSearchOK: opts.wantWebSearch && supportsNativeWebSearch(p, modelName),
			toolBenched: opts.wantTools && r.pool.isToolBenched(p.Name, modelName, now),
		})
	}
	sort.SliceStable(items, func(i, j int) bool {
		if (items[i].cooldown == 0) != (items[j].cooldown == 0) {
			return items[i].cooldown == 0
		}
		if opts.wantTools && items[i].toolBenched != items[j].toolBenched {
			return !items[i].toolBenched
		}
		if opts.wantWebSearch && items[i].webSearchOK != items[j].webSearchOK {
			return items[i].webSearchOK
		}
		if items[i].cooldown > 0 && items[j].cooldown > 0 && items[i].cooldown != items[j].cooldown {
			return items[i].cooldown < items[j].cooldown
		}
		return false
	})
	out := make([]resolvedCandidate, 0, len(items))
	for _, item := range items {
		out = append(out, item.rc)
	}
	return out
}

func collectRedactSecrets(cfg *config.Config) []string {
	if cfg == nil {
		return nil
	}
	secrets := make([]string, 0, len(cfg.Providers)*2+1)
	if cfg.APIKey != "" {
		secrets = append(secrets, cfg.APIKey)
	}
	for _, p := range cfg.Providers {
		if p.APIKey != "" {
			secrets = append(secrets, p.APIKey)
			if esc := url.QueryEscape(p.APIKey); esc != p.APIKey {
				secrets = append(secrets, esc)
			}
		}
		if strings.TrimSpace(p.CredentialsJSON) != "" {
			var creds struct {
				PrivateKey   string `json:"private_key"`
				RefreshToken string `json:"refresh_token"`
				ClientSecret string `json:"client_secret"`
			}
			if json.Unmarshal([]byte(p.CredentialsJSON), &creds) == nil {
				if creds.PrivateKey != "" {
					secrets = append(secrets, creds.PrivateKey)
				}
				if creds.RefreshToken != "" {
					secrets = append(secrets, creds.RefreshToken)
				}
				if creds.ClientSecret != "" {
					secrets = append(secrets, creds.ClientSecret)
				}
			}
		}
	}
	return secrets
}

func splitExplicitProviderModel(cfg *config.Config, targetModel string) (string, string) {
	if cfg == nil || !strings.Contains(targetModel, "/") {
		return "", targetModel
	}
	idx := strings.IndexByte(targetModel, '/')
	if idx <= 0 || idx >= len(targetModel)-1 {
		return "", targetModel
	}
	prefix := strings.TrimSpace(targetModel[:idx])
	rest := strings.TrimSpace(targetModel[idx+1:])
	if prefix == "" || rest == "" {
		return "", targetModel
	}
	for _, p := range cfg.Providers {
		if strings.EqualFold(strings.TrimSpace(p.Name), prefix) {
			return p.Name, rest
		}
	}
	return "", targetModel
}

func summarizeAttemptError(err error) string {
	if err == nil {
		return ""
	}
	s := strings.Join(strings.Fields(err.Error()), " ")
	if len(s) > 200 {
		return s[:197] + "..."
	}
	return s
}

func classifyAttemptOutcome(err error) string {
	if err == nil {
		return "ok"
	}
	if isQuotaExhausted(err) {
		return "rate_limited"
	}
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "http 401") || strings.Contains(msg, "http 402") || strings.Contains(msg, "http 403") || strings.Contains(msg, "invalid_api_key") || strings.Contains(msg, "unauthorized"):
		return "auth_error"
	case strings.Contains(msg, "timeout") || strings.Contains(msg, "deadline exceeded"):
		return "timeout"
	default:
		return "error"
	}
}

func appendAttempt(attempts []model.AttemptRecord, provider, modelName, outcome string, statusCode int, dur time.Duration, err error) []model.AttemptRecord {
	return append(attempts, model.AttemptRecord{
		Ordinal:      len(attempts) + 1,
		Provider:     provider,
		Model:        modelName,
		Outcome:      outcome,
		StatusCode:   statusCode,
		DurationMs:   dur.Milliseconds(),
		ErrorSummary: summarizeAttemptError(err),
	})
}

func applyToolCallRescue(res *model.ModelResult, tools []model.OpenAITool) (rescued bool, deadTurn bool) {
	if res == nil || len(tools) == 0 || len(res.ToolCalls) > 0 || strings.TrimSpace(res.Text) == "" {
		return false, false
	}
	out := adapter.RescueInlineToolCalls(res.Text, tools)
	if len(out.Calls) > 0 {
		res.Text = out.CleanText
		res.ToolCalls = out.Calls
		res.FinishReason = "tool_calls"
		return true, false
	}
	return false, out.Detected
}

func (r *Router) ExecuteWithRouting(ctx context.Context, targetModel string, req model.CodexRequest) (*model.ModelResult, error) {
	cfg := r.getConfig()
	originalRequestedModel := targetModel
	hasEnabledRoute := false
	if route, ok := cfg.FindRoute(targetModel); ok && route.IsEnabled() {
		hasEnabledRoute = true
	}
	if req.TargetProvider == "" && !hasEnabledRoute {
		if explicitProv, explicitModel := splitExplicitProviderModel(cfg, targetModel); explicitProv != "" {
			req.TargetProvider = explicitProv
			targetModel = explicitModel
		}
	}
	affinityKey, leadAffinityKey := computeAffinityKeys(req)
	opts := routeOptions{
		wantWebSearch:   requestHasWebSearch(req),
		wantTools:       requestHasTools(req),
		leadAffinityKey: leadAffinityKey,
	}
	var candidates []resolvedCandidate
	var fromRoute bool
	var err error
	if req.TargetProvider != "" {
		actualTargetModel := targetModel
		isProbe := isExplicitDiagnosticProbeClient(req.Client)
		for _, p := range cfg.Providers {
			if strings.EqualFold(p.Name, req.TargetProvider) {
				if !isProbe && !cfg.IsProviderNameActive(p.Name) {
					return nil, fmt.Errorf("target provider [%s] is disabled", p.Name)
				}
				if actualTargetModel == "" || strings.EqualFold(actualTargetModel, "auto") {
					var ok bool
					actualTargetModel, ok = r.getCheapFallbackAvailableModel(cfg, p)
					if !ok {
						if isProbe {
							actualTargetModel = r.getCheapFallbackModel(cfg, p)
						} else {
							return nil, fmt.Errorf("target provider [%s] has no available models", p.Name)
						}
					}
				} else if !isProbe && isModelDisabledOnProvider(p, actualTargetModel, adapter.NormalizeModel(actualTargetModel)) {
					return nil, fmt.Errorf("model [%s] is disabled on provider [%s]", actualTargetModel, p.Name)
				}
				candidates = []resolvedCandidate{{Provider: p, Model: actualTargetModel, FromRoute: false}}
				break
			}
		}
		if len(candidates) == 0 {
			return nil, fmt.Errorf("target provider [%s] not found", req.TargetProvider)
		}
	} else {
		candidates, fromRoute, err = r.resolveExecutionCandidatesForOptions(cfg, targetModel, req.NoFallback, affinityKey, opts)
		if err != nil {
			return nil, err
		}
	}

	redactSecrets := collectRedactSecrets(cfg)
	tried := make(map[string]bool)
	var attempts []model.AttemptRecord
	var lastErr error
	for attempt, rc := range candidates {
		cand := rc.Provider
		actualTargetModel := rc.Model
		tried[cand.Name] = true
		adp, exists := r.adapters[cand.Type]
		if !exists {
			adp = &adapter.OpenAICompatibleAdapter{}
		}

		var actualModel string
		if rc.FromRoute {
			actualModel = actualTargetModel
		} else if req.TargetProvider != "" || req.NoFallback {
			actualModel = actualTargetModel
			for _, m := range cand.Models {
				if m == actualTargetModel || adapter.NormalizeModel(m) == adapter.NormalizeModel(actualTargetModel) {
					actualModel = m
					break
				}
			}
		} else {
			actualModel = r.mapToSupportedModel(cfg, cand, actualTargetModel)
		}
		if actualModel != targetModel {
			log.Printf("[Router] model mapped %s -> %s (provider=%s)", targetModel, actualModel, cand.Name)
		} else if cfg.VerboseLogging {
			log.Printf("[Router] dispatch client=%s model=%s provider=%s affinity=%s", req.Client, actualModel, cand.Name, affinityKey)
		}

		trace.Event(ctx, "upstream.start", map[string]interface{}{"attempt": attempt + 1, "provider": cand.Name, "model": actualModel})
		adapter.TraceToolHistory(ctx, req)

		startTime := time.Now()
		releaseLease := r.pool.acquireLease(cand, actualModel)
		res, execErr := adp.Execute(ctx, r.client, cand, actualModel, req)
		releaseLease()
		dur := time.Since(startTime)
		execErr = trace.Redact(execErr, redactSecrets...)
		if execErr != nil {
			if isToolRejectionError(execErr, opts.wantTools) {
				r.pool.noteToolRejection(cand.Name, actualModel)
			} else {
				r.pool.markFailure(cand.Name, actualModel, execErr)
			}
		}
		fields := map[string]interface{}{"attempt": attempt + 1, "provider": cand.Name, "model": actualModel, "duration_ms": dur.Milliseconds(), "success": execErr == nil}
		if execErr != nil {
			fields["error"] = execErr.Error()
		}
		trace.Event(ctx, "upstream.end", fields)
		if res != nil {
			for _, tc := range res.ToolCalls {
				trace.Event(ctx, "tool.output", map[string]interface{}{"call_id": tc.ID, "provider": cand.Name})
			}
		}

		if execErr == nil {
			verifiedOnly := strings.EqualFold(originalRequestedModel, "auto")
			hasFallback := attempt+1 < len(candidates) || (!fromRoute && cfg.IsAutoFallbackEnabled() && len(r.getFallbackCandidates(cfg, tried, verifiedOnly)) > 0)
			canFailover := hasFallback && req.TargetProvider == "" && !req.NoFallback && ctx.Err() == nil
			if isEmptyModelResult(res) && canFailover {
				lastErr = fmt.Errorf("[%s] returned empty response", cand.Name)
				attempts = appendAttempt(attempts, cand.Name, actualModel, "empty_response", http.StatusOK, dur, nil)
				log.Printf("[Router] empty response from provider=%s model=%s, trying next candidate", cand.Name, actualModel)
				continue
			}
			if _, deadTurn := applyToolCallRescue(res, req.Tools); deadTurn && canFailover {
				if opts.wantTools {
					r.pool.noteToolRejection(cand.Name, actualModel)
				}
				lastErr = fmt.Errorf("[%s] returned unparseable inline tool call", cand.Name)
				attempts = appendAttempt(attempts, cand.Name, actualModel, "dead_tool_call", http.StatusOK, dur, nil)
				log.Printf("[Router] unparseable inline tool call from provider=%s model=%s, trying next candidate", cand.Name, actualModel)
				continue
			}
			r.pool.markSuccess(cand.Name, actualModel)
			if opts.wantTools {
				r.pool.clearToolRejections(cand.Name, actualModel)
			}
			attempts = appendAttempt(attempts, cand.Name, actualModel, "ok", http.StatusOK, dur, nil)
			res.ProviderUsed = cand.Name
			res.ExecutedModel = actualModel
			res.FailoverUsed = len(attempts) > 1
			r.recordAffinity(affinityKey, cand.Name, actualModel)
			if r.metrics != nil {
				r.metrics.RecordWithOptions(metrics.RecordOptions{
					Client:           req.Client,
					RequestedModel:   originalRequestedModel,
					Provider:         cand.Name,
					Model:            actualModel,
					PromptTokens:     res.InputTokens,
					CompletionTokens: res.OutputTokens,
					CachedTokens:     res.CachedTokens,
					ReasoningTokens:  res.ReasoningTokens,
					Duration:         dur,
					TTFTMs:           0,
					StatusCode:       http.StatusOK,
					Attempts:         attempts,
				})
			}
			return res, nil
		}

		statusCode := metrics.ExtractHTTPStatusCode(execErr)
		attempts = appendAttempt(attempts, cand.Name, actualModel, classifyAttemptOutcome(execErr), statusCode, dur, execErr)
		if r.metrics != nil {
			r.metrics.RecordWithOptions(metrics.RecordOptions{
				Client:         req.Client,
				RequestedModel: originalRequestedModel,
				Provider:       cand.Name,
				Model:          actualModel,
				Duration:       dur,
				TTFTMs:         0,
				StatusCode:     statusCode,
				Err:            execErr,
				Attempts:       attempts,
			})
		}
		lastErr = execErr
		if ctx.Err() != nil || req.TargetProvider != "" || req.NoFallback || isNonRetryableClientError(execErr) {
			return nil, execErr
		}

		if !fromRoute && isQuotaExhausted(execErr) && cfg.IsAutoFallbackEnabled() && ctx.Err() == nil {
			verifiedOnly := strings.EqualFold(originalRequestedModel, "auto")
			if altModel := r.getInProviderFallbackModel(cand, actualModel, verifiedOnly); altModel != "" {
				log.Printf("[Router] rate limited (429) on provider=%s model=%s, retrying with model=%s", cand.Name, actualModel, altModel)
				startTime2 := time.Now()
				res2, execErr2 := adp.Execute(ctx, r.client, cand, altModel, req)
				dur2 := time.Since(startTime2)
				execErr2 = trace.Redact(execErr2, redactSecrets...)
				if execErr2 == nil {
					applyToolCallRescue(res2, req.Tools)
					attempts = appendAttempt(attempts, cand.Name, altModel, "ok", http.StatusOK, dur2, nil)
					res2.ProviderUsed = cand.Name
					res2.ExecutedModel = altModel
					res2.FailoverUsed = len(attempts) > 1
					r.recordAffinity(affinityKey, cand.Name, altModel)
					if r.metrics != nil {
						r.metrics.RecordWithOptions(metrics.RecordOptions{
							Client:           req.Client,
							RequestedModel:   originalRequestedModel,
							Provider:         cand.Name,
							Model:            altModel,
							PromptTokens:     res2.InputTokens,
							CompletionTokens: res2.OutputTokens,
							CachedTokens:     res2.CachedTokens,
							ReasoningTokens:  res2.ReasoningTokens,
							Duration:         dur2,
							TTFTMs:           0,
							StatusCode:       http.StatusOK,
							Attempts:         attempts,
						})
					}
					return res2, nil
				}
				if isToolRejectionError(execErr2, opts.wantTools) {
					r.pool.noteToolRejection(cand.Name, altModel)
				} else {
					r.pool.markFailure(cand.Name, altModel, execErr2)
				}
				statusCode2 := metrics.ExtractHTTPStatusCode(execErr2)
				attempts = appendAttempt(attempts, cand.Name, altModel, classifyAttemptOutcome(execErr2), statusCode2, dur2, execErr2)
				if r.metrics != nil {
					r.metrics.RecordWithOptions(metrics.RecordOptions{
						Client:         req.Client,
						RequestedModel: originalRequestedModel,
						Provider:       cand.Name,
						Model:          altModel,
						Duration:       dur2,
						TTFTMs:         0,
						StatusCode:     statusCode2,
						Err:            execErr2,
						Attempts:       attempts,
					})
				}
				lastErr = execErr2
				if ctx.Err() != nil || isNonRetryableClientError(execErr2) {
					return nil, execErr2
				}
			}
		}
	}

	if !fromRoute && !req.NoFallback && cfg.IsAutoFallbackEnabled() && req.TargetProvider == "" && ctx.Err() == nil {
		verifiedOnly := strings.EqualFold(originalRequestedModel, "auto")
		fallbackCands := r.getFallbackCandidatesForOptions(cfg, tried, verifiedOnly, opts)
		for fbIdx, fb := range fallbackCands {
			if ctx.Err() != nil {
				break
			}
			cand := fb.Provider
			fallbackModel := fb.Model
			tried[cand.Name] = true
			hasMoreFallback := fbIdx+1 < len(fallbackCands) && ctx.Err() == nil
			log.Printf("[Router] primary candidate failed (%v), failing over to provider=%s model=%s", lastErr, cand.Name, fallbackModel)
			adp, exists := r.adapters[cand.Type]
			if !exists {
				adp = &adapter.OpenAICompatibleAdapter{}
			}
			startTime := time.Now()
			releaseLease := r.pool.acquireLease(cand, fallbackModel)
			res, execErr := adp.Execute(ctx, r.client, cand, fallbackModel, req)
			releaseLease()
			dur := time.Since(startTime)
			execErr = trace.Redact(execErr, redactSecrets...)
			if execErr == nil {
				if isEmptyModelResult(res) && hasMoreFallback {
					lastErr = fmt.Errorf("[%s] returned empty fallback response", cand.Name)
					attempts = appendAttempt(attempts, cand.Name, fallbackModel, "empty_response", http.StatusOK, dur, nil)
					log.Printf("[Router] empty fallback response from provider=%s model=%s, trying next candidate", cand.Name, fallbackModel)
					continue
				}
				if _, deadTurn := applyToolCallRescue(res, req.Tools); deadTurn && hasMoreFallback {
					if opts.wantTools {
						r.pool.noteToolRejection(cand.Name, fallbackModel)
					}
					lastErr = fmt.Errorf("[%s] returned unparseable inline fallback tool call", cand.Name)
					attempts = appendAttempt(attempts, cand.Name, fallbackModel, "dead_tool_call", http.StatusOK, dur, nil)
					log.Printf("[Router] unparseable inline fallback tool call from provider=%s model=%s, trying next candidate", cand.Name, fallbackModel)
					continue
				}
				r.pool.markSuccess(cand.Name, fallbackModel)
				if opts.wantTools {
					r.pool.clearToolRejections(cand.Name, fallbackModel)
				}
				attempts = appendAttempt(attempts, cand.Name, fallbackModel, "ok", http.StatusOK, dur, nil)
				res.ProviderUsed = cand.Name
				res.ExecutedModel = fallbackModel
				res.FailoverUsed = len(attempts) > 1
				r.recordAffinity(affinityKey, cand.Name, fallbackModel)
				if r.metrics != nil {
					r.metrics.RecordWithOptions(metrics.RecordOptions{
						Client:           req.Client,
						RequestedModel:   originalRequestedModel,
						Provider:         cand.Name,
						Model:            fallbackModel,
						PromptTokens:     res.InputTokens,
						CompletionTokens: res.OutputTokens,
						CachedTokens:     res.CachedTokens,
						ReasoningTokens:  res.ReasoningTokens,
						Duration:         dur,
						TTFTMs:           0,
						StatusCode:       http.StatusOK,
						Attempts:         attempts,
					})
				}
				return res, nil
			}
			if isToolRejectionError(execErr, opts.wantTools) {
				r.pool.noteToolRejection(cand.Name, fallbackModel)
			} else {
				r.pool.markFailure(cand.Name, fallbackModel, execErr)
			}
			statusCode := metrics.ExtractHTTPStatusCode(execErr)
			attempts = appendAttempt(attempts, cand.Name, fallbackModel, classifyAttemptOutcome(execErr), statusCode, dur, execErr)
			if r.metrics != nil {
				r.metrics.RecordWithOptions(metrics.RecordOptions{
					Client:         req.Client,
					RequestedModel: originalRequestedModel,
					Provider:       cand.Name,
					Model:          fallbackModel,
					Duration:       dur,
					TTFTMs:         0,
					StatusCode:     statusCode,
					Err:            execErr,
					Attempts:       attempts,
				})
			}
			lastErr = execErr
			if ctx.Err() != nil || isNonRetryableClientError(execErr) {
				return nil, execErr
			}
		}
	}

	return nil, fmt.Errorf("all candidate providers failed: %v", lastErr)
}

func (r *Router) ExecuteStreamWithRouting(ctx context.Context, targetModel string, req model.CodexRequest, onChunk func(chunk model.StreamChunk) error) (*model.ModelResult, error) {
	cfg := r.getConfig()
	originalRequestedModel := targetModel
	hasEnabledRoute := false
	if route, ok := cfg.FindRoute(targetModel); ok && route.IsEnabled() {
		hasEnabledRoute = true
	}
	if req.TargetProvider == "" && !hasEnabledRoute {
		if explicitProv, explicitModel := splitExplicitProviderModel(cfg, targetModel); explicitProv != "" {
			req.TargetProvider = explicitProv
			targetModel = explicitModel
		}
	}
	affinityKey, leadAffinityKey := computeAffinityKeys(req)
	opts := routeOptions{
		wantWebSearch:   requestHasWebSearch(req),
		wantTools:       requestHasTools(req),
		leadAffinityKey: leadAffinityKey,
	}
	var candidates []resolvedCandidate
	var fromRoute bool
	var err error
	if req.TargetProvider != "" {
		actualTargetModel := targetModel
		isProbe := isExplicitDiagnosticProbeClient(req.Client)
		for _, p := range cfg.Providers {
			if strings.EqualFold(p.Name, req.TargetProvider) {
				if !isProbe && !cfg.IsProviderNameActive(p.Name) {
					return nil, fmt.Errorf("target provider [%s] is disabled", p.Name)
				}
				if actualTargetModel == "" || strings.EqualFold(actualTargetModel, "auto") {
					var ok bool
					actualTargetModel, ok = r.getCheapFallbackAvailableModel(cfg, p)
					if !ok {
						if isProbe {
							actualTargetModel = r.getCheapFallbackModel(cfg, p)
						} else {
							return nil, fmt.Errorf("target provider [%s] has no available models", p.Name)
						}
					}
				} else if !isProbe && isModelDisabledOnProvider(p, actualTargetModel, adapter.NormalizeModel(actualTargetModel)) {
					return nil, fmt.Errorf("model [%s] is disabled on provider [%s]", actualTargetModel, p.Name)
				}
				candidates = []resolvedCandidate{{Provider: p, Model: actualTargetModel, FromRoute: false}}
				break
			}
		}
		if len(candidates) == 0 {
			return nil, fmt.Errorf("target provider [%s] not found", req.TargetProvider)
		}
	} else {
		candidates, fromRoute, err = r.resolveExecutionCandidatesForOptions(cfg, targetModel, req.NoFallback, affinityKey, opts)
		if err != nil {
			return nil, err
		}
	}

	redactSecrets := collectRedactSecrets(cfg)
	tried := make(map[string]bool)
	var attempts []model.AttemptRecord
	var lastErr error
	for attempt, rc := range candidates {
		cand := rc.Provider
		actualTargetModel := rc.Model
		tried[cand.Name] = true
		adp, exists := r.adapters[cand.Type]
		if !exists {
			adp = &adapter.OpenAICompatibleAdapter{}
		}

		var actualModel string
		if rc.FromRoute {
			actualModel = actualTargetModel
		} else if req.TargetProvider != "" || req.NoFallback {
			actualModel = actualTargetModel
			for _, m := range cand.Models {
				if m == actualTargetModel || adapter.NormalizeModel(m) == adapter.NormalizeModel(actualTargetModel) {
					actualModel = m
					break
				}
			}
		} else {
			actualModel = r.mapToSupportedModel(cfg, cand, actualTargetModel)
		}
		if actualModel != targetModel {
			log.Printf("[Router] stream model mapped %s -> %s (provider=%s)", targetModel, actualModel, cand.Name)
		} else if cfg.VerboseLogging {
			log.Printf("[Router] stream dispatch client=%s model=%s provider=%s affinity=%s", req.Client, actualModel, cand.Name, affinityKey)
		}

		trace.Event(ctx, "upstream.start", map[string]interface{}{"attempt": attempt + 1, "provider": cand.Name, "model": actualModel})
		adapter.TraceToolHistory(ctx, req)

		startTime := time.Now()
		var ttft time.Duration
		emitted := false
		chunksSent := 0
		verifiedOnly := strings.EqualFold(originalRequestedModel, "auto")
		hasFallback := attempt+1 < len(candidates) || (!fromRoute && cfg.IsAutoFallbackEnabled() && len(r.getFallbackCandidates(cfg, tried, verifiedOnly)) > 0)
		canFailover := hasFallback && req.TargetProvider == "" && !req.NoFallback && ctx.Err() == nil
		rescueStream := adapter.NewStreamCommitRescue(req.Tools, canFailover, func(chunk model.StreamChunk) error {
			hasPayload := chunk.Text != "" || chunk.ReasoningText != "" || len(chunk.ToolCalls) > 0
			if hasPayload {
				if ttft == 0 {
					ttft = time.Since(startTime)
				}
				emitted = true
			}
			chunk.ProviderUsed = cand.Name
			if onChunk != nil {
				return onChunk(chunk)
			}
			return nil
		})
		releaseLease := r.pool.acquireLease(cand, actualModel)
		res, execErr := adp.ExecuteStream(ctx, r.client, cand, actualModel, req, func(chunk model.StreamChunk) error {
			chunksSent++
			chunk.ProviderUsed = cand.Name
			return rescueStream.OnChunk(chunk)
		})
		releaseLease()
		canFailover = canFailover && ctx.Err() == nil
		deadTurn := false
		if execErr == nil {
			var finishErr error
			_, deadTurn, finishErr = rescueStream.Finish(res, canFailover)
			if finishErr != nil {
				execErr = finishErr
			}
		}
		dur := time.Since(startTime)
		execErr = trace.Redact(execErr, redactSecrets...)
		if execErr != nil {
			if isToolRejectionError(execErr, opts.wantTools) {
				r.pool.noteToolRejection(cand.Name, actualModel)
			} else {
				r.pool.markFailure(cand.Name, actualModel, execErr)
			}
		}
		fields := map[string]interface{}{"attempt": attempt + 1, "provider": cand.Name, "model": actualModel, "duration_ms": dur.Milliseconds(), "ttft_ms": ttft.Milliseconds(), "success": execErr == nil}
		if execErr != nil {
			fields["error"] = execErr.Error()
		}
		trace.Event(ctx, "upstream.end", fields)
		if res != nil {
			for _, tc := range res.ToolCalls {
				trace.Event(ctx, "tool.output", map[string]interface{}{"call_id": tc.ID, "provider": cand.Name})
			}
		}

		if execErr == nil {
			if chunksSent == 0 && isEmptyModelResult(res) && canFailover {
				lastErr = fmt.Errorf("[%s] returned empty stream response", cand.Name)
				attempts = appendAttempt(attempts, cand.Name, actualModel, "empty_response", http.StatusOK, dur, nil)
				log.Printf("[Router] empty stream response from provider=%s model=%s, trying next candidate", cand.Name, actualModel)
				continue
			}
			if deadTurn && canFailover {
				if opts.wantTools {
					r.pool.noteToolRejection(cand.Name, actualModel)
				}
				lastErr = fmt.Errorf("[%s] returned unparseable inline stream tool call", cand.Name)
				attempts = appendAttempt(attempts, cand.Name, actualModel, "dead_tool_call", http.StatusOK, dur, nil)
				log.Printf("[Router] unparseable inline stream tool call from provider=%s model=%s, trying next candidate", cand.Name, actualModel)
				continue
			}
			r.pool.markSuccess(cand.Name, actualModel)
			if opts.wantTools {
				r.pool.clearToolRejections(cand.Name, actualModel)
			}
			attempts = appendAttempt(attempts, cand.Name, actualModel, "ok", http.StatusOK, dur, nil)
			res.ProviderUsed = cand.Name
			res.ExecutedModel = actualModel
			res.FailoverUsed = len(attempts) > 1
			r.recordAffinity(affinityKey, cand.Name, actualModel)
			if r.metrics != nil {
				r.metrics.RecordWithOptions(metrics.RecordOptions{
					Client:           req.Client,
					RequestedModel:   originalRequestedModel,
					Provider:         cand.Name,
					Model:            actualModel,
					PromptTokens:     res.InputTokens,
					CompletionTokens: res.OutputTokens,
					CachedTokens:     res.CachedTokens,
					ReasoningTokens:  res.ReasoningTokens,
					Duration:         dur,
					TTFTMs:           ttft.Milliseconds(),
					StatusCode:       http.StatusOK,
					Attempts:         attempts,
				})
			}
			return res, nil
		}

		statusCode := metrics.ExtractHTTPStatusCode(execErr)
		attempts = appendAttempt(attempts, cand.Name, actualModel, classifyAttemptOutcome(execErr), statusCode, dur, execErr)
		if r.metrics != nil {
			r.metrics.RecordWithOptions(metrics.RecordOptions{
				Client:         req.Client,
				RequestedModel: originalRequestedModel,
				Provider:       cand.Name,
				Model:          actualModel,
				Duration:       dur,
				TTFTMs:         ttft.Milliseconds(),
				StatusCode:     statusCode,
				Err:            execErr,
				Attempts:       attempts,
			})
		}
		if emitted || ctx.Err() != nil || req.TargetProvider != "" || req.NoFallback || isNonRetryableClientError(execErr) {
			return nil, execErr
		}
		lastErr = execErr

		if !fromRoute && isQuotaExhausted(execErr) && cfg.IsAutoFallbackEnabled() && !emitted && ctx.Err() == nil {
			verifiedOnly := strings.EqualFold(originalRequestedModel, "auto")
			if altModel := r.getInProviderFallbackModel(cand, actualModel, verifiedOnly); altModel != "" {
				log.Printf("[Router] stream rate limited (429) on provider=%s model=%s, retrying with model=%s", cand.Name, actualModel, altModel)
				startTime2 := time.Now()
				var ttft2 time.Duration
				hasAfterInProv := attempt+1 < len(candidates) || len(r.getFallbackCandidates(cfg, tried, verifiedOnly)) > 0
				rescueStream2 := adapter.NewStreamCommitRescue(req.Tools, hasAfterInProv, func(chunk model.StreamChunk) error {
					hasPayload := chunk.Text != "" || chunk.ReasoningText != "" || len(chunk.ToolCalls) > 0
					if hasPayload {
						if ttft2 == 0 {
							ttft2 = time.Since(startTime2)
						}
						emitted = true
					}
					chunk.ProviderUsed = cand.Name
					if onChunk != nil {
						return onChunk(chunk)
					}
					return nil
				})
				releaseLease2 := r.pool.acquireLease(cand, altModel)
				res2, execErr2 := adp.ExecuteStream(ctx, r.client, cand, altModel, req, func(chunk model.StreamChunk) error {
					chunk.ProviderUsed = cand.Name
					return rescueStream2.OnChunk(chunk)
				})
				releaseLease2()
				if execErr2 == nil {
					if _, _, finishErr := rescueStream2.Finish(res2, false); finishErr != nil {
						execErr2 = finishErr
					}
				}
				dur2 := time.Since(startTime2)
				execErr2 = trace.Redact(execErr2, redactSecrets...)
				if execErr2 == nil {
					r.pool.markSuccess(cand.Name, altModel)
					if opts.wantTools {
						r.pool.clearToolRejections(cand.Name, altModel)
					}
					attempts = appendAttempt(attempts, cand.Name, altModel, "ok", http.StatusOK, dur2, nil)
					res2.ProviderUsed = cand.Name
					res2.ExecutedModel = altModel
					res2.FailoverUsed = len(attempts) > 1
					r.recordAffinity(affinityKey, cand.Name, altModel)
					if r.metrics != nil {
						r.metrics.RecordWithOptions(metrics.RecordOptions{
							Client:           req.Client,
							RequestedModel:   originalRequestedModel,
							Provider:         cand.Name,
							Model:            altModel,
							PromptTokens:     res2.InputTokens,
							CompletionTokens: res2.OutputTokens,
							CachedTokens:     res2.CachedTokens,
							ReasoningTokens:  res2.ReasoningTokens,
							Duration:         dur2,
							TTFTMs:           ttft2.Milliseconds(),
							StatusCode:       http.StatusOK,
							Attempts:         attempts,
						})
					}
					return res2, nil
				}
				if isToolRejectionError(execErr2, opts.wantTools) {
					r.pool.noteToolRejection(cand.Name, altModel)
				} else {
					r.pool.markFailure(cand.Name, altModel, execErr2)
				}
				statusCode2 := metrics.ExtractHTTPStatusCode(execErr2)
				attempts = appendAttempt(attempts, cand.Name, altModel, classifyAttemptOutcome(execErr2), statusCode2, dur2, execErr2)
				if r.metrics != nil {
					r.metrics.RecordWithOptions(metrics.RecordOptions{
						Client:         req.Client,
						RequestedModel: originalRequestedModel,
						Provider:       cand.Name,
						Model:          altModel,
						Duration:       dur2,
						TTFTMs:         ttft2.Milliseconds(),
						StatusCode:     statusCode2,
						Err:            execErr2,
						Attempts:       attempts,
					})
				}
				if emitted || ctx.Err() != nil || isNonRetryableClientError(execErr2) {
					return nil, execErr2
				}
				lastErr = execErr2
			}
		}
	}

	if !fromRoute && !req.NoFallback && cfg.IsAutoFallbackEnabled() && req.TargetProvider == "" && ctx.Err() == nil {
		verifiedOnly := strings.EqualFold(originalRequestedModel, "auto")
		fallbackCands := r.getFallbackCandidatesForOptions(cfg, tried, verifiedOnly, opts)
		for fbIdx, fb := range fallbackCands {
			if ctx.Err() != nil {
				break
			}
			cand := fb.Provider
			fallbackModel := fb.Model
			tried[cand.Name] = true
			hasMoreFallback := fbIdx+1 < len(fallbackCands) && ctx.Err() == nil
			log.Printf("[Router] primary stream candidate failed (%v), failing over to provider=%s model=%s", lastErr, cand.Name, fallbackModel)
			adp, exists := r.adapters[cand.Type]
			if !exists {
				adp = &adapter.OpenAICompatibleAdapter{}
			}
			startTime := time.Now()
			var ttft time.Duration
			emitted := false
			chunksSent := 0
			rescueStreamFB := adapter.NewStreamCommitRescue(req.Tools, hasMoreFallback, func(chunk model.StreamChunk) error {
				hasPayload := chunk.Text != "" || chunk.ReasoningText != "" || len(chunk.ToolCalls) > 0
				if hasPayload {
					if ttft == 0 {
						ttft = time.Since(startTime)
					}
					emitted = true
				}
				chunk.ProviderUsed = cand.Name
				if onChunk != nil {
					return onChunk(chunk)
				}
				return nil
			})
			releaseLease := r.pool.acquireLease(cand, fallbackModel)
			res, execErr := adp.ExecuteStream(ctx, r.client, cand, fallbackModel, req, func(chunk model.StreamChunk) error {
				chunksSent++
				chunk.ProviderUsed = cand.Name
				return rescueStreamFB.OnChunk(chunk)
			})
			releaseLease()
			deadTurn := false
			if execErr == nil {
				var finishErr error
				_, deadTurn, finishErr = rescueStreamFB.Finish(res, hasMoreFallback)
				if finishErr != nil {
					execErr = finishErr
				}
			}
			dur := time.Since(startTime)
			execErr = trace.Redact(execErr, redactSecrets...)
			if execErr == nil {
				if chunksSent == 0 && isEmptyModelResult(res) && hasMoreFallback {
					lastErr = fmt.Errorf("[%s] returned empty fallback stream response", cand.Name)
					attempts = appendAttempt(attempts, cand.Name, fallbackModel, "empty_response", http.StatusOK, dur, nil)
					log.Printf("[Router] empty fallback stream response from provider=%s model=%s, trying next candidate", cand.Name, fallbackModel)
					continue
				}
				if deadTurn && hasMoreFallback {
					if opts.wantTools {
						r.pool.noteToolRejection(cand.Name, fallbackModel)
					}
					lastErr = fmt.Errorf("[%s] returned unparseable inline fallback stream tool call", cand.Name)
					attempts = appendAttempt(attempts, cand.Name, fallbackModel, "dead_tool_call", http.StatusOK, dur, nil)
					log.Printf("[Router] unparseable inline fallback stream tool call from provider=%s model=%s, trying next candidate", cand.Name, fallbackModel)
					continue
				}
				r.pool.markSuccess(cand.Name, fallbackModel)
				if opts.wantTools {
					r.pool.clearToolRejections(cand.Name, fallbackModel)
				}
				attempts = appendAttempt(attempts, cand.Name, fallbackModel, "ok", http.StatusOK, dur, nil)
				res.ProviderUsed = cand.Name
				res.ExecutedModel = fallbackModel
				res.FailoverUsed = len(attempts) > 1
				r.recordAffinity(affinityKey, cand.Name, fallbackModel)
				if r.metrics != nil {
					r.metrics.RecordWithOptions(metrics.RecordOptions{
						Client:           req.Client,
						RequestedModel:   originalRequestedModel,
						Provider:         cand.Name,
						Model:            fallbackModel,
						PromptTokens:     res.InputTokens,
						CompletionTokens: res.OutputTokens,
						CachedTokens:     res.CachedTokens,
						ReasoningTokens:  res.ReasoningTokens,
						Duration:         dur,
						TTFTMs:           ttft.Milliseconds(),
						StatusCode:       http.StatusOK,
						Attempts:         attempts,
					})
				}
				return res, nil
			}
			if isToolRejectionError(execErr, opts.wantTools) {
				r.pool.noteToolRejection(cand.Name, fallbackModel)
			} else {
				r.pool.markFailure(cand.Name, fallbackModel, execErr)
			}
			statusCode := metrics.ExtractHTTPStatusCode(execErr)
			attempts = appendAttempt(attempts, cand.Name, fallbackModel, classifyAttemptOutcome(execErr), statusCode, dur, execErr)
			if r.metrics != nil {
				r.metrics.RecordWithOptions(metrics.RecordOptions{
					Client:         req.Client,
					RequestedModel: originalRequestedModel,
					Provider:       cand.Name,
					Model:          fallbackModel,
					Duration:       dur,
					TTFTMs:         ttft.Milliseconds(),
					StatusCode:     statusCode,
					Err:            execErr,
					Attempts:       attempts,
				})
			}
			if emitted || ctx.Err() != nil || isNonRetryableClientError(execErr) {
				return nil, execErr
			}
			lastErr = execErr
		}
	}

	return nil, fmt.Errorf("all candidate providers failed for stream request: %v", lastErr)
}
