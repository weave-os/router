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
	cases := []struct {
		id, upstreamID string
		window         int
		input, output  float64
		cacheRead      float64
	}{
		{"deepseek/deepseek-v4-flash", "deepseek-v4-flash", 1_000_000, 0.23, 0.62, 0.0028},
		{"deepseek/deepseek-v4-flash-0731", "deepseek-v4-flash-0731", 1_048_575, 0.53, 1.58, 0.017},
		{"deepseek/deepseek-v4-pro", "deepseek-v4-pro", 1_048_576, 2.10, 4.20, 0.003625},
		{"deepseek/deepseek-v4-pro-0813", "deepseek-v4-pro-0813", 1_048_576, 1.32, 3.96, 0.044},
		{"deepseek/deepseek-v4.1-flash", "deepseek-v4.1-flash", 1_040_000, 0.103, 0.60, 0.007},
		{"deepseek/deepseek-v4.1-flash-1017", "deepseek-v4.1-flash-1017", 1_040_000, 0.08, 0.635, 0.007},
		{"minimax/minimax-m3.1-flash", "minimax-m3.1-flash", 1_000_000, 0.10, 0.50, 0.005},
		{"moonshotai/kimi-k2.6", "kimi-k2.6", 262_144, 1.25, 5.30, 0.21},
		{"moonshotai/kimi-k3", "moonshotai/kimi-k3", 1_048_576, 1.07, 15.00, 0.107},
		{"moonshotai/kimi-k3.1", "moonshotai/kimi-k3.1-pro", 1_048_576, 1.80, 9.00, 0.198},
		{"qwen/qwen3.7-plus", "qwen3.7-plus", 262_144, 0.40, 1.60, 0.08},
		{"z-ai/glm-5.2", "glm-5.2", 1_048_576, 1.30, 4.40, 0.20},
		{"z-ai/glm-5.3", "glm-5.3", 1_048_576, 0.32, 3.00, 0.064},
		{"z-ai/glm-5.3-flash", "glm-5.3-flash", 1_048_576, 0.10, 0.35, 0.029},
	}
	require.Len(t, cases, len(inferenceNetBindings))
	for _, tc := range cases {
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

func TestInferenceNetTextOnlyModelsRejectImages(t *testing.T) {
	onlyInferenceNet := map[string]struct{}{providers.ProviderInferenceNet: {}}
	for _, id := range []string{
		"deepseek/deepseek-v4-flash",
		"deepseek/deepseek-v4-flash-0731",
		"deepseek/deepseek-v4-pro",
		"deepseek/deepseek-v4-pro-0813",
		"z-ai/glm-5.2",
		"z-ai/glm-5.3",
	} {
		t.Run(id, func(t *testing.T) {
			require.False(t, AcceptsImages(id))
			require.False(t, AcceptsImageCount(id, 1, onlyInferenceNet))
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
