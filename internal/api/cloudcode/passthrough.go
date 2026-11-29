package cloudcode

import (
	"net/http"

	"weave-os/router/internal/auth"

	"github.com/gin-gonic/gin"
)

type Upstream interface {
	Forward(w http.ResponseWriter, r *http.Request, upstreamPath string)
}

func RPCPassthroughHandler(upstream Upstream) gin.HandlerFunc {
	return func(c *gin.Context) {
		dropRouterKeyBearer(c.Request.Header)
		upstream.Forward(c.Writer, c.Request, "/v1internal:"+c.Param("method"))
	}
}

func ResourcePassthroughHandler(upstream Upstream) gin.HandlerFunc {
	return func(c *gin.Context) {
		dropRouterKeyBearer(c.Request.Header)
		upstream.Forward(c.Writer, c.Request, "/v1internal/"+c.Param("resource"))
	}
}

func dropRouterKeyBearer(headers http.Header) {
	if auth.BearerToken(headers.Get("Authorization")) == auth.RoutingTokenFromHeaders(headers) {
		headers.Del("Authorization")
	}
}
