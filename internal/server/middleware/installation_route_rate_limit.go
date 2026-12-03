package middleware

import (
	"net/http"
	"strconv"

	"weave-os/router/internal/ratelimit"

	"github.com/gin-gonic/gin"
)

const RouteErrorRateLimited RouteErrorCode = "rate_limited"

type RouteRateLimiter interface {
	Admit(key ratelimit.WindowKey, perMinute int) ratelimit.Decision
}

func WithInstallationRouteRateLimit(limiter RouteRateLimiter) gin.HandlerFunc {
	return func(c *gin.Context) {
		installation := InstallationFrom(c)
		if limiter == nil || installation == nil || installation.RouteRequestsPerMinute == nil {
			c.Next()
			return
		}
		decision := limiter.Admit(ratelimit.WindowKey{InstallationID: installation.ID, Surface: ratelimit.SurfaceRoute}, *installation.RouteRequestsPerMinute)
		c.Header("X-RateLimit-Limit", strconv.Itoa(decision.Limit))
		c.Header("X-RateLimit-Remaining", strconv.Itoa(decision.Remaining))
		c.Header("X-RateLimit-Reset", strconv.FormatInt(decision.Reset.Unix(), 10))
		if decision.Allowed {
			c.Next()
			return
		}
		retryAfterSeconds := strconv.Itoa(max(int(decision.RetryAfter.Seconds()), 1))
		c.Header("Retry-After", retryAfterSeconds)
		c.AbortWithStatusJSON(http.StatusTooManyRequests, gin.H{"error": gin.H{
			"code":    string(RouteErrorRateLimited),
			"message": "Installation route request limit exceeded. Retry after " + retryAfterSeconds + "s.",
		}})
	}
}
