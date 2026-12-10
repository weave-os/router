package translate

import (
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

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
// reference, so the resolved tree holds on the order of fanOut^levels copies.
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
	shape := sharedDefSchema(4, 7)

	start := time.Now()
	out := mustAs[map[string]any](t, inlineSchemaDefs(shape))
	elapsed := time.Since(start)

	if elapsed > time.Second {
		t.Fatalf("inlining a pathological schema took %v; it must short-circuit on the budget", elapsed)
	}
	if got := countSchemaNodes(out); got > maxSchemaRefNodes {
		t.Fatalf("expansion not bounded: %d nodes > budget %d", got, maxSchemaRefNodes)
	}
	if _, ok := out["$defs"]; !ok {
		t.Fatal("an over-budget schema is returned unresolved: $defs must stay so the $refs remain resolvable")
	}
}

func TestInlineSchemaDefs_BoundsDeepRefChain(t *testing.T) {
	defs := map[string]any{"N0": map[string]any{"type": "string"}}
	previous := "N0"
	for level := 1; level <= maxSchemaRefDepth+20; level++ {
		name := "N" + strconv.Itoa(level)
		defs[name] = map[string]any{"$ref": "#/$defs/" + previous}
		previous = name
	}
	shape := map[string]any{
		"type":  "object",
		"items": map[string]any{"$ref": "#/$defs/" + previous},
		"$defs": defs,
	}

	out := mustAs[map[string]any](t, inlineSchemaDefs(shape))
	if _, ok := out["$defs"]; !ok {
		t.Fatalf("an over-deep ref chain must be left unresolved with $defs intact")
	}
}

func TestInlineSchemaDefs_StillInlinesWithinBudget(t *testing.T) {
	shape := sharedDefSchema(3, 3)

	out := mustAs[map[string]any](t, inlineSchemaDefs(shape))

	if _, ok := out["$defs"]; ok {
		t.Fatalf("a within-budget schema must still inline; $defs remained")
	}
	if got := countSchemaNodes(out); got > maxSchemaRefNodes {
		t.Fatalf("within-budget inline produced %d nodes", got)
	}
}

// An empty (or non-map) $defs/definitions key carries no references, so it
// must not be read as "inlining failed". A schema that declares an empty
// definitions table is otherwise valid and must keep its parameters.
func TestInlineSchemaDefs_EmptyDefinitionsStillInlines(t *testing.T) {
	shape := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"name": map[string]any{"type": "string"},
		},
		"$defs": map[string]any{},
	}

	out := mustAs[map[string]any](t, inlineSchemaDefs(shape))
	if _, ok := out["$defs"]; ok {
		t.Fatal("an empty $defs table must be stripped, not treated as unresolved")
	}
	props := mustAs[map[string]any](t, out["properties"])
	if _, ok := props["name"]; !ok {
		t.Fatal("the schema's properties must survive an empty $defs table")
	}

	// The OpenAI emitters drop parameters when inlining fails; an empty table
	// must not trigger that path.
	params := inlineOpenAIToolParams(shape, newSchemaRefBudget())
	if params == nil {
		t.Fatal("a schema with only an empty $defs table must keep its parameters")
	}
}

// A tool parameter may legitimately be named `definitions` (or `$defs`). Only
// the root definitions tables are inlined away; a property with that name is
// a field, not a schema keyword, and must survive the walk.
func TestInlineSchemaDefs_PropertyNamedDefinitionsSurvives(t *testing.T) {
	shape := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"definitions": map[string]any{"type": "string"},
			"a":           map[string]any{"$ref": "#/$defs/Used"},
		},
		"$defs": map[string]any{"Used": map[string]any{"type": "integer"}},
	}

	out := mustAs[map[string]any](t, inlineSchemaDefs(shape))
	if _, ok := out["$defs"]; ok {
		t.Fatal("the root $defs table must still be stripped")
	}
	props := mustAs[map[string]any](t, out["properties"])
	def, ok := props["definitions"]
	if !ok {
		t.Fatalf("a property named `definitions` was dropped: %#v", props)
	}
	if mustAs[map[string]any](t, def)["type"] != "string" {
		t.Fatalf("a property named `definitions` was altered: %#v", def)
	}
	if mustAs[map[string]any](t, props["a"])["type"] != "integer" {
		t.Fatalf("the sibling $ref must still inline: %#v", props["a"])
	}
}

func TestInlineSchemaDefs_UnusedDefinitionsDoNotSpendBudget(t *testing.T) {
	large := map[string]any{"type": "object", "properties": map[string]any{}}
	props := mustAs[map[string]any](t, large["properties"])
	for i := 0; i < maxSchemaRefNodes; i++ {
		props["p"+strconv.Itoa(i)] = map[string]any{"type": "string"}
	}
	shape := map[string]any{
		"type":       "object",
		"properties": map[string]any{"a": map[string]any{"$ref": "#/$defs/Used"}},
		"$defs": map[string]any{
			"Used":   map[string]any{"type": "string"},
			"Unused": large,
		},
	}

	out := mustAs[map[string]any](t, inlineSchemaDefs(shape))
	if _, ok := out["$defs"]; ok {
		t.Fatalf("an unused large definition must not push a small schema over budget")
	}
	got := mustAs[map[string]any](t, mustAs[map[string]any](t, out["properties"])["a"])
	if got["type"] != "string" {
		t.Fatalf("the referenced definition must still inline: %#v", got)
	}
}

func TestInlineSchemaDefs_LargeOrdinarySchemaStillInlines(t *testing.T) {
	properties := map[string]any{}
	for i := 0; i < maxSchemaRefNodes*3; i++ {
		properties["p"+strconv.Itoa(i)] = map[string]any{"type": "string"}
	}
	shape := map[string]any{
		"type":       "object",
		"properties": properties,
		"$defs":      map[string]any{"T": map[string]any{"type": "string"}},
	}

	out := mustAs[map[string]any](t, inlineSchemaDefs(shape))
	if _, ok := out["$defs"]; ok {
		t.Fatalf("a schema far larger than the ref budget, but with no $ref use, must still inline")
	}
	if got := countSchemaNodes(out); got < maxSchemaRefNodes*3 {
		t.Fatalf("the large ordinary schema was truncated: %d nodes", got)
	}
}

func TestInlineGeminiSchemaRefs_RefusesUnboundedExpansion(t *testing.T) {
	shape := sharedDefSchema(4, 7)

	start := time.Now()
	_, err := inlineGeminiSchemaRefs(shape)
	elapsed := time.Since(start)

	if elapsed > time.Second {
		t.Fatalf("inlining a pathological schema took %v; it must short-circuit on the budget", elapsed)
	}
	require.Error(t, err)
	require.ErrorIs(t, err, ErrGeminiSchemaIncompatible)
	require.True(t, IsIntrinsicallyIncompatible(err), "over-budget schema must be intrinsically incompatible")
}

func TestInlineGeminiSchemaRefs_StillInlinesWithinBudget(t *testing.T) {
	shape := sharedDefSchema(3, 2)

	out, err := inlineGeminiSchemaRefs(shape)

	require.NoError(t, err)
	outMap := mustAs[map[string]any](t, out)
	if _, ok := outMap["$defs"]; ok {
		t.Fatalf("a within-budget schema must still inline; $defs remained")
	}
}

func TestInlineGeminiSchemaRefs_LargeOrdinarySchemaKeepsParameters(t *testing.T) {
	properties := map[string]any{}
	for i := 0; i < maxSchemaRefNodes*3; i++ {
		properties["p"+strconv.Itoa(i)] = map[string]any{"type": "string"}
	}
	shape := map[string]any{"type": "object", "properties": properties}

	clean, err := sanitizeSchemaForGemini(shape)

	require.NoError(t, err, "a large ordinary schema with no $ref must not lose its parameters")
	require.NotNil(t, clean)
}
func TestInlineSchemaDefsBudget_SharedAcrossTools(t *testing.T) {
	budget := newSchemaRefBudget()
	shape := sharedDefSchema(4, 5)

	spent := 0
	for i := 0; i < 200; i++ {
		before := budget.remaining
		out := mustAs[map[string]any](t, inlineSchemaDefsBudget(shape, budget))
		spent += before - budget.remaining
		if budget.exceeded {
			if _, ok := out["$defs"]; !ok {
				t.Fatal("once the shared budget is exhausted a schema must be returned resolved-as-given")
			}
			break
		}
	}
	if !budget.exceeded {
		t.Fatalf("a request of many shared-definition tools must exhaust one shared budget (spent=%d)", spent)
	}
	if spent > maxSchemaRefNodes {
		t.Fatalf("shared budget overspent: %d > %d", spent, maxSchemaRefNodes)
	}
}

// An OpenAI-family target rejects a schema whose $refs no longer resolve, so
// the OpenAI emitters drop the parameters when the inlining budget is spent.
// The Codex converter instead keeps the request native.
func TestInlineOpenAIToolParams_OverBudgetDropsParameters(t *testing.T) {
	shape := sharedDefSchema(4, 7)

	if got := inlineOpenAIToolParams(shape, newSchemaRefBudget()); got != nil {
		t.Fatalf("an over-budget OpenAI schema must degrade to no parameters, got %#v", got)
	}

	small := sharedDefSchema(3, 2)
	resolved := mustAs[map[string]any](t, inlineOpenAIToolParams(small, newSchemaRefBudget()))
	if _, ok := resolved["$defs"]; ok {
		t.Fatal("a within-budget OpenAI schema must inline with $defs stripped")
	}
}
