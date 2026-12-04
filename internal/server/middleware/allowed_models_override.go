package middleware

import (
	"context"
	"net/http"
	"strings"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/observability"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/subscriptions/entitlement"

	"github.com/gin-gonic/gin"
)

type AllowedModelsHeaderGate interface {
	ResolveAllowedModelsHeader(ctx context.Context) bool
}

type AllowedModelsHeaderParser func(raw string, installationAllowed []string, routeDecisionAliases map[string]string, gatewayModelAliases ...map[string]string) (any, error)

func WithAllowedModelsOverride(gate AllowedModelsHeaderGate, parse AllowedModelsHeaderParser, resolve auth.ModelNameResolver) gin.HandlerFunc {
	return func(c *gin.Context) {
		if identity, managed := requestcontext.ServingIdentityFromContext(c.Request.Context()); managed && entitlement.PlanHasServingProfile(entitlement.Plan(identity.Plan)) {
			c.Next()
			return
		}
		raw := strings.TrimSpace(c.GetHeader(requestcontext.AllowedModelsHeader))
		if raw == "" {
			c.Next()
			return
		}
		installation := InstallationFrom(c)
		if installation == nil {
			c.Next()
			return
		}
		ctx := c.Request.Context()
		if !installation.PolicyHeaderOverridesEnabled && !gate.ResolveAllowedModelsHeader(ctx) {
			observability.FromGin(c).Warn("Allowed-models override rejected: installation is not authorized for policy headers", "installation_id", installation.ID)
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "allowed_models_header_not_authorized"})
			return
		}
		subset, err := parse(raw, installation.AllowedModels, installation.RouteDecisionModelAliases, credentials.GatewayModelAliasMaps(credentials.ExternalKeysFromContext(ctx), resolve)...)
		if err != nil {
			observability.FromGin(c).Warn("Allowed-models override rejected", "installation_id", installation.ID, "err", err)
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "allowed_models_header_invalid", "message": err.Error()})
			return
		}
		c.Request = c.Request.WithContext(context.WithValue(ctx, requestcontext.RequestAllowedModelsContextKey{}, subset))
		c.Next()
	}
}
