package anthropic_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	anthropicapi "weave-os/router/internal/api/anthropic"
	"weave-os/router/internal/auth"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/flags"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/refusal"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/subscriptions/entitlement"
)

const compactRouteBody = `{"model":"weave-auto","messages":[{"role":"user","content":"hi"}],"max_tokens":4096}`

func compactRouteEngine(fake *fakeRouter, routeModels string) *gin.Engine {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(func(c *gin.Context) {
		overrides := flags.Overrides{Strings: map[flags.Key]string{flags.KeyRouteDecisionFormat: string(flags.RouteDecisionFormatCompact)}}
		if routeModels != "" {
			overrides.Strings[flags.KeyRouteDecisionModels] = routeModels
		}
		c.Request = c.Request.WithContext(flags.WithOverrides(c.Request.Context(), overrides))
		c.Next()
	})
	engine.POST("/v1/route", anthropicapi.RouteHandler(newTestService(fake, "", nil), nil, compactRouteModelName))
	return engine
}

func serveCompactRoute(t *testing.T, fake *fakeRouter, body string) (int, map[string]any) {
	t.Helper()
	return serveCompactRouteForModels(t, fake, "", body)
}

func serveCompactRouteForModels(t *testing.T, fake *fakeRouter, routeModels, body string) (int, map[string]any) {
	t.Helper()
	rec := httptest.NewRecorder()
	compactRouteEngine(fake, routeModels).ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/route", bytes.NewReader([]byte(body))))
	var got map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	return rec.Code, got
}

func TestRouteHandler_CompactReturnsOnlyTheDecision(t *testing.T) {
	decision := router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-opus-5-5", Effort: "xhigh", Reason: "hard_task"}

	status, got := serveCompactRoute(t, &fakeRouter{decision: decision}, compactRouteBody)

	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, map[string]any{"model": "claude-opus-5-5", "effort": "xhigh"}, got)
}

func TestRouteHandler_CompactOmitsEmptyEffort(t *testing.T) {
	decision := router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-sonnet-5-5"}

	status, got := serveCompactRoute(t, &fakeRouter{decision: decision}, compactRouteBody)

	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, map[string]any{"model": "claude-sonnet-5-5"}, got)
}

func TestRouteHandler_CompactMatchesDisabledThinkingExactly(t *testing.T) {
	decision := router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-sonnet-5-5", Effort: "high"}
	body := `{"model":"weave-auto","max_tokens":16,"thinking":{"type":"Disabled"},"messages":[{"role":"user","content":"hi"}]}`

	status, got := serveCompactRoute(t, &fakeRouter{decision: decision}, body)

	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, map[string]any{"model": "claude-sonnet-5-5", "effort": "high"}, got)
}

func TestRouteHandler_CompactMapsThinkingOffToTheModelsMode(t *testing.T) {
	decision := router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-sonnet-5-5", Effort: "max"}
	body := `{"model":"weave-auto","max_tokens":16,"thinking":{"type":"disabled"},"messages":[{"role":"user","content":"hi"}]}`

	status, got := serveCompactRoute(t, &fakeRouter{decision: decision}, body)

	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, map[string]any{"model": "claude-sonnet-5-5", "effort": "high", "thinking": map[string]any{"type": "between_tools"}}, got)
}

func TestRouteHandler_CompactRefusesModelsOutsideTheContract(t *testing.T) {
	for _, decision := range []router.Decision{
		{Provider: providers.ProviderOpenAI, Model: "gpt-5", Effort: "high"},
		{Provider: providers.ProviderAnthropic, Model: "claude-opus-4-8", Effort: "high"},
	} {
		status, got := serveCompactRouteForModels(t, &fakeRouter{decision: decision}, "claude-opus-5-5,claude-sonnet-5-5,claude-haiku-5-5", compactRouteBody)

		require.Equal(t, http.StatusServiceUnavailable, status, decision.Model)
		errObj, ok := got["error"].(map[string]any)
		require.True(t, ok, decision.Model)
		assert.Equal(t, "no_decision", errObj["code"], decision.Model)
	}
}

func TestRouteHandler_CompactReturnsEachContractModel(t *testing.T) {
	for _, model := range []string{"claude-opus-5-5", "claude-sonnet-5-5", "claude-haiku-5-5"} {
		status, got := serveCompactRoute(t, &fakeRouter{decision: router.Decision{Provider: providers.ProviderAnthropic, Model: model}}, compactRouteBody)

		require.Equal(t, http.StatusOK, status, model)
		assert.Equal(t, model, got["model"])
	}
}

func TestRouteHandler_CompactReturnsTheOrganizationsConfiguredModels(t *testing.T) {
	cases := []struct {
		decision router.Decision
		want     map[string]any
	}{
		{router.Decision{Provider: providers.ProviderOpenAI, Model: "gpt-5", Effort: "minimal"}, map[string]any{"model": "gpt-5", "effort": "low"}},
		{router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-opus-5-5", Effort: "xhigh"}, map[string]any{"model": "claude-opus-5-5", "effort": "xhigh"}},
	}
	for _, tc := range cases {
		status, got := serveCompactRouteForModels(t, &fakeRouter{decision: tc.decision}, "claude-opus-5-5,gpt-5", compactRouteBody)

		require.Equal(t, http.StatusOK, status, tc.decision.Effort)
		assert.Equal(t, tc.want, got, tc.decision.Effort)
	}
}

func TestRouteHandler_CompactRefusesModelsOutsideTheConfiguredModels(t *testing.T) {
	status, got := serveCompactRouteForModels(t, &fakeRouter{decision: router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-sonnet-5-5"}}, "claude-opus-5-5,gpt-5", compactRouteBody)

	require.Equal(t, http.StatusServiceUnavailable, status)
	errObj, ok := got["error"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "no_decision", errObj["code"])
}

func TestRouteHandler_FullIsTheDefault(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	decision := router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-opus-5-5", Effort: "high", Reason: "hard_task"}
	engine.POST("/v1/route", anthropicapi.RouteHandler(newTestService(&fakeRouter{decision: decision}, "", nil), nil, compactRouteModelName))
	rec := httptest.NewRecorder()

	engine.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/route", bytes.NewReader([]byte(validAnthropicBody))))

	require.Equal(t, http.StatusOK, rec.Code)
	assert.JSONEq(t, `{"model":"claude-opus-5-5","effort":"high","provider":"anthropic","reason":"hard_task"}`, rec.Body.String())
}

func TestRouteHandler_CompactRoutingFailureIsNoDecision(t *testing.T) {
	status, got := serveCompactRoute(t, &fakeRouter{err: errors.New("scorer exploded")}, compactRouteBody)

	require.Equal(t, http.StatusServiceUnavailable, status)
	assert.Equal(t, map[string]any{"error": map[string]any{"code": "no_decision", "message": "Routing failed."}}, got)
}

func TestRouteHandler_CompactWeaveCreditsDisabledIsRefusal(t *testing.T) {
	status, got := serveCompactRoute(t, &fakeRouter{err: credentials.ErrWeaveCreditsDisabled}, compactRouteBody)

	require.Equal(t, http.StatusPaymentRequired, status)
	errObj, ok := got["error"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "weave_credits_disabled", errObj["code"])
	assert.Equal(t, refusal.WeaveCreditsDisabled.Contract().Message, errObj["message"])
	assert.NotContains(t, errObj["message"], "X-Weave-User-Email")
}

func TestRouteHandler_CompactWeaveCreditsDisabledUnresolvedSubscriberNamesHeader(t *testing.T) {
	for _, tc := range []struct {
		plan     entitlement.Plan
		wantPlan string
	}{
		{plan: entitlement.PlanMax, wantPlan: "Max"},
		{plan: entitlement.PlanBoost, wantPlan: "Boost"},
	} {
		t.Run(tc.wantPlan, func(t *testing.T) {
			status, got := serveCompactRoute(t, &fakeRouter{err: &credentials.UnresolvedCallerWeaveCreditsError{Plan: tc.plan}}, compactRouteBody)

			require.Equal(t, http.StatusPaymentRequired, status)
			errObj, ok := got["error"].(map[string]any)
			require.True(t, ok)
			assert.Equal(t, "weave_credits_disabled", errObj["code"])
			msg, _ := errObj["message"].(string)
			assert.Contains(t, msg, "X-Weave-User-Email")
			assert.Contains(t, msg, "personal router key")
			assert.Contains(t, msg, tc.wantPlan)
		})
	}
}

func TestRouteHandler_CompactInvalidKnobsIsInvalidRequest(t *testing.T) {
	status, got := serveCompactRoute(t, &fakeRouter{err: router.ErrInvalidRoutingKnobs}, compactRouteBody)

	require.Equal(t, http.StatusBadRequest, status)
	errObj, ok := got["error"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "invalid_request", errObj["code"])
}

func TestRouteHandler_CompactRejectsRequestsWithoutARoutingDecisionInput(t *testing.T) {
	cases := []struct {
		name   string
		body   string
		status int
		code   string
	}{
		{"missing model", `{"max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`, http.StatusBadRequest, "invalid_request"},
		{"empty model", `{"model":"","max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`, http.StatusBadRequest, "invalid_request"},
		{"missing messages", `{"model":"weave-auto","max_tokens":16}`, http.StatusBadRequest, "invalid_request"},
		{"empty messages", `{"model":"weave-auto","max_tokens":16,"messages":[]}`, http.StatusBadRequest, "invalid_request"},
		{"messages object", `{"model":"weave-auto","max_tokens":16,"messages":{"0":null}}`, http.StatusBadRequest, "invalid_request"},
		{"trailing garbage", `{"model":"claude-sonnet-5-5","max_tokens":16,"messages":[{"role":"user","content":"hi"}]}garbage`, http.StatusBadRequest, "invalid_request"},
		{"concrete contract model", `{"model":"claude-sonnet-5-5","max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`, http.StatusForbidden, "routing_model_not_permitted"},
		{"other provider model", `{"model":"gpt-6-luna","max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`, http.StatusForbidden, "routing_model_not_permitted"},
	}
	for _, tc := range cases {
		fake := &fakeRouter{decision: router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-haiku-5-5"}}

		status, got := serveCompactRoute(t, fake, tc.body)

		require.Equal(t, tc.status, status, tc.name)
		errObj, ok := got["error"].(map[string]any)
		require.True(t, ok, tc.name)
		assert.Equal(t, tc.code, errObj["code"], tc.name)
		assert.Nil(t, fake.got, tc.name)
	}
}

func TestRouteHandler_CompactAcceptsEachRoutingModel(t *testing.T) {
	for _, model := range []string{"auto", "weave-auto", "weave-auto-efficient", "weave-auto-beta"} {
		body := `{"model":"` + model + `","max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`

		status, got := serveCompactRoute(t, &fakeRouter{decision: router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-haiku-5-5"}}, body)

		require.Equal(t, http.StatusOK, status, model)
		assert.Equal(t, "claude-haiku-5-5", got["model"], model)
	}
}

func TestRouteHandler_FullStillRoutesConcreteModels(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.POST("/v1/route", anthropicapi.RouteHandler(newTestService(&fakeRouter{decision: router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-opus-5-5"}}, "", nil), nil, compactRouteModelName))
	rec := httptest.NewRecorder()

	engine.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/route", bytes.NewReader([]byte(validAnthropicBody))))

	require.Equal(t, http.StatusOK, rec.Code)
}

type capturingAnthropicRouter struct {
	userID      string
	callerEmail string
	result      router.RouteResult
}

func (c *capturingAnthropicRouter) RouteAnthropicRequest(ctx context.Context, _ []byte, _ http.Header) (router.RouteResult, error) {
	c.userID = auth.UserIDFrom(ctx)
	c.callerEmail = requestcontext.CallerFrom(ctx).Email
	return c.result, nil
}

func TestRouteHandler_ResolvesRouterUserForTelemetry(t *testing.T) {
	users := &countingUserRepository{}
	authSvc := auth.NewService(nil, nil, nil, users, nil, nil, nil)
	capture := &capturingAnthropicRouter{result: router.RouteResult{Decision: router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-sonnet-5-5"}, DecisionModels: []string{"claude-sonnet-5-5"}}}

	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(func(c *gin.Context) {
		c.Set("router_installation", &auth.Installation{ID: uuid.NewString()})
		c.Set("router_api_key", &auth.APIKey{ID: "key-1"})
		c.Request = c.Request.WithContext(flags.WithOverrides(c.Request.Context(), flags.Overrides{Strings: map[flags.Key]string{flags.KeyRouteDecisionFormat: string(flags.RouteDecisionFormatCompact)}}))
		c.Next()
	})
	engine.POST("/v1/route", anthropicapi.RouteHandler(capture, authSvc, compactRouteModelName))

	body := `{"model":"weave-auto","messages":[{"role":"user","content":"hi"}],"metadata":{"user_id":"{\"email\":\"engineer@example.com\"}"}}`
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/route", bytes.NewReader([]byte(body))))

	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, 1, users.upserts)
	assert.Equal(t, "unexpected", capture.userID)
	assert.Equal(t, "engineer@example.com", capture.callerEmail)
}

func TestRouteHandler_UpstreamGatewayStripsEndUserMetadata(t *testing.T) {
	users := &countingUserRepository{}
	authSvc := auth.NewService(nil, nil, nil, users, nil, nil, nil)
	capture := &capturingAnthropicRouter{result: router.RouteResult{Decision: router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-sonnet-5-5"}, DecisionModels: []string{"claude-sonnet-5-5"}}}

	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(func(c *gin.Context) {
		ctx := requestcontext.WithUpstreamGateway(c.Request.Context(), requestcontext.UpstreamGatewaySession{Asserted: "gw-session"}, nil)
		ctx = flags.WithOverrides(ctx, flags.Overrides{Strings: map[flags.Key]string{flags.KeyRouteDecisionFormat: string(flags.RouteDecisionFormatCompact)}})
		c.Set("router_installation", &auth.Installation{ID: uuid.NewString()})
		c.Set("router_api_key", &auth.APIKey{ID: "key-1"})
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	})
	engine.POST("/v1/route", anthropicapi.RouteHandler(capture, authSvc, compactRouteModelName))

	body := `{"model":"weave-auto","messages":[{"role":"user","content":"hi"}],"metadata":{"user_id":"{\"email\":\"victim@example.com\"}"}}`
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/route", bytes.NewReader([]byte(body))))

	require.Equal(t, http.StatusOK, rec.Code)
	assert.Empty(t, capture.callerEmail)
}
