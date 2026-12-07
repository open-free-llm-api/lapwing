package router

import (
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/open-free-llm-api/lapwing/internal/config"
)

const reliabilityHalfLife = 48 * time.Hour

type cooldownEntry struct {
	Until  time.Time
	Reason string
}

type reliabilityBucket struct {
	Successes float64
	Failures  float64
	UpdatedAt time.Time
}

type poolState struct {
	mu          sync.Mutex
	cooldowns   map[string]cooldownEntry
	reliability map[string]reliabilityBucket
	inFlight    map[string]int
	rpmWindow   map[string][]time.Time
	dailyCounts map[string]dailyBucket
}

type dailyBucket struct {
	Day   string
	Count int
}

func newPoolState() *poolState {
	return &poolState{
		cooldowns:   make(map[string]cooldownEntry),
		reliability: make(map[string]reliabilityBucket),
		inFlight:    make(map[string]int),
		rpmWindow:   make(map[string][]time.Time),
		dailyCounts: make(map[string]dailyBucket),
	}
}

func poolMemberKey(providerName, modelName string) string {
	return strings.ToLower(strings.TrimSpace(providerName)) + "::" + strings.ToLower(strings.TrimSpace(modelName))
}

func providerCooldownKey(providerName string) string {
	return strings.ToLower(strings.TrimSpace(providerName)) + "::*"
}

func decayBucket(b reliabilityBucket, now time.Time) reliabilityBucket {
	if b.UpdatedAt.IsZero() || !now.After(b.UpdatedAt) {
		b.UpdatedAt = now
		return b
	}
	elapsed := now.Sub(b.UpdatedAt)
	factor := math.Pow(0.5, float64(elapsed)/float64(reliabilityHalfLife))
	b.Successes *= factor
	b.Failures *= factor
	b.UpdatedAt = now
	return b
}

func quotaBucketKey(prov config.ProviderConfig, modelName string) string {
	if prov.ModelQuotas != nil {
		if qs, ok := prov.ModelQuotas[modelName]; ok && strings.TrimSpace(qs.PoolKey) != "" {
			return strings.TrimSpace(qs.PoolKey)
		}
	}
	if prov.QuotaSpec != nil && strings.TrimSpace(prov.QuotaSpec.PoolKey) != "" {
		return strings.TrimSpace(prov.QuotaSpec.PoolKey)
	}
	return poolMemberKey(prov.Name, modelName)
}

func effectiveQuotaSpec(prov config.ProviderConfig, modelName string) *config.QuotaSpec {
	if prov.ModelQuotas != nil {
		if qs, ok := prov.ModelQuotas[modelName]; ok {
			cp := qs
			return &cp
		}
	}
	if prov.QuotaSpec != nil {
		cp := *prov.QuotaSpec
		return &cp
	}
	return nil
}

func (ps *poolState) acquireLease(prov config.ProviderConfig, modelName string) func() {
	if ps == nil {
		return func() {}
	}
	mKey := poolMemberKey(prov.Name, modelName)
	qKey := quotaBucketKey(prov, modelName)
	now := time.Now()
	day := now.UTC().Format("2006-01-02")

	ps.mu.Lock()
	ps.inFlight[mKey]++
	if qKey != mKey {
		ps.inFlight[qKey]++
	}
	ps.rpmWindow[qKey] = append(pruneOlderThan(ps.rpmWindow[qKey], now.Add(-1*time.Minute)), now)
	db := ps.dailyCounts[qKey]
	if db.Day != day {
		db = dailyBucket{Day: day}
	}
	db.Count++
	ps.dailyCounts[qKey] = db
	ps.mu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			ps.mu.Lock()
			if ps.inFlight[mKey] > 0 {
				ps.inFlight[mKey]--
			}
			if qKey != mKey && ps.inFlight[qKey] > 0 {
				ps.inFlight[qKey]--
			}
			ps.mu.Unlock()
		})
	}
}

func pruneOlderThan(ts []time.Time, cutoff time.Time) []time.Time {
	idx := 0
	for idx < len(ts) && ts[idx].Before(cutoff) {
		idx++
	}
	if idx == 0 {
		return ts
	}
	out := make([]time.Time, len(ts)-idx)
	copy(out, ts[idx:])
	return out
}

func (ps *poolState) markSuccess(providerName, modelName string) {
	ps.markSuccessAt(providerName, modelName, time.Now())
}

func (ps *poolState) markSuccessAt(providerName, modelName string, now time.Time) {
	if ps == nil {
		return
	}
	mKey := poolMemberKey(providerName, modelName)
	pKey := providerCooldownKey(providerName)
	ps.mu.Lock()
	delete(ps.cooldowns, mKey)
	delete(ps.cooldowns, pKey)
	b := decayBucket(ps.reliability[mKey], now)
	b.Successes += 1.0
	ps.reliability[mKey] = b
	ps.mu.Unlock()
}

func classifyCooldownForError(err error) (time.Duration, string, bool) {
	if err == nil {
		return 0, "", false
	}
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "http 401") || strings.Contains(msg, "401 unauthorized") || strings.Contains(msg, "invalid_api_key") || strings.Contains(msg, "invalid api key") || strings.Contains(msg, "authentication_error"):
		return 10 * time.Minute, "auth_invalid", true
	case strings.Contains(msg, "http 403") || strings.Contains(msg, "403 forbidden") || strings.Contains(msg, "permission_denied") || strings.Contains(msg, "account_suspended"):
		return 10 * time.Minute, "auth_forbidden", true
	case strings.Contains(msg, "http 402") || strings.Contains(msg, "payment required") || strings.Contains(msg, "insufficient_quota"):
		return 10 * time.Minute, "quota_revoked", true
	case strings.Contains(msg, "http 410") || strings.Contains(msg, "410 gone") || strings.Contains(msg, "model_not_found") || strings.Contains(msg, "does not exist"):
		return 30 * time.Minute, "retired_or_not_found", false
	case isQuotaExhausted(err):
		return 60 * time.Second, "rate_limited", false
	case strings.Contains(msg, "http 405") || strings.Contains(msg, "http 500") || strings.Contains(msg, "http 502") || strings.Contains(msg, "http 503") || strings.Contains(msg, "http 504"):
		return 20 * time.Second, "upstream_5xx", false
	case strings.Contains(msg, "connection refused") || strings.Contains(msg, "dial tcp") || strings.Contains(msg, "i/o timeout") || strings.Contains(msg, "tls handshake timeout") || strings.Contains(msg, "context deadline exceeded") || strings.Contains(msg, "no such host") || strings.Contains(msg, "eof"):
		return 30 * time.Second, "transport_failure", false
	default:
		return 0, "", false
	}
}

func (ps *poolState) markFailure(providerName, modelName string, err error) {
	ps.markFailureAt(providerName, modelName, err, time.Now())
}

func (ps *poolState) markFailureAt(providerName, modelName string, err error, now time.Time) {
	if ps == nil || err == nil {
		return
	}
	dur, reason, providerWide := classifyCooldownForError(err)
	mKey := poolMemberKey(providerName, modelName)
	pKey := providerCooldownKey(providerName)
	cooldownKey := mKey
	if providerWide {
		cooldownKey = pKey
	}
	ps.mu.Lock()
	if dur > 0 {
		newUntil := now.Add(dur)
		// Never shorten an active longer cooldown (prevents freellmapi #1877).
		if existing, ok := ps.cooldowns[cooldownKey]; !ok || newUntil.After(existing.Until) {
			ps.cooldowns[cooldownKey] = cooldownEntry{
				Until:  newUntil,
				Reason: reason,
			}
		}
	}
	// Attribute key/account errors to the provider scope so they do not poison model reliability.
	relKey := mKey
	if providerWide {
		relKey = pKey
	}
	b := decayBucket(ps.reliability[relKey], now)
	b.Failures += 1.0
	ps.reliability[relKey] = b
	ps.mu.Unlock()
}

func (ps *poolState) clearProviderCooldowns() {
	if ps == nil {
		return
	}
	ps.mu.Lock()
	for k := range ps.cooldowns {
		if strings.HasSuffix(k, "::*") {
			delete(ps.cooldowns, k)
		}
	}
	ps.mu.Unlock()
}

func (ps *poolState) cooldownRemaining(providerName, modelName string, now time.Time) time.Duration {
	if ps == nil {
		return 0
	}
	mKey := poolMemberKey(providerName, modelName)
	pKey := providerCooldownKey(providerName)
	ps.mu.Lock()
	defer ps.mu.Unlock()
	var maxRem time.Duration
	for _, key := range []string{mKey, pKey} {
		ent, ok := ps.cooldowns[key]
		if !ok {
			continue
		}
		if !ent.Until.After(now) {
			delete(ps.cooldowns, key)
			continue
		}
		if rem := ent.Until.Sub(now); rem > maxRem {
			maxRem = rem
		}
	}
	return maxRem
}

func (ps *poolState) reliabilityAt(providerName, modelName string, now time.Time) float64 {
	if ps == nil {
		return 1.0
	}
	mKey := poolMemberKey(providerName, modelName)
	ps.mu.Lock()
	b, ok := ps.reliability[mKey]
	ps.mu.Unlock()
	if !ok {
		return 1.0
	}
	b = decayBucket(b, now)
	return (b.Successes + 2.0) / (b.Successes + b.Failures + 2.0)
}

func (ps *poolState) scoreMember(prov config.ProviderConfig, modelName string, latencyMs int64, isDefaultModel bool) float64 {
	now := time.Now()
	day := now.UTC().Format("2006-01-02")
	mKey := poolMemberKey(prov.Name, modelName)
	qKey := quotaBucketKey(prov, modelName)
	qs := effectiveQuotaSpec(prov, modelName)

	ps.mu.Lock()
	inFlight := ps.inFlight[qKey]
	if inFlight < ps.inFlight[mKey] {
		inFlight = ps.inFlight[mKey]
	}
	rpmList := pruneOlderThan(ps.rpmWindow[qKey], now.Add(-1*time.Minute))
	ps.rpmWindow[qKey] = rpmList
	rpmUsed := len(rpmList)
	rpdUsed := 0
	if db, ok := ps.dailyCounts[qKey]; ok && db.Day == day {
		rpdUsed = db.Count
	}
	ps.mu.Unlock()

	score := 100.0
	if isDefaultModel {
		score += 15.0
	}

	// Headroom ramp: smoothly down-rank when remaining quota drops below 20%
	if qs != nil {
		if qs.RPM > 0 {
			rem := float64(qs.RPM-rpmUsed) / float64(qs.RPM)
			if rem < 0 {
				rem = 0
			}
			if rem < 0.20 {
				score -= (1.0 - rem/0.20) * 40.0
			}
		}
		if qs.RPD > 0 {
			rem := float64(qs.RPD-rpdUsed) / float64(qs.RPD)
			if rem < 0 {
				rem = 0
			}
			if rem < 0.20 {
				score -= (1.0 - rem/0.20) * 40.0
			}
		}
		if strings.EqualFold(qs.QuotaType, "credits") {
			// Prefer recurring free quotas before one-time credits
			score -= 10.0
		}
	}

	// Spread concurrent bursts across pooled keys/providers
	score -= float64(inFlight) * 18.0

	// Latency factor (prefer measured low-latency nodes)
	if latencyMs > 0 {
		latPenalty := float64(latencyMs) / 250.0
		if latPenalty > 25.0 {
			latPenalty = 25.0
		}
		score -= latPenalty
	}

	// Decayed reliability factor (recent failures lower rank; 48h half-life lets recovered nodes rebound)
	rel := ps.reliabilityAt(prov.Name, modelName, now)
	score -= (1.0 - rel) * 30.0

	return score
}

func isChatCapableModelName(name string) bool {
	nl := strings.ToLower(strings.TrimSpace(name))
	if nl == "" {
		return false
	}
	for _, nonChat := range []string{"embedding", "transcribe", "-tts", "tts-preview", "image", "imagen", "lyria", "robotics", "banana", "computer-use"} {
		if strings.Contains(nl, nonChat) {
			return false
		}
	}
	return true
}

type pooledChoice struct {
	Provider config.ProviderConfig
	Model    string
	Cooldown time.Duration
	Score    float64
}

// CountVerifiedAutoPool returns the count of active credentialed providers and
// verified chat-capable models eligible for the smart auto pool.
func CountVerifiedAutoPool(cfg *config.Config) (providers int, models int) {
	if cfg == nil {
		return 0, 0
	}
	providerByName := make(map[string]config.ProviderConfig, len(cfg.Providers))
	for _, p := range cfg.Providers {
		providerByName[p.Name] = p
	}
	for _, name := range effectiveActiveNames(cfg) {
		p, ok := providerByName[name]
		if !ok || providerMissingRequiredCredentials(p) {
			continue
		}
		provCount := 0
		for _, m := range p.Models {
			trimmed := strings.TrimSpace(m)
			if trimmed == "" || !isChatCapableModelName(trimmed) || !isModelVerifiedAvailableOnProvider(p, trimmed) {
				continue
			}
			provCount++
		}
		if provCount > 0 {
			providers++
			models += provCount
		}
	}
	return providers, models
}

func (r *Router) rankPoolChoices(cfg *config.Config, activeNames []string, providerByName map[string]config.ProviderConfig, defaultTarget string) []pooledChoice {
	now := time.Now()
	var choices []pooledChoice
	defProv, defModel := splitExplicitProviderModel(cfg, defaultTarget)
	if strings.EqualFold(defModel, "auto") {
		defModel = ""
	}

	for _, name := range activeNames {
		p, ok := providerByName[name]
		if !ok || providerMissingRequiredCredentials(p) {
			continue
		}
		var candModels []string
		for _, m := range p.Models {
			if !isChatCapableModelName(m) || !isModelVerifiedAvailableOnProvider(p, m) {
				continue
			}
			candModels = append(candModels, m)
		}
		if len(candModels) == 0 {
			continue
		}

		// Pick the best available model on this provider
		var bestChoice *pooledChoice
		for _, m := range candModels {
			cd := r.pool.cooldownRemaining(p.Name, m, now)
			lat := r.estimateProviderLatency(p, m)
			isDef := defModel != "" && strings.EqualFold(m, defModel) && (defProv == "" || p.Name == defProv)
			sc := r.pool.scoreMember(p, m, lat, isDef)
			c := pooledChoice{
				Provider: p,
				Model:    m,
				Cooldown: cd,
				Score:    sc,
			}
			if bestChoice == nil {
				bestChoice = &c
				continue
			}
			// Prefer non-cooled-down over cooled-down, then higher score
			if (bestChoice.Cooldown > 0 && c.Cooldown == 0) ||
				((bestChoice.Cooldown == 0) == (c.Cooldown == 0) && c.Score > bestChoice.Score) {
				bestChoice = &c
			}
		}
		if bestChoice != nil {
			choices = append(choices, *bestChoice)
		}
	}

	sort.SliceStable(choices, func(i, j int) bool {
		ci, cj := choices[i].Cooldown, choices[j].Cooldown
		if (ci == 0) != (cj == 0) {
			return ci == 0
		}
		if ci > 0 && cj > 0 && ci != cj {
			return ci < cj
		}
		return choices[i].Score > choices[j].Score
	})
	return choices
}

func (r *Router) deprioritizeCooledDown(cands []config.ProviderConfig, targetModel string) []config.ProviderConfig {
	if len(cands) <= 1 || r.pool == nil {
		return cands
	}
	now := time.Now()
	var healthy []config.ProviderConfig
	var cooled []struct {
		p  config.ProviderConfig
		cd time.Duration
	}
	for _, c := range cands {
		if cd := r.pool.cooldownRemaining(c.Name, targetModel, now); cd > 0 {
			cooled = append(cooled, struct {
				p  config.ProviderConfig
				cd time.Duration
			}{p: c, cd: cd})
		} else {
			healthy = append(healthy, c)
		}
	}
	if len(cooled) == 0 {
		return cands
	}
	sort.SliceStable(cooled, func(i, j int) bool {
		return cooled[i].cd < cooled[j].cd
	})
	out := make([]config.ProviderConfig, 0, len(cands))
	out = append(out, healthy...)
	for _, item := range cooled {
		out = append(out, item.p)
	}
	return out
}
