package cloud

import (
	"fmt"
	"strings"
	"time"

	"github.com/open-free-llm-api/lapwing/internal/config"
)

const (
	CloudDeprecatedErrorPrefix  = "cloud_deprecated:"
	CloudDeprecatedErrorMessage = "cloud_deprecated: Retired in FreeLLM directory (auto-disabled)"
)

func normalizeCloudSource(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case config.SourceFreeLLMCurated, "curated":
		return config.SourceFreeLLMCurated
	default:
		return config.SourceFreeLLMVault
	}
}

func resolveGatewayType(cp CloudProvider) string {
	t := strings.TrimSpace(cp.GatewayType)
	if t == "" {
		t = strings.TrimSpace(cp.Type)
	}
	if t == "" {
		return "openai_chat"
	}
	return t
}

func collectModelIDsAndQuotas(cp CloudProvider) ([]string, map[string]config.QuotaSpec) {
	seen := make(map[string]bool)
	var models []string
	var quotas map[string]config.QuotaSpec

	for _, m := range cp.Models {
		id := strings.TrimSpace(m.ID)
		lower := strings.ToLower(id)
		if id == "" || seen[lower] {
			continue
		}
		seen[lower] = true
		models = append(models, id)
		if m.QuotaSpec != nil {
			if quotas == nil {
				quotas = make(map[string]config.QuotaSpec)
			}
			quotas[id] = *m.QuotaSpec
		}
	}
	for _, raw := range cp.ModelIDs {
		id := strings.TrimSpace(raw)
		lower := strings.ToLower(id)
		if id == "" || seen[lower] {
			continue
		}
		seen[lower] = true
		models = append(models, id)
	}
	if models == nil {
		models = []string{}
	}
	return models, quotas
}

func collectDeprecatedModelIDs(raw []string) ([]string, map[string]bool) {
	seen := make(map[string]bool, len(raw))
	var out []string
	for _, item := range raw {
		id := strings.TrimSpace(item)
		lower := strings.ToLower(id)
		if id == "" || seen[lower] {
			continue
		}
		seen[lower] = true
		out = append(out, id)
	}
	return out, seen
}

func deactivateProvider(cfg *config.Config, targetName string) bool {
	if cfg == nil || targetName == "" {
		return false
	}
	if cfg.ActiveProviders == nil {
		found := false
		nextActive := make([]string, 0, len(cfg.Providers))
		for _, prov := range cfg.Providers {
			if strings.EqualFold(prov.Name, targetName) {
				found = true
				continue
			}
			nextActive = append(nextActive, prov.Name)
		}
		if !found {
			return false
		}
		cfg.ActiveProviders = nextActive
		return true
	}
	removed := false
	nextActive := make([]string, 0, len(cfg.ActiveProviders))
	for _, name := range cfg.ActiveProviders {
		if strings.EqualFold(name, targetName) {
			removed = true
			continue
		}
		nextActive = append(nextActive, name)
	}
	if removed {
		cfg.ActiveProviders = nextActive
	}
	return removed
}

// MergeCloudProviders merges cloud-synced providers into curCfg losslessly:
// - Never modifies or deletes SourceManual providers.
// - Resolves name collisions with manual providers by appending " (FreeLLM)".
// - Matches existing cloud providers by CloudID and preserves local ModelStatus and active toggle preference.
func MergeCloudProviders(curCfg *config.Config, cloudProviders []CloudProvider) (*config.Config, SyncResult) {
	next := curCfg.Clone()
	if next == nil {
		next = &config.Config{}
	}

	manualProviders := make([]config.ProviderConfig, 0, len(next.Providers))
	existingCloudByID := make(map[string]config.ProviderConfig)
	existingActiveSet := make(map[string]bool)
	manualNames := make(map[string]bool)

	for _, name := range next.ActiveProviders {
		existingActiveSet[strings.ToLower(strings.TrimSpace(name))] = true
	}

	for _, p := range next.Providers {
		if !p.IsCloudManaged() {
			if strings.TrimSpace(p.Source) == "" {
				p.Source = config.SourceManual
			}
			manualProviders = append(manualProviders, p)
			manualNames[strings.ToLower(strings.TrimSpace(p.Name))] = true
			continue
		}
		if cid := strings.TrimSpace(p.CloudID); cid != "" {
			existingCloudByID[cid] = p
		}
	}

	usedNames := make(map[string]bool, len(manualNames)+len(cloudProviders))
	for k := range manualNames {
		usedNames[k] = true
	}

	pickUniqueName := func(base string) string {
		cand := strings.TrimSpace(base)
		if cand == "" {
			cand = "freellm-provider"
		}
		lower := strings.ToLower(cand)
		if !usedNames[lower] {
			usedNames[lower] = true
			return cand
		}
		withSuffix := cand + " (FreeLLM)"
		if !usedNames[strings.ToLower(withSuffix)] {
			usedNames[strings.ToLower(withSuffix)] = true
			return withSuffix
		}
		for i := 2; ; i++ {
			numbered := fmt.Sprintf("%s (FreeLLM %d)", cand, i)
			if !usedNames[strings.ToLower(numbered)] {
				usedNames[strings.ToLower(numbered)] = true
				return numbered
			}
		}
	}

	var res SyncResult
	res.Success = true

	mergedCloud := make([]config.ProviderConfig, 0, len(cloudProviders))
	cloudActiveNames := make([]string, 0, len(cloudProviders))

	for i, cp := range cloudProviders {
		cid := strings.TrimSpace(cp.CloudID)
		if cid == "" {
			cid = strings.TrimSpace(cp.Slug)
		}
		if cid == "" {
			cid = fmt.Sprintf("flm_%d_%s", i, strings.TrimSpace(cp.Name))
		}

		baseName := strings.TrimSpace(cp.Name)
		if baseName == "" {
			baseName = strings.TrimSpace(cp.Slug)
		}
		if baseName == "" {
			baseName = cid
		}

		src := normalizeCloudSource(cp.Source)
		if src == config.SourceFreeLLMCurated {
			res.CuratedCount++
		} else {
			res.VaultCount++
		}

		models, modelQuotas := collectModelIDsAndQuotas(cp)
		label := strings.TrimSpace(cp.DisplayName)
		if label == "" {
			label = baseName
		}

		prev, exists := existingCloudByID[cid]
		var finalName string
		if exists && !manualNames[strings.ToLower(strings.TrimSpace(prev.Name))] && !usedNames[strings.ToLower(strings.TrimSpace(prev.Name))] {
			finalName = prev.Name
			usedNames[strings.ToLower(strings.TrimSpace(finalName))] = true
			res.UpdatedCount++
		} else {
			finalName = pickUniqueName(baseName)
			if exists {
				res.UpdatedCount++
			} else {
				res.AddedCount++
			}
		}

		var qSpec *config.QuotaSpec
		if cp.QuotaSpec != nil {
			qCopy := *cp.QuotaSpec
			qSpec = &qCopy
		}

		merged := config.ProviderConfig{
			Name:        finalName,
			Label:       label,
			Type:        resolveGatewayType(cp),
			Source:      src,
			CloudID:     cid,
			AuthType:    "api_key",
			BaseURL:     strings.TrimSpace(cp.BaseURL),
			APIKey:      strings.TrimSpace(cp.APIKey),
			Models:      models,
			QuotaSpec:   qSpec,
			ModelQuotas: modelQuotas,
		}
		if exists && prev.ModelStatus != nil {
			merged.ModelStatus = make(map[string]config.ModelHealth, len(prev.ModelStatus))
			for k, v := range prev.ModelStatus {
				merged.ModelStatus[k] = v
			}
		}
		mergedCloud = append(mergedCloud, merged)

		shouldEnable := true
		if cp.Enabled != nil {
			shouldEnable = *cp.Enabled
		}
		if exists {
			shouldEnable = existingActiveSet[strings.ToLower(strings.TrimSpace(prev.Name))]
		}
		if shouldEnable && merged.HasRequiredCredentials() {
			cloudActiveNames = append(cloudActiveNames, finalName)
		}
	}

	next.Providers = make([]config.ProviderConfig, 0, len(manualProviders)+len(mergedCloud))
	next.Providers = append(next.Providers, manualProviders...)
	next.Providers = append(next.Providers, mergedCloud...)

	// Preserve manual active_providers order, then append active cloud providers
	var nextActive []string
	seenActive := make(map[string]bool)
	manualByName := make(map[string]bool, len(manualProviders))
	for _, mp := range manualProviders {
		manualByName[mp.Name] = true
	}
	for _, name := range next.ActiveProviders {
		if manualByName[name] && !seenActive[name] {
			seenActive[name] = true
			nextActive = append(nextActive, name)
		}
	}
	for _, name := range cloudActiveNames {
		if !seenActive[name] {
			seenActive[name] = true
			nextActive = append(nextActive, name)
		}
	}
	if next.ActiveProviders == nil && nextActive == nil {
		nextActive = []string{}
	}
	next.ActiveProviders = nextActive

	return next, res
}

// ClearCloudProviders removes all FreeLLM.net-synced providers (freellm_vault / freellm_curated)
// while strictly preserving all local manual providers.
func ClearCloudProviders(curCfg *config.Config) (*config.Config, ClearResult) {
	if curCfg == nil {
		return &config.Config{}, ClearResult{Success: true}
	}
	next := curCfg.Clone()

	var retained []config.ProviderConfig
	retainedNames := make(map[string]bool)
	var res ClearResult
	res.Success = true

	for _, p := range next.Providers {
		switch p.EffectiveSource() {
		case config.SourceFreeLLMCurated:
			res.ClearedCurated++
		case config.SourceFreeLLMVault:
			res.ClearedVault++
		default:
			retained = append(retained, p)
			retainedNames[p.Name] = true
			res.RetainedManual++
		}
	}
	if retained == nil {
		retained = []config.ProviderConfig{}
	}
	next.Providers = retained

	if next.ActiveProviders != nil {
		filteredActive := make([]string, 0, len(next.ActiveProviders))
		for _, name := range next.ActiveProviders {
			if retainedNames[name] {
				filteredActive = append(filteredActive, name)
			}
		}
		next.ActiveProviders = filteredActive
	}

	res.Message = fmt.Sprintf(
		"Signed out; cleared %d cloud-synced providers and retained %d local providers",
		res.ClearedCurated+res.ClearedVault,
		res.RetainedManual,
	)
	return next, res
}

func cleanCloudLabel(name, displayName string) string {
	lbl := strings.TrimSpace(displayName)
	if lbl == "" {
		return ""
	}
	if strings.Contains(strings.ToLower(strings.TrimSpace(name)), strings.ToLower(lbl)) {
		return ""
	}
	return lbl
}

// UpsertImportedProviders performs non-destructive, model-level sync for cloud-managed providers:
//   - Local manual and imported providers are never touched.
//   - Locally edited cloud providers (changed BaseURL or Type) are never modified.
//   - Existing cloud providers preserve all existing models, add newly listed active models,
//     clear stale cloud_deprecated flags for re-activated models, auto-disable explicitly
//     deprecated models already present on the provider, and deactivate deprecated cloud providers
//     without deleting provider entries or user keys.
//   - Vault identities are account-scoped.
func UpsertImportedProviders(cur *config.Config, incoming []CloudProvider, uid string) (*config.Config, SyncResult) {
	next := cur.Clone()
	if next == nil {
		next = &config.Config{}
	}
	res := SyncResult{Success: true}
	now := time.Now().Unix()

	for _, cp := range incoming {
		source := normalizeCloudSource(cp.Source)
		id := strings.TrimSpace(cp.CloudID)
		if id == "" {
			continue
		}
		if source == config.SourceFreeLLMVault {
			id = uid + ":" + id
		}

		idx := -1
		for i, p := range next.Providers {
			if strings.TrimSpace(p.CloudID) == id && p.EffectiveSource() == source {
				idx = i
				break
			}
		}

		// Never create a brand-new already-deprecated cloud provider.
		if idx < 0 && cp.ProviderDeprecated {
			continue
		}

		if source == config.SourceFreeLLMVault {
			res.VaultCount++
		} else {
			res.CuratedCount++
		}

		modelIDs, quotas := collectModelIDsAndQuotas(cp)
		deprecatedIDs, deprecatedSet := collectDeprecatedModelIDs(cp.DeprecatedModelIDs)

		if idx >= 0 {
			p := &next.Providers[idx]
			// A locally edited cloud provider must not be overwritten or receive refreshed credentials.
			localURL := strings.TrimRight(strings.TrimSpace(p.BaseURL), "/")
			cloudURL := strings.TrimRight(strings.TrimSpace(cp.BaseURL), "/")
			if cp.ProviderDeprecated {
				if cloudURL != "" && localURL != cloudURL {
					continue
				}
				if (strings.TrimSpace(cp.GatewayType) != "" || strings.TrimSpace(cp.Type) != "") && p.Type != resolveGatewayType(cp) {
					continue
				}
			} else if localURL != cloudURL || p.Type != resolveGatewayType(cp) {
				continue
			}

			existingKeysByLower := make(map[string][]string, len(p.Models))
			for _, existing := range p.Models {
				lower := strings.ToLower(strings.TrimSpace(existing))
				if lower == "" {
					continue
				}
				existingKeysByLower[lower] = append(existingKeysByLower[lower], existing)
			}

			// Additive merge of active models + recovery of re-activated cloud-deprecated models.
			if !cp.ProviderDeprecated {
				for _, m := range modelIDs {
					lower := strings.ToLower(m)
					if deprecatedSet[lower] {
						continue
					}
					if _, exists := existingKeysByLower[lower]; !exists {
						p.Models = append(p.Models, m)
						existingKeysByLower[lower] = []string{m}
						res.AddedModelsCount++
					}
					if p.ModelStatus != nil {
						for k, st := range p.ModelStatus {
							if strings.EqualFold(strings.TrimSpace(k), m) && !st.Available && strings.HasPrefix(st.Error, CloudDeprecatedErrorPrefix) {
								delete(p.ModelStatus, k)
							}
						}
					}
				}
			}

			// Auto-disable explicitly deprecated models that are already present on this provider.
			for _, dm := range deprecatedIDs {
				lower := strings.ToLower(dm)
				existingKeys := existingKeysByLower[lower]
				if len(existingKeys) == 0 {
					continue
				}
				if p.ModelStatus == nil {
					p.ModelStatus = make(map[string]config.ModelHealth)
				}
				newlyDeprecated := false
				for _, existingKey := range existingKeys {
					prevSt, hadStatus := p.ModelStatus[existingKey]
					if !(hadStatus && !prevSt.Available && strings.HasPrefix(prevSt.Error, CloudDeprecatedErrorPrefix)) {
						newlyDeprecated = true
					}
					p.ModelStatus[existingKey] = config.ModelHealth{
						Available: false,
						Error:     CloudDeprecatedErrorMessage,
						UpdatedAt: now,
					}
				}
				if newlyDeprecated {
					res.DeprecatedModelsCount++
				}
			}

			// Auto-disable explicitly deprecated cloud provider non-destructively (keeps entry + key).
			if cp.ProviderDeprecated {
				if deactivateProvider(next, p.Name) {
					res.DeprecatedProvidersCount++
				}
			}

			if len(quotas) > 0 {
				if p.ModelQuotas == nil {
					p.ModelQuotas = make(map[string]config.QuotaSpec, len(quotas))
				}
				for k, v := range quotas {
					p.ModelQuotas[k] = v
				}
			}
			if cp.QuotaSpec != nil {
				qCopy := *cp.QuotaSpec
				p.QuotaSpec = &qCopy
			}
			if !cp.ProviderDeprecated || strings.TrimSpace(cp.DisplayName) != "" {
				p.Label = cleanCloudLabel(p.Name, cp.DisplayName)
			}
			if source == config.SourceFreeLLMVault && !cp.ProviderDeprecated {
				p.APIKey = cp.APIKey
				if !p.HasRequiredCredentials() {
					deactivateProvider(next, p.Name)
				}
			}
			res.UpdatedCount++
			continue
		}

		name := strings.TrimSpace(cp.Name)
		if name == "" {
			name = strings.TrimSpace(cp.Slug)
		}
		if name == "" {
			name = "FreeLLM"
		}
		base := name
		for n := 2; ; n++ {
			exists := false
			for _, p := range next.Providers {
				if strings.EqualFold(name, p.Name) {
					exists = true
					break
				}
			}
			if !exists {
				break
			}
			name = fmt.Sprintf("%s (%d)", base, n)
		}

		activeModels := make([]string, 0, len(modelIDs))
		for _, m := range modelIDs {
			if !deprecatedSet[strings.ToLower(m)] {
				activeModels = append(activeModels, m)
			}
		}
		var qSpec *config.QuotaSpec
		if cp.QuotaSpec != nil {
			qCopy := *cp.QuotaSpec
			qSpec = &qCopy
		}

		newProv := config.ProviderConfig{
			Name:        name,
			Label:       cleanCloudLabel(name, cp.DisplayName),
			Type:        resolveGatewayType(cp),
			Source:      source,
			CloudID:     id,
			AuthType:    "api_key",
			BaseURL:     strings.TrimSpace(cp.BaseURL),
			APIKey:      cp.APIKey,
			Models:      activeModels,
			QuotaSpec:   qSpec,
			ModelQuotas: quotas,
		}
		next.Providers = append(next.Providers, newProv)
		// Providers without required credentials (e.g. keyless curated directory
		// imports) must never start active; they auto-activate once the user
		// configures an API key or credentials.
		if (cp.Enabled == nil || *cp.Enabled) && newProv.HasRequiredCredentials() {
			if next.ActiveProviders != nil {
				next.ActiveProviders = append(next.ActiveProviders, name)
			}
		} else if next.ActiveProviders == nil {
			// ActiveProviders == nil means all providers are implicitly active;
			// materialize an explicit slice so this inactive/keyless import stays off.
			deactivateProvider(next, name)
		}
		res.AddedCount++
		res.AddedModelsCount += len(activeModels)
	}
	return next, res
}
