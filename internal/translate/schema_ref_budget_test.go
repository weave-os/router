package translate_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// Inlining a tool schema's $refs copies a definition at every reference.
// These tests pin that one request's inlining stays bounded on every route
// that inlines, however the schema is shaped, and that each route then falls
// back the way it already does for schemas it cannot inline.

const stringLeaf = `{"type":"string"}`

func toolSchema(rootRef string, defs map[string]json.RawMessage) string {
	raw, err := json.Marshal(map[string]any{
		"type":       "object",
		"properties": map[string]any{"root": map[string]any{"$ref": rootRef}},
		"$defs":      defs,
	})
	if err != nil {
		panic(err)
	}
	return string(raw)
}

func refTo(name string) string { return fmt.Sprintf(`{"$ref":"#/$defs/%s"}`, name) }

// fanOutSchema's definitions each reference the next one twice, so inlining
// copies leaf 2^depth times.
func fanOutSchema(depth int, leaf string) string {
	defs := make(map[string]json.RawMessage, depth+1)
	fanOutDefinitions(defs, depth, leaf)
	return toolSchema("#/$defs/d0", defs)
}

func fanOutDefinitions(defs map[string]json.RawMessage, depth int, leaf string) {
	for i := range depth {
		next := refTo(fmt.Sprintf("d%d", i+1))
		defs[fmt.Sprintf("d%d", i)] = json.RawMessage(`{"type":"object","properties":{"a":` + next + `,"b":` + next + `}}`)
	}
	defs[fmt.Sprintf("d%d", depth)] = json.RawMessage(leaf)
}

func chainDefinitions(defs map[string]json.RawMessage, prefix string, length int) {
	for i := range length {
		defs[fmt.Sprintf("%s%d", prefix, i)] = json.RawMessage(`{"type":"object","properties":{"next":` + refTo(fmt.Sprintf("%s%d", prefix, i+1)) + `}}`)
	}
	defs[fmt.Sprintf("%s%d", prefix, length)] = json.RawMessage(stringLeaf)
}

// chainSchema's definitions each reference the next one once, so inlining
// nests the schema two levels deeper per definition.
func chainSchema(length int) string {
	defs := map[string]json.RawMessage{}
	chainDefinitions(defs, "c", length)
	return toolSchema("#/$defs/c0", defs)
}

// catalogSchema references one small definition next to a large catalog of
// definitions nothing references.
func catalogSchema(catalog int) string {
	defs := map[string]json.RawMessage{"Small": json.RawMessage(`{"type":"object","properties":{"name":{"type":"string"}}}`)}
	chainDefinitions(defs, "c", catalog)
	return toolSchema("#/$defs/Small", defs)
}

// optionalListChainSchema nests models the way Pydantic emits
// Optional[List[Model]] fields, about five JSON levels per model.
func optionalListChainSchema(models int) string {
	defs := map[string]json.RawMessage{}
	for i := range models {
		defs[fmt.Sprintf("M%d", i)] = json.RawMessage(`{"type":"object","properties":{"children":{"anyOf":[{"type":"array","items":` + refTo(fmt.Sprintf("M%d", i+1)) + `},{"type":"null"}]}}}`)
	}
	defs[fmt.Sprintf("M%d", models)] = json.RawMessage(`{"type":"object","properties":{"name":{"type":"string"}}}`)
	return toolSchema("#/$defs/M0", defs)
}

func repeatSchema(schema string, count int) []string {
	schemas := make([]string, count)
	for i := range schemas {
		schemas[i] = schema
	}
	return schemas
}

type schemaRoute struct {
	name   string
	source string
	target string
}

var schemaRoutes = []schemaRoute{
	{"anthropic to openai chat", "anthropic", "chat"},
	{"anthropic to openai responses", "anthropic", "responses"},
	{"openai chat to openai responses", "openai", "responses"},
	{"anthropic to gemini", "anthropic", "gemini"},
	{"openai chat to gemini", "openai", "gemini"},
	{"native gemini", "gemini", "gemini"},
	{"portable codex", "codex", "codex"},
}

type schemaRouteResult struct {
	body       []byte
	err        error
	nativeOnly bool
}

func (r schemaRoute) tool(i int, schema string) string {
	switch r.source {
	case "anthropic":
		return fmt.Sprintf(`{"name":"tool%d","input_schema":%s}`, i, schema)
	case "openai":
		return fmt.Sprintf(`{"type":"function","function":{"name":"tool%d","parameters":%s}}`, i, schema)
	case "gemini":
		return fmt.Sprintf(`{"name":"tool%d","parameters":%s}`, i, schema)
	default:
		return fmt.Sprintf(`{"type":"function","name":"tool%d","parameters":%s}`, i, schema)
	}
}

func (r schemaRoute) run(t *testing.T, schemas ...string) schemaRouteResult {
	t.Helper()
	tools := make([]string, len(schemas))
	for i, schema := range schemas {
		tools[i] = r.tool(i, schema)
	}
	return r.runTools(t, tools...)
}

func (r schemaRoute) runTools(t *testing.T, tools ...string) schemaRouteResult {
	t.Helper()
	if r.source == "codex" {
		list := strings.Join(tools, ",")
		converted, err := translate.ConvertResponsesToChatCompletionsWithOptions([]byte(`{"model":"gpt-5","input":"go","tools":[`+list+`]}`), translate.ResponsesConversionOptions{PortableCodex: true})
		require.NoError(t, err)
		return schemaRouteResult{body: converted.Body, nativeOnly: converted.Requirements.NativeOnly}
	}
	return r.prepare(r.envelope(t, tools...))
}

func (r schemaRoute) envelope(t *testing.T, tools ...string) *translate.RequestEnvelope {
	t.Helper()
	list := strings.Join(tools, ",")
	var env *translate.RequestEnvelope
	var err error
	switch r.source {
	case "anthropic":
		env, err = translate.ParseAnthropic([]byte(`{"model":"claude-sonnet-4-5","max_tokens":64,"messages":[{"role":"user","content":"hi"}],"tools":[` + list + `]}`))
	case "openai":
		env, err = translate.ParseOpenAI([]byte(`{"model":"gpt-4","messages":[{"role":"user","content":"hi"}],"tools":[` + list + `]}`))
	case "gemini":
		env, err = translate.ParseGemini([]byte(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"tools":[{"functionDeclarations":[` + list + `]}]}`))
	}
	require.NoError(t, err)
	return env
}

func (r schemaRoute) prepare(env *translate.RequestEnvelope) schemaRouteResult {
	switch r.target {
	case "chat":
		prep, err := env.PrepareOpenAI(nil, translate.EmitOptions{TargetModel: "gpt-4.1"})
		return schemaRouteResult{body: prep.Body, err: err}
	case "responses":
		prep, err := env.PrepareOpenAIResponses(nil, translate.EmitOptions{TargetModel: "gpt-5"})
		return schemaRouteResult{body: prep.Body, err: err}
	default:
		prep, err := env.PrepareGemini(nil, translate.EmitOptions{TargetModel: "gemini-2.5-flash"})
		return schemaRouteResult{body: prep.Body, err: err}
	}
}

func (r schemaRoute) parameters(body []byte, tool int) gjson.Result {
	switch r.target {
	case "chat", "codex":
		return gjson.GetBytes(body, fmt.Sprintf("tools.%d.function.parameters", tool))
	case "responses":
		return gjson.GetBytes(body, fmt.Sprintf("tools.%d.parameters", tool))
	default:
		return gjson.GetBytes(body, fmt.Sprintf("tools.0.functionDeclarations.%d.parameters", tool))
	}
}

func (r schemaRoute) assertInlined(t *testing.T, res schemaRouteResult, tool int) {
	t.Helper()
	require.NoError(t, res.err)
	params := r.parameters(res.body, tool)
	require.True(t, params.Exists(), "tool %d parameters missing", tool)
	assert.False(t, params.Get(`\$defs`).Exists(), "tool %d kept $defs", tool)
	assert.NotContains(t, params.Raw, `"$ref"`, "tool %d kept a $ref", tool)
}

func (r schemaRoute) assertFellBack(t *testing.T, res schemaRouteResult, tool int) {
	t.Helper()
	switch {
	case r.source == "gemini":
		require.ErrorIs(t, res.err, translate.ErrGeminiSchemaIncompatible)
	case r.target == "codex":
		assert.True(t, res.nativeOnly)
	case r.target == "gemini":
		require.NoError(t, res.err)
		declaration := gjson.GetBytes(res.body, fmt.Sprintf("tools.0.functionDeclarations.%d", tool))
		assert.Equal(t, fmt.Sprintf("tool%d", tool), declaration.Get("name").Str)
		assert.False(t, declaration.Get("parameters").Exists(), "tool %d should be declared without parameters", tool)
	default:
		require.NoError(t, res.err)
		params := r.parameters(res.body, tool)
		assert.True(t, params.Get(`\$defs`).Exists(), "tool %d should be sent as written, with its $defs", tool)
		assert.Contains(t, params.Raw, `"$ref"`, "tool %d should be sent as written, with its $refs", tool)
	}
}

const maxFallbackBody = 1 << 20

func TestSchemaRefInlining_FanOutFallsBack(t *testing.T) {
	for _, route := range schemaRoutes {
		t.Run(route.name, func(t *testing.T) {
			res := route.run(t, fanOutSchema(16, stringLeaf))
			route.assertFellBack(t, res, 0)
			assert.Less(t, len(res.body), maxFallbackBody)
		})
	}
}

func TestSchemaRefInlining_LargeStringFanOutFallsBack(t *testing.T) {
	leaf := fmt.Sprintf(`{"type":"string","description":%q}`, strings.Repeat("x", 64<<10))
	for _, route := range schemaRoutes {
		t.Run(route.name, func(t *testing.T) {
			res := route.run(t, fanOutSchema(10, leaf))
			route.assertFellBack(t, res, 0)
			assert.Less(t, len(res.body), maxFallbackBody)
		})
	}
}

func TestSchemaRefInlining_DeepChainFallsBack(t *testing.T) {
	for _, route := range schemaRoutes {
		t.Run(route.name, func(t *testing.T) {
			route.assertFellBack(t, route.run(t, chainSchema(2000)), 0)
		})
	}
}

func TestSchemaRefInlining_BudgetSpansTheWholeRequest(t *testing.T) {
	for _, route := range schemaRoutes {
		t.Run(route.name, func(t *testing.T) {
			res := route.run(t, repeatSchema(fanOutSchema(12, stringLeaf), 20)...)
			if route.source != "gemini" {
				route.assertInlined(t, res, 0)
			}
			route.assertFellBack(t, res, 19)
		})
	}
}

func TestSchemaRefInlining_UnreferencedDefinitionsDoNotSpendTheBudget(t *testing.T) {
	for _, route := range schemaRoutes {
		t.Run(route.name, func(t *testing.T) {
			res := route.run(t, catalogSchema(400))
			route.assertInlined(t, res, 0)
			assert.False(t, res.nativeOnly)
		})
	}
}

func TestSchemaRefInlining_SchemasWithinLimitsAreInlined(t *testing.T) {
	for _, route := range schemaRoutes {
		t.Run(route.name, func(t *testing.T) {
			res := route.run(t, fanOutSchema(8, stringLeaf), chainSchema(20), optionalListChainSchema(16))
			for tool := range 3 {
				route.assertInlined(t, res, tool)
			}
			assert.False(t, res.nativeOnly)
		})
	}
}

func TestSchemaRefInlining_RootRefDropsTheDefinitionsOfItsTarget(t *testing.T) {
	unused := strings.Repeat(`{"type":"array","items":`, 257) + stringLeaf + strings.Repeat("}", 257)
	schema := `{"$ref":"#/$defs/A","$defs":{"A":{"type":"object","properties":{"x":{"$ref":"#/$defs/B"}},"$defs":{"Z":` + unused + `}},"B":{"type":"integer"}}}`
	for _, route := range schemaRoutes {
		t.Run(route.name, func(t *testing.T) {
			res := route.run(t, schema)
			route.assertInlined(t, res, 0)
			assert.False(t, res.nativeOnly)
		})
	}
}

// deepSchema nests levels of arrays around a string, deeper than inlining may copy.
func deepSchema(levels int) string {
	return strings.Repeat(`{"type":"array","items":`, levels) + stringLeaf + strings.Repeat("}", levels)
}

func TestSchemaRefInlining_UnusedNestedDefinitionsDoNotSpendTheBudget(t *testing.T) {
	defs := map[string]json.RawMessage{
		"A": json.RawMessage(`{"type":"object","properties":{"x":{"type":"string","$defs":{"Z":` + deepSchema(257) + `}}}}`),
	}
	schema := toolSchema("#/$defs/A", defs)
	for _, route := range schemaRoutes {
		t.Run(route.name, func(t *testing.T) {
			res := route.run(t, schema)
			route.assertInlined(t, res, 0)
			assert.False(t, res.nativeOnly)
		})
	}
}

// Only keywords name definition catalogs: a property, or a key inside a
// default value, may be called $defs or definitions and must be kept.
func TestSchemaRefInlining_KeepsPropertiesAndDataNamedLikeDefinitions(t *testing.T) {
	schema := `{"type":"object","properties":{` +
		`"definitions":{"type":"array","items":` + refTo("Term") + `},` +
		`"$defs":{"type":"string"},` +
		`"glossary":{"type":"object","properties":{"definitions":{"type":"array","items":{"type":"string"}}},"default":{"definitions":["x"]}}` +
		`},"$defs":{"Term":{"type":"object","properties":{"word":{"type":"string"}}}}}`
	for _, route := range schemaRoutes {
		t.Run(route.name, func(t *testing.T) {
			res := route.run(t, schema)
			route.assertInlined(t, res, 0)
			assert.False(t, res.nativeOnly)
			params := route.parameters(res.body, 0)
			assert.True(t, params.Get("properties.definitions.items.properties.word").Exists(), "property named definitions dropped: %s", params.Raw)
			assert.True(t, params.Get(`properties.\$defs`).Exists(), "property named $defs dropped: %s", params.Raw)
			// Strict Responses schemas drop default altogether; elsewhere it is kept whole.
			if def := params.Get("properties.glossary.default"); def.Exists() || route.target != "responses" {
				assert.JSONEq(t, `{"definitions":["x"]}`, def.Raw, "default value changed: %s", params.Raw)
			}
		})
	}
}

// A declaration repeated under the same name must translate the same way both
// times, even when the first copy used most of the request's budget.
func TestSchemaRefInlining_RepeatedGeminiDeclarationIsInlinedOnce(t *testing.T) {
	schema := fanOutSchema(14, stringLeaf)
	for _, route := range schemaRoutes {
		if route.target != "gemini" {
			continue
		}
		t.Run(route.name, func(t *testing.T) {
			res := route.runTools(t, route.tool(0, schema), route.tool(0, schema))
			require.NoError(t, res.err)
			assert.Len(t, gjson.GetBytes(res.body, "tools.0.functionDeclarations").Array(), 1)
			route.assertInlined(t, res, 0)
		})
	}
}

// A schema sent as written keeps its definitions, so they are sanitized too.
func TestSchemaRefInlining_FallbackSanitizesDefinitions(t *testing.T) {
	defs := map[string]json.RawMessage{
		"Pattern": json.RawMessage(`{"type":"string","pattern":"^[a-z]+$"}`),
		"List":    json.RawMessage(`{"type":"array"}`),
	}
	fanOutDefinitions(defs, 16, stringLeaf)
	schema := toolSchema("#/$defs/d0", defs)
	for _, route := range schemaRoutes {
		if route.target != "chat" && route.target != "responses" {
			continue
		}
		t.Run(route.name, func(t *testing.T) {
			res := route.run(t, schema)
			route.assertFellBack(t, res, 0)
			params := route.parameters(res.body, 0)
			assert.False(t, params.Get(`\$defs.Pattern.pattern`).Exists(), "definition pattern not sanitized: %s", params.Get(`\$defs.Pattern`).Raw)
			assert.True(t, params.Get(`\$defs.List.items`).Exists(), "definition array not given items: %s", params.Get(`\$defs.List`).Raw)
		})
	}
}

// The budget covers one translation. Translating the same request again, as a
// retry does, starts a new budget rather than inheriting what the first spent.
func TestSchemaRefInlining_EachTranslationHasItsOwnBudget(t *testing.T) {
	schema := fanOutSchema(14, stringLeaf)
	for _, route := range schemaRoutes {
		if route.source == "codex" {
			continue
		}
		t.Run(route.name, func(t *testing.T) {
			env := route.envelope(t, route.tool(0, schema))
			for range 2 {
				route.assertInlined(t, route.prepare(env), 0)
			}
		})
	}
}
