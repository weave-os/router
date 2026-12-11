package translate_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func openAIToolCallArgsRequest(t *testing.T, arguments string) *translate.RequestEnvelope {
	t.Helper()
	encodedArgs, err := json.Marshal(arguments)
	require.NoError(t, err)

	body := []byte(`{
		"model": "gpt-4",
		"messages": [
			{"role": "user", "content": "Run the tool"},
			{"role": "assistant", "content": null, "tool_calls": [
				{"id": "call_1", "type": "function", "function": {"name": "RunTool", "arguments": ` + string(encodedArgs) + `}}
			]},
			{"role": "tool", "tool_call_id": "call_1", "content": "ok"}
		],
		"tools": [
			{"type": "function", "function": {"name": "RunTool", "parameters": {"type": "object", "properties": {}}}}
		],
		"max_tokens": 256
	}`)
	env, err := translate.ParseOpenAI(body)
	require.NoError(t, err)
	return env
}

func assertJSONObjectMatches(t *testing.T, got gjson.Result, wantRaw string) {
	t.Helper()
	require.True(t, got.Exists(), "expected JSON object field to exist")
	assert.True(t, got.IsObject(), "expected JSON object, got %s", got.Raw)
	assert.Equal(t, wantRaw, got.Raw)

	var gotObj, wantObj map[string]any
	require.NoError(t, json.Unmarshal([]byte(got.Raw), &gotObj))
	require.NoError(t, json.Unmarshal([]byte(wantRaw), &wantObj))
	assert.Equal(t, wantObj, gotObj)
}

func TestCrossFormat_OpenAIToolCallArgumentsNormalizedToObject(t *testing.T) {
	cases := []struct {
		name      string
		arguments string
		wantRaw   string
		geminiErr string
	}{
		{name: "null", arguments: "null", wantRaw: "{}"},
		{name: "array", arguments: "[1,2]", wantRaw: "{}"},
		{name: "string", arguments: `"hello"`, wantRaw: "{}"},
		{name: "number", arguments: "42", wantRaw: "{}"},
		{name: "boolean", arguments: "true", wantRaw: "{}"},
		{name: "valid_object", arguments: `{"count":2,"path":"main.go"}`, wantRaw: `{"count":2,"path":"main.go"}`},
		{name: "empty_string", arguments: "", wantRaw: "{}"},
		{name: "invalid_json", arguments: "{not-json", wantRaw: "{}", geminiErr: "invalid JSON"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := openAIToolCallArgsRequest(t, tc.arguments)

			t.Run("anthropic", func(t *testing.T) {
				prep, err := env.PrepareAnthropic(http.Header{}, translate.EmitOptions{TargetModel: "claude-sonnet-4-20250514"})
				require.NoError(t, err)
				assertJSONObjectMatches(t, gjson.GetBytes(prep.Body, "messages.1.content.0.input"), tc.wantRaw)
			})

			t.Run("gemini", func(t *testing.T) {
				prep, err := env.PrepareGemini(http.Header{}, translate.EmitOptions{TargetModel: "gemini-2.5-pro"})
				if tc.geminiErr != "" {
					require.ErrorContains(t, err, tc.geminiErr)
					return
				}
				require.NoError(t, err)
				assertJSONObjectMatches(t, gjson.GetBytes(prep.Body, "contents.1.parts.0.functionCall.args"), tc.wantRaw)
			})
		})
	}
}

func anthropicToolUseInputRequest(t *testing.T, rawInput string) *translate.RequestEnvelope {
	t.Helper()
	body := []byte(`{
		"model": "claude-sonnet-4-20250514",
		"max_tokens": 256,
		"messages": [
			{"role": "user", "content": "Run the tool"},
			{"role": "assistant", "content": [
				{"type": "tool_use", "id": "toolu_1", "name": "RunTool", "input": ` + rawInput + `}
			]},
			{"role": "user", "content": [
				{"type": "tool_result", "tool_use_id": "toolu_1", "content": "ok"}
			]}
		],
		"tools": [
			{"name": "RunTool", "input_schema": {"type": "object", "properties": {}}}
		]
	}`)
	env, err := translate.ParseAnthropic(body)
	require.NoError(t, err)
	return env
}

func TestCrossFormat_AnthropicToolUseInputNormalizedToObjectForGemini(t *testing.T) {
	cases := []struct {
		name     string
		rawInput string
		wantRaw  string
	}{
		{name: "null", rawInput: "null", wantRaw: "{}"},
		{name: "array", rawInput: "[1,2]", wantRaw: "{}"},
		{name: "string", rawInput: `"hello"`, wantRaw: "{}"},
		{name: "number", rawInput: "42", wantRaw: "{}"},
		{name: "boolean", rawInput: "true", wantRaw: "{}"},
		{name: "valid_object", rawInput: `{"count":2,"path":"main.go"}`, wantRaw: `{"count":2,"path":"main.go"}`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := anthropicToolUseInputRequest(t, tc.rawInput)
			prep, err := env.PrepareGemini(http.Header{}, translate.EmitOptions{TargetModel: "gemini-2.5-pro"})
			require.NoError(t, err)
			assertJSONObjectMatches(t, gjson.GetBytes(prep.Body, "contents.1.parts.0.functionCall.args"), tc.wantRaw)
		})
	}
}
