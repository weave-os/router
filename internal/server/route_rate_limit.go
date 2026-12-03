package server

import (
	"weave-os/router/internal/api/admin"
	"weave-os/router/internal/auth"
	"weave-os/router/internal/server/middleware"

	"github.com/gin-gonic/gin"
)

func routeRateLimitMiddleware(features Features) []gin.HandlerFunc {
	if features.RouteRateLimiter == nil {
		return nil
	}
	return []gin.HandlerFunc{middleware.WithInstallationRouteRateLimit(features.RouteRateLimiter)}
}

func registerInternalInstallationAdmin(internalGroup *gin.RouterGroup, authSvc *auth.Service) {
	internalGroup.POST("/session-issuers", admin.InternalRegisterSessionIssuerHandler(authSvc))
	internalGroup.DELETE("/session-issuers/:installationID/:kid", admin.InternalRevokeSessionIssuerHandler(authSvc))
	internalGroup.PUT("/installations/:installationID/route-rate-limit", admin.InternalSetRouteRateLimitHandler(authSvc))
}
