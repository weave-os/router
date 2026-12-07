package cloudcode

import (
	"net/http"
	"regexp"

	"weave-os/router/internal/auth"

	"github.com/gin-gonic/gin"
)

type Upstream interface {
	Forward(w http.ResponseWriter, r *http.Request, upstreamPath string)
}

func RPCPassthroughHandler(upstream Upstream) gin.HandlerFunc {
	return func(c *gin.Context) {
		forward(c, upstream, "/v1internal:", c.Param("method"))
	}
}

func ResourcePassthroughHandler(upstream Upstream) gin.HandlerFunc {
	return func(c *gin.Context) {
		forward(c, upstream, "/v1internal/", c.Param("resource"))
	}
}

var cloudCodeOperationName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*$`)

func forward(c *gin.Context, upstream Upstream, prefix, operation string) {
	if !cloudCodeOperationName.MatchString(operation) {
		writeCloudCodeError(c, http.StatusNotFound, "Unknown Cloud Code operation.")
		return
	}
	dropRouterKeyBearer(c.Request.Header)
	if prefix == "/v1internal:" && operation == fetchAvailableModelsOperation {
		forwardModelList(c, upstream, prefix+operation)
		return
	}
	upstream.Forward(c.Writer, c.Request, prefix+operation)
}

func dropRouterKeyBearer(headers http.Header) {
	if auth.BearerToken(headers.Get("Authorization")) == auth.RoutingTokenFromHeaders(headers) {
		headers.Del("Authorization")
	}
}
