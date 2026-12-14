package translate_test

import (
	"encoding/base64"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func streamSignedGeminiToolCall(t *testing.T, signedID string) []any {
	t.Helper()
	rec := httptest.NewRecorder()
	w := translate.NewResponsesWriter(rec, "gemini-4-neon")
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(200)
	for _, c := range []string{
		`data: {"choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"` + signedID + `","function":{"name":"do","arguments":"{}"}}]},"finish_reason":null}]}` + "\n\n",
		`data: {"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}` + "\n\n",
		"data: [DONE]\n\n",
	} {
		_, err := w.Write([]byte(c))
		require.NoError(t, err)
	}
	require.NoError(t, w.Finalize())
	var items []any
	for _, e := range parseSSEEvents(t, rec.Body.Bytes()) {
		if e["type"] == "response.output_item.done" {
			items = append(items, e["item"])
		}
	}
	return items
}

func TestResponsesWriter_GeminiThoughtSignatureSurvivesCodexRoundTrip(t *testing.T) {
	encodedSig := base64.RawURLEncoding.EncodeToString([]byte("gemini-sig"))
	items := streamSignedGeminiToolCall(t, "call_a__thought__"+encodedSig)

	var callID string
	for _, raw := range items {
		item := mustAs[map[string]any](t, raw)
		if item["type"] == "function_call" {
			callID = mustAs[string](t, item["call_id"])
		}
	}
	require.NotEmpty(t, callID)
	assert.LessOrEqual(t, len(callID), 64, "Codex-facing call_id must stay within OpenAI's 64-character limit")

	input := append([]any{map[string]any{"type": "message", "role": "user", "content": "go"}}, items...)
	input = append(input, map[string]any{"type": "function_call_output", "call_id": callID, "output": "done"})
	next, err := json.Marshal(map[string]any{"model": "weave-auto", "input": input, "tools": []any{map[string]any{"type": "function", "name": "do", "parameters": map[string]any{"type": "object"}}}})
	require.NoError(t, err)

	for _, portable := range []bool{false, true} {
		conv, err := translate.ConvertResponsesToChatCompletionsWithOptions(next, translate.ResponsesConversionOptions{PortableCodex: portable})
		require.NoError(t, err)
		assert.False(t, conv.Requirements.NativeOnly, "portable=%v: the signature carrier must not force native-only routing", portable)
		var toolCallIDs, toolResultIDs []string
		gjson.GetBytes(conv.Body, "messages").ForEach(func(_, msg gjson.Result) bool {
			msg.Get("tool_calls").ForEach(func(_, tc gjson.Result) bool {
				toolCallIDs = append(toolCallIDs, tc.Get("id").Str)
				return true
			})
			if msg.Get("role").Str == "tool" {
				toolResultIDs = append(toolResultIDs, msg.Get("tool_call_id").Str)
			}
			return true
		})
		require.Len(t, toolCallIDs, 1, "portable=%v", portable)
		assert.True(t, strings.HasSuffix(toolCallIDs[0], "__thought__"+encodedSig), "portable=%v: the next turn must carry Gemini's thought signature, or Gemini models are excluded for unsigned history", portable)
		assert.Equal(t, toolCallIDs, toolResultIDs, "portable=%v: tool results must keep pairing with their calls", portable)
	}
}

func TestStripRouterReasoningFromResponsesInput_DropsGeminiSignatureCarrier(t *testing.T) {
	encodedSig := base64.RawURLEncoding.EncodeToString([]byte("gemini-sig"))
	items := streamSignedGeminiToolCall(t, "call_a__thought__"+encodedSig)
	body, err := json.Marshal(map[string]any{"model": "gpt-6.2-sol", "input": items})
	require.NoError(t, err)

	native, err := translate.StripRouterReasoningFromResponsesInput(body)
	require.NoError(t, err)

	gjson.GetBytes(native, "input").ForEach(func(_, item gjson.Result) bool {
		assert.NotEqual(t, "reasoning", item.Get("type").Str, "OpenAI cannot decrypt a router-authored signature carrier")
		return true
	})
}
