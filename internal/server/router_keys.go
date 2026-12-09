package server

import (
	"weave-os/router/internal/api/admin"
	"weave-os/router/internal/auth"

	"github.com/gin-gonic/gin"
)

func registerRouterKeys(mgmt *gin.RouterGroup, authSvc *auth.Service) {
	mgmt.GET("/keys", admin.ListAPIKeysHandler(authSvc))
	mgmt.POST("/keys", admin.IssueAPIKeyHandler(authSvc))
	mgmt.POST("/keys/:id/rotate", admin.RotateAPIKeyHandler(authSvc))
	mgmt.PUT("/keys/:id/attribution", admin.SetAPIKeyAttributionHandler(authSvc))
	mgmt.DELETE("/keys/:id", admin.DeleteAPIKeyHandler(authSvc))
}
