package translate

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/tidwall/gjson"
)

func billionLaughsSchema(levels int) map[string]any {
	defs := map[string]any{}
	for i := 0; i < levels; i++ {
		next := fmt.Sprintf("#/$defs/L%d", i+1)
		defs[fmt.Sprintf("L%d", i)] = map[string]any{
			"type": "object",
			"properties": map[string]any{
				"left":  map[string]any{"$ref": next},
				"right": map[string]any{"$ref": next},
			},
		}
	}
	defs[fmt.Sprintf("L%d", levels)] = map[string]any{"type": "string"}
	return map[string]any{
		"type":       "object",
		"properties": map[string]any{"root": map[string]any{"$ref": "#/$defs/L0"}},
		"$defs":      defs,
	}
}

func TestInlineSchemaDefs_boundsBillionLaughs(t *testing.T) {
	in := billionLaughsSchema(48)

	done := make(chan any, 1)
	go func() { done <- inlineSchemaDefs(in, newSchemaRefBudget()) }()

	select {
	case out := <-done:
		if !reflect.DeepEqual(out, in) {
			t.Fatalf("over-budget schema must be returned unresolved")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("inlining an exponentially-expanding schema did not return promptly")
	}
}

func TestInlineSchemaDefs_depthLimitLeavesUnresolved(t *testing.T) {
	defs := map[string]any{}
	for i := 0; i < schemaRefMaxDepth+5; i++ {
		defs[fmt.Sprintf("D%d", i)] = map[string]any{
			"type":       "object",
			"properties": map[string]any{"next": map[string]any{"$ref": fmt.Sprintf("#/$defs/D%d", i+1)}},
		}
	}
	defs[fmt.Sprintf("D%d", schemaRefMaxDepth+5)] = map[string]any{"type": "string"}
	in := map[string]any{
		"type":       "object",
		"properties": map[string]any{"root": map[string]any{"$ref": "#/$defs/D0"}},
		"$defs":      defs,
	}
	if out := inlineSchemaDefs(in, newSchemaRefBudget()); !reflect.DeepEqual(out, in) {
		t.Fatalf("a schema deeper than the cap must be returned unresolved")
	}
}

func TestInlineSchemaDefs_smallSchemaStillInlines(t *testing.T) {
	in := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"a": map[string]any{"$ref": "#/$defs/T"},
			"b": map[string]any{"$ref": "#/$defs/T"},
		},
		"$defs": map[string]any{"T": map[string]any{"type": "array"}},
	}
	out, ok := inlineSchemaDefs(in, newSchemaRefBudget()).(map[string]any)
	if !ok {
		t.Fatalf("small schema should inline")
	}
	if _, hasDefs := out["$defs"]; hasDefs {
		t.Fatalf("$defs should be stripped once refs are inlined: %#v", out)
	}
	props, ok := out["properties"].(map[string]any)
	if !ok {
		t.Fatalf("properties is %T, want object", out["properties"])
	}
	for _, key := range []string{"a", "b"} {
		ref, ok := props[key].(map[string]any)
		if !ok {
			t.Fatalf("ref %q is %T, want object", key, props[key])
		}
		if got := ref["type"]; got != "array" {
			t.Fatalf("ref %q not inlined: %#v", key, ref)
		}
	}
}

func TestInlineGeminiSchemaRefs_boundsBillionLaughs(t *testing.T) {
	in := billionLaughsSchema(48)

	done := make(chan error, 1)
	go func() {
		_, err := inlineGeminiSchemaRefs(in, newSchemaRefBudget())
		done <- err
	}()

	select {
	case err := <-done:
		if !errors.Is(err, ErrGeminiSchemaIncompatible) {
			t.Fatalf("expected ErrGeminiSchemaIncompatible for an over-budget schema, got %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("inlining an exponentially-expanding Gemini schema did not return promptly")
	}
}

func largeRefSchema(fieldCount int) map[string]any {
	properties := make(map[string]any, fieldCount)
	for i := range fieldCount {
		properties[fmt.Sprintf("field_%d", i)] = map[string]any{"type": "string"}
	}
	return map[string]any{
		"type":       "object",
		"properties": map[string]any{"root": map[string]any{"$ref": "#/$defs/Large"}},
		"$defs": map[string]any{
			"Large": map[string]any{"type": "object", "properties": properties},
		},
	}
}

func TestOpenAIToolEmissionSharesOneSchemaRefBudgetPerRequest(t *testing.T) {
	tools := make([]any, 2)
	for i := range tools {
		tools[i] = map[string]any{
			"name":         fmt.Sprintf("tool_%d", i),
			"input_schema": largeRefSchema(3000),
		}
	}
	body, err := json.Marshal(map[string]any{"tools": tools})
	if err != nil {
		t.Fatal(err)
	}

	jw := newJSONWriter()
	jw.Obj()
	writeOpenAIToolsFromAnthropic(jw, body)
	jw.EndObj()
	out := string(jw.Bytes())

	first := gjson.Get(out, "tools.0.function.parameters")
	second := gjson.Get(out, "tools.1.function.parameters")
	if !first.Exists() || !second.Exists() {
		t.Fatalf("both tools must be emitted: first=%t second=%t", first.Exists(), second.Exists())
	}
	if first.Get("$defs").Exists() {
		t.Fatalf("the first tool fits the shared budget and must be inlined")
	}
	if !second.Get("$defs").Exists() {
		t.Fatalf("the second tool must fall back unresolved after the shared budget is exhausted")
	}
}
