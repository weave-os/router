package catalog

import (
	"slices"

	"weave-os/router/internal/providers"
)

var scenepondBindings = map[string][]ProviderBinding{
	"gpt-6-luna": {
		{Provider: providers.ProviderScenepond, UpstreamID: "gpt-6-luna", Price: Pricing{
			InputUSDPer1M: 0.10, OutputUSDPer1M: 0.50, CacheWriteMultiplier: 1.25, CacheReadMultiplier: 0.10,
			LongContext: &LongContextPricing{ThresholdTokens: 272_000, InputUSDPer1M: 0.20, OutputUSDPer1M: 0.75, CacheWriteMultiplier: 1.25, CacheReadMultiplier: 0.10},
		}},
	},
	"gpt-6-sol": {
		{Provider: providers.ProviderScenepond, UpstreamID: "gpt-6-sol", Price: Pricing{
			InputUSDPer1M: 2.00, OutputUSDPer1M: 10.00, CacheWriteMultiplier: 1.25, CacheReadMultiplier: 0.10,
			LongContext: &LongContextPricing{ThresholdTokens: 272_000, InputUSDPer1M: 4.00, OutputUSDPer1M: 15.00, CacheWriteMultiplier: 1.25, CacheReadMultiplier: 0.10},
		}},
	},
	"gpt-6.1-sol": {
		{Provider: providers.ProviderScenepond, UpstreamID: "gpt-6.1-sol", Price: Pricing{
			InputUSDPer1M: 2.00, OutputUSDPer1M: 10.00, CacheWriteMultiplier: 1.25, CacheReadMultiplier: 0.05,
			LongContext: &LongContextPricing{ThresholdTokens: 272_000, InputUSDPer1M: 4.00, OutputUSDPer1M: 15.00, CacheWriteMultiplier: 1.25, CacheReadMultiplier: 0.05},
		}},
	},
	"gpt-6-astra": {
		{Provider: providers.ProviderScenepond, UpstreamID: "gpt-6-astra", Price: Pricing{
			InputUSDPer1M: 10.00, OutputUSDPer1M: 50.00, CacheWriteMultiplier: 1.25, CacheReadMultiplier: 0.10,
			LongContext: &LongContextPricing{ThresholdTokens: 272_000, InputUSDPer1M: 20.00, OutputUSDPer1M: 75.00, CacheWriteMultiplier: 1.25, CacheReadMultiplier: 0.10},
		}},
	},
	"deepseek/deepseek-v4-flash": {
		{Provider: providers.ProviderScenepond, UpstreamID: "deepseek-flash", Price: Pricing{
			InputUSDPer1M: 0.198, OutputUSDPer1M: 0.792, CacheReadMultiplier: 0.00396 / 0.198,
		}},
		{Provider: providers.ProviderScenepondAnthropic, UpstreamID: "deepseek-flash", Price: Pricing{
			InputUSDPer1M: 0.198, OutputUSDPer1M: 0.792, CacheReadMultiplier: 0.00396 / 0.198,
		}},
	},
	"deepseek/deepseek-v4-pro": {
		{Provider: providers.ProviderScenepond, UpstreamID: "deepseek-v4-pro", Price: Pricing{
			InputUSDPer1M: 0.8712, OutputUSDPer1M: 2.6136, CacheReadMultiplier: 0.02904 / 0.8712,
		}},
		{Provider: providers.ProviderScenepondAnthropic, UpstreamID: "deepseek-v4-pro", Price: Pricing{
			InputUSDPer1M: 0.8712, OutputUSDPer1M: 2.6136, CacheReadMultiplier: 0.02904 / 0.8712,
		}},
	},
}

func withScenepondBindings(models []Model) []Model {
	for i := range models {
		extra := scenepondBindings[models[i].ID]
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
