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
		{"OpenRouter fallback", map[string]struct{}{providers.ProviderOpenRouter: {}}, providers.ProviderOpenRouter, "google/gemini-4-neon"},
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
