package apm_test

import (
	"context"
	"encoding/hex"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/trace"
	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	commonv1 "go.opentelemetry.io/proto/otlp/common/v1"
	tracev1 "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/observability"
	"weave-os/router/internal/observability/apm"
	"weave-os/router/internal/server/middleware"
	"weave-os/router/internal/timing"
)

type criticalPathCollector struct {
	coltracepb.UnimplementedTraceServiceServer
	mu      sync.Mutex
	exports []*coltracepb.ExportTraceServiceRequest
}

func (c *criticalPathCollector) Export(_ context.Context, req *coltracepb.ExportTraceServiceRequest) (*coltracepb.ExportTraceServiceResponse, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.exports = append(c.exports, req)
	return &coltracepb.ExportTraceServiceResponse{}, nil
}

func TestCriticalPathExport(t *testing.T) {
	const childEnv = "ROUTER_CRITICAL_PATH_EXPORT_TEST_CHILD"
	if os.Getenv(childEnv) != "1" {
		executable, err := os.Executable()
		require.NoError(t, err)
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, executable, "-test.run=^TestCriticalPathExport$")
		cmd.Env = []string{childEnv + "=1"}
		output, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", output)
		return
	}

	listener, err := new(net.ListenConfig).Listen(t.Context(), "tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	collector := &criticalPathCollector{}
	grpcServer := grpc.NewServer()
	coltracepb.RegisterTraceServiceServer(grpcServer, collector)
	t.Cleanup(grpcServer.Stop)
	go func() { _ = grpcServer.Serve(listener) }()

	apm.Init(apm.Config{Endpoint: listener.Addr().String(), Insecure: true, DeploymentEnv: "test"})
	gin.SetMode(gin.TestMode)
	const route = "/v1/messages"
	const traceID = "0123456789abcdef0123456789abcdef"
	const parentID = "fedcba9876543210"
	const sessionID = "synthetic-client-session"
	const routerKey = "synthetic-invalid-router-key"
	const bearer = "synthetic-bearer-marker"
	const body = "synthetic-body-marker"
	var requestID string
	var requestSpanID trace.SpanID
	engine := gin.New()
	engine.Use(apm.Middleware(), observability.Middleware(), middleware.WithTimingEntry(), func(c *gin.Context) {
		ctx := c.Request.Context()
		requestID = observability.RequestIDFromContext(ctx)
		requestSpanID = trace.SpanContextFromContext(ctx).SpanID()
		stage := timing.PathFrom(ctx).Start(timing.Admission)
		stage.End()
		c.Next()
	}, middleware.WithAuth(&auth.Service{}, false))
	engine.POST(route, func(c *gin.Context) { c.Status(http.StatusNoContent) })

	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, route, strings.NewReader(body))
	req.Header.Set("traceparent", "00-"+traceID+"-"+parentID+"-01")
	req.Header.Set("Session-Id", sessionID)
	req.Header.Set(middleware.RouterKeyHeader, routerKey)
	req.Header.Set("Authorization", "Bearer "+bearer)
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, req)

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	apm.ShutdownWithContext(ctx)

	require.Equal(t, http.StatusUnauthorized, response.Code)
	require.NotEmpty(t, requestID)
	require.Equal(t, requestID, response.Header().Get("X-Request-Id"))
	spans := collector.spansWithoutSecrets(t, routerKey, bearer, body)
	require.Len(t, spans, 2)
	serverSpan := spans[http.MethodPost+" "+route]
	require.Equal(t, tracev1.Span_SPAN_KIND_SERVER, serverSpan.GetKind())
	require.Equal(t, traceID, hex.EncodeToString(serverSpan.GetTraceId()))
	require.Equal(t, parentID, hex.EncodeToString(serverSpan.GetParentSpanId()))
	require.Equal(t, requestSpanID[:], serverSpan.GetSpanId())
	assertRejectedCriticalPath(t, spanAttributes(serverSpan))

	authSpan := spans["router.auth"]
	require.Equal(t, serverSpan.GetTraceId(), authSpan.GetTraceId())
	require.Equal(t, serverSpan.GetSpanId(), authSpan.GetParentSpanId())
	require.Equal(t, &commonv1.AnyValue_StringValue{StringValue: sessionID}, spanAttributes(authSpan)["client.session_id"].GetValue())
}

func (c *criticalPathCollector) spansWithoutSecrets(t *testing.T, secrets ...string) map[string]*tracev1.Span {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()

	spans := make(map[string]*tracev1.Span)
	for _, export := range c.exports {
		payload, err := proto.Marshal(export)
		require.NoError(t, err)
		for _, secret := range secrets {
			require.NotContains(t, string(payload), secret)
		}
		for _, resource := range export.GetResourceSpans() {
			for _, scope := range resource.GetScopeSpans() {
				for _, span := range scope.GetSpans() {
					require.NotContains(t, spans, span.GetName(), "duplicate exported span")
					spans[span.GetName()] = span
				}
			}
		}
	}
	return spans
}

func spanAttributes(span *tracev1.Span) map[string]*commonv1.AnyValue {
	attrs := make(map[string]*commonv1.AnyValue, len(span.GetAttributes()))
	for _, attr := range span.GetAttributes() {
		attrs[attr.GetKey()] = attr.GetValue()
	}
	return attrs
}

func assertRejectedCriticalPath(t *testing.T, attrs map[string]*commonv1.AnyValue) {
	t.Helper()
	const prefix = "router.critical_path."
	require.Equal(t, &commonv1.AnyValue_IntValue{IntValue: 1}, attrs[prefix+"version"].GetValue())
	require.Equal(t, &commonv1.AnyValue_IntValue{IntValue: 0}, attrs[prefix+"dropped_intervals"].GetValue())
	for _, key := range []string{"dispatched", "first_output_observed"} {
		require.Equal(t, &commonv1.AnyValue_BoolValue{BoolValue: false}, attrs[prefix+key].GetValue(), key)
	}
	require.NotContains(t, attrs, prefix+"first_output_ns")
	require.NotContains(t, attrs, prefix+"total.stage.transport_ns")

	elapsed := make(map[string]int64)
	for _, key := range []string{
		"total_ns", "total_unattributed_ns", "pre_dispatch_ns", "pre_dispatch_unattributed_ns", "total.stage.admission_ns", "total.stage.auth_ns",
	} {
		attr := attrs[prefix+key]
		require.IsType(t, (*commonv1.AnyValue_IntValue)(nil), attr.GetValue(), key)
		elapsed[key] = attr.GetIntValue()
		require.GreaterOrEqual(t, elapsed[key], int64(0), key)
	}
	require.Equal(t, elapsed["total_ns"], elapsed["pre_dispatch_ns"])
	require.Equal(t, elapsed["total_unattributed_ns"], elapsed["pre_dispatch_unattributed_ns"])
	require.Equal(t, elapsed["total_ns"], elapsed["total.stage.admission_ns"]+elapsed["total.stage.auth_ns"]+elapsed["total_unattributed_ns"])
}
