package catalog

import (
	"testing"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"

	"github.com/stretchr/testify/require"
)

func TestGemini4NeonProviderOrder(t *testing.T) {
	cases := []struct {
		name               string
		availableProviders map[string]struct{}
		provider           string
		upstreamID         string
	}{
		{"all providers", map[string]struct{}{providers.ProviderGoogle: {}, providers.ProviderOpenRouter: {}}, providers.ProviderGoogle, ""},
		{"Google only", map[string]struct{}{providers.ProviderGoogle: {}}, providers.ProviderGoogle, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			binding, ok := ResolveBinding(router.ModelGemini4Neon, tc.availableProviders)
			require.True(t, ok)
			require.Equal(t, tc.provider, binding.Provider)
			require.Equal(t, tc.upstreamID, binding.UpstreamID)
		})
	}
}

func TestGemini4NeonProviderPricing(t *testing.T) {
	for _, provider := range []string{providers.ProviderGoogle, providers.ProviderOpenRouter} {
		price, ok := PriceFor(provider, router.ModelGemini4Neon)
		require.True(t, ok)
		require.InDelta(t, 3.00, price.InputUSDPer1M, 1e-9)
		require.InDelta(t, 15.00, price.OutputUSDPer1M, 1e-9)
		require.InDelta(t, 0.05, price.CacheReadMultiplier, 1e-9)
	}
}

func TestGemini4NeonOpenRouterBindingIsForceModelOnly(t *testing.T) {
	entry, ok := ByID(router.ModelGemini4Neon)
	require.True(t, ok)
	var openRouterBinding ProviderBinding
	for _, b := range entry.Providers {
		if b.Provider == providers.ProviderOpenRouter {
			openRouterBinding = b
		}
	}
	require.True(t, openRouterBinding.ForceModelOnly)
	require.NotContains(t, routableProviders(entry), providers.ProviderOpenRouter)

	_, resolvable := ResolveBinding(router.ModelGemini4Neon, map[string]struct{}{providers.ProviderOpenRouter: {}})
	require.False(t, resolvable, "the OpenRouter binding must stay out of automatic routing")

	require.Empty(t, EnumerateBindings(router.ModelGemini4Neon, map[string]struct{}{providers.ProviderOpenRouter: {}}))

	forced := EnumerateBindingsForTurn(router.ModelGemini4Neon, map[string]struct{}{providers.ProviderOpenRouter: {}}, true)
	require.Len(t, forced, 1)
	require.Equal(t, providers.ProviderOpenRouter, forced[0].Provider)
	require.Equal(t, "google/gemini-4-neon", forced[0].UpstreamID)

	_, hmmTarget := HMMRoutingTargetSet(map[string]struct{}{providers.ProviderOpenRouter: {}})[router.ModelGemini4Neon]
	require.False(t, hmmTarget, "neon must not be an automatic HMM routing target through OpenRouter alone")
	_, routable := RoutingTargetSet(map[string]struct{}{providers.ProviderOpenRouter: {}})[router.ModelGemini4Neon]
	require.False(t, routable)
}

func routableProviders(m Model) map[string]struct{} {
	out := map[string]struct{}{}
	for _, b := range RoutableBindings(m) {
		out[b.Provider] = struct{}{}
	}
	return out
}
