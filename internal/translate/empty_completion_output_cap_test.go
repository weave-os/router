package translate_test

import (
	"net/http/httptest"
	"strings"
	"testing"

	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A reasoning model that spends the caller's whole max_output_tokens on
// reasoning returns status "incomplete" with only a reasoning item. On the
// native Responses surface that is the caller's own cap, so it must reach the
// caller as a 200 incomplete response, not a retryable empty-completion 502.
const cappedReasoningOnly = `{"id":"resp_cap","status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[{"type":"reasoning","id":"rs_1","encrypted_content":"opaque","summary":[]}],"usage":{"input_tokens":17,"output_tokens":24}}`

func TestResponsesWriter_NativeOutputCapWithOnlyReasoningPassesThrough(t *testing.T) {
	rec := httptest.NewRecorder()
	w := translate.NewResponsesWriter(rec, "gpt-5.6-luna")
	w.SetPassthrough()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(200)
	_, err := w.Write([]byte(cappedReasoningOnly))
	require.NoError(t, err)
	require.NoError(t, w.Finalize())
	assert.Equal(t, 200, rec.Code)
	assert.Contains(t, rec.Body.String(), `"status":"incomplete"`)
	assert.Contains(t, rec.Body.String(), `"max_output_tokens"`)
}

func TestResponsesWriter_NativeStreamingOutputCapWithOnlyReasoningPassesThrough(t *testing.T) {
	for _, display := range []bool{false, true} {
		w, rec := newNativeStreamWriter(display)
		require.NoError(t, w.Prelude(true))
		_, err := w.Write([]byte(nativeStreamFrame(`{"type":"response.output_item.done","item":{"type":"reasoning","id":"rs_1","encrypted_content":"opaque","summary":[]}}`)))
		require.NoError(t, err)
		_, err = w.Write([]byte(nativeStreamFrame(`{"type":"response.incomplete","response":` + cappedReasoningOnly + `}`)))
		require.NoError(t, err)
		require.NoError(t, w.Finalize())
		body := rec.Body.String()
		assert.Contains(t, body, "event: response.incomplete")
		assert.False(t, strings.Contains(body, "response.failed"), "display=%t", display)
	}
}

func TestResponsesWriter_NativeIncompleteForOtherReasonStillRejected(t *testing.T) {
	rec := httptest.NewRecorder()
	w := translate.NewResponsesWriter(rec, "gpt-5.6-luna")
	w.SetPassthrough()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(200)
	_, err := w.Write([]byte(`{"id":"resp_cf","status":"incomplete","incomplete_details":{"reason":"content_filter"},"output":[]}`))
	require.NoError(t, err)
	require.Error(t, w.Finalize())
}
