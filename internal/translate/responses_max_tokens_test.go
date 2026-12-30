package translate_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func driveTranslatedResponsesStream(t *testing.T, footer string, chunks ...string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	w := translate.NewResponsesWriter(rec, "client-model")
	if footer != "" {
		w.SetFooterText(footer)
	}
	require.NoError(t, w.Prelude(true))
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	for _, chunk := range chunks {
		_, err := w.Write([]byte(chunk))
		require.NoError(t, err)
	}
	require.NoError(t, w.Finalize())
	return rec
}

func driveTranslatedResponsesJSON(t *testing.T, footer, body string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	w := translate.NewResponsesWriter(rec, "client-model")
	if footer != "" {
		w.SetFooterText(footer)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, err := w.Write([]byte(body))
	require.NoError(t, err)
	require.NoError(t, w.Finalize())
	return rec
}

func TestResponsesWriter_MaxTokensStreamEmitsIncompleteAndSkipsFooter(t *testing.T) {
	const footer = "\n\n_Weave Router feedback:_ `$rf +` good"
	cases := []struct {
		name   string
		chunks []string
	}{
		{
			name: "usage on finish chunk",
			chunks: []string{
				`data: {"id":"c1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant","content":"Partial answer"},"finish_reason":null}]}` + "\n\n",
				`data: {"id":"c1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{},"finish_reason":"length"}],"usage":{"prompt_tokens":20,"completion_tokens":4096,"total_tokens":4116}}` + "\n\n",
				"data: [DONE]\n\n",
			},
		},
		{
			name: "usage on trailing chunk before DONE",
			chunks: []string{
				`data: {"id":"c1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant","content":"Partial answer"},"finish_reason":null}]}` + "\n\n",
				`data: {"id":"c1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{},"finish_reason":"length"}]}` + "\n\n",
				`data: {"id":"c1","object":"chat.completion.chunk","choices":[],"usage":{"prompt_tokens":20,"completion_tokens":4096,"total_tokens":4116}}` + "\n\n",
				"data: [DONE]\n\n",
			},
		},
		{
			name: "EOF after finish chunk without usage or DONE",
			chunks: []string{
				`data: {"id":"c1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant","content":"Partial answer"},"finish_reason":null}]}` + "\n\n",
				`data: {"id":"c1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{},"finish_reason":"length"}]}` + "\n\n",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := driveTranslatedResponsesStream(t, footer, tc.chunks...)
			raw := rec.Body.String()
			assert.Contains(t, raw, "event: response.incomplete\n")
			assert.NotContains(t, raw, "event: response.completed\n")
			assert.NotContains(t, raw, footer)

			events := parseSSEEvents(t, rec.Body.Bytes())
			terminal := events[len(events)-1]
			assert.Equal(t, "response.incomplete", terminal["type"])
			resp := mustAs[map[string]any](t, terminal["response"])
			assert.Equal(t, "incomplete", resp["status"])
			details := mustAs[map[string]any](t, resp["incomplete_details"])
			assert.Equal(t, "max_output_tokens", details["reason"])

			_, escErr := translate.ParseEscalationResponse(rec.Body.Bytes(), translate.EscalationResponseResponses)
			require.Error(t, escErr, "truncated cross-format Responses stream must not be accepted as a completed escalation continuation")
		})
	}
}

func TestResponsesWriter_MaxTokensNonStreamingEmitsIncompleteAndSkipsFooter(t *testing.T) {
	const footer = "\n\n_Weave Router feedback:_ `$rf +` good"
	body := `{"id":"c1","object":"chat.completion","model":"claude-sonnet-4-5","choices":[{"index":0,"message":{"role":"assistant","content":"Partial answer"},"finish_reason":"length"}],"usage":{"prompt_tokens":20,"completion_tokens":4096,"total_tokens":4116}}`

	rec := driveTranslatedResponsesJSON(t, footer, body)
	root := gjson.ParseBytes(rec.Body.Bytes())
	assert.Equal(t, "incomplete", root.Get("status").String())
	assert.Equal(t, "max_output_tokens", root.Get("incomplete_details.reason").String())
	assert.Equal(t, "Partial answer", root.Get("output.0.content.0.text").String())

	signals, ok := translate.ResponsesTerminal(rec.Body.Bytes())
	require.True(t, ok)
	assert.Equal(t, "length", signals.FinishReason)
	assert.True(t, signals.OutputLimitReached)

	_, escErr := translate.ParseEscalationResponse(rec.Body.Bytes(), translate.EscalationResponseResponses)
	require.Error(t, escErr, "truncated cross-format Responses JSON must not be accepted as a completed escalation continuation")
}

func TestResponsesWriter_NonStreamingStopStillAppendsFooter(t *testing.T) {
	const footer = "\n\n_Weave Router feedback:_ `$rf +` good"
	body := `{"id":"c1","object":"chat.completion","model":"claude-sonnet-4-5","choices":[{"index":0,"message":{"role":"assistant","content":"Complete answer"},"finish_reason":"stop"}],"usage":{"prompt_tokens":20,"completion_tokens":12,"total_tokens":32}}`

	rec := driveTranslatedResponsesJSON(t, footer, body)
	root := gjson.ParseBytes(rec.Body.Bytes())
	assert.Equal(t, "completed", root.Get("status").String())
	assert.False(t, root.Get("incomplete_details").Exists())
	assert.Equal(t, "Complete answer"+footer, root.Get("output.0.content.0.text").String())
}

func TestResponsesWriter_NonStreamingMissingFinishReasonSkipsFooter(t *testing.T) {
	const footer = "\n\n_Weave Router feedback:_ `$rf +` good"
	body := `{"id":"c1","object":"chat.completion","model":"claude-sonnet-4-5","choices":[{"index":0,"message":{"role":"assistant","content":"Answer"},"finish_reason":null}],"usage":{"prompt_tokens":20,"completion_tokens":12,"total_tokens":32}}`

	rec := driveTranslatedResponsesJSON(t, footer, body)
	root := gjson.ParseBytes(rec.Body.Bytes())
	assert.Equal(t, "completed", root.Get("status").String())
	assert.Equal(t, "Answer", root.Get("output.0.content.0.text").String())
}

func TestResponsesWriter_SurvivingToolCallOnLengthStaysCompleted(t *testing.T) {
	t.Run("streaming", func(t *testing.T) {
		rec := driveTranslatedResponsesStream(t, "",
			`data: {"id":"c1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"Edit","arguments":"{\"path\":\"a.go\"}"}}]},"finish_reason":null}]}`+"\n\n",
			`data: {"id":"c1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{},"finish_reason":"length"}],"usage":{"prompt_tokens":20,"completion_tokens":4096,"total_tokens":4116}}`+"\n\n",
			"data: [DONE]\n\n",
		)
		events := parseSSEEvents(t, rec.Body.Bytes())
		terminal := events[len(events)-1]
		assert.Equal(t, "response.completed", terminal["type"])
		resp := mustAs[map[string]any](t, terminal["response"])
		assert.Equal(t, "completed", resp["status"])
		assert.Nil(t, resp["incomplete_details"])
		output := mustAs[[]any](t, resp["output"])
		require.Len(t, output, 1)
		call := mustAs[map[string]any](t, output[0])
		assert.Equal(t, "function_call", call["type"])
		assert.Equal(t, "Edit", call["name"])
		assert.Equal(t, `{"path":"a.go"}`, call["arguments"])
	})

	t.Run("non-streaming", func(t *testing.T) {
		body := `{"id":"c1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":null,"tool_calls":[{"id":"call_1","type":"function","function":{"name":"Edit","arguments":"{\"path\":\"a.go\"}"}}]},"finish_reason":"length"}],"usage":{"prompt_tokens":20,"completion_tokens":4096,"total_tokens":4116}}`
		rec := driveTranslatedResponsesJSON(t, "", body)
		root := gjson.ParseBytes(rec.Body.Bytes())
		assert.Equal(t, "completed", root.Get("status").String())
		assert.False(t, root.Get("incomplete_details").Exists())
		assert.Equal(t, "function_call", root.Get("output.0.type").String())
		assert.Equal(t, "Edit", root.Get("output.0.name").String())
		assert.Equal(t, `{"path":"a.go"}`, root.Get("output.0.arguments").String())
	})
}

func TestResponsesWriter_HiddenReasoningCap(t *testing.T) {
	t.Run("implicit status", func(t *testing.T) {
		rec := httptest.NewRecorder()
		w := translate.NewResponsesWriter(rec, "synthetic-model")
		_, err := w.Write([]byte(`{"choices":[{"message":{"content":null},"finish_reason":"length"}]}`))
		require.NoError(t, err)
		require.NoError(t, w.ValidateBufferedTranslatedCompletion())
		require.NoError(t, w.Finalize())
		assert.Equal(t, http.StatusOK, rec.Code)
		resp := gjson.ParseBytes(rec.Body.Bytes())
		assert.Equal(t, "incomplete", resp.Get("status").Str)
		assert.Equal(t, "[]", resp.Get("output").Raw)
	})

	t.Run("stream without output", func(t *testing.T) {
		rec := driveTranslatedResponsesStream(t, "",
			`data: {"choices":[{"index":0,"delta":{},"finish_reason":"length"}]}`+"\n\n",
			"data: [DONE]\n\n",
		)
		events := parseSSEEvents(t, rec.Body.Bytes())
		terminal := events[len(events)-1]
		require.Equal(t, "response.incomplete", terminal["type"])
		resp := mustAs[map[string]any](t, terminal["response"])
		assert.Empty(t, resp["output"])
	})
}
