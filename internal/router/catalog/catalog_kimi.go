package catalog

import "weave-os/router/internal/providers"

var kimiK25Bindings = []ProviderBinding{
	{Provider: providers.ProviderBedrock, UpstreamID: "moonshotai.kimi-k2.5",
		Price: Pricing{InputUSDPer1M: 0.600, OutputUSDPer1M: 3.000}},
	{Provider: providers.ProviderOpenRouter, Price: Pricing{InputUSDPer1M: 0.440, OutputUSDPer1M: 2.000}},
	{Provider: providers.ProviderIONet, UpstreamID: "moonshotai/Kimi-K2.5",
		Price: Pricing{InputUSDPer1M: 0.5384, OutputUSDPer1M: 2.835, CacheReadMultiplier: 0.50}},
}
