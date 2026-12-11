package middleware

import (
	"context"
	"net/http"
	"strings"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/observability"
	"weave-os/router/internal/requestcontext"

	"github.com/gin-gonic/gin"
)

// ScopedAllowedModelsParser parses the request's effective allowed-model
// subset and intersects it with restrict (the delegated session token's
// signed allowed_models list). raw is the allowed-models header when the
// client sent one, otherwise the joined token models.
type ScopedAllowedModelsParser func(raw string, installationAllowed, restrict []string, routeDecisionAliases map[string]string, gatewayModelAliases map[string]map[string]string) (any, error)

// WithDelegatedSessionModelScope enforces a model-scoped delegated session
// token on POST /v1/responses: the resulting subset is the intersection of
// the token list, the installation allowlist, and any allowed-models header
// on the request. Deploy it after WithAuth (and after
// WithAllowedModelsOverride) on the responses route only; every other
// model-serving endpoint must use RejectDelegatedSessionModelScope instead.
func WithDelegatedSessionModelScope(parse ScopedAllowedModelsParser) gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx := c.Request.Context()
		session := auth.DelegatedSessionFrom(ctx)
		if session == nil || len(session.AllowedModels) == 0 {
			c.Next()
			return
		}
		installation := InstallationFrom(c)
		if installation == nil || parse == nil {
			observability.FromGin(c).Warn("Model-scoped delegated session rejected: scope cannot be resolved", "installation_id", installationIDOf(installation))
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "delegated_session_allowed_models_invalid"})
			return
		}
		raw := strings.TrimSpace(c.GetHeader(requestcontext.AllowedModelsHeader))
		if raw == "" {
			raw = strings.Join(session.AllowedModels, ",")
		}
		subset, err := parse(raw, installation.AllowedModels, session.AllowedModels, installation.RouteDecisionModelAliases, credentials.GatewayModelAliasMaps(credentials.ExternalKeysFromContext(ctx)))
		if err != nil {
			observability.FromGin(c).Warn("Model-scoped delegated session rejected", "installation_id", installation.ID, "err", err)
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "delegated_session_allowed_models_invalid", "message": err.Error()})
			return
		}
		c.Request = c.Request.WithContext(context.WithValue(ctx, requestcontext.RequestAllowedModelsContextKey{}, subset))
		c.Next()
	}
}

// RejectDelegatedSessionModelScope rejects model-scoped delegated session
// tokens on every model-serving endpoint except POST /v1/responses.
func RejectDelegatedSessionModelScope() gin.HandlerFunc {
	return func(c *gin.Context) {
		session := auth.DelegatedSessionFrom(c.Request.Context())
		if session == nil || len(session.AllowedModels) == 0 {
			c.Next()
			return
		}
		observability.FromGin(c).Warn("Model-scoped delegated session rejected on unsupported endpoint", "installation_id", installationIDOf(InstallationFrom(c)), "path", c.FullPath())
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "delegated_session_allowed_models_endpoint_not_supported"})
	}
}

func installationIDOf(installation *auth.Installation) string {
	if installation == nil {
		return ""
	}
	return installation.ID
}
