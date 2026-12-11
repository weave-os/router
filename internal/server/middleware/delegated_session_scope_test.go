package middleware_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/server/middleware"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func scopedParser(raw string, installationAllowed, restrict []string, routeDecisionAliases map[string]string, gatewayModelAliases map[string]map[string]string) (any, error) {
	return proxy.ParseScopedAllowedModelsHeader(raw, installationAllowed, restrict, routeDecisionAliases, gatewayModelAliases)
}

func runDelegatedScope(t *testing.T, mw gin.HandlerFunc, installation *auth.Installation, session *auth.DelegatedSession, header string) (int, proxy.RequestAllowedModels, bool) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(func(c *gin.Context) {
		if installation != nil {
			c.Set("router_installation", installation)
		}
		ctx := c.Request.Context()
		if session != nil {
			ctx = auth.WithDelegatedSession(ctx, session)
		}
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	})
	engine.Use(mw)
	var observed proxy.RequestAllowedModels
	var ok bool
	engine.POST("/v1/responses", func(c *gin.Context) {
		observed, ok = c.Request.Context().Value(requestcontext.RequestAllowedModelsContextKey{}).(proxy.RequestAllowedModels)
		c.Status(http.StatusOK)
	})
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/responses", nil)
	if header != "" {
		req.Header.Set(requestcontext.AllowedModelsHeader, header)
	}
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	return rec.Code, observed, ok
}

func scopedSession(models ...string) *auth.DelegatedSession {
	return &auth.DelegatedSession{IssuerKeyID: "issuer-1", SessionID: "session-1", AllowedModels: models}
}

func TestDelegatedSessionModelScope_NoScopeIsNoOp(t *testing.T) {
	status, _, ok := runDelegatedScope(t, middleware.WithDelegatedSessionModelScope(scopedParser), &auth.Installation{}, &auth.DelegatedSession{IssuerKeyID: "issuer-1", SessionID: "session-1"}, "")
	require.Equal(t, http.StatusOK, status)
	assert.False(t, ok)
}

func TestDelegatedSessionModelScope_InjectsTokenSubset(t *testing.T) {
	status, got, ok := runDelegatedScope(t, middleware.WithDelegatedSessionModelScope(scopedParser),
		&auth.Installation{AllowedModels: []string{"gpt-5.6-sol"}},
		scopedSession("gpt-5.6-sol", "gpt-6.1-terra"), "")
	require.Equal(t, http.StatusOK, status)
	require.True(t, ok)
	assert.Equal(t, []string{"gpt-5.6-sol"}, got.Effective)
	assert.Equal(t, []string{"gpt-5.6-sol", "gpt-6.1-terra"}, got.Caller)
}

func TestDelegatedSessionModelScope_HeaderNarrowsFurther(t *testing.T) {
	status, got, ok := runDelegatedScope(t, middleware.WithDelegatedSessionModelScope(scopedParser),
		&auth.Installation{},
		scopedSession("gpt-5.6-sol", "gpt-6.1-terra"), "terra")
	require.Equal(t, http.StatusOK, status)
	require.True(t, ok)
	assert.Equal(t, []string{"gpt-6.1-terra"}, got.Effective)
	assert.Equal(t, []string{"gpt-6.1-terra"}, got.Caller)
}

func TestDelegatedSessionModelScope_EmptyIntersectionIsForbidden(t *testing.T) {
	status, _, ok := runDelegatedScope(t, middleware.WithDelegatedSessionModelScope(scopedParser),
		&auth.Installation{AllowedModels: []string{"claude-opus-5"}},
		scopedSession("gpt-5.6-sol"), "")
	assert.Equal(t, http.StatusForbidden, status)
	assert.False(t, ok)
}

func TestDelegatedSessionModelScope_ParserErrorIsForbidden(t *testing.T) {
	failing := func(raw string, installationAllowed, restrict []string, routeDecisionAliases map[string]string, gatewayModelAliases map[string]map[string]string) (any, error) {
		return nil, errors.New("boom")
	}
	status, _, ok := runDelegatedScope(t, middleware.WithDelegatedSessionModelScope(failing),
		&auth.Installation{}, scopedSession("gpt-5.6-sol"), "")
	assert.Equal(t, http.StatusForbidden, status)
	assert.False(t, ok)
}

func TestRejectDelegatedSessionModelScope_RejectsScopedToken(t *testing.T) {
	status, _, ok := runDelegatedScope(t, middleware.RejectDelegatedSessionModelScope(),
		&auth.Installation{}, scopedSession("gpt-5.6-sol"), "")
	assert.Equal(t, http.StatusForbidden, status)
	assert.False(t, ok)
}

func TestRejectDelegatedSessionModelScope_UnscopedTokenPasses(t *testing.T) {
	status, _, ok := runDelegatedScope(t, middleware.RejectDelegatedSessionModelScope(),
		&auth.Installation{}, &auth.DelegatedSession{IssuerKeyID: "issuer-1", SessionID: "session-1"}, "")
	require.Equal(t, http.StatusOK, status)
	assert.False(t, ok)
}
