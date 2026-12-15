package policy_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/armid"
	"weave-os/router/internal/router/policy"
)

func TestPolicyArmOfRetiredModelServesItsSuccessor(t *testing.T) {
	const retiredArm = "anthropic/claude-fable-5.1"
	resolver := policy.NewResolver(
		set("claude-fable-5-2", "claude-sonnet-5"),
		set(providers.ProviderAnthropic),
		armid.ForModel,
		policy.ManagedProviderPolicy(),
	)
	adapter := policy.NewSidecarRouter(policy.SidecarRouterConfig{
		Strategy:    router.StrategyHMM,
		Unavailable: errors.New("selection unavailable"),
	}, &recordingPolicy{result: classifierOnlyResult()}, resolver)
	adapter.WithArmSelector(func(_ context.Context, input policy.SelectionInput) (policy.SelectionPick, error) {
		assert.Contains(t, input.CandidateRosterIDs, retiredArm, "a policy that still names the retired arm can select it")
		return policy.SelectionPick{
			Group: "maximum",
			Arm:   retiredArm,
			RankedFallback: []policy.PreviewGroup{{
				Group:        "maximum",
				Probability:  0.8,
				RosterArms:   []string{retiredArm, "anthropic/claude-sonnet-5"},
				EligibleArms: []string{retiredArm, "anthropic/claude-sonnet-5"},
			}},
		}, nil
	})

	decision, err := adapter.Route(context.Background(), router.Request{})

	require.NoError(t, err)
	assert.Equal(t, "claude-fable-5-2", decision.Model)
	assert.Equal(t, providers.ProviderAnthropic, decision.Provider)
}

func TestCoolingRescueOffersTheSuccessorUnderARetiredArm(t *testing.T) {
	resolver := policy.NewResolver(
		set("claude-fable-5-2", "claude-sonnet-5"),
		set(providers.ProviderAnthropic),
		armid.ForModel,
		policy.ManagedProviderPolicy(),
	)
	resolved := resolver.Resolve(router.Request{Candidates: router.Candidates{
		AutomaticExcludedModels: map[string]struct{}{"claude-fable-5-2": {}},
	}})
	groups := []policy.PreviewGroup{{Group: "maximum", RosterArms: []string{"anthropic/claude-fable-5.1"}}}

	assert.Equal(t, []string{"claude-fable-5-2"}, policy.RescueCoolingPool(nil, groups, resolved))
}
