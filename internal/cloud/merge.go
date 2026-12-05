package cloud

import (
	"fmt"
	"strings"

	"github.com/open-free-llm-api/lapwing/internal/config"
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
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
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
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		models = append(models, id)
	}
	if models == nil {
		models = []string{}
	}
	return models, quotas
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
			p.Source = config.SourceManual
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
		if shouldEnable {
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

// UpsertImportedProviders preserves all unrelated/local entries, active toggles and
// credentials added locally to catalog entries. Vault identities are account-scoped.
func UpsertImportedProviders(cur *config.Config, incoming []CloudProvider, uid string) (*config.Config, SyncResult) {
	next := cur.Clone()
	if next == nil {
		next = &config.Config{}
	}
	res := SyncResult{Success: true}
	for _, cp := range incoming {
		source := normalizeCloudSource(cp.Source)
		id := cp.CloudID
		if id == "" {
			continue
		}
		if source == config.SourceFreeLLMVault {
			id = uid + ":" + id
			res.VaultCount++
		} else {
			res.CuratedCount++
		}
		idx := -1
		for i, p := range next.Providers {
			if p.CloudID == id && p.EffectiveSource() == source {
				idx = i
				break
			}
		}
		_, quotas := collectModelIDsAndQuotas(cp)
		if idx >= 0 {
			p := &next.Providers[idx]
			// A locally edited destination is not allowed to receive refreshed Vault credentials.
			if p.BaseURL != cp.BaseURL || p.Type != resolveGatewayType(cp) {
				continue
			}
			// Preserve locally fetched model lists; only sync quotas, label, and Vault credentials.
			p.ModelQuotas = quotas
			p.Label = cleanCloudLabel(p.Name, cp.DisplayName)
			if source == config.SourceFreeLLMVault {
				p.APIKey = cp.APIKey
			}
			res.UpdatedCount++
			continue
		}
		name := strings.TrimSpace(cp.Name)
		if name == "" {
			name = cp.Slug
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
		// New cloud channels start with an empty model list so users fetch real models locally.
		next.Providers = append(next.Providers, config.ProviderConfig{Name: name, Label: cleanCloudLabel(name, cp.DisplayName), Type: resolveGatewayType(cp), Source: source, CloudID: id, AuthType: "api_key", BaseURL: cp.BaseURL, APIKey: cp.APIKey, Models: []string{}, ModelQuotas: quotas})
		if cp.Enabled != nil && *cp.Enabled {
			next.ActiveProviders = append(next.ActiveProviders, name)
		}
		res.AddedCount++
	}
	return next, res
}
