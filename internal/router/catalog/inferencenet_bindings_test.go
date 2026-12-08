package catalog

import (
	"testing"

	"github.com/stretchr/testify/require"

	"weave-os/router/internal/providers"
)

func TestInferenceNetBindingsResolve(t *testing.T) {
	for id, bindings := range inferenceNetBindings {
		t.Run(id, func(t *testing.T) {
			model, ok := ByID(id)
			require.True(t, ok)
			require.Equal(t, id, model.ID)
			got, ok := ResolveBinding(id, map[string]struct{}{providers.ProviderInferenceNet: {}})
			require.True(t, ok)
			require.Equal(t, bindings[0], got)
		})
	}
}

func TestInferenceNetBindingMetadata(t *testing.T) {
	for _, tc := range []struct {
		id, upstreamID string
		window         int
		input, output  float64
		cacheRead      float64
	}{
		{"deepseek/deepseek-v4.1-flash-1017", "deepseek-v4.1-flash-1017", 1_040_000, 0.08, 0.635, 0.007},
		{"moonshotai/kimi-k3.1", "moonshotai/kimi-k3.1-pro", 1_048_576, 1.80, 9.00, 0.198},
		{"z-ai/glm-5.3", "glm-5.3", 1_048_576, 0.32, 3.00, 0.064},
		{"z-ai/glm-5.3-flash", "glm-5.3-flash", 1_048_576, 0.10, 0.35, 0.029},
	} {
		t.Run(tc.id, func(t *testing.T) {
			got, ok := BindingFor(tc.id, providers.ProviderInferenceNet)
			require.True(t, ok)
			require.Equal(t, tc.upstreamID, got.UpstreamID)
			require.Equal(t, tc.window, ContextWindowForBinding(tc.id, providers.ProviderInferenceNet))
			require.InDelta(t, tc.input, got.Price.InputUSDPer1M, 1e-9)
			require.InDelta(t, tc.output, got.Price.OutputUSDPer1M, 1e-9)
			require.InDelta(t, tc.cacheRead, got.Price.InputUSDPer1M*got.Price.CacheReadMultiplier, 1e-9)
		})
	}
}

func TestInferenceNetBindingFollowsPrimaryAndPrecedesOverflow(t *testing.T) {
	primary := ProviderBinding{Provider: providers.ProviderBedrock}
	overflow := ProviderBinding{Provider: providers.ProviderOpenRouter, SubscriptionOverflowOnly: true}
	got := withInferenceNetBindings([]Model{{ID: "moonshotai/kimi-k3.1", Providers: []ProviderBinding{primary, overflow}}})
	require.Equal(t, primary, got[0].Providers[0])
	require.Equal(t, providers.ProviderInferenceNet, got[0].Providers[1].Provider)
	require.Equal(t, overflow, got[0].Providers[2])
}
