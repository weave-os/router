package proxy_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"

	anthropicapi "weave-os/router/internal/api/anthropic"
	"weave-os/router/internal/auth"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/hmm"
)

func TestRouteObservability_GatewayRecommendedEffort(t *testing.T) {
	const messages = `{"model":"weave-auto","messages":[{"role":"user","content":"test"}]}`
	const disabled = `{"model":"weave-auto","thinking":{"type":"disabled"},"messages":[{"role":"user","content":"test"}]}`
	for _, tc := range []struct {
		name                                  string
		endpoint                              router.TranslationEndpoint
		body, model, selected, wire, provider string
	}{
		{"same model", router.EndpointAnthropicMessages, messages, "claude-sonnet-5-5", "high", "high", ""},
		{"thinking caps selection", router.EndpointAnthropicMessages, disabled, "claude-sonnet-5-5", "xhigh", "high", "anthropic"},
		{"no recommendation", router.EndpointAnthropicMessages, messages, "claude-sonnet-5-5", "", "", ""},
		{"masked budget thinking", router.EndpointAnthropicMessages, messages, "claude-haiku-4-5", "high", "", ""},
		{"chat request effort", router.EndpointOpenAIChat, routeDecisionChatBody, "gpt-5.6-sol", "", "high", "openai"},
		{"responses request effort", router.EndpointOpenAIResponses, routeDecisionResponsesBody, "gpt-5.6-sol", "", "high", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := newHistoryRowPinStore()
			emitter := &captureSpanEmitter{}
			telem := newCaptureTelemetry()
			decision := hmmRouteDecision(tc.model, 0.9)
			decision.Effort = tc.selected
			if tc.endpoint != router.EndpointAnthropicMessages {
				decision.Provider = providers.ProviderOpenAI
			}
			svc := newObservabilityRouteSvc(&fakeRouter{decision: decision}, store, emitter, telem)
			ctx, headers := routeDecisionRosterCtx(tc.model)
			engine := gin.New()
			handler := anthropicapi.RouteHandler(svc, nil, proxy.CompactRouteModelName)
			if tc.endpoint != router.EndpointAnthropicMessages {
				handler = anthropicapi.OpenAIRouteHandler(proxy.NewOpenAIRouteDecider(svc), tc.endpoint, nil, proxy.CompactRouteModelName)
			}
			engine.POST("/v1/route", handler)
			engine.POST("/v1/route/usage", anthropicapi.RouteUsageHandler(proxy.NewRouteUsageRecorder(svc)))
			req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/route", strings.NewReader(tc.body))
			req.Header = headers
			response := httptest.NewRecorder()
			engine.ServeHTTP(response, req)
			require.Equal(t, http.StatusOK, response.Code, response.Body.String())
			require.Equal(t, tc.model, gjson.Get(response.Body.String(), "model").Str)
			require.Equal(t, tc.wire, gjson.Get(response.Body.String(), "effort").Str)
			token := response.Header().Get(anthropicapi.HeaderRouteToken)
			require.NotEmpty(t, token)
			require.Eventually(t, func() bool { return store.historyRow().LastServedModel != "" }, 2*time.Second, 10*time.Millisecond)

			report := gin.H{"model": tc.model, "effort": "medium", "usage": gin.H{"output_tokens": 5}}
			if tc.provider != "" {
				report["served_by"] = tc.provider
			}
			body, err := json.Marshal(report)
			require.NoError(t, err)
			for range 2 {
				callback := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/route/usage", bytes.NewReader(body))
				callback.Header.Set(anthropicapi.HeaderRouteToken, token)
				rec := httptest.NewRecorder()
				engine.ServeHTTP(rec, callback)
				require.Equal(t, http.StatusAccepted, rec.Code)
			}
			spans := emitter.spansByName("router.upstream")
			require.Len(t, spans, 1)
			assert.Equal(t, tc.wire, spanStringAttr(spans[0], "routing.gateway_recommended_effort"))
			assert.Empty(t, spanStringAttr(spans[0], "routing.gateway_applied_effort"))
			row := telem.firstRow(t)
			assert.Equal(t, tc.selected, row.EffortSelected)
			assert.Equal(t, tc.selected, row.EffortSent)
			assert.NotEqual(t, "gateway_report", row.EffortSource)
		})
	}
}

func TestRouteObservability_GatewayProviderChange(t *testing.T) {
	for _, applied := range []string{"", "medium"} {
		t.Run("applied="+applied, func(t *testing.T) {
			store := newHistoryRowPinStore()
			emitter := &captureSpanEmitter{}
			decision := hmmRouteDecision("claude-opus-5-5", 0.9)
			decision.Effort = "high"
			decision.Provider = providers.ProviderOpenAIGateway
			clients := dispatch.NewClients(map[string]providers.Client{
				providers.ProviderAnthropicGateway: &fakeProvider{},
				providers.ProviderOpenAIGateway:    &fakeProvider{},
			})
			svc := proxy.WithStrategyPorts(proxy.NewService(&fakeRouter{decision: decision}, clients, emitter, store, false, providers.ProviderAnthropic, "claude-haiku-4-5", nil), hmm.ServingPorts()).WithPiHandoffSecret(routeUsageTestSecret)
			ctx, headers := routeDecisionRosterCtx(decision.Model)
			ctx = context.WithValue(ctx, credentials.ExternalAPIKeysContextKey{}, []*auth.ExternalAPIKey{
				{Provider: providers.ProviderAnthropicGateway, Plaintext: []byte("gateway-key"), BaseURL: "https://gateway.example.com"},
				{Provider: providers.ProviderOpenAIGateway, Plaintext: []byte("gateway-key"), BaseURL: "https://gateway.example.com/v1"},
			})
			routed, err := svc.RouteAnthropicRequest(ctx, []byte(pinTestBody), headers)
			require.NoError(t, err)
			require.Equal(t, decision.Provider, routed.Provider)
			require.Equal(t, "high", routed.Effort)
			require.Eventually(t, func() bool { return store.historyRow().LastServedModel != "" }, 2*time.Second, 10*time.Millisecond)
			report := claudeFallbackReport(providers.ProviderAnthropicGateway)
			report.AppliedEffort = applied
			_, err = proxy.NewRouteUsageRecorder(svc).RecordRouteUsage(ctx, routed.UsageToken, report)
			require.NoError(t, err)
			spans := emitter.spansByName("router.upstream")
			require.Len(t, spans, 1)
			require.Equal(t, report.ServedBy, spanStringAttr(spans[0], "decision.provider"))
			assert.Empty(t, spanStringAttr(spans[0], "routing.gateway_recommended_effort"))
			assert.Equal(t, applied, spanStringAttr(spans[0], "routing.gateway_applied_effort"))
		})
	}
}
