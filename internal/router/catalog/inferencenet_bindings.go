package catalog

import "weave-os/router/internal/providers"

var inferenceNetBindings = map[string][]ProviderBinding{
	"deepseek/deepseek-v4-flash": {
		{Provider: providers.ProviderInferenceNet, UpstreamID: "deepseek-v4-flash",
			ContextWindow: 1_000_000,
			Price:         Pricing{InputUSDPer1M: 0.23, OutputUSDPer1M: 0.62, CacheReadMultiplier: 0.0028 / 0.23}},
	},
	"deepseek/deepseek-v4-flash-0731": {
		{Provider: providers.ProviderInferenceNet, UpstreamID: "deepseek-v4-flash-0731",
			ContextWindow: 1_048_575,
			Price:         Pricing{InputUSDPer1M: 0.53, OutputUSDPer1M: 1.58, CacheReadMultiplier: 0.017 / 0.53}},
	},
	"deepseek/deepseek-v4-pro": {
		{Provider: providers.ProviderInferenceNet, UpstreamID: "deepseek-v4-pro",
			Price: Pricing{InputUSDPer1M: 2.10, OutputUSDPer1M: 4.20, CacheReadMultiplier: 0.0036 / 2.10}},
	},
	"deepseek/deepseek-v4-pro-0813": {
		{Provider: providers.ProviderInferenceNet, UpstreamID: "deepseek-v4-pro-0813",
			Price: Pricing{InputUSDPer1M: 1.32, OutputUSDPer1M: 3.96, CacheReadMultiplier: 0.044 / 1.32}},
	},
	"deepseek/deepseek-v4.1-flash": {
		{Provider: providers.ProviderInferenceNet, UpstreamID: "deepseek-v4.1-flash",
			ContextWindow: 1_040_000,
			Price:         Pricing{InputUSDPer1M: 0.103, OutputUSDPer1M: 0.60, CacheReadMultiplier: 0.007 / 0.103}},
	},
	"deepseek/deepseek-v4.1-flash-1017": {
		{Provider: providers.ProviderInferenceNet, UpstreamID: "deepseek-v4.1-flash-1017",
			ContextWindow: 1_040_000,
			Price:         Pricing{InputUSDPer1M: 0.08, OutputUSDPer1M: 0.635, CacheReadMultiplier: 0.007 / 0.08}},
	},
	"minimax/minimax-m3.1-flash": {
		{Provider: providers.ProviderInferenceNet, UpstreamID: "minimax-m3.1-flash",
			Price: Pricing{InputUSDPer1M: 0.10, OutputUSDPer1M: 0.50, CacheReadMultiplier: 0.05}},
	},
	"moonshotai/kimi-k2.5": {
		{Provider: providers.ProviderInferenceNet, UpstreamID: "kimi-k2.5",
			Price: Pricing{InputUSDPer1M: 0.80, OutputUSDPer1M: 3.95, CacheReadMultiplier: 0.13 / 0.80}},
	},
	"moonshotai/kimi-k2.6": {
		{Provider: providers.ProviderInferenceNet, UpstreamID: "kimi-k2.6",
			Price: Pricing{InputUSDPer1M: 1.25, OutputUSDPer1M: 5.30, CacheReadMultiplier: 0.21 / 1.25}},
	},
	"moonshotai/kimi-k3": {
		{Provider: providers.ProviderInferenceNet, UpstreamID: "moonshotai/kimi-k3",
			Price: Pricing{InputUSDPer1M: 1.07, OutputUSDPer1M: 15.00, CacheReadMultiplier: 0.10}},
	},
	"moonshotai/kimi-k3.1": {
		{Provider: providers.ProviderInferenceNet, UpstreamID: "moonshotai/kimi-k3.1-pro",
			Price: Pricing{InputUSDPer1M: 1.80, OutputUSDPer1M: 9.00, CacheReadMultiplier: 0.11}},
	},
	"qwen/qwen3.7-plus": {
		{Provider: providers.ProviderInferenceNet, UpstreamID: "qwen3.7-plus",
			Price: Pricing{InputUSDPer1M: 0.40, OutputUSDPer1M: 1.60, CacheReadMultiplier: 0.20}},
	},
	"z-ai/glm-5": {
		{Provider: providers.ProviderInferenceNet, UpstreamID: "glm-5",
			Price: Pricing{InputUSDPer1M: 0.95, OutputUSDPer1M: 2.55, CacheReadMultiplier: 0.20 / 0.95}},
	},
	"z-ai/glm-5.2": {
		{Provider: providers.ProviderInferenceNet, UpstreamID: "glm-5.2",
			Price: Pricing{InputUSDPer1M: 1.30, OutputUSDPer1M: 4.40, CacheReadMultiplier: 0.20 / 1.30}},
	},
	"z-ai/glm-5.3": {
		{Provider: providers.ProviderInferenceNet, UpstreamID: "glm-5.3",
			Price: Pricing{InputUSDPer1M: 0.32, OutputUSDPer1M: 3.00, CacheReadMultiplier: 0.20}},
	},
	"z-ai/glm-5.3-flash": {
		{Provider: providers.ProviderInferenceNet, UpstreamID: "glm-5.3-flash",
			Price: Pricing{InputUSDPer1M: 0.10, OutputUSDPer1M: 0.35, CacheReadMultiplier: 0.29}},
	},
}

func withInferenceNetBindings(models []Model) []Model {
	return withProviderBindings(models, inferenceNetBindings)
}
