package catalog

import "weave-os/router/internal/providers"

var qwenModels = []Model{
	{ID: "qwen/qwen3.8-flash-next", Source: SourceOpenSource, HMMTarget: true, ContextWindow: 262_144, MaxOutputTokens: 32_768, Providers: []ProviderBinding{
		{Provider: providers.ProviderOpenRouter,
			Price: Pricing{InputUSDPer1M: 0.15, OutputUSDPer1M: 0.50, CacheReadMultiplier: 0.03 / 0.15}},
	}},
	{ID: "qwen/qwen4-35b-a3b", Source: SourceOpenSource, HMMTarget: true, ContextWindow: 1_048_576, MaxOutputTokens: 65_536, Providers: []ProviderBinding{
		{Provider: providers.ProviderDeepInfra, UpstreamID: "Qwen/Qwen4-35B-A3B",
			Price: Pricing{InputUSDPer1M: 0.06, OutputUSDPer1M: 0.36, CacheReadMultiplier: 0.003 / 0.06}},
	}},
	{ID: "qwen/qwen3-30b-a3b-instruct-2507", Source: SourceOpenSource, Tier: TierMid, ContextWindow: 262_144, ImageInput: ImageInputUnsupported, Providers: []ProviderBinding{
		{Provider: providers.ProviderFireworks, UpstreamID: "accounts/fireworks/models/qwen3-30b-a3b-instruct-2507",
			Price: Pricing{InputUSDPer1M: 0.150, OutputUSDPer1M: 0.600, CacheReadMultiplier: 0.1684}},
		{Provider: providers.ProviderOpenRouter, Price: Pricing{InputUSDPer1M: 0.100, OutputUSDPer1M: 0.300, CacheReadMultiplier: 0.10}},
	}},
	{ID: "qwen/qwen3-coder", Source: SourceOpenSource, Tier: TierHigh, ContextWindow: 262_144, ImageInput: ImageInputUnsupported, Providers: []ProviderBinding{
		{Provider: providers.ProviderFireworks, UpstreamID: "accounts/fireworks/models/qwen3-coder-480b-a35b-instruct",
			Price: Pricing{InputUSDPer1M: 0.900, OutputUSDPer1M: 2.700, CacheReadMultiplier: 0.1684}},
		{Provider: providers.ProviderOpenRouter, Price: Pricing{InputUSDPer1M: 1.000, OutputUSDPer1M: 5.000, CacheReadMultiplier: 0.10}},
	}},
	{ID: "qwen/qwen3.5-flash-02-23", Source: SourceOpenSource, Tier: TierLow, ContextWindow: 1_000_000, MaxOutputTokens: 65_536, ImageInput: ImageInputUnsupported, Providers: []ProviderBinding{
		{Provider: providers.ProviderOpenRouter, Price: Pricing{InputUSDPer1M: 0.050, OutputUSDPer1M: 0.150, CacheReadMultiplier: 0.10}},
	}},
	{ID: "qwen/qwen3.7-plus", Source: SourceOpenSource, ContextWindow: 262_144, Providers: []ProviderBinding{
		{Provider: providers.ProviderFireworks, UpstreamID: "accounts/fireworks/models/qwen3p7-plus",
			Price: Pricing{InputUSDPer1M: 0.400, OutputUSDPer1M: 1.600, CacheReadMultiplier: 0.20}},
	}},
	{ID: "qwen/qwen3.8-max", Source: SourceOpenSource, Tier: TierHigh, ContextWindow: 131_072, Providers: []ProviderBinding{
		{Provider: providers.ProviderFireworks, UpstreamID: "accounts/fireworks/models/qwen3p8-max",
			Price: Pricing{InputUSDPer1M: 2.000, OutputUSDPer1M: 6.000, CacheReadMultiplier: 0.125}},
	}},
	{ID: "qwen/qwen3.8-flash", Source: SourceClosedSource, Tier: TierLow, ContextWindow: 1_000_000, MaxOutputTokens: 131_072, ImageInput: ImageInputUnsupported, Providers: []ProviderBinding{
		{Provider: providers.ProviderDeepInfra, UpstreamID: "Qwen/Qwen3.8-Flash",
			Price: Pricing{InputUSDPer1M: 0.113, OutputUSDPer1M: 0.382, CacheReadMultiplier: 0.0141 / 0.113}},
	}},
}
