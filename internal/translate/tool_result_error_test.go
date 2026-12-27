package translate_test

import (
	"testing"

	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// Chat Completions tool messages and Responses function_call_output items have
// no error field, so an Anthropic tool_result's is_error: true reaches an
// OpenAI-format model only as a "[tool error]" prefix on the result text.
// Gemini documents an "error" key in functionResponse.response for a failed
// call, so a Gemini target gets the text under that key instead of "result".
//
// anthropicParallelToolResults answers three parallel calls in one user turn:
// a success, a failure with string content, and a failure with array content.
// A fourth single-call turn fails with empty content, so the marker alone has
// to carry the failure.
const anthropicParallelToolResults = `{
	"model": "claude-sonnet-5-5",
	"max_tokens": 512,
	"tools": [{"name": "lookup", "description": "Look up a key.", "input_schema": {"type": "object", "properties": {"key": {"type": "string"}}, "required": ["key"]}}],
	"messages": [
		{"role": "user", "content": "Look up alpha, beta and gamma."},
		{"role": "assistant", "content": [
			{"type": "tool_use", "id": "toolu_alpha", "name": "lookup", "input": {"key": "alpha"}},
			{"type": "tool_use", "id": "toolu_beta", "name": "lookup", "input": {"key": "beta"}},
			{"type": "tool_use", "id": "toolu_gamma", "name": "lookup", "input": {"key": "gamma"}}
		]},
		{"role": "user", "content": [
			{"type": "tool_result", "tool_use_id": "toolu_alpha", "content": "alpha=1"},
			{"type": "tool_result", "tool_use_id": "toolu_beta", "content": "lookup finished", "is_error": true},
			{"type": "tool_result", "tool_use_id": "toolu_gamma", "content": [{"type": "text", "text": "key not found"}], "is_error": true}
		]},
		{"role": "assistant", "content": [
			{"type": "tool_use", "id": "toolu_delta", "name": "lookup", "input": {"key": "delta"}}
		]},
		{"role": "user", "content": [
			{"type": "tool_result", "tool_use_id": "toolu_delta", "content": "", "is_error": true}
		]}
	]
}`

var expectedToolResultTextByCallID = map[string]string{
	"toolu_alpha": "alpha=1",
	"toolu_beta":  "[tool error] lookup finished",
	"toolu_gamma": "[tool error] key not found",
	"toolu_delta": "[tool error]",
}

func TestToolResultIsError_OpenAIChatMarksFailedResults(t *testing.T) {
	env, err := translate.ParseAnthropic([]byte(anthropicParallelToolResults))
	require.NoError(t, err)

	prepared, err := env.PrepareOpenAI(nil, translate.EmitOptions{TargetModel: "gpt-6-luna"})
	require.NoError(t, err)

	toolTextByCallID := make(map[string]string)
	gjson.GetBytes(prepared.Body, "messages").ForEach(func(_, message gjson.Result) bool {
		if message.Get("role").String() == "tool" {
			toolTextByCallID[message.Get("tool_call_id").String()] = message.Get("content").String()
		}
		return true
	})
	assert.Equal(t, expectedToolResultTextByCallID, toolTextByCallID)
}

func TestToolResultIsError_OpenAIResponsesMarksFailedResults(t *testing.T) {
	env, err := translate.ParseAnthropic([]byte(anthropicParallelToolResults))
	require.NoError(t, err)

	prepared, err := env.PrepareOpenAIResponses(nil, translate.EmitOptions{TargetModel: "gpt-6-sol"})
	require.NoError(t, err)

	outputByCallID := make(map[string]string)
	gjson.GetBytes(prepared.Body, "input").ForEach(func(_, item gjson.Result) bool {
		if item.Get("type").String() == "function_call_output" {
			outputByCallID[item.Get("call_id").String()] = item.Get("output").String()
		}
		return true
	})
	assert.Equal(t, expectedToolResultTextByCallID, outputByCallID)
}

func TestToolResultIsError_GeminiSendsFailedResultsUnderErrorKey(t *testing.T) {
	env, err := translate.ParseAnthropic([]byte(anthropicParallelToolResults))
	require.NoError(t, err)

	prepared, err := env.PrepareGemini(nil, translate.EmitOptions{TargetModel: "gemini-2.5-pro"})
	require.NoError(t, err)

	var responses []map[string]string
	gjson.GetBytes(prepared.Body, "contents.#.parts.#.functionResponse.response").ForEach(func(_, contentResponses gjson.Result) bool {
		contentResponses.ForEach(func(_, response gjson.Result) bool {
			fields := make(map[string]string)
			response.ForEach(func(key, value gjson.Result) bool {
				fields[key.String()] = value.String()
				return true
			})
			responses = append(responses, fields)
			return true
		})
		return true
	})
	assert.Equal(t, []map[string]string{
		{"result": "alpha=1"},
		{"error": "lookup finished"},
		{"error": "key not found"},
		{"error": ""},
	}, responses)
}
