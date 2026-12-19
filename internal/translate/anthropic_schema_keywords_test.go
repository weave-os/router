package translate_test

import (
	"net/http"
	"testing"

	"weave-os/router/internal/router"
	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const grepToolSchema = `{"type":"object","properties":{"pattern":{"type":"string","description":"regex"},"path":{"type":"string"}},"required":["pattern"],"additionalProperties":false}`

func anthropicSameFormatInputSchema(t *testing.T, inputSchema string) string {
	t.Helper()
	body := []byte(`{"model":"claude-sonnet-4-20250514","messages":[{"role":"user","content":"hello"}],"max_tokens":1024,"tools":[{"name":"Grep","description":"search file contents","input_schema":` + inputSchema + `}]}`)
	env, err := translate.ParseAnthropic(body)
	require.NoError(t, err)
	return preparedAnthropicInputSchema(t, env)
}

func openAIToAnthropicInputSchema(t *testing.T, parameters string) string {
	t.Helper()
	body := []byte(`{"model":"gpt-4o","messages":[{"role":"user","content":"hello"}],"tools":[{"type":"function","function":{"name":"Grep","description":"search file contents","parameters":` + parameters + `}}]}`)
	env, err := translate.ParseOpenAI(body)
	require.NoError(t, err)
	return preparedAnthropicInputSchema(t, env)
}

func preparedAnthropicInputSchema(t *testing.T, env *translate.RequestEnvelope) string {
	t.Helper()
	prep, err := env.PrepareAnthropic(http.Header{}, translate.EmitOptions{
		TargetModel:  "claude-opus-4-7",
		Capabilities: router.Lookup("claude-opus-4-7"),
	})
	require.NoError(t, err)
	schema := gjson.GetBytes(prep.Body, "tools.0.input_schema")
	require.True(t, schema.Exists())
	return schema.Raw
}

func TestAnthropicSameFormat_KeepsToolSchemaPropertyNamedPattern(t *testing.T) {
	schema := anthropicSameFormatInputSchema(t, grepToolSchema)

	assert.JSONEq(t, `{"type":"string","description":"regex"}`, gjson.Get(schema, "properties.pattern").Raw)
	assert.JSONEq(t, `["pattern"]`, gjson.Get(schema, "required").Raw)
	assert.JSONEq(t, grepToolSchema, schema)
}

func TestOpenAIToAnthropic_KeepsToolSchemaPropertyNamedPattern(t *testing.T) {
	schema := openAIToAnthropicInputSchema(t, grepToolSchema)

	assert.JSONEq(t, `{"type":"string","description":"regex"}`, gjson.Get(schema, "properties.pattern").Raw)
	assert.JSONEq(t, `["pattern"]`, gjson.Get(schema, "required").Raw)
	assert.JSONEq(t, grepToolSchema, schema)
}

func TestAnthropicSameFormat_StripsPatternKeywordOfPropertyNamedPattern(t *testing.T) {
	schema := anthropicSameFormatInputSchema(t, `{
		"type":"object",
		"properties":{
			"pattern":{"type":"string","pattern":"^(?!\\s*$).+","description":"regex"}
		},
		"required":["pattern"]
	}`)

	assert.JSONEq(t, `{
		"type":"object",
		"properties":{
			"pattern":{"type":"string","description":"regex"}
		},
		"required":["pattern"]
	}`, schema)
}

func TestAnthropicSameFormat_StripsNestedToolSchemaPatternKeywords(t *testing.T) {
	schema := anthropicSameFormatInputSchema(t, `{
		"type":"object",
		"properties":{
			"amount":{"type":"string","pattern":"^(?!0)\\d+$","description":"decimal"},
			"tags":{"type":"array","items":{"type":"string","pattern":"^(?!-)\\w+$"}},
			"choice":{"anyOf":[{"type":"string","pattern":"^(?!x)a$"},{"$ref":"#/$defs/code"}]}
		},
		"patternProperties":{"^x-":{"type":"string","pattern":"^(?!y).*$"}},
		"$defs":{"code":{"type":"string","pattern":"^(?!z)[a-z]+$"}},
		"required":["amount"]
	}`)

	assert.JSONEq(t, `{
		"type":"object",
		"properties":{
			"amount":{"type":"string","description":"decimal"},
			"tags":{"type":"array","items":{"type":"string"}},
			"choice":{"anyOf":[{"type":"string"},{"$ref":"#/$defs/code"}]}
		},
		"patternProperties":{"^x-":{"type":"string"}},
		"$defs":{"code":{"type":"string"}},
		"required":["amount"]
	}`, schema)
}

func TestAnthropicSameFormat_KeepsToolSchemaNamedEntriesCalledPattern(t *testing.T) {
	input := `{
		"type":"object",
		"properties":{"query":{"$ref":"#/$defs/pattern"},"path":{"type":"string"}},
		"patternProperties":{"pattern":{"type":"string"}},
		"dependentRequired":{"pattern":["path"]},
		"dependentSchemas":{"pattern":{"required":["path"]}},
		"dependencies":{"pattern":["path"]},
		"$defs":{"pattern":{"type":"string","description":"regex"}},
		"definitions":{"pattern":{"type":"string"}}
	}`

	assert.JSONEq(t, input, anthropicSameFormatInputSchema(t, input))
}

func TestAnthropicSameFormat_KeepsPatternKeyInsideToolSchemaDataValues(t *testing.T) {
	input := `{
		"type":"object",
		"properties":{
			"filter":{
				"type":"object",
				"default":{"pattern":"*.go","path":"."},
				"enum":[{"pattern":"*.go","path":"."},{"pattern":"*.md","path":"docs"}]
			},
			"query":{
				"type":"object",
				"const":{"pattern":"TODO"},
				"example":{"pattern":"TODO","path":"src"},
				"examples":[{"pattern":"TODO"}]
			}
		}
	}`

	assert.JSONEq(t, input, anthropicSameFormatInputSchema(t, input))
}
