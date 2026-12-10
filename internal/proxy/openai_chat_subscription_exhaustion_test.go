package proxy_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/billing"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/providers/anthropic"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/hmm"
)

func exhaustedClaudeChatService(p *fakeProvider) *proxy.Service {
	fr := &fakeRouter{decision: router.Decision{Provider: providers.ProviderAnthropic, Model: bypassScorerPickMdl}}
	return proxy.WithStrategyPorts(proxy.NewService(fr, dispatch.NewClients(map[string]providers.Client{providers.ProviderAnthropic: p}), nil, nil, false, providers.ProviderAnthropic, bypassScorerPickMdl, nil), hmm.ServingPorts()).
		WithUsageObserver(exhaustedObserver())
}

func exhaustedClaudeChatRequest(t *testing.T) (*httptest.ResponseRecorder, *http.Request, []byte) {
	t.Helper()
	body := []byte(`{"model":"` + bypassRequestedMdl + `","messages":[{"role":"user","content":"hi"}]}`)
	return httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", strings.NewReader("")), body
}

// An OpenAI-wire turn routed to Anthropic must not forward a spent Claude plan
// when a deployment key can serve it, matching /v1/messages.
func TestChatCompletion_SubscriptionExhausted_ServesOnDeploymentKey(t *testing.T) {
	p := &fakeProvider{proxyResponse: bypassStreamResponse}
	svc := exhaustedClaudeChatService(p).WithDeploymentKeyedProviders(map[string]struct{}{providers.ProviderAnthropic: {}})

	rec, req, body := exhaustedClaudeChatRequest(t)
	require.NoError(t, svc.ProxyOpenAIChatCompletion(bypassCtx(0.80), body, rec, req))

	require.Len(t, p.proxyCreds, 1, "the turn must be dispatched once, not retried on the spent token")
	if creds := p.proxyCreds[0]; creds != nil {
		assert.False(t, creds.OAuth, "an exhausted subscription must not be forwarded; the turn serves on the deployment key")
	}
}

func TestChatCompletion_SubscriptionExhausted_NoDeploymentKey_RefusesBeforeDispatch(t *testing.T) {
	p := &fakeProvider{proxyResponse: bypassStreamResponse}
	svc := exhaustedClaudeChatService(p)

	rec, req, body := exhaustedClaudeChatRequest(t)
	require.ErrorIs(t, svc.ProxyOpenAIChatCompletion(bypassCtx(0.80), body, rec, req), credentials.ErrSubscriptionPoolExhausted)
	assert.Empty(t, p.proxyCreds, "known spent direct credential must never dispatch")
}

func TestChatCompletion_SubscriptionOnly_ExhaustedSubscription_Refuses402(t *testing.T) {
	p := &fakeProvider{proxyResponse: bypassStreamResponse}
	svc := exhaustedClaudeChatService(p)

	rec, req, body := exhaustedClaudeChatRequest(t)
	ctx := billing.WithSubscriptionOnly(bypassCtx(0.80), billing.SubscriptionOnlyCreditsDepleted)
	err := svc.ProxyOpenAIChatCompletion(ctx, body, rec, req)
	require.ErrorIs(t, err, credentials.ErrCreditsExhaustedSubscriptionUnavailable,
		"an exhausted subscription in subscription-only mode must be refused, not paid for")
	assert.Empty(t, p.proxyBodies, "no dispatch may occur when the subscription can't serve the turn")
}

func TestChatCompletion_SpentOwnClaudePlanNudgesToConnectASeat(t *testing.T) {
	var upstreamAuth []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamAuth = append(upstreamAuth, r.Header.Get("Authorization"))
		writeSSE(w, anthropicSSE(earlyStopLowModel, []string{textBlock("hi")}, "end_turn"))
	}))
	t.Cleanup(upstream.Close)
	svc := proxy.WithStrategyPorts(proxy.NewService(
		&fakeRouter{decision: router.Decision{Provider: providers.ProviderAnthropic, Model: earlyStopLowModel, Reason: "test"}},
		dispatch.NewClients(map[string]providers.Client{providers.ProviderAnthropic: anthropic.NewClient("test-anthropic-key", upstream.URL)}),
		nil, newFakePinStore(), false, providers.ProviderAnthropic, earlyStopLowModel, newCaptureTelemetry()), hmm.ServingPorts()).
		WithDeploymentKeyedProviders(map[string]struct{}{providers.ProviderAnthropic: {}}).WithRetrySleep(noRetrySleep).WithUsageObserver(exhaustedObserver())

	serve := func(body string) string {
		rec := httptest.NewRecorder()
		ctx := context.WithValue(authedCtx("11111111-1111-1111-1111-111111111111"), credentials.AnthropicSubscriptionContextKey{}, bypassSubToken)
		ctx = requestcontext.WithClientIdentity(ctx, requestcontext.ClientIdentity{ClientApp: requestcontext.ClientAppOpencode})
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", strings.NewReader(""))
		require.NoError(t, svc.ProxyOpenAIChatCompletion(claudeCreditFallbackContext(ctx), []byte(body), rec, req))
		return rec.Body.String()
	}

	first := serve(`{"model":"claude-opus-4-7","stream":true,"messages":[{"role":"user","content":"hello"}]}`)
	require.Contains(t, first, "your own Claude plan is out of usage")
	require.Contains(t, first, proxy.SubscriptionsDashboardURL+"?reconnect=claude", "the link starts the Claude login")
	require.NotEmpty(t, upstreamAuth)
	require.NotContains(t, upstreamAuth[0], bypassSubToken, "the spent plan is not forwarded")

	echoed, err := json.Marshal(map[string]any{"model": "claude-opus-4-7", "stream": true, "messages": []map[string]string{
		{"role": "user", "content": "hello"},
		{"role": "assistant", "content": "✦ **Weave Router** → your own Claude plan is out of usage for now. Connect or reconnect a Claude seat to keep this on a subscription: " + proxy.SubscriptionsDashboardURL + "?reconnect=claude\n\nhi"},
		{"role": "user", "content": "again"},
	}})
	require.NoError(t, err)
	require.NotContains(t, serve(string(echoed)), "your own Claude plan is out of usage", "shown once per session")
}

// A spent Claude plan is irrelevant to a turn served elsewhere, so Chat must not
// show the Claude reconnect nudge on it.
func TestChatCompletion_SpentOwnClaudePlanNoNudgeOnNonAnthropicTurn(t *testing.T) {
	p := &fakeProvider{proxyResponse: func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("data: {\"type\":\"response.output_text.delta\",\"output_index\":0,\"delta\":\"answer\"}\n\n"))
		_, _ = w.Write([]byte("data: {\"type\":\"response.completed\",\"response\":{\"id\":\"synthetic\",\"status\":\"completed\",\"output\":[],\"usage\":{\"input_tokens\":11,\"output_tokens\":7}}}\n\n"))
	}}
	fr := &fakeRouter{decision: router.Decision{Provider: providers.ProviderOpenAI, Model: "gpt-5.6-sol", Reason: "test"}}
	svc := proxy.WithStrategyPorts(proxy.NewService(fr, dispatch.NewClients(map[string]providers.Client{providers.ProviderOpenAI: p}), nil, newFakePinStore(), false, providers.ProviderOpenAI, "gpt-5.6-sol", nil), hmm.ServingPorts()).
		WithDeploymentKeyedProviders(map[string]struct{}{providers.ProviderOpenAI: {}}).WithRetrySleep(noRetrySleep).WithUsageObserver(exhaustedObserver())

	rec := httptest.NewRecorder()
	ctx := context.WithValue(authedCtx("11111111-1111-1111-1111-111111111111"), credentials.AnthropicSubscriptionContextKey{}, bypassSubToken)
	ctx = requestcontext.WithClientIdentity(claudeCreditFallbackContext(ctx), requestcontext.ClientIdentity{ClientApp: requestcontext.ClientAppOpencode})
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", strings.NewReader(""))
	body := []byte(`{"model":"gpt-5.6-sol","stream":true,"messages":[{"role":"user","content":"hello"}]}`)
	require.NoError(t, svc.ProxyOpenAIChatCompletion(ctx, body, rec, req))

	require.Len(t, p.proxyBodies, 1)
	require.Contains(t, rec.Body.String(), "answer")
	require.NotContains(t, rec.Body.String(), "your own Claude plan is out of usage")
}
