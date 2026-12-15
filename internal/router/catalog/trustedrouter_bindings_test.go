package catalog

import (
	"testing"

	"weave-os/router/internal/providers"

	"github.com/stretchr/testify/require"
)

// With TrustedRouter and Wafer keys but no OpenRouter key, the direct Wafer
// binding still wins; TrustedRouter is only a fallback.
func TestTrustedRouterDoesNotDisplaceDirectProviders(t *testing.T) {
	keys := map[string]struct{}{
		providers.ProviderTrustedRouter: {},
		providers.ProviderWafer:         {},
	}
	for _, model := range []string{"deepseek/deepseek-v4-flash", "moonshotai/kimi-k3"} {
		binding, ok := ResolveBinding(model, keys)
		require.True(t, ok, model)
		require.Equal(t, providers.ProviderWafer, binding.Provider, model)
	}
}

func TestTrustedRouterBindsAfterEveryRoutableBinding(t *testing.T) {
	for id := range trustedRouterBindings {
		m, ok := ByID(id)
		require.True(t, ok, id)
		tr := -1
		for i, b := range m.Providers {
			if b.Provider == providers.ProviderTrustedRouter {
				tr = i
				break
			}
		}
		require.GreaterOrEqual(t, tr, 0, id)
		for _, b := range m.Providers[:tr] {
			require.False(t, b.SubscriptionOverflowOnly, id)
		}
		for _, b := range m.Providers[tr+1:] {
			if b.Provider == providers.ProviderTrustedRouter || b.SubscriptionOverflowOnly {
				continue
			}
			// Only bindings appended by later wrappers (Concentrate) may follow.
			require.Contains(t, []string{providers.ProviderConcentrate, providers.ProviderConcentrateAnthropic}, b.Provider, id)
		}
	}
}

func TestTrustedRouterServesWhenItIsTheOnlyKey(t *testing.T) {
	keys := map[string]struct{}{providers.ProviderTrustedRouter: {}}
	binding, ok := ResolveBinding("deepseek/deepseek-v4-flash", keys)
	require.True(t, ok)
	require.Equal(t, providers.ProviderTrustedRouter, binding.Provider)
}
