package server

import (
	"weave-os/router/internal/api/admin"
	"weave-os/router/internal/auth"

	"github.com/gin-gonic/gin"
)

func registerInternalInstallationAdmin(internalGroup *gin.RouterGroup, authSvc *auth.Service) {
	internalGroup.POST("/session-issuers", admin.InternalRegisterSessionIssuerHandler(authSvc))
	internalGroup.DELETE("/session-issuers/:installationID/:kid", admin.InternalRevokeSessionIssuerHandler(authSvc))
	internalGroup.PUT("/installations/:installationID/route-rate-limit", admin.InternalSetRouteRateLimitHandler(authSvc))
}
