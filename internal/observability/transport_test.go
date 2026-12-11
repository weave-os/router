package observability_test

import (
	"context"
	"net/http"
	"net/url"
	"testing"

	"weave-os/router/internal/observability"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	oteltrace "go.opentelemetry.io/otel/trace"
)

type captureTransport struct{ traceparent string }

func (c *captureTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	c.traceparent = r.Header.Get("traceparent")
	return &http.Response{StatusCode: http.StatusNoContent, Body: http.NoBody, Header: make(http.Header), Request: r}, nil
}

func tracedContext(t *testing.T) context.Context {
	t.Helper()
	previous := otel.GetTextMapPropagator()
	t.Cleanup(func() { otel.SetTextMapPropagator(previous) })
	otel.SetTextMapPropagator(propagation.TraceContext{})
	traceID, err := oteltrace.TraceIDFromHex("0123456789abcdef0123456789abcdef")
	require.NoError(t, err)
	spanID, err := oteltrace.SpanIDFromHex("0123456789abcdef")
	require.NoError(t, err)
	return oteltrace.ContextWithRemoteSpanContext(context.Background(), oteltrace.NewSpanContext(oteltrace.SpanContextConfig{
		TraceID: traceID, SpanID: spanID, TraceFlags: oteltrace.FlagsSampled, Remote: true,
	}))
}

func roundTrip(t *testing.T, ctx context.Context, traceparent string) string {
	t.Helper()
	base := &captureTransport{}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://upstream.example/v1/messages", http.NoBody)
	require.NoError(t, err)
	if traceparent != "" {
		req.Header.Set("traceparent", traceparent)
	}
	resp, err := observability.NewTracingTransport(base).RoundTrip(req)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	return base.traceparent
}

func TestTracingTransportKeepsAnExplicitTraceparent(t *testing.T) {
	ctx := tracedContext(t)
	explicit := "00-fedcba9876543210fedcba9876543210-fedcba9876543210-01"
	assert.Equal(t, explicit, roundTrip(t, ctx, explicit))
}

func TestTracingTransportInjectsTraceparentWhenAbsent(t *testing.T) {
	assert.Equal(t, "0123456789abcdef0123456789abcdef", roundTrip(t, tracedContext(t), "")[3:35])
}

func withSpanRecorder(t *testing.T) *tracetest.SpanRecorder {
	t.Helper()
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	previousTP := otel.GetTracerProvider()
	previousProp := otel.GetTextMapPropagator()
	otel.SetTracerProvider(provider)
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() {
		otel.SetTracerProvider(previousTP)
		otel.SetTextMapPropagator(previousProp)
		_ = provider.Shutdown(context.Background())
	})
	return recorder
}

func TestTracingTransportRedactsQueryCredentialsFromSpans(t *testing.T) {
	recorder := withSpanRecorder(t)

	var seenURL, seenTraceparent string
	base := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		seenURL = r.URL.String()
		seenTraceparent = r.Header.Get("traceparent")
		return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody, Header: make(http.Header), Request: r}, nil
	})

	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, "https://generativelanguage.googleapis.com/v1beta/models/gemini:generateContent?key=AIzaSecret123&alt=sse", http.NoBody)
	require.NoError(t, err)

	resp, err := observability.NewTracingTransport(base).RoundTrip(req)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())

	assert.Equal(t, "https://generativelanguage.googleapis.com/v1beta/models/gemini:generateContent?key=AIzaSecret123&alt=sse", seenURL, "upstream must still receive the real URL")
	assert.Equal(t, seenURL, req.URL.String(), "tracing must leave the original request URL unchanged")
	assert.NotEmpty(t, seenTraceparent, "trace context must still propagate")

	ended := recorder.Ended()
	require.Len(t, ended, 1)
	var recordedURL string
	for _, attr := range ended[0].Attributes() {
		assert.NotContains(t, attr.Value.Emit(), "AIzaSecret123")
		if string(attr.Key) == "url.full" {
			recordedURL = attr.Value.AsString()
		}
	}
	assert.Contains(t, recordedURL, "key=%5BREDACTED%5D")
	assert.Contains(t, recordedURL, "alt=sse")
}

func TestTracingTransportRedactsURLErrorInSpanAndReturn(t *testing.T) {
	recorder := withSpanRecorder(t)

	base := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return nil, &url.Error{
			Op:  "Post",
			URL: r.URL.String(),
			Err: context.DeadlineExceeded,
		}
	})

	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, "https://upstream.example/v1/models?api_key=sk-secret-999&alt=sse", http.NoBody)
	require.NoError(t, err)

	_, err = observability.NewTracingTransport(base).RoundTrip(req)
	require.Error(t, err)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	assert.NotContains(t, err.Error(), "sk-secret-999")
	assert.Contains(t, err.Error(), "api_key=%5BREDACTED%5D")
	assert.Contains(t, err.Error(), "alt=sse")

	ended := recorder.Ended()
	require.Len(t, ended, 1)
	assert.NotContains(t, ended[0].Status().Description, "sk-secret-999")
	for _, attr := range ended[0].Attributes() {
		assert.NotContains(t, attr.Value.Emit(), "sk-secret-999")
	}
	for _, event := range ended[0].Events() {
		for _, attr := range event.Attributes {
			assert.NotContains(t, attr.Value.Emit(), "sk-secret-999")
		}
	}
}

func TestTracingTransportClonedResponseRequestDoesNotRestorePriorURL(t *testing.T) {
	var seenURLs []string
	base := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		seenURLs = append(seenURLs, r.URL.String())
		return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody, Header: make(http.Header), Request: r}, nil
	})
	transport := observability.NewTracingTransport(base)

	firstReq, err := http.NewRequestWithContext(context.Background(), http.MethodPost, "https://upstream.example/first?key=secret-first", http.NoBody)
	require.NoError(t, err)
	firstResp, err := transport.RoundTrip(firstReq)
	require.NoError(t, err)
	require.NoError(t, firstResp.Body.Close())

	retryURL, err := url.Parse("https://upstream.example/first?key=%5BREDACTED%5D")
	require.NoError(t, err)
	secondReq := firstResp.Request.Clone(firstResp.Request.Context())
	secondReq.URL = retryURL
	secondResp, err := transport.RoundTrip(secondReq)
	require.NoError(t, err)
	require.NoError(t, secondResp.Body.Close())

	assert.Equal(t, []string{
		"https://upstream.example/first?key=secret-first",
		"https://upstream.example/first?key=%5BREDACTED%5D",
	}, seenURLs)
}
