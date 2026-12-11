package catalog

import (
	"testing"

	"weave-os/router/internal/providers"

	"github.com/stretchr/testify/require"
)

func TestGemma4OutputLimitForBinding(t *testing.T) {
	const id = "google/gemma-4-26b-a4b-it"
	require.Equal(t, 32_768, MaxOutputTokensForBinding(id, providers.ProviderGoogle))
	require.Equal(t, 16_384, MaxOutputTokensForBinding(id, providers.ProviderConcentrate))
	require.Equal(t, 32_768, MaxOutputTokensForBinding(id, ""))
}

func TestModelsDeclareTheirOutputLimit(t *testing.T) {
	for id, want := range map[string]int{
		"google/gemma-4-26b-a4b-it":  32_768,
		"inclusionai/ling-3.2-flash": 32_768,
		ModelMiMoV26Flash:            131_072,
	} {
		m, ok := ByID(id)
		require.True(t, ok, id)
		require.Equal(t, want, m.MaxOutputTokens, id)
	}
}
