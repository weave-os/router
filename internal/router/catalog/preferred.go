package catalog

import (
	"sort"

	"weave-os/router/internal/providers"
)

func PreferredProviderFor(model, preferredProvider string, planProviders map[string]struct{}) string {
	if preferredProvider == "" || planServes(model, planProviders) {
		return ""
	}
	return preferredProvider
}

func planServes(model string, planProviders map[string]struct{}) bool {
	m, ok := ByID(model)
	if !ok {
		return false
	}
	for _, b := range m.Providers {
		if _, plan := planProviders[b.Provider]; plan && !b.ForceModelOnly && planCoversModel(b.Provider, m) {
			return true
		}
	}
	return false
}

func planCoversModel(provider string, m Model) bool {
	return provider != providers.ProviderOpenAI || m.CodexSubscription || m.CodexSubscriptionFallback
}

func RoutableBindingsPreferring(m Model, preferredProvider string) []ProviderBinding {
	out := make([]ProviderBinding, 0, len(m.Providers))
	for _, b := range m.Providers {
		if b.ForceModelOnly || (b.SubscriptionOverflowOnly && b.Provider != preferredProvider) {
			continue
		}
		out = append(out, b)
	}
	if preferredProvider != "" {
		sort.SliceStable(out, func(i, j int) bool {
			return out[i].Provider == preferredProvider && out[j].Provider != preferredProvider
		})
	}
	return out
}

func ForceServableBindingsPreferring(m Model, preferredProvider string) []ProviderBinding {
	out := make([]ProviderBinding, 0, len(m.Providers))
	for _, b := range m.Providers {
		if b.SubscriptionOverflowOnly && b.Provider != preferredProvider {
			continue
		}
		out = append(out, b)
	}
	if preferredProvider != "" {
		sort.SliceStable(out, func(i, j int) bool {
			return out[i].Provider == preferredProvider && out[j].Provider != preferredProvider
		})
	}
	return out
}

func EnumerateBindingsPreferring(id string, available map[string]struct{}, preferredProvider string) []IndexedBinding {
	return enumerateBindings(id, available, false, preferredProvider)
}

func EnumerateBindingsWithCustomPreferring(id string, available map[string]struct{}, custom map[string][]string, preferredProvider string) []IndexedBinding {
	out := EnumerateBindingsPreferring(id, available, preferredProvider)
	customProviders := customProvidersFor(id, available, custom)
	if len(customProviders) == 0 {
		return out
	}
	m, _ := ByID(id)
	next := len(m.Providers)
	enumerated := make(map[string]struct{}, len(out))
	for _, binding := range out {
		enumerated[binding.Provider] = struct{}{}
	}
	customBindings := make([]IndexedBinding, 0, len(customProviders))
	for _, provider := range customProviders {
		if _, dup := enumerated[provider]; dup {
			continue
		}
		if customProviderForceOnly(m, provider) {
			continue
		}
		binding := ProviderBinding{Provider: provider}
		if len(m.Providers) > 0 {
			binding.Price = m.Providers[0].Price.WithoutInferenceGeoPremium()
		}
		customBindings = append(customBindings, IndexedBinding{Index: next, ProviderBinding: binding})
		next++
	}
	if preferredProvider != "" {
		return append(customBindings, out...)
	}
	return append(out, customBindings...)
}

func ResolveBindingForInstallation(id string, available map[string]struct{}, preferredProvider string) (ProviderBinding, bool) {
	m, ok := ByID(id)
	if !ok {
		return ProviderBinding{}, false
	}
	for _, b := range RoutableBindingsPreferring(m, preferredProvider) {
		if _, ok := available[b.Provider]; ok {
			return b, true
		}
	}
	return ProviderBinding{}, false
}

func ResolveBindingWithCustomPreferring(id string, available map[string]struct{}, custom map[string][]string, preferredProvider string) (ProviderBinding, bool) {
	bindings := EnumerateBindingsWithCustomPreferring(id, available, custom, preferredProvider)
	if len(bindings) == 0 {
		return ProviderBinding{}, false
	}
	return bindings[0].ProviderBinding, true
}

func ResolveBindingPreferringInstallation(id, preferred string, available map[string]struct{}, custom map[string][]string, installationPreferred string) (ProviderBinding, bool) {
	b, ok := ResolveBindingWithCustomPreferring(id, available, custom, installationPreferred)
	if !ok {
		return ProviderBinding{}, false
	}
	if _, enabled := available[preferred]; !enabled {
		return b, true
	}
	if p, ok := ResolveBindingWithCustomPreferring(id, map[string]struct{}{preferred: {}}, custom, installationPreferred); ok {
		return p, true
	}
	return b, true
}

func customProviderForceOnly(m Model, provider string) bool {
	catalogHasProvider := false
	for _, b := range m.Providers {
		if b.Provider != provider {
			continue
		}
		catalogHasProvider = true
		if !b.ForceModelOnly {
			return false
		}
	}
	return catalogHasProvider
}
