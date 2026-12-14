package translate

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func jsonOf(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return string(b)
}

func sharedRefSchema(levels int) map[string]any {
	var defs strings.Builder
	defs.WriteString(`"L0":{"type":"object","properties":{"leaf":{"type":"string"}}}`)
	for i := 1; i <= levels; i++ {
		fmt.Fprintf(&defs, `,"L%d":{"type":"object","properties":{"a":{"$ref":"#/$defs/L%d"},"b":{"$ref":"#/$defs/L%d"}}}`, i, i-1, i-1)
	}
	var schema map[string]any
	if err := json.Unmarshal([]byte(`{"$defs":{`+defs.String()+`},"$ref":"#/$defs/L`+fmt.Sprint(levels)+`"}`), &schema); err != nil {
		panic(err)
	}
	return schema
}

func TestInlineSchemaDefs_StopsAtTheNodeBudget(t *testing.T) {
	schema := sharedRefSchema(40)
	want := jsonOf(t, schema)

	budget := newSchemaRefBudget()
	budget.maxNodes = 64
	out := inlineSchemaDefsWithBudget(schema, budget)

	require.True(t, budget.exceeded, "the budget must trip long before 2^40 nodes")
	assert.JSONEq(t, want, jsonOf(t, out), "an over-budget schema is handed on unresolved, with its $defs")
}

func TestInlineSchemaDefs_StopsAtTheDepthBudget(t *testing.T) {
	var defs strings.Builder
	defs.WriteString(`"L0":{"type":"object","properties":{"leaf":{"type":"string"}}}`)
	for i := 1; i <= 10; i++ {
		fmt.Fprintf(&defs, `,"L%d":{"type":"object","properties":{"next":{"$ref":"#/$defs/L%d"}}}`, i, i-1)
	}
	var schema map[string]any
	require.NoError(t, json.Unmarshal([]byte(`{"$defs":{`+defs.String()+`},"$ref":"#/$defs/L10"}`), &schema))
	want := jsonOf(t, schema)

	budget := newSchemaRefBudget()
	budget.maxNodes = 1_000
	budget.maxDepth = 4
	out := inlineSchemaDefsWithBudget(schema, budget)

	require.True(t, budget.exceeded, "a chain longer than maxDepth must stop resolving")
	assert.JSONEq(t, want, jsonOf(t, out))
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

// A large schema that never expands a $ref must cost nothing: only expansion
// work is budgeted, so a big inline body, a big enum or deep nesting cannot
// push a working schema over the limit.
func TestInlineSchemaDefs_LargeInlineSchemaIsNotBudgeted(t *testing.T) {
	properties := map[string]any{}
	for i := 0; i < 12_000; i++ {
		properties[fmt.Sprintf("p%05d", i)] = map[string]any{"type": "string"}
	}
	schema := map[string]any{
		"type":       "object",
		"properties": properties,
		"$defs":      map[string]any{"unused": map[string]any{"type": "string"}},
	}

	budget := newSchemaRefBudget()
	out := inlineSchemaDefsWithBudget(schema, budget)

	require.False(t, budget.exceeded, "walking a schema that expands nothing must not be budgeted")
	resolved, ok := out.(map[string]any)
	require.True(t, ok)
	assert.Len(t, resolved["properties"], 12_000)
	assert.NotContains(t, resolved, "$defs", "definitions are still stripped from the emitted schema")
}

// Depth counts $ref hops, not structural nesting: a long acyclic chain of
// definitions still resolves as long as each hop is within the budget.
func TestInlineSchemaDefs_LongRefChainResolves(t *testing.T) {
	var defs strings.Builder
	defs.WriteString(`"L0":{"type":"string"}`)
	for i := 1; i <= 40; i++ {
		fmt.Fprintf(&defs, `,"L%d":{"type":"object","properties":{"next":{"$ref":"#/$defs/L%d"}}}`, i, i-1)
	}
	var schema map[string]any
	require.NoError(t, json.Unmarshal([]byte(`{"$defs":{`+defs.String()+`},"$ref":"#/$defs/L40"}`), &schema))

	budget := newSchemaRefBudget()
	out := inlineSchemaDefsWithBudget(schema, budget)

	require.False(t, budget.exceeded, "40 acyclic hops are within the depth budget")
	assert.NotContains(t, jsonOf(t, out), "$ref")
}

// An unreachable definition must not be walked: only what a reachable $ref
// actually pulls in may consume the budget.
func TestInlineSchemaDefs_UnusedDefinitionIsNotWalked(t *testing.T) {
	var unused strings.Builder
	unused.WriteString(`"L0":{"type":"object","properties":{"leaf":{"type":"string"}}}`)
	for i := 1; i <= 40; i++ {
		fmt.Fprintf(&unused, `,"L%d":{"type":"object","properties":{"a":{"$ref":"#/$defs/L%d"},"b":{"$ref":"#/$defs/L%d"}}}`, i, i-1, i-1)
	}
	var schema map[string]any
	raw := `{"$defs":{"unused":{"type":"object","properties":{"a":{"$ref":"#/$defs/L40"},"b":{"$ref":"#/$defs/L40"}}},` +
		unused.String() + `,"reachable":{"type":"string"}},"type":"object","properties":{"leaf":{"$ref":"#/$defs/reachable"}}}`
	require.NoError(t, json.Unmarshal([]byte(raw), &schema))

	budget := newSchemaRefBudget()
	budget.maxNodes = 50
	out := inlineSchemaDefsWithBudget(schema, budget)

	require.False(t, budget.exceeded, "an unreachable definition must not spend the budget")
	assert.NotContains(t, jsonOf(t, out), "$ref")
	assert.NotContains(t, jsonOf(t, out), "$defs")
}

func TestInlineSchemaDefs_ManySharedRefSiblingsStopAtTheBudget(t *testing.T) {
	var defBody strings.Builder
	for i := 0; i < 200; i++ {
		fmt.Fprintf(&defBody, `"f%d":{"type":"string"},`, i)
	}
	defBody.WriteString(`"leaf":{"type":"string"}`)
	var refs strings.Builder
	for i := 0; i < 5_000; i++ {
		fmt.Fprintf(&refs, `"r%04d":{"$ref":"#/$defs/Big"},`, i)
	}
	refs.WriteString(`"tail":{"type":"string"}`)

	var schema map[string]any
	raw := `{"$defs":{"Big":{"type":"object","properties":{` + defBody.String() + `}}},"type":"object","properties":{` + refs.String() + `}}`
	require.NoError(t, json.Unmarshal([]byte(raw), &schema))
	want := jsonOf(t, schema)

	out := inlineSchemaDefs(schema)

	assert.JSONEq(t, want, jsonOf(t, out), "the over-budget schema is handed on whole")
}
