package translate

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"weave-os/router/internal/jsonpath"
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

	raw, err := inlineSchemaDefs(in)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	out := mustAs[map[string]any](t, raw)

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
	raw, err := inlineSchemaDefs(in)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	out := mustAs[map[string]any](t, raw)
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
	raw, err := inlineSchemaDefs(in)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	out := mustAs[map[string]any](t, raw)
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
	raw, err := inlineSchemaDefs(in)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	out := mustAs[map[string]any](t, raw)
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
	raw, err := inlineSchemaDefs(in)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	out := mustAs[map[string]any](t, raw)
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
	out, err := inlineSchemaDefs(in)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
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
	raw, err := inlineSchemaDefs(in)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	out := mustAs[map[string]any](t, raw)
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
	raw, err := inlineSchemaDefs(in)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	out := mustAs[map[string]any](t, raw)
	a := mustAs[map[string]any](t, mustAs[map[string]any](t, out["properties"])["a"])
	b := mustAs[map[string]any](t, mustAs[map[string]any](t, out["properties"])["b"])
	a["mutated"] = true
	if _, leaked := b["mutated"]; leaked {
		t.Fatalf("inlined refs share underlying map: %#v", b)
	}
}

func diamondRefBombSchema(levels int) map[string]any {
	defs := make(map[string]any, levels+1)
	defs["d0"] = map[string]any{"type": "string"}
	for i := 1; i <= levels; i++ {
		prev := fmt.Sprintf("#/$defs/d%d", i-1)
		defs[fmt.Sprintf("d%d", i)] = map[string]any{
			"type": "object",
			"properties": map[string]any{
				"a": map[string]any{"$ref": prev},
				"b": map[string]any{"$ref": prev},
			},
		}
	}
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"root": map[string]any{"$ref": fmt.Sprintf("#/$defs/d%d", levels)},
		},
		"$defs": defs,
	}
}

func TestInlineSchemaDefs_refBombStopsAtBudget(t *testing.T) {
	in := diamondRefBombSchema(30)
	start := time.Now()
	out, err := inlineSchemaDefs(in)
	elapsed := time.Since(start)
	if !errors.Is(err, ErrSchemaInlineBudgetExceeded) {
		t.Fatalf("expected ErrSchemaInlineBudgetExceeded, got %v", err)
	}
	if elapsed > time.Second {
		t.Fatalf("ref bomb took too long: %v", elapsed)
	}
	outMap := mustAs[map[string]any](t, out)
	if _, hasDefs := outMap["$defs"]; !hasDefs {
		t.Fatalf("expected original $defs preserved on budget exhaustion")
	}
}

func TestInlineSchemaDefs_diamondUnderBudgetStillInlines(t *testing.T) {
	in := diamondRefBombSchema(5)
	raw, err := inlineSchemaDefs(in)
	if err != nil {
		t.Fatalf("expected small diamond to inline, got %v", err)
	}
	out := mustAs[map[string]any](t, raw)
	if _, hasDefs := out["$defs"]; hasDefs {
		t.Fatalf("$defs not stripped: %#v", out)
	}
	if schemaContainsDefinitionsOrRefs(out) {
		t.Fatalf("expected all refs inlined")
	}
}

func TestSanitizeSchemaForGemini_refBombReturnsIncompatible(t *testing.T) {
	in := diamondRefBombSchema(30)
	start := time.Now()
	_, err := sanitizeSchemaForGemini(in)
	elapsed := time.Since(start)
	if !errors.Is(err, ErrGeminiSchemaIncompatible) {
		t.Fatalf("expected ErrGeminiSchemaIncompatible, got %v", err)
	}
	if elapsed > time.Second {
		t.Fatalf("gemini ref bomb took too long: %v", elapsed)
	}
}

func TestBuildOpenAIToolsFromAnthropic_refBombReturnsBudgetError(t *testing.T) {
	bomb := diamondRefBombSchema(25)
	tools := make([]map[string]any, openAIMaxTools)
	for i := range tools {
		tools[i] = map[string]any{
			"name":         fmt.Sprintf("bomb_%d", i),
			"description":  "test",
			"input_schema": bomb,
		}
	}
	raw, err := json.Marshal(tools)
	if err != nil {
		t.Fatalf("marshal tools: %v", err)
	}
	start := time.Now()
	_, err = buildOpenAIToolsFromAnthropic(jsonpath.ParseBytes(raw))
	elapsed := time.Since(start)
	if !errors.Is(err, ErrSchemaInlineBudgetExceeded) {
		t.Fatalf("expected ErrSchemaInlineBudgetExceeded, got %v", err)
	}
	if elapsed > time.Second {
		t.Fatalf("buildOpenAIToolsFromAnthropic took too long: %v", elapsed)
	}
}

func TestResponsesFunctionToolsFragment_refBombReturnsBudgetError(t *testing.T) {
	bombRaw, err := json.Marshal(diamondRefBombSchema(25))
	if err != nil {
		t.Fatalf("marshal bomb: %v", err)
	}
	start := time.Now()
	_, err = responsesFunctionToolsFragment([]responsesFunctionTool{
		{
			name:   "bomb",
			schema: jsonpath.ParseBytes(bombRaw),
		},
	})
	elapsed := time.Since(start)
	if !errors.Is(err, ErrSchemaInlineBudgetExceeded) {
		t.Fatalf("expected ErrSchemaInlineBudgetExceeded, got %v", err)
	}
	if elapsed > time.Second {
		t.Fatalf("responsesFunctionToolsFragment took too long: %v", elapsed)
	}
}

func TestPortableCodexResponses_refBombMarksNativeOnly(t *testing.T) {
	body, err := json.Marshal(map[string]any{
		"model": "gpt-5.4",
		"input": "hello",
		"tools": []map[string]any{
			{
				"type":       "function",
				"name":       "bomb",
				"parameters": diamondRefBombSchema(25),
			},
		},
	})
	if err != nil {
		t.Fatalf("marshal body: %v", err)
	}
	start := time.Now()
	conv, err := convertPortableCodexResponses(body, false)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !conv.Requirements.NativeOnly {
		t.Fatalf("expected ref bomb tool schema to mark conversion NativeOnly")
	}
	if elapsed > time.Second {
		t.Fatalf("convertPortableCodexResponses took too long: %v", elapsed)
	}
}

func TestInlineSchemaDefs_largeStringRefExpansionStopsAtByteBudget(t *testing.T) {
	props := make(map[string]any, 16)
	for i := range 16 {
		props[fmt.Sprintf("p%d", i)] = map[string]any{"$ref": "#/$defs/Big"}
	}
	schema := map[string]any{
		"type":       "object",
		"properties": props,
		"$defs": map[string]any{
			"Big": map[string]any{
				"type":        "string",
				"description": strings.Repeat("a", 512<<10),
			},
		},
	}

	got, err := inlineSchemaDefs(schema)
	if !errors.Is(err, ErrSchemaInlineBudgetExceeded) {
		t.Fatalf("expected ErrSchemaInlineBudgetExceeded, got %v", err)
	}
	if !schemaContainsDefinitionsOrRefs(got) {
		t.Fatalf("expected original schema with $defs/$ref on byte budget exhaustion")
	}

	_, geminiErr := sanitizeSchemaForGemini(schema)
	if !errors.Is(geminiErr, ErrGeminiSchemaIncompatible) {
		t.Fatalf("expected ErrGeminiSchemaIncompatible for large string expansion, got %v", geminiErr)
	}
}

func TestGeminiBuildersRejectOverBudgetInsteadOfDroppingParameters(t *testing.T) {
	schema := `{"type":"object","description":"` + strings.Repeat("<", 1500000) + `"}`
	tools := `[{"name":"first","input_schema":` + schema + `},{"name":"later","input_schema":{"type":"object"}}]`
	fragment, err := buildGeminiToolsFragmentFromAnthropic(jsonpath.Parse(tools))
	if fragment != nil || !IsIntrinsicallyIncompatible(err) || !errors.Is(err, ErrSchemaInlineBudgetExceeded) {
		t.Fatalf("unexpected Anthropic result: %d bytes, %v", len(fragment), err)
	}
	fragment, err = buildGeminiToolsFragment([]byte(`[{"function":{"name":"first","parameters":` + schema + `}},{"function":{"name":"later","parameters":{"type":"object"}}}]`))
	if fragment != nil || !IsIntrinsicallyIncompatible(err) || !errors.Is(err, ErrSchemaInlineBudgetExceeded) {
		t.Fatalf("unexpected OpenAI result: %d bytes, %v", len(fragment), err)
	}
}

func inlineSchemaDefs(node any) (any, error) {
	return inlineSchemaDefsWithBudget(node, newSchemaInlineBudget())
}

func sanitizeSchemaForGemini(v any) (any, error) {
	return sanitizeSchemaForGeminiWithBudget(v, newSchemaInlineBudget())
}

func TestGeminiBudgetExhaustionRejectsLaterPlainSchema(t *testing.T) {
	budget := newRequestSchemaInlineBudget()
	budget.remainingNodes = 2
	schema := map[string]any{"type": "object"}
	if _, err := budget.geminiParameters(schema, "first"); err != nil {
		t.Fatal(err)
	}
	if _, err := budget.geminiParameters(schema, "later"); !errors.Is(err, ErrSchemaInlineBudgetExceeded) {
		t.Fatalf("expected request budget failure, got %v", err)
	}
}
