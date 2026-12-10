package proxy

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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
