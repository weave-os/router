package catalog

import "weave-os/router/internal/providers"

var ionetBindings = map[string][]ProviderBinding{
	"deepseek/deepseek-v4-pro": {
		{Provider: providers.ProviderIONet, UpstreamID: "deepseek-ai/DeepSeek-V4-Pro",
			Price: Pricing{InputUSDPer1M: 1.471732, OutputUSDPer1M: 2.90434, CacheReadMultiplier: 0.50}},
	},
	"deepseek/deepseek-v4-pro-0813": {
		{Provider: providers.ProviderIONet, UpstreamID: "deepseek-ai/DeepSeek-V4-Pro-0813",
			Price: Pricing{InputUSDPer1M: 1.248, OutputUSDPer1M: 4.252, CacheReadMultiplier: 0.50}},
	},
	"deepseek/deepseek-v4.1-flash": {
		{Provider: providers.ProviderIONet, UpstreamID: "deepseek-ai/DeepSeek-V4.1-Flash",
			ContextWindow: 1_048_320,
			Price:         Pricing{InputUSDPer1M: 0.367, OutputUSDPer1M: 1.498, CacheReadMultiplier: 0.50}},
	},
	"google/gemma-4-26b-a4b-it": {
		{Provider: providers.ProviderIONet, UpstreamID: "google/gemma-4-26b-a4b-it",
			ContextWindow: 262_142,
			Price:         Pricing{InputUSDPer1M: 0.08675, OutputUSDPer1M: 0.27025, CacheReadMultiplier: 0.50}},
	},
	"google/gemma-4-31b-it": {
		{Provider: providers.ProviderIONet, UpstreamID: "google/gemma-4-31b-it",
			Price: Pricing{InputUSDPer1M: 0.2261, OutputUSDPer1M: 0.4926, CacheReadMultiplier: 0.50}},
	},
	"minimax/minimax-m2.7": {
		{Provider: providers.ProviderIONet, UpstreamID: "MiniMaxAI/MiniMax-M2.7",
			Price: Pricing{InputUSDPer1M: 0.6, OutputUSDPer1M: 1.8, CacheReadMultiplier: 0.50}},
	},
	"moonshotai/kimi-k2.5": {
		{Provider: providers.ProviderIONet, UpstreamID: "moonshotai/Kimi-K2.5",
			Price: Pricing{InputUSDPer1M: 0.566667, OutputUSDPer1M: 2.833333, CacheReadMultiplier: 0.50}},
	},
	"moonshotai/kimi-k2.6": {
		{Provider: providers.ProviderIONet, UpstreamID: "moonshotai/Kimi-K2.6",
			ContextWindow: 262_142,
			Price:         Pricing{InputUSDPer1M: 0.724, OutputUSDPer1M: 3.564, CacheReadMultiplier: 0.50}},
	},
	"moonshotai/kimi-k2.7": {
		{Provider: providers.ProviderIONet, UpstreamID: "moonshotai/Kimi-K2.7-Code",
			Price: Pricing{InputUSDPer1M: 1.07, OutputUSDPer1M: 4.6, CacheReadMultiplier: 0.50}},
	},
	"moonshotai/kimi-k3": {
		{Provider: providers.ProviderIONet, UpstreamID: "moonshotai/Kimi-K3",
			Price: Pricing{InputUSDPer1M: 3.134, OutputUSDPer1M: 17.4, CacheReadMultiplier: 0.50}},
	},
	"moonshotai/kimi-k3.1": {
		{Provider: providers.ProviderIONet, UpstreamID: "moonshotai/Kimi-K3.1-Pro",
			Price: Pricing{InputUSDPer1M: 2.9802, OutputUSDPer1M: 14.7, CacheReadMultiplier: 0.50}},
	},
	"qwen/qwen3-next-80b-a3b-instruct": {
		{Provider: providers.ProviderIONet, UpstreamID: "Qwen/Qwen3-Next-80B-A3B-Instruct",
			Price: Pricing{InputUSDPer1M: 0.09925, OutputUSDPer1M: 1.1825, CacheReadMultiplier: 0.50}},
	},
	"qwen/qwen3.6-35b-a3b": {
		{Provider: providers.ProviderIONet, UpstreamID: "Qwen/Qwen3.6-35B-A3B",
			Price: Pricing{InputUSDPer1M: 0.124, OutputUSDPer1M: 0.998, CacheReadMultiplier: 0.50}},
	},
	"qwen/qwen3.8-27b": {
		{Provider: providers.ProviderIONet, UpstreamID: "Qwen/Qwen3.8-27B",
			ContextWindow: 65_536,
			Price:         Pricing{InputUSDPer1M: 0.39, OutputUSDPer1M: 1.98, CacheReadMultiplier: 0.50}},
	},
	ModelMiMoV26Flash: {
		{Provider: providers.ProviderIONet, UpstreamID: "XiaomiMiMo/MiMo-V2.6-Flash",
			ContextWindow: 1_048_320,
			Price:         Pricing{InputUSDPer1M: 0.1675, OutputUSDPer1M: 0.41, CacheReadMultiplier: 0.50}},
	},
	"z-ai/glm-5": {
		{Provider: providers.ProviderIONet, UpstreamID: "zai-org/GLM-5",
			Price: Pricing{InputUSDPer1M: 0.8125, OutputUSDPer1M: 2.4775, CacheReadMultiplier: 0.50}},
	},
	"z-ai/glm-5.2": {
		{Provider: providers.ProviderIONet, UpstreamID: "zai-org/GLM-5.2",
			ContextWindow: 262_144,
			Price:         Pricing{InputUSDPer1M: 1.524, OutputUSDPer1M: 4.884, CacheReadMultiplier: 0.50}},
	},
	"z-ai/glm-5.3": {
		{Provider: providers.ProviderIONet, UpstreamID: "zai-org/GLM-5.3",
			ContextWindow: 262_144,
			Price:         Pricing{InputUSDPer1M: 1.6618, OutputUSDPer1M: 5.2228, CacheReadMultiplier: 0.50}},
	},
	"z-ai/glm-5.3-flash": {
		{Provider: providers.ProviderIONet, UpstreamID: "zai-org/GLM-5.3-Flash",
			ContextWindow: 262_144,
			Price:         Pricing{InputUSDPer1M: 0.2625, OutputUSDPer1M: 0.871, CacheReadMultiplier: 0.50}},
	},
}

func withIONetBindings(models []Model) []Model {
	return withProviderBindings(models, ionetBindings)
}
