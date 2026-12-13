package catalog

import (
	"sort"

	"weave-os/router/internal/providers"
)

type Preference struct {
	Provider string
	plans    map[string]struct{}
}

func PreferredProviderFor(model, preferredProvider string, planProviders map[string]struct{}) Preference {
	preference := Preference{Provider: preferredProvider}
	m, ok := ByID(model)
	if preferredProvider == "" || !ok {
		return preference
	}
	for _, b := range m.Providers {
		if _, plan := planProviders[b.Provider]; plan && !b.ForceModelOnly && (b.Provider != providers.ProviderOpenAI || m.CodexSubscription || m.CodexSubscriptionFallback) {
			if preference.plans == nil {
				preference.plans = map[string]struct{}{}
			}
			preference.plans[b.Provider] = struct{}{}
		}
	}
	return preference
}

func (p Preference) OutsidePlan() string {
	if len(p.plans) > 0 {
		return ""
	}
	return p.Provider
}

func (p Preference) Plan(provider string) bool {
	_, plan := p.plans[provider]
	return plan
}

func (p Preference) admits(b ProviderBinding) bool {
	return !b.SubscriptionOverflowOnly || b.Provider == p.Provider
}

func (p Preference) rank(provider string) int {
	if _, plan := p.plans[provider]; plan {
		return 0
	}
	if provider == p.Provider {
		return 1
	}
	return 2
}

func (b ProviderBinding) provider() string { return b.Provider }

func sortByPreference[B interface{ provider() string }](bindings []B, p Preference) {
	if p.Provider == "" {
		return
	}
	sort.SliceStable(bindings, func(i, j int) bool {
		return p.rank(bindings[i].provider()) < p.rank(bindings[j].provider())
	})
}

func RoutableBindingsPreferring(m Model, preference Preference) []ProviderBinding {
	out := make([]ProviderBinding, 0, len(m.Providers))
	for _, b := range m.Providers {
		if !b.ForceModelOnly && preference.admits(b) {
			out = append(out, b)
		}
	}
	sortByPreference(out, preference)
	return out
}

func ForceServableBindingsPreferring(m Model, preference Preference) []ProviderBinding {
	out := make([]ProviderBinding, 0, len(m.Providers))
	for _, b := range m.Providers {
		if preference.admits(b) {
			out = append(out, b)
		}
	}
	sortByPreference(out, preference)
	return out
}

func EnumerateBindingsPreferring(id string, available map[string]struct{}, preference Preference) []IndexedBinding {
	return enumerateBindings(id, available, false, preference)
}

func EnumerateBindingsWithCustomPreferring(id string, available map[string]struct{}, custom map[string][]string, preference Preference) []IndexedBinding {
	out := EnumerateBindingsPreferring(id, available, preference)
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
	if preference.Provider != "" {
		return append(customBindings, out...)
	}
	return append(out, customBindings...)
}

func ResolveBindingForInstallation(id string, available map[string]struct{}, preference Preference) (ProviderBinding, bool) {
	m, ok := ByID(id)
	if !ok {
		return ProviderBinding{}, false
	}
	for _, b := range RoutableBindingsPreferring(m, preference) {
		if _, ok := available[b.Provider]; ok {
			return b, true
		}
	}
	return ProviderBinding{}, false
}

func ResolveBindingWithCustomPreferring(id string, available map[string]struct{}, custom map[string][]string, preference Preference) (ProviderBinding, bool) {
	bindings := EnumerateBindingsWithCustomPreferring(id, available, custom, preference)
	if len(bindings) == 0 {
		return ProviderBinding{}, false
	}
	return bindings[0].ProviderBinding, true
}

func ResolveBindingPreferringInstallation(id, preferred string, available map[string]struct{}, custom map[string][]string, installationPreferred Preference) (ProviderBinding, bool) {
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
