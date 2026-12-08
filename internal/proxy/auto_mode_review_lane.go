package proxy

import (
	"context"
	"net/http"

	"weave-os/router/internal/autoreview"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/router/policy"
)

func autoModeReviewLane(ctx context.Context, headers http.Header, enabled, excludedModels map[string]struct{}, weaveFundedFireworks bool) (autoreview.Lane, bool) {
	provider, open := policy.AutoModeReviewLane(enabled, excludedModels, weaveFundedFireworks)
	if !open || provider == providers.ProviderFireworks {
		return autoreview.Lane{Provider: provider}, open
	}
	own := credentials.CustomerCredential(ctx, headers, provider, policy.AutoModeReviewClaudeModel)
	return autoreview.Lane{Provider: provider, Credentials: own}, own != nil
}
