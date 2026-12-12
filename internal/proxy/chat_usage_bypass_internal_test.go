package proxy

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// A bypass attempt whose upstream sent a 200 stream header and then failed
// before any event leaves that header inside the Responses writer while the
// prelude buffer below it never commits. The routed pass that follows must be
// free to answer with its own status and wire shape.
func TestRestoreResponsesWriter_ForgetsUncommittedBypassStreamHeader(t *testing.T) {
	rec := httptest.NewRecorder()
	responses := translate.NewResponsesWriter(rec, "claude-sonnet-4-6")
	turn := &chatTurnDispatch{w: responses, usageBypass: true}
	turn.holdResponsesInner()

	bypassPrelude := newPreludeBuffer(rec)
	responses.WrapInner(func(http.ResponseWriter) http.ResponseWriter { return bypassPrelude })
	responses.Header().Set("Content-Type", "text/event-stream")
	responses.WriteHeader(http.StatusOK)
	require.False(t, bypassPrelude.Committed())
	bypassPrelude.Discard()
	turn.restoreResponsesWriter()

	responses.Header().Set("Content-Type", "application/json")
	responses.WriteHeader(http.StatusTooManyRequests)
	_, err := responses.Write([]byte(`{"error":{"type":"rate_limit_error","message":"routed upstream throttled"}}`))
	require.NoError(t, err)
	require.NoError(t, responses.Finalize())

	assert.Equal(t, http.StatusTooManyRequests, rec.Code, "the routed pass's status must reach the client")
	assert.NotContains(t, rec.Body.String(), "event: response.created", "no stream may be opened from the discarded bypass header")
}

// A bypass attempt that claimed the first routed prompt left its closing line
// as the shared Responses writer's footer. The routed pass chooses its own
// footer, so one that holds no claim must not inherit the bypass's closing line.
func TestRestoreResponsesWriter_DropsBypassFirstRoutedFooter(t *testing.T) {
	rec := httptest.NewRecorder()
	responses := translate.NewResponsesWriter(rec, "claude-sonnet-4-6")
	turn := &chatTurnDispatch{w: responses, usageBypass: true}
	turn.holdResponsesInner()
	responses.SetFooterText(combineFirstRoutedFooter(true, ""))
	turn.restoreResponsesWriter()

	responses.Header().Set("Content-Type", "application/json")
	responses.WriteHeader(http.StatusOK)
	_, err := responses.Write([]byte(`{"id":"chatcmpl-1","object":"chat.completion","created":1,"model":"claude-sonnet-4-6","choices":[{"index":0,"message":{"role":"assistant","content":"routed answer"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`))
	require.NoError(t, err)
	require.NoError(t, responses.Finalize())

	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "routed answer", gjson.GetBytes(rec.Body.Bytes(), `output.#(type=="message").content.0.text`).String())
}
