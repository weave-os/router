package policy_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/policy"
)

func TestAutoModeReviewPolicyResolvesOnlyTheRequestedLane(t *testing.T) {
	all := providerSet(providers.ProviderMakora, providers.ProviderFireworks, providers.ProviderAnthropic, providers.ProviderOpenRouter)
	resolver := newPlanResolver(t, modelSet(policy.AutoModeReviewModel, policy.AutoModeReviewClaudeModel), all)
	for _, tc := range []struct {
		lane, wantModel string
	}{
		{providers.ProviderFireworks, policy.AutoModeReviewModel},
		{providers.ProviderAnthropic, policy.AutoModeReviewClaudeModel},
	} {
		plan, err := resolver.Resolve(policy.ResolutionRequest{Purpose: policy.PurposeAutoModeReview, RouterRequest: router.Request{EnabledProviders: providerSet(tc.lane)}})
		require.NoError(t, err, tc.lane)
		assert.Equal(t, tc.lane, plan.SelectedTarget().Provider)
		assert.Equal(t, tc.wantModel, plan.SelectedTarget().CatalogID)
		assert.Empty(t, plan.AlternativeTargets())
		assert.Equal(t, 1, plan.Budget().MaxAttempts)
		assert.EqualValues(t, 10_000, plan.Budget().TimeoutMillis)
	}
	_, err := resolver.Resolve(policy.ResolutionRequest{Purpose: policy.PurposeAutoModeReview, RouterRequest: router.Request{EnabledProviders: providerSet(providers.ProviderOpenAI)}})
	require.Error(t, err, "an OpenAI-only connection has no review lane")
}
