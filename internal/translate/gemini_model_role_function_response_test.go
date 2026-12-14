package translate

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const agyModelRoleFunctionResponseBody = `{"model":"gemini-3.1-pro-preview","contents":[
 {"role":"user","parts":[{"text":"read CONTRIBUTING.md"}]},
 {"role":"model","parts":[{"functionCall":{"id":"c28f0887-fbdb-4700-a55e-d743632398d3","name":"read_file","args":{"path":"CONTRIBUTING.md"}}}]},
 {"role":"model","parts":[{"functionResponse":{"id":"c28f0887-fbdb-4700-a55e-d743632398d3","name":"read_file","response":{"output":"Showing lines 1-2 of 254"}}}]}]}`

const agyModelRoleSnakeCaseFunctionResponseBody = `{"model":"gemini-3.1-pro-preview","contents":[
 {"role":"user","parts":[{"text":"read CONTRIBUTING.md"}]},
 {"role":"model","parts":[{"function_call":{"id":"c28f0887-fbdb-4700-a55e-d743632398d3","name":"read_file","args":{"path":"CONTRIBUTING.md"}}}]},
 {"role":"model","parts":[{"function_response":{"id":"c28f0887-fbdb-4700-a55e-d743632398d3","name":"read_file","response":{"output":"Showing lines 1-2 of 254"}}}]}]}`

func TestGeminiToOpenAIChatBodyKeepsModelRoleFunctionResponse(t *testing.T) {
	body, err := geminiToOpenAIChatBody([]byte(agyModelRoleFunctionResponseBody))
	require.NoError(t, err)
	got := gjson.ParseBytes(body)

	require.Len(t, got.Get("messages").Array(), 3)
	assert.Equal(t, "user", got.Get("messages.0.role").String())
	assert.Equal(t, "read CONTRIBUTING.md", got.Get("messages.0.content.0.text").String())
	assert.Equal(t, "assistant", got.Get("messages.1.role").String())
	assert.Equal(t, "c28f0887-fbdb-4700-a55e-d743632398d3", got.Get("messages.1.tool_calls.0.id").String())
	assert.Equal(t, "read_file", got.Get("messages.1.tool_calls.0.function.name").String())
	assert.Equal(t, "tool", got.Get("messages.2.role").String())
	assert.Equal(t, "c28f0887-fbdb-4700-a55e-d743632398d3", got.Get("messages.2.tool_call_id").String())
	assert.JSONEq(t, `{"output":"Showing lines 1-2 of 254"}`, got.Get("messages.2.content").String())
}

func TestGeminiToOpenAIChatBodyKeepsModelRoleSnakeCaseFunctionResponse(t *testing.T) {
	body, err := geminiToOpenAIChatBody([]byte(agyModelRoleSnakeCaseFunctionResponseBody))
	require.NoError(t, err)
	got := gjson.ParseBytes(body)

	require.Len(t, got.Get("messages").Array(), 3)
	assert.Equal(t, "user", got.Get("messages.0.role").String())
	assert.Equal(t, "assistant", got.Get("messages.1.role").String())
	assert.Equal(t, "c28f0887-fbdb-4700-a55e-d743632398d3", got.Get("messages.1.tool_calls.0.id").String())
	assert.Equal(t, "read_file", got.Get("messages.1.tool_calls.0.function.name").String())
	assert.Equal(t, "tool", got.Get("messages.2.role").String())
	assert.Equal(t, "c28f0887-fbdb-4700-a55e-d743632398d3", got.Get("messages.2.tool_call_id").String())
	assert.JSONEq(t, `{"output":"Showing lines 1-2 of 254"}`, got.Get("messages.2.content").String())
}

func TestGeminiToOpenAIChatBodyKeepsModelRoleFunctionResponseWithMixedContent(t *testing.T) {
	body, err := geminiToOpenAIChatBody([]byte(`{"contents":[
 {"role":"model","parts":[{"text":"checking"},{"functionCall":{"id":"call-1","name":"read_file","args":{}}},{"functionResponse":{"id":"call-1","name":"read_file","response":{"output":"ok"}}}]}]}`))
	require.NoError(t, err)
	got := gjson.ParseBytes(body)

	require.Len(t, got.Get("messages").Array(), 2)
	assert.Equal(t, "assistant", got.Get("messages.0.role").String())
	assert.Equal(t, "checking", got.Get("messages.0.content").String())
	assert.Equal(t, "call-1", got.Get("messages.0.tool_calls.0.id").String())
	assert.Equal(t, "tool", got.Get("messages.1.role").String())
	assert.Equal(t, "call-1", got.Get("messages.1.tool_call_id").String())
	assert.JSONEq(t, `{"output":"ok"}`, got.Get("messages.1.content").String())
}

func TestGeminiToOpenAIChatBodyKeepsToolResultAdjacentToItsCall(t *testing.T) {
	body, err := geminiToOpenAIChatBody([]byte(`{"contents":[
 {"role":"model","parts":[{"functionCall":{"id":"call-1","name":"read_file","args":{}}}]},
 {"role":"model","parts":[{"text":"checking"},{"functionResponse":{"id":"call-1","name":"read_file","response":{"output":"ok"}}}]}]}`))
	require.NoError(t, err)
	got := gjson.ParseBytes(body)

	require.Len(t, got.Get("messages").Array(), 3)
	assert.Equal(t, "assistant", got.Get("messages.0.role").String())
	assert.Equal(t, "call-1", got.Get("messages.0.tool_calls.0.id").String())
	assert.Equal(t, "tool", got.Get("messages.1.role").String())
	assert.Equal(t, "call-1", got.Get("messages.1.tool_call_id").String())
	assert.JSONEq(t, `{"output":"ok"}`, got.Get("messages.1.content").String())
	assert.Equal(t, "assistant", got.Get("messages.2.role").String())
	assert.Equal(t, "checking", got.Get("messages.2.content").String())
}

func TestPrepareAnthropicFromGeminiKeepsModelRoleFunctionResponse(t *testing.T) {
	env, err := ParseGemini([]byte(agyModelRoleFunctionResponseBody))
	require.NoError(t, err)
	prep, err := env.PrepareAnthropic(http.Header{}, EmitOptions{TargetModel: "claude-sonnet-4-6"})
	require.NoError(t, err)
	got := gjson.ParseBytes(prep.Body)

	require.Len(t, got.Get("messages").Array(), 3)
	assert.Equal(t, "assistant", got.Get("messages.1.role").String())
	assert.Equal(t, "tool_use", got.Get("messages.1.content.0.type").String())
	assert.Equal(t, "c28f0887-fbdb-4700-a55e-d743632398d3", got.Get("messages.1.content.0.id").String())
	assert.Equal(t, "user", got.Get("messages.2.role").String())
	assert.Equal(t, "tool_result", got.Get("messages.2.content.0.type").String())
	assert.Equal(t, "c28f0887-fbdb-4700-a55e-d743632398d3", got.Get("messages.2.content.0.tool_use_id").String())
	assert.JSONEq(t, `{"output":"Showing lines 1-2 of 254"}`, got.Get("messages.2.content.0.content").String())
}

func TestPrepareOpenAIResponsesFromGeminiKeepsModelRoleFunctionResponse(t *testing.T) {
	env, err := ParseGemini([]byte(agyModelRoleFunctionResponseBody))
	require.NoError(t, err)
	prep, err := env.PrepareOpenAIResponsesFromGemini(http.Header{}, EmitOptions{TargetModel: "gpt-5.6-sol"})
	require.NoError(t, err)
	got := gjson.ParseBytes(prep.Body)

	require.Len(t, got.Get("input").Array(), 3)
	assert.Equal(t, "user", got.Get("input.0.role").String())
	assert.Equal(t, "function_call", got.Get("input.1.type").String())
	assert.Equal(t, "c28f0887-fbdb-4700-a55e-d743632398d3", got.Get("input.1.call_id").String())
	assert.Equal(t, "read_file", got.Get("input.1.name").String())
	assert.Equal(t, "function_call_output", got.Get("input.2.type").String())
	assert.Equal(t, "c28f0887-fbdb-4700-a55e-d743632398d3", got.Get("input.2.call_id").String())
	assert.JSONEq(t, `{"output":"Showing lines 1-2 of 254"}`, got.Get("input.2.output").String())
}
