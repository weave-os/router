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

func exceedsContextWindow(req router.Request, catalogID string, contextWindow int) bool {
	if _, admitted := req.Candidates.OverflowAdmittedModels[catalogID]; admitted {
		return false
	}
	return !catalog.FitsContextBudget(catalogID, req.EstimatedInputTokens, expectedOutputTokens(req), contextWindow)
}

func expectedOutputTokens(req router.Request) int {
	if req.RoutingKnobs == nil || req.RoutingKnobs.ExpectedOutputTokens == nil {
		return 0
	}
	return max(*req.RoutingKnobs.ExpectedOutputTokens, 0)
}
