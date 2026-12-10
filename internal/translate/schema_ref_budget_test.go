// A tool schema reaches the router as client-authored JSON Schema. The
// cross-format emitters inline the $defs/definitions a $ref points at, and
// that inlining is multiplicative: a definition referenced from many sites is
// copied once per site. A small request can therefore expand to an arbitrarily
// large tree and pin the process on memory and CPU before any provider is
// contacted. These tests pin the budget that refuses that expansion while
// leaving ordinary schemas inlining exactly as before.
//
// The original unbounded resolver (main, 88a0fc272) is a billion-laughs: a
// ~2 KB schema with four shared children nested ten deep expands to ~14.7M
// nodes and takes seconds to inline, and each added level multiplies it.

package translate

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func countSchemaNodes(node any) int {
	switch v := node.(type) {
	case map[string]any:
		n := 1
		for _, c := range v {
			n += countSchemaNodes(c)
		}
		return n
	case []any:
		n := 1
		for _, c := range v {
			n += countSchemaNodes(c)
		}
		return n
	default:
		return 1
	}
}

// sharedDefSchema builds a schema whose definitions reference a shared child
// definition fanOut times, nested to levels. Inlining copies the child once per
// reference, so the resolved tree holds on the order of fanOut^levels copies —
// a small request that expands to an arbitrarily large one.
func sharedDefSchema(fanOut, levels int) map[string]any {
	defs := map[string]any{
		"Leaf": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"value": map[string]any{"type": "string"},
			},
		},
	}
	previous := "Leaf"
	for level := 0; level < levels; level++ {
		name := "Level" + string(rune('A'+level))
		properties := map[string]any{}
		for i := 0; i < fanOut; i++ {
			properties["child"+string(rune('a'+i))] = map[string]any{"$ref": "#/$defs/" + previous}
		}
		defs[name] = map[string]any{"type": "object", "properties": properties}
		previous = name
	}
	return map[string]any{
		"type":       "object",
		"properties": map[string]any{"root": map[string]any{"$ref": "#/$defs/" + previous}},
		"$defs":      defs,
	}
}

func TestInlineSchemaDefs_RefusesUnboundedExpansion(t *testing.T) {
	// 4^7 = 16384 leaf copies, comfortably past maxSchemaRefNodes.
	in := sharedDefSchema(4, 7)

	start := time.Now()
	out := mustAs[map[string]any](t, inlineSchemaDefs(in))
	elapsed := time.Since(start)

	if elapsed > time.Second {
		t.Fatalf("inlining a pathological schema took %v; it must short-circuit on the budget", elapsed)
	}
	if got := countSchemaNodes(out); got > maxSchemaRefNodes {
		t.Fatalf("expansion not bounded: %d nodes > budget %d", got, maxSchemaRefNodes)
	}
	// The budget is spent before the tree can grow, so the resolver leaves the
	// schema untouched and the caller keeps the native-only fallback available.
	if _, ok := out["$defs"]; !ok {
		t.Fatalf("over-budget schema should be left unresolved with $defs intact (got %d nodes)", countSchemaNodes(out))
	}
}

func TestInlineSchemaDefs_BoundsDeepChain(t *testing.T) {
	defs := map[string]any{"End": map[string]any{"type": "string"}}
	previous := "End"
	for level := 0; level < maxSchemaRefDepth+20; level++ {
		name := "N" + string(rune('a'+level%26)) + string(rune('a'+level/26))
		defs[name] = map[string]any{"$ref": "#/$defs/" + previous}
		previous = name
	}
	in := map[string]any{
		"type":  "object",
		"items": map[string]any{"$ref": "#/$defs/" + previous},
		"$defs": defs,
	}

	out := mustAs[map[string]any](t, inlineSchemaDefs(in))
	if _, ok := out["$defs"]; !ok {
		t.Fatalf("over-deep schema should be left unresolved (got %d nodes)", countSchemaNodes(out))
	}
}

func TestInlineSchemaDefs_StillInlinesWithinBudget(t *testing.T) {
	in := sharedDefSchema(3, 3)

	out := mustAs[map[string]any](t, inlineSchemaDefs(in))

	if _, ok := out["$defs"]; ok {
		t.Fatalf("a within-budget schema must still inline; $defs remained")
	}
	if got := countSchemaNodes(out); got > maxSchemaRefNodes {
		t.Fatalf("within-budget inline produced %d nodes", got)
	}
}

func TestInlineGeminiSchemaRefs_RefusesUnboundedExpansion(t *testing.T) {
	in := sharedDefSchema(4, 7)

	start := time.Now()
	_, err := inlineGeminiSchemaRefs(in)
	elapsed := time.Since(start)

	if elapsed > time.Second {
		t.Fatalf("inlining a pathological schema took %v; it must short-circuit on the budget", elapsed)
	}
	require.Error(t, err)
	require.ErrorIs(t, err, ErrGeminiSchemaIncompatible)
	require.True(t, IsIntrinsicallyIncompatible(err), "over-budget schema must be intrinsically incompatible")
}

func TestInlineGeminiSchemaRefs_StillInlinesWithinBudget(t *testing.T) {
	in := sharedDefSchema(3, 2)

	out, err := inlineGeminiSchemaRefs(in)

	require.NoError(t, err)
	outMap := mustAs[map[string]any](t, out)
	if _, ok := outMap["$defs"]; ok {
		t.Fatalf("a within-budget schema must still inline; $defs remained")
	}
}
