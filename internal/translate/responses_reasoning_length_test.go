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

func TestResponsesWriter_ReasoningOnlyLengthNonStreamingSettlesIncomplete(t *testing.T) {
	rec := httptest.NewRecorder()
	w := translate.NewResponsesWriter(rec, "synthetic-model")
	_, err := w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":null,"reasoning_content":"thinking..."},"finish_reason":"length"}],"usage":{"prompt_tokens":2,"completion_tokens":24,"total_tokens":26}}`))
	require.NoError(t, err)
	require.NoError(t, w.ValidateBufferedTranslatedCompletion())
	require.NoError(t, w.Finalize())
	require.Equal(t, http.StatusOK, rec.Code)
	resp := gjson.ParseBytes(rec.Body.Bytes())
	assert.Equal(t, "incomplete", resp.Get("status").Str)
	assert.Equal(t, "max_output_tokens", resp.Get("incomplete_details.reason").Str)
	assert.Equal(t, "reasoning", resp.Get("output.0.type").Str)
	assert.Equal(t, "thinking...", resp.Get("output.0.summary.0.text").Str)
}

func TestResponsesWriter_ReasoningOnlyLengthStreamingSettlesIncomplete(t *testing.T) {
	rec := driveTranslatedResponsesStream(t, "",
		`data: {"choices":[{"index":0,"delta":{"reasoning_content":"thinking..."},"finish_reason":null}]}`+"\n\n",
		`data: {"choices":[{"index":0,"delta":{},"finish_reason":"length"}],"usage":{"prompt_tokens":2,"completion_tokens":24,"total_tokens":26}}`+"\n\n",
	)
	events := parseSSEEvents(t, rec.Body.Bytes())
	terminal := events[len(events)-1]
	require.Equal(t, "response.incomplete", terminal["type"])
	resp := mustAs[map[string]any](t, terminal["response"])
	details := mustAs[map[string]any](t, resp["incomplete_details"])
	assert.Equal(t, "max_output_tokens", details["reason"])
	output := mustAs[[]any](t, resp["output"])
	require.NotEmpty(t, output)
	first := mustAs[map[string]any](t, output[0])
	assert.Equal(t, "reasoning", first["type"])
	summary := mustAs[[]any](t, first["summary"])
	require.NotEmpty(t, summary)
	assert.Equal(t, "thinking...", mustAs[map[string]any](t, summary[0])["text"])
}
