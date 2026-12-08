package proxy

import (
	"context"
	"net/http"

	"weave-os/router/internal/autoreview"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/router/policy"
)

func autoModeReviewLane(ctx context.Context, headers http.Header, enabled, excluded map[string]struct{}, weaveFundedFireworks bool) (autoreview.Lane, bool) {
	if weaveFundedFireworks && reviewLaneOpen(enabled, excluded, providers.ProviderFireworks, policy.AutoModeReviewModel) {
		return autoreview.Lane{Provider: providers.ProviderFireworks}, true
	}
	if !reviewLaneOpen(enabled, excluded, providers.ProviderAnthropic, policy.AutoModeReviewClaudeModel) {
		return autoreview.Lane{}, false
	}
	own := credentials.Resolve(credentials.RequestFactsFrom(ctx, headers), providers.ProviderAnthropic, credentials.Suppression{}).Credentials
	if own == nil || own.CredentialError != nil || len(own.APIKey) == 0 {
		return autoreview.Lane{}, false
	}
	return autoreview.Lane{Provider: providers.ProviderAnthropic, Credentials: own}, true
}

func reviewLaneOpen(enabled, excluded map[string]struct{}, provider, model string) bool {
	_, allowed := enabled[provider]
	_, excludedModel := excluded[model]
	return allowed && !excludedModel
}
