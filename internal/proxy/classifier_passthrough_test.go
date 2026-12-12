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
	"weave-os/router/internal/router/sessionpin"
	"weave-os/router/internal/translate"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	classifierPassthroughReason = "classifier_subscription_passthrough"
	classifierModelReason       = "classifier_requested_model"
	classifierRequestedMdl      = "claude-haiku-4-5"
	classifierScorerPickMdl     = "claude-opus-4-7"
)

// classifierPassthroughFixture wires a scorer that would substitute
// classifierScorerPickMdl, a pin store that records every read/write, and a
// fake Anthropic upstream that answers 200. No usage-bypass config is placed on
// ctx anywhere in this file: classifier passthrough must not depend on it.
func classifierPassthroughFixture(t *testing.T, obs *usage.Observer) (*proxy.Service, *fakeRouter, *fakeProvider, *fakePinStore) {
	t.Helper()
	fr := &fakeRouter{decision: router.Decision{Provider: providers.ProviderAnthropic, Model: classifierScorerPickMdl, Reason: "cluster:v0.2"}}
	p := &fakeProvider{proxyResponse: func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"msg_1","type":"message","role":"assistant","model":"` + classifierRequestedMdl + `","content":[{"type":"text","text":"<severity>0</severity>"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`))
	}}
	store := newFakePinStore()
	svc := proxy.WithStrategyPorts(proxy.NewService(fr, dispatch.NewClients(map[string]providers.Client{providers.ProviderAnthropic: p}), nil, store, false, providers.ProviderAnthropic, classifierRequestedMdl, nil), hmm.ServingPorts())
	if obs != nil {
		svc = svc.WithUsageObserver(obs)
	}
	return svc, fr, p, store
}

func classifierSubscriptionCtx() context.Context {
	return claudeCreditFallbackContext(context.WithValue(authedCtx(uuid.New().String()), credentials.AnthropicSubscriptionContextKey{}, bypassSubToken))
}

func classifierRequest(ctx context.Context) (*httptest.ResponseRecorder, *http.Request) {
	return httptest.NewRecorder(), httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/messages", strings.NewReader(""))
}

func exhaustedObserver() *usage.Observer {
	obs := usage.NewObserver([]byte("salt"), 10*time.Minute, time.Now)
	obs.Record(obs.Key([]byte(bypassSubToken)), usage.Snapshot{
		Secondary: usage.Window{UsedPercent: 1.0, WindowMinutes: 10080},
	})
	return obs
}

func assertNoPinWrite(t *testing.T, store *fakePinStore) {
	t.Helper()
	select {
	case <-store.upsertCh:
		t.Fatal("a classifier must never write a session pin")
	case <-time.After(100 * time.Millisecond):
	}
}

// A classifier arriving with the caller's Claude subscription is Anthropic's
// own Auto-mode security check, billed to the plan. It passes straight through
// to the requested model: no scorer, no opt-in, no session pin.
func TestClassifier_SubscriptionPassthrough_SkipsScorer(t *testing.T) {
	svc, fr, p, store := classifierPassthroughFixture(t, nil)
	rec, req := classifierRequest(t.Context())

	require.NoError(t, svc.ProxyMessages(classifierSubscriptionCtx(), []byte(classifierBody), rec, req))

	assert.Equal(t, 0, fr.routeCalls, "a subscription classifier must not be scored")
	require.Len(t, p.proxyBodies, 1)
	assert.Contains(t, string(p.proxyBodies[0]), `"model":"`+classifierRequestedMdl+`"`, "passthrough must preserve the requested model")
	assert.Equal(t, classifierPassthroughReason, rec.Header().Get(requestcontext.HeaderRouterDecision))
	assert.Equal(t, classifierRequestedMdl, rec.Header().Get(requestcontext.HeaderRouterModel))
	require.NotNil(t, p.proxyCreds[0])
	assert.True(t, p.proxyCreds[0].OAuth, "the dispatch must carry the caller's own subscription credential")
	assert.Equal(t, 1, store.getCalls, "only the force-model lookup may touch the pin store")
	assertNoPinWrite(t, store)
	assert.Empty(t, rec.Result().Header.Get("x-router-force-model-skipped"))
}

// Without a Claude subscription the classifier is billed API spend either
// way, so it is served on the model the client asked for rather than on a
// scorer substitute: Claude Code picks its classifier model deliberately.
func TestClassifier_NoSubscription_ServesRequestedModel(t *testing.T) {
	svc, fr, p, store := classifierPassthroughFixture(t, nil)
	rec, req := classifierRequest(t.Context())

	require.NoError(t, svc.ProxyMessages(claudeCreditFallbackContext(authedCtx(uuid.New().String())), []byte(classifierBody), rec, req))

	assert.Equal(t, 0, fr.routeCalls, "an API-billed classifier must not be scored")
	assert.Equal(t, classifierRequestedMdl, rec.Header().Get(requestcontext.HeaderRouterModel))
	assert.Equal(t, classifierModelReason, rec.Header().Get(requestcontext.HeaderRouterDecision))
	require.Len(t, p.proxyBodies, 1)
	assert.Equal(t, classifierBody, string(p.proxyBodies[0]))
	assertNoPinWrite(t, store)
}

// An installation allowlist without the requested model leaves the
// classifier to the scorer instead of refusing it.
func TestClassifier_RequestedModelNotAllowed_IsScored(t *testing.T) {
	svc, fr, _, store := classifierPassthroughFixture(t, nil)
	rec, req := classifierRequest(t.Context())
	ctx := context.WithValue(authedCtx(uuid.New().String()), requestcontext.InstallationAllowedModelsContextKey{}, []string{classifierScorerPickMdl})

	require.NoError(t, svc.ProxyMessages(ctx, []byte(classifierBody), rec, req))

	assert.Equal(t, 1, fr.routeCalls)
	assert.Equal(t, classifierScorerPickMdl, rec.Header().Get(requestcontext.HeaderRouterModel))
	assertNoPinWrite(t, store)
}

// A spent Claude subscription sent only as a request header falls back to the
// deployment key, still on the requested model.
func TestClassifier_ExhaustedHeaderSubscription_ServesRequestedModel(t *testing.T) {
	svc, fr, _, _ := classifierPassthroughFixture(t, exhaustedObserver())
	svc = svc.WithDeploymentKeyedProviders(map[string]struct{}{providers.ProviderAnthropic: {}})
	rec, req := classifierRequest(t.Context())
	req.Header.Set("Authorization", "Bearer "+bypassSubToken)

	require.NoError(t, svc.ProxyMessages(claudeCreditFallbackContext(authedCtx(uuid.New().String())), []byte(classifierBody), rec, req))

	assert.Equal(t, 0, fr.routeCalls)
	assert.Equal(t, classifierRequestedMdl, rec.Header().Get(requestcontext.HeaderRouterModel))
}

// A main-loop turn with the same subscription and no usage-bypass opt-in is
// unchanged: the classifier lane must not widen into a general passthrough.
func TestClassifier_MainLoopWithSubscription_StillScored(t *testing.T) {
	svc, fr, _, _ := classifierPassthroughFixture(t, nil)
	rec, req := classifierRequest(t.Context())
	mainLoop := `{"model":"` + classifierRequestedMdl + `","max_tokens":4096,"messages":[{"role":"user","content":"hello"}]}`

	require.NoError(t, svc.ProxyMessages(classifierSubscriptionCtx(), []byte(mainLoop), rec, req))

	assert.Equal(t, 1, fr.routeCalls, "without the usage-bypass opt-in a main-loop turn is scored")
	assert.NotEqual(t, classifierPassthroughReason, rec.Header().Get(requestcontext.HeaderRouterDecision))
}

// A /force-model pin is for the conversation; Claude Code's classifier calls
// keep the model they asked for.
func TestClassifier_ForceModel_DoesNotApply(t *testing.T) {
	svc, fr, p, store := classifierPassthroughFixture(t, nil)
	store.hasPin = true
	store.pin = sessionpin.Pin{
		Provider: providers.ProviderAnthropic, Model: classifierScorerPickMdl,
		Reason: translate.ReasonUserForceModel, PinnedUntil: time.Now().Add(24 * time.Hour),
	}
	rec, req := classifierRequest(t.Context())

	require.NoError(t, svc.ProxyMessages(classifierSubscriptionCtx(), []byte(classifierBody), rec, req))

	assert.Equal(t, 0, fr.routeCalls)
	assert.Equal(t, classifierPassthroughReason, rec.Header().Get(requestcontext.HeaderRouterDecision))
	assert.Equal(t, classifierRequestedMdl, rec.Header().Get(requestcontext.HeaderRouterModel))
	require.Len(t, p.proxyBodies, 1)
	assert.Contains(t, string(p.proxyBodies[0]), `"model":"`+classifierRequestedMdl+`"`)
	assert.Equal(t, "classifier", rec.Result().Header.Get("x-router-force-model-skipped"))
}

// An observed-exhausted subscription would 429; the passthrough disengages and
// the classifier serves on the deployment key, on the requested model.
func TestClassifier_ExhaustedSubscription_ServesOnDeploymentKey(t *testing.T) {
	svc, fr, p, store := classifierPassthroughFixture(t, exhaustedObserver())
	svc = svc.WithDeploymentKeyedProviders(map[string]struct{}{providers.ProviderAnthropic: {}})
	rec, req := classifierRequest(t.Context())

	require.NoError(t, svc.ProxyMessages(classifierSubscriptionCtx(), []byte(classifierBody), rec, req))

	assert.Equal(t, 0, fr.routeCalls, "a classifier is never scored")
	assert.NotEqual(t, classifierPassthroughReason, rec.Header().Get(requestcontext.HeaderRouterDecision))
	require.Len(t, p.proxyCreds, 1)
	if creds := p.proxyCreds[0]; creds != nil {
		assert.False(t, creds.OAuth, "the spent subscription must not be forwarded when a fallback key exists")
	}
	assertNoPinWrite(t, store)
}

// With no deployment / BYOK key to fall through to, the scored turn is refused
// before dispatch instead of sending the spent subscription.
func TestClassifier_ExhaustedSubscription_NoFallbackRefusesBeforeDispatch(t *testing.T) {
	svc, fr, p, _ := classifierPassthroughFixture(t, exhaustedObserver())
	rec, req := classifierRequest(t.Context())

	require.ErrorIs(t, svc.ProxyMessages(classifierSubscriptionCtx(), []byte(classifierBody), rec, req), credentials.ErrSubscriptionPoolExhausted)
	assert.Equal(t, 0, fr.routeCalls)
	assert.Empty(t, p.proxyCreds, "known spent credential cannot be dispatched")
}

func TestClassifier_SubscriptionOnly_Exhausted_Refuses402(t *testing.T) {
	svc, _, p, _ := classifierPassthroughFixture(t, exhaustedObserver())
	rec, req := classifierRequest(t.Context())

	err := svc.ProxyMessages(billing.WithSubscriptionOnly(classifierSubscriptionCtx(), billing.SubscriptionOnlyCreditsDepleted), []byte(classifierBody), rec, req)

	require.Error(t, err)
	require.ErrorIs(t, err, credentials.ErrCreditsExhaustedSubscriptionUnavailable)
	assert.Empty(t, p.proxyBodies, "no paid dispatch may occur when the subscription cannot serve the classifier")
}

func TestClassifier_SubscriptionOnly_VerifiedEnterpriseOverage_PassesThrough(t *testing.T) {
	obs := usage.NewObserver([]byte("salt"), 10*time.Minute, time.Now)
	obs.Record(obs.Key([]byte(bypassSubToken)), usage.Snapshot{
		RepresentativeClaim: usage.AnthropicClaimOverage,
		OverageInUse:        true,
		UnifiedResetAt:      time.Now().Add(72 * time.Hour),
	})
	svc, fr, p, _ := classifierPassthroughFixture(t, obs)
	svc.WithClaudeSubscriptionPlanReader(fixedSubscriptionPlanReader{providers.SubscriptionPlanEnterprise})
	rec, req := classifierRequest(t.Context())

	require.NoError(t, svc.ProxyMessages(billing.WithSubscriptionOnly(classifierSubscriptionCtx(), billing.SubscriptionOnlyCreditsDepleted), []byte(classifierBody), rec, req))

	assert.Equal(t, 0, fr.routeCalls, "a usage-billed seat's classifier must not be scored")
	require.Len(t, p.proxyBodies, 1)
	assert.Contains(t, string(p.proxyBodies[0]), `"model":"`+classifierRequestedMdl+`"`)
	assert.Equal(t, classifierPassthroughReason, rec.Header().Get(requestcontext.HeaderRouterDecision))
}

// A passthrough that hits a retryable upstream error falls back to the routed
// path exactly like usage bypass, and the reroute still anchors no pin.
func TestClassifier_PassthroughRetryable_FallsBackToRoutedDispatch_NoPin(t *testing.T) {
	limit := &providers.UpstreamErrorResponse{
		Status: http.StatusTooManyRequests,
		Headers: http.Header{
			"anthropic-ratelimit-unified-weekly-limit":     []string{"100000"},
			"anthropic-ratelimit-unified-weekly-reset":     []string{"2025-12-31T00:00:00Z"},
			"anthropic-ratelimit-unified-weekly-remaining": []string{"0"},
		},
		Body: []byte(`{"type":"error","error":{"type":"rate_limit_error","message":"weekly limit exceeded"}}`),
	}
	fr := &fakeRouter{decision: router.Decision{Provider: providers.ProviderAnthropic, Model: classifierScorerPickMdl, Reason: "cluster:v0.2"}}
	inner := &fakeProvider{proxyResponse: func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"msg_1","type":"message","role":"assistant","model":"` + classifierScorerPickMdl + `","content":[{"type":"text","text":"hi"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`))
	}}
	upstream := &swapErrProvider{first: limit, second: nil, inner: inner}
	store := newFakePinStore()
	svc := proxy.WithStrategyPorts(proxy.NewService(fr, dispatch.NewClients(map[string]providers.Client{providers.ProviderAnthropic: upstream}), nil, store, false, providers.ProviderAnthropic, classifierRequestedMdl, nil), hmm.ServingPorts())
	rec, req := classifierRequest(t.Context())

	require.NoError(t, svc.ProxyMessages(classifierSubscriptionCtx(), []byte(classifierBody), rec, req))

	assert.Equal(t, 2, upstream.calls, "passthrough attempt, then the routed dispatch")
	assert.Equal(t, 1, fr.routeCalls, "the scorer runs once, on the reroute")
	assert.NotEqual(t, http.StatusTooManyRequests, rec.Code, "the passthrough 429 must not reach the client")
	assert.Equal(t, classifierScorerPickMdl, rec.Header().Get(requestcontext.HeaderRouterModel))
	assert.Equal(t, "cluster:v0.2", rec.Header().Get(requestcontext.HeaderRouterDecision))
	assert.Equal(t, 1, store.getCalls, "the reroute must not load the conversation's pin for a classifier")
	assertNoPinWrite(t, store)
}

func TestClassifier_ExplicitForceHeaderReportsSkip(t *testing.T) {
	svc, _, _, _ := classifierPassthroughFixture(t, nil)
	rec, req := classifierRequest(t.Context())
	req.Header.Set(requestcontext.ForceModelHeader, "opus")
	ctx := claudeCreditFallbackContext(authedCtx(uuid.New().String()))

	require.NoError(t, svc.ProxyMessages(ctx, []byte(classifierBody), rec, req))

	assert.Equal(t, "classifier", rec.Result().Header.Get("x-router-force-model-skipped"))
	assert.Equal(t, classifierRequestedMdl, rec.Header().Get(requestcontext.HeaderRouterModel))
	assert.Equal(t, classifierModelReason, rec.Header().Get(requestcontext.HeaderRouterDecision))
}
