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

type capturingOpenAIRouter struct {
	endpoint router.TranslationEndpoint
	body     string
	result   router.RouteResult
	err      error
	calls    int
}

func (c *capturingOpenAIRouter) RouteOpenAIRequest(_ context.Context, endpoint router.TranslationEndpoint, body []byte, _ http.Header) (router.RouteResult, error) {
	c.calls++
	c.endpoint, c.body = endpoint, string(body)
	return c.result, c.err
}

func openModelRouteResult(model, effort string) router.RouteResult {
	return router.RouteResult{
		Decision:       router.Decision{Provider: providers.ProviderDeepInfra, Model: model, Effort: effort},
		UsageToken:     "route-token",
		DecisionModels: []string{model},
	}
}

func serveOpenAIRoute(t *testing.T, svc *capturingOpenAIRouter, endpoint router.TranslationEndpoint, path, body string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	return serveOpenAIRouteInFormat(t, flags.RouteDecisionFormatCompact, svc, endpoint, path, body)
}

func serveOpenAIRouteInFormat(t *testing.T, format flags.RouteDecisionFormat, svc *capturingOpenAIRouter, endpoint router.TranslationEndpoint, path, body string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(func(c *gin.Context) {
		overrides := flags.Overrides{Strings: map[flags.Key]string{flags.KeyRouteDecisionFormat: string(format)}}
		c.Request = c.Request.WithContext(flags.WithOverrides(c.Request.Context(), overrides))
		c.Next()
	})
	engine.POST(path, anthropicapi.OpenAIRouteHandler(svc, endpoint, nil, compactRouteModelName))
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, bytes.NewReader([]byte(body))))
	var got map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got), rec.Body.String())
	return rec, got
}

func routeErrorCode(t *testing.T, got map[string]any) any {
	t.Helper()
	errObj, ok := got["error"].(map[string]any)
	require.True(t, ok, got)
	return errObj["code"]
}

func TestOpenAIRouteHandler_ChatCompletionsReturnsTheCompactDecision(t *testing.T) {
	svc := &capturingOpenAIRouter{result: openModelRouteResult("moonshotai/kimi-k3.1", "")}
	body := `{"model":"weave-auto","messages":[{"role":"system","content":"be brief"},{"role":"user","content":"hi"}]}`

	rec, got := serveOpenAIRoute(t, svc, router.EndpointOpenAIChat, "/v1/route/chat/completions", body)

	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, map[string]any{"model": "moonshotai/kimi-k3.1"}, got)
	assert.Equal(t, "route-token", rec.Header().Get(anthropicapi.HeaderRouteToken))
	assert.Equal(t, router.EndpointOpenAIChat, svc.endpoint)
	assert.JSONEq(t, body, svc.body)
}

func TestOpenAIRouteHandler_ResponsesReturnsTheCompactDecision(t *testing.T) {
	svc := &capturingOpenAIRouter{result: openModelRouteResult("deepseek/deepseek-v4-pro", "high")}

	for _, input := range []string{`"hi"`, `[{"role":"user","content":[{"type":"input_text","text":"hi"}]}]`} {
		body := fmt.Sprintf(`{"model":"weave-auto","input":%s}`, input)

		rec, got := serveOpenAIRoute(t, svc, router.EndpointOpenAIResponses, "/v1/route/responses", body)

		require.Equal(t, http.StatusOK, rec.Code, input)
		assert.Equal(t, "deepseek/deepseek-v4-pro", got["model"], input)
		assert.Equal(t, router.EndpointOpenAIResponses, svc.endpoint, input)
	}
}

func TestOpenAIRouteHandler_ReasoningNoneTurnsAdaptiveThinkingOff(t *testing.T) {
	result := router.RouteResult{Decision: router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-sonnet-5-5", Effort: "high"}, DecisionModels: []string{"claude-sonnet-5-5"}}
	for _, tc := range []struct {
		endpoint router.TranslationEndpoint
		path     string
		on, off  string
	}{
		{router.EndpointOpenAIChat, "/v1/route/chat/completions", `{"model":"weave-auto","messages":[{"role":"user","content":"hi"}]}`, `{"model":"weave-auto","reasoning_effort":"none","messages":[{"role":"user","content":"hi"}]}`},
		{router.EndpointOpenAIResponses, "/v1/route/responses", `{"model":"weave-auto","input":"hi"}`, `{"model":"weave-auto","reasoning":{"effort":"none"},"input":"hi"}`},
	} {
		withOff, offDecision := serveOpenAIRoute(t, &capturingOpenAIRouter{result: result}, tc.endpoint, tc.path, tc.off)
		_, onDecision := serveOpenAIRoute(t, &capturingOpenAIRouter{result: result}, tc.endpoint, tc.path, tc.on)

		require.Equal(t, http.StatusOK, withOff.Code, tc.path)
		assert.Equal(t, map[string]any{"model": "claude-sonnet-5-5", "effort": "high", "thinking": map[string]any{"type": "between_tools"}}, offDecision, tc.path)
		assert.Equal(t, map[string]any{"model": "claude-sonnet-5-5", "effort": "high"}, onDecision, tc.path)
	}
}

func TestOpenAIRouteHandler_RejectsRequestsWithoutARoutingInput(t *testing.T) {
	for _, tc := range []struct {
		name     string
		endpoint router.TranslationEndpoint
		path     string
		body     string
		status   int
		code     string
	}{
		{"chat without messages", router.EndpointOpenAIChat, "/v1/route/chat/completions", `{"model":"weave-auto","messages":[]}`, http.StatusBadRequest, "invalid_request"},
		{"responses without input", router.EndpointOpenAIResponses, "/v1/route/responses", `{"model":"weave-auto","input":""}`, http.StatusBadRequest, "invalid_request"},
		{"responses with chat messages", router.EndpointOpenAIResponses, "/v1/route/responses", `{"model":"weave-auto","messages":[{"role":"user","content":"hi"}]}`, http.StatusBadRequest, "invalid_request"},
		{"concrete model", router.EndpointOpenAIChat, "/v1/route/chat/completions", `{"model":"moonshotai/kimi-k3.1","messages":[{"role":"user","content":"hi"}]}`, http.StatusForbidden, "routing_model_not_permitted"},
	} {
		svc := &capturingOpenAIRouter{}

		rec, got := serveOpenAIRoute(t, svc, tc.endpoint, tc.path, tc.body)

		require.Equal(t, tc.status, rec.Code, tc.name)
		assert.Equal(t, tc.code, routeErrorCode(t, got), tc.name)
		assert.Zero(t, svc.calls, tc.name)
	}
}

func TestOpenAIRouteHandler_InvalidRouteInputIsAnInvalidRequest(t *testing.T) {
	svc := &capturingOpenAIRouter{err: fmt.Errorf("%w: bad input item", router.ErrRouteInputInvalid)}

	rec, got := serveOpenAIRoute(t, svc, router.EndpointOpenAIResponses, "/v1/route/responses", `{"model":"weave-auto","input":"hi"}`)

	require.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Equal(t, "invalid_request", routeErrorCode(t, got))
}

func TestOpenAIRouteHandler_FullFormatUsesTheOpenAIErrorEnvelope(t *testing.T) {
	for _, tc := range []struct {
		name     string
		endpoint router.TranslationEndpoint
		path     string
		body     string
		err      error
		status   int
		want     string
	}{
		{"responses without input", router.EndpointOpenAIResponses, "/v1/route/responses", `{"model":"weave-auto"}`, nil, http.StatusBadRequest,
			`{"error":{"message":"Request body must include at least one input item.","type":"invalid_request_error","param":null,"code":null}}`},
		{"chat without messages", router.EndpointOpenAIChat, "/v1/route/chat/completions", `{"model":"weave-auto"}`, nil, http.StatusBadRequest,
			`{"error":{"message":"Request body must include at least one message.","type":"invalid_request_error","param":null,"code":null}}`},
		{"routing failure", router.EndpointOpenAIChat, "/v1/route/chat/completions", `{"model":"weave-auto","messages":[{"role":"user","content":"hi"}]}`, errors.New("no candidates"), http.StatusBadGateway,
			`{"error":{"message":"Routing failed.","type":"api_error","param":null,"code":null}}`},
	} {
		svc := &capturingOpenAIRouter{err: tc.err}

		rec, _ := serveOpenAIRouteInFormat(t, flags.RouteDecisionFormatFull, svc, tc.endpoint, tc.path, tc.body)

		require.Equal(t, tc.status, rec.Code, tc.name)
		assert.JSONEq(t, tc.want, rec.Body.String(), tc.name)
	}
}

func TestOpenAIRouteHandler_FullFormatWeaveCreditsDisabledUsesAnOpenAIErrorType(t *testing.T) {
	svc := &capturingOpenAIRouter{err: credentials.ErrWeaveCreditsDisabled}
	body := `{"model":"weave-auto","messages":[{"role":"user","content":"hi"}]}`

	rec, got := serveOpenAIRouteInFormat(t, flags.RouteDecisionFormatFull, svc, router.EndpointOpenAIChat, "/v1/route/chat/completions", body)

	require.Equal(t, http.StatusPaymentRequired, rec.Code)
	assert.Equal(t, "false", rec.Header().Get("x-should-retry"))
	errObj, ok := got["error"].(map[string]any)
	require.True(t, ok, got)
	assert.Equal(t, "api_error", errObj["type"])
}
