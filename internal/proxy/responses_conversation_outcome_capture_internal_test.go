package proxy

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/telemetry/capture"
	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/require"
	"weave-os/router/internal/jsonpath"
)

func TestResponsesConversation_UnknownOutcomeKeepsResponseCapture(t *testing.T) {
	for _, stream := range []bool{false, true} {
		name := "buffered"
		if stream {
			name = "stream_requested"
		}
		t.Run(name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			w := translate.NewResponsesWriter(rec, "fixture")
			w.SetPassthrough()
			s := &Service{captureMode: capture.Full, captureMaxBytes: 4096}
			_, captured := s.maybeCaptureResponse(t.Context(), w)
			prelude := chatResponsesPrelude{responsesNotices: &requestNoticeStream{}}
			require.NoError(t, prelude.wrapResponsesNotice(t.Context(), chatResponsesPreludeDeps{
				contentSink: w,
				stream:      stream,
			}, true))
			err := providers.ConversationOutcomeUnknown(errors.New("fixture interrupted transport"))
			require.NoError(t, finalizeResponsesFailure(t.Context(), w, nil, err))
			require.Equal(t, http.StatusBadGateway, rec.Code)
			body, truncated := capturedResponse(captured)
			require.False(t, truncated)
			require.Equal(t, rec.Body.Bytes(), body)
			require.Contains(t, string(body), providers.ConversationOutcomeUnknownCode)
		})
	}
}

func TestResponsesConversation_UnknownOutcomeAfterEagerNotice(t *testing.T) {
	rec := httptest.NewRecorder()
	w := translate.NewResponsesWriter(rec, "fixture")
	w.SetPassthrough()
	prelude := chatResponsesPrelude{responsesNotices: &requestNoticeStream{}}
	require.NoError(t, prelude.wrapResponsesNotice(t.Context(), chatResponsesPreludeDeps{
		contentSink: w,
		firstRouted: true,
		stream:      true,
		notice: translate.RouterNotice{
			ID: "fixture", Provenance: translate.NoticeFromRouter, Kind: translate.NoticeModelSelection, Text: "Fixture routing notice",
		},
	}, true))
	require.True(t, prelude.responsesPreludeBuf.PreludeSent())
	err := providers.ConversationOutcomeUnknown(errors.New("fixture interrupted transport"))
	require.NoError(t, finalizeResponsesFailure(t.Context(), w, nil, err))
	require.Equal(t, http.StatusOK, rec.Code)
	_, created, ok := strings.Cut(rec.Body.String(), "event: response.created\ndata: ")
	require.True(t, ok)
	_, failed, ok := strings.Cut(rec.Body.String(), "event: response.failed\ndata: ")
	require.True(t, ok)
	require.Equal(t, 1, strings.Count(rec.Body.String(), "event: response.failed"))
	require.Equal(t, jsonpath.Get(created, "response.id").Str, jsonpath.Get(failed, "response.id").Str)
	require.EqualValues(t, 7, jsonpath.Get(failed, "sequence_number").Int())
	require.Equal(t, providers.ConversationOutcomeUnknownCode, jsonpath.Get(failed, "response.error.code").Str)
}
