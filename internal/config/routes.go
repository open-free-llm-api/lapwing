package config

import (
	"fmt"
	"strings"
	"unicode"
)

const (
	RouteStrategyPriority   = "priority"
	RouteStrategyRoundRobin = "round_robin"
	RouteStrategyAutoPool   = "auto_pool"
)

type RouteTarget struct {
	Provider string `json:"provider,omitempty" toml:"provider,omitempty"`
	Model    string `json:"model" toml:"model"`
	Enabled  *bool  `json:"enabled,omitempty" toml:"enabled,omitempty"`
}

func (rt RouteTarget) IsEnabled() bool {
	if rt.Enabled == nil {
		return true
	}
	return *rt.Enabled
}

type RouteConfig struct {
	ID          string        `json:"id" toml:"id"`
	Description string        `json:"description,omitempty" toml:"description,omitempty"`
	Strategy    string        `json:"strategy,omitempty" toml:"strategy,omitempty"`
	Enabled     *bool         `json:"enabled,omitempty" toml:"enabled,omitempty"`
	Targets     []RouteTarget `json:"targets,omitempty" toml:"targets,omitempty"`
}

func DefaultAutoRoute() RouteConfig {
	return RouteConfig{
		ID:       "auto",
		Strategy: RouteStrategyAutoPool,
		Enabled:  BoolPtr(true),
		Targets:  []RouteTarget{},
	}
}

func (rc RouteConfig) IsAuto() bool {
	return strings.EqualFold(strings.TrimSpace(rc.ID), "auto")
}

func (rc RouteConfig) IsEnabled() bool {
	if rc.IsAuto() {
		return true
	}
	if rc.Enabled == nil {
		return true
	}
	return *rc.Enabled
}

func (rc RouteConfig) EffectiveStrategy() string {
	s := strings.ToLower(strings.TrimSpace(rc.Strategy))
	if rc.IsAuto() {
		switch s {
		case RouteStrategyPriority:
			return RouteStrategyPriority
		case RouteStrategyRoundRobin:
			return RouteStrategyRoundRobin
		default:
			return RouteStrategyAutoPool
		}
	}
	switch s {
	case RouteStrategyRoundRobin:
		return RouteStrategyRoundRobin
	default:
		return RouteStrategyPriority
	}
}

func (rc RouteConfig) Clone() RouteConfig {
	cp := rc
	if rc.Enabled != nil {
		v := *rc.Enabled
		cp.Enabled = &v
	}
	if rc.Targets != nil {
		cp.Targets = make([]RouteTarget, len(rc.Targets))
		for i, t := range rc.Targets {
			tCopy := t
			if t.Enabled != nil {
				v := *t.Enabled
				tCopy.Enabled = &v
			}
			cp.Targets[i] = tCopy
		}
	}
	return cp
}

func NormalizeRoute(rc RouteConfig) RouteConfig {
	out := rc.Clone()
	out.ID = strings.TrimSpace(out.ID)
	if strings.EqualFold(out.ID, "auto") {
		out.ID = "auto"
		out.Enabled = BoolPtr(true)
	} else if out.Enabled == nil {
		out.Enabled = BoolPtr(true)
	}
	out.Description = strings.TrimSpace(out.Description)
	out.Strategy = strings.ToLower(strings.TrimSpace(out.Strategy))
	if out.Strategy == "" {
		out.Strategy = out.EffectiveStrategy()
	}

	cleaned := make([]RouteTarget, 0, len(out.Targets))
	for _, t := range out.Targets {
		m := strings.TrimSpace(t.Model)
		if m == "" {
			continue
		}
		enabled := true
		if t.Enabled != nil {
			enabled = *t.Enabled
		}
		cleaned = append(cleaned, RouteTarget{
			Provider: strings.TrimSpace(t.Provider),
			Model:    m,
			Enabled:  BoolPtr(enabled),
		})
	}
	out.Targets = cleaned
	return out
}

func ValidateRouteID(id string) error {
	trimmed := strings.TrimSpace(id)
	if trimmed == "" {
		return fmt.Errorf("route id is required")
	}
	if len(trimmed) > 128 {
		return fmt.Errorf("route id %q exceeds 128 characters", trimmed)
	}
	for _, r := range trimmed {
		if unicode.IsSpace(r) || r < 33 || r > 126 {
			return fmt.Errorf("route id %q must contain only printable non-whitespace ASCII characters", trimmed)
		}
	}
	return nil
}

func ValidateRoute(rc RouteConfig) error {
	norm := NormalizeRoute(rc)
	if err := ValidateRouteID(norm.ID); err != nil {
		return err
	}

	if norm.IsAuto() {
		switch norm.Strategy {
		case RouteStrategyAutoPool, RouteStrategyPriority, RouteStrategyRoundRobin:
		default:
			return fmt.Errorf("invalid strategy %q for route %q", norm.Strategy, norm.ID)
		}
	} else {
		switch norm.Strategy {
		case RouteStrategyPriority, RouteStrategyRoundRobin:
		default:
			return fmt.Errorf("invalid strategy %q for route %q (allowed: priority, round_robin)", norm.Strategy, norm.ID)
		}
		if len(norm.Targets) == 0 {
			return fmt.Errorf("route %q must specify at least one target model", norm.ID)
		}
	}

	for _, t := range norm.Targets {
		if strings.EqualFold(t.Model, "auto") {
			return fmt.Errorf("route %q target model cannot reference \"auto\"", norm.ID)
		}
	}
	return nil
}

func ValidateRoutes(routes []RouteConfig) error {
	seen := make(map[string]bool, len(routes))
	for _, rc := range routes {
		if err := ValidateRoute(rc); err != nil {
			return err
		}
		key := strings.ToLower(strings.TrimSpace(rc.ID))
		if seen[key] {
			return fmt.Errorf("duplicate route id %q", strings.TrimSpace(rc.ID))
		}
		seen[key] = true
	}
	return nil
}

func NormalizeRoutes(routes []RouteConfig) []RouteConfig {
	out := make([]RouteConfig, 0, len(routes))
	seen := make(map[string]bool, len(routes))
	for _, rc := range routes {
		norm := NormalizeRoute(rc)
		if norm.ID == "" {
			continue
		}
		key := strings.ToLower(norm.ID)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, norm)
	}
	return out
}

func (c *Config) FindRoute(id string) (RouteConfig, bool) {
	if c == nil {
		return RouteConfig{}, false
	}
	needle := strings.TrimSpace(id)
	if needle == "" {
		return RouteConfig{}, false
	}
	for _, rc := range c.Routes {
		if strings.EqualFold(strings.TrimSpace(rc.ID), needle) {
			return NormalizeRoute(rc), true
		}
	}
	return RouteConfig{}, false
}

// EffectiveRoutes returns all configured routes with the built-in "auto" route always first.
func (c *Config) EffectiveRoutes() []RouteConfig {
	autoRoute := DefaultAutoRoute()
	custom := make([]RouteConfig, 0)
	if c != nil {
		for _, rc := range c.Routes {
			norm := NormalizeRoute(rc)
			if norm.ID == "" {
				continue
			}
			if norm.IsAuto() {
				autoRoute = norm
				continue
			}
			custom = append(custom, norm)
		}
	}
	out := make([]RouteConfig, 0, 1+len(custom))
	out = append(out, autoRoute)
	out = append(out, custom...)
	return out
}
