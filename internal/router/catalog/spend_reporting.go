package catalog

import "weave-os/router/internal/providers"

var SpendReportingModels = []Model{
	{ID: "claude-fable-5-1", Source: SourceClosedSource, ContextWindow: 1_000_000, Providers: []ProviderBinding{
		{Provider: providers.ProviderAnthropic, Price: Pricing{InputUSDPer1M: 10.00, OutputUSDPer1M: 50.00, CacheReadMultiplier: 0.025, USInferenceGeoMultiplier: USInferenceGeoMultiplier}},
		{Provider: providers.ProviderOpenRouter, UpstreamID: "anthropic/claude-fable-5.1", Price: Pricing{InputUSDPer1M: 10.00, OutputUSDPer1M: 50.00, CacheReadMultiplier: 0.025}},
	}},
	{ID: "inclusionai/ling-3.0-flash", Source: SourceOpenSource, ContextWindow: 262_144, MaxOutputTokens: 32_768, ImageInput: ImageInputUnsupported, Providers: []ProviderBinding{
		{Provider: providers.ProviderDeepInfra, UpstreamID: "inclusionAI/Ling-3.0-flash", Price: Pricing{InputUSDPer1M: 0.060, OutputUSDPer1M: 0.180, CacheReadMultiplier: 0.20}},
		{Provider: providers.ProviderOpenRouter, Price: Pricing{InputUSDPer1M: 0.060, OutputUSDPer1M: 0.180, CacheReadMultiplier: 0.10}},
	}},
	{ID: "claude-sonnet-4", Source: SourceClosedSource, Tier: TierMid, ContextWindow: 200_000, Providers: []ProviderBinding{
		{Provider: providers.ProviderAnthropic, Price: Pricing{InputUSDPer1M: 3.00, OutputUSDPer1M: 15.00, CacheReadMultiplier: 0.10}},
	}},
	{ID: "x-ai/grok-4.5-fast", Source: SourceClosedSource, Tier: TierHigh, ContextWindow: 500_000, Providers: []ProviderBinding{
		{Provider: providers.ProviderXAI, Price: Pricing{InputUSDPer1M: 2.00, OutputUSDPer1M: 6.00, CacheReadMultiplier: 0.15, LongContext: &LongContextPricing{ThresholdTokens: 200_000, InputUSDPer1M: 4.00, OutputUSDPer1M: 12.00, CacheReadMultiplier: 0.15}}},
	}},
	{ID: "x-ai/grok-4.6-fast", Source: SourceClosedSource, Tier: TierHigh, ContextWindow: 500_000, Providers: []ProviderBinding{
		{Provider: providers.ProviderXAI, Price: Pricing{InputUSDPer1M: 2.00, OutputUSDPer1M: 6.00, CacheReadMultiplier: 0.25, LongContext: &LongContextPricing{ThresholdTokens: 200_000, InputUSDPer1M: 4.00, OutputUSDPer1M: 12.00, CacheReadMultiplier: 0.25}}},
	}},
	{ID: "x-ai/grok-4.7-fast", Source: SourceClosedSource, Tier: TierHigh, ContextWindow: 500_000, Providers: []ProviderBinding{
		{Provider: providers.ProviderXAI, Price: Pricing{InputUSDPer1M: 2.00, OutputUSDPer1M: 6.00, CacheReadMultiplier: 0.25, LongContext: &LongContextPricing{ThresholdTokens: 200_000, InputUSDPer1M: 4.00, OutputUSDPer1M: 12.00, CacheReadMultiplier: 0.25}}},
	}},
	{ID: "gpt-5.6", Source: SourceClosedSource, ContextWindow: 1_050_000, Providers: []ProviderBinding{
		{Provider: providers.ProviderOpenAI, Price: Pricing{InputUSDPer1M: 5.00, OutputUSDPer1M: 30.00, CacheReadMultiplier: 0.10}},
	}},
	{ID: "gpt-image-2", Source: SourceClosedSource, ContextWindow: 128_000, Providers: []ProviderBinding{
		{Provider: providers.ProviderOpenAI, Price: Pricing{InputUSDPer1M: 5.00, OutputUSDPer1M: 10.00, CacheReadMultiplier: 0.25}},
	}},
	{ID: "o1", Source: SourceClosedSource, ContextWindow: 200_000, Providers: []ProviderBinding{
		{Provider: providers.ProviderOpenAI, Price: Pricing{InputUSDPer1M: 15.00, OutputUSDPer1M: 60.00, CacheReadMultiplier: 0.50}},
	}},
	{ID: "o1-mini", Source: SourceClosedSource, ContextWindow: 128_000, Providers: []ProviderBinding{
		{Provider: providers.ProviderOpenAI, Price: Pricing{InputUSDPer1M: 1.10, OutputUSDPer1M: 4.40, CacheReadMultiplier: 0.50}},
	}},
	{ID: "o3", Source: SourceClosedSource, ContextWindow: 200_000, Providers: []ProviderBinding{
		{Provider: providers.ProviderOpenAI, Price: Pricing{InputUSDPer1M: 2.00, OutputUSDPer1M: 8.00, CacheReadMultiplier: 0.25}},
	}},
	{ID: "o3-mini", Source: SourceClosedSource, ContextWindow: 200_000, Providers: []ProviderBinding{
		{Provider: providers.ProviderOpenAI, Price: Pricing{InputUSDPer1M: 1.10, OutputUSDPer1M: 4.40, CacheReadMultiplier: 0.50}},
	}},
	{ID: "o4-mini", Source: SourceClosedSource, ContextWindow: 200_000, Providers: []ProviderBinding{
		{Provider: providers.ProviderOpenAI, Price: Pricing{InputUSDPer1M: 1.10, OutputUSDPer1M: 4.40, CacheReadMultiplier: 0.25}},
	}},
	{ID: "o3-pro", Source: SourceClosedSource, ContextWindow: 200_000, Providers: []ProviderBinding{
		{Provider: providers.ProviderOpenAI, Price: Pricing{InputUSDPer1M: 20.00, OutputUSDPer1M: 80.00, CacheReadMultiplier: 1.00}},
	}},
	{ID: "o1-pro", Source: SourceClosedSource, ContextWindow: 200_000, Providers: []ProviderBinding{
		{Provider: providers.ProviderOpenAI, Price: Pricing{InputUSDPer1M: 150.00, OutputUSDPer1M: 600.00, CacheReadMultiplier: 1.00}},
	}},
	{ID: "gpt-4o-mini-transcribe", Source: SourceClosedSource, ContextWindow: 16_000, Providers: []ProviderBinding{
		{Provider: providers.ProviderOpenAI, Price: Pricing{InputUSDPer1M: 1.25, OutputUSDPer1M: 5.00, CacheReadMultiplier: 1.00}},
	}},
	{ID: "gpt-4o-mini-tts", Source: SourceClosedSource, ContextWindow: 2_000, Providers: []ProviderBinding{
		{Provider: providers.ProviderOpenAI, Price: Pricing{InputUSDPer1M: 0.60, OutputUSDPer1M: 12.00, CacheReadMultiplier: 1.00}},
	}},
	{ID: "gpt-4-turbo", Source: SourceClosedSource, ContextWindow: 128_000, Providers: []ProviderBinding{
		{Provider: providers.ProviderOpenAI, Price: Pricing{InputUSDPer1M: 10.00, OutputUSDPer1M: 30.00, CacheReadMultiplier: 1.00}},
	}},
	{ID: "gpt-4", Source: SourceClosedSource, ContextWindow: 8_192, Providers: []ProviderBinding{
		{Provider: providers.ProviderOpenAI, Price: Pricing{InputUSDPer1M: 30.00, OutputUSDPer1M: 60.00, CacheReadMultiplier: 1.00}},
	}},
	{ID: "gpt-3.5-turbo", Source: SourceClosedSource, ContextWindow: 16_385, Providers: []ProviderBinding{
		{Provider: providers.ProviderOpenAI, Price: Pricing{InputUSDPer1M: 0.50, OutputUSDPer1M: 1.50, CacheReadMultiplier: 1.00}},
	}},
	{ID: "text-embedding-3-small", Source: SourceClosedSource, ContextWindow: 8_191, Providers: []ProviderBinding{
		{Provider: providers.ProviderOpenAI, Price: Pricing{InputUSDPer1M: 0.02, OutputUSDPer1M: 0.00, CacheReadMultiplier: 1.00}},
	}},
	{ID: "text-embedding-3-large", Source: SourceClosedSource, ContextWindow: 8_191, Providers: []ProviderBinding{
		{Provider: providers.ProviderOpenAI, Price: Pricing{InputUSDPer1M: 0.13, OutputUSDPer1M: 0.00, CacheReadMultiplier: 1.00}},
	}},
	{ID: "text-embedding-ada-002", Source: SourceClosedSource, ContextWindow: 8_191, Providers: []ProviderBinding{
		{Provider: providers.ProviderOpenAI, Price: Pricing{InputUSDPer1M: 0.10, OutputUSDPer1M: 0.00, CacheReadMultiplier: 1.00}},
	}},
}

var SpendReportingAliases = map[string]string{
	"kimi-k2-7-code":               "moonshotai/kimi-k2.7",
	"kimi-k2.7-code":               "moonshotai/kimi-k2.7",
	"kimi-k2p7-code":               "moonshotai/kimi-k2.7",
	"claude-opus-4":                "claude-opus-4-0",
	"claude-sonnet-4-0":            "claude-sonnet-4-5",
	"claude-sonnet-4-7":            "claude-sonnet-4-6",
	"claude-haiku-4-6":             "claude-haiku-4-5",
	"cursor:gpt-5":                 "gpt-5",
	"cursor:claude-sonnet-4-7":     "claude-sonnet-4-6",
	"gpt-4-0613":                   "gpt-4",
	"gpt-3.5-turbo-0125":           "gpt-3.5-turbo",
	"gpt-3.5-turbo-1106":           "gpt-3.5-turbo",
	"gpt-4o-transcribe":            "gpt-4o",
	"gpt-4o-transcribe-diarize":    "gpt-4o",
	"gpt-4o-search-preview":        "gpt-4o",
	"fable-5":                      "claude-fable-5",
	"fable-5-1":                    "claude-fable-5-1",
	"opus-4-5":                     "claude-opus-4-5",
	"opus-4.5":                     "claude-opus-4-5",
	"opus-4-6":                     "claude-opus-4-6",
	"opus-4.6":                     "claude-opus-4-6",
	"opus-4-7":                     "claude-opus-4-7",
	"opus-4.7":                     "claude-opus-4-7",
	"opus-4-8":                     "claude-opus-4-8",
	"opus-4.8":                     "claude-opus-4-8",
	"opus-5":                       "claude-opus-5",
	"opus5":                        "claude-opus-5",
	"opus-5.5":                     "claude-opus-5-5",
	"opus-5.6":                     "claude-opus-5-6",
	"opus5.5":                      "claude-opus-5-5",
	"opus5.6":                      "claude-opus-5-6",
	"deepseek/v4-pro":              "deepseek/deepseek-v4-pro",
	"deepseek/deepseek-v4p1-flash": "deepseek/deepseek-v4.1-flash",
	"gemini-2.5-flash-latest":      "gemini-2.5-flash",
	"gemini-2.5-pro-preview-05-06": "gemini-2.5-pro",
	"gemini-3.1-pro":               "gemini-3.1-pro-preview",
	"kimi-k2-5":                    "moonshotai/kimi-k2.5",
	"kimi-k2p5":                    "moonshotai/kimi-k2.5",
	"kimi-k2-6":                    "moonshotai/kimi-k2.6",
	"kimi-k2p6":                    "moonshotai/kimi-k2.6",
	"kimi-k2p6-foundations":        "moonshotai/kimi-k2.6",
	"kimi-k2-7":                    "moonshotai/kimi-k2.7",
	"qwen3.6-35b-a3b-fp8":          "qwen/qwen3.6-35b-a3b",
	"qwen3p7-plus":                 "qwen/qwen3.7-plus",
	"qwen3.8-max-0902":             "qwen/qwen3.8-max",
	"grok-4-6":                     "grok-4.6",
	"grok-4.5-fast":                "x-ai/grok-4.5-fast",
	"grok-4.6-fast":                "x-ai/grok-4.6-fast",
	"grok-4.7-fast":                "x-ai/grok-4.7-fast",
	"grok-4-7":                     "grok-4.7",
	"glm-5p2":                      "z-ai/glm-5.2",
	"glm-5p3":                      "z-ai/glm-5.3",
	"glm-5p3-flash":                "z-ai/glm-5.3-flash",
}
