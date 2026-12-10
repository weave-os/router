package observability

import (
	"context"
	"net/http"
	"strings"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
)

func NewTracingTransport(base http.RoundTripper) http.RoundTripper {
	return otelhttp.NewTransport(base,
		otelhttp.WithPropagators(explicitHeadersWin{}),
		otelhttp.WithFilter(func(r *http.Request) bool {
			return !hasCredentialQuery(r)
		}),
	)
}

// hasCredentialQuery reports whether the request URL carries a credential in
// its query string. otelhttp records url.full (query included) on spans, so
// such requests are excluded from instrumentation rather than leaking the
// credential into the tracing backend.
func hasCredentialQuery(r *http.Request) bool {
	if r == nil || r.URL == nil {
		return false
	}
	for key := range r.URL.Query() {
		switch strings.ReplaceAll(strings.ToLower(key), "-", "_") {
		case "key", "api_key", "apikey", "x_api_key", "x_goog_api_key", "access_token", "auth_token", "authorization", "token", "password", "secret", "signature", "sig":
			return true
		}
	}
	return false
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
