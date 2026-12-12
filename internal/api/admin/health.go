package admin

import (
	"context"
	"net/http"

	"weave-os/router/internal/observability"

	"github.com/gin-gonic/gin"
)

type HealthChecker interface {
	CheckHealth(ctx context.Context) error
}

func HealthHandler(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

func LivenessHandler(checker HealthChecker) gin.HandlerFunc {
	if checker == nil {
		return HealthHandler
	}
	return func(c *gin.Context) {
		if err := checker.CheckHealth(c.Request.Context()); err != nil {
			observability.FromGin(c).Warn("Liveness check failed", "err", err)
			c.JSON(http.StatusServiceUnavailable, gin.H{"status": "unhealthy"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	}
}

func StartupHandler(ping func(context.Context) error) gin.HandlerFunc {
	return func(c *gin.Context) {
		if ping == nil {
			observability.FromGin(c).Error("Startup database check is not configured")
			c.JSON(http.StatusServiceUnavailable, gin.H{"status": "unhealthy"})
			return
		}
		if err := ping(c.Request.Context()); err != nil {
			observability.FromGin(c).Warn("Startup database check failed", "err", err)
			c.JSON(http.StatusServiceUnavailable, gin.H{"status": "unhealthy"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	}
}

func ReadinessHandler(checker HealthChecker) gin.HandlerFunc {
	return func(c *gin.Context) {
		if checker != nil {
			if err := checker.CheckHealth(c.Request.Context()); err != nil {
				observability.FromGin(c).Debug("Readiness check failed", "err", err)
				c.JSON(http.StatusServiceUnavailable, gin.H{"status": "unhealthy"})
				return
			}
		}
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	}
}
