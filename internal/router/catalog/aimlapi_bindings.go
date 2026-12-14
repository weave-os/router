package catalog

import "weave-os/router/internal/providers"

var aimlapiBindings = map[string][]ProviderBinding{
	"deepseek/deepseek-v4-flash": {
		{Provider: providers.ProviderAIMLAPI, ContextWindow: 1_000_000, Price: Pricing{InputUSDPer1M: 0.150, OutputUSDPer1M: 0.600, CacheReadMultiplier: 0.003 / 0.150}},
	},
	"deepseek/deepseek-v4-pro": {
		{Provider: providers.ProviderAIMLAPI, ContextWindow: 1_000_000, Price: Pricing{InputUSDPer1M: 0.660, OutputUSDPer1M: 1.980, CacheReadMultiplier: 0.022 / 0.660}},
	},
	"minimax/minimax-m3.1-flash": {
		{Provider: providers.ProviderAIMLAPI, Price: Pricing{InputUSDPer1M: 0.150, OutputUSDPer1M: 0.600, CacheReadMultiplier: 0.015 / 0.150}},
	},
	"z-ai/glm-5.3-flash": {
		{Provider: providers.ProviderAIMLAPI, Price: Pricing{InputUSDPer1M: 0.120, OutputUSDPer1M: 0.400, CacheReadMultiplier: 0.024 / 0.120}},
	},
	"mistralai/mistral-small-2603": {
		{Provider: providers.ProviderAIMLAPI, Price: Pricing{InputUSDPer1M: 0.198375, OutputUSDPer1M: 0.7935, CacheReadMultiplier: 0.01587 / 0.198375}},
	},
}

func withAIMLAPIBindings(models []Model) []Model {
	return withOverlayBindingsBeforeOverflow(models, aimlapiBindings)
}
