package middleware_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/server/middleware"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAllowedModelsOverride_AcceptsTheGatewayKeysNameThatCompactRouteReturns(t *testing.T) {
	gin.SetMode(gin.TestMode)
	installation := &auth.Installation{PolicyHeaderOverridesEnabled: true}
	keys := []*auth.ExternalAPIKey{{Provider: providers.ProviderOpenAIGateway, Plaintext: []byte("k"), ModelAliases: map[string]string{"gpt-5.6-sol": "gateway-sol"}}}
	engine := gin.New()
	engine.Use(func(c *gin.Context) {
		c.Set("router_installation", installation)
		c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), credentials.ExternalAPIKeysContextKey{}, keys))
		c.Next()
	})
	engine.Use(middleware.WithAllowedModelsOverride(stubAllowedModelsGate(false), func(raw string, installationAllowed []string, routeDecisionAliases map[string]string, gatewayModelAliases ...map[string]string) (any, error) {
		return proxy.ParseAllowedModelsHeader(raw, installationAllowed, routeDecisionAliases, gatewayModelAliases...)
	}, proxy.ResolveModelName))
	var observed proxy.RequestAllowedModels
	engine.POST("/v1/route", func(c *gin.Context) {
		observed, _ = c.Request.Context().Value(requestcontext.RequestAllowedModelsContextKey{}).(proxy.RequestAllowedModels)
		c.Status(http.StatusOK)
	})
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/route", nil)
	req.Header.Set(requestcontext.AllowedModelsHeader, "gateway-sol")
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, []string{"gpt-5.6-sol"}, observed.Effective)
}
