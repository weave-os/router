package catalog

import "slices"

func withProviderBindings(models []Model, bindings map[string][]ProviderBinding) []Model {
	for i := range models {
		extra := bindings[models[i].ID]
		if len(extra) == 0 {
			continue
		}
		at := len(models[i].Providers)
		for at > 0 && models[i].Providers[at-1].SubscriptionOverflowOnly {
			at--
		}
		models[i].Providers = slices.Insert(slices.Clone(models[i].Providers), at, extra...)
	}
	return models
}
