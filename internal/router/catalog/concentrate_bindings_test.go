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
