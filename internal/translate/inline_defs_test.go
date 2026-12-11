package translate

import (
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestInlineSchemaDefs_resolvesDefsRef(t *testing.T) {
	in := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"attachment": map[string]any{"$ref": "#/$defs/Attachment"},
		},
		"$defs": map[string]any{
			"Attachment": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"url": map[string]any{"type": "string"},
				},
			},
		},
	}

	out := mustAs[map[string]any](t, inlineSchemaDefs(in, &schemaInlineBudget{}))

	if _, ok := out["$defs"]; ok {
		t.Fatalf("$defs not stripped: %#v", out)
	}
	got := mustAs[map[string]any](t, out["properties"])["attachment"]
	want := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"url": map[string]any{"type": "string"},
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ref not inlined.\n got=%#v\nwant=%#v", got, want)
	}
}

func TestInlineSchemaDefs_resolvesDefinitionsRef(t *testing.T) {
	in := map[string]any{
		"properties": map[string]any{
			"x": map[string]any{"$ref": "#/definitions/Foo"},
		},
		"definitions": map[string]any{
			"Foo": map[string]any{"type": "string"},
		},
	}
	out := mustAs[map[string]any](t, inlineSchemaDefs(in, &schemaInlineBudget{}))
	if _, ok := out["definitions"]; ok {
		t.Fatalf("definitions not stripped")
	}
	got := mustAs[map[string]any](t, out["properties"])["x"]
	want := map[string]any{"type": "string"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got=%#v want=%#v", got, want)
	}
}

func TestInlineSchemaDefs_resolvesNestedRef(t *testing.T) {
	in := map[string]any{
		"properties": map[string]any{
			"outer": map[string]any{"$ref": "#/$defs/Outer"},
		},
		"$defs": map[string]any{
			"Outer": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"inner": map[string]any{"$ref": "#/$defs/Inner"},
				},
			},
			"Inner": map[string]any{"type": "integer"},
		},
	}
	out := mustAs[map[string]any](t, inlineSchemaDefs(in, &schemaInlineBudget{}))
	outer := mustAs[map[string]any](t, mustAs[map[string]any](t, out["properties"])["outer"])
	inner := mustAs[map[string]any](t, outer["properties"])["inner"]
	want := map[string]any{"type": "integer"}
	if !reflect.DeepEqual(inner, want) {
		t.Fatalf("nested ref not inlined: %#v", inner)
	}
}

func TestInlineSchemaDefs_handlesCycle(t *testing.T) {
	in := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"root": map[string]any{"$ref": "#/$defs/Node"},
		},
		"$defs": map[string]any{
			"Node": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"next": map[string]any{"$ref": "#/$defs/Node"},
				},
			},
		},
	}
	// Must not infinite-loop. The inner $ref is left intact when cycle detected.
	out := mustAs[map[string]any](t, inlineSchemaDefs(in, &schemaInlineBudget{}))
	root := mustAs[map[string]any](t, mustAs[map[string]any](t, out["properties"])["root"])
	next := mustAs[map[string]any](t, mustAs[map[string]any](t, root["properties"])["next"])
	if next["$ref"] != "#/$defs/Node" {
		t.Fatalf("expected cyclic $ref preserved, got %#v", next)
	}
}

func TestInlineSchemaDefs_unresolvedRefPreserved(t *testing.T) {
	in := map[string]any{
		"properties": map[string]any{
			"x": map[string]any{"$ref": "#/$defs/Missing"},
		},
		"$defs": map[string]any{
			"Other": map[string]any{"type": "string"},
		},
	}
	out := mustAs[map[string]any](t, inlineSchemaDefs(in, &schemaInlineBudget{}))
	got := mustAs[map[string]any](t, mustAs[map[string]any](t, out["properties"])["x"])
	if got["$ref"] != "#/$defs/Missing" {
		t.Fatalf("unresolved $ref dropped: %#v", got)
	}
}

func TestInlineSchemaDefs_noDefsIsNoop(t *testing.T) {
	in := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"a": map[string]any{"type": "string"},
		},
	}
	out := inlineSchemaDefs(in, &schemaInlineBudget{})
	if !reflect.DeepEqual(out, in) {
		t.Fatalf("no-defs case mutated input: %#v", out)
	}
}

func TestInlineSchemaDefs_resolvesRefWithSiblingKeys(t *testing.T) {
	// Pydantic v2 / OpenAPI 3.1 (and MCP servers built on them, e.g. Intuit
	// QuickBooks) emit a $ref alongside annotation siblings like description
	// or title. Per JSON Schema Draft 7 siblings to $ref are ignored, so the
	// $ref must still be resolved — otherwise $defs gets stripped and the
	// upstream sees an unresolvable reference (Fireworks 400s with
	// "Error resolving schema reference '#/$defs/X'").
	in := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"payment_link_type": map[string]any{
				"$ref":        "#/$defs/PaymentLinkType",
				"description": "Type of payment link",
			},
		},
		"$defs": map[string]any{
			"PaymentLinkType": map[string]any{
				"enum": []any{"link", "ach"},
				"type": "string",
			},
		},
	}
	out := mustAs[map[string]any](t, inlineSchemaDefs(in, &schemaInlineBudget{}))
	if _, ok := out["$defs"]; ok {
		t.Fatalf("$defs not stripped: %#v", out)
	}
	got := mustAs[map[string]any](t, mustAs[map[string]any](t, out["properties"])["payment_link_type"])
	if _, hasRef := got["$ref"]; hasRef {
		t.Fatalf("unresolved $ref remains alongside siblings: %#v", got)
	}
	if got["type"] != "string" {
		t.Fatalf("target type not inlined: %#v", got)
	}
}

func TestInlineSchemaDefs_inlineCopiesNotShares(t *testing.T) {
	// Two refs to the same def should produce independent copies, so a later
	// in-place mutation (e.g. sanitizeOpenAIToolSchema) can't bleed across.
	in := map[string]any{
		"properties": map[string]any{
			"a": map[string]any{"$ref": "#/$defs/T"},
			"b": map[string]any{"$ref": "#/$defs/T"},
		},
		"$defs": map[string]any{
			"T": map[string]any{"type": "array"},
		},
	}
	out := mustAs[map[string]any](t, inlineSchemaDefs(in, &schemaInlineBudget{}))
	a := mustAs[map[string]any](t, mustAs[map[string]any](t, out["properties"])["a"])
	b := mustAs[map[string]any](t, mustAs[map[string]any](t, out["properties"])["b"])
	a["mutated"] = true
	if _, leaked := b["mutated"]; leaked {
		t.Fatalf("inlined refs share underlying map: %#v", b)
	}
}

func TestInlineGeminiSchemaRefs_deepSchemaAllocatesLinearly(t *testing.T) {
	// Error paths are only rendered for errors; building one per node made a
	// deep schema allocate quadratically in its depth.
	key := strings.Repeat("k", 100)
	var node any = map[string]any{"type": "string"}
	for range 2000 {
		node = map[string]any{"type": "object", "properties": map[string]any{key: node}}
	}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	_, err := inlineGeminiSchemaRefs(node, &schemaInlineBudget{})
	runtime.ReadMemStats(&after)
	require.NoError(t, err)
	assert.Less(t, after.TotalAlloc-before.TotalAlloc, uint64(16<<20))
}

func TestInlineGeminiSchemaRefs_errorsNameTheReferencePath(t *testing.T) {
	in := map[string]any{
		"properties": map[string]any{
			"list": map[string]any{"items": []any{map[string]any{"$ref": "#/$defs/Missing"}}},
		},
		"$defs": map[string]any{"Other": map[string]any{"type": "string"}},
	}
	_, err := inlineGeminiSchemaRefs(in, &schemaInlineBudget{})
	require.ErrorIs(t, err, ErrGeminiSchemaIncompatible)
	assert.Contains(t, err.Error(), `at $.properties.list.items[0]: unresolved reference "#/$defs/Missing"`)
}

func TestSchemaInlineBudget_wideDefinitionStopsBeforeAllocating(t *testing.T) {
	wide := make(map[string]any, 200_000)
	for i := range 200_000 {
		wide["p"+strconv.Itoa(i)] = map[string]any{"type": "string"}
	}
	budget := schemaInlineBudget{nodes: maxSchemaInlineNodes - 10}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	_, ok := budget.copyWithin(map[string]any{"type": "object", "properties": wide}, atKeywords, 0)
	runtime.ReadMemStats(&after)
	assert.False(t, ok)
	assert.Less(t, after.TotalAlloc-before.TotalAlloc, uint64(1<<20))
}
