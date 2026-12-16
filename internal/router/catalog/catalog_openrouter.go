package catalog

import "weave-os/router/internal/providers"

var openRouterModels = []Model{
	{ID: "meta/muse-ember-1.1", Source: SourceClosedSource, HMMTarget: true, ContextWindow: 1_048_576, MaxOutputTokens: 524_288, Providers: []ProviderBinding{
		{Provider: providers.ProviderOpenRouter,
			Price: Pricing{InputUSDPer1M: 0.07, OutputUSDPer1M: 0.35, CacheReadMultiplier: 0.002 / 0.07}},
	}},
	{ID: "stepfun/step-5", Source: SourceOpenSource, HMMTarget: true, ContextWindow: 1_000_000, MaxOutputTokens: 64_000, Providers: []ProviderBinding{
		{Provider: providers.ProviderOpenRouter,
			Price: Pricing{InputUSDPer1M: 1.00, OutputUSDPer1M: 2.70, CacheReadMultiplier: 0.10 / 1.00}},
	}},
	{ID: "inclusionai/ling-3.2-air", Source: SourceOpenSource, HMMTarget: true, ContextWindow: 262_144, MaxOutputTokens: 32_768, Providers: []ProviderBinding{
		{Provider: providers.ProviderOpenRouter,
			Price: Pricing{InputUSDPer1M: 0.50, OutputUSDPer1M: 1.00, CacheReadMultiplier: 0.05 / 0.50}},
	}},
	{ID: "z-ai/glm-5.4", Source: SourceOpenSource, HMMTarget: true, ContextWindow: 1_048_576, MaxOutputTokens: 131_072, Providers: []ProviderBinding{
		{Provider: providers.ProviderOpenRouter,
			Price: Pricing{InputUSDPer1M: 1.40, OutputUSDPer1M: 4.40, CacheReadMultiplier: 0.26 / 1.40}},
	}},
}
