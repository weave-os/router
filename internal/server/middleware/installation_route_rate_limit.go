package middleware

import (
	"net/http"
	"strconv"

	"weave-os/router/internal/ratelimit"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

const RouteErrorRateLimited RouteErrorCode = "rate_limited"

type RouteRateLimiter interface {
	Admit(installationID string, perMinute int) ratelimit.Decision
}

func WithInstallationRouteRateLimit(limiter RouteRateLimiter, defaultPerMinute int) gin.HandlerFunc {
	return withInstallationRouteBucket(limiter, defaultPerMinute, func(installationID string) string { return installationID }, "Installation route request limit exceeded")
}

func WithInstallationRouteUsageRateLimit(limiter RouteRateLimiter, defaultPerMinute int) gin.HandlerFunc {
	return withInstallationRouteBucket(limiter, defaultPerMinute, routeUsageBucket, "Installation route usage limit exceeded")
}

func routeUsageBucket(installationID string) string {
	parsed, err := uuid.Parse(installationID)
	if err != nil {
		return installationID + ":route_usage"
	}
	return uuid.NewSHA1(parsed, []byte("route_usage")).String()
}

func withInstallationRouteBucket(limiter RouteRateLimiter, defaultPerMinute int, bucket func(installationID string) string, limitMessage string) gin.HandlerFunc {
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
		decision := limiter.Admit(bucket(installation.ID), perMinute)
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
			"message": limitMessage + ". Retry after " + retryAfterSeconds + "s.",
		}})
	}
}
