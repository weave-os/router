package catalog

import (
	"slices"

	"weave-os/router/internal/providers"
)

var concentrateBindings = map[string][]ProviderBinding{
	"claude-haiku-4-5": {
		{Provider: providers.ProviderConcentrateAnthropic, UpstreamID: "claude-haiku-4-5", Price: Pricing{InputUSDPer1M: 1.00, OutputUSDPer1M: 5.00, CacheReadMultiplier: 0.10}},
		{Provider: providers.ProviderConcentrate, UpstreamID: "claude-haiku-4-5", Price: Pricing{InputUSDPer1M: 1.00, OutputUSDPer1M: 5.00, CacheReadMultiplier: 0.10}},
	},
	"claude-haiku-5-5": {
		{Provider: providers.ProviderConcentrateAnthropic, UpstreamID: "claude-haiku-5-5", Price: Pricing{
			InputUSDPer1M: 0.10, OutputUSDPer1M: 0.50, CacheReadMultiplier: 0.10,
			LongContext: &LongContextPricing{ThresholdTokens: 100_000, InputUSDPer1M: 0.50, OutputUSDPer1M: 2.50, CacheWriteMultiplier: 1.25, CacheReadMultiplier: 0.10},
		}},
		{Provider: providers.ProviderConcentrate, UpstreamID: "claude-haiku-5-5", Price: Pricing{
			InputUSDPer1M: 0.10, OutputUSDPer1M: 0.50, CacheReadMultiplier: 0.10,
			LongContext: &LongContextPricing{ThresholdTokens: 100_000, InputUSDPer1M: 0.50, OutputUSDPer1M: 2.50, CacheWriteMultiplier: 1.25, CacheReadMultiplier: 0.10},
		}},
	},
	"claude-sonnet-4-5": {
		{Provider: providers.ProviderConcentrateAnthropic, UpstreamID: "claude-sonnet-4-5", Price: Pricing{InputUSDPer1M: 3.00, OutputUSDPer1M: 15.00, CacheReadMultiplier: 0.10}},
		{Provider: providers.ProviderConcentrate, UpstreamID: "claude-sonnet-4-5", Price: Pricing{InputUSDPer1M: 3.00, OutputUSDPer1M: 15.00, CacheReadMultiplier: 0.10}},
	},
	"claude-sonnet-4-6": {
		{Provider: providers.ProviderConcentrateAnthropic, UpstreamID: "claude-sonnet-4-6", Price: Pricing{InputUSDPer1M: 3.00, OutputUSDPer1M: 15.00, CacheReadMultiplier: 0.10}},
		{Provider: providers.ProviderConcentrate, UpstreamID: "claude-sonnet-4-6", Price: Pricing{InputUSDPer1M: 3.00, OutputUSDPer1M: 15.00, CacheReadMultiplier: 0.10}},
	},
	"claude-sonnet-5": {
		{Provider: providers.ProviderConcentrateAnthropic, UpstreamID: "claude-sonnet-5", Price: Pricing{InputUSDPer1M: 2.00, OutputUSDPer1M: 10.00, CacheReadMultiplier: 0.10}},
		{Provider: providers.ProviderConcentrate, UpstreamID: "claude-sonnet-5", Price: Pricing{InputUSDPer1M: 2.00, OutputUSDPer1M: 10.00, CacheReadMultiplier: 0.10}},
	},
	"claude-sonnet-5-5": {
		{Provider: providers.ProviderConcentrateAnthropic, UpstreamID: "claude-sonnet-5-5", Price: Pricing{InputUSDPer1M: 2.00, OutputUSDPer1M: 10.00, CacheReadMultiplier: 0.05}},
		{Provider: providers.ProviderConcentrate, UpstreamID: "claude-sonnet-5-5", Price: Pricing{InputUSDPer1M: 2.00, OutputUSDPer1M: 10.00, CacheReadMultiplier: 0.05}},
	},
	"claude-opus-4-1": {
		{Provider: providers.ProviderConcentrateAnthropic, UpstreamID: "claude-opus-4-1", Price: Pricing{InputUSDPer1M: 15.00, OutputUSDPer1M: 75.00, CacheReadMultiplier: 0.10}},
		{Provider: providers.ProviderConcentrate, UpstreamID: "claude-opus-4-1", Price: Pricing{InputUSDPer1M: 15.00, OutputUSDPer1M: 75.00, CacheReadMultiplier: 0.10}},
	},
	"claude-opus-4-5": {
		{Provider: providers.ProviderConcentrateAnthropic, UpstreamID: "claude-opus-4-5", Price: Pricing{InputUSDPer1M: 5.00, OutputUSDPer1M: 25.00, CacheReadMultiplier: 0.10}},
		{Provider: providers.ProviderConcentrate, UpstreamID: "claude-opus-4-5", Price: Pricing{InputUSDPer1M: 5.00, OutputUSDPer1M: 25.00, CacheReadMultiplier: 0.10}},
	},
	"claude-opus-4-6": {
		{Provider: providers.ProviderConcentrateAnthropic, UpstreamID: "claude-opus-4-6", Price: Pricing{InputUSDPer1M: 5.00, OutputUSDPer1M: 25.00, CacheReadMultiplier: 0.10}},
		{Provider: providers.ProviderConcentrate, UpstreamID: "claude-opus-4-6", Price: Pricing{InputUSDPer1M: 5.00, OutputUSDPer1M: 25.00, CacheReadMultiplier: 0.10}},
	},
	"claude-opus-4-7": {
		{Provider: providers.ProviderConcentrateAnthropic, UpstreamID: "claude-opus-4-7", Price: Pricing{InputUSDPer1M: 5.00, OutputUSDPer1M: 25.00, CacheReadMultiplier: 0.10}},
		{Provider: providers.ProviderConcentrate, UpstreamID: "claude-opus-4-7", Price: Pricing{InputUSDPer1M: 5.00, OutputUSDPer1M: 25.00, CacheReadMultiplier: 0.10}},
	},
	"claude-opus-4-8": {
		{Provider: providers.ProviderConcentrateAnthropic, UpstreamID: "claude-opus-4-8", Price: Pricing{InputUSDPer1M: 5.00, OutputUSDPer1M: 25.00, CacheReadMultiplier: 0.10}},
		{Provider: providers.ProviderConcentrate, UpstreamID: "claude-opus-4-8", Price: Pricing{InputUSDPer1M: 5.00, OutputUSDPer1M: 25.00, CacheReadMultiplier: 0.10}},
	},
	"claude-opus-5": {
		{Provider: providers.ProviderConcentrateAnthropic, UpstreamID: "claude-opus-5", Price: Pricing{InputUSDPer1M: 5.00, OutputUSDPer1M: 25.00, CacheReadMultiplier: 0.10}},
		{Provider: providers.ProviderConcentrate, UpstreamID: "claude-opus-5", Price: Pricing{InputUSDPer1M: 5.00, OutputUSDPer1M: 25.00, CacheReadMultiplier: 0.10}},
	},
	"claude-opus-5-5": {
		{Provider: providers.ProviderConcentrateAnthropic, UpstreamID: "claude-opus-5-5", Price: Pricing{InputUSDPer1M: 4.00, OutputUSDPer1M: 20.00, CacheReadMultiplier: 0.05}},
		{Provider: providers.ProviderConcentrate, UpstreamID: "claude-opus-5-5", Price: Pricing{InputUSDPer1M: 4.00, OutputUSDPer1M: 20.00, CacheReadMultiplier: 0.05}},
	},
	"claude-fable-5": {
		{Provider: providers.ProviderConcentrateAnthropic, UpstreamID: "claude-fable-5", Price: Pricing{InputUSDPer1M: 10.00, OutputUSDPer1M: 50.00, CacheReadMultiplier: 0.10}},
		{Provider: providers.ProviderConcentrate, UpstreamID: "claude-fable-5", Price: Pricing{InputUSDPer1M: 10.00, OutputUSDPer1M: 50.00, CacheReadMultiplier: 0.10}},
	},
	"claude-fable-5-2": {
		{Provider: providers.ProviderConcentrateAnthropic, UpstreamID: "claude-fable-5-2", Price: Pricing{InputUSDPer1M: 8.00, OutputUSDPer1M: 40.00, CacheReadMultiplier: 0.20 / 8.00}},
		{Provider: providers.ProviderConcentrate, UpstreamID: "claude-fable-5-2", Price: Pricing{InputUSDPer1M: 8.00, OutputUSDPer1M: 40.00, CacheReadMultiplier: 0.20 / 8.00}},
	},
	"gpt-4.1-mini": {
		{Provider: providers.ProviderConcentrate, UpstreamID: "gpt-4.1-mini", Price: Pricing{InputUSDPer1M: 0.40, OutputUSDPer1M: 1.60, CacheReadMultiplier: 0.25}},
	},
	"gpt-4.1": {
		{Provider: providers.ProviderConcentrate, UpstreamID: "gpt-4.1", Price: Pricing{InputUSDPer1M: 2.00, OutputUSDPer1M: 8.00, CacheReadMultiplier: 0.25}},
	},
	"gpt-4o-mini": {
		{Provider: providers.ProviderConcentrate, UpstreamID: "gpt-4o-mini", Price: Pricing{InputUSDPer1M: 0.15, OutputUSDPer1M: 0.60, CacheReadMultiplier: 0.50}},
	},
	"gpt-4o": {
		{Provider: providers.ProviderConcentrate, UpstreamID: "gpt-4o", Price: Pricing{InputUSDPer1M: 2.50, OutputUSDPer1M: 10.00, CacheReadMultiplier: 0.50}},
	},
	"gpt-5-nano": {
		{Provider: providers.ProviderConcentrate, UpstreamID: "gpt-5-nano", Price: Pricing{InputUSDPer1M: 0.05, OutputUSDPer1M: 0.40, CacheReadMultiplier: 0.10}},
	},
	"gpt-5-mini": {
		{Provider: providers.ProviderConcentrate, UpstreamID: "gpt-5-mini", Price: Pricing{InputUSDPer1M: 0.25, OutputUSDPer1M: 2.00, CacheReadMultiplier: 0.10}},
	},
	"gpt-5": {
		{Provider: providers.ProviderConcentrate, UpstreamID: "gpt-5", Price: Pricing{InputUSDPer1M: 1.25, OutputUSDPer1M: 10.00, CacheReadMultiplier: 0.10}},
	},
	"gpt-5.4-nano": {
		{Provider: providers.ProviderConcentrate, UpstreamID: "gpt-5.4-nano", Price: Pricing{InputUSDPer1M: 0.20, OutputUSDPer1M: 1.25, CacheReadMultiplier: 0.10}},
	},
	"gpt-5.4-mini": {
		{Provider: providers.ProviderConcentrate, UpstreamID: "gpt-5.4-mini", Price: Pricing{InputUSDPer1M: 0.75, OutputUSDPer1M: 4.50, CacheReadMultiplier: 0.10}},
	},
	"gpt-5.4": {
		{Provider: providers.ProviderConcentrate, UpstreamID: "gpt-5.4", Price: Pricing{InputUSDPer1M: 2.50, OutputUSDPer1M: 15.00, CacheReadMultiplier: 0.10}},
	},
	"gpt-5.4-pro": {
		{Provider: providers.ProviderConcentrate, UpstreamID: "gpt-5.4-pro", Price: Pricing{InputUSDPer1M: 30.00, OutputUSDPer1M: 180.00, CacheReadMultiplier: 1.0}},
	},
	"gpt-5.5": {
		{Provider: providers.ProviderConcentrate, UpstreamID: "gpt-5.5", Price: Pricing{InputUSDPer1M: 5.00, OutputUSDPer1M: 30.00, CacheReadMultiplier: 0.10}},
	},
	"gpt-5.6-luna": {
		{Provider: providers.ProviderConcentrate, UpstreamID: "gpt-5.6-luna", Price: Pricing{InputUSDPer1M: 0.20, OutputUSDPer1M: 1.20, CacheReadMultiplier: 0.10}},
	},
	"gpt-5.6-terra": {
		{Provider: providers.ProviderConcentrate, UpstreamID: "gpt-5.6-terra", Price: Pricing{InputUSDPer1M: 2.00, OutputUSDPer1M: 12.00, CacheReadMultiplier: 0.10}},
	},
	"gpt-5.6-sol": {
		{Provider: providers.ProviderConcentrate, UpstreamID: "gpt-5.6-sol", Price: Pricing{InputUSDPer1M: 5.00, OutputUSDPer1M: 30.00, CacheReadMultiplier: 0.10}},
	},
	"gpt-6-luna": {
		{Provider: providers.ProviderConcentrate, UpstreamID: "gpt-6-luna", Price: Pricing{
			InputUSDPer1M: 0.10, OutputUSDPer1M: 0.50, CacheWriteMultiplier: 1.25, CacheReadMultiplier: 0.10,
			LongContext: &LongContextPricing{ThresholdTokens: 272_000, InputUSDPer1M: 0.20, OutputUSDPer1M: 0.75, CacheWriteMultiplier: 1.25, CacheReadMultiplier: 0.10},
		}},
	},
	"gpt-6-sol": {
		{Provider: providers.ProviderConcentrate, UpstreamID: "gpt-6-sol", Price: Pricing{
			InputUSDPer1M: 2.00, OutputUSDPer1M: 10.00, CacheWriteMultiplier: 1.25, CacheReadMultiplier: 0.10,
			LongContext: &LongContextPricing{ThresholdTokens: 272_000, InputUSDPer1M: 4.00, OutputUSDPer1M: 15.00, CacheWriteMultiplier: 1.25, CacheReadMultiplier: 0.10},
		}},
	},
	"gpt-6-astra": {
		{Provider: providers.ProviderConcentrate, UpstreamID: "gpt-6-astra", Price: Pricing{
			InputUSDPer1M: 10.00, OutputUSDPer1M: 50.00, CacheWriteMultiplier: 1.25, CacheReadMultiplier: 0.10,
			LongContext: &LongContextPricing{ThresholdTokens: 272_000, InputUSDPer1M: 20.00, OutputUSDPer1M: 75.00, CacheWriteMultiplier: 1.25, CacheReadMultiplier: 0.10},
		}},
	},
	"gpt-6.1-terra": {
		{Provider: providers.ProviderConcentrate, UpstreamID: "gpt-6.1-terra", Price: Pricing{
			InputUSDPer1M: 1.00, OutputUSDPer1M: 5.00, CacheWriteMultiplier: 1.25, CacheReadMultiplier: 0.05,
			LongContext: &LongContextPricing{ThresholdTokens: 272_000, InputUSDPer1M: 2.00, OutputUSDPer1M: 7.50, CacheWriteMultiplier: 1.25, CacheReadMultiplier: 0.05},
		}},
	},
	"gpt-6.1-sol": {
		{Provider: providers.ProviderConcentrate, UpstreamID: "gpt-6.1-sol", Price: Pricing{
			InputUSDPer1M: 2.00, OutputUSDPer1M: 10.00, CacheWriteMultiplier: 1.25, CacheReadMultiplier: 0.05,
			LongContext: &LongContextPricing{ThresholdTokens: 272_000, InputUSDPer1M: 4.00, OutputUSDPer1M: 15.00, CacheWriteMultiplier: 1.25, CacheReadMultiplier: 0.05},
		}},
	},
	"gpt-6.2-sol": {
		{Provider: providers.ProviderConcentrate, UpstreamID: "gpt-6.2-sol", Price: Pricing{
			InputUSDPer1M: 2.00, OutputUSDPer1M: 10.00, CacheWriteMultiplier: 1.25, CacheReadMultiplier: 0.05,
			LongContext: &LongContextPricing{ThresholdTokens: 272_000, InputUSDPer1M: 4.00, OutputUSDPer1M: 15.00, CacheWriteMultiplier: 1.25, CacheReadMultiplier: 0.05},
		}},
	},
	"gpt-6.2-astra": {
		{Provider: providers.ProviderConcentrate, UpstreamID: "gpt-6.2-astra", Price: Pricing{
			InputUSDPer1M: 8.00, OutputUSDPer1M: 40.00, CacheWriteMultiplier: 1.25, CacheReadMultiplier: 0.05,
			LongContext: &LongContextPricing{ThresholdTokens: 272_000, InputUSDPer1M: 16.00, OutputUSDPer1M: 60.00, CacheWriteMultiplier: 1.25, CacheReadMultiplier: 0.05},
		}},
	},
	"gpt-6.3-astra": {
		{Provider: providers.ProviderConcentrate, UpstreamID: "gpt-6.3-astra", Price: Pricing{
			InputUSDPer1M: 8.00, OutputUSDPer1M: 40.00, CacheWriteMultiplier: 1.25, CacheReadMultiplier: 0.05,
			LongContext: &LongContextPricing{ThresholdTokens: 272_000, InputUSDPer1M: 16.00, OutputUSDPer1M: 60.00, CacheWriteMultiplier: 1.25, CacheReadMultiplier: 0.05},
		}},
	},
	"grok-4.5": {
		{Provider: providers.ProviderConcentrate, UpstreamID: "grok-4.5", Price: Pricing{InputUSDPer1M: 2.00, OutputUSDPer1M: 6.00, CacheReadMultiplier: 0.15}},
	},
	"grok-4.6": {
		{Provider: providers.ProviderConcentrate, UpstreamID: "grok-4.6", Price: Pricing{InputUSDPer1M: 2.00, OutputUSDPer1M: 6.00, CacheReadMultiplier: 0.25}},
	},
	"grok-4.7": {
		{Provider: providers.ProviderConcentrate, UpstreamID: "grok-4.7", Price: Pricing{InputUSDPer1M: 2.00, OutputUSDPer1M: 6.00, CacheReadMultiplier: 0.25}},
	},
	"muse-spark-1.3": {
		{Provider: providers.ProviderConcentrate, UpstreamID: "muse-spark-1.3", Price: Pricing{InputUSDPer1M: 1.25, OutputUSDPer1M: 4.25, CacheReadMultiplier: 0.12}},
	},
	ModelMuseEmber: {
		{Provider: providers.ProviderConcentrate, UpstreamID: "muse-ember", Price: Pricing{InputUSDPer1M: 0.10, OutputUSDPer1M: 0.50, CacheReadMultiplier: 0.04}},
	},
	ModelMuseWonder: {
		{Provider: providers.ProviderConcentrate, UpstreamID: "muse-wonder", Price: Pricing{InputUSDPer1M: 4.00, OutputUSDPer1M: 20.00, CacheReadMultiplier: 0.05}},
	},
	ModelMuseSparkOpen: {
		{Provider: providers.ProviderConcentrate, UpstreamID: "muse-spark-open", Price: Pricing{InputUSDPer1M: 1.25, OutputUSDPer1M: 4.25, CacheReadMultiplier: 0.12}},
	},
	"gemini-2.5-flash-lite": {
		{Provider: providers.ProviderConcentrate, UpstreamID: "gemini-2.5-flash-lite", Price: Pricing{InputUSDPer1M: 0.10, OutputUSDPer1M: 0.40, CacheReadMultiplier: 0.10}},
	},
	"gemini-2.5-flash": {
		{Provider: providers.ProviderConcentrate, UpstreamID: "gemini-2.5-flash", Price: Pricing{InputUSDPer1M: 0.30, OutputUSDPer1M: 2.50, CacheReadMultiplier: 0.10}},
	},
	"gemini-2.5-pro": {
		{Provider: providers.ProviderConcentrate, UpstreamID: "gemini-2.5-pro", Price: Pricing{InputUSDPer1M: 1.25, OutputUSDPer1M: 10.00, CacheReadMultiplier: 0.10}},
	},
	"gemini-4-hydrogen": {
		{Provider: providers.ProviderConcentrate, UpstreamID: "gemini-4-hydrogen", ForceModelOnly: true, Price: Pricing{InputUSDPer1M: 1.50, OutputUSDPer1M: 7.50, CacheReadMultiplier: 0.05}},
	},
	"gemini-4-neon": {
		{Provider: providers.ProviderConcentrate, UpstreamID: "gemini-4-neon", ForceModelOnly: true, Price: Pricing{InputUSDPer1M: 3.00, OutputUSDPer1M: 15.00, CacheReadMultiplier: 0.05}},
	},
	"gemini-4-carbon": {
		{Provider: providers.ProviderConcentrate, UpstreamID: "gemini-4-carbon", ForceModelOnly: true, Price: Pricing{InputUSDPer1M: 4.00, OutputUSDPer1M: 20.00, CacheReadMultiplier: 0.05}},
	},
	"gemini-4-argon": {
		{Provider: providers.ProviderConcentrate, UpstreamID: "gemini-4-argon", ForceModelOnly: true, Price: Pricing{InputUSDPer1M: 4.00, OutputUSDPer1M: 20.00, CacheReadMultiplier: 0.05}},
	},
	"google/gemma-4-26b-a4b-it": {
		{Provider: providers.ProviderConcentrate, UpstreamID: "gemma-4-26b", MaxOutputTokens: 16_384, Price: Pricing{InputUSDPer1M: 0.10, OutputUSDPer1M: 0.30}},
	},
	"qwen/qwen3-235b-a22b-2507": {
		{Provider: providers.ProviderConcentrate, UpstreamID: "qwen3-235b-a22b-instruct", Price: Pricing{InputUSDPer1M: 0.09, OutputUSDPer1M: 0.55}},
	},
	"qwen/qwen3-coder-next": {
		{Provider: providers.ProviderConcentrate, UpstreamID: "qwen3-coder-next", Price: Pricing{InputUSDPer1M: 0.50, OutputUSDPer1M: 1.20}},
	},
	"qwen/qwen3-next-80b-a3b-instruct": {
		{Provider: providers.ProviderConcentrate, UpstreamID: "qwen3-next-80b-a3b", Price: Pricing{InputUSDPer1M: 0.14, OutputUSDPer1M: 1.20}},
	},
	"deepseek/deepseek-v4-flash": {
		{Provider: providers.ProviderConcentrate, UpstreamID: "deepseek-v4-flash-0731", Price: Pricing{InputUSDPer1M: 0.44, OutputUSDPer1M: 1.32, CacheReadMultiplier: 0.028 / 0.44}},
	},
	"deepseek/deepseek-v4.1-flash": {
		{Provider: providers.ProviderConcentrate, UpstreamID: "deepseek-v4-1-flash", Price: Pricing{InputUSDPer1M: 0.375, OutputUSDPer1M: 1.50, CacheReadMultiplier: 0.008 / 0.375}},
	},
	"deepseek/deepseek-v4.1-flash-1017": {
		{Provider: providers.ProviderConcentrate, UpstreamID: "deepseek-v4-1-flash-1017", Price: Pricing{InputUSDPer1M: 0.30, OutputUSDPer1M: 1.20, CacheReadMultiplier: 0.006 / 0.30}},
	},
	"inclusionai/ling-3.2-flash": {
		{Provider: providers.ProviderConcentrate, UpstreamID: "ling-3.2-flash", Price: Pricing{InputUSDPer1M: 0.30, OutputUSDPer1M: 0.90, CacheReadMultiplier: 0.20}},
	},
	ModelMiMoV26Flash: {
		{Provider: providers.ProviderConcentrate, UpstreamID: "mimo-v2.6-flash", Price: Pricing{InputUSDPer1M: 0.14, OutputUSDPer1M: 0.28, CacheReadMultiplier: 0.02}},
	},
	ModelMiMoV26Pro: {
		{Provider: providers.ProviderConcentrate, UpstreamID: "mimo-v2.6-pro", Price: Pricing{InputUSDPer1M: 0.435, OutputUSDPer1M: 0.87, CacheReadMultiplier: 0.0036 / 0.435}},
	},
	"deepseek/deepseek-v4-pro": {
		{Provider: providers.ProviderConcentrate, UpstreamID: "deepseek-v4-pro", Price: Pricing{InputUSDPer1M: 1.65, OutputUSDPer1M: 3.301, CacheReadMultiplier: 0.138 / 1.65}},
	},
	"deepseek/deepseek-v4-pro-0813": {
		{Provider: providers.ProviderConcentrate, UpstreamID: "deepseek-v4-pro-0813", Price: Pricing{InputUSDPer1M: 1.32, OutputUSDPer1M: 3.96}},
	},
	"moonshotai/kimi-k2.5": {
		{Provider: providers.ProviderConcentrate, UpstreamID: "kimi-k2-5", Price: Pricing{InputUSDPer1M: 0.60, OutputUSDPer1M: 3.00, CacheReadMultiplier: 0.10 / 0.60}},
	},
	"moonshotai/kimi-k2.6": {
		{Provider: providers.ProviderConcentrate, UpstreamID: "kimi-k2-6", Price: Pricing{InputUSDPer1M: 0.95, OutputUSDPer1M: 4.00}},
	},
	"moonshotai/kimi-k2.7": {
		{Provider: providers.ProviderConcentrate, UpstreamID: "kimi-k2-7-code", Price: Pricing{InputUSDPer1M: 0.95, OutputUSDPer1M: 4.00, CacheReadMultiplier: 0.20}},
	},
	"moonshotai/kimi-k3": {
		{Provider: providers.ProviderConcentrate, UpstreamID: "kimi-k3", Price: Pricing{InputUSDPer1M: 3.00, OutputUSDPer1M: 15.00, CacheReadMultiplier: 0.10}},
	},
	"moonshotai/kimi-k3.1": {
		{Provider: providers.ProviderConcentrate, UpstreamID: "kimi-k3-1-pro", Price: Pricing{InputUSDPer1M: 2.00, OutputUSDPer1M: 10.00, CacheReadMultiplier: 0.10}},
	},
	"qwen/qwen3.6-35b-a3b": {
		{Provider: providers.ProviderConcentrate, UpstreamID: "qwen3.6-35b", Price: Pricing{InputUSDPer1M: 0.248, OutputUSDPer1M: 1.485}},
	},
	"minimax/minimax-m3.1-flash": {
		{Provider: providers.ProviderConcentrate, UpstreamID: "minimax-m3-1-flash", Price: Pricing{InputUSDPer1M: 0.15, OutputUSDPer1M: 0.60, CacheReadMultiplier: 0.10}},
	},
	"minimax/minimax-m3": {
		{Provider: providers.ProviderConcentrate, UpstreamID: "minimax-m3", Price: Pricing{InputUSDPer1M: 0.30, OutputUSDPer1M: 1.20, CacheReadMultiplier: 0.20}},
	},
	"z-ai/glm-5": {
		{Provider: providers.ProviderConcentrate, UpstreamID: "glm-5", Price: Pricing{InputUSDPer1M: 1.00, OutputUSDPer1M: 3.20, CacheReadMultiplier: 0.20}},
	},
	"z-ai/glm-5.1": {
		{Provider: providers.ProviderConcentrate, UpstreamID: "glm-5.1", Price: Pricing{InputUSDPer1M: 1.40, OutputUSDPer1M: 4.40, CacheReadMultiplier: 0.26 / 1.40}},
	},
	"z-ai/glm-5.2": {
		{Provider: providers.ProviderConcentrate, UpstreamID: "glm-5.2", Price: Pricing{InputUSDPer1M: 1.40, OutputUSDPer1M: 4.40, CacheReadMultiplier: 0.10}},
	},
	"z-ai/glm-5.3": {
		{Provider: providers.ProviderConcentrate, UpstreamID: "glm-5.3", Price: Pricing{InputUSDPer1M: 1.75, OutputUSDPer1M: 5.50, CacheReadMultiplier: 0.325 / 1.75}},
	},
	"z-ai/glm-5.3-flash": {
		{Provider: providers.ProviderConcentrate, UpstreamID: "glm-5.3-flash", Price: Pricing{InputUSDPer1M: 0.45, OutputUSDPer1M: 1.50, CacheReadMultiplier: 0.20}},
	},
	"qwen/qwen3-30b-a3b-instruct-2507": {
		{Provider: providers.ProviderConcentrate, UpstreamID: "qwen3-30b-a3b-instruct", Price: Pricing{InputUSDPer1M: 0.10, OutputUSDPer1M: 0.30}},
	},
	"qwen/qwen3-coder": {
		{Provider: providers.ProviderConcentrate, UpstreamID: "qwen3-coder-480b-a35b", Price: Pricing{InputUSDPer1M: 0.30, OutputUSDPer1M: 1.00, CacheReadMultiplier: 0.10 / 0.30}},
	},
	"qwen/qwen3.7-plus": {
		{Provider: providers.ProviderConcentrate, UpstreamID: "qwen3.7-plus", Price: Pricing{InputUSDPer1M: 0.276, OutputUSDPer1M: 1.101, CacheReadMultiplier: 0.056 / 0.276}},
	},
	"qwen/qwen3.8-max": {
		{Provider: providers.ProviderConcentrate, UpstreamID: "qwen3.8-max", Price: Pricing{InputUSDPer1M: 2.00, OutputUSDPer1M: 6.00, CacheReadMultiplier: 0.25 / 2.00}},
	},
	"qwen/qwen3.8-flash": {
		{Provider: providers.ProviderConcentrate, UpstreamID: "qwen3.8-flash", Price: Pricing{InputUSDPer1M: 0.113, OutputUSDPer1M: 0.382, CacheReadMultiplier: 0.014 / 0.113}},
	},
}

func withConcentrateBindings(models []Model) []Model {
	for i := range models {
		extra := concentrateBindings[models[i].ID]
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
