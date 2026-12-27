package catalog

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestModelsDeclareTheirOutputLimit(t *testing.T) {
	for id, want := range map[string]int{
		"inclusionai/ling-3.2-flash": 32_768,
		ModelMiMoV26Flash:            131_072,
		"z-ai/glm-5.2":               131_072,
	} {
		m, ok := ByID(id)
		require.True(t, ok, id)
		require.Equal(t, want, m.MaxOutputTokens, id)
	}
}
