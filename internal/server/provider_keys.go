package server

import (
	"github.com/gin-gonic/gin"
	"weave-os/router/internal/api/admin"
	"weave-os/router/internal/auth"
)

func registerProviderKeyRoutes(mgmt *gin.RouterGroup, authSvc *auth.Service, hmmModels admin.HMMRosterSource, services Services, cfg admin.Config) {
	mgmt.GET("/provider-keys", admin.ListExternalKeysHandler(authSvc))
	mgmt.POST("/provider-keys", admin.UpsertExternalKeyHandler(authSvc, hmmModels, cfg))
	mgmt.PUT("/provider-keys/:id/bearer", admin.ReplaceBearerKeysHandler(authSvc))
	mgmt.PUT("/provider-keys/:id/model-aliases", admin.UpdateExternalKeyAliasesHandler(authSvc, hmmModels))
	mgmt.PUT("/provider-keys/:id/funding-priority", admin.UpdateExternalKeyFundingPriorityHandler(authSvc))
	mgmt.GET("/provider-keys/:id/models", admin.ListUpstreamModelsHandler(authSvc, services.UpstreamModels))
	mgmt.POST("/provider-keys/discover-models", admin.DiscoverModelsHandler(services.UpstreamModels))
	mgmt.DELETE("/provider-keys/:id", admin.DeleteExternalKeyHandler(authSvc))
}
