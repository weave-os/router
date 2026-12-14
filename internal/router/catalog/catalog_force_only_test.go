package catalog

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestForceOnlyModels_ServeOnlyWhenNamed(t *testing.T) {
	require.NotEmpty(t, forceOnlyModels)
	for _, m := range forceOnlyModels {
		got, ok := ByID(m.ID)
		require.True(t, ok, m.ID)
		require.True(t, got.ForceModelOnly, m.ID)
		require.Equal(t, TierUnknown, got.Tier, m.ID)
		require.False(t, got.HMMTarget, m.ID)
		require.NotEmpty(t, got.Providers, m.ID)
		require.Positive(t, got.MaxOutputTokens, m.ID)
		require.NotEqual(t, SourceUnknown, got.Source, m.ID)
	}
}

func TestForceOnlyModels_NeverStandInForOlderSiblings(t *testing.T) {
	all := func(string) bool { return true }
	require.Equal(t, "grok-4.7", LatestInFamily("grok-4.7", all))
	require.Equal(t, "qwen/qwen3.8-max", LatestInFamily("qwen/qwen3.8-max", all))
}

func TestForceOnlyModels_NeverSupersedeLiveSiblings(t *testing.T) {
	require.Empty(t, FamilyDuplicates([]string{"qwen/qwen3.8-max", "qwen/qwen4-max", "grok-4.7", "grok-4.20"}))
}

func TestQwen4MaxServesOnDeepInfra(t *testing.T) {
	m, ok := ByID("qwen/qwen4-max")
	require.True(t, ok)
	require.Equal(t, "deepinfra", m.Providers[0].Provider)
	require.Equal(t, "Qwen/Qwen4-Max", m.Providers[0].UpstreamID)
}
