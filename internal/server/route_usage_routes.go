package server

import (
	"github.com/gin-gonic/gin"

	anthropicapi "weave-os/router/internal/api/anthropic"
	"weave-os/router/internal/auth"
	"weave-os/router/internal/server/middleware"
)

func registerRouteUsage(engine *gin.Engine, authSvc *auth.Service, byokRequiresOptIn bool, services Services, features Features) {
	engine.POST("/v1/route/usage",
		middleware.WithRouteErrorEnvelope(), middleware.WithTimeout(routeTimeout),
		middleware.WithAuth(authSvc, byokRequiresOptIn, features.ServingAdmission),
		middleware.WithInstallationRouteUsageRateLimit(features.RouteRateLimiter, features.RouteDefaultRequestsPerMinute),
		anthropicapi.RouteUsageHandler(services.RouteUsage),
	)
}
