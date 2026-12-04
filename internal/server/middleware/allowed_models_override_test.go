package middleware_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/flags"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/server/middleware"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type stubAllowedModelsGate bool

func (g stubAllowedModelsGate) ResolveAllowedModelsHeader(ctx context.Context) bool {
	return flags.BoolOr(ctx, flags.KeyAllowedModelsHeader, bool(g))
}

func runAllowedModelsMiddleware(t *testing.T, installation *auth.Installation, header string) (int, proxy.RequestAllowedModels, bool) {
	t.Helper()
	return runAllowedModelsMiddlewareWithDefault(t, installation, header, false)
}

func runAllowedModelsMiddlewareWithDefault(t *testing.T, installation *auth.Installation, header string, deploymentDefault bool) (int, proxy.RequestAllowedModels, bool) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(func(c *gin.Context) {
		if installation != nil {
			c.Set("router_installation", installation)
			c.Request = c.Request.WithContext(flags.WithOverrides(c.Request.Context(), installation.FlagOverrides))
		}
		c.Next()
	})
	engine.Use(middleware.WithAllowedModelsOverride(stubAllowedModelsGate(deploymentDefault), func(raw string, installationAllowed []string, routeDecisionAliases map[string]string, gatewayModelAliases ...map[string]string) (any, error) {
		return proxy.ParseAllowedModelsHeader(raw, installationAllowed, routeDecisionAliases, gatewayModelAliases...)
	}, proxy.ResolveModelName))
	var observed proxy.RequestAllowedModels
	var ok bool
	engine.POST("/v1/messages", func(c *gin.Context) {
		observed, ok = c.Request.Context().Value(requestcontext.RequestAllowedModelsContextKey{}).(proxy.RequestAllowedModels)
		c.Status(http.StatusOK)
	})
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", nil)
	if header != "" {
		req.Header.Set(requestcontext.AllowedModelsHeader, header)
	}
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	return rec.Code, observed, ok
}

func TestAllowedModelsOverride_AbsentHeaderIsNoOp(t *testing.T) {
	status, _, ok := runAllowedModelsMiddleware(t, &auth.Installation{}, "")
	require.Equal(t, http.StatusOK, status)
	assert.False(t, ok)
}

func TestAllowedModelsOverride_UnauthorizedIsForbidden(t *testing.T) {
	status, _, ok := runAllowedModelsMiddleware(t, &auth.Installation{}, "gpt-5-6-sol")
	assert.Equal(t, http.StatusForbidden, status)
	assert.False(t, ok)
}

func TestAllowedModelsOverride_PolicyHeadersAuthorize(t *testing.T) {
	status, got, ok := runAllowedModelsMiddleware(t, &auth.Installation{PolicyHeaderOverridesEnabled: true}, "gpt-5-6-sol,gpt-5-6-terra")
	require.Equal(t, http.StatusOK, status)
	require.True(t, ok)
	assert.Equal(t, []string{"gpt-5.6-sol", "gpt-5.6-terra"}, got.Effective)
}

func TestAllowedModelsOverride_OrgFlagAuthorizes(t *testing.T) {
	installation := &auth.Installation{FlagOverrides: flags.Overrides{Bools: map[flags.Key]bool{flags.KeyAllowedModelsHeader: true}}}
	status, got, ok := runAllowedModelsMiddleware(t, installation, "gpt-5-6-sol")
	require.Equal(t, http.StatusOK, status)
	require.True(t, ok)
	assert.Equal(t, []string{"gpt-5.6-sol"}, got.Effective)
}

func TestAllowedModelsOverride_IntersectsInstallationAllowlist(t *testing.T) {
	installation := &auth.Installation{PolicyHeaderOverridesEnabled: true, AllowedModels: []string{"gpt-5.6-sol"}}
	status, got, ok := runAllowedModelsMiddleware(t, installation, "gpt-5-6-sol,gpt-5-6-terra")
	require.Equal(t, http.StatusOK, status)
	require.True(t, ok)
	assert.Equal(t, []string{"gpt-5.6-sol", "gpt-5.6-terra"}, got.Requested)
	assert.Equal(t, []string{"gpt-5.6-sol"}, got.Effective)
}

func TestAllowedModelsOverride_EmptyIntersectionIsBadRequest(t *testing.T) {
	installation := &auth.Installation{PolicyHeaderOverridesEnabled: true, AllowedModels: []string{"gpt-5.6-sol"}}
	status, _, ok := runAllowedModelsMiddleware(t, installation, "gpt-5-6-terra")
	assert.Equal(t, http.StatusBadRequest, status)
	assert.False(t, ok)
}

func TestAllowedModelsOverride_UnknownModelIsBadRequest(t *testing.T) {
	status, _, ok := runAllowedModelsMiddleware(t, &auth.Installation{PolicyHeaderOverridesEnabled: true}, "gpt-5-6-sol,nope")
	assert.Equal(t, http.StatusBadRequest, status)
	assert.False(t, ok)
}

func TestAllowedModelsOverride_TranslatesRouteDecisionAliases(t *testing.T) {
	installation := &auth.Installation{
		PolicyHeaderOverridesEnabled: true,
		AllowedModels:                []string{"gpt-5.6-sol", "gpt-5.6-terra"},
		RouteDecisionModelAliases:    map[string]string{"gpt-5.6-sol": "gateway-sol", "gpt-5.6-terra": "gateway-terra"},
	}
	status, got, ok := runAllowedModelsMiddleware(t, installation, "gateway-sol,gateway-terra")
	require.Equal(t, http.StatusOK, status)
	require.True(t, ok)
	assert.Equal(t, []string{"gpt-5.6-sol", "gpt-5.6-terra"}, got.Effective)
}

func TestAllowedModelsOverride_DeploymentDefaultAuthorizes(t *testing.T) {
	status, got, ok := runAllowedModelsMiddlewareWithDefault(t, &auth.Installation{}, "gpt-5-6-sol", true)
	require.Equal(t, http.StatusOK, status)
	require.True(t, ok)
	assert.Equal(t, []string{"gpt-5.6-sol"}, got.Effective)
}

func TestAllowedModelsOverride_OrgOverrideCanDisableDeploymentDefault(t *testing.T) {
	installation := &auth.Installation{FlagOverrides: flags.Overrides{Bools: map[flags.Key]bool{flags.KeyAllowedModelsHeader: false}}}
	status, _, ok := runAllowedModelsMiddlewareWithDefault(t, installation, "gpt-5-6-sol", true)
	assert.Equal(t, http.StatusForbidden, status)
	assert.False(t, ok)
}
