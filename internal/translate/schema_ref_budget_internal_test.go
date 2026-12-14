package translate

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestInlineSchemaDefs_StopsAtTheNodeBudget(t *testing.T) {
	var defs strings.Builder
	defs.WriteString(`"L0":{"type":"object","properties":{"leaf":{"type":"string"}}}`)
	const levels = 40
	for i := 1; i <= levels; i++ {
		fmt.Fprintf(&defs, `,"L%d":{"type":"object","properties":{"a":{"$ref":"#/$defs/L%d"},"b":{"$ref":"#/$defs/L%d"}}}`, i, i-1, i-1)
	}
	var schema map[string]any
	require.NoError(t, json.Unmarshal([]byte(`{"$defs":{`+defs.String()+`},"$ref":"#/$defs/L40"}`), &schema))

	budget := newSchemaRefBudget()
	budget.maxNodes = 64
	out := inlineSchemaDefsWithBudget(schema, budget)

	require.True(t, budget.exceeded, "the budget must trip long before 2^40 nodes")
	assert.Equal(t, schema, out, "an over-budget schema is handed on unresolved, with its $defs")
}

func TestInlineSchemaDefs_StopsAtTheDepthBudget(t *testing.T) {
	var defs strings.Builder
	defs.WriteString(`"L0":{"type":"object","properties":{"leaf":{"type":"string"}}}`)
	const levels = 10
	for i := 1; i <= levels; i++ {
		fmt.Fprintf(&defs, `,"L%d":{"type":"object","properties":{"next":{"$ref":"#/$defs/L%d"}}}`, i, i-1)
	}
	var schema map[string]any
	require.NoError(t, json.Unmarshal([]byte(`{"$defs":{`+defs.String()+`},"$ref":"#/$defs/L10"}`), &schema))

	budget := newSchemaRefBudget()
	budget.maxNodes = 1_000
	budget.maxDepth = 4
	out := inlineSchemaDefsWithBudget(schema, budget)

	require.True(t, budget.exceeded, "a chain deeper than maxDepth must stop resolving")
	assert.Equal(t, schema, out)
}

func TestInlineSchemaDefs_ResolvesWithinTheBudget(t *testing.T) {
	var schema map[string]any
	require.NoError(t, json.Unmarshal([]byte(`{"$defs":{"p":{"type":"string"}},"type":"object","properties":{"leaf":{"$ref":"#/$defs/p"}}}`), &schema))

	budget := newSchemaRefBudget()
	out := inlineSchemaDefsWithBudget(schema, budget)

	require.False(t, budget.exceeded)
	resolved, ok := out.(map[string]any)
	require.True(t, ok)
	assert.NotContains(t, resolved, "$defs")
	leaf, ok := resolved["properties"].(map[string]any)["leaf"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "string", leaf["type"])
}
