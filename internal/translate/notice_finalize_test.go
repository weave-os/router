package translate_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newStreamingAnthropicDelivery(rec *httptest.ResponseRecorder) *translate.NoticeDelivery {
	capabilities := translate.NoticeCapabilities{Format: translate.FormatAnthropic, Streaming: true, Presentation: translate.NoticeText}
	return translate.NewNoticeDelivery(context.Background(), translate.NewProtocolNoticeSink(rec, capabilities), capabilities)
}

func TestNoticeDeliveryHoldsUnterminatedFinalRecord(t *testing.T) {
	stream := "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"usage\":{\"input_tokens\":10,\"output_tokens\":1}}}\n\n" +
		"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n" +
		"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"hi\"}}\n\n" +
		"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n" +
		"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":5}}\n\n" +
		"event: message_stop\ndata: {\"type\":\"message_stop\"}" // upstream closed without the trailing blank line
	rec := httptest.NewRecorder()
	delivery := newStreamingAnthropicDelivery(rec)
	delivery.WriteHeader(http.StatusOK)
	_, err := delivery.Write([]byte(stream))
	require.NoError(t, err)
	require.NoError(t, delivery.Finalize())
	assert.Contains(t, rec.Body.String(), "message_stop")
}

func TestNoticeDeliveryHoldsJSONBodyOnStreamRequest(t *testing.T) {
	body := `{"id":"msg_1","type":"message","role":"assistant","content":[{"type":"text","text":"` +
		strings.Repeat("x", 6000) + `"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":2}}`
	rec := httptest.NewRecorder()
	delivery := newStreamingAnthropicDelivery(rec)
	delivery.WriteHeader(http.StatusOK)
	for start := 0; start < len(body); start += 4096 {
		_, err := delivery.Write([]byte(body[start:min(start+4096, len(body))]))
		require.NoError(t, err)
	}
	require.NoError(t, delivery.Finalize())
	assert.Equal(t, len(body), rec.Body.Len())
	assert.JSONEq(t, body, rec.Body.String())
}

func TestNoticeDeliveryRejectsTruncatedFinalRecord(t *testing.T) {
	rec := httptest.NewRecorder()
	delivery := newStreamingAnthropicDelivery(rec)
	delivery.WriteHeader(http.StatusOK)
	_, err := delivery.Write([]byte("event: message_stop\ndata: {\"type\":\"message_stop\"}\ndata: {\"type\":\"message_stop\""))
	require.NoError(t, err)
	require.ErrorIs(t, delivery.Finalize(), translate.ErrStreamIncomplete)
	assert.Empty(t, rec.Body.String(), "a record with a truncated second data line must not be terminated and forwarded")
}

func TestNoticeDeliveryRejectsTruncatedJSONData(t *testing.T) {
	rec := httptest.NewRecorder()
	delivery := newStreamingAnthropicDelivery(rec)
	delivery.WriteHeader(http.StatusOK)
	_, err := delivery.Write([]byte("event: message_delta\ndata: {\"type\":\"message_delta\",\"usage\":{\"outp"))
	require.NoError(t, err)
	require.ErrorIs(t, delivery.Finalize(), translate.ErrStreamIncomplete)
	assert.Empty(t, rec.Body.String(), "half a JSON payload must not be terminated and delivered as a complete event")
}

func TestNoticeDeliveryLatchesIncompleteTail(t *testing.T) {
	rec := httptest.NewRecorder()
	delivery := newStreamingAnthropicDelivery(rec)
	delivery.WriteHeader(http.StatusOK)
	_, err := delivery.Write([]byte("event: message_stop\ndata: {\"type\":\"message_stop\""))
	require.NoError(t, err)
	require.ErrorIs(t, delivery.Finalize(), translate.ErrStreamIncomplete)
	require.ErrorIs(t, delivery.Finalize(), translate.ErrStreamIncomplete, "a second finalize must not report success")

	_, err = delivery.Write([]byte("event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"))
	require.ErrorIs(t, err, translate.ErrStreamIncomplete, "writes after a rejected tail must be refused")

	delivery.ResetAttempt(false)
	_, err = delivery.Write([]byte("event: message_start\ndata: {\"type\":\"message_start\"}\n\n"))
	require.NoError(t, err, "a rescue attempt must start with a clean delivery")
}

func TestNoticeDeliveryAcceptsMultiLineSSEData(t *testing.T) {
	rec := httptest.NewRecorder()
	delivery := newStreamingAnthropicDelivery(rec)
	delivery.WriteHeader(http.StatusOK)
	_, err := delivery.Write([]byte("event: message_stop\ndata: {\ndata:   \"type\": \"message_stop\"\ndata: }"))
	require.NoError(t, err)
	require.NoError(t, delivery.Finalize())
	assert.Contains(t, rec.Body.String(), "event: message_stop")
	assert.Contains(t, rec.Body.String(), "\"type\": \"message_stop\"")
}

func TestNoticeDeliveryRejectsLoneTrailingCR(t *testing.T) {
	rec := httptest.NewRecorder()
	delivery := newStreamingAnthropicDelivery(rec)
	delivery.WriteHeader(http.StatusOK)
	_, err := delivery.Write([]byte("event: message_stop\ndata: {\"type\":\"message_stop\"}\r"))
	require.NoError(t, err)
	require.ErrorIs(t, delivery.Finalize(), translate.ErrStreamIncomplete)
	assert.Empty(t, rec.Body.String(), "an incomplete CRLF line ending must not be repaired into a complete record")
}

type finalJSONPrelude struct {
	*httptest.ResponseRecorder
	discarded   bool
	sealed      bool
	preludeSent bool
	committed   bool
}

func (p *finalJSONPrelude) Discard()          { p.discarded = true }
func (p *finalJSONPrelude) Seal()             { p.sealed = true }
func (p *finalJSONPrelude) PreludeSent() bool { return p.preludeSent }
func (p *finalJSONPrelude) Committed() bool   { return p.committed }

func TestProtocolNoticeSinkJSONFinalDiscardsBufferedPrelude(t *testing.T) {
	rec := httptest.NewRecorder()
	caps := translate.NoticeCapabilities{Format: translate.FormatAnthropic, Streaming: true, Presentation: translate.NoticeText}
	sink := translate.NewProtocolNoticeSink(rec, caps)
	prelude := &finalJSONPrelude{ResponseRecorder: httptest.NewRecorder()}
	sink.SetPreludeBuffer(prelude)

	body := []byte(`{"type":"message","content":[]}`)
	require.NoError(t, sink.WriteJSONFinal(body))
	assert.True(t, prelude.discarded)
	assert.True(t, prelude.sealed)
	assert.Equal(t, body, rec.Body.Bytes(), "the body goes through the sink chain, not around it into the prelude")
	assert.Equal(t, "application/json", rec.Header().Get("Content-Type"))
}

type countingResponseWriter struct {
	http.ResponseWriter
	writes int
}

func (w *countingResponseWriter) Write(p []byte) (int, error) {
	w.writes++
	return w.ResponseWriter.Write(p)
}

func TestProtocolNoticeSinkJSONFinalWritesThroughTheSinkChain(t *testing.T) {
	rec := httptest.NewRecorder()
	observer := &countingResponseWriter{ResponseWriter: rec}
	caps := translate.NoticeCapabilities{Format: translate.FormatAnthropic, Streaming: true, Presentation: translate.NoticeText}
	sink := translate.NewProtocolNoticeSink(observer, caps)
	sink.SetPreludeBuffer(&finalJSONPrelude{ResponseRecorder: httptest.NewRecorder()})

	body := []byte(`{"type":"message","content":[]}`)
	require.NoError(t, sink.WriteJSONFinal(body))
	assert.Equal(t, 1, observer.writes, "the final body must pass the observers instead of bypassing them")
	assert.Equal(t, body, rec.Body.Bytes())
}

func TestProtocolNoticeSinkJSONFinalRejectsCommittedSSE(t *testing.T) {
	rec := httptest.NewRecorder()
	caps := translate.NoticeCapabilities{Format: translate.FormatAnthropic, Streaming: true, Presentation: translate.NoticeText}
	sink := translate.NewProtocolNoticeSink(rec, caps)
	prelude := &finalJSONPrelude{ResponseRecorder: httptest.NewRecorder(), preludeSent: true}
	sink.SetPreludeBuffer(prelude)

	err := sink.WriteJSONFinal([]byte(`{"type":"message"}`))
	require.ErrorIs(t, err, translate.ErrJSONFinalAfterCommit)
	assert.False(t, prelude.discarded)
	assert.Empty(t, prelude.Body.String())
}
