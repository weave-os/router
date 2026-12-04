package catalog

import "weave-os/router/internal/providers"

var SpendReportingModels = []Model{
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
	"claude-opus-4":             "claude-opus-4-0",
	"claude-sonnet-4":           "claude-sonnet-4-5",
	"claude-sonnet-4-0":         "claude-sonnet-4-5",
	"claude-sonnet-4-7":         "claude-sonnet-4-6",
	"claude-haiku-4-6":          "claude-haiku-4-5",
	"cursor:gpt-5":              "gpt-5",
	"cursor:claude-sonnet-4-7":  "claude-sonnet-4-6",
	"gpt-4-0613":                "gpt-4",
	"gpt-3.5-turbo-0125":        "gpt-3.5-turbo",
	"gpt-3.5-turbo-1106":        "gpt-3.5-turbo",
	"gpt-4o-transcribe":         "gpt-4o",
	"gpt-4o-transcribe-diarize": "gpt-4o",
	"gpt-4o-search-preview":     "gpt-4o",
}
