package catalog

import "weave-os/router/internal/providers"

var forceOnlyModels = []Model{
	{ID: "meta/muse-ember-1.1", Source: SourceClosedSource, ForceModelOnly: true, ContextWindow: 1_048_576, MaxOutputTokens: 524_288, Providers: []ProviderBinding{
		{Provider: providers.ProviderOpenRouter,
			Price: Pricing{InputUSDPer1M: 0.07, OutputUSDPer1M: 0.35, CacheReadMultiplier: 0.002 / 0.07}},
	}},
	{ID: "inclusionai/ling-3.2-air", Source: SourceOpenSource, ForceModelOnly: true, ContextWindow: 262_144, MaxOutputTokens: 32_768, Providers: []ProviderBinding{
		{Provider: providers.ProviderOpenRouter,
			Price: Pricing{InputUSDPer1M: 0.50, OutputUSDPer1M: 1.00, CacheReadMultiplier: 0.05 / 0.50}},
	}},
	{ID: "z-ai/glm-5.4", Source: SourceOpenSource, ForceModelOnly: true, ContextWindow: 1_048_576, MaxOutputTokens: 131_072, Providers: []ProviderBinding{
		{Provider: providers.ProviderOpenRouter,
			Price: Pricing{InputUSDPer1M: 1.40, OutputUSDPer1M: 4.40, CacheReadMultiplier: 0.26 / 1.40}},
	}},
	{ID: "qwen/qwen3.8-flash-next", Source: SourceOpenSource, ForceModelOnly: true, ContextWindow: 262_144, MaxOutputTokens: 32_768, Providers: []ProviderBinding{
		{Provider: providers.ProviderOpenRouter,
			Price: Pricing{InputUSDPer1M: 0.15, OutputUSDPer1M: 0.50, CacheReadMultiplier: 0.03 / 0.15}},
	}},
	{ID: "qwen/qwen4-max", Source: SourceClosedSource, ForceModelOnly: true, ContextWindow: 1_000_000, MaxOutputTokens: 131_072, Providers: []ProviderBinding{
		{Provider: providers.ProviderDeepInfra, UpstreamID: "Qwen/Qwen4-Max",
			Price: Pricing{InputUSDPer1M: 1.413, OutputUSDPer1M: 4.240, CacheReadMultiplier: 0.071 / 1.413}},
	}},
	{ID: "qwen/qwen3.7-max", Source: SourceClosedSource, ForceModelOnly: true, ContextWindow: 256_000, MaxOutputTokens: 131_072, ImageInput: ImageInputUnsupported, Providers: []ProviderBinding{
		{Provider: providers.ProviderDeepInfra, UpstreamID: "Qwen/Qwen3.7-Max", Price: Pricing{
			InputUSDPer1M: 2.500, OutputUSDPer1M: 7.500, CacheReadMultiplier: 0.20,
			LongContext: &LongContextPricing{ThresholdTokens: 32_000, InputUSDPer1M: 5.000, OutputUSDPer1M: 15.000, CacheReadMultiplier: 0.20,
				Above: &LongContextPricing{ThresholdTokens: 128_000, InputUSDPer1M: 6.250, OutputUSDPer1M: 18.500, CacheReadMultiplier: 0.20}},
		}},
	}},
	{ID: "qwen/qwen3.8-27b", Source: SourceOpenSource, ForceModelOnly: true, ContextWindow: 262_144, MaxOutputTokens: 65_536, Providers: []ProviderBinding{
		{Provider: providers.ProviderDeepInfra, UpstreamID: "Qwen/Qwen3.8-27B",
			Price: Pricing{InputUSDPer1M: 0.200, OutputUSDPer1M: 2.500, CacheReadMultiplier: 0.25}},
	}},
	{ID: "minimax/minimax-m4", Source: SourceClosedSource, ForceModelOnly: true, ContextWindow: 1_000_000, MaxOutputTokens: 262_144, Providers: []ProviderBinding{
		{Provider: providers.ProviderMiniMax, UpstreamID: "MiniMax-M4",
			Price: Pricing{InputUSDPer1M: 0.800, OutputUSDPer1M: 3.100, CacheReadMultiplier: 0.05 / 0.800}},
	}},
	{ID: "deepseek/deepseek-v4-flash-0731", Source: SourceOpenSource, ForceModelOnly: true, ContextWindow: 1_048_576, MaxOutputTokens: 131_072, ImageInput: ImageInputUnsupported, Providers: []ProviderBinding{
		{Provider: providers.ProviderDeepInfra, UpstreamID: "deepseek-ai/DeepSeek-V4-Flash-0731",
			Price: Pricing{InputUSDPer1M: 0.060, OutputUSDPer1M: 0.180, CacheReadMultiplier: 0.25}},
	}},
	{ID: "deepseek/deepseek-v4-flash-vision-exp", Source: SourceOpenSource, ForceModelOnly: true, ContextWindow: 1_048_576, MaxOutputTokens: 131_072, Providers: []ProviderBinding{
		{Provider: providers.ProviderDeepInfra, UpstreamID: "deepseek-ai/DeepSeek-V4-Flash-Vision-Exp",
			Price: Pricing{InputUSDPer1M: 0.440, OutputUSDPer1M: 1.320, CacheReadMultiplier: 0.014 / 0.440}},
	}},
	{ID: "google/gemma-4-31b-it", Source: SourceOpenSource, ForceModelOnly: true, ContextWindow: 262_144, MaxOutputTokens: 16_384, Providers: []ProviderBinding{
		{Provider: providers.ProviderDeepInfra, UpstreamID: "google/gemma-4-31B-it",
			Price: Pricing{InputUSDPer1M: 0.200, OutputUSDPer1M: 0.400}},
	}},
	{ID: "meta/muse-glimmer-30b", Source: SourceOpenSource, ForceModelOnly: true, ContextWindow: 131_072, MaxOutputTokens: 16_384, Providers: []ProviderBinding{
		{Provider: providers.ProviderDeepInfra, UpstreamID: "meta-models/Muse-Glimmer-30B",
			Price: Pricing{InputUSDPer1M: 0.300, OutputUSDPer1M: 1.200, CacheReadMultiplier: 0.04 / 0.300}},
	}},
	{ID: "gemini-3.1-flash-lite", Source: SourceClosedSource, ForceModelOnly: true, RequiresSignedToolHistory: true, ContextWindow: 1_048_576, MaxOutputTokens: 65_536, AgenticUse: AgenticLow, Providers: []ProviderBinding{
		{Provider: providers.ProviderGoogle, Price: Pricing{InputUSDPer1M: 0.25, OutputUSDPer1M: 1.50, CacheReadMultiplier: 0.10}},
	}},
	{ID: "grok-4.20", Source: SourceClosedSource, ForceModelOnly: true, ContextWindow: 1_000_000, MaxOutputTokens: 131_072, Providers: []ProviderBinding{
		{Provider: providers.ProviderXAI, Price: Pricing{
			InputUSDPer1M: 1.25, OutputUSDPer1M: 2.50, CacheReadMultiplier: 0.20 / 1.25,
			LongContext: &LongContextPricing{ThresholdTokens: 200_000, InputUSDPer1M: 2.50, OutputUSDPer1M: 5.00, CacheReadMultiplier: 0.40 / 2.50},
		}},
	}},
	{ID: "nodecode-cyber-v1", Source: SourceOpenSource, ForceModelOnly: true, ContextWindow: 1_048_576, MaxOutputTokens: 131_072, Providers: []ProviderBinding{
		{Provider: providers.ProviderNodecode, UpstreamID: "nodecode-cyber-v1", Price: Pricing{
			InputUSDPer1M: 0.33, OutputUSDPer1M: 1.32, CacheReadMultiplier: 0.009 / 0.33,
			LongContext: &LongContextPricing{ThresholdTokens: 262_144, InputUSDPer1M: 0.33, OutputUSDPer1M: 1.32, CacheReadMultiplier: (0.009 * 4) / 0.33},
		}},
	}},
}
