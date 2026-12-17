package catalog

import (
	"weave-os/router/internal/router"
)

var outputTokenCaps = map[string]int{
	"claude-haiku-4-5": 64000,
	"claude-haiku-5-5": 128000,
	"gpt-4.1":          32768, "gpt-4.1-mini": 32768, "gpt-4.1-nano": 32768,
	"gpt-4o": 16384, "gpt-4o-mini": 16384,
	"gpt-4-turbo": 4096, "gpt-4": 8192,
	"gpt-5": 128000, "gpt-5-chat": 128000, "gpt-5-pro": 128000,
	"gpt-5-mini": 128000, "gpt-5-nano": 128000,
	"gpt-5.1": 128000, "gpt-5.2": 128000, "gpt-5.2-pro": 128000,
	"gpt-5.3": 128000, "gpt-5.4": 128000, "gpt-5.4-pro": 128000,
	"gpt-5.4-mini": 128000, "gpt-5.4-nano": 128000,
	"gpt-5.5": 128000, "gpt-5.5-pro": 128000, "gpt-5.5-mini": 128000,
	"gpt-5.5-nano": 128000,
	"gpt-5.6-sol":  128000, "gpt-5.6-sol-pro": 128000,
	"gpt-5.6-terra": 128000, "gpt-5.6-luna": 128000, "gpt-5.6-luna-pro": 128000,
	"gpt-6-astra": 128000, "gpt-6-sol": 128000, "gpt-6.1-sol": 128000, "gpt-6.1-terra": 128000,
	"gpt-6-luna": 128000, "gpt-6.2-sol": 128000, "gpt-6.2-astra": 128000, "gpt-6.3-astra": 128000,
	"grok-4.5": 131072, "grok-4.6": 131072, "grok-4.7": 131072,
	"muse-spark-1.3": 131072,
	"muse-ember-1.0": 131072, "muse-wonder-1.0": 131072,
	"o1": 100000, "o1-pro": 100000, "o1-mini": 65536,
	"o3": 100000, "o3-pro": 100000, "o3-mini": 100000,
	"o4-mini":              100000,
	"gemini-3-pro-preview": 65536, "gemini-3.1-pro-preview": 65536,
	"gemini-3-flash-preview": 65536, "gemini-3.1-flash-lite-preview": 65536,
	"gemini-3.1-flash-live-preview": 65536,
	"gemini-3.5-flash-lite":         65536, "gemini-3.6-flash": 65536,
	"gemini-3.7-flash": 65536, "gemini-3.8-flash": 65536,
	router.ModelGemini4Argon: 32768, router.ModelGemini4Neon: 65536, router.ModelGemini4Carbon: 32768, router.ModelGemini4Hydrogen: 65536,
	"gemini-2.5-pro": 65536, "gemini-2.5-flash": 65536,
	"gemini-2.5-flash-lite": 65536,
	"gemini-2.0-flash":      8192, "gemini-2.0-flash-lite": 8192,

	"moonshotai/kimi-k3":               131072,
	"moonshotai/kimi-k3.1":             131072,
	"qwen/qwen3.8-max":                 64000,
	"qwen/qwen3-coder-next":            16384,
	"qwen/qwen3-235b-a22b-2507":        16384,
	"qwen/qwen3-next-80b-a3b-instruct": 16384,
	"deepseek/deepseek-v4-flash":       131072,
	"deepseek/deepseek-v4.1-flash":     131072,
	"deepseek/deepseek-v4-pro":         131072,
	"deepseek/deepseek-v4-pro-0813":    131072,
	"minimax/minimax-m3.1-flash":       131072,
	ModelMuseSparkOpen:                 131072,
	"minimax/minimax-m3":               131072,
	"minimax/minimax-m2.7":             65536,
	"z-ai/glm-5":                       65536,
	"z-ai/glm-5.1":                     65536,
	"z-ai/glm-5.3":                     131072,
	"z-ai/glm-5.3-flash":               131072,
	"google/gemini-3.7-flash":          65536,
	"google/gemini-3.8-flash":          65536,
}

func OutputTokenCap(model string) int {
	modelID := router.StripDateSuffix(model)
	if m, ok := ByID(modelID); ok && m.MaxOutputTokens > 0 {
		return m.MaxOutputTokens
	}
	if tokenCap, ok := outputTokenCaps[model]; ok {
		return tokenCap
	}
	return outputTokenCaps[modelID]
}

func MappedOutputTokenCap(model string) (int, bool) {
	tokenCap, ok := outputTokenCaps[model]
	return tokenCap, ok
}

func WorstCasePricing() (inputPer1M, outputPer1M float64) {
	worstInput, worstOutput := 0.0, 0.0
	for _, m := range Models {
		for _, binding := range m.Providers {
			input, output := worstBindingRates(binding)
			worstInput = max(worstInput, input)
			worstOutput = max(worstOutput, output)
		}
	}
	return worstInput, worstOutput
}

func WorstCasePricingFor(model string) (inputPer1M, outputPer1M float64, ok bool) {
	m, found := ByID(model)
	if !found {
		return 0, 0, false
	}
	worstInput, worstOutput := 0.0, 0.0
	for _, binding := range m.Providers {
		input, output := worstBindingRates(binding)
		worstInput = max(worstInput, input)
		worstOutput = max(worstOutput, output)
	}
	if worstInput == 0 && worstOutput == 0 {
		return 0, 0, false
	}
	return worstInput, worstOutput, true
}

func worstBindingRates(binding ProviderBinding) (inputPer1M, outputPer1M float64) {
	inputPer1M, outputPer1M = worstRates(binding.Price)
	if fast, ok := binding.FastPricing(); ok {
		fastInput, fastOutput := worstRates(fast)
		inputPer1M = max(inputPer1M, fastInput)
		outputPer1M = max(outputPer1M, fastOutput)
	}
	return inputPer1M, outputPer1M
}

func worstRates(p Pricing) (inputPer1M, outputPer1M float64) {
	worstInput, worstOutput := p.InputUSDPer1M, p.OutputUSDPer1M
	for tier := p.LongContext; tier != nil; tier = tier.Above {
		worstInput = max(worstInput, tier.InputUSDPer1M)
		worstOutput = max(worstOutput, tier.OutputUSDPer1M)
	}
	geo := p.EffectiveUSInferenceGeoMultiplier()
	return worstInput * geo, worstOutput * geo
}
