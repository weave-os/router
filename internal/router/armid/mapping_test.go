package armid

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/router/catalog"
)

func TestGPT61SolRosterIdentity(t *testing.T) {
	model, ok := catalog.ByID("gpt-6.1-sol")
	require.True(t, ok)
	assert.Equal(t, "openai/gpt-6.1-sol", ForModel(model))
	assert.Equal(t, "gpt-6.1-sol", CatalogIDForRoster("openai/gpt-6.1-sol"))
	assert.Empty(t, ValidateRosterIDs([]string{"openai/gpt-6.1-sol"}))
}

func TestGPT62RosterIdentity(t *testing.T) {
	for _, id := range []string{"gpt-6.2-sol", "gpt-6.2-astra", "gpt-6.3-astra"} {
		model, ok := catalog.ByID(id)
		require.True(t, ok, id)
		assert.Equal(t, "openai/"+id, ForModel(model))
		assert.Equal(t, id, CatalogIDForRoster("openai/"+id))
		assert.Empty(t, ValidateRosterIDs([]string{"openai/" + id}))
	}
}

func TestRetiredLing30ArmServesLing32(t *testing.T) {
	assert.Equal(t, "inclusionai/ling-3.2-flash", CatalogIDForRoster("inclusionai/ling-3.0-flash"))
	assert.Empty(t, ValidateRosterIDs([]string{"inclusionai/ling-3.0-flash", "inclusionai/ling-3.2-flash"}))
}

func TestRetiredFable51ArmServesFable52(t *testing.T) {
	assert.Equal(t, "claude-fable-5-2", CatalogIDForRoster("anthropic/claude-fable-5.1"))
	assert.Equal(t, "claude-fable-5-2", CatalogIDForRoster("anthropic/claude-fable-5.1:high"))
	assert.Equal(t, "claude-fable-5-2", CatalogIDForRoster("anthropic/claude-fable-5.2"))
	assert.Empty(t, ValidateRosterIDs([]string{"anthropic/claude-fable-5.1", "anthropic/claude-fable-5.2"}))
	assert.Equal(t, "anthropic/claude-fable-5.1", ForModel(catalog.Model{ID: "claude-fable-5-1"}), "historical spend keeps the arm id its usage was recorded under")
}

func TestManagedRosterProviderCoverage(t *testing.T) {
	require.Empty(t, ValidateRosterIDs([]string{
		"deepseek/deepseek-v4.1-flash-1214",
		"qwen/qwen4-35b-a3b",
		"stepfun/step-5",
	}))
}
