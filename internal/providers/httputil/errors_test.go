package httputil

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"weave-os/router/internal/observability"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReadCapped_TruncatesAndDrainsRest(t *testing.T) {
	body := strings.Repeat("a", 10) + strings.Repeat("b", 10)
	prefix, total, err := ReadCapped(strings.NewReader(body), 10)
	require.NoError(t, err)
	assert.Equal(t, strings.Repeat("a", 10), string(prefix))
	assert.EqualValues(t, 20, total)
}

// stallAfterPrefixReader returns prefix on the first Read, then blocks until
// ctx is done and returns afterErr, or ctx's error when afterErr is nil.
type stallAfterPrefixReader struct {
	ctx      context.Context
	prefix   string
	sent     bool
	afterErr error
}

func (r *stallAfterPrefixReader) Read(p []byte) (int, error) {
	if !r.sent {
		r.sent = true
		return copy(p, r.prefix), nil
	}
	<-r.ctx.Done()
	if r.afterErr != nil {
		return 0, r.afterErr
	}
	return 0, r.ctx.Err()
}

func TestReadCappedIdle_StalledBodyReturnsBytesSoFar(t *testing.T) {
	// A cancelled read may surface as io.EOF; the stall must still be reported.
	for name, afterErr := range map[string]error{"context error": nil, "io.EOF": io.EOF} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancelCause(context.Background())
			defer cancel(nil)
			r := &stallAfterPrefixReader{ctx: ctx, prefix: "partial", afterErr: afterErr}

			start := time.Now()
			prefix, total, err := ReadCappedIdle(ctx, cancel, r, 1024, 50*time.Millisecond)
			elapsed := time.Since(start)

			require.ErrorIs(t, err, ErrUpstreamIdleTimeout)
			require.ErrorIs(t, context.Cause(ctx), ErrUpstreamIdleTimeout)
			assert.Equal(t, "partial", string(prefix))
			assert.EqualValues(t, 7, total)
			assert.Less(t, elapsed, time.Second)
		})
	}
}

func TestReadCappedIdle_FlowingBodyMatchesReadCapped(t *testing.T) {
	body := strings.Repeat("a", 10) + strings.Repeat("b", 10)
	wantPrefix, wantTotal, wantErr := ReadCapped(strings.NewReader(body), 10)
	for _, idle := range []time.Duration{0, time.Second} {
		ctx, cancel := context.WithCancelCause(context.Background())
		prefix, total, err := ReadCappedIdle(ctx, cancel, strings.NewReader(body), 10, idle)
		assert.Equal(t, wantErr, err, "idle=%s", idle)
		assert.Equal(t, wantPrefix, prefix, "idle=%s", idle)
		assert.Equal(t, wantTotal, total, "idle=%s", idle)
		require.NoError(t, context.Cause(ctx), "idle=%s", idle)
		cancel(nil)
	}
}

type delayedReader struct {
	delay time.Duration
	r     io.Reader
}

func (d *delayedReader) Read(p []byte) (int, error) {
	time.Sleep(d.delay)
	return d.r.Read(p)
}

func TestReadCappedIdle_NilCancelReadsWithoutWatchdog(t *testing.T) {
	// Like StartIdleWatchdog, a nil cancel means no watchdog: a body slower
	// than the idle timeout is still read to the end.
	r := &delayedReader{delay: 50 * time.Millisecond, r: strings.NewReader("slow body")}
	prefix, total, err := ReadCappedIdle(context.Background(), nil, r, 1024, 10*time.Millisecond)
	require.NoError(t, err)
	assert.Equal(t, "slow body", string(prefix))
	assert.EqualValues(t, 9, total)
}

func TestPreviewBytes_CapsAt1KB(t *testing.T) {
	body := []byte(strings.Repeat("x", 2000))
	preview := PreviewBytes(body)
	assert.Len(t, preview, 1024)

	small := []byte("short body")
	assert.Equal(t, "short body", PreviewBytes(small))
}

func TestHeaderCapture_CapturesHeaderWithoutWriting(t *testing.T) {
	h := http.Header{}
	hc := HeaderCapture{H: h}
	hc.Header().Set("X-Test", "value")
	n, err := hc.Write([]byte("ignored"))
	require.NoError(t, err)
	assert.Equal(t, 0, n)
	assert.Equal(t, "value", h.Get("X-Test"))
}

func TestWritePassthroughError_WritesBodyLogsAndReturnsStatusError(t *testing.T) {
	upstreamBody := "upstream failure detail"
	resp := &http.Response{
		StatusCode: http.StatusBadGateway,
		Header:     http.Header{"X-Request-Id": {"upstream-req-1"}},
		Body:       http.NoBody,
	}
	resp.Body = io.NopCloser(strings.NewReader(upstreamBody))

	rec := httptest.NewRecorder()
	var firstByteCalls, eofCalls int
	err := WritePassthroughError(context.Background(), rec, resp, func() { firstByteCalls++ }, func() { eofCalls++ }, "upstream failed", "path", "/v1/messages")

	var statusErr *providers.UpstreamStatusError
	require.ErrorAs(t, err, &statusErr)
	assert.Equal(t, http.StatusBadGateway, statusErr.Status)
	assert.Equal(t, upstreamBody, string(statusErr.Body))
	assert.Equal(t, int64(len(upstreamBody)), statusErr.BodyBytes)
	assert.Equal(t, "upstream-req-1", statusErr.Headers.Get("X-Request-Id"))
	assert.Equal(t, upstreamBody, rec.Body.String())
	assert.Equal(t, 1, firstByteCalls)
	assert.Equal(t, 1, eofCalls)
}

func TestWritePassthroughError_NilHooksAreSafe(t *testing.T) {
	resp := &http.Response{
		StatusCode: http.StatusInternalServerError,
		Body:       io.NopCloser(strings.NewReader("boom")),
	}
	rec := httptest.NewRecorder()
	err := WritePassthroughError(context.Background(), rec, resp, nil, nil, "upstream failed")
	require.Error(t, err)
	assert.Equal(t, "boom", rec.Body.String())
}

func TestWritePassthroughError_BoundsCapturedBodyAndCountsFullBody(t *testing.T) {
	const bodyLength = 2048
	upstreamBody := strings.Repeat("x", bodyLength)
	resp := &http.Response{
		StatusCode: http.StatusBadRequest,
		Body:       io.NopCloser(strings.NewReader(upstreamBody)),
	}
	rec := httptest.NewRecorder()
	err := WritePassthroughError(context.Background(), rec, resp, nil, nil, "upstream failed")

	var statusErr *providers.UpstreamStatusError
	require.ErrorAs(t, err, &statusErr)
	assert.Len(t, statusErr.Body, 1024)
	assert.Equal(t, int64(bodyLength), statusErr.BodyBytes)
	assert.Equal(t, upstreamBody, rec.Body.String())
}

func TestLogUpstreamStatus_DropsBodyPreviewWhenContentLoggingDisallowed(t *testing.T) {
	var buf strings.Builder
	log := slog.New(slog.NewTextHandler(&buf, nil))
	ctx := observability.WithLogger(
		requestcontext.WithContentLogging(context.Background(), false),
		log,
	)

	LogUpstreamStatus(ctx, "upstream failed", http.StatusBadRequest, "body_preview", "secret-echo", "model", "m")

	assert.NotContains(t, buf.String(), "secret-echo")
	assert.NotContains(t, buf.String(), "body_preview")
	assert.Contains(t, buf.String(), "model=m")
}

func TestLogUpstreamStatus_DropsNonStringBodyPreviewWithoutPanicking(t *testing.T) {
	var buf strings.Builder
	log := slog.New(slog.NewTextHandler(&buf, nil))
	ctx := observability.WithLogger(
		requestcontext.WithContentLogging(context.Background(), false),
		log,
	)

	require.NotPanics(t, func() {
		LogUpstreamStatus(ctx, "upstream failed", http.StatusBadRequest, "body_preview", []byte("secret-echo"), "model", "m")
	})

	assert.NotContains(t, buf.String(), "secret-echo")
	assert.NotContains(t, buf.String(), "body_preview")
	assert.Contains(t, buf.String(), "model=m")
}

func TestLogUpstreamStatus_KeepsBodyPreviewWhenContentLoggingAllowed(t *testing.T) {
	var buf strings.Builder
	log := slog.New(slog.NewTextHandler(&buf, nil))
	ctx := observability.WithLogger(
		requestcontext.WithContentLogging(context.Background(), true),
		log,
	)

	LogUpstreamStatus(ctx, "upstream failed", http.StatusBadRequest, "body_preview", "err-echo")

	assert.Contains(t, buf.String(), "err-echo")
}

func TestLogUpstreamStatus_KeepsOnlyAllowlistedErrorTypeWhenContentLoggingDisallowed(t *testing.T) {
	cases := []struct {
		name     string
		body     string
		wantType string
	}{
		{
			name:     "anthropic nested envelope",
			body:     `{"type":"error","error":{"type":"invalid_request_error","message":"echoed secret-fragment"}}`,
			wantType: "invalid_request_error",
		},
		{
			name:     "openai compatible service unavailable",
			body:     `{"error":{"type":"service_unavailable","message":"echoed secret-fragment"}}`,
			wantType: "service_unavailable",
		},
		{
			name: "top-level message only",
			body: `{"message":"echoed secret-fragment","request_id":"x"}`,
		},
		{
			name: "unknown error type",
			body: `{"error":{"type":"secret-fragment","message":"echoed secret-fragment"}}`,
		},
		{
			name: "non-json body",
			body: `echoed secret-fragment`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var buf strings.Builder
			log := slog.New(slog.NewJSONHandler(&buf, nil))
			ctx := observability.WithLogger(
				requestcontext.WithContentLogging(context.Background(), false),
				log,
			)

			LogUpstreamStatus(ctx, "upstream failed", http.StatusBadRequest, "body_preview", tc.body)

			var entry map[string]any
			require.NoError(t, json.Unmarshal([]byte(buf.String()), &entry))
			assert.NotContains(t, buf.String(), "secret-fragment")
			assert.NotContains(t, entry, "body_preview")
			if tc.wantType == "" {
				assert.NotContains(t, entry, "upstream_error_type")
			} else {
				assert.Equal(t, tc.wantType, entry["upstream_error_type"])
			}
		})
	}
}
