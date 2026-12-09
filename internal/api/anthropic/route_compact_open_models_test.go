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
	"weave-os/router/internal/router"
)

const thinkingOffMaxEffortBody = `{"model":"weave-auto","max_tokens":16,"thinking":{"type":"disabled"},"output_config":{"effort":"max"},"messages":[{"role":"user","content":"hi"}]}`

func openModelDecision(model, effort string) router.Decision {
	return router.Decision{Provider: providers.ProviderDeepInfra, Model: model, Effort: effort}
}

func serveCompactRouteResult(t *testing.T, result router.RouteResult) (int, map[string]any) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(func(c *gin.Context) {
		c.Request = c.Request.WithContext(flags.WithOverrides(c.Request.Context(), flags.Overrides{Strings: map[flags.Key]string{flags.KeyRouteDecisionFormat: string(flags.RouteDecisionFormatCompact)}}))
		c.Next()
	})
	engine.POST("/v1/route", anthropicapi.RouteHandler(&capturingAnthropicRouter{result: result}, nil, compactRouteModelName))
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/route", bytes.NewReader([]byte(compactRouteBody))))
	var got map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	return rec.Code, got
}

func TestRouteHandler_CompactAllRosterArmsReturnsAnOpenModelWithoutAnthropicFields(t *testing.T) {
	status, got := serveCompactRouteForModels(t, &fakeRouter{decision: openModelDecision("z-ai/glm-5.3-flash", "high")}, flags.RouteDecisionModelsAllRosterArms, thinkingOffMaxEffortBody)

	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, map[string]any{"model": "z-ai/glm-5.3-flash"}, got)
}

func TestRouteHandler_CompactOpenModelWithReasoningLevelsKeepsItsEffortWithoutThinking(t *testing.T) {
	status, got := serveCompactRouteForModels(t, &fakeRouter{decision: openModelDecision("minimax/minimax-m3.1-flash", "xhigh")}, flags.RouteDecisionModelsAllRosterArms, thinkingOffMaxEffortBody)

	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, map[string]any{"model": "minimax/minimax-m3.1-flash", "effort": "xhigh"}, got)
}

func TestRouteHandler_CompactReportsAnEffortQualifiedArmAsItsBaseModelAndEffort(t *testing.T) {
	status, got := serveCompactRouteResult(t, router.RouteResult{Decision: openModelDecision("minimax/minimax-m3.1-flash:low", ""), DecisionModels: []string{"minimax/minimax-m3.1-flash"}})

	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, map[string]any{"model": "minimax/minimax-m3.1-flash", "effort": "low"}, got)
}

func TestRouteHandler_CompactEffortQualifiedArmWithoutReasoningLevelsDropsTheEffort(t *testing.T) {
	status, got := serveCompactRouteResult(t, router.RouteResult{Decision: openModelDecision("z-ai/glm-5.3-flash:max", ""), DecisionModels: []string{"z-ai/glm-5.3-flash"}})

	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, map[string]any{"model": "z-ai/glm-5.3-flash"}, got)
}

func TestRouteHandler_CompactExplicitOpenModelListRefusesOtherOpenModels(t *testing.T) {
	status, got := serveCompactRouteForModels(t, &fakeRouter{decision: openModelDecision("moonshotai/kimi-k3.1", "")}, "z-ai/glm-5.3-flash", compactRouteBody)

	require.Equal(t, http.StatusServiceUnavailable, status)
	errObj, ok := got["error"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "no_decision", errObj["code"])
}

func TestRouteHandler_CompactWithoutAnOverrideRefusesOpenModels(t *testing.T) {
	status, got := serveCompactRouteForModels(t, &fakeRouter{decision: openModelDecision("z-ai/glm-5.3-flash", "")}, "", compactRouteBody)

	require.Equal(t, http.StatusServiceUnavailable, status)
	errObj, ok := got["error"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "no_decision", errObj["code"])
}

func TestRouteHandler_CompactReturnsTheInstallationsAliasForAnOpenModel(t *testing.T) {
	aliases := map[string]string{"z-ai/glm-5.3-flash": "gateway-glm-flash", "claude-sonnet-5-5": "gateway-sonnet"}

	status, got := serveAliasedCompactRoute(t, openModelDecision("z-ai/glm-5.3-flash", "high"), "", aliases, compactRouteBody)

	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, map[string]any{"model": "gateway-glm-flash"}, got)
}
