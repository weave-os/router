package dispatch_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/catalog"
)

const (
	multiBindingModel = "moonshotai/kimi-k2.6"
	imageCappedModel  = "xiaomi/mimo-v2.6-pro"
)

func providersOf(bindings []catalog.ProviderBinding) []string {
	out := make([]string, 0, len(bindings))
	for _, b := range bindings {
		out = append(out, b.Provider)
	}
	return out
}

func keyed(names ...string) map[string]struct{} {
	out := make(map[string]struct{}, len(names))
	for _, n := range names {
		out[n] = struct{}{}
	}
	return out
}

func TestOrderedBindingsWithoutFailoverServesOnlyTheDecisionProvider(t *testing.T) {
	got := dispatch.OrderedBindings(dispatch.BindingRequest{
		Decision: router.Decision{Model: multiBindingModel, Provider: providers.ProviderFireworks},
	})
	assert.Equal(t, []string{providers.ProviderFireworks}, providersOf(got))
}

func TestOrderedBindingsWithoutFailoverRejectsImageCappedBindingUnlessForced(t *testing.T) {
	req := dispatch.BindingRequest{
		Decision:   router.Decision{Model: imageCappedModel, Provider: providers.ProviderDeepInfra},
		ImageCount: 17,
	}
	assert.Nil(t, dispatch.OrderedBindings(req))

	req.UserForced = true
	assert.Equal(t, []string{providers.ProviderDeepInfra}, providersOf(dispatch.OrderedBindings(req)))
}

func TestOrderedBindingsKeepsTheDecisionProviderFirst(t *testing.T) {
	got := dispatch.OrderedBindings(dispatch.BindingRequest{
		Decision:                 router.Decision{Model: multiBindingModel, Provider: providers.ProviderOpenRouter},
		DeploymentKeyedProviders: keyed(providers.ProviderFireworks, providers.ProviderOpenRouter),
	})
	require.GreaterOrEqual(t, len(got), 2)
	assert.Equal(t, providers.ProviderOpenRouter, got[0].Provider)
	assert.NotContains(t, providersOf(got[1:]), providers.ProviderOpenRouter)
}

func TestOrderedBindingsSubscriptionAdmitsAnUnkeyedDecisionProvider(t *testing.T) {
	req := dispatch.BindingRequest{
		Decision:                 router.Decision{Model: multiBindingModel, Provider: providers.ProviderFireworks},
		DeploymentKeyedProviders: keyed(providers.ProviderOpenRouter),
	}
	assert.Equal(t, []string{providers.ProviderFireworks}, providersOf(dispatch.OrderedBindings(req)),
		"one keyed fallback collapses to the decision provider alone")

	req.SubscriptionServes = true
	withSubscription := providersOf(dispatch.OrderedBindings(req))
	assert.Equal(t, []string{providers.ProviderFireworks, providers.ProviderOpenRouter}, withSubscription)
	assert.Equal(t, keyed(providers.ProviderOpenRouter), req.DeploymentKeyedProviders, "the keyed set must not be mutated")
}

func TestOrderedBindingsDropsImageCappedPrimary(t *testing.T) {
	got := dispatch.OrderedBindings(dispatch.BindingRequest{
		Decision:                 router.Decision{Model: imageCappedModel, Provider: providers.ProviderDeepInfra},
		DeploymentKeyedProviders: keyed(providers.ProviderDeepInfra, providers.ProviderOpenRouter),
		ImageCount:               17,
	})
	assert.Equal(t, []string{providers.ProviderOpenRouter}, providersOf(got))
}

func TestOrderedBindingsImageCapLeavingNothingFailsUnlessForced(t *testing.T) {
	req := dispatch.BindingRequest{
		Decision:                 router.Decision{Model: imageCappedModel, Provider: providers.ProviderDeepInfra},
		DeploymentKeyedProviders: keyed(providers.ProviderDeepInfra),
		ImageCount:               17,
	}
	assert.Nil(t, dispatch.OrderedBindings(req))

	req.UserForced = true
	assert.Equal(t, []string{providers.ProviderDeepInfra}, providersOf(dispatch.OrderedBindings(req)))
}

func TestOrderedBindingsUnboundForcedCatalogModelHasNoWalk(t *testing.T) {
	req := dispatch.BindingRequest{
		Decision:                 router.Decision{Model: multiBindingModel, Provider: providers.ProviderFireworks},
		DeploymentKeyedProviders: keyed(providers.ProviderAnthropic),
	}
	assert.Equal(t, []string{providers.ProviderFireworks}, providersOf(dispatch.OrderedBindings(req)))

	req.ForceModel = true
	assert.Nil(t, dispatch.OrderedBindings(req))
}

func TestOrderedBindingsExcludedPrimaryWithNoBindingsHasNoWalk(t *testing.T) {
	got := dispatch.OrderedBindings(dispatch.BindingRequest{
		Decision:                 router.Decision{Model: multiBindingModel, Provider: providers.ProviderFireworks},
		DeploymentKeyedProviders: keyed(providers.ProviderFireworks, providers.ProviderOpenRouter),
		Excluded:                 keyed(providers.ProviderFireworks, providers.ProviderOpenRouter),
	})
	assert.Nil(t, got)
}

func TestOrderedBindingsCustomerKeyedPrimaryFailsOverToDeploymentKey(t *testing.T) {
	req := dispatch.BindingRequest{
		Decision:                 router.Decision{Model: multiBindingModel, Provider: providers.ProviderFireworks},
		DeploymentKeyedProviders: keyed(providers.ProviderOpenRouter),
		CustomerKeyedProviders:   keyed(providers.ProviderFireworks),
		Cooled:                   map[string]bool{providers.ProviderFireworks: true},
	}
	assert.Equal(t, []string{providers.ProviderFireworks, providers.ProviderOpenRouter}, providersOf(dispatch.OrderedBindings(req)))
	assert.Equal(t, keyed(providers.ProviderOpenRouter), req.DeploymentKeyedProviders, "the keyed set must not be mutated")
}

func TestOrderedBindingsSharedCooldownPreservesSubscriptionPrimary(t *testing.T) {
	req := dispatch.BindingRequest{
		Decision:                 router.Decision{Model: multiBindingModel, Provider: providers.ProviderFireworks},
		DeploymentKeyedProviders: keyed(providers.ProviderFireworks, providers.ProviderOpenRouter),
		SubscriptionServes:       true,
		Cooled:                   map[string]bool{providers.ProviderFireworks: true},
	}
	got := dispatch.OrderedBindings(req)
	assert.Equal(t, []string{providers.ProviderFireworks, providers.ProviderOpenRouter}, providersOf(got))
}

func TestOrderedBindingsCustomerKeyedAlternativesPrecedeDeploymentKeys(t *testing.T) {
	req := dispatch.BindingRequest{
		Decision:                 router.Decision{Model: "moonshotai/kimi-k3", Provider: providers.ProviderOpenRouter},
		DeploymentKeyedProviders: keyed(providers.ProviderFireworks),
		CustomerKeyedProviders:   keyed(providers.ProviderOpenRouter, providers.ProviderWafer),
		Cooled:                   map[string]bool{providers.ProviderWafer: true},
	}
	assert.Equal(t, []string{providers.ProviderOpenRouter, providers.ProviderWafer, providers.ProviderFireworks}, providersOf(dispatch.OrderedBindings(req)))
}

func TestOrderedBindingsForcedTurnReachesForceModelOnlyBinding(t *testing.T) {
	req := dispatch.BindingRequest{
		Decision:                 router.Decision{Model: router.ModelGemini4Neon, Provider: providers.ProviderOpenRouter},
		DeploymentKeyedProviders: keyed(providers.ProviderOpenRouter),
		UserForced:               true,
		Cooled:                   map[string]bool{providers.ProviderOpenRouter: true},
	}
	got := dispatch.OrderedBindings(req)
	require.NotEmpty(t, got)
	assert.Equal(t, providers.ProviderOpenRouter, got[0].Provider)
	assert.Equal(t, "google/gemini-4-neon", got[0].UpstreamID)

	req.UserForced = false
	req.ForceModel = true
	got = dispatch.OrderedBindings(req)
	require.Len(t, got, 1)
	assert.Equal(t, providers.ProviderOpenRouter, got[0].Provider)
	assert.Equal(t, "google/gemini-4-neon", got[0].UpstreamID)
}

func TestOrderedBindingsUnforcedTurnSkipsForceModelOnlyFallbacks(t *testing.T) {
	got := dispatch.OrderedBindings(dispatch.BindingRequest{
		Decision:                 router.Decision{Model: router.ModelGemini4Neon, Provider: providers.ProviderGoogle},
		DeploymentKeyedProviders: keyed(providers.ProviderOpenRouter),
	})
	assert.Equal(t, []string{providers.ProviderGoogle}, providersOf(got), "unforced failover must not reach the force-only OpenRouter binding")
}

func TestOrderedBindingsWithoutKeyedSetHydratesCatalogBinding(t *testing.T) {
	got := dispatch.OrderedBindings(dispatch.BindingRequest{
		Decision:   router.Decision{Model: router.ModelGemini4Neon, Provider: providers.ProviderOpenRouter},
		ForceModel: true,
	})
	require.Len(t, got, 1)
	assert.Equal(t, "google/gemini-4-neon", got[0].UpstreamID)

	unforced := dispatch.OrderedBindings(dispatch.BindingRequest{
		Decision: router.Decision{Model: router.ModelGemini4Neon, Provider: providers.ProviderOpenRouter},
	})
	assert.Empty(t, unforced, "an unforced decision must never reach the force-only binding")
}

func TestOrderedBindingsPreferredProviderAdmitsOverflowBinding(t *testing.T) {
	keyed := map[string]struct{}{providers.ProviderAnthropic: {}, providers.ProviderOpenRouter: {}}

	unpreferred := dispatch.OrderedBindings(dispatch.BindingRequest{
		Decision:                 router.Decision{Model: "claude-haiku-4-5", Provider: providers.ProviderAnthropic},
		DeploymentKeyedProviders: keyed,
	})
	require.NotEmpty(t, unpreferred)
	for _, binding := range unpreferred {
		assert.NotEqual(t, providers.ProviderOpenRouter, binding.Provider, "overflow-only bindings stay out of failover without a preference")
	}

	preferred := dispatch.OrderedBindings(dispatch.BindingRequest{
		Decision:                 router.Decision{Model: "claude-haiku-4-5", Provider: providers.ProviderOpenRouter},
		DeploymentKeyedProviders: keyed,
		PreferredProvider:        providers.ProviderOpenRouter,
	})
	require.NotEmpty(t, preferred)
	assert.Equal(t, providers.ProviderOpenRouter, preferred[0].Provider)
	assert.Equal(t, "anthropic/claude-haiku-4.5", preferred[0].UpstreamID)
}

func TestOrderedBindingsPreferredOverflowJoinsFailoverForAnthropicDecision(t *testing.T) {
	keyed := map[string]struct{}{providers.ProviderAnthropic: {}, providers.ProviderOpenRouter: {}}

	bindings := dispatch.OrderedBindings(dispatch.BindingRequest{
		Decision:                 router.Decision{Model: "claude-haiku-4-5", Provider: providers.ProviderAnthropic},
		DeploymentKeyedProviders: keyed,
		PreferredProvider:        providers.ProviderOpenRouter,
	})
	require.NotEmpty(t, bindings)
	providers := make([]string, 0, len(bindings))
	for _, binding := range bindings {
		providers = append(providers, binding.Provider)
	}
	assert.Contains(t, providers, "openrouter", "the preferred overflow binding joins the failover walk for a direct-provider decision")
}

func TestOrderedBindingsCooledPreferredProviderYieldsToHealthySibling(t *testing.T) {
	bindings := dispatch.OrderedBindings(dispatch.BindingRequest{
		Decision:                 router.Decision{Model: "claude-haiku-4-5", Provider: providers.ProviderOpenRouter},
		DeploymentKeyedProviders: keyed(providers.ProviderAnthropic, providers.ProviderOpenRouter),
		PreferredProvider:        providers.ProviderOpenRouter,
		Cooled:                   map[string]bool{providers.ProviderOpenRouter: true},
	})
	assert.Equal(t, []string{providers.ProviderAnthropic, providers.ProviderOpenRouter}, providersOf(bindings))
}
