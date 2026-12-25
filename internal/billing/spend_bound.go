package billing

import (
	"math"

	"weave-os/router/internal/router/catalog"
)

const DefaultOutputTokenBound = 16_384

const minBoundMicros int64 = 1

const MaxOutputTokenBound = 1 << 20

const maxInputTokenBound = 1 << 30

func DefaultOrgMonthlySpendBoundMicros() int64 {
	return EstimateOrgMonthlySpendBoundMicros("", 0, 0)
}

func outputTokenBound(model string, clientMaxTokens int) int {
	if clientMaxTokens <= 0 {
		if ceiling := catalog.OutputTokenCap(model); ceiling > 0 {
			return ceiling
		}
		return DefaultOutputTokenBound
	}
	if ceiling := catalog.OutputTokenCap(model); ceiling > 0 && clientMaxTokens > ceiling {
		return ceiling
	}
	if clientMaxTokens > MaxOutputTokenBound {
		return MaxOutputTokenBound
	}
	return clientMaxTokens
}

func pricingForBound(model string) (inputPer1M, outputPer1M float64) {
	if in, out, ok := catalog.WorstCasePricingFor(model); ok {
		return in * catalog.AnthropicCacheWrite1hMultiplier, out
	}
	worstInput, worstOutput := catalog.WorstCasePricing()
	return worstInput * catalog.AnthropicCacheWrite1hMultiplier, worstOutput
}

func EstimateOrgMonthlySpendBoundMicros(model string, clientMaxTokens, inputTokens int) int64 {
	if inputTokens < 0 {
		inputTokens = 0
	}
	if inputTokens > maxInputTokenBound {
		inputTokens = maxInputTokenBound
	}
	inPrice, outPrice := pricingForBound(model)
	outTokens := outputTokenBound(model, clientMaxTokens)
	usd := (float64(inputTokens)*inPrice + float64(outTokens)*outPrice) / 1_000_000
	return boundedUSDToMicros(usd)
}

func boundedUSDToMicros(usd float64) int64 {
	if math.IsNaN(usd) || math.IsInf(usd, 0) || usd <= 0 {
		return minBoundMicros
	}
	if usd >= float64(math.MaxInt64)/1_000_000 {
		return math.MaxInt64
	}
	micros := int64(math.Round(usd * 1_000_000))
	if micros < minBoundMicros {
		return minBoundMicros
	}
	return micros
}
