package translate_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/translate"
)

func TestRoutingFeatures_AnthropicAssistantToolCallCount(t *testing.T) {
	body := mustMarshalJSON(t, map[string]any{
		"model":      "claude-sonnet-5",
		"max_tokens": 256,
		"messages": []any{
			map[string]any{"role": "user", "content": "inspect"},
			map[string]any{"role": "assistant", "content": "starting inspection"},
			map[string]any{"role": "assistant", "content": []any{
				map[string]any{"type": "tool_use", "id": "t1", "name": "Read", "input": map[string]any{"path": "a.go"}},
				map[string]any{"type": "tool_use", "id": "t2", "name": "Now", "input": map[string]any{}},
				map[string]any{"type": "server_tool_use", "id": "t3", "name": "web_search", "input": map[string]any{"query": "go"}},
				map[string]any{"type": "mcp_tool_use", "id": "t4", "name": "lookup", "input": map[string]any{"id": "1"}},
			}},
			map[string]any{"role": "user", "content": []any{
				map[string]any{"type": "tool_result", "tool_use_id": "t1", "content": "ok"},
			}},
			map[string]any{"role": "assistant", "content": "Done."},
			map[string]any{"role": "user", "content": "now add tests"},
		},
	})
	envelope, err := translate.ParseAnthropic(body)
	require.NoError(t, err)
	assert.Empty(t, envelope.AssistantToolCallSignatures())
	assert.Equal(t, 4, envelope.RoutingFeatures().AssistantToolCallCount)

	malformed, err := translate.ParseAnthropic([]byte(`{"model":"claude-sonnet-5","messages":"invalid"}`))
	require.NoError(t, err)
	assert.Zero(t, malformed.RoutingFeatures().AssistantToolCallCount)
}

func TestRoutingFeatures_OpenAIAssistantToolCallCount(t *testing.T) {
	body := mustMarshalJSON(t, map[string]any{
		"model": "gpt-5.5",
		"messages": []any{
			map[string]any{"role": "user", "content": "inspect"},
			map[string]any{"role": "assistant", "content": "checking", "tool_calls": nil},
			map[string]any{"role": "assistant", "tool_calls": []any{
				map[string]any{"id": "1", "type": "function", "function": map[string]any{"name": "ls", "arguments": `{"path":"/tmp"}`}},
				map[string]any{"id": "2", "type": "function", "function": map[string]any{"name": "pwd", "arguments": `{}`}},
			}},
			map[string]any{"role": "tool", "tool_call_id": "1", "content": "a"},
			map[string]any{"role": "tool", "tool_call_id": "2", "content": "/tmp"},
			map[string]any{"role": "assistant", "function_call": map[string]any{"name": "legacy_fn", "arguments": `{}`}},
			map[string]any{"role": "user", "content": "continue"},
			map[string]any{"role": "assistant", "tool_calls": []any{
				map[string]any{"id": "3", "type": "function", "function": map[string]any{"name": "read", "arguments": `{"path":"a.go"}`}},
			}},
		},
	})
	envelope, err := translate.ParseOpenAI(body)
	require.NoError(t, err)
	assert.Len(t, envelope.AssistantToolCallSignatures(), 1)
	assert.Equal(t, 4, envelope.RoutingFeatures().AssistantToolCallCount)

	missingMessages, err := translate.ParseOpenAI([]byte(`{"model":"gpt-5.5"}`))
	require.NoError(t, err)
	assert.Zero(t, missingMessages.RoutingFeatures().AssistantToolCallCount)
}

func TestRoutingFeatures_ResponsesAssistantToolCallCount(t *testing.T) {
	fullResponsesBody := mustMarshalJSON(t, map[string]any{
		"model": "gpt-5.6-sol",
		"input": []any{
			map[string]any{"type": "message", "role": "user", "content": []any{map[string]any{"type": "input_text", "text": "inspect"}}},
			map[string]any{"type": "function_call", "call_id": "call_1", "name": "shell", "arguments": `{"cmd":"ls"}`},
			map[string]any{"type": "function_call_output", "call_id": "call_1", "output": "ok"},
			map[string]any{"type": "custom_tool_call", "call_id": "call_2", "name": "apply_patch", "input": "*** patch\n"},
			map[string]any{"type": "custom_tool_call_output", "call_id": "call_2", "output": "patched"},
			map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": "Done."}}},
			map[string]any{"type": "message", "role": "user", "content": []any{map[string]any{"type": "input_text", "text": "now run tests"}}},
		},
	})
	fullConversion, err := translate.ConvertResponsesToChatCompletionsWithOptions(
		fullResponsesBody, translate.ResponsesConversionOptions{PortableCodex: true},
	)
	require.NoError(t, err)
	fullEnvelope, err := translate.ParseOpenAI(fullConversion.Body)
	require.NoError(t, err)
	assert.Empty(t, fullEnvelope.AssistantToolCallSignatures())
	assert.Equal(t, 2, fullEnvelope.RoutingFeatures().AssistantToolCallCount)

	trimmedResponsesBody := mustMarshalJSON(t, map[string]any{
		"model": "gpt-5.6-sol",
		"input": []any{
			map[string]any{"type": "message", "role": "user", "content": []any{map[string]any{"type": "input_text", "text": "inspect"}}},
			map[string]any{"type": "custom_tool_call", "call_id": "call_2", "name": "apply_patch", "input": "*** patch\n"},
			map[string]any{"type": "custom_tool_call_output", "call_id": "call_2", "output": "patched"},
			map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": "Done."}}},
			map[string]any{"type": "message", "role": "user", "content": []any{map[string]any{"type": "input_text", "text": "now run tests"}}},
		},
	})
	trimmedConversion, err := translate.ConvertResponsesToChatCompletionsWithOptions(
		trimmedResponsesBody, translate.ResponsesConversionOptions{PortableCodex: true},
	)
	require.NoError(t, err)
	trimmedEnvelope, err := translate.ParseOpenAI(trimmedConversion.Body)
	require.NoError(t, err)
	assert.Equal(t, 1, trimmedEnvelope.RoutingFeatures().AssistantToolCallCount)
}

func TestRoutingFeatures_GeminiAssistantToolCallCount(t *testing.T) {
	body := mustMarshalJSON(t, map[string]any{
		"contents": []any{
			map[string]any{"role": "user", "parts": []any{map[string]any{"text": "inspect"}}},
			map[string]any{"role": "model", "parts": []any{
				map[string]any{"functionCall": map[string]any{"name": "Read", "args": map[string]any{"path": "a.go"}}},
				map[string]any{"function_call": map[string]any{"name": "Read", "args": map[string]any{"path": "b.go"}}},
			}},
			map[string]any{"role": "user", "parts": []any{
				map[string]any{"functionResponse": map[string]any{"name": "Read", "response": map[string]any{"ok": true}}},
			}},
			map[string]any{"role": "user", "parts": []any{map[string]any{"text": "now add tests"}}},
			map[string]any{"role": "model", "parts": []any{
				map[string]any{"functionCall": map[string]any{"name": "Edit", "args": map[string]any{"path": "a_test.go"}}},
			}},
		},
	})
	envelope, err := translate.ParseGemini(body)
	require.NoError(t, err)
	assert.Equal(t, 3, envelope.RoutingFeatures().AssistantToolCallCount)

	malformed, err := translate.ParseGemini([]byte(`{"contents":{}}`))
	require.NoError(t, err)
	assert.Zero(t, malformed.RoutingFeatures().AssistantToolCallCount)
}
