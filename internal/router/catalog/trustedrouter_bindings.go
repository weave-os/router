package catalog

import (
	"slices"

	"weave-os/router/internal/providers"
)

var trustedRouterBindings = map[string][]ProviderBinding{
	"qwen/qwen3-235b-a22b-2507": {
		{Provider: providers.ProviderTrustedRouter, Price: Pricing{InputUSDPer1M: 0.211, OutputUSDPer1M: 0.844, CacheReadMultiplier: 1.0000}},
	},
	"qwen/qwen3-coder-next": {
		{Provider: providers.ProviderTrustedRouter, Price: Pricing{InputUSDPer1M: 0.127, OutputUSDPer1M: 0.844, CacheReadMultiplier: 0.5833}},
	},
	"qwen/qwen3-next-80b-a3b-instruct": {
		{Provider: providers.ProviderTrustedRouter, Price: Pricing{InputUSDPer1M: 0.095, OutputUSDPer1M: 1.160}},
	},
	"deepseek/deepseek-v4-flash": {
		{Provider: providers.ProviderTrustedRouter, Price: Pricing{InputUSDPer1M: 0.072, OutputUSDPer1M: 0.177, CacheReadMultiplier: 0.2500}},
	},
	"deepseek/deepseek-v4-pro": {
		{Provider: providers.ProviderTrustedRouter, Price: Pricing{InputUSDPer1M: 0.696, OutputUSDPer1M: 1.836, CacheReadMultiplier: 0.0333}},
	},
	"deepseek/deepseek-v4-pro-0813": {
		{Provider: providers.ProviderTrustedRouter, Price: Pricing{InputUSDPer1M: 0.696, OutputUSDPer1M: 2.089, CacheReadMultiplier: 0.0333}},
	},
	"moonshotai/kimi-k2.5": {
		{Provider: providers.ProviderTrustedRouter, Price: Pricing{InputUSDPer1M: 0.475, OutputUSDPer1M: 2.374, CacheReadMultiplier: 0.1556}},
	},
	"moonshotai/kimi-k2.6": {
		{Provider: providers.ProviderTrustedRouter, Price: Pricing{InputUSDPer1M: 0.612, OutputUSDPer1M: 3.235, CacheReadMultiplier: 0.1000}},
	},
	"moonshotai/kimi-k3": {
		{Provider: providers.ProviderTrustedRouter, Price: Pricing{InputUSDPer1M: 2.057, OutputUSDPer1M: 10.286, CacheReadMultiplier: 0.1000}},
	},
	"xiaomi/mimo-v2.5-pro": {
		{Provider: providers.ProviderTrustedRouter, Price: Pricing{InputUSDPer1M: 0.422, OutputUSDPer1M: 0.918, CacheReadMultiplier: 0.2000}},
	},
	"qwen/qwen3.6-35b-a3b": {
		{Provider: providers.ProviderTrustedRouter, Price: Pricing{InputUSDPer1M: 0.047, OutputUSDPer1M: 0.317, CacheReadMultiplier: 0.3333}},
	},
	"minimax/minimax-m2.7": {
		{Provider: providers.ProviderTrustedRouter, Price: Pricing{InputUSDPer1M: 0.222, OutputUSDPer1M: 1.266, CacheReadMultiplier: 0.1429}},
	},
	"minimax/minimax-m3": {
		{Provider: providers.ProviderTrustedRouter, Price: Pricing{InputUSDPer1M: 0.243, OutputUSDPer1M: 1.013, CacheReadMultiplier: 0.2174}},
	},
	"z-ai/glm-5": {
		{Provider: providers.ProviderTrustedRouter, Price: Pricing{InputUSDPer1M: 0.907, OutputUSDPer1M: 2.690, CacheReadMultiplier: 0.5000}},
	},
	"z-ai/glm-5.1": {
		{Provider: providers.ProviderTrustedRouter, Price: Pricing{InputUSDPer1M: 1.034, OutputUSDPer1M: 3.249, CacheReadMultiplier: 0.1000}},
	},
	"mistralai/mistral-small-2603": {
		{Provider: providers.ProviderTrustedRouter, Price: Pricing{InputUSDPer1M: 0.158, OutputUSDPer1M: 0.633, CacheReadMultiplier: 0.1000}},
	},
	"qwen/qwen3-30b-a3b-instruct-2507": {
		{Provider: providers.ProviderTrustedRouter, Price: Pricing{InputUSDPer1M: 0.105, OutputUSDPer1M: 0.317}},
	},
	"qwen/qwen3-coder": {
		{Provider: providers.ProviderTrustedRouter, UpstreamID: "qwen/qwen3-coder-480b-a35b-instruct", Price: Pricing{InputUSDPer1M: 1.000, OutputUSDPer1M: 5.000, CacheReadMultiplier: 0.10}},
	},
	"qwen/qwen3.5-flash-02-23": {
		{Provider: providers.ProviderTrustedRouter, UpstreamID: "qwen/qwen3.5-flash-2026-02-23", Price: Pricing{InputUSDPer1M: 0.050, OutputUSDPer1M: 0.150, CacheReadMultiplier: 0.10}},
	},
}

func withTrustedRouterBindings(models []Model) []Model {
	for i := range models {
		extra := trustedRouterBindings[models[i].ID]
		if len(extra) == 0 {
			continue
		}
		at := afterOpenRouterBinding(models[i].Providers)
		models[i].Providers = slices.Insert(slices.Clone(models[i].Providers), at, extra...)
	}
	return models
}

func afterOpenRouterBinding(bindings []ProviderBinding) int {
	for i, b := range bindings {
		if b.Provider == providers.ProviderOpenRouter {
			return i + 1
		}
	}
	at := len(bindings)
	for at > 0 && bindings[at-1].SubscriptionOverflowOnly {
		at--
	}
	return at
}
