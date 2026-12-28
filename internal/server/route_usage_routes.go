package server

import (
	"github.com/gin-gonic/gin"

	anthropicapi "weave-os/router/internal/api/anthropic"
	"weave-os/router/internal/auth"
	"weave-os/router/internal/router"
	"weave-os/router/internal/server/middleware"
)

func registerRouteDecisions(routes gin.IRoutes, authSvc *auth.Service, services Services) {
	routes.POST("/v1/route", anthropicapi.RouteHandler(services.Router, authSvc, services.CompactRouteModelName))
	routes.POST("/v1/route/chat/completions", anthropicapi.OpenAIRouteHandler(services.OpenAIRouter, router.EndpointOpenAIChat, authSvc, services.CompactRouteModelName))
	routes.POST("/v1/route/responses", anthropicapi.OpenAIRouteHandler(services.OpenAIRouter, router.EndpointOpenAIResponses, authSvc, services.CompactRouteModelName))
	routes.POST("/v1/route/gemini", anthropicapi.GeminiRouteHandler(services.GeminiRouter, authSvc, services.CompactRouteModelName))
}

func registerRouteUsage(engine *gin.Engine, authSvc *auth.Service, byokRequiresOptIn bool, services Services, features Features) {
	engine.POST("/v1/route/usage",
		middleware.WithRouteErrorEnvelope(), middleware.WithTimeout(routeTimeout),
		middleware.WithAuth(authSvc, byokRequiresOptIn, features.ServingAdmission),
		middleware.WithInstallationRouteUsageRateLimit(features.RouteRateLimiter, features.RouteDefaultRequestsPerMinute),
		anthropicapi.RouteUsageHandler(services.RouteUsage),
	)
}
