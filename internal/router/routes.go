package router

import (
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/open-free-llm-api/lapwing/internal/adapter"
	"github.com/open-free-llm-api/lapwing/internal/config"
)

type AutoPoolCandidate struct {
	Provider   string `json:"provider"`
	Model      string `json:"model"`
	CooldownMs int64  `json:"cooldown_ms,omitempty"`
}

// PreviewAutoPool returns the live ranked (provider, model) list that the built-in
// auto route currently selects from when running in auto_pool mode.
func (r *Router) PreviewAutoPool() []AutoPoolCandidate {
	if r == nil {
		return nil
	}
	cfg := r.getConfig()
	if cfg == nil {
		return nil
	}
	activeNames := effectiveActiveNames(cfg)
	providerByName := make(map[string]config.ProviderConfig, len(cfg.Providers))
	for _, p := range cfg.Providers {
		providerByName[p.Name] = p
	}
	autoTarget := strings.TrimSpace(cfg.DefaultModel)
	if strings.EqualFold(autoTarget, "auto") {
		autoTarget = ""
	}
	ranked := r.rankPoolChoices(cfg, activeNames, providerByName, autoTarget)
	out := make([]AutoPoolCandidate, 0, len(ranked))
	for _, pc := range ranked {
		out = append(out, AutoPoolCandidate{
			Provider:   pc.Provider.Name,
			Model:      pc.Model,
			CooldownMs: pc.Cooldown.Milliseconds(),
		})
	}
	return out
}

type resolvedCandidate struct {
	Provider  config.ProviderConfig
	Model     string
	FromRoute bool
}

func (r *Router) nextRouteRR(routeID string) uint64 {
	key := strings.ToLower(strings.TrimSpace(routeID))
	r.routeRRMu.Lock()
	defer r.routeRRMu.Unlock()
	if r.routeRR == nil {
		r.routeRR = make(map[string]uint64)
	}
	v := r.routeRR[key]
	r.routeRR[key] = v + 1
	return v
}

func matchModelOnProvider(p config.ProviderConfig, targetModel string) string {
	cleanTarget := adapter.NormalizeModel(targetModel)
	for _, m := range p.Models {
		if m == targetModel || strings.EqualFold(m, targetModel) {
			return m
		}
	}
	for _, m := range p.Models {
		if adapter.NormalizeModel(m) == cleanTarget {
			return m
		}
	}
	return targetModel
}

func (r *Router) expandRouteTargets(cfg *config.Config, route config.RouteConfig, noFallback bool, affinityKey string) ([]resolvedCandidate, error) {
	activeNames := effectiveActiveNames(cfg)
	activeSet := make(map[string]bool, len(activeNames))
	for _, name := range activeNames {
		activeSet[strings.ToLower(name)] = true
	}

	providerByLower := make(map[string]config.ProviderConfig, len(cfg.Providers))
	for _, p := range cfg.Providers {
		providerByLower[strings.ToLower(p.Name)] = p
	}

	out := make([]resolvedCandidate, 0, len(route.Targets))
	seen := make(map[string]bool)
	enabledTargets := 0

	appendUnique := func(p config.ProviderConfig, modelName string) {
		key := strings.ToLower(p.Name) + "\x00" + strings.ToLower(modelName)
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, resolvedCandidate{
			Provider:  p,
			Model:     modelName,
			FromRoute: true,
		})
	}

	for _, t := range route.Targets {
		if !t.IsEnabled() {
			continue
		}
		targetModel := strings.TrimSpace(t.Model)
		if targetModel == "" {
			continue
		}
		enabledTargets++
		cleanModel := adapter.NormalizeModel(targetModel)

		if provName := strings.TrimSpace(t.Provider); provName != "" {
			p, exists := providerByLower[strings.ToLower(provName)]
			if !exists {
				continue
			}
			if !activeSet[strings.ToLower(p.Name)] || providerMissingRequiredCredentials(p) {
				continue
			}
			exactModel := matchModelOnProvider(p, targetModel)
			if !noFallback && isModelDisabledOnProvider(p, exactModel, targetModel, cleanModel) {
				continue
			}
			appendUnique(p, exactModel)
			continue
		}

		cands := r.findCandidatesForModel(cfg, targetModel, cleanModel, noFallback)
		if len(cands) > 0 {
			cands = r.applyPolicyToCandidates(cfg, cands, targetModel, affinityKey)
			cands = r.deprioritizeCooledDown(cands, targetModel)
			for _, p := range cands {
				exactModel := matchModelOnProvider(p, targetModel)
				appendUnique(p, exactModel)
			}
		}
	}

	if enabledTargets == 0 {
		return nil, fmt.Errorf("route [%s] has no enabled target models", route.ID)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("route [%s] has no available active targets", route.ID)
	}

	now := time.Now()
	healthy := make([]resolvedCandidate, 0, len(out))
	cooled := make([]resolvedCandidate, 0)
	for _, c := range out {
		if r.pool != nil && r.pool.cooldownRemaining(c.Provider.Name, c.Model, now) > 0 {
			cooled = append(cooled, c)
		} else {
			healthy = append(healthy, c)
		}
	}

	if route.EffectiveStrategy() == config.RouteStrategyRoundRobin {
		if len(healthy) > 1 {
			offset := int(r.nextRouteRR(route.ID) % uint64(len(healthy)))
			rotated := make([]resolvedCandidate, 0, len(healthy))
			rotated = append(rotated, healthy[offset:]...)
			rotated = append(rotated, healthy[:offset]...)
			healthy = rotated
		} else if len(healthy) == 0 && len(cooled) > 1 {
			offset := int(r.nextRouteRR(route.ID) % uint64(len(cooled)))
			rotated := make([]resolvedCandidate, 0, len(cooled))
			rotated = append(rotated, cooled[offset:]...)
			rotated = append(rotated, cooled[:offset]...)
			cooled = rotated
		}
	}

	final := append(healthy, cooled...)
	if cfg.VerboseLogging && len(final) > 0 {
		log.Printf("[Router] route matched id=%s strategy=%s candidates=%d primary=%s/%s",
			route.ID, route.EffectiveStrategy(), len(final), final[0].Provider.Name, final[0].Model)
	}
	return final, nil
}

func (r *Router) resolveExecutionCandidates(cfg *config.Config, targetModel string, noFallback bool, affinityKey string) ([]resolvedCandidate, bool, error) {
	return r.resolveExecutionCandidatesForOptions(cfg, targetModel, noFallback, affinityKey, routeOptions{})
}

func (r *Router) resolveExecutionCandidatesForOptions(cfg *config.Config, targetModel string, noFallback bool, affinityKey string, opts routeOptions) ([]resolvedCandidate, bool, error) {
	if route, ok := cfg.FindRoute(targetModel); ok && route.IsEnabled() {
		if !route.IsAuto() || route.EffectiveStrategy() != config.RouteStrategyAutoPool {
			cands, err := r.expandRouteTargets(cfg, route, noFallback, affinityKey)
			return cands, true, err
		}
	}

	providers, resolvedModel, err := r.resolveRouteWithOptions(targetModel, noFallback, affinityKey, opts)
	if err != nil {
		return nil, false, err
	}
	out := make([]resolvedCandidate, 0, len(providers))
	for _, p := range providers {
		out = append(out, resolvedCandidate{
			Provider:  p,
			Model:     resolvedModel,
			FromRoute: false,
		})
	}
	return out, false, nil
}
