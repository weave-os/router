package translate_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResponsesWriter_RestoresCodexCustomToolFromSplitChatArguments(t *testing.T) {
	rec := httptest.NewRecorder()
	w := translate.NewResponsesWriter(rec, "gpt-5.6-sol")
	w.SetToolMappings(map[string]translate.ResponsesToolMapping{
		"ww_custom_exec": {Alias: "ww_custom_exec", Name: "exec", Custom: true},
	})
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("x-router-model", "moonshotai/kimi-k2.7")
	w.WriteHeader(200)

	for _, chunk := range []string{
		`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_exec","type":"function","function":{"name":"ww_custom_exec","arguments":"{\"input\":\"const x = "}}]},"finish_reason":null}]}` + "\n\n",
		`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"1;\"}"}}]},"finish_reason":null}]}` + "\n\n",
		`data: {"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}` + "\n\n",
		"data: [DONE]\n\n",
	} {
		_, err := w.Write([]byte(chunk))
		require.NoError(t, err)
	}
	require.NoError(t, w.Finalize())

	events := parseSSEEvents(t, rec.Body.Bytes())
	var added, delta, done, completed map[string]any
	for _, event := range events {
		switch event["type"] {
		case "response.output_item.added":
			item, _ := event["item"].(map[string]any)
			if item["type"] == "custom_tool_call" {
				added = event
			}
		case "response.custom_tool_call_input.delta":
			delta = event
		case "response.output_item.done":
			item, _ := event["item"].(map[string]any)
			if item["type"] == "custom_tool_call" {
				done = event
			}
		case "response.completed":
			completed = event
		}
		assert.NotEqual(t, "response.function_call_arguments.delta", event["type"])
		assert.NotEqual(t, "response.function_call_arguments.done", event["type"])
	}
	require.NotNil(t, added)
	require.NotNil(t, delta)
	require.NotNil(t, done)
	require.NotNil(t, completed)
	assert.Equal(t, "const x = 1;", delta["delta"])
	item := mustAs[map[string]any](t, done["item"])
	assert.Equal(t, "exec", item["name"])
	assert.Equal(t, "call_exec", item["call_id"])
	assert.Equal(t, "const x = 1;", item["input"])
	// ctc_ required for custom_tool_call; Codex replays this id next turn.
	assert.Truef(t, strings.HasPrefix(mustAs[string](t, item["id"]), "ctc_"), "custom_tool_call id %q must start with ctc_", item["id"])
	output := mustAs[[]any](t, mustAs[map[string]any](t, completed["response"])["output"])
	assert.Equal(t, "custom_tool_call", mustAs[map[string]any](t, output[0])["type"])
	assert.Equal(t, "const x = 1;", mustAs[map[string]any](t, output[0])["input"])
	assert.Truef(t, strings.HasPrefix(mustAs[string](t, mustAs[map[string]any](t, output[0])["id"]), "ctc_"), "response.completed custom_tool_call id %q must start with ctc_", mustAs[map[string]any](t, output[0])["id"])
}

func TestResponsesWriter_RecoversRawCustomToolArguments(t *testing.T) {
	tests := []struct {
		name      string
		arguments []string
		want      string
	}{
		{
			name:      "split_raw_input",
			arguments: []string{"text((1 + ", "2) * 3);"},
			want:      "text((1 + 2) * 3);",
		},
		{
			name:      "json_string_literal",
			arguments: []string{`"text(1);"`},
			want:      "text(1);",
		},
		{
			name:      "input_wrapper",
			arguments: []string{`{"input":"x"}`},
			want:      "x",
		},
		{
			name:      "raw_whitespace",
			arguments: []string{"  text(1); \n"},
			want:      "  text(1); \n",
		},
	}

	mappings := customExecToolMappings(t)
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			w := translate.NewResponsesWriter(rec, "synthetic-model")
			w.SetToolMappings(mappings)
			require.NoError(t, w.Prelude(true))

			for index, arguments := range test.arguments {
				finishReason := any(nil)
				if index == len(test.arguments)-1 {
					finishReason = "tool_calls"
				}
				_, err := w.Write(customExecToolChunk(t, arguments, index == 0, finishReason))
				require.NoError(t, err)
			}
			require.NoError(t, w.Finalize())

			var done map[string]any
			for _, event := range parseSSEEvents(t, rec.Body.Bytes()) {
				if event["type"] != "response.output_item.done" {
					continue
				}
				item, _ := event["item"].(map[string]any)
				if item["type"] == "custom_tool_call" {
					done = item
					break
				}
			}
			require.NotNil(t, done)
			assert.Equal(t, test.want, done["input"])
		})
	}
}

func TestResponsesWriter_CustomToolObjectErrorsRemainTyped(t *testing.T) {
	w := translate.NewResponsesWriter(httptest.NewRecorder(), "synthetic-model")
	w.SetToolMappings(customExecToolMappings(t))
	require.NoError(t, w.Prelude(true))
	_, err := w.Write(customExecToolChunk(t, `{"input":"x","extra":1}`, true, "tool_calls"))
	if err == nil {
		err = w.Finalize()
	}
	require.ErrorIs(t, err, translate.ErrCustomToolArguments)
	require.ErrorContains(t, err, "expected exactly one input field")
}

func TestResponsesWriter_RejectsNullCustomToolInput(t *testing.T) {
	for _, test := range []struct {
		name      string
		streaming bool
	}{
		{name: "buffered"},
		{name: "streaming", streaming: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			w := translate.NewResponsesWriter(rec, "synthetic-model")
			w.SetToolMappings(customExecToolMappings(t))
			var body []byte
			if test.streaming {
				require.NoError(t, w.Prelude(true))
				body = customExecToolChunk(t, `{"input":null}`, true, "tool_calls")
			} else {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				body = []byte(`{"choices":[{"message":{"role":"assistant","tool_calls":[{"id":"call_exec","type":"function","function":{"name":"exec","arguments":"{\"input\":null}"}}]},"finish_reason":"tool_calls"}]}`)
			}
			_, err := w.Write(body)
			if err == nil {
				err = w.Finalize()
			}
			require.ErrorIs(t, err, translate.ErrCustomToolArguments, rec.Body.String())
			if test.streaming {
				if closeErr := w.FinalizeError(err); closeErr != nil {
					require.ErrorIs(t, closeErr, translate.ErrCustomToolArguments)
				}
				assert.Contains(t, rec.Body.String(), `"type":"response.failed"`)
				assert.NotContains(t, rec.Body.String(), `"type":"response.completed"`)
				assert.NotContains(t, rec.Body.String(), `"type":"response.custom_tool_call_input.done"`)
			} else {
				assert.Equal(t, http.StatusBadGateway, rec.Code)
				assert.JSONEq(t, `{"error":{"message":"translation failed","type":"api_error"}}`, rec.Body.String())
			}
		})
	}
}

func TestResponsesWriter_NonCustomToolStillFallsBackForRawArguments(t *testing.T) {
	rec := httptest.NewRecorder()
	w := translate.NewResponsesWriter(rec, "synthetic-model")
	require.NoError(t, w.Prelude(true))
	_, err := w.Write(nonCustomToolChunk(t, "raw tool input", "tool_calls"))
	require.NoError(t, err)
	require.NoError(t, w.Finalize())

	for _, event := range parseSSEEvents(t, rec.Body.Bytes()) {
		if event["type"] != "response.output_item.done" {
			continue
		}
		item, _ := event["item"].(map[string]any)
		if item["type"] == "function_call" {
			assert.Equal(t, "{}", item["arguments"])
			return
		}
	}
	t.Fatal("missing function_call output item")
}

func TestResponsesWriter_NonStreamingCustomToolAcceptsRawArguments(t *testing.T) {
	rec := httptest.NewRecorder()
	w := translate.NewResponsesWriter(rec, "synthetic-model")
	w.SetToolMappings(customExecToolMappings(t))
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(200)
	body := map[string]any{
		"choices": []any{map[string]any{"message": map[string]any{
			"role": "assistant",
			"tool_calls": []any{map[string]any{
				"id": "call_exec", "type": "function",
				"function": map[string]any{"name": "exec", "arguments": "text(1);"},
			}},
		}}},
	}
	raw, err := json.Marshal(body)
	require.NoError(t, err)
	_, err = w.Write(raw)
	require.NoError(t, err)
	require.NoError(t, w.Finalize())

	var response map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &response))
	output := mustAs[[]any](t, response["output"])
	require.Len(t, output, 1)
	assert.Equal(t, "custom_tool_call", mustAs[map[string]any](t, output[0])["type"])
	assert.Equal(t, "text(1);", mustAs[map[string]any](t, output[0])["input"])
}

func customExecToolMappings(t *testing.T) map[string]translate.ResponsesToolMapping {
	t.Helper()
	conversion, err := translate.ConvertResponsesToChatCompletionsWithOptions(
		[]byte(`{"model":"synthetic-model","stream":true,"input":"Use exec.","tools":[{"type":"custom","name":"exec","description":"Run JavaScript.","format":{"type":"grammar","syntax":"javascript","definition":"program"}}]}`),
		translate.ResponsesConversionOptions{PortableCodex: true},
	)
	require.NoError(t, err)
	require.Len(t, conversion.ToolMappings, 1)
	require.True(t, conversion.ToolMappings["exec"].Custom)
	return conversion.ToolMappings
}

func customExecToolChunk(t *testing.T, arguments string, includeName bool, finishReason any) []byte {
	t.Helper()
	function := map[string]any{"arguments": arguments}
	toolCall := map[string]any{"index": 0, "function": function}
	if includeName {
		toolCall["id"] = "call_exec"
		toolCall["type"] = "function"
		function["name"] = "exec"
	}
	return responsesToolChunk(t, toolCall, finishReason)
}

func nonCustomToolChunk(t *testing.T, arguments string, finishReason any) []byte {
	t.Helper()
	return responsesToolChunk(t, map[string]any{
		"index": 0, "id": "call_other", "type": "function",
		"function": map[string]any{"name": "run_shell", "arguments": arguments},
	}, finishReason)
}

func responsesToolChunk(t *testing.T, toolCall map[string]any, finishReason any) []byte {
	t.Helper()
	payload, err := json.Marshal(map[string]any{
		"choices": []any{map[string]any{
			"index": 0, "delta": map[string]any{"tool_calls": []any{toolCall}},
			"finish_reason": finishReason,
		}},
	})
	require.NoError(t, err)
	return []byte("data: " + string(payload) + "\n\n")
}

func TestResponsesWriter_RestoresCodexFunctionNamespace(t *testing.T) {
	rec := httptest.NewRecorder()
	w := translate.NewResponsesWriter(rec, "gpt-5.6-sol")
	w.SetToolMappings(map[string]translate.ResponsesToolMapping{
		"ww_fn_collaboration_send_message": {
			Alias: "ww_fn_collaboration_send_message", Name: "send_message", Namespace: "collaboration",
		},
	})
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(200)
	_, err := w.Write([]byte(`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_send","type":"function","function":{"name":"ww_fn_collaboration_send_message","arguments":"{\"target\":\"/root\"}"}}]},"finish_reason":"tool_calls"}]}` + "\n\n"))
	require.NoError(t, err)
	require.NoError(t, w.Finalize())

	events := parseSSEEvents(t, rec.Body.Bytes())
	for _, event := range events {
		if event["type"] != "response.output_item.done" {
			continue
		}
		item := mustAs[map[string]any](t, event["item"])
		if item["type"] != "function_call" {
			continue
		}
		assert.Equal(t, "send_message", item["name"])
		assert.Equal(t, "collaboration", item["namespace"])
		assert.JSONEq(t, `{"target":"/root"}`, mustAs[string](t, item["arguments"]))
		assert.Truef(t, strings.HasPrefix(mustAs[string](t, item["id"]), "fc_"), "function_call id %q must start with fc_", item["id"])
		return
	}
	t.Fatal("missing namespaced function_call output item")
}

func TestResponsesWriter_NonStreamingRestoresCodexCustomTool(t *testing.T) {
	rec := httptest.NewRecorder()
	w := translate.NewResponsesWriter(rec, "gpt-5.6-sol")
	w.SetToolMappings(map[string]translate.ResponsesToolMapping{
		"ww_custom_exec": {Alias: "ww_custom_exec", Name: "exec", Custom: true},
	})
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(200)
	body := map[string]any{
		"choices": []any{map[string]any{"message": map[string]any{
			"role": "assistant",
			"tool_calls": []any{map[string]any{
				"id": "call_exec", "type": "function",
				"function": map[string]any{"name": "ww_custom_exec", "arguments": `{"input":"return 1;"}`},
			}},
		}}},
	}
	raw, err := json.Marshal(body)
	require.NoError(t, err)
	_, err = w.Write(raw)
	require.NoError(t, err)
	require.NoError(t, w.Finalize())

	var response map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &response))
	output := mustAs[[]any](t, response["output"])
	assert.Equal(t, "custom_tool_call", mustAs[map[string]any](t, output[0])["type"])
	assert.Equal(t, "exec", mustAs[map[string]any](t, output[0])["name"])
	assert.Equal(t, "return 1;", mustAs[map[string]any](t, output[0])["input"])
	assert.Truef(t, strings.HasPrefix(mustAs[string](t, mustAs[map[string]any](t, output[0])["id"]), "ctc_"), "non-streaming custom_tool_call id %q must start with ctc_", mustAs[map[string]any](t, output[0])["id"])
}

func TestResponsesWriter_RejectsMalformedCodexCustomWrapperAndTerminatesFailed(t *testing.T) {
	rec := httptest.NewRecorder()
	w := translate.NewResponsesWriter(rec, "gpt-5.6-sol")
	w.SetToolMappings(map[string]translate.ResponsesToolMapping{
		"exec": {Alias: "exec", Name: "exec", Custom: true},
	})
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(200)

	_, err := w.Write([]byte(`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_exec","type":"function","function":{"name":"exec","arguments":"{\"input\":\"ok\",\"extra\":true}"}}]},"finish_reason":"tool_calls"}]}` + "\n\n"))
	require.ErrorContains(t, err, "expected exactly one input field")
	require.Error(t, w.FinalizeError(err))

	events := parseSSEEvents(t, rec.Body.Bytes())
	var failed bool
	for _, event := range events {
		assert.NotEqual(t, "response.completed", event["type"])
		if event["type"] == "response.failed" {
			failed = true
		}
	}
	assert.True(t, failed, "a malformed custom call must terminate the committed Codex stream")
}

func TestResponsesWriter_PortableCodexBuffersUntilLateCustomToolName(t *testing.T) {
	rec := httptest.NewRecorder()
	w := translate.NewResponsesWriter(rec, "gpt-5.6-sol")
	w.SetToolMappings(map[string]translate.ResponsesToolMapping{
		"exec": {Alias: "exec", Name: "exec", Custom: true},
	})
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(200)

	for _, chunk := range []string{
		`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_exec","type":"function","function":{"arguments":"{\"input\":\"return "}}]},"finish_reason":null}]}` + "\n\n",
		`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"name":"exec","arguments":"1;\"}"}}]},"finish_reason":"tool_calls"}]}` + "\n\n",
	} {
		_, err := w.Write([]byte(chunk))
		require.NoError(t, err)
	}
	require.NoError(t, w.Finalize())

	events := parseSSEEvents(t, rec.Body.Bytes())
	var customAdded, customDone bool
	for _, event := range events {
		if event["type"] != "response.output_item.added" && event["type"] != "response.output_item.done" {
			continue
		}
		item := mustAs[map[string]any](t, event["item"])
		assert.NotEmpty(t, item["name"])
		assert.Equal(t, "custom_tool_call", item["type"])
		// id must be ctc_ even though name (and thus mapping.Custom) arrives late.
		assert.Truef(t, strings.HasPrefix(mustAs[string](t, item["id"]), "ctc_"), "late-named custom_tool_call id %q must start with ctc_", item["id"])
		customAdded = customAdded || event["type"] == "response.output_item.added"
		customDone = customDone || event["type"] == "response.output_item.done"
		if event["type"] == "response.output_item.done" {
			assert.Equal(t, "return 1;", item["input"])
		}
	}
	assert.True(t, customAdded)
	assert.True(t, customDone)
}

func TestResponsesWriter_PortableCodexSuppressesNamelessToolCall(t *testing.T) {
	rec := httptest.NewRecorder()
	w := translate.NewResponsesWriter(rec, "gpt-5.6-sol")
	w.SetToolMappings(map[string]translate.ResponsesToolMapping{
		"exec": {Alias: "exec", Name: "exec", Custom: true},
	})
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(200)

	_, err := w.Write([]byte(`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_bad","type":"function","function":{"arguments":"{}"}}]},"finish_reason":"tool_calls"}]}` + "\n\n"))
	require.ErrorIs(t, err, providers.ErrUpstreamEmptyCompletion)
	require.NoError(t, w.FinalizeError(err))
	assert.Contains(t, rec.Body.String(), `"type":"response.failed"`)
	assert.NotContains(t, rec.Body.String(), `"type":"function_call"`)
	assert.NotContains(t, rec.Body.String(), `"type":"custom_tool_call"`)
}

func TestResponsesWriter_WithoutCodexMappingsPreservesLegacyFunctionShape(t *testing.T) {
	rec := httptest.NewRecorder()
	w := translate.NewResponsesWriter(rec, "gpt-5.6-sol")
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(200)
	_, err := w.Write([]byte(`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_lookup","type":"function","function":{"name":"lookup","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}` + "\n\n"))
	require.NoError(t, err)
	require.NoError(t, w.Finalize())

	events := parseSSEEvents(t, rec.Body.Bytes())
	for _, event := range events {
		if event["type"] != "response.output_item.added" && event["type"] != "response.output_item.done" {
			continue
		}
		item, ok := event["item"].(map[string]any)
		if !ok || item["type"] != "function_call" {
			continue
		}
		_, hasNamespace := item["namespace"]
		assert.False(t, hasNamespace, "non-Codex translated Responses output must retain its legacy shape")
	}
}

// Anthropic streams no input_json_delta when max_tokens lands inside a
// tool_use block, so the call surfaces with its `{}` placeholder and a
// length finish; that is a truncation, not a malformed call.
func TestResponsesWriter_CustomToolCutOffByOutputLimitIsTruncation(t *testing.T) {
	w := translate.NewResponsesWriter(httptest.NewRecorder(), "synthetic-model")
	w.SetToolMappings(customExecToolMappings(t))
	require.NoError(t, w.Prelude(true))
	_, err := w.Write(customExecToolChunk(t, `{}`, true, "length"))
	if err == nil {
		err = w.Finalize()
	}
	require.ErrorIs(t, err, translate.ErrToolCallTruncated)
	require.ErrorIs(t, err, translate.ErrCustomToolArguments)
}

func TestResponsesWriter_NonStreamingCustomToolCutOffByOutputLimitIsTruncation(t *testing.T) {
	w := translate.NewResponsesWriter(httptest.NewRecorder(), "synthetic-model")
	w.SetToolMappings(customExecToolMappings(t))
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(200)
	raw, err := json.Marshal(map[string]any{
		"choices": []any{map[string]any{
			"finish_reason": "length",
			"message": map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{
				"id": "call_exec", "type": "function",
				"function": map[string]any{"name": "exec", "arguments": "{}"},
			}}},
		}},
	})
	require.NoError(t, err)
	_, err = w.Write(raw)
	require.NoError(t, err)
	err = w.Finalize()
	require.ErrorIs(t, err, translate.ErrToolCallTruncated)
	require.ErrorIs(t, err, translate.ErrCustomToolArguments)
}
