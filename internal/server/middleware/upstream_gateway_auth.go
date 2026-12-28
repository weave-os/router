package middleware

import (
	"context"
	"net/http"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/refusal"
	"weave-os/router/internal/requestcontext"

	"github.com/gin-gonic/gin"
	"go.opentelemetry.io/otel/trace"
)

var upstreamGatewayRouteSurfaces = map[string]auth.UpstreamGatewaySurface{
	"/v1/route":                  auth.UpstreamGatewaySurfaceRoute,
	"/v1/route/chat/completions": auth.UpstreamGatewaySurfaceRoute,
	"/v1/route/responses":        auth.UpstreamGatewaySurfaceRoute,
	"/v1/route/gemini":           auth.UpstreamGatewaySurfaceRoute,
	"/v1/route/usage":            auth.UpstreamGatewaySurfaceRoute,
	"/v1/messages":               auth.UpstreamGatewaySurfaceMessages,
	"/v1/messages/count_tokens":  auth.UpstreamGatewaySurfaceMessages,
}

func upstreamGatewayRefusal(c *gin.Context, principal *auth.UpstreamGatewayPrincipal) (refusal.Kind, bool) {
	surface, known := upstreamGatewayRouteSurfaces[c.FullPath()]
	if !known || !principal.Serves(surface) {
		return refusal.UpstreamGatewaySurfaceRejected, true
	}
	if c.Request.Header.Get(requestcontext.UpstreamGatewayHopHeader) != "" {
		return refusal.UpstreamGatewayLoopDetected, true
	}
	return 0, false
}

func stripInboundCredentials(headers http.Header) {
	headers.Del("Authorization")
	headers.Del("x-api-key")
	headers.Del(auth.RouterKeyHeader)
	headers.Del("X-Weave-User-Email")
	headers.Del("X-Weave-User-Name")
}

func refuseUpstreamGateway(c *gin.Context, principal *auth.UpstreamGatewayPrincipal, authSpan trace.Span) bool {
	if principal == nil {
		return false
	}
	if kind, refused := upstreamGatewayRefusal(c, principal); refused {
		finishAuthSpan(authSpan, nil)
		abortRefusal(c, kind, nil)
		return true
	}
	stripInboundCredentials(c.Request.Header)
	return false
}

func withUpstreamGatewayMode(ctx context.Context, principal *auth.UpstreamGatewayPrincipal, inbound http.Header) context.Context {
	if principal == nil {
		return ctx
	}
	return requestcontext.WithUpstreamGateway(ctx, requestcontext.UpstreamGatewaySession{
		Asserted: principal.SessionID,
		Headers:  principal.SessionHeaders,
	}, inbound)
}
