package dispatch

import (
	"errors"
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStreamTerminalObserver(t *testing.T) {
	const (
		anthropicStart = "event: message_start\ndata: {\"type\":\"message_start\"}\n\n"
		anthropicDelta = "event: content_block_delta\ndata: {\"type\":\"content_block_delta\"}\n\n"
		anthropicStop  = "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"
		chatDelta      = `data: {"choices":[{"index":0,"delta":{"content":"a"},"finish_reason":null}]}` + "\n\n"
		chatFinish     = `data: {"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}` + "\n\n"

		chatSecondChoiceDelta  = `data: {"choices":[{"index":1,"delta":{"content":"b"},"finish_reason":null}]}` + "\n\n"
		chatSecondChoiceFinish = `data: {"choices":[{"index":1,"delta":{},"finish_reason":"stop"}]}` + "\n\n"
	)
	cases := []struct {
		name     string
		protocol NativeStreamProtocol
		body     string
		want     error
	}{
		{name: "anthropic complete", protocol: NativeStreamAnthropic, body: anthropicStart + anthropicDelta + anthropicStop},
		{name: "anthropic complete with payload type only", protocol: NativeStreamAnthropic, body: anthropicStart + strings.TrimPrefix(anthropicStop, "event: message_stop\n")},
		{name: "anthropic final frame without trailing blank line", protocol: NativeStreamAnthropic, body: anthropicStart + strings.TrimSuffix(anthropicStop, "\n\n")},
		{name: "anthropic cut", protocol: NativeStreamAnthropic, body: anthropicStart + anthropicDelta, want: translate.ErrStreamIncomplete},
		{name: "anthropic never started", protocol: NativeStreamAnthropic, body: "event: ping\ndata: {\"type\":\"ping\"}\n\n", want: translate.ErrStreamEmpty},
		{name: "anthropic empty body", protocol: NativeStreamAnthropic, want: translate.ErrStreamEmpty},
		{name: "anthropic upstream error event", protocol: NativeStreamAnthropic, body: anthropicStart + "event: error\ndata: {\"type\":\"error\"}\n\n"},
		{name: "unframed json body", protocol: NativeStreamAnthropic, body: `{"type":"message","content":[]}`},
		{name: "anthropic keepalives only", protocol: NativeStreamAnthropic, body: ": keepalive\n\n: keepalive\n\n", want: translate.ErrStreamEmpty},
		{name: "anthropic truncated final frame", protocol: NativeStreamAnthropic, body: anthropicStart + "event: message_stop\ndata: {\"type\":\"mess", want: translate.ErrStreamIncomplete},
		{name: "anthropic malformed stop with delimiter", protocol: NativeStreamAnthropic, body: anthropicStart + anthropicDelta + "event: message_stop\ndata: {\"type\":\"mess\n\n", want: translate.ErrStreamIncomplete},
		{name: "anthropic stop missing payload type", protocol: NativeStreamAnthropic, body: anthropicStart + "event: message_stop\ndata: {}\n\n", want: translate.ErrStreamIncomplete},
		{name: "anthropic stop with null payload", protocol: NativeStreamAnthropic, body: anthropicStart + "event: message_stop\ndata: null\n\n", want: translate.ErrStreamIncomplete},
		{name: "anthropic stop with mismatched payload type", protocol: NativeStreamAnthropic, body: anthropicStart + "event: message_stop\ndata: {\"type\":\"error\"}\n\n", want: translate.ErrStreamIncomplete},
		{name: "anthropic error with mismatched payload type", protocol: NativeStreamAnthropic, body: anthropicStart + "event: error\ndata: {\"type\":\"message_stop\"}\n\n", want: translate.ErrStreamIncomplete},
		{name: "chat finish reason", protocol: NativeStreamOpenAIChat, body: chatDelta + chatFinish},
		{name: "chat done sentinel", protocol: NativeStreamOpenAIChat, body: chatDelta + "data: [DONE]\n\n"},
		{name: "chat cut", protocol: NativeStreamOpenAIChat, body: chatDelta, want: translate.ErrStreamIncomplete},
		{name: "chat error object", protocol: NativeStreamOpenAIChat, body: chatDelta + `data: {"error":{"message":"overloaded"}}` + "\n\n"},
		{name: "chat malformed finish reason with delimiter", protocol: NativeStreamOpenAIChat, body: `data: {"choices":[{"index":0,"delta":{},"finish_reason":"stop"` + "\n\n", want: translate.ErrStreamIncomplete},
		{name: "chat malformed error with delimiter", protocol: NativeStreamOpenAIChat, body: `data: {"error":{"message":"overloaded"` + "\n\n", want: translate.ErrStreamIncomplete},
		{name: "chat non-string finish reason", protocol: NativeStreamOpenAIChat, body: `data: {"choices":[{"index":0,"delta":{},"finish_reason":true}]}` + "\n\n", want: translate.ErrStreamIncomplete},
		{name: "chat non-array choices object", protocol: NativeStreamOpenAIChat, body: `data: {"choices":{"0":{"index":0,"finish_reason":"stop"}}}` + "\n\n", want: translate.ErrStreamIncomplete},
		{name: "chat choices array with non-object element", protocol: NativeStreamOpenAIChat, body: chatDelta + `data: {"choices":[{"index":0,"delta":{},"finish_reason":"stop"},null]}` + "\n\n", want: translate.ErrStreamIncomplete},
		{name: "chat false error field is not an end", protocol: NativeStreamOpenAIChat, body: `data: {"error":false}` + "\n\n", want: translate.ErrStreamIncomplete},
		{name: "chat empty string error field is not an end", protocol: NativeStreamOpenAIChat, body: `data: {"error":""}` + "\n\n", want: translate.ErrStreamIncomplete},
		{name: "chat string error", protocol: NativeStreamOpenAIChat, body: `data: {"error":"overloaded"}` + "\n\n"},
		{name: "chat empty body", protocol: NativeStreamOpenAIChat, want: translate.ErrStreamEmpty},
		{name: "chat null error field is not an end", protocol: NativeStreamOpenAIChat, body: `data: {"error":null,"choices":[{"index":0,"delta":{"content":"a"},"finish_reason":null}]}` + "\n\n", want: translate.ErrStreamIncomplete},
		{name: "chat keepalives only", protocol: NativeStreamOpenAIChat, body: ": OPENROUTER PROCESSING\n\n", want: translate.ErrStreamEmpty},
		{name: "chat second choice still generating", protocol: NativeStreamOpenAIChat, body: chatDelta + chatSecondChoiceDelta + chatFinish, want: translate.ErrStreamIncomplete},
		{name: "chat every choice finished", protocol: NativeStreamOpenAIChat, body: chatDelta + chatSecondChoiceDelta + chatFinish + chatSecondChoiceFinish},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			o := NewStreamTerminalObserver(rec, tc.protocol)
			// One byte per write: frames arrive split across reads upstream.
			for i := range len(tc.body) {
				_, err := o.Write([]byte{tc.body[i]})
				require.NoError(t, err)
			}
			assert.Equal(t, tc.body, rec.Body.String(), "the observer tees bytes unchanged")
			if tc.want == nil {
				require.NoError(t, o.Finalize())
				first := rec.Body.String()
				require.NoError(t, o.Finalize())
				assert.Equal(t, first, rec.Body.String())
				return
			}
			require.ErrorIs(t, o.Finalize(), tc.want)
			assert.Equal(t, tc.body, rec.Body.String(), "an incomplete stream must not gain a delimiter")
		})
	}
}

// An oversized frame is dropped rather than retained, and the observer
// resyncs on the next delimiter.
func TestStreamTerminalObserverBoundsPartialFrame(t *testing.T) {
	o := NewStreamTerminalObserver(httptest.NewRecorder(), NativeStreamAnthropic)
	_, err := o.Write([]byte("event: message_start\ndata: {\"type\":\"message_start\"}\n\nevent: content_block_delta\ndata: " + strings.Repeat("x", streamCutCarryCap+1)))
	require.NoError(t, err)
	assert.LessOrEqual(t, o.buf.Len(), streamCutCarryCap)

	_, err = o.Write([]byte("\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"))
	require.NoError(t, err)
	assert.NoError(t, o.Finalize())
}

type streamTailWriteRecorder struct {
	*httptest.ResponseRecorder
	fail bool
	err  error
}

func (r *streamTailWriteRecorder) Write(p []byte) (int, error) {
	if r.fail {
		return 0, r.err
	}
	return r.ResponseRecorder.Write(p)
}

func TestStreamTerminalObserverPropagatesTailWriteFailure(t *testing.T) {
	disconnected := errors.New("simulated downstream write failure")
	for _, tc := range []struct {
		name string
		err  error
		want error
	}{
		{"write error", disconnected, disconnected},
		{"short write", nil, io.ErrShortWrite},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := &streamTailWriteRecorder{ResponseRecorder: httptest.NewRecorder(), err: tc.err}
			observer := NewStreamTerminalObserver(rec, NativeStreamOpenAIChat)
			_, err := observer.Write([]byte("data: [DONE]"))
			require.NoError(t, err)
			rec.fail = true
			require.ErrorIs(t, observer.Finalize(), tc.want)
			rec.fail = false
			streamErr, deliveryErr := observer.FinalizeWithDeliveryOutcome()
			require.NoError(t, streamErr)
			require.ErrorIs(t, deliveryErr, tc.want)
			require.ErrorIs(t, observer.Finalize(), tc.want)
			require.Equal(t, "data: [DONE]", rec.Body.String())
			require.False(t, rec.Flushed)
		})
	}
}
