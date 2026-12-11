package server

import (
	"strings"

	"weave-os/router/internal/requestcontext"

	"github.com/gin-gonic/gin"
)

func nosniffHeaders() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("X-Content-Type-Options", "nosniff")
		c.Next()
	}
}

func exposeRouterHeaders() gin.HandlerFunc {
	headers := strings.Join([]string{
		requestcontext.HeaderRouterDecision,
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
		"X-Request-Id",
	}, ", ")
	return func(c *gin.Context) {
		c.Header("Access-Control-Expose-Headers", headers)
		c.Next()
	}
}
