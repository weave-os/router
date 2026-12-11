package catalog

import (
	"slices"

	"weave-os/router/internal/providers"
)

// aimlapiBindings are composed after the Concentrate bindings (and before
// any subscription-only overflow bindings) so an enabled AI/ML API provider
// never displaces a provider an installation already resolves to. The
// DeepSeek bindings carry AI/ML API's documented 1,000,000-token limit
// instead of the catalog's wider window for those models.
var aimlapiBindings = map[string][]ProviderBinding{
	"deepseek/deepseek-v4-flash": {
		{Provider: providers.ProviderAIMLAPI, ContextWindow: 1_000_000, Price: Pricing{InputUSDPer1M: 0.150, OutputUSDPer1M: 0.600, CacheReadMultiplier: 0.003 / 0.150}},
	},
	"deepseek/deepseek-v4-pro": {
		{Provider: providers.ProviderAIMLAPI, ContextWindow: 1_000_000, Price: Pricing{InputUSDPer1M: 0.660, OutputUSDPer1M: 1.980, CacheReadMultiplier: 0.022 / 0.660}},
	},
	"minimax/minimax-m3.1-flash": {
		{Provider: providers.ProviderAIMLAPI, Price: Pricing{InputUSDPer1M: 0.150, OutputUSDPer1M: 0.600, CacheReadMultiplier: 0.015 / 0.150}},
	},
	"z-ai/glm-5.3-flash": {
		{Provider: providers.ProviderAIMLAPI, Price: Pricing{InputUSDPer1M: 0.120, OutputUSDPer1M: 0.400, CacheReadMultiplier: 0.024 / 0.120}},
	},
	"mistralai/mistral-small-2603": {
		{Provider: providers.ProviderAIMLAPI, Price: Pricing{InputUSDPer1M: 0.198375, OutputUSDPer1M: 0.7935, CacheReadMultiplier: 0.01587 / 0.198375}},
	},
}

func withAIMLAPIBindings(models []Model) []Model {
	for i := range models {
		extra := aimlapiBindings[models[i].ID]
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
