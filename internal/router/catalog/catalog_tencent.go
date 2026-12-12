package catalog

import "weave-os/router/internal/providers"

var tencentModels = []Model{
	{ID: "tencent/hy4-flash", Source: SourceOpenSource, Tier: TierLow, ContextWindow: 1_048_576, MaxOutputTokens: 65_536, Providers: []ProviderBinding{
		{Provider: providers.ProviderFireworks, UpstreamID: "accounts/fireworks/models/hy4-flash", ContextWindow: 524_288,
			Price: Pricing{InputUSDPer1M: 0.070, OutputUSDPer1M: 0.280, CacheReadMultiplier: 0.003 / 0.070}},
		{Provider: providers.ProviderDeepInfra, UpstreamID: "tencent/Hy4-flash", MaxImagesPerRequest: 1,
			Price: Pricing{InputUSDPer1M: 0.070, OutputUSDPer1M: 0.280, CacheReadMultiplier: 0.003 / 0.070}},
		{Provider: providers.ProviderOpenRouter, Price: Pricing{InputUSDPer1M: 0.070, OutputUSDPer1M: 0.281, CacheReadMultiplier: 0.003 / 0.070}},
	}},
}
