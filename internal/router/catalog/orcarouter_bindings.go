package catalog

import (
	"slices"

	"weave-os/router/internal/providers"
)

var orcaRouterBindings = map[ModelID][]ProviderBinding{
	ModelIDClaudeHaiku45: {
		{Provider: providers.ProviderOrcaRouter, UpstreamID: "anthropic/claude-haiku-4.5", Price: Pricing{InputUSDPer1M: 1.00, OutputUSDPer1M: 5.00, CacheReadMultiplier: 0.10}},
	},
	ModelIDGPT41Nano: {
		{Provider: providers.ProviderOrcaRouter, UpstreamID: "openai/gpt-4.1-nano", Price: Pricing{InputUSDPer1M: 0.10, OutputUSDPer1M: 0.40, CacheReadMultiplier: 0.25}},
	},
	ModelIDGPT41Mini: {
		{Provider: providers.ProviderOrcaRouter, UpstreamID: "openai/gpt-4.1-mini", Price: Pricing{InputUSDPer1M: 0.40, OutputUSDPer1M: 1.60, CacheReadMultiplier: 0.25}},
	},
	ModelIDClaudeSonnet46: {
		{Provider: providers.ProviderOrcaRouter, UpstreamID: "anthropic/claude-sonnet-4.6", Price: Pricing{InputUSDPer1M: 3.00, OutputUSDPer1M: 15.00, CacheReadMultiplier: 0.10}},
	},
	ModelIDClaudeOpus47: {
		{Provider: providers.ProviderOrcaRouter, UpstreamID: "anthropic/claude-opus-4.7", Price: Pricing{InputUSDPer1M: 5.00, OutputUSDPer1M: 25.00, CacheReadMultiplier: 0.10}},
	},
	ModelIDGPT56Luna: {
		{Provider: providers.ProviderOrcaRouter, UpstreamID: "openai/gpt-5.6-luna", Price: Pricing{
			InputUSDPer1M: 0.20, OutputUSDPer1M: 1.20, CacheReadMultiplier: 0.10,
			LongContext: &LongContextPricing{ThresholdTokens: 272_000, InputUSDPer1M: 0.40, OutputUSDPer1M: 1.80, CacheReadMultiplier: 0.10},
		}},
	},
	ModelIDClaudeOpus48: {
		{Provider: providers.ProviderOrcaRouter, UpstreamID: "anthropic/claude-opus-4.8", Price: Pricing{InputUSDPer1M: 5.00, OutputUSDPer1M: 25.00, CacheReadMultiplier: 0.10}},
	},
	ModelIDGPT55: {
		{Provider: providers.ProviderOrcaRouter, UpstreamID: "openai/gpt-5.5", Price: Pricing{
			InputUSDPer1M: 5.00, OutputUSDPer1M: 30.00, CacheReadMultiplier: 0.10,
			LongContext: &LongContextPricing{ThresholdTokens: 272_000, InputUSDPer1M: 10.00, OutputUSDPer1M: 45.00, CacheReadMultiplier: 0.10},
		}},
	},
}

func withOrcaRouterBindings(models []Model) []Model {
	for i := range models {
		extra := orcaRouterBindings[ModelID(models[i].ID)]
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
