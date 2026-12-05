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
	internalGroup.GET("/upstream-gateway-issuers", admin.InternalListUpstreamGatewayIssuersHandler(authSvc))
	internalGroup.PUT("/upstream-gateway-issuers", admin.InternalUpsertUpstreamGatewayIssuerHandler(authSvc))
	internalGroup.POST("/upstream-gateway-issuers/disable", admin.InternalDisableUpstreamGatewayIssuerHandler(authSvc))
	internalGroup.POST("/upstream-gateway-issuers/delete", admin.InternalDeleteUpstreamGatewayIssuerHandler(authSvc))
	internalGroup.POST("/upstream-gateway-issuers/public-keys", admin.InternalAddUpstreamGatewayPublicKeyHandler(authSvc))
	internalGroup.POST("/upstream-gateway-issuers/public-keys/revoke", admin.InternalRevokeUpstreamGatewayPublicKeyHandler(authSvc))
}
