package policy

import "weave-os/router/internal/providers"

func AutoModeReviewLane(enabled, excludedModels map[string]struct{}, weaveFundedFireworks bool) (string, bool) {
	switch {
	case weaveFundedFireworks && reviewLaneOpen(enabled, excludedModels, providers.ProviderFireworks, AutoModeReviewModel):
		return providers.ProviderFireworks, true
	case reviewLaneOpen(enabled, excludedModels, providers.ProviderAnthropic, AutoModeReviewClaudeModel):
		return providers.ProviderAnthropic, true
	default:
		return "", false
	}
}

func reviewLaneOpen(enabled, excludedModels map[string]struct{}, provider, model string) bool {
	_, allowed := enabled[provider]
	_, modelExcluded := excludedModels[model]
	return allowed && !modelExcluded
}
