package policy

import (
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/catalog"
)

func estimatedCostUSD(req router.Request, pricing catalog.Pricing) float64 {
	pricing = pricing.ForInputTokens(req.EstimatedInputTokens)
	return (float64(req.EstimatedInputTokens)*pricing.InputUSDPer1M +
		float64(expectedOutputTokens(req))*pricing.OutputUSDPer1M) / 1_000_000
}

func requiredContextTokens(req router.Request) int {
	return max(req.EstimatedInputTokens, 0) + expectedOutputTokens(req)
}

func exceedsContextWindow(req router.Request, catalogID string, contextWindow int) bool {
	if _, admitted := req.Candidates.OverflowAdmittedModels[catalogID]; admitted {
		return false
	}
	return requiredContextTokens(req) > contextWindow
}

func exceedsInputCap(req router.Request, maxInputTokens int) bool {
	return maxInputTokens > 0 && req.EstimatedInputTokens > maxInputTokens
}

func modelLimitExclusion(req router.Request, catalogID string, contextWindow int) (ExclusionReason, bool) {
	if exceedsContextWindow(req, catalogID, contextWindow) {
		return ExclusionContextWindow, true
	}
	if exceedsInputCap(req, catalog.MaxInputTokensFor(catalogID)) {
		return ExclusionInputCap, true
	}
	return "", false
}

func expectedOutputTokens(req router.Request) int {
	if req.RoutingKnobs == nil || req.RoutingKnobs.ExpectedOutputTokens == nil {
		return 0
	}
	return max(*req.RoutingKnobs.ExpectedOutputTokens, 0)
}
