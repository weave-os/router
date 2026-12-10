package translate

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestSchemaRefBudgetRecoversAfterFailure(t *testing.T) {
	for name, inline := range map[string]func(any, *schemaRefBudget) (any, error){
		"openai": func(v any, b *schemaRefBudget) (any, error) { return inlineSchemaDefs(v, b), nil },
		"gemini": inlineGeminiSchemaRefs,
	} {
		t.Run(name, func(t *testing.T) {
			budget := newSchemaRefBudget()
			_, _ = inline(largeRefSchema(schemaRefMaxNodes), budget)
			require.True(t, budget.exceeded)
			require.Zero(t, budget.remaining)
			plain := map[string]any{"type": "object", "properties": map[string]any{"value": map[string]any{"type": "string"}}}
			out, err := inline(plain, budget)
			require.NoError(t, err)
			require.Equal(t, plain, out)
			require.False(t, budget.exceeded, "failure belongs to the current schema")
			require.Zero(t, budget.remaining, "the request allowance must not reset")
			_, _ = inline(largeRefSchema(1), budget)
			require.True(t, budget.exceeded, "later refs must still respect the exhausted allowance")
			unused := map[string]any{"type": "object", "$defs": map[string]any{"Unused": map[string]any{"type": "string"}}}
			out, err = inline(unused, budget)
			require.NoError(t, err)
			require.Equal(t, map[string]any{"type": "object"}, out)
			require.False(t, budget.exceeded)
		})
	}
}

func TestSchemaRefBudgetRetainsAllowanceAfterDepthFailure(t *testing.T) {
	for name, inline := range map[string]func(any, *schemaRefBudget) (any, error){
		"openai": func(v any, b *schemaRefBudget) (any, error) { return inlineSchemaDefs(v, b), nil },
		"gemini": inlineGeminiSchemaRefs,
	} {
		t.Run(name, func(t *testing.T) {
			var deep any = map[string]any{"type": "string"}
			for range schemaRefMaxDepth + 2 {
				deep = map[string]any{"items": deep}
			}
			budget := newSchemaRefBudget()
			_, _ = inline(map[string]any{"$ref": "#/$defs/Deep", "$defs": map[string]any{"Deep": deep}}, budget)
			require.True(t, budget.exceeded)
			remaining := budget.remaining
			require.Positive(t, remaining)
			out, err := inline(map[string]any{"$ref": "#/$defs/T", "$defs": map[string]any{"T": map[string]any{"type": "string"}}}, budget)
			require.NoError(t, err)
			require.Equal(t, map[string]any{"type": "string"}, out)
			require.False(t, budget.exceeded)
			require.Less(t, budget.remaining, remaining)
		})
	}
}

func TestGeminiToolEmissionPreservesParametersAfterBudgetFailure(t *testing.T) {
	tools := []any{}
	for i, schema := range []any{largeRefSchema(schemaRefMaxNodes), map[string]any{"type": "object", "properties": map[string]any{"value": map[string]any{"type": "string"}}}} {
		tools = append(tools, map[string]any{"type": "function", "function": map[string]any{"name": fmt.Sprintf("tool_%d", i), "parameters": schema}})
	}
	body, err := json.Marshal(map[string]any{"tools": tools})
	require.NoError(t, err)
	jw := newJSONWriter()
	jw.Obj()
	require.NoError(t, writeGeminiToolsFromOpenAI(jw, body))
	jw.EndObj()
	declarations := gjson.GetBytes(jw.Bytes(), "tools.0.functionDeclarations")
	require.Len(t, declarations.Array(), 2)
	require.False(t, declarations.Get("0.parameters").Exists())
	require.Equal(t, "string", declarations.Get("1.parameters.properties.value.type").Str)
}

func TestPortableCodexSchemaBudgetReportsCurrentFailure(t *testing.T) {
	tools := []any{}
	for i, schema := range []any{largeRefSchema(schemaRefMaxNodes), map[string]any{"$ref": "#/$defs/Missing"}} {
		tools = append(tools, map[string]any{"type": "function", "name": fmt.Sprintf("tool_%d", i), "parameters": schema})
	}
	body, err := json.Marshal(map[string]any{"model": "auto", "tools": tools, "input": "hello"})
	require.NoError(t, err)
	conversion, err := convertPortableCodexResponses(body, false, newSchemaRefBudget())
	require.NoError(t, err)
	require.True(t, conversion.Requirements.NativeOnly)
	codes := map[string]string{}
	for _, report := range conversion.Report {
		codes[report.Path] = report.Code
	}
	require.Equal(t, "responses_function_schema_budget_exceeded", codes["tools.0.parameters"])
	require.Equal(t, "responses_function_schema_native_only", codes["tools.1.parameters"])
}
