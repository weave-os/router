package middleware

import (
	"net/http"
	"strconv"

	"weave-os/router/internal/ratelimit"

	"github.com/gin-gonic/gin"
)

const RouteErrorRateLimited RouteErrorCode = "rate_limited"

type RouteRateLimiter interface {
	Admit(installationID string, perMinute int) ratelimit.Decision
}

func WithInstallationRouteRateLimit(limiter RouteRateLimiter, defaultPerMinute int) gin.HandlerFunc {
	return func(c *gin.Context) {
		installation := InstallationFrom(c)
		if limiter == nil || installation == nil {
			c.Next()
			return
		}
		perMinute := defaultPerMinute
		if installation.RouteRequestsPerMinute != nil {
			perMinute = *installation.RouteRequestsPerMinute
		}
		if perMinute <= 0 {
			c.Next()
			return
		}
		decision := limiter.Admit(installation.ID, perMinute)
		c.Header("X-RateLimit-Limit", strconv.Itoa(decision.Limit))
		c.Header("X-RateLimit-Remaining", strconv.Itoa(decision.Remaining))
		c.Header("X-RateLimit-Reset", strconv.FormatInt(decision.Reset.Unix(), 10))
		if decision.Allowed {
			c.Next()
			return
		}
		retryAfterSeconds := strconv.Itoa(int(decision.RetryAfter.Seconds()))
		c.Header("Retry-After", retryAfterSeconds)
		c.AbortWithStatusJSON(http.StatusTooManyRequests, gin.H{"error": gin.H{
			"code":    string(RouteErrorRateLimited),
			"message": "Installation route request limit exceeded. Retry after " + retryAfterSeconds + "s.",
		}})
	}
}
