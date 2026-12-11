package server

import (
	"context"
	"time"
	cloudcodeapi "weave-os/router/internal/api/cloudcode"

	"weave-os/router/internal/api/admin"
	anthropicapi "weave-os/router/internal/api/anthropic"
	openaiapi "weave-os/router/internal/api/openai"
	"weave-os/router/internal/auth"
	"weave-os/router/internal/ingress"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/server/middleware"

	"github.com/gin-gonic/gin"
)

const codexImagesTimeout = 300 * time.Second

func registerClientPassthroughRoutes(engine *gin.Engine, authSvc *auth.Service, services Services, byokRequiresOptIn bool, servingAdmissionMiddleware []gin.HandlerFunc, features Features) {
	codexImagesGroup := engine.Group("",
		middleware.WithTimeout(codexImagesTimeout),
		middleware.WithAuth(authSvc, byokRequiresOptIn, features.ServingAdmission),
	)
	codexImagesGroup.Use(servingAdmissionMiddleware...)
	codexImagesGroup.Use(middleware.RejectDelegatedSessionModelScope())
	codexImagesGroup.POST("/v1/images/generations", openaiapi.ImagesHandler(ingress.CodexImageGenerations, services.CodexImages))
	codexImagesGroup.POST("/v1/images/edits", openaiapi.ImagesHandler(ingress.CodexImageEdits, services.CodexImages))

	resolveCaller := func(c *gin.Context) context.Context {
		ctx := requestcontext.WithClientIdentity(c.Request.Context(), requestcontext.ClientIdentityFromHeaders(c.Request.Header))
		return auth.ResolveUserFromContext(ctx, authSvc, middleware.InstallationFrom(c), middleware.APIKeyFrom(c), requestcontext.CallerFrom(ctx))
	}
	withCodexCatalogExperimentState := func(c *gin.Context) {
		if requestcontext.ClientIdentityFromHeaders(c.Request.Header).ClientApp == requestcontext.ClientAppCodex {
			c.Request = c.Request.WithContext(resolveCaller(c))
		}
		c.Next()
	}

	passthroughGroup := engine.Group("",
		middleware.WithTimeout(passthroughTimeout),
		middleware.WithAuth(authSvc, byokRequiresOptIn, features.ServingAdmission),
	)
	passthroughGroup.Use(servingAdmissionMiddleware...)
	passthroughGroup.Use(middleware.RejectDelegatedSessionModelScope())
	passthroughGroup.POST("/v1/messages/count_tokens", anthropicapi.PassthroughHandler(services.Passthrough, services.ErrorVocab))
	passthroughGroup.GET("/v1/models", withCodexCatalogExperimentState, openaiapi.ModelsHandler(anthropicapi.PassthroughHandler(services.Passthrough, services.ErrorVocab), services.CodexModelCatalog))
	passthroughGroup.GET("/v1/models/:model", anthropicapi.PassthroughHandler(services.Passthrough, services.ErrorVocab))
	passthroughGroup.GET("/v1/codex/models", withCodexCatalogExperimentState, openaiapi.CodexCatalogHandler(services.CodexSelectionCatalog))
	passthroughGroup.GET("/v1/display-settings", admin.DisplaySettingsHandler(authSvc, resolveCaller, authSvc, features.SeatUsage))
	if services.CloudCode != nil {
		passthroughGroup.POST("/v1internal/rpc/:method", withSubscriberPlanForModelListOnly(features), cloudcodeapi.RPCPassthroughHandler(services.CloudCode))
		passthroughGroup.GET("/v1internal/:resource", cloudcodeapi.ResourcePassthroughHandler(services.CloudCode))
	}
}

func withSubscriberPlanForModelListOnly(features Features) gin.HandlerFunc {
	if features.SubscriberAllowance == nil {
		return func(c *gin.Context) {}
	}
	productScope := middleware.WithSubscriberProductScope(features.SubscriberAllowance)
	return func(c *gin.Context) {
		if c.Param("method") == cloudcodeapi.FetchAvailableModelsOperation {
			productScope(c)
		}
	}
}
