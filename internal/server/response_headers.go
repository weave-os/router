package server

import (
	"strings"

	"weave-os/router/internal/requestcontext"

	"github.com/gin-gonic/gin"
)

const (
	headerContentTypeOptions  = "X-Content-Type-Options"
	contentTypeOptionsNoSniff = "nosniff"
	headerAccessControlExpose = "Access-Control-Expose-Headers"
	headerRequestID           = "X-Request-Id"
)

var exposedRouterHeaders = strings.Join([]string{
	requestcontext.HeaderRouterDecision,
	requestcontext.HeaderRouterSwitchReason,
	requestcontext.HeaderRouterSwitchContext,
	requestcontext.HeaderRouterForceModelSkipped,
	requestcontext.HeaderRouterProvider,
	requestcontext.HeaderRouterModel,
	requestcontext.HeaderRouterContextWindow,
	requestcontext.HeaderRouterFallbackFrom,
	requestcontext.HeaderRouterFallbackAttempt,
	requestcontext.HeaderRouterCostUSD,
	requestcontext.HeaderRouterCostInputUSD,
	requestcontext.HeaderRouterCostOutputUSD,
	requestcontext.HeaderRouterCacheReadTokens,
	requestcontext.HeaderRouterCacheCreationTokens,
	requestcontext.HeaderRouterToolChoiceDowngraded,
	headerRequestID,
}, ", ")

func nosniffHeaders() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header(headerContentTypeOptions, contentTypeOptionsNoSniff)
		c.Next()
	}
}

func exposeRouterHeaders() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header(headerAccessControlExpose, exposedRouterHeaders)
		c.Next()
	}
}
