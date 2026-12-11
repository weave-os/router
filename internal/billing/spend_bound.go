package billing

import (
	"sync"

	"weave-os/router/internal/router/catalog"
)

const DefaultOutputTokenBound = 16_384

const minBoundMicros int64 = 1

func DefaultOrgMonthlySpendBoundMicros() int64 {
	return EstimateOrgMonthlySpendBoundMicros("", 0, 0)
}

var (
	worstCasePricingOnce sync.Once
	worstCaseInputPer1M  float64
	worstCaseOutputPer1M float64
)

func worstCasePricing() (float64, float64) {
	worstCasePricingOnce.Do(func() {
		for _, pricing := range catalog.AllPrimaryPricing() {
			if pricing.InputUSDPer1M > worstCaseInputPer1M {
				worstCaseInputPer1M = pricing.InputUSDPer1M
			}
			if pricing.OutputUSDPer1M > worstCaseOutputPer1M {
				worstCaseOutputPer1M = pricing.OutputUSDPer1M
			}
		}
	})
	return worstCaseInputPer1M, worstCaseOutputPer1M
}

func outputTokenBound(model string, clientMaxTokens int) int {
	ceiling := 0
	if m, ok := catalog.ByID(model); ok {
		ceiling = m.MaxOutputTokens
	}
	switch {
	case clientMaxTokens <= 0 && ceiling > 0:
		return ceiling
	case clientMaxTokens <= 0:
		return DefaultOutputTokenBound
	case ceiling > 0 && clientMaxTokens > ceiling:
		return ceiling
	default:
		return clientMaxTokens
	}
}

func pricingForBound(model string) (inputPer1M, outputPer1M float64) {
	if pricing, ok := catalog.PrimaryPriceFor(model); ok {
		return pricing.InputUSDPer1M * pricing.EffectiveCacheWriteMultiplier(), pricing.OutputUSDPer1M
	}
	worstInput, worstOutput := worstCasePricing()
	return worstInput, worstOutput
}

func EstimateOrgMonthlySpendBoundMicros(model string, clientMaxTokens, inputTokens int) int64 {
	if inputTokens < 0 {
		inputTokens = 0
	}
	inPrice, outPrice := pricingForBound(model)
	outTokens := outputTokenBound(model, clientMaxTokens)
	usd := (float64(inputTokens)*inPrice + float64(outTokens)*outPrice) / 1_000_000
	micros := catalog.USDToMicros(usd)
	if micros < minBoundMicros {
		return minBoundMicros
	}
	return micros
}
