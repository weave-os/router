package observability

import (
	"context"
	"net/http"
	"net/url"

	"weave-os/router/internal/trafficcapture"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
)

type originalRequestURLContextKey struct{}

type urlRestoreHint struct {
	redactedURL string
	originalURL *url.URL
}

type redactingTracingTransport struct {
	traced http.RoundTripper
}

type restoringRoundTripper struct {
	base http.RoundTripper
}

func NewTracingTransport(base http.RoundTripper) http.RoundTripper {
	if base == nil {
		base = http.DefaultTransport
	}
	return &redactingTracingTransport{
		traced: otelhttp.NewTransport(
			&restoringRoundTripper{base: base},
			otelhttp.WithPropagators(explicitHeadersWin{}),
		),
	}
}

func (t *redactingTracingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req == nil || req.URL == nil {
		return t.traced.RoundTrip(req)
	}
	rawURL := req.URL.String()
	redactedRawURL := trafficcapture.RedactURL(rawURL)
	if redactedRawURL == rawURL {
		return t.traced.RoundTrip(req)
	}
	origCopy := *req.URL
	redactedURL := redactedRequestURL(req.URL, redactedRawURL)
	ctx := context.WithValue(req.Context(), originalRequestURLContextKey{}, urlRestoreHint{
		redactedURL: redactedURL.String(),
		originalURL: &origCopy,
	})
	sanitized := req.Clone(ctx)
	sanitized.URL = redactedURL
	return t.traced.RoundTrip(sanitized)
}

func (t *restoringRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	wireReq := req
	if hint, ok := req.Context().Value(originalRequestURLContextKey{}).(urlRestoreHint); ok && hint.originalURL != nil && req.URL != nil && req.URL.String() == hint.redactedURL {
		cleanCtx := context.WithValue(req.Context(), originalRequestURLContextKey{}, urlRestoreHint{})
		wireReq = req.Clone(cleanCtx)
		restoredCopy := *hint.originalURL
		wireReq.URL = &restoredCopy
	}
	resp, err := t.base.RoundTrip(wireReq)
	if err != nil {
		return nil, trafficcapture.RedactURLError(err)
	}
	return resp, nil
}

func redactedRequestURL(orig *url.URL, redacted string) *url.URL {
	if parsed, err := url.Parse(redacted); err == nil {
		return parsed
	}
	cloned := *orig
	cloned.User = nil
	cloned.Opaque = ""
	cloned.RawQuery = "[REDACTED]"
	cloned.Fragment = ""
	return &cloned
}

func WrapHTTPClient(client *http.Client) *http.Client {
	if client == nil {
		client = &http.Client{}
	}
	wrapped := *client
	wrapped.Transport = NewTracingTransport(client.Transport)
	return &wrapped
}

type explicitHeadersWin struct{}

func (explicitHeadersWin) Inject(ctx context.Context, carrier propagation.TextMapCarrier) {
	injected := propagation.MapCarrier{}
	otel.GetTextMapPropagator().Inject(ctx, injected)
	for key, value := range injected {
		if carrier.Get(key) == "" {
			carrier.Set(key, value)
		}
	}
}

func (explicitHeadersWin) Extract(ctx context.Context, carrier propagation.TextMapCarrier) context.Context {
	return otel.GetTextMapPropagator().Extract(ctx, carrier)
}

func (explicitHeadersWin) Fields() []string {
	return otel.GetTextMapPropagator().Fields()
}
