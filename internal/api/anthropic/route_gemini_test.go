package anthropic_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	anthropicapi "weave-os/router/internal/api/anthropic"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/flags"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
)

type capturingGeminiRouter struct {
	endpoint router.TranslationEndpoint
	body     string
	result   router.RouteResult
	err      error
	calls    int
}

func (c *capturingGeminiRouter) RouteGeminiRequest(_ context.Context, endpoint router.TranslationEndpoint, body []byte, _ http.Header) (router.RouteResult, error) {
	c.calls++
	c.endpoint, c.body = endpoint, string(body)
	return c.result, c.err
}

func geminiModelRouteResult(model, effort string) router.RouteResult {
	return router.RouteResult{
		Decision:       router.Decision{Provider: providers.ProviderGoogle, Model: model, Effort: effort},
		UsageToken:     "route-token",
		DecisionModels: []string{model},
	}
}

func serveGeminiRouteInFormat(t *testing.T, format flags.RouteDecisionFormat, svc *capturingGeminiRouter, body string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(func(c *gin.Context) {
		overrides := flags.Overrides{Strings: map[flags.Key]string{flags.KeyRouteDecisionFormat: string(format)}}
		c.Request = c.Request.WithContext(flags.WithOverrides(c.Request.Context(), overrides))
		c.Next()
	})
	engine.POST("/v1/route/gemini", anthropicapi.GeminiRouteHandler(svc, nil, compactRouteModelName))
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/route/gemini", bytes.NewReader([]byte(body))))
	var got map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got), rec.Body.String())
	return rec, got
}

func serveGeminiRoute(t *testing.T, svc *capturingGeminiRouter, body string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	return serveGeminiRouteInFormat(t, flags.RouteDecisionFormatCompact, svc, body)
}

func TestGeminiRouteHandler_CompactReturnsTheDecision(t *testing.T) {
	svc := &capturingGeminiRouter{result: geminiModelRouteResult("gemini-3-pro-preview", "")}
	body := `{"model":"weave-auto","contents":[{"role":"user","parts":[{"text":"hi"}]}]}`

	rec, got := serveGeminiRoute(t, svc, body)

	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, map[string]any{"model": "gemini-3-pro-preview"}, got)
	assert.Equal(t, "route-token", rec.Header().Get(anthropicapi.HeaderRouteToken))
	assert.Equal(t, router.EndpointGeminiGenerate, svc.endpoint)
	assert.JSONEq(t, body, svc.body)
}

func TestGeminiRouteHandler_ThinkingBudgetZeroDisablesThinking(t *testing.T) {
	result := router.RouteResult{Decision: router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-haiku-5-5", Effort: "high"}, DecisionModels: []string{"claude-haiku-5-5"}}

	withOff, offDecision := serveGeminiRoute(t, &capturingGeminiRouter{result: result},
		`{"model":"weave-auto","generationConfig":{"thinkingConfig":{"thinkingBudget":0}},"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`)
	_, onDecision := serveGeminiRoute(t, &capturingGeminiRouter{result: result},
		`{"model":"weave-auto","contents":[{"role":"user","parts":[{"text":"hi"}]}]}`)

	require.Equal(t, http.StatusOK, withOff.Code)
	assert.Equal(t, map[string]any{"model": "claude-haiku-5-5", "effort": "high", "thinking": map[string]any{"type": "disabled"}}, offDecision)
	assert.Equal(t, map[string]any{"model": "claude-haiku-5-5", "effort": "high"}, onDecision)
}

func TestGeminiRouteHandler_RejectsRequestsWithoutARoutingInput(t *testing.T) {
	for _, tc := range []struct {
		name   string
		body   string
		status int
		code   string
	}{
		{"without contents", `{"model":"weave-auto","contents":[]}`, http.StatusBadRequest, "invalid_request"},
		{"without model", `{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`, http.StatusBadRequest, "invalid_request"},
		{"concrete model", `{"model":"gemini-3-pro-preview","contents":[{"role":"user","parts":[{"text":"hi"}]}]}`, http.StatusForbidden, "routing_model_not_permitted"},
	} {
		svc := &capturingGeminiRouter{}

		rec, got := serveGeminiRoute(t, svc, tc.body)

		require.Equal(t, tc.status, rec.Code, tc.name)
		assert.Equal(t, tc.code, routeErrorCode(t, got), tc.name)
		assert.Zero(t, svc.calls, tc.name)
	}
}

func TestGeminiRouteHandler_InvalidRouteInputIsAnInvalidRequest(t *testing.T) {
	svc := &capturingGeminiRouter{err: fmt.Errorf("%w: no readable conversation", router.ErrRouteInputInvalid)}

	rec, got := serveGeminiRoute(t, svc, `{"model":"weave-auto","contents":[{"role":"user","parts":[{"text":"hi"}]}]}`)

	require.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Equal(t, "invalid_request", routeErrorCode(t, got))
}

func TestGeminiRouteHandler_FullFormatUsesTheGeminiErrorEnvelope(t *testing.T) {
	for _, tc := range []struct {
		name   string
		body   string
		err    error
		status int
		want   string
	}{
		{"without contents", `{"model":"weave-auto"}`, nil, http.StatusBadRequest,
			`{"error":{"code":400,"message":"Request body must include at least one content.","status":"INVALID_ARGUMENT"}}`},
		{"routing failure", `{"model":"weave-auto","contents":[{"role":"user","parts":[{"text":"hi"}]}]}`, errors.New("no candidates"), http.StatusBadGateway,
			`{"error":{"code":502,"message":"Routing failed.","status":"UPSTREAM_ERROR"}}`},
	} {
		svc := &capturingGeminiRouter{err: tc.err}

		rec, _ := serveGeminiRouteInFormat(t, flags.RouteDecisionFormatFull, svc, tc.body)

		require.Equal(t, tc.status, rec.Code, tc.name)
		assert.JSONEq(t, tc.want, rec.Body.String(), tc.name)
	}
}

func TestGeminiRouteHandler_FullFormatWeaveCreditsDisabledUsesAGeminiStatus(t *testing.T) {
	svc := &capturingGeminiRouter{err: credentials.ErrWeaveCreditsDisabled}

	rec, got := serveGeminiRouteInFormat(t, flags.RouteDecisionFormatFull, svc,
		`{"model":"weave-auto","contents":[{"role":"user","parts":[{"text":"hi"}]}]}`)

	require.Equal(t, http.StatusPaymentRequired, rec.Code)
	assert.Equal(t, "false", rec.Header().Get("x-should-retry"))
	errObj, ok := got["error"].(map[string]any)
	require.True(t, ok, got)
	assert.Equal(t, "FAILED_PRECONDITION", errObj["status"])
	assert.EqualValues(t, http.StatusPaymentRequired, errObj["code"])
}

func TestGeminiRouteHandler_UnavailableProviderReturnsRetryableServiceUnavailable(t *testing.T) {
	svc := &capturingGeminiRouter{err: fmt.Errorf("%w: target family %q", router.ErrTranslationProviderUnavailable, "gemini")}
	body := `{"model":"weave-auto","contents":[{"role":"user","parts":[{"text":"hi"}]}]}`

	for _, format := range []flags.RouteDecisionFormat{flags.RouteDecisionFormatFull, flags.RouteDecisionFormatCompact} {
		rec, got := serveGeminiRouteInFormat(t, format, svc, body)

		require.Equal(t, http.StatusServiceUnavailable, rec.Code, format)
		assert.Equal(t, "1", rec.Header().Get("Retry-After"), format)
		errObj, ok := got["error"].(map[string]any)
		require.True(t, ok, got)
		assert.Equal(t, "No compatible provider is currently available for this request.", errObj["message"], format)
	}
}

func TestGeminiRouteHandler_ThinkingLevelDisabledValuesMatchServing(t *testing.T) {
	result := router.RouteResult{Decision: router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-haiku-5-5", Effort: "high"}, DecisionModels: []string{"claude-haiku-5-5"}}

	for _, level := range []string{`"disabled"`, `"disabled "`, `" DISABLED "`, `null`} {
		body := `{"model":"weave-auto","generationConfig":{"thinkingConfig":{"thinkingLevel":` + level + `}},"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`
		_, got := serveGeminiRoute(t, &capturingGeminiRouter{result: result}, body)
		thinking, ok := got["thinking"].(map[string]any)
		require.True(t, ok, "level %s: %v", level, got)
		assert.Equal(t, "disabled", thinking["type"], "level %s", level)
	}
}
