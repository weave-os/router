package cloudcode

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

type Upstream interface {
	Forward(w http.ResponseWriter, r *http.Request, upstreamPath string)
}

func RPCPassthroughHandler(upstream Upstream) gin.HandlerFunc {
	return func(c *gin.Context) {
		upstream.Forward(c.Writer, c.Request, "/v1internal:"+c.Param("method"))
	}
}

func ResourcePassthroughHandler(upstream Upstream) gin.HandlerFunc {
	return func(c *gin.Context) {
		upstream.Forward(c.Writer, c.Request, "/v1internal/"+c.Param("resource"))
	}
}
