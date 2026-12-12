package translate_test

import (
	"net/http"
	"testing"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// TestAnthropicToOpenAI_PreservesToolStrict covers #1385 case 8: an Anthropic
// tool that sets strict:true must reach an OpenAI-format Chat Completions
// target as function.strict:true, and a tool without it must stay non-strict.
func TestAnthropicToOpenAI_PreservesToolStrict(t *testing.T) {
	body := []byte(`{
		"model":"claude-sonnet-4-20250514",
		"max_tokens":1024,
		"messages":[{"role":"user","content":"go"}],
		"tools":[
			{"name":"StrictTool","description":"a","input_schema":{"type":"object","properties":{"x":{"type":"string"}},"required":["x"]},"strict":true},
			{"name":"LooseTool","description":"b","input_schema":{"type":"object","properties":{"y":{"type":"string"}}},"strict":false},
			{"name":"QuietTool","description":"c","input_schema":{"type":"object","properties":{"z":{"type":"string"}}}}
		]
	}`)
	env, err := translate.ParseAnthropic(body)
	require.NoError(t, err)

	prep, err := env.PrepareOpenAI(http.Header{}, translate.EmitOptions{
		TargetModel:    "gpt-4.1-mini",
		TargetProvider: providers.ProviderOpenAI,
		Capabilities:   router.Lookup("gpt-4.1-mini"),
	})
	require.NoError(t, err)

	tools := gjson.GetBytes(prep.Body, "tools")
	require.Equal(t, int64(3), tools.Get("#").Int())
	assert.True(t, tools.Get("0.function.strict").Bool(), "strict:true on the Anthropic tool must reach function.strict")
	assert.True(t, tools.Get("1.function.strict").Exists(), "an explicit strict:false must be forwarded")
	assert.False(t, tools.Get("1.function.strict").Bool(), "strict:false must stay false")
	assert.False(t, tools.Get("1.function.parameters.required").Exists(), "strict:false must not strictify the schema")
	assert.False(t, tools.Get("1.function.parameters.additionalProperties").Exists(), "strict:false must not close the schema")
	assert.False(t, tools.Get("2.function.strict").Exists(), "a tool without strict keeps today's bytes: no strict field")
}

// TestAnthropicToOpenAI_StrictToolClosesSchema guards that a strict:true tool's
// object schema is closed and keeps its required fields on Chat targets.
func TestAnthropicToOpenAI_StrictToolClosesSchema(t *testing.T) {
	body := []byte(`{
		"model":"claude-sonnet-4-20250514",
		"max_tokens":1024,
		"messages":[{"role":"user","content":"go"}],
		"tools":[
			{"name":"StrictTool","input_schema":{"type":"object","properties":{"x":{"type":"string"}},"required":["x"]},"strict":true}
		]
	}`)
	env, err := translate.ParseAnthropic(body)
	require.NoError(t, err)
	prep, err := env.PrepareOpenAI(http.Header{}, translate.EmitOptions{
		TargetModel:    "gpt-4.1-mini",
		TargetProvider: providers.ProviderOpenAI,
		Capabilities:   router.Lookup("gpt-4.1-mini"),
	})
	require.NoError(t, err)
	params := gjson.GetBytes(prep.Body, "tools.0.function.parameters")
	require.True(t, params.Exists())
	assert.Equal(t, "object", params.Get("type").String())
	assert.Equal(t, "false", params.Get("additionalProperties").Raw, "a strict tool's object schema must be closed")
	assert.Equal(t, "x", params.Get("required.0").String())
}

// TestAnthropicToOpenAI_StrictBailClosesSchemaLikeResponses guards that when a
// strict:true tool cannot be strictified, the chat emitter falls back the same
// way the Responses emitter does: non-strict, with object schemas closed.
func TestAnthropicToOpenAI_StrictBailClosesSchemaLikeResponses(t *testing.T) {
	body := []byte(`{
		"model":"claude-sonnet-4-20250514",
		"max_tokens":1024,
		"messages":[{"role":"user","content":"go"}],
		"tools":[
			{"name":"BailTool","input_schema":{"type":"object","properties":{"x":{"oneOf":[{"type":"string"},{"type":"integer"}]}}},"strict":true}
		]
	}`)
	env, err := translate.ParseAnthropic(body)
	require.NoError(t, err)
	prep, err := env.PrepareOpenAI(http.Header{}, translate.EmitOptions{
		TargetModel:    "gpt-4.1-mini",
		TargetProvider: providers.ProviderOpenAI,
		Capabilities:   router.Lookup("gpt-4.1-mini"),
	})
	require.NoError(t, err)
	tool := gjson.GetBytes(prep.Body, "tools.0.function")
	assert.Equal(t, "false", tool.Get("strict").Raw, "an unstrictifiable schema must fall back to strict:false")
	assert.Equal(t, "false", tool.Get("parameters.additionalProperties").Raw, "the fallback schema must be closed like the Responses emitter's")
	assert.True(t, tool.Get("parameters.properties.x.oneOf").Exists(), "the fallback must keep the original schema shape")
}
