package proxy_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"weave-os/router/internal/billing"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/credentials/usage"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/hmm"
	"weave-os/router/internal/telemetry"
	"weave-os/router/internal/telemetry/turnrecord"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const chatBypassRoutedReason = "cluster:v0.2"

// chatBypassWeeklyLimit carries no Retry-After, so only the single-call bypass
// attempt keeps the executor from retrying the spent plan on the same binding.
func chatBypassWeeklyLimit() *providers.UpstreamErrorResponse {
	return &providers.UpstreamErrorResponse{
		Status: http.StatusTooManyRequests,
		Headers: http.Header{
			"anthropic-ratelimit-unified-weekly-limit":     []string{"100000"},
			"anthropic-ratelimit-unified-weekly-reset":     []string{"2025-12-31T00:00:00Z"},
			"anthropic-ratelimit-unified-weekly-remaining": []string{"0"},
		},
		Body: []byte(`{"type":"error","error":{"type":"rate_limit_error","message":"weekly limit exceeded"}}`),
	}
}

func chatBypassRoutedResponse(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"id":"msg_1","type":"message","role":"assistant","model":"` + bypassScorerPickMdl + `","content":[{"type":"text","text":"hi"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`))
}

func chatBypassService(firstErr error, respond func(http.ResponseWriter), emitter telemetry.Emitter, repo turnrecord.TelemetryRepository, ledger billing.Repo) (*proxy.Service, *fakeRouter, *swapErrProvider, *fakeProvider) {
	inner := &fakeProvider{proxyResponse: respond}
	upstream := &swapErrProvider{first: firstErr, inner: inner}
	fr := &fakeRouter{decision: router.Decision{Provider: providers.ProviderAnthropic, Model: bypassScorerPickMdl, Reason: chatBypassRoutedReason}}
	obs := usage.NewObserver([]byte("salt"), 10*time.Minute, time.Now)
	obs.Record(obs.Key([]byte(bypassSubToken)), usage.Snapshot{
		Primary: usage.Window{UsedPercent: 0.20, WindowMinutes: 300},
	})
	svc := proxy.WithStrategyPorts(proxy.NewService(fr, dispatch.NewClients(map[string]providers.Client{providers.ProviderAnthropic: upstream}),
		emitter, nil, false, providers.ProviderAnthropic, bypassScorerPickMdl, repo), hmm.ServingPorts())
	if ledger != nil {
		svc = proxy.WithDeps(svc, proxy.Deps{Telemetry: proxy.TelemetryDeps{Billing: billing.NewService(ledger)}})
	}
	svc = svc.WithUsageObserver(obs).WithRetrySleep(func(context.Context, time.Duration) error { return nil })
	return svc, fr, upstream, inner
}

func chatBypassRequest(t *testing.T, path string, body string) (*httptest.ResponseRecorder, *http.Request, []byte) {
	t.Helper()
	return httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, strings.NewReader("")), []byte(body)
}

const (
	chatBypassBody       = `{"model":"` + bypassRequestedMdl + `","messages":[{"role":"user","content":"hi"}]}`
	chatBypassStreamBody = `{"model":"` + bypassRequestedMdl + `","stream":true,"messages":[{"role":"user","content":"hi"}]}`
	responsesBypassBody  = `{"model":"` + bypassRequestedMdl + `","stream":true,"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]}]}`
)

func TestProxyOpenAIChat_UsageBypass_BelowThreshold_SkipsScorer(t *testing.T) {
	svc, fr, p := bypassFixture(t, 0.20)
	rec, req, body := chatBypassRequest(t, "/v1/chat/completions", chatBypassBody)

	require.NoError(t, svc.ProxyOpenAIChatCompletion(bypassCtx(0.80), body, rec, req))

	assert.Equal(t, 0, fr.routeCalls, "scorer must not run while subscription has headroom")
	require.Len(t, p.proxyBodies, 1, "request must be dispatched to Anthropic exactly once")
	assert.Contains(t, string(p.proxyBodies[0]), `"`+bypassRequestedMdl+`"`, "bypass must preserve the caller-requested model")
	require.NotNil(t, p.proxyCreds[0])
	assert.True(t, p.proxyCreds[0].OAuth, "the bypass serves on the caller's own subscription")
	assert.Equal(t, "usage_bypass", rec.Header().Get(requestcontext.HeaderRouterDecision))
	assert.Equal(t, bypassRequestedMdl, rec.Header().Get(requestcontext.HeaderRouterModel))
	assert.Contains(t, rec.Body.String(), `"chat.completion"`)
}

func TestProxyOpenAIChat_BypassWeeklyLimit_FallsBackToRoutedDispatch(t *testing.T) {
	svc, fr, upstream, inner := chatBypassService(chatBypassWeeklyLimit(), chatBypassRoutedResponse, nil, nil, nil)
	rec, req, body := chatBypassRequest(t, "/v1/chat/completions", chatBypassBody)

	require.NoError(t, svc.ProxyOpenAIChatCompletion(bypassCtx(0.80), body, rec, req))

	assert.Equal(t, 1, fr.routeCalls, "the scorer runs once, after the bypass attempt fails")
	require.Equal(t, 2, upstream.calls, "one bypass attempt, then one routed dispatch")
	assert.Contains(t, string(inner.proxyBodies[0]), `"`+bypassRequestedMdl+`"`, "the bypass attempt serves the requested model")
	assert.Contains(t, string(inner.proxyBodies[1]), `"`+bypassScorerPickMdl+`"`, "the routed dispatch serves the scorer's pick")
	assert.Equal(t, http.StatusOK, rec.Code, "the buffered 429 must not reach the client")
	assert.NotContains(t, rec.Body.String(), "weekly limit exceeded")
	assert.Contains(t, rec.Body.String(), `"chat.completion"`)
	assert.Equal(t, chatBypassRoutedReason, rec.Header().Get(requestcontext.HeaderRouterDecision))
	assert.Equal(t, bypassScorerPickMdl, rec.Header().Get(requestcontext.HeaderRouterModel))
}

func TestProxyOpenAIChat_BypassModelAccessDenied_ReroutesWithFallbackKey(t *testing.T) {
	denied := &providers.UpstreamErrorResponse{
		Status: http.StatusNotFound,
		Body:   []byte(`{"type":"error","error":{"type":"not_found_error","message":"model: ` + bypassRequestedMdl + `"}}`),
	}
	svc, fr, upstream, _ := chatBypassService(denied, chatBypassRoutedResponse, nil, nil, nil)
	svc = svc.WithDeploymentKeyedProviders(map[string]struct{}{providers.ProviderAnthropic: {}})
	rec, req, body := chatBypassRequest(t, "/v1/chat/completions", chatBypassBody)

	require.NoError(t, svc.ProxyOpenAIChatCompletion(bypassCtx(0.80), body, rec, req))

	assert.Equal(t, 1, fr.routeCalls, "a model the plan cannot serve returns the turn to routing")
	assert.Equal(t, 2, upstream.calls)
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, chatBypassRoutedReason, rec.Header().Get(requestcontext.HeaderRouterDecision))
	assert.Equal(t, bypassScorerPickMdl, rec.Header().Get(requestcontext.HeaderRouterModel))
}

func TestSubscriptionOnly_OpenAIChat_BypassRetryable_Refuses402(t *testing.T) {
	svc, fr, upstream, _ := chatBypassService(chatBypassWeeklyLimit(), chatBypassRoutedResponse, nil, nil, nil)
	rec, req, body := chatBypassRequest(t, "/v1/chat/completions", chatBypassBody)
	ctx := billing.WithSubscriptionOnly(bypassCtx(0.80), billing.SubscriptionOnlyCreditsDepleted)

	err := svc.ProxyOpenAIChatCompletion(ctx, body, rec, req)

	require.ErrorIs(t, err, credentials.ErrCreditsExhaustedSubscriptionUnavailable,
		"a retryable bypass failure in subscription-only mode must be refused, not rerouted to a paid model")
	assert.Equal(t, 0, fr.routeCalls, "subscription-only mode must not run the scorer to reroute onto a paid model")
	assert.Equal(t, 1, upstream.calls, "only the bypass attempt may dispatch; no paid reroute")
	assert.Empty(t, rec.Body.String(), "the refusal is rendered by the HTTP layer, not mixed with the upstream 429")
}

// The subscription-only warning and the SSE role chunk are synthetic preamble:
// a refusal after the bypass attempt must find the stream uncommitted.
func TestSubscriptionOnly_OpenAIChat_StreamBypassRetryable_CommitsNothing(t *testing.T) {
	svc, fr, upstream, _ := chatBypassService(chatBypassWeeklyLimit(), chatBypassRoutedResponse, nil, nil, nil)
	rec, req, body := chatBypassRequest(t, "/v1/chat/completions", chatBypassStreamBody)
	ctx := billing.WithSubscriptionOnly(bypassCtx(0.80), billing.SubscriptionOnlyCreditsDepleted)

	err := svc.ProxyOpenAIChatCompletion(ctx, body, rec, req)

	require.ErrorIs(t, err, credentials.ErrCreditsExhaustedSubscriptionUnavailable)
	assert.Equal(t, 0, fr.routeCalls)
	assert.Equal(t, 1, upstream.calls)
	assert.False(t, rec.Flushed, "no stream may be committed before the refusal")
	assert.Empty(t, rec.Body.String(), "no preamble byte may precede the refusal")
	assert.Empty(t, rec.Header().Get("Content-Type"), "no 200 event-stream may be committed before the refusal")
}

func TestProxyOpenAIResponses_BypassWeeklyLimit_FallsBackToRoutedDispatch(t *testing.T) {
	svc, fr, upstream, inner := chatBypassService(chatBypassWeeklyLimit(), bypassStreamResponse, nil, nil, nil)
	rec, req, body := chatBypassRequest(t, "/v1/responses", responsesBypassBody)

	require.NoError(t, svc.ProxyOpenAIResponses(bypassCtx(0.80), body, rec, req))

	assert.Equal(t, 1, fr.routeCalls)
	require.Equal(t, 2, upstream.calls)
	assert.Contains(t, string(inner.proxyBodies[1]), `"`+bypassScorerPickMdl+`"`)
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, bypassScorerPickMdl, rec.Header().Get(requestcontext.HeaderRouterModel))
	out := rec.Body.String()
	assert.NotContains(t, out, "weekly limit exceeded")
	assert.Equal(t, 1, strings.Count(out, "event: response.created"), "the routed pass opens the Responses stream exactly once")
	assert.Contains(t, out, "event: response.completed")
	assert.NotContains(t, out, "event: response.failed")
}

// A served Chat bypass keeps the Chat accounting trail (one decision span, one
// zero-delta subscription ledger row); a fell-through bypass attempt leaves no
// record of its own, so the turn is accounted once against the routed decision.
func TestProxyOpenAIChat_UsageBypass_AccountsTurnOnce(t *testing.T) {
	cases := []struct {
		name         string
		firstErr     error
		wantReason   string
		wantModel    string
		wantUpstream int
	}{
		{name: "served on the subscription", wantReason: "usage_bypass", wantModel: bypassRequestedMdl, wantUpstream: 1},
		{name: "fell through to routing", firstErr: chatBypassWeeklyLimit(), wantReason: chatBypassRoutedReason, wantModel: bypassScorerPickMdl, wantUpstream: 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			emitter := &captureSpanEmitter{}
			telem := newCaptureTelemetry()
			ledger := &capturingBillingRepo{}
			svc, _, upstream, _ := chatBypassService(tc.firstErr, chatBypassRoutedResponse, emitter, telem, ledger)
			rec, req, body := chatBypassRequest(t, "/v1/chat/completions", chatBypassBody)
			ctx := context.WithValue(bypassCtx(0.80), requestcontext.ExternalIDContextKey{}, "org-chat-bypass")
			ctx = context.WithValue(ctx, requestcontext.InstallationIDContextKey{}, "11111111-1111-1111-1111-111111111111")

			require.NoError(t, svc.ProxyOpenAIChatCompletion(ctx, body, rec, req))
			require.Equal(t, tc.wantUpstream, upstream.calls)

			decisions := emitter.spansByName("router.decision")
			require.Len(t, decisions, 1, "one turn records one decision span")
			assert.Equal(t, tc.wantReason, spanStringAttr(decisions[0], "decision.reason"))
			assert.Equal(t, tc.wantModel, spanStringAttr(decisions[0], "decision.model"))
			upstreams := emitter.spansByName("router.upstream")
			require.Len(t, upstreams, 1, "one turn records one upstream span")
			assert.False(t, decisions[0].End.After(upstreams[0].Start), "the decision span ends at decision time, before the upstream call starts")
			assert.Empty(t, emitter.spansByName("router.usage_bypass"), "the Chat surface keeps its regular accounting trail")

			row := telem.firstRow(t)
			assert.Equal(t, tc.wantModel, row.DecisionModel)
			require.Eventually(t, func() bool { return len(ledger.recordedDebits()) == 1 }, 2*time.Second, 5*time.Millisecond,
				"the served turn writes exactly one ledger row")
			assert.Zero(t, ledger.recordedDebits()[0].DeltaUsdMicros, "a subscription-served turn debits nothing")
			telem.mu.Lock()
			assert.Len(t, telem.rows, 1, "one turn persists one telemetry row")
			telem.mu.Unlock()
		})
	}
}

func TestSubscriptionOnly_OpenAIResponses_StreamBypassRetryable_CommitsNothing(t *testing.T) {
	svc, fr, upstream, _ := chatBypassService(chatBypassWeeklyLimit(), bypassStreamResponse, nil, nil, nil)
	rec, req, body := chatBypassRequest(t, "/v1/responses", responsesBypassBody)
	ctx := billing.WithSubscriptionOnly(bypassCtx(0.80), billing.SubscriptionOnlyCreditsDepleted)

	err := svc.ProxyOpenAIResponses(ctx, body, rec, req)

	require.ErrorIs(t, err, credentials.ErrCreditsExhaustedSubscriptionUnavailable)
	assert.Equal(t, 0, fr.routeCalls)
	assert.Equal(t, 1, upstream.calls)
	assert.NotContains(t, rec.Body.String(), "event: response.created", "no Responses stream may open before the refusal")
}
