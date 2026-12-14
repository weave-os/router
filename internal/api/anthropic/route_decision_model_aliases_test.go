package anthropic_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	anthropicapi "weave-os/router/internal/api/anthropic"
	"weave-os/router/internal/flags"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
)

var gatewayModelAliases = map[string]string{
	"claude-opus-5-5": "gateway-opus",
	"gpt-6-luna":      "openai-gpt-6-luna",
}

func serveAliasedCompactRoute(t *testing.T, decision router.Decision, routeModels string, aliases map[string]string, body string) (int, map[string]any) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(func(c *gin.Context) {
		overrides := flags.Overrides{Strings: map[flags.Key]string{flags.KeyRouteDecisionFormat: string(flags.RouteDecisionFormatCompact)}}
		if routeModels != "" {
			overrides.Strings[flags.KeyRouteDecisionModels] = routeModels
		}
		ctx := flags.WithOverrides(c.Request.Context(), overrides)
		ctx = requestcontext.WithRouteDecisionModelAliases(ctx, aliases)
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	})
	engine.POST("/v1/route", anthropicapi.RouteHandler(newTestService(&fakeRouter{decision: decision}, "", nil), nil, compactRouteModelName))
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/route", bytes.NewReader([]byte(body))))
	var got map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	return rec.Code, got
}

func TestRouteHandler_CompactReturnsTheInstallationsModelAlias(t *testing.T) {
	decision := router.Decision{Provider: providers.ProviderOpenAI, Model: "gpt-6-luna", Effort: "high"}

	status, got := serveAliasedCompactRoute(t, decision, "", gatewayModelAliases, compactRouteBody)

	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, "openai-gpt-6-luna", got["model"])
}

func TestRouteHandler_CompactModelAliasesReplaceTheConfiguredModels(t *testing.T) {
	status, got := serveAliasedCompactRoute(t, router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-sonnet-5-5"}, "claude-sonnet-5-5", gatewayModelAliases, compactRouteBody)

	require.Equal(t, http.StatusServiceUnavailable, status)
	errObj, ok := got["error"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "no_decision", errObj["code"])
}

func TestRouteHandler_CompactWithoutModelAliasesReturnsTheCatalogModel(t *testing.T) {
	status, got := serveAliasedCompactRoute(t, router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-opus-5-5", Effort: "xhigh"}, "", nil, compactRouteBody)

	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, map[string]any{"model": "claude-opus-5-5", "effort": "xhigh"}, got)
}

func TestRouteHandler_CompactMapsThinkingAndEffortWithTheCatalogModelsCapabilities(t *testing.T) {
	aliases := map[string]string{"claude-sonnet-5-5": "claude-opus-5-5", "claude-opus-5-5": "gateway-opus"}
	body := `{"model":"weave-auto","max_tokens":16,"thinking":{"type":"disabled"},"messages":[{"role":"user","content":"hi"}]}`

	status, got := serveAliasedCompactRoute(t, router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-sonnet-5-5", Effort: "max"}, "", aliases, body)

	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, map[string]any{"model": "claude-opus-5-5", "effort": "high", "thinking": map[string]any{"type": "between_tools"}}, got)
}
