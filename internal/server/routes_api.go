package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/open-free-llm-api/lapwing/internal/adapter"
	"github.com/open-free-llm-api/lapwing/internal/config"
	"github.com/open-free-llm-api/lapwing/internal/router"
)

type RouteTargetStatus struct {
	Provider         string   `json:"provider,omitempty"`
	Model            string   `json:"model"`
	Enabled          bool     `json:"enabled"`
	Available        bool     `json:"available"`
	MatchedProviders []string `json:"matched_providers,omitempty"`
	Reason           string   `json:"reason,omitempty"`
}

type RouteStatusItem struct {
	ID               string              `json:"id"`
	Description      string              `json:"description,omitempty"`
	Strategy         string              `json:"strategy"`
	Enabled          bool                `json:"enabled"`
	Builtin          bool                `json:"builtin"`
	OverridesModel   bool                `json:"overrides_model"`
	Available        bool                `json:"available"`
	AvailableTargets int                 `json:"available_targets"`
	EnabledTargets   int                 `json:"enabled_targets"`
	TotalTargets     int                 `json:"total_targets"`
	PoolProviders    int                 `json:"pool_providers,omitempty"`
	PoolModels       int                 `json:"pool_models,omitempty"`
	Targets          []RouteTargetStatus `json:"targets"`
}

func isProviderModelDisabled(p config.ProviderConfig, modelName string) bool {
	if p.ModelStatus == nil {
		return false
	}
	if st, ok := p.ModelStatus[modelName]; ok && !st.Available {
		return true
	}
	clean := adapter.NormalizeModel(modelName)
	for k, st := range p.ModelStatus {
		if !st.Available && (strings.EqualFold(k, modelName) || adapter.NormalizeModel(k) == clean) {
			return true
		}
	}
	return false
}

func providerOffersModel(p config.ProviderConfig, targetModel string) (bool, string) {
	cleanTarget := adapter.NormalizeModel(targetModel)
	for _, m := range p.Models {
		if m == targetModel || strings.EqualFold(m, targetModel) {
			return true, m
		}
	}
	for _, m := range p.Models {
		if adapter.NormalizeModel(m) == cleanTarget {
			return true, m
		}
	}
	return false, ""
}

func evaluateRoutesStatus(cfg *config.Config, autoPool ...router.AutoPoolCandidate) []RouteStatusItem {
	if cfg == nil {
		return nil
	}

	activeSet := make(map[string]bool)
	if cfg.ActiveProviders == nil {
		for _, p := range cfg.Providers {
			activeSet[strings.ToLower(p.Name)] = true
		}
	} else {
		for _, name := range cfg.ActiveProviders {
			activeSet[strings.ToLower(name)] = true
		}
	}

	providerByLower := make(map[string]config.ProviderConfig, len(cfg.Providers))
	realModelIDs := make(map[string]bool)
	for _, p := range cfg.Providers {
		providerByLower[strings.ToLower(p.Name)] = p
		for _, m := range p.Models {
			trimmed := strings.TrimSpace(m)
			if trimmed == "" {
				continue
			}
			realModelIDs[strings.ToLower(trimmed)] = true
		}
	}
	activePoolProviders, activePoolModels := router.CountVerifiedAutoPool(cfg)

	effective := cfg.EffectiveRoutes()
	items := make([]RouteStatusItem, 0, len(effective))
	for _, rc := range effective {
		strategy := rc.EffectiveStrategy()
		isAuto := rc.IsAuto()
		targetStatuses := make([]RouteTargetStatus, 0, len(rc.Targets))
		enabledCount := 0
		availCount := 0

		for _, t := range rc.Targets {
			tEnabled := t.IsEnabled()
			ts := RouteTargetStatus{
				Provider: t.Provider,
				Model:    t.Model,
				Enabled:  tEnabled,
			}
			if !tEnabled {
				ts.Reason = "disabled"
				targetStatuses = append(targetStatuses, ts)
				continue
			}
			enabledCount++

			if t.Provider != "" {
				p, exists := providerByLower[strings.ToLower(t.Provider)]
				if !exists {
					ts.Reason = "provider_missing"
				} else if !activeSet[strings.ToLower(p.Name)] {
					ts.Reason = "provider_inactive"
				} else if isProviderModelDisabled(p, t.Model) {
					ts.Reason = "model_disabled"
				} else {
					ts.Available = true
					ts.MatchedProviders = []string{p.Name}
					availCount++
				}
			} else {
				var matched []string
				for _, p := range cfg.Providers {
					if !activeSet[strings.ToLower(p.Name)] {
						continue
					}
					if ok, exact := providerOffersModel(p, t.Model); ok && !isProviderModelDisabled(p, exact) {
						matched = append(matched, p.Name)
					}
				}
				if len(matched) > 0 {
					ts.Available = true
					ts.MatchedProviders = matched
					availCount++
				} else {
					ts.Reason = "no_matching_provider"
				}
			}
			targetStatuses = append(targetStatuses, ts)
		}

		routeAvail := availCount > 0
		poolProviders := 0
		poolModels := 0
		if isAuto && strategy == config.RouteStrategyAutoPool {
			poolProviders = activePoolProviders
			poolModels = activePoolModels
			if len(autoPool) > 0 {
				targetStatuses = make([]RouteTargetStatus, 0, len(autoPool))
				enabledCount = len(autoPool)
				availCount = 0
				for _, ap := range autoPool {
					isAvail := ap.CooldownMs <= 0
					reason := ""
					if isAvail {
						availCount++
					} else {
						reason = "cooldown"
					}
					targetStatuses = append(targetStatuses, RouteTargetStatus{
						Provider:         ap.Provider,
						Model:            ap.Model,
						Enabled:          true,
						Available:        isAvail,
						MatchedProviders: []string{ap.Provider},
						Reason:           reason,
					})
				}
				routeAvail = availCount > 0 || activePoolModels > 0
			} else {
				routeAvail = activePoolModels > 0
			}
		}

		items = append(items, RouteStatusItem{
			ID:               rc.ID,
			Description:      rc.Description,
			Strategy:         strategy,
			Enabled:          rc.IsEnabled(),
			Builtin:          isAuto,
			OverridesModel:   !isAuto && realModelIDs[strings.ToLower(rc.ID)],
			Available:        routeAvail,
			AvailableTargets: availCount,
			EnabledTargets:   enabledCount,
			TotalTargets:     len(targetStatuses),
			PoolProviders:    poolProviders,
			PoolModels:       poolModels,
			Targets:          targetStatuses,
		})
	}
	return items
}

func buildRouteModelEntry(item RouteStatusItem, now int64, activeProviders []string) map[string]interface{} {
	providers := make([]string, 0)
	seen := make(map[string]bool)
	if item.Builtin && item.Strategy == config.RouteStrategyAutoPool {
		for _, t := range item.Targets {
			if !t.Enabled || (item.Available && !t.Available) {
				continue
			}
			for _, mp := range t.MatchedProviders {
				if !seen[mp] {
					seen[mp] = true
					providers = append(providers, mp)
				}
			}
			if len(t.MatchedProviders) == 0 && t.Provider != "" && !seen[t.Provider] {
				seen[t.Provider] = true
				providers = append(providers, t.Provider)
			}
		}
	} else {
		for _, t := range item.Targets {
			if !t.Enabled {
				continue
			}
			if item.Available && !t.Available {
				continue
			}
			for _, mp := range t.MatchedProviders {
				if !seen[mp] {
					seen[mp] = true
					providers = append(providers, mp)
				}
			}
			if !item.Available && len(t.MatchedProviders) == 0 && t.Provider != "" && !seen[t.Provider] {
				seen[t.Provider] = true
				providers = append(providers, t.Provider)
			}
		}
	}

	desc := item.Description
	if desc == "" {
		if item.Builtin && item.Strategy == config.RouteStrategyAutoPool {
			desc = "Automatic routing that selects the best model and provider based on context and cache affinity"
		} else {
			parts := make([]string, 0, len(item.Targets))
			for _, t := range item.Targets {
				if !t.Enabled {
					continue
				}
				if t.Provider != "" {
					parts = append(parts, t.Provider+"/"+t.Model)
				} else {
					parts = append(parts, t.Model)
				}
			}
			desc = fmt.Sprintf("Route (%s): %s", item.Strategy, strings.Join(parts, " -> "))
		}
	}

	ownedBy := "route"
	if item.Builtin {
		ownedBy = "gateway"
	}

	entry := map[string]interface{}{
		"id":              item.ID,
		"object":          "model",
		"created":         now,
		"owned_by":        ownedBy,
		"providers":       providers,
		"root":            item.ID,
		"description":     desc,
		"available":       item.Available,
		"latency_ms":      int64(0),
		"is_route":        true,
		"route_strategy":  item.Strategy,
		"overrides_model": item.OverridesModel,
	}
	if item.Builtin {
		entry["is_auto"] = true
	}
	return entry
}

func (s *Server) persistRoutes(nextRoutes []config.RouteConfig) (*config.Config, error) {
	curCfg := s.GetConfig()
	updated := curCfg.Clone()
	updated.Routes = config.NormalizeRoutes(nextRoutes)

	if err := config.ValidateRoutes(updated.Routes); err != nil {
		return nil, err
	}
	if err := config.SaveConfig(s.getConfigPath(), updated); err != nil {
		return nil, fmt.Errorf("failed to save config: %w", err)
	}

	s.mu.Lock()
	s.cfg = updated.Clone()
	if s.router != nil {
		s.router.UpdateConfig(s.cfg)
	}
	s.mu.Unlock()
	return updated, nil
}

func (s *Server) currentRoutesStatus(cfg *config.Config) []RouteStatusItem {
	var pool []router.AutoPoolCandidate
	if s.router != nil {
		pool = s.router.PreviewAutoPool()
	}
	return evaluateRoutesStatus(cfg, pool...)
}

func (s *Server) handleAPIRoutes(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	switch r.Method {
	case http.MethodGet:
		cfg := s.GetConfig()
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"routes": s.currentRoutesStatus(cfg),
		})
		return

	case http.MethodPost:
		var incoming config.RouteConfig
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&incoming); err != nil {
			writeJSONError(w, http.StatusBadRequest, "Invalid JSON: "+err.Error())
			return
		}
		incoming = config.NormalizeRoute(incoming)
		if incoming.IsAuto() {
			writeJSONError(w, http.StatusBadRequest, "Built-in route \"auto\" already exists; use PUT to update it")
			return
		}
		if err := config.ValidateRoute(incoming); err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}

		s.configWriteMu.Lock()
		curCfg := s.GetConfig()
		for _, existing := range curCfg.Routes {
			if strings.EqualFold(strings.TrimSpace(existing.ID), incoming.ID) {
				s.configWriteMu.Unlock()
				writeJSONError(w, http.StatusConflict, fmt.Sprintf("route id %q already exists", incoming.ID))
				return
			}
		}

		next := append([]config.RouteConfig{}, curCfg.Routes...)
		next = append(next, incoming)
		updated, err := s.persistRoutes(next)
		s.configWriteMu.Unlock()
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		s.syncConfiguredAgents(updated)
		s.trackRouteSaved(incoming.EffectiveStrategy(), len(incoming.Targets))
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"status": "ok",
			"routes": s.currentRoutesStatus(updated),
		})
		return

	case http.MethodPut:
		var payload struct {
			OriginalID string             `json:"original_id"`
			Route      config.RouteConfig `json:"route"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&payload); err != nil {
			writeJSONError(w, http.StatusBadRequest, "Invalid JSON: "+err.Error())
			return
		}

		incoming := config.NormalizeRoute(payload.Route)
		origID := strings.TrimSpace(payload.OriginalID)
		if origID == "" {
			origID = incoming.ID
		}
		if strings.EqualFold(origID, "auto") && !incoming.IsAuto() {
			writeJSONError(w, http.StatusBadRequest, "Built-in route \"auto\" cannot be renamed")
			return
		}
		if !strings.EqualFold(origID, "auto") && incoming.IsAuto() {
			writeJSONError(w, http.StatusBadRequest, "Cannot rename a custom route to reserved id \"auto\"")
			return
		}
		if err := config.ValidateRoute(incoming); err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}

		s.configWriteMu.Lock()
		curCfg := s.GetConfig()
		next := make([]config.RouteConfig, 0, len(curCfg.Routes)+1)
		replaced := false
		for _, existing := range curCfg.Routes {
			if strings.EqualFold(strings.TrimSpace(existing.ID), origID) {
				next = append(next, incoming)
				replaced = true
				continue
			}
			if strings.EqualFold(strings.TrimSpace(existing.ID), incoming.ID) {
				s.configWriteMu.Unlock()
				writeJSONError(w, http.StatusConflict, fmt.Sprintf("route id %q already exists", incoming.ID))
				return
			}
			next = append(next, existing)
		}
		if !replaced {
			if incoming.IsAuto() {
				next = append([]config.RouteConfig{incoming}, next...)
			} else {
				s.configWriteMu.Unlock()
				writeJSONError(w, http.StatusNotFound, fmt.Sprintf("route %q not found", origID))
				return
			}
		}

		updated, err := s.persistRoutes(next)
		s.configWriteMu.Unlock()
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		s.syncConfiguredAgents(updated)
		s.trackRouteSaved(incoming.EffectiveStrategy(), len(incoming.Targets))
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"status": "ok",
			"routes": s.currentRoutesStatus(updated),
		})
		return

	case http.MethodDelete:
		id := strings.TrimSpace(r.URL.Query().Get("id"))
		if id == "" {
			writeJSONError(w, http.StatusBadRequest, "Missing route id")
			return
		}
		if strings.EqualFold(id, "auto") {
			writeJSONError(w, http.StatusBadRequest, "Built-in route \"auto\" cannot be deleted")
			return
		}

		s.configWriteMu.Lock()
		curCfg := s.GetConfig()
		next := make([]config.RouteConfig, 0, len(curCfg.Routes))
		removed := false
		for _, existing := range curCfg.Routes {
			if strings.EqualFold(strings.TrimSpace(existing.ID), id) {
				removed = true
				continue
			}
			next = append(next, existing)
		}
		if !removed {
			s.configWriteMu.Unlock()
			writeJSONError(w, http.StatusNotFound, fmt.Sprintf("route %q not found", id))
			return
		}

		updated, err := s.persistRoutes(next)
		s.configWriteMu.Unlock()
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		s.syncConfiguredAgents(updated)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"status": "ok",
			"routes": s.currentRoutesStatus(updated),
		})
		return

	default:
		writeJSONError(w, http.StatusMethodNotAllowed, "Method not allowed")
	}
}
