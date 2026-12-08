package policy_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/policy"
)

func TestAutoModeReviewPolicyOnlyResolvesFireworks(t *testing.T) {
	resolver := newPlanResolver(t, modelSet(policy.AutoModeReviewModel), providerSet(providers.ProviderMakora, providers.ProviderFireworks))
	plan, err := resolver.Resolve(policy.ResolutionRequest{Purpose: policy.PurposeAutoModeReview})
	require.NoError(t, err)
	assert.Equal(t, providers.ProviderFireworks, plan.SelectedTarget().Provider)
	assert.Empty(t, plan.AlternativeTargets())
	assert.Equal(t, 1, plan.Budget().MaxAttempts)
	assert.EqualValues(t, 10_000, plan.Budget().TimeoutMillis)
	resolver = newPlanResolver(t, modelSet(policy.AutoModeReviewModel), providerSet(providers.ProviderMakora))
	_, err = resolver.Resolve(policy.ResolutionRequest{Purpose: policy.PurposeAutoModeReview, RouterRequest: router.Request{EnabledProviders: providerSet(providers.ProviderMakora)}})
	require.Error(t, err)
}
