package catalog

import "weave-os/router/internal/providers"

var SpendReportingModels = []Model{
	{ID: "gpt-5.6", Source: SourceClosedSource, ContextWindow: 1_050_000, Providers: []ProviderBinding{
		{Provider: providers.ProviderOpenAI, Price: Pricing{InputUSDPer1M: 5.00, OutputUSDPer1M: 30.00, CacheReadMultiplier: 0.10}},
	}},
	{ID: "gpt-image-2", Source: SourceClosedSource, ContextWindow: 128_000, Providers: []ProviderBinding{
		{Provider: providers.ProviderOpenAI, Price: Pricing{InputUSDPer1M: 5.00, OutputUSDPer1M: 10.00, CacheReadMultiplier: 0.25}},
	}},
}
