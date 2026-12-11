package proxy

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"weave-os/router/internal/observability/otel"
	"weave-os/router/internal/requestcontext"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDecisionAndUpstreamSpansCarryServingAPIKeyID(t *testing.T) {
	collector := newBypassSpanCollector(t)
	svc := newEmbedTestService(t, collector, &embedTestRouter{}, nil)
	ctx := context.WithValue(context.Background(), requestcontext.APIKeyIDContextKey{}, "00000000-0000-4000-8000-000000000001")
	ctx = context.WithValue(ctx, ClientIdentityContextKey{}, ClientIdentity{
		ClientApp: requestcontext.ClientAppCodex,
		DeviceID:  "11111111-2222-4333-8444-555555555555",
	})

	rec := httptest.NewRecorder()
	httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
	require.NoError(t, svc.ProxyMessages(ctx, embedTurnBody(), rec, httpReq))
	require.NoError(t, mustAs[*otel.Emitter](t, svc.turnTelemetry.emitter).Shutdown(context.Background()))

	collector.mu.Lock()
	defer collector.mu.Unlock()
	for _, spanName := range []string{"router.decision", "router.upstream"} {
		spans := collector.byName[spanName]
		require.Len(t, spans, 1, spanName)
		assert.Equal(t, "00000000-0000-4000-8000-000000000001", spanStr(t, spans[0], "api_key_id"), spanName)
		assert.Equal(t, "11111111-2222-4333-8444-555555555555", spanStr(t, spans[0], "client.device_id"), spanName)
	}
}
