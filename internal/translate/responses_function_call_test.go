package translate_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"

	"weave-os/router/internal/translate"
)

func TestConvertResponsesToChatCompletions_CoalescesParallelFunctionCalls(t *testing.T) {
	body := []byte(`{
		"model": "gpt-5",
		"input": [
			{"type": "message", "role": "user", "content": "check both files"},
			{"type": "function_call", "call_id": "call_1", "name": "read_file", "arguments": "{\"path\":\"a.go\"}"},
			{"type": "function_call", "call_id": "call_2", "name": "grep_files", "arguments": "{\"pattern\":\"TODO\"}"},
			{"type": "function_call_output", "call_id": "call_1", "output": "package a"},
			{"type": "function_call_output", "call_id": "call_2", "output": "a.go:1:TODO"}
		]
	}`)

	conv, err := translate.ConvertResponsesToChatCompletions(body)
	require.NoError(t, err)
	assert.False(t, conv.Requirements.NativeOnly)
	assert.True(t, conv.Requirements.FunctionTools)

	messages := gjson.GetBytes(conv.Body, "messages").Array()
	require.Len(t, messages, 4, "parallel function_call items must coalesce into one assistant message")
	assert.Equal(t, `["user","assistant","tool","tool"]`, gjson.GetBytes(conv.Body, "messages.#.role").Raw)

	toolCalls := messages[1].Get("tool_calls").Array()
	require.Len(t, toolCalls, 2)
	assert.Equal(t, "call_1", toolCalls[0].Get("id").Str)
	assert.Equal(t, "read_file", toolCalls[0].Get("function.name").Str)
	assert.Equal(t, `{"path":"a.go"}`, toolCalls[0].Get("function.arguments").Str)
	assert.Equal(t, "call_2", toolCalls[1].Get("id").Str)
	assert.Equal(t, "grep_files", toolCalls[1].Get("function.name").Str)
	assert.Equal(t, `{"pattern":"TODO"}`, toolCalls[1].Get("function.arguments").Str)

	assert.Equal(t, "call_1", messages[2].Get("tool_call_id").Str)
	assert.Equal(t, "package a", messages[2].Get("content").Str)
	assert.Equal(t, "call_2", messages[3].Get("tool_call_id").Str)
	assert.Equal(t, "a.go:1:TODO", messages[3].Get("content").Str)

	env, err := translate.ParseOpenAI(conv.Body)
	require.NoError(t, err)

	anthropic, err := env.PrepareAnthropic(nil, translate.EmitOptions{TargetModel: "claude-sonnet-5"})
	require.NoError(t, err)
	assert.Equal(t, `["user","assistant","user"]`, gjson.GetBytes(anthropic.Body, "messages.#.role").Raw)
	assert.Equal(t, `["call_1","call_2"]`, gjson.GetBytes(anthropic.Body, `messages.1.content.#(type=="tool_use")#.id`).Raw)
	assert.Equal(t, `["call_1","call_2"]`, gjson.GetBytes(anthropic.Body, `messages.2.content.#(type=="tool_result")#.tool_use_id`).Raw)

	gemini, err := env.PrepareGemini(nil, translate.EmitOptions{TargetModel: "gemini-2.5-pro"})
	require.NoError(t, err)
	assert.Equal(t, `["user","model","user"]`, gjson.GetBytes(gemini.Body, "contents.#.role").Raw)
	assert.Equal(t, `["read_file","grep_files"]`, gjson.GetBytes(gemini.Body, "contents.1.parts.#.functionCall.name").Raw)
	assert.Equal(t, `["read_file","grep_files"]`, gjson.GetBytes(gemini.Body, "contents.2.parts.#.functionResponse.name").Raw)
}

func TestConvertResponsesToChatCompletions_CoalescesParallelCallsAcrossDroppedReasoning(t *testing.T) {
	body := []byte(`{
		"model": "gpt-5",
		"input": [
			{"type": "message", "role": "user", "content": "read both"},
			{"type": "function_call", "call_id": "call_1", "name": "read_file", "arguments": "{\"path\":\"a.go\"}"},
			{"type": "reasoning", "id": "rs_router_1", "summary": [{"type": "summary_text", "text": "also check b"}]},
			{"type": "function_call", "call_id": "call_2", "name": "read_file", "arguments": "{\"path\":\"b.go\"}"},
			{"type": "function_call_output", "call_id": "call_1", "output": "a"},
			{"type": "function_call_output", "call_id": "call_2", "output": "b"}
		]
	}`)

	conv, err := translate.ConvertResponsesToChatCompletions(body)
	require.NoError(t, err)
	assert.False(t, conv.Requirements.NativeOnly)
	assert.Equal(t, `["user","assistant","tool","tool"]`, gjson.GetBytes(conv.Body, "messages.#.role").Raw)
	assert.Equal(t, `["call_1","call_2"]`, gjson.GetBytes(conv.Body, "messages.1.tool_calls.#.id").Raw)
}

func TestConvertResponsesToChatCompletions_ParallelCallsPreserveTextAndSequentialTurns(t *testing.T) {
	t.Run("preceding assistant text stays intact before coalesced tool calls", func(t *testing.T) {
		body := []byte(`{
			"model": "gpt-5",
			"input": [
				{"type": "message", "role": "user", "content": "inspect both"},
				{"type": "message", "role": "assistant", "content": [{"type": "output_text", "text": "Checking both files."}]},
				{"type": "function_call", "call_id": "call_1", "name": "read_file", "arguments": "{\"path\":\"a.go\"}"},
				{"type": "function_call", "call_id": "call_2", "name": "read_file", "arguments": "{\"path\":\"b.go\"}"},
				{"type": "function_call_output", "call_id": "call_1", "output": "a"},
				{"type": "function_call_output", "call_id": "call_2", "output": "b"}
			]
		}`)

		conv, err := translate.ConvertResponsesToChatCompletions(body)
		require.NoError(t, err)
		assert.Equal(t, `["user","assistant","assistant","tool","tool"]`, gjson.GetBytes(conv.Body, "messages.#.role").Raw)
		assert.Equal(t, "Checking both files.", gjson.GetBytes(conv.Body, "messages.1.content").Str)
		assert.False(t, gjson.GetBytes(conv.Body, "messages.1.tool_calls").Exists())
		assert.Equal(t, `["call_1","call_2"]`, gjson.GetBytes(conv.Body, "messages.2.tool_calls.#.id").Raw)
	})

	t.Run("sequential tool turns separated by outputs stay separate", func(t *testing.T) {
		body := []byte(`{
			"model": "gpt-5",
			"input": [
				{"type": "message", "role": "user", "content": "step by step"},
				{"type": "function_call", "call_id": "call_1", "name": "read_file", "arguments": "{\"path\":\"a.go\"}"},
				{"type": "function_call_output", "call_id": "call_1", "output": "a"},
				{"type": "function_call", "call_id": "call_2", "name": "read_file", "arguments": "{\"path\":\"b.go\"}"},
				{"type": "function_call_output", "call_id": "call_2", "output": "b"}
			]
		}`)

		conv, err := translate.ConvertResponsesToChatCompletions(body)
		require.NoError(t, err)
		assert.Equal(t, `["user","assistant","tool","assistant","tool"]`, gjson.GetBytes(conv.Body, "messages.#.role").Raw)
		assert.Equal(t, `["call_1"]`, gjson.GetBytes(conv.Body, "messages.1.tool_calls.#.id").Raw)
		assert.Equal(t, `["call_2"]`, gjson.GetBytes(conv.Body, "messages.3.tool_calls.#.id").Raw)
	})
}
