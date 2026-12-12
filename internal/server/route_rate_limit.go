package server

import (
	"weave-os/router/internal/api/admin"
	"weave-os/router/internal/auth"
	"weave-os/router/internal/internalauth"
	"weave-os/router/internal/server/middleware"

	"github.com/gin-gonic/gin"
)

func registerInternalInstallationAdmin(internalGroup *gin.RouterGroup, authSvc *auth.Service, adminOnly, installationPath gin.HandlerFunc) {
	internalGroup.POST("/session-issuers", middleware.RequireInternalTenant(internalauth.InstallationJSON("installation_id")), admin.InternalRegisterSessionIssuerHandler(authSvc))
	internalGroup.DELETE("/session-issuers/:installationID/:kid", installationPath, admin.InternalRevokeSessionIssuerHandler(authSvc))
	internalGroup.PUT("/installations/:installationID/route-rate-limit", installationPath, admin.InternalSetRouteRateLimitHandler(authSvc))
	internalGroup.GET("/upstream-gateway-issuers", adminOnly, admin.InternalListUpstreamGatewayIssuersHandler(authSvc))
	internalGroup.PUT("/upstream-gateway-issuers", adminOnly, admin.InternalUpsertUpstreamGatewayIssuerHandler(authSvc))
	internalGroup.POST("/upstream-gateway-issuers/disable", adminOnly, admin.InternalDisableUpstreamGatewayIssuerHandler(authSvc))
	internalGroup.POST("/upstream-gateway-issuers/delete", adminOnly, admin.InternalDeleteUpstreamGatewayIssuerHandler(authSvc))
	internalGroup.POST("/upstream-gateway-issuers/public-keys", adminOnly, admin.InternalAddUpstreamGatewayPublicKeyHandler(authSvc))
	internalGroup.POST("/upstream-gateway-issuers/public-keys/revoke", adminOnly, admin.InternalRevokeUpstreamGatewayPublicKeyHandler(authSvc))
}
