package translate_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const anthropicToolResultIsErrorBody = `{
	"model": "gpt-6-luna",
	"max_tokens": 1024,
	"tools": [{"name": "lookup", "description": "look up a key",
	           "input_schema": {"type": "object", "properties": {"key": {"type": "string"}}, "required": ["key"]}}],
	"messages": [
		{"role": "user", "content": "call lookup for alpha"},
		{"role": "assistant", "content": [
			{"type": "tool_use", "id": "toolu_01", "name": "lookup", "input": {"key": "alpha"}}
		]},
		{"role": "user", "content": [
			{"type": "tool_result", "tool_use_id": "toolu_01", "content": "lookup finished", "is_error": true}
		]}
	]
}`

const anthropicToolResultNoErrorBody = `{
	"model": "gpt-6-luna",
	"max_tokens": 1024,
	"tools": [{"name": "lookup", "description": "look up a key",
	           "input_schema": {"type": "object", "properties": {"key": {"type": "string"}}, "required": ["key"]}}],
	"messages": [
		{"role": "user", "content": "call lookup for alpha"},
		{"role": "assistant", "content": [
			{"type": "tool_use", "id": "toolu_01", "name": "lookup", "input": {"key": "alpha"}}
		]},
		{"role": "user", "content": [
			{"type": "tool_result", "tool_use_id": "toolu_01", "content": "lookup finished"}
		]}
	]
}`

const anthropicToolResultIsErrorEmptyBody = `{
	"model": "gpt-6-luna",
	"max_tokens": 1024,
	"tools": [{"name": "lookup", "description": "look up a key",
	           "input_schema": {"type": "object", "properties": {"key": {"type": "string"}}, "required": ["key"]}}],
	"messages": [
		{"role": "user", "content": "call lookup for alpha"},
		{"role": "assistant", "content": [
			{"type": "tool_use", "id": "toolu_01", "name": "lookup", "input": {"key": "alpha"}}
		]},
		{"role": "user", "content": [
			{"type": "tool_result", "tool_use_id": "toolu_01", "content": "", "is_error": true}
		]}
	]
}`

func TestPrepareOpenAI_ToolResultIsErrorPrefixesContent(t *testing.T) {
	env, err := translate.ParseAnthropic([]byte(anthropicToolResultIsErrorBody))
	require.NoError(t, err)

	out, err := env.PrepareOpenAI(nil, translate.EmitOptions{TargetModel: "gpt-6-luna"})
	require.NoError(t, err)

	msgs := gjson.GetBytes(out.Body, "messages")
	var toolMsg gjson.Result
	msgs.ForEach(func(_, m gjson.Result) bool {
		if m.Get("role").String() == "tool" {
			toolMsg = m
		}
		return true
	})
	require.True(t, toolMsg.Exists(), "translated body must contain a tool message")
	content := toolMsg.Get("content").String()
	assert.True(t, strings.HasPrefix(content, "[tool error]\n"),
		"is_error:true must prefix content with [tool error]; got: %q", content)
	assert.Contains(t, content, "lookup finished")
}

func TestPrepareOpenAI_ToolResultNoErrorUnchanged(t *testing.T) {
	env, err := translate.ParseAnthropic([]byte(anthropicToolResultNoErrorBody))
	require.NoError(t, err)

	out, err := env.PrepareOpenAI(nil, translate.EmitOptions{TargetModel: "gpt-6-luna"})
	require.NoError(t, err)

	msgs := gjson.GetBytes(out.Body, "messages")
	var toolMsg gjson.Result
	msgs.ForEach(func(_, m gjson.Result) bool {
		if m.Get("role").String() == "tool" {
			toolMsg = m
		}
		return true
	})
	require.True(t, toolMsg.Exists())
	assert.Equal(t, "lookup finished", toolMsg.Get("content").String(),
		"content without is_error must be unchanged")
}

func TestPrepareOpenAI_ToolResultIsErrorEmptyContentFallback(t *testing.T) {
	env, err := translate.ParseAnthropic([]byte(anthropicToolResultIsErrorEmptyBody))
	require.NoError(t, err)

	out, err := env.PrepareOpenAI(nil, translate.EmitOptions{TargetModel: "gpt-6-luna"})
	require.NoError(t, err)

	msgs := gjson.GetBytes(out.Body, "messages")
	var toolMsg gjson.Result
	msgs.ForEach(func(_, m gjson.Result) bool {
		if m.Get("role").String() == "tool" {
			toolMsg = m
		}
		return true
	})
	require.True(t, toolMsg.Exists())
	assert.Equal(t, "[tool error] The tool call failed and returned no output.",
		toolMsg.Get("content").String(),
		"empty content with is_error must use fallback message")
}

func TestPrepareOpenAIResponses_ToolResultIsErrorPrefixesOutput(t *testing.T) {
	env, err := translate.ParseAnthropic([]byte(anthropicToolResultIsErrorBody))
	require.NoError(t, err)

	out, err := env.PrepareOpenAIResponses(nil, translate.EmitOptions{TargetModel: "gpt-6-luna"})
	require.NoError(t, err)

	var doc map[string]any
	require.NoError(t, json.Unmarshal(out.Body, &doc))

	input, _ := doc["input"].([]any)
	var outputVal string
	for _, item := range input {
		m, _ := item.(map[string]any)
		if m["type"] == "function_call_output" {
			outputVal, _ = m["output"].(string)
		}
	}
	require.NotEmpty(t, outputVal, "translated body must contain a function_call_output item")
	assert.True(t, strings.HasPrefix(outputVal, "[tool error]\n"),
		"is_error:true must prefix output with [tool error]; got: %q", outputVal)
	assert.Contains(t, outputVal, "lookup finished")
}

func TestPrepareGemini_ToolResultIsErrorPrefixesResult(t *testing.T) {
	env, err := translate.ParseAnthropic([]byte(anthropicToolResultIsErrorBody))
	require.NoError(t, err)

	out, err := env.PrepareGemini(http.Header{}, translate.EmitOptions{TargetModel: "gemini-2.5-pro"})
	require.NoError(t, err)

	contents := gjson.GetBytes(out.Body, "contents")
	var resultStr string
	contents.ForEach(func(_, c gjson.Result) bool {
		if c.Get("role").String() == "user" {
			c.Get("parts").ForEach(func(_, p gjson.Result) bool {
				if r := p.Get("functionResponse.response.result"); r.Exists() {
					resultStr = r.String()
				}
				return true
			})
		}
		return true
	})
	require.NotEmpty(t, resultStr, "translated body must contain a functionResponse")
	assert.True(t, strings.HasPrefix(resultStr, "[tool error]\n"),
		"is_error:true must prefix Gemini functionResponse result; got: %q", resultStr)
	assert.Contains(t, resultStr, "lookup finished")
}
