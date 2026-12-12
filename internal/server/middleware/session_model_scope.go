package middleware

import (
	"net/http"

	"weave-os/router/internal/refusal"
	"weave-os/router/internal/requestcontext"

	"github.com/gin-gonic/gin"
	"go.opentelemetry.io/otel/trace"
)

func refuseCredentialSurface(c *gin.Context, credential verifiedCredential, authSpan trace.Span) bool {
	if session := credential.delegatedSession; session != nil && session.AllowedModels != nil &&
		(c.Request.Method != http.MethodPost || c.FullPath() != requestcontext.RoutePathResponses) {
		finishAuthSpan(authSpan, nil)
		abortRefusal(c, refusal.DelegatedModelSurfaceRejected, nil)
		return true
	}
	return refuseUpstreamGateway(c, credential.upstreamGateway, authSpan)
}
