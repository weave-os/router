package catalog

import (
	"testing"

	"github.com/stretchr/testify/require"

	"weave-os/router/internal/providers"
)

func TestIONetBindingsResolve(t *testing.T) {
	expectedIDs := []string{
		"deepseek/deepseek-v4-pro",
		"deepseek/deepseek-v4-pro-0813",
		"deepseek/deepseek-v4.1-flash",
		"google/gemma-4-26b-a4b-it",
		"google/gemma-4-31b-it",
		"minimax/minimax-m2.7",
		"moonshotai/kimi-k2.5",
		"moonshotai/kimi-k2.6",
		"moonshotai/kimi-k2.7",
		"moonshotai/kimi-k3",
		"moonshotai/kimi-k3.1",
		"qwen/qwen3-next-80b-a3b-instruct",
		"qwen/qwen3.6-35b-a3b",
		"qwen/qwen3.8-27b",
		"xiaomi/mimo-v2.6-flash",
		"z-ai/glm-5",
		"z-ai/glm-5.2",
		"z-ai/glm-5.3",
		"z-ai/glm-5.3-flash",
	}
	require.Len(t, ionetBindings, len(expectedIDs))
	for _, id := range expectedIDs {
		t.Run(id, func(t *testing.T) {
			bindings := ionetBindings[id]
			require.Len(t, bindings, 1)
			require.Equal(t, providers.ProviderIONet, bindings[0].Provider)
			model, ok := ByID(id)
			require.True(t, ok)
			require.Equal(t, id, model.ID)
			got, ok := ResolveBinding(id, map[string]struct{}{providers.ProviderIONet: {}})
			require.True(t, ok)
			require.Equal(t, bindings[0], got)
		})
	}
}

func TestIONetBindingMetadata(t *testing.T) {
	for _, tc := range []struct {
		id, upstreamID string
		window         int
		input, output  float64
		cacheRead      float64
	}{
		{"deepseek/deepseek-v4.1-flash", "deepseek-ai/DeepSeek-V4.1-Flash", 1_048_320, 0.8202, 3.3534, 0.4101},
		{"minimax/minimax-m2.7", "MiniMaxAI/MiniMax-M2.7", 204_800, 0.405, 1.32, 0.2025},
		{"moonshotai/kimi-k3.1", "moonshotai/Kimi-K3.1-Pro", 1_048_576, 2, 10, 0.2},
		{"qwen/qwen3.8-27b", "Qwen/Qwen3.8-27B", 65_536, 0.388, 2.398, 0.194},
	} {
		t.Run(tc.id, func(t *testing.T) {
			got, ok := BindingFor(tc.id, providers.ProviderIONet)
			require.True(t, ok)
			require.Equal(t, tc.upstreamID, got.UpstreamID)
			require.Equal(t, tc.window, ContextWindowForBinding(tc.id, providers.ProviderIONet))
			require.InDelta(t, tc.input, got.Price.InputUSDPer1M, 1e-9)
			require.InDelta(t, tc.output, got.Price.OutputUSDPer1M, 1e-9)
			require.InDelta(t, tc.cacheRead, got.Price.InputUSDPer1M*got.Price.CacheReadMultiplier, 1e-9)
		})
	}
}

func TestIONetBindingFollowsPrimaryAndPrecedesOverflow(t *testing.T) {
	primary := ProviderBinding{Provider: providers.ProviderBedrock}
	overflow := ProviderBinding{Provider: providers.ProviderOpenRouter, SubscriptionOverflowOnly: true}
	got := withIONetBindings([]Model{{ID: "moonshotai/kimi-k2.5", Providers: []ProviderBinding{primary, overflow}}})
	require.Equal(t, primary, got[0].Providers[0])
	require.Equal(t, providers.ProviderIONet, got[0].Providers[1].Provider)
	require.Equal(t, overflow, got[0].Providers[2])
}
