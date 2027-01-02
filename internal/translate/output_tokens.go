package translate

import (
	"weave-os/router/internal/jsonpath"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/catalog"
)

const defaultMaxOutputTokenCap = 8192

const denseBytesPerToken = 3

func modelOutputTokenCap(model string) int {
	return catalog.OutputTokenCap(model)
}

func modelOutputTokenLimit(model string) int64 {
	if tokenCap := modelOutputTokenCap(model); tokenCap > 0 {
		return int64(tokenCap)
	}
	return defaultMaxOutputTokenCap
}

func defaultOutputTokensForPrompt(opts EmitOptions, promptTokens int) int64 {
	return min(modelOutputTokenLimit(opts.TargetModel), contextOutputRoom(opts, promptTokens))
}

func anthropicOutputBudget(opts EmitOptions, body []byte, reasoning bool) int64 {
	imgBytes, imgCount := anthropicImageBytes(body)
	promptTokens := densePromptTokens(len(body), imgBytes, imgCount)
	room := contextOutputRoom(opts, promptTokens)
	if r := jsonpath.GetBytes(body, "max_tokens"); r.Exists() {
		return max(r.Int(), min(reasoningOutputFloor(r.Int(), reasoning), room))
	}
	return min(reasoningOutputFloor(defaultOutputTokensForPrompt(opts, promptTokens), reasoning), room)
}

func densePromptTokens(bodyBytes, imgBytes, imgCount int) int {
	return (bodyBytes-imgBytes)/denseBytesPerToken + imgCount*imageTokenEstimate
}

func contextOutputRoom(opts EmitOptions, promptTokens int) int64 {
	window := catalog.ContextWindowForBinding(router.StripDateSuffix(opts.TargetModel), opts.TargetProvider)
	return max(int64(window-promptTokens), min(modelOutputTokenLimit(opts.TargetModel), defaultMaxOutputTokenCap))
}

func defaultAnthropicOutputTokens(model string, capabilities router.ModelSpec) int64 {
	if !capabilities.Supports(router.CapAdaptiveThinking) {
		catalogCapabilities := router.Lookup(model)
		if catalogCapabilities.Supports(router.CapAdaptiveThinking) {
			capabilities = catalogCapabilities
		}
	}
	defaultTokens := min(modelOutputTokenLimit(model), defaultMaxOutputTokenCap)
	if !capabilities.Supports(router.CapAdaptiveThinking) || !capabilities.Reasoning().AlwaysOn {
		return defaultTokens
	}
	floored := int64(anthropicAdaptiveDefaultOutputTokens)
	if tokenCap, ok := catalog.MappedOutputTokenCap(model); ok && int64(tokenCap) < floored {
		return int64(tokenCap)
	}
	return floored
}
