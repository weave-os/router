package catalog

import (
	"testing"

	"weave-os/router/internal/providers"

	"github.com/stretchr/testify/require"
)

const deepSeekV4_1Flash = "deepseek/deepseek-v4.1-flash"

func TestDeepSeekV4_1FlashFireworksBinding(t *testing.T) {
	binding, ok := ResolveBinding(deepSeekV4_1Flash, map[string]struct{}{
		providers.ProviderMakora: {}, providers.ProviderFireworks: {}, providers.ProviderOpenRouter: {},
	})
	require.True(t, ok)
	require.Equal(t, providers.ProviderFireworks, binding.Provider)
	require.Equal(t, "accounts/fireworks/models/deepseek-v4p1-flash", binding.UpstreamID)
	require.InDelta(t, 0.22, binding.Price.InputUSDPer1M, 1e-9)
	require.InDelta(t, 0.66, binding.Price.OutputUSDPer1M, 1e-9)
	require.InDelta(t, 0.007, binding.Price.InputUSDPer1M*binding.Price.CacheReadMultiplier, 1e-12)
	require.Equal(t, 1_048_576, ContextWindowFor(deepSeekV4_1Flash))
}

func TestRetiredDeepSeekFlashDoesNotResolveMakora(t *testing.T) {
	_, ok := ResolveBinding("deepseek/deepseek-v4-flash", map[string]struct{}{providers.ProviderMakora: {}})
	require.False(t, ok)
	require.Equal(t, TierUnknown, TierFor("deepseek/deepseek-v4-flash"))
}

func TestDeepSeekV4_1FlashKeepsFallbackBindings(t *testing.T) {
	for _, provider := range []string{providers.ProviderFireworks, providers.ProviderOpenRouter} {
		t.Run(provider, func(t *testing.T) {
			binding, ok := ResolveBinding(deepSeekV4_1Flash, map[string]struct{}{provider: {}})
			require.True(t, ok)
			require.Equal(t, provider, binding.Provider)
		})
	}
}
