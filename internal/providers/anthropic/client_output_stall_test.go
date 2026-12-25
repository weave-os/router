package anthropic_test

// Guards the output-progress watchdog on the native Anthropic adapter: Anthropic
// ping keepalives reset the byte-idle watchdog, so only an output-bearing
// watchdog ends a ping-alive/zero-output stream.

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/providers/anthropic"
	"weave-os/router/internal/providers/httputil"
	"weave-os/router/internal/router"
	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// flushRecorder is a minimal streaming ResponseWriter without ArmOutputProgress.
type flushRecorder struct {
	hdr http.Header
	n   int
}

func (r *flushRecorder) Header() http.Header {
	if r.hdr == nil {
		r.hdr = make(http.Header)
	}
	return r.hdr
}
func (r *flushRecorder) Write(p []byte) (int, error) { r.n += len(p); return len(p), nil }
func (r *flushRecorder) WriteHeader(int)             {}
func (r *flushRecorder) Flush()                      {}

// streamsFramesForever emits frame every interval until the client disconnects,
// keeping the stream byte-alive so the byte-idle watchdog never trips.
func streamsFramesForever(frame string, interval time.Duration) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		f, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "streaming unsupported", http.StatusInternalServerError)
			return
		}
		f.Flush()
		for {
			select {
			case <-r.Context().Done():
				return
			case <-time.After(interval):
			}
			if _, err := io.WriteString(w, frame); err != nil {
				return
			}
			f.Flush()
		}
	}))
}

func messagesPrep() providers.PreparedRequest {
	return providers.PreparedRequest{
		Body:    []byte(`{"model":"claude-sonnet-5","messages":[{"role":"user","content":"hi"}],"stream":true}`),
		Headers: make(http.Header),
	}
}

const pingFrame = "event: ping\ndata: {\"type\":\"ping\"}\n\n"
const textDeltaFrame = "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"x\"}}\n\n"

func TestProxy_OutputStallAbortsOnPingOnlyStream(t *testing.T) {
	upstream := streamsFramesForever(pingFrame, 15*time.Millisecond)
	defer upstream.Close()

	// Byte-idle far longer than the ping interval (so it never fires); output-stall
	// short (so it fires): pings flowing, zero output.
	const byteIdle = 5 * time.Second
	const outputStall = 120 * time.Millisecond
	c := anthropic.NewClientWithStallTimeouts("test-key", upstream.URL, byteIdle, outputStall)
	w := translate.NewAnthropicRoutingMarkerWriter(&flushRecorder{}, "claude-sonnet-5", "[routed]")
	clientReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))

	start := time.Now()
	err := c.Proxy(context.Background(), router.Decision{Model: "claude-sonnet-5"}, messagesPrep(), w, clientReq)
	elapsed := time.Since(start)

	require.Error(t, err, "a ping-alive/output-silent stream must surface an error, not hang")
	require.ErrorIs(t, err, httputil.ErrUpstreamOutputStall)
	require.NotErrorIs(t, err, httputil.ErrUpstreamIdleTimeout,
		"the byte-idle watchdog must not be what fired — ping bytes were flowing the whole time")
	assert.True(t, providers.IsRetryable(err),
		"the output stall must classify retryable so dispatchWithFallback can re-attempt")
	assert.GreaterOrEqual(t, elapsed, outputStall, "must not abort before the output-stall budget")
	assert.Less(t, elapsed, byteIdle, "must abort at the output-stall budget, not ride to the byte-idle/cap")
}

func TestProxy_ContentDeltasResetOutputStall(t *testing.T) {
	// content_block_delta marks each reset; the stream outlives the budget.
	const frames = 6
	const frameInterval = 20 * time.Millisecond
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		f := assertAs[http.Flusher](t, w)
		f.Flush()
		for range frames {
			select {
			case <-r.Context().Done():
				return
			case <-time.After(frameInterval):
			}
			_, _ = io.WriteString(w, textDeltaFrame)
			f.Flush()
		}
	}))
	defer upstream.Close()

	const byteIdle = 5 * time.Second
	const outputStall = 60 * time.Millisecond // < frames*frameInterval, so total duration exceeds it
	c := anthropic.NewClientWithStallTimeouts("test-key", upstream.URL, byteIdle, outputStall)
	w := translate.NewAnthropicRoutingMarkerWriter(&flushRecorder{}, "claude-sonnet-5", "[routed]")
	clientReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))

	err := c.Proxy(context.Background(), router.Decision{Model: "claude-sonnet-5"}, messagesPrep(), w, clientReq)
	require.NoError(t, err, "a stream producing content_block_delta output must never trip the output-stall watchdog")
}

// A bare writer (no ArmOutputProgress, e.g. marker-suppressed passthrough) is
// still protected by the byte-idle watchdog: a fully byte-silent stream trips it
// even though no output-progress watchdog was wired.
func TestProxy_NotArmedWriterStillByteIdleGuarded(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		assertAs[http.Flusher](t, w).Flush()
		<-r.Context().Done() // headers sent, then zero bytes forever
	}))
	defer upstream.Close()

	const byteIdle = 80 * time.Millisecond
	const outputStall = 5 * time.Second
	c := anthropic.NewClientWithStallTimeouts("test-key", upstream.URL, byteIdle, outputStall)
	w := &flushRecorder{} // no ArmOutputProgress hook
	clientReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))

	start := time.Now()
	err := c.Proxy(context.Background(), router.Decision{Model: "claude-sonnet-5"}, messagesPrep(), w, clientReq)
	elapsed := time.Since(start)

	require.Error(t, err)
	require.ErrorIs(t, err, httputil.ErrUpstreamIdleTimeout)
	assert.GreaterOrEqual(t, elapsed, byteIdle)
	assert.Less(t, elapsed, outputStall, "byte-idle must fire well before the output-stall budget")
}

const messageStartFrame = "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"m1\",\"type\":\"message\",\"role\":\"assistant\",\"model\":\"claude-sonnet-5\",\"content\":[],\"stop_reason\":null,\"usage\":{\"input_tokens\":5,\"output_tokens\":0}}}\n\n"

func thinkingPrep(display string) providers.PreparedRequest {
	p := messagesPrep()
	p.Body = []byte(`{"model":"claude-sonnet-5","stream":true,"thinking":{"type":"adaptive","display":` + `"` + display + `"` + `},"messages":[{"role":"user","content":"hi"}]}`)
	return p
}

// message_start followed by pings must NOT keep the stall watchdog alive when
// thinking is not omitted: the ping reset is gated on thinking.display=omitted.
func TestProxy_MessageStartThenPingsAbortsWithoutOmittedThinking(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		f := assertAs[http.Flusher](t, w)
		_, _ = io.WriteString(w, messageStartFrame)
		f.Flush()
		for {
			select {
			case <-r.Context().Done():
				return
			case <-time.After(15 * time.Millisecond):
			}
			if _, err := io.WriteString(w, pingFrame); err != nil {
				return
			}
			f.Flush()
		}
	}))
	defer upstream.Close()

	const byteIdle = 5 * time.Second
	const outputStall = 120 * time.Millisecond
	c := anthropic.NewClientWithStallTimeouts("test-key", upstream.URL, byteIdle, outputStall)
	w := translate.NewAnthropicRoutingMarkerWriter(&flushRecorder{}, "claude-sonnet-5", "[routed]")
	clientReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))

	err := c.Proxy(context.Background(), router.Decision{Model: "claude-sonnet-5"}, thinkingPrep("summarized"), w, clientReq)
	require.ErrorIs(t, err, httputil.ErrUpstreamOutputStall)
}

// With thinking.display=omitted, pings alone keep the stall watchdog reset.
func TestProxy_OmittedThinkingPingsResetStall(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		f := assertAs[http.Flusher](t, w)
		_, _ = io.WriteString(w, messageStartFrame)
		f.Flush()
		for range 8 {
			select {
			case <-r.Context().Done():
				return
			case <-time.After(30 * time.Millisecond):
			}
			if _, err := io.WriteString(w, pingFrame); err != nil {
				return
			}
			f.Flush()
		}
	}))
	defer upstream.Close()

	const byteIdle = 5 * time.Second
	const outputStall = 120 * time.Millisecond // total ping phase (240ms) exceeds it
	c := anthropic.NewClientWithStallTimeouts("test-key", upstream.URL, byteIdle, outputStall)
	w := translate.NewAnthropicRoutingMarkerWriter(&flushRecorder{}, "claude-sonnet-5", "[routed]")
	clientReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))

	err := c.Proxy(context.Background(), router.Decision{Model: "claude-sonnet-5"}, thinkingPrep("omitted"), w, clientReq)
	require.NoError(t, err, "omitted-thinking keepalive pings must reset the stall watchdog")
}
