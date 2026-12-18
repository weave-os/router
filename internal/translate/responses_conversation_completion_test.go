package translate_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/require"
)

func TestResponsesWriter_ConversationCompletionEventWithoutStatus(t *testing.T) {
	for _, tc := range []struct {
		name         string
		payload      string
		conversation bool
		preserve     bool
	}{
		{"conversation", `{"type":"response.completed","response":{"id":"resp_native","output":[]}}`, true, true},
		{"stateless", `{"type":"response.completed","response":{"id":"resp_native","output":[]}}`, false, false},
		{"incomplete", `{"type":"response.incomplete","response":{"id":"resp_native","output":[]}}`, true, false},
		{"contradictory_status", `{"type":"response.completed","response":{"id":"resp_native","status":"incomplete","output":[]}}`, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			w := translate.NewResponsesWriter(rec, "gpt-5.6-luna")
			w.SetPassthrough()
			if tc.conversation {
				w.PreserveNativeConversationCompletion()
			}
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			frame := nativeStreamFrame(tc.payload)
			_, err := w.Write([]byte(frame))
			if tc.preserve {
				require.NoError(t, err)
				require.NoError(t, w.Finalize())
				require.Equal(t, frame, rec.Body.String())
				return
			}
			require.ErrorIs(t, err, providers.ErrUpstreamEmptyCompletion)
			require.Empty(t, rec.Body.String())
		})
	}
}

func TestResponsesWriter_ConversationBufferedCompletionStatus(t *testing.T) {
	for _, tc := range []struct {
		name, payload string
		err           error
		preserve      bool
	}{
		{"completed", `{"id":"resp_native","status":"completed","output":[]}`, nil, true},
		{"unconfirmed", `{"id":"resp_native","output":[]}`, nil, false},
		{"upstream_buffered_error", `{"id":"resp_native","status":"completed","output":[]}`, &providers.UpstreamErrorResponse{Status: http.StatusBadGateway}, false},
		{"upstream_status_error", `{"id":"resp_native","status":"completed","output":[]}`, &providers.UpstreamStatusError{Status: http.StatusBadRequest}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			w := translate.NewResponsesWriter(rec, "gpt-5.6-luna")
			w.SetPassthrough()
			w.PreserveNativeConversationCompletion()
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, err := w.Write([]byte(tc.payload))
			require.NoError(t, err)
			err = w.FinalizeError(tc.err)
			if tc.preserve {
				require.NoError(t, err)
				require.Equal(t, http.StatusOK, rec.Code)
				require.Equal(t, tc.payload, rec.Body.String())
				return
			}
			require.ErrorIs(t, err, providers.ErrUpstreamEmptyCompletion)
			require.Empty(t, rec.Body.String())
		})
	}
}
