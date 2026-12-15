package catalog

import (
	"testing"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"

	"github.com/stretchr/testify/require"
)

func TestConcentrateRoutesGPT6Automatically(t *testing.T) {
	concentrate := map[string]struct{}{providers.ProviderConcentrate: {}}
	for _, model := range []string{"gpt-6-luna", "gpt-6-sol", "gpt-6-astra", "gpt-6.1-terra", "gpt-6.1-sol", "gpt-6.2-sol", "gpt-6.2-astra", "gpt-6.3-astra"} {
		binding, ok := ResolveBinding(model, concentrate)
		require.True(t, ok, model)
		require.Equal(t, providers.ProviderConcentrate, binding.Provider, model)
		require.Equal(t, model, binding.UpstreamID, model)
		require.NotNil(t, binding.Price.LongContext, model)
	}
}

func TestConcentrateServesGemini4OnlyOnForcedTurns(t *testing.T) {
	concentrate := map[string]struct{}{providers.ProviderConcentrate: {}}
	for _, model := range []string{router.ModelGemini4Hydrogen, router.ModelGemini4Neon, router.ModelGemini4Carbon, router.ModelGemini4Argon} {
		_, resolvable := ResolveBinding(model, concentrate)
		require.False(t, resolvable, "%s carries no thought signatures over the OpenAI-compatible wire", model)
		forced := EnumerateBindingsForTurn(model, concentrate, true)
		require.Len(t, forced, 1, model)
		require.Equal(t, model, forced[0].UpstreamID, model)
	}
}

func TestConcentrateRoutesOpenModelsAutomatically(t *testing.T) {
	concentrate := map[string]struct{}{providers.ProviderConcentrate: {}}
	cases := []struct {
		model      string
		upstreamID string
	}{
		{ModelMiMoV26Pro, "mimo-v2.6-pro"},
		{"qwen/qwen3.8-flash", "qwen3.8-flash"},
		{"inclusionai/ling-3.2-flash", "ling-3.2-flash"},
		{"deepseek/deepseek-v4.1-flash-1017", "deepseek-v4-1-flash-1017"},
		{"moonshotai/kimi-k3.1", "kimi-k3-1-pro"},
	}
	for _, tc := range cases {
		m, ok := ByID(tc.model)
		require.True(t, ok, tc.model)
		require.False(t, m.ForceModelOnly, tc.model)
		binding, ok := ResolveBinding(tc.model, concentrate)
		require.True(t, ok, tc.model)
		require.Equal(t, providers.ProviderConcentrate, binding.Provider, tc.model)
		require.Equal(t, tc.upstreamID, binding.UpstreamID, tc.model)
	}
}

func TestConcentrateHaiku55HasLongContextPricing(t *testing.T) {
	for _, provider := range []string{providers.ProviderConcentrateAnthropic, providers.ProviderConcentrate} {
		binding, ok := BindingFor("claude-haiku-5-5", provider)
		require.True(t, ok, provider)
		require.InDelta(t, 0.10, binding.Price.InputUSDPer1M, 1e-9, provider)
		require.InDelta(t, 0.50, binding.Price.OutputUSDPer1M, 1e-9, provider)
		require.NotNil(t, binding.Price.LongContext, provider)
		require.Equal(t, 100_000, binding.Price.LongContext.ThresholdTokens, provider)
		require.InDelta(t, 0.50, binding.Price.LongContext.InputUSDPer1M, 1e-9, provider)
		require.InDelta(t, 2.50, binding.Price.LongContext.OutputUSDPer1M, 1e-9, provider)
	}
}
