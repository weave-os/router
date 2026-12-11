package server

import (
	"weave-os/router/internal/api/admin"
	"weave-os/router/internal/auth"
	"weave-os/router/internal/internalauth"
	"weave-os/router/internal/router/escalation/floor"
	"weave-os/router/internal/server/middleware"

	"github.com/gin-gonic/gin"
)

func registerInternalRoutes(engine *gin.Engine, authSvc *auth.Service, services Services, features Features) {
	if !features.InternalAuth.Enabled() {
		return
	}
	internalGroup := engine.Group("/internal/v1", middleware.WithTimeout(adminTimeout), middleware.WithInternalServiceAuth(features.InternalAuth))
	adminOnly := middleware.RequireInternalAdmin()
	installationPath := middleware.RequireInternalTenant(internalauth.InstallationParam("installationID"))
	installationBody := middleware.RequireInternalTenant(internalauth.InstallationJSON("installation_id"))
	installationQuery := middleware.RequireInternalTenant(internalauth.InstallationQuery("installation_id"))
	subscriberPath := middleware.RequireInternalTenant(internalauth.SubscriberParam("subscriberID"))
	registerInternalTestPlans(internalGroup, features, adminOnly)
	internalGroup.POST("/provider-keys/models", installationBody, admin.InternalListUpstreamModelsHandler(authSvc, services.UpstreamModels))
	registerInternalInstallationAdmin(internalGroup, authSvc, adminOnly, installationPath)
	registerInternalSubscriptions(engine, internalGroup, authSvc, features, features.InternalAuth, subscriberPath)
	registerInternalInferencePolicies(internalGroup, services, features, adminOnly)
	registerInternalEscalation(internalGroup, features, adminOnly, installationQuery, installationPath)
}

func registerInternalTestPlans(group *gin.RouterGroup, features Features, adminOnly gin.HandlerFunc) {
	if features.TestPlans == nil {
		return
	}
	group.GET("/test-plans/identities", adminOnly, admin.InternalTestPlanIdentitiesHandler(features.TestPlans))
	group.POST("/test-plans/preview", adminOnly, admin.InternalTestPlanPreviewHandler(features.TestPlans))
	group.POST("/test-plans/prepare", adminOnly, admin.InternalTestPlanPrepareHandler(features.TestPlans))
	group.DELETE("/test-plans/launches/:id", adminOnly, admin.InternalTestPlanRevokeHandler(features.TestPlans))
}

func registerInternalInferencePolicies(group *gin.RouterGroup, services Services, features Features, adminOnly gin.HandlerFunc) {
	group.GET("/inference-policies", adminOnly, admin.InternalInferencePoliciesHandler(services.InferencePlans))
	group.GET("/inference-policies/deployment", adminOnly, admin.InternalInferenceDeploymentHandler(services.InferencePlans))
	group.POST("/inference-policies/resolve", adminOnly, admin.InternalInferenceResolveHandler(services.InferencePlans))
	if features.TaskDomainPreview != nil {
		group.POST("/task-domain/preview", adminOnly, admin.InternalTaskDomainPreviewHandler(features.TaskDomainPreview))
	}
}

func registerInternalEscalation(group *gin.RouterGroup, features Features, adminOnly, installationQuery, installationPath gin.HandlerFunc) {
	escalationAdmin := features.EscalationAdmin
	if escalationAdmin == nil {
		escalationAdmin = &floor.Admin{}
	}
	group.GET("/escalation/sessions", installationQuery, admin.InternalLLMEscalationSessionsHandler(escalationAdmin))
	group.GET("/escalation/dashboard", adminOnly, admin.InternalEscalationDashboardHandler(escalationAdmin))
	group.GET("/escalation/sessions/:scope", installationQuery, admin.InternalLLMEscalationSessionHandler(escalationAdmin))
	group.GET("/escalation/config/:installationID", installationPath, admin.InternalEscalationConfigurationHandler(escalationAdmin))
	group.PUT("/escalation/config/:installationID", installationPath, admin.InternalUpdateEscalationConfigurationHandler(escalationAdmin))
}
