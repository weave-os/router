package catalog

import "weave-os/router/internal/providers"

var ionetBindings = map[string][]ProviderBinding{
	"deepseek/deepseek-v4-flash": {
		{Provider: providers.ProviderIONet, UpstreamID: "deepseek-ai/DeepSeek-V4-Flash",
			ContextWindow: 32_768,
			Price:         Pricing{InputUSDPer1M: 0.288, OutputUSDPer1M: 0.556, CacheReadMultiplier: 0.50}},
	},
	"deepseek/deepseek-v4-pro": {
		{Provider: providers.ProviderIONet, UpstreamID: "deepseek-ai/DeepSeek-V4-Pro",
			Price: Pricing{InputUSDPer1M: 1.4288, OutputUSDPer1M: 2.7996, CacheReadMultiplier: 0.50}},
	},
	"deepseek/deepseek-v4-pro-0813": {
		{Provider: providers.ProviderIONet, UpstreamID: "deepseek-ai/DeepSeek-V4-Pro-0813",
			Price: Pricing{InputUSDPer1M: 1.251, OutputUSDPer1M: 4.112, CacheReadMultiplier: 0.50}},
	},
	"deepseek/deepseek-v4.1-flash": {
		{Provider: providers.ProviderIONet, UpstreamID: "deepseek-ai/DeepSeek-V4.1-Flash",
			ContextWindow: 1_048_320,
			Price:         Pricing{InputUSDPer1M: 0.8202, OutputUSDPer1M: 3.3534, CacheReadMultiplier: 0.50}},
	},
	"google/gemma-4-26b-a4b-it": {
		{Provider: providers.ProviderIONet, UpstreamID: "google/gemma-4-26b-a4b-it",
			ContextWindow: 262_142,
			Price:         Pricing{InputUSDPer1M: 0.0993, OutputUSDPer1M: 0.315, CacheReadMultiplier: 0.50}},
	},
	"google/gemma-4-31b-it": {
		{Provider: providers.ProviderIONet, UpstreamID: "google/gemma-4-31b-it",
			Price: Pricing{InputUSDPer1M: 0.349, OutputUSDPer1M: 0.632, CacheReadMultiplier: 0.50}},
	},
	"minimax/minimax-m2.7": {
		{Provider: providers.ProviderIONet, UpstreamID: "MiniMaxAI/MiniMax-M2.7",
			Price: Pricing{InputUSDPer1M: 0.405, OutputUSDPer1M: 1.32, CacheReadMultiplier: 0.50}},
	},
	"moonshotai/kimi-k2.5": {
		{Provider: providers.ProviderIONet, UpstreamID: "moonshotai/Kimi-K2.5",
			Price: Pricing{InputUSDPer1M: 0.5384, OutputUSDPer1M: 2.835, CacheReadMultiplier: 0.50}},
	},
	"moonshotai/kimi-k2.6": {
		{Provider: providers.ProviderIONet, UpstreamID: "moonshotai/Kimi-K2.6",
			ContextWindow: 262_142,
			Price:         Pricing{InputUSDPer1M: 0.7799, OutputUSDPer1M: 3.632, CacheReadMultiplier: 0.50}},
	},
	"moonshotai/kimi-k2.7": {
		{Provider: providers.ProviderIONet, UpstreamID: "moonshotai/Kimi-K2.7-Code",
			Price: Pricing{InputUSDPer1M: 0.9525, OutputUSDPer1M: 4.3, CacheReadMultiplier: 0.50}},
	},
	"moonshotai/kimi-k3": {
		{Provider: providers.ProviderIONet, UpstreamID: "moonshotai/Kimi-K3",
			Price: Pricing{InputUSDPer1M: 2.7468, OutputUSDPer1M: 16.5, CacheReadMultiplier: 0.50}},
	},
	"moonshotai/kimi-k3.1": {
		{Provider: providers.ProviderIONet, UpstreamID: "moonshotai/Kimi-K3.1-Pro",
			Price: Pricing{InputUSDPer1M: 2, OutputUSDPer1M: 10, CacheReadMultiplier: 0.10}},
	},
	"qwen/qwen3-next-80b-a3b-instruct": {
		{Provider: providers.ProviderIONet, UpstreamID: "Qwen/Qwen3-Next-80B-A3B-Instruct",
			Price: Pricing{InputUSDPer1M: 0.09925, OutputUSDPer1M: 1.1825, CacheReadMultiplier: 0.50}},
	},
	"qwen/qwen3.6-35b-a3b": {
		{Provider: providers.ProviderIONet, UpstreamID: "Qwen/Qwen3.6-35B-A3B",
			Price: Pricing{InputUSDPer1M: 0.13, OutputUSDPer1M: 0.988, CacheReadMultiplier: 0.50}},
	},
	"qwen/qwen3.8-27b": {
		{Provider: providers.ProviderIONet, UpstreamID: "Qwen/Qwen3.8-27B",
			ContextWindow: 65_536,
			Price:         Pricing{InputUSDPer1M: 0.388, OutputUSDPer1M: 2.398, CacheReadMultiplier: 0.50}},
	},
	ModelMiMoV26Flash: {
		{Provider: providers.ProviderIONet, UpstreamID: "XiaomiMiMo/MiMo-V2.6-Flash",
			ContextWindow: 1_048_320,
			Price:         Pricing{InputUSDPer1M: 0.16, OutputUSDPer1M: 0.32, CacheReadMultiplier: 0.50}},
	},
	"z-ai/glm-5": {
		{Provider: providers.ProviderIONet, UpstreamID: "zai-org/GLM-5",
			Price: Pricing{InputUSDPer1M: 0.94, OutputUSDPer1M: 3.008, CacheReadMultiplier: 0.50}},
	},
	"z-ai/glm-5.1": {
		{Provider: providers.ProviderIONet, UpstreamID: "zai-org/GLM-5.1",
			ContextWindow: 202_750,
			Price:         Pricing{InputUSDPer1M: 1.34428, OutputUSDPer1M: 4.22488, CacheReadMultiplier: 0.50}},
	},
	"z-ai/glm-5.2": {
		{Provider: providers.ProviderIONet, UpstreamID: "zai-org/GLM-5.2",
			ContextWindow: 262_144,
			Price:         Pricing{InputUSDPer1M: 1.2614, OutputUSDPer1M: 5.32, CacheReadMultiplier: 0.50}},
	},
	"z-ai/glm-5.3": {
		{Provider: providers.ProviderIONet, UpstreamID: "zai-org/GLM-5.3",
			ContextWindow: 262_144,
			Price:         Pricing{InputUSDPer1M: 1.796, OutputUSDPer1M: 5.816, CacheReadMultiplier: 0.50}},
	},
	"z-ai/glm-5.3-flash": {
		{Provider: providers.ProviderIONet, UpstreamID: "zai-org/GLM-5.3-Flash",
			ContextWindow: 262_144,
			Price:         Pricing{InputUSDPer1M: 0.15, OutputUSDPer1M: 0.88, CacheReadMultiplier: 0.50}},
	},
}

func withIONetBindings(models []Model) []Model {
	return withProviderBindings(models, ionetBindings)
}
