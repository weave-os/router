package apm_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"weave-os/router/internal/observability/apm"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

// Init is guarded by a sync.Once, so only one of these tests can ever
// observe the "never initialized" no-op path in a given process. We run the
// no-op-path assertions first in this file; go test executes tests within a
// file in source order, and package-level state is process-wide.

func TestInit_NoEndpointIsNoOp(t *testing.T) {
	assert.NotPanics(t, func() {
		apm.Init(apm.Config{})
	}, "Init must not panic when WV_APM_OTLP_ENDPOINT is unset")
	assert.Contains(t, otel.GetTextMapPropagator().Fields(), "traceparent", "trace context must propagate even with export disabled")
}

func TestShutdownWithContext_SafeWhenInitNeverCalled(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	assert.NotPanics(t, func() {
		apm.ShutdownWithContext(ctx)
	}, "ShutdownWithContext must be safe to call even if the SDK was never wired up")
}

func TestShutdownWithContext_IdempotentAcrossRepeatedCalls(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	assert.NotPanics(t, func() {
		apm.ShutdownWithContext(ctx)
		apm.ShutdownWithContext(ctx)
	}, "ShutdownWithContext must be safe to call repeatedly")
}

func TestMiddleware_ReturnsNonNilHandler(t *testing.T) {
	// Middleware wraps otelgin regardless of whether Init has run; it should
	// always return a usable gin.HandlerFunc, never nil, since callers wire
	// it into the router unconditionally at startup.
	handler := apm.Middleware()

	assert.NotNil(t, handler)
}

func TestMiddleware_UsesRouteTemplateWithoutRequestURLValues(t *testing.T) {
	t.Setenv("OTEL_SEMCONV_STABILITY_OPT_IN", "http/dup")
	spans := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans), sdktrace.WithSampler(sdktrace.AlwaysSample()))
	previous := otel.GetTracerProvider()
	otel.SetTracerProvider(provider)
	t.Cleanup(func() {
		otel.SetTracerProvider(previous)
		require.NoError(t, provider.Shutdown(context.Background()))
	})

	engine := gin.New()
	engine.Use(apm.Middleware())
	engine.GET("/fixtures/:id", func(c *gin.Context) {
		assert.Equal(t, "demo-id", c.Param("id"))
		assert.Equal(t, "demo-selection", c.Query("selection"))
		c.Status(http.StatusAccepted)
	})
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/fixtures/demo-id?selection=demo-selection", nil))
	require.Equal(t, http.StatusAccepted, response.Code)
	actual := spans.Ended()
	require.Len(t, actual, 1)
	assert.Equal(t, "GET /fixtures/:id", actual[0].Name())
	values := make(map[string]string)
	for _, field := range actual[0].Attributes() {
		values[string(field.Key)] = field.Value.AsString()
		assert.NotContains(t, field.Value.Emit(), "demo-id")
		assert.NotContains(t, field.Value.Emit(), "demo-selection")
	}
	assert.Equal(t, "/fixtures/:id", values["http.route"])
	assert.Equal(t, "[redacted]", values["url.path"])
	assert.Equal(t, "[redacted]", values["http.target"])
	assert.Empty(t, values["url.query"])
}
