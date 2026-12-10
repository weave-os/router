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

func TestAutoModeReviewLaneFollowsWhatTheInstallationConnected(t *testing.T) {
	fireworksAndAnthropic := providerSet(providers.ProviderFireworks, providers.ProviderAnthropic)
	for _, tc := range []struct {
		name         string
		enabled      map[string]struct{}
		excluded     map[string]struct{}
		weaveFunded  bool
		wantProvider string
	}{
		{name: "weave-funded fireworks first", enabled: fireworksAndAnthropic, weaveFunded: true, wantProvider: providers.ProviderFireworks},
		{name: "fireworks without a platform key", enabled: fireworksAndAnthropic, wantProvider: providers.ProviderAnthropic},
		{name: "fireworks excluded", enabled: providerSet(providers.ProviderAnthropic), weaveFunded: true, wantProvider: providers.ProviderAnthropic},
		{name: "review model excluded", enabled: fireworksAndAnthropic, excluded: modelSet(policy.AutoModeReviewModel), weaveFunded: true, wantProvider: providers.ProviderAnthropic},
		{name: "openai only", enabled: providerSet(providers.ProviderOpenAI), weaveFunded: true},
		{name: "both models excluded", enabled: fireworksAndAnthropic, excluded: modelSet(policy.AutoModeReviewModel, policy.AutoModeReviewClaudeModel), weaveFunded: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			provider, open := policy.AutoModeReviewLane(tc.enabled, tc.excluded, tc.weaveFunded)
			assert.Equal(t, tc.wantProvider, provider)
			assert.Equal(t, tc.wantProvider != "", open)
		})
	}
}
