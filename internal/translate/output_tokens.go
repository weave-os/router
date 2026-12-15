package translate

import (
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/catalog"

	"github.com/tidwall/gjson"
)

var modelMaxOutputTokens = map[string]int{
	catalog.ModelIDClaudeHaiku45.String(): 64000,
	"claude-haiku-5-5":                    128000,
	"gpt-4.1":                             32768, "gpt-4.1-mini": 32768, "gpt-4.1-nano": 32768,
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
	"gpt-6-astra": 128000, "gpt-6-sol": 128000, "gpt-6.1-sol": 128000, "gpt-6.1-terra": 128000, "gpt-6-luna": 128000, "gpt-6.2-sol": 128000, "gpt-6.2-astra": 128000, "gpt-6.3-astra": 128000,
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
	catalog.ModelMuseSparkOpen:         131072,
	"minimax/minimax-m3":               131072,
	"minimax/minimax-m2.7":             65536,
	"z-ai/glm-5":                       65536,
	"z-ai/glm-5.1":                     65536,
	"z-ai/glm-5.3":                     131072,
	"z-ai/glm-5.3-flash":               131072,
	"google/gemini-3.7-flash":          65536,
	"google/gemini-3.8-flash":          65536,
}

const defaultMaxOutputTokenCap = 8192

const denseBytesPerToken = 3

func modelOutputTokenCap(model, provider string) int {
	modelID := router.StripDateSuffix(model)
	if tokenCap := catalog.MaxOutputTokensForBinding(modelID, provider); tokenCap > 0 {
		return tokenCap
	}
	if tokenCap, ok := modelMaxOutputTokens[model]; ok {
		return tokenCap
	}
	return modelMaxOutputTokens[modelID]
}

func modelOutputTokenLimit(model, provider string) int64 {
	if tokenCap := modelOutputTokenCap(model, provider); tokenCap > 0 {
		return int64(tokenCap)
	}
	return defaultMaxOutputTokenCap
}

func defaultOutputTokensForPrompt(opts EmitOptions, promptTokens int) int64 {
	return min(modelOutputTokenLimit(opts.TargetModel, opts.TargetProvider), contextOutputRoom(opts, promptTokens))
}

func anthropicOutputBudget(opts EmitOptions, body []byte, reasoning bool) int64 {
	imgBytes, imgCount := anthropicImageBytes(body)
	promptTokens := densePromptTokens(len(body), imgBytes, imgCount)
	room := contextOutputRoom(opts, promptTokens)
	if r := gjson.GetBytes(body, "max_tokens"); r.Exists() {
		return max(r.Int(), min(reasoningOutputFloor(r.Int(), reasoning), room))
	}
	return min(reasoningOutputFloor(defaultOutputTokensForPrompt(opts, promptTokens), reasoning), room)
}

func densePromptTokens(bodyBytes, imgBytes, imgCount int) int {
	return (bodyBytes-imgBytes)/denseBytesPerToken + imgCount*imageTokenEstimate
}

func contextOutputRoom(opts EmitOptions, promptTokens int) int64 {
	window := catalog.ContextWindowForBinding(router.StripDateSuffix(opts.TargetModel), opts.TargetProvider)
	return max(int64(window-promptTokens), min(modelOutputTokenLimit(opts.TargetModel, opts.TargetProvider), defaultMaxOutputTokenCap))
}

func defaultAnthropicOutputTokens(model, provider string, capabilities router.ModelSpec) int64 {
	if !capabilities.Supports(router.CapAdaptiveThinking) {
		catalogCapabilities := router.Lookup(model)
		if catalogCapabilities.Supports(router.CapAdaptiveThinking) {
			capabilities = catalogCapabilities
		}
	}
	defaultTokens := min(modelOutputTokenLimit(model, provider), defaultMaxOutputTokenCap)
	if !capabilities.Supports(router.CapAdaptiveThinking) || !capabilities.Reasoning().AlwaysOn {
		return defaultTokens
	}
	floored := int64(anthropicAdaptiveDefaultOutputTokens)
	if tokenCap := modelOutputTokenCap(model, provider); tokenCap > 0 && int64(tokenCap) < floored {
		return int64(tokenCap)
	}
	return floored
}
