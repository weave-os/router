package proxy

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/inference"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/candidates"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/subscriptions"
)

// After a session's Codex pool is exhausted on provider 5xx and the included
// lane rescues it on Claude, a new user prompt shortly after must not walk the
// overloaded pool again: that is the GPT -> Claude -> GPT flip at every prompt.
func TestSubscriptionStatePoolOverloadHoldsSessionOffModel(t *testing.T) {
	overloaded := fakeOutcome{err: &providers.UpstreamErrorResponse{Status: http.StatusBadGateway, Body: []byte(`{"error":{"message":"Our servers are currently overloaded. Please try again later.","type":"server_error"}}`)}}
	codex := &fakeClient{name: providers.ProviderOpenAI, outcomes: []fakeOutcome{overloaded, overloaded, overloaded}}
	claude := &fakeClient{name: providers.ProviderAnthropic, outcomes: []fakeOutcome{{writeBytes: []byte("first answer")}, {writeBytes: []byte("second answer")}}}
	svc := withHMMPorts(NewService(stateModelRouter{}, dispatch.NewClients(map[string]providers.Client{providers.ProviderAnthropic: claude, providers.ProviderOpenAI: codex}), nil, nil, false, "", "", nil)).
		WithManagedSubscriptions(&stateModelLeaser{activeProviders: map[subscriptions.Provider]bool{subscriptions.ProviderClaude: true, subscriptions.ProviderCodex: true}})
	now := time.Date(2026, 11, 4, 6, 41, 0, 0, time.UTC)
	svc.clock = func() time.Time { return now }

	serve := func() router.Decision {
		ctx := context.WithValue(managedSubscriptionTestContext(), credentials.ManagedSubscriptionProvidersContextKey{}, map[auth.SubscriptionProvider]struct{}{auth.SubscriptionProviderClaude: {}, auth.SubscriptionProviderCodex: {}})
		ctx = context.WithValue(ctx, requestcontext.InstallationIDContextKey{}, "11111111-1111-1111-1111-111111111111")
		ctx = context.WithValue(ctx, ClientIdentityContextKey{}, ClientIdentity{SessionID: "codex-session"})
		ctx = context.WithValue(ctx, requestcontext.InstallationSubscriptionModelsWhenActiveContextKey{}, []string{stateCodexModel, stateClaudeModel})
		ctx = context.WithValue(ctx, requestcontext.InstallationSubscriptionModelsWhenInactiveContextKey{}, []string{statePaidModel})
		ctx = requestcontext.WithTurnFailures(ctx)
		req := router.Request{Candidates: router.Candidates{AllowedModels: allowedModelsForRequest(ctx)}, EnabledProviders: candidates.ModelSet([]string{providers.ProviderAnthropic, providers.ProviderOpenAI})}
		rec := httptest.NewRecorder()
		buffer := newPreludeBuffer(rec)
		var winner router.Decision
		_, err := fallbackFor(svc).Dispatch(ctx, dispatch.FailoverInputs{
			Writer: rec, Prelude: buffer, SubscriptionStateRequest: &req,
			SubscriptionStateWinnerProvider: new(string),
			InitialDecision:                 router.Decision{Model: stateCodexModel, Provider: providers.ProviderOpenAI},
			Purpose:                         inference.PurposeAnthropicMessages,
			BuildAlternative: func(router.Decision) (dispatch.UpstreamAttempt, error) {
				return func(attemptCtx context.Context, decision router.Decision, client dispatch.Upstream) error {
					buffer.Seal()
					return client.Proxy(attemptCtx, decision, providers.PreparedRequest{}, buffer, httptest.NewRequestWithContext(attemptCtx, http.MethodPost, "/v1/messages", nil))
				}, nil
			},
			OnAlternative: func(decision router.Decision) { winner = decision },
		})
		require.NoError(t, err)
		return winner
	}

	require.Equal(t, stateClaudeModel, serve().Model)
	codexCalls := codex.calls
	require.Positive(t, codexCalls)

	now = now.Add(30 * time.Second)
	require.Equal(t, stateClaudeModel, serve().Model)
	require.Equal(t, codexCalls, codex.calls, "the overloaded pool must stay out for the session's next prompts")

	now = now.Add(10 * time.Minute)
	codex.outcomes = append(codex.outcomes[:codex.calls], fakeOutcome{writeBytes: []byte("recovered")})
	require.Equal(t, stateCodexModel, serve().Model, "the hold expires so a recovered pool serves again")
}

func TestSessionHoldAdaptiveBackoffAndResetOnSuccess(t *testing.T) {
	overloaded := fakeOutcome{err: &providers.UpstreamErrorResponse{Status: http.StatusBadGateway, Body: []byte(`{"error":{"message":"overloaded","type":"server_error"}}`)}}
	codex := &fakeClient{name: providers.ProviderOpenAI}
	claude := &fakeClient{name: providers.ProviderAnthropic}
	svc := withHMMPorts(NewService(stateModelRouter{}, dispatch.NewClients(map[string]providers.Client{providers.ProviderAnthropic: claude, providers.ProviderOpenAI: codex}), nil, nil, false, "", "", nil)).
		WithManagedSubscriptions(&stateModelLeaser{activeProviders: map[subscriptions.Provider]bool{subscriptions.ProviderClaude: true, subscriptions.ProviderCodex: true}})
	now := time.Date(2026, 11, 4, 6, 41, 0, 0, time.UTC)
	svc.clock = func() time.Time { return now }

	serve := func() router.Decision {
		ctx := context.WithValue(managedSubscriptionTestContext(), credentials.ManagedSubscriptionProvidersContextKey{}, map[auth.SubscriptionProvider]struct{}{auth.SubscriptionProviderClaude: {}, auth.SubscriptionProviderCodex: {}})
		ctx = context.WithValue(ctx, requestcontext.InstallationIDContextKey{}, "11111111-1111-1111-1111-111111111111")
		ctx = context.WithValue(ctx, ClientIdentityContextKey{}, ClientIdentity{SessionID: "adaptive-session"})
		ctx = context.WithValue(ctx, requestcontext.InstallationSubscriptionModelsWhenActiveContextKey{}, []string{stateCodexModel, stateClaudeModel})
		ctx = context.WithValue(ctx, requestcontext.InstallationSubscriptionModelsWhenInactiveContextKey{}, []string{statePaidModel})
		ctx = requestcontext.WithTurnFailures(ctx)
		req := router.Request{Candidates: router.Candidates{AllowedModels: allowedModelsForRequest(ctx)}, EnabledProviders: candidates.ModelSet([]string{providers.ProviderAnthropic, providers.ProviderOpenAI})}
		rec := httptest.NewRecorder()
		buffer := newPreludeBuffer(rec)
		var winner router.Decision
		_, err := fallbackFor(svc).Dispatch(ctx, dispatch.FailoverInputs{
			Writer: rec, Prelude: buffer, SubscriptionStateRequest: &req,
			SubscriptionStateWinnerProvider: new(string),
			InitialDecision:                 router.Decision{Model: stateCodexModel, Provider: providers.ProviderOpenAI},
			Purpose:                         inference.PurposeAnthropicMessages,
			BuildAlternative: func(router.Decision) (dispatch.UpstreamAttempt, error) {
				return func(attemptCtx context.Context, decision router.Decision, client dispatch.Upstream) error {
					buffer.Seal()
					return client.Proxy(attemptCtx, decision, providers.PreparedRequest{}, buffer, httptest.NewRequestWithContext(attemptCtx, http.MethodPost, "/v1/messages", nil))
				}, nil
			},
			OnAlternative: func(decision router.Decision) { winner = decision },
		})
		require.NoError(t, err)
		return winner
	}

	failCodex := func() {
		codex.outcomes = append(codex.outcomes[:codex.calls], overloaded, overloaded, overloaded)
		claude.outcomes = append(claude.outcomes[:claude.calls], fakeOutcome{writeBytes: []byte("claude")})
	}

	// Strike 1 -> 1m hold.
	failCodex()
	require.Equal(t, stateClaudeModel, serve().Model)
	callsAfter1 := codex.calls
	now = now.Add(45 * time.Second)
	claude.outcomes = append(claude.outcomes[:claude.calls], fakeOutcome{writeBytes: []byte("claude")})
	require.Equal(t, stateClaudeModel, serve().Model)
	require.Equal(t, callsAfter1, codex.calls, "strike 1 holds for 1m")

	// After 1m expires, Strike 2 -> 3m hold.
	now = now.Add(20 * time.Second)
	failCodex()
	require.Equal(t, stateClaudeModel, serve().Model)
	require.Greater(t, codex.calls, callsAfter1, "strike 1 hold expired after 1m")
	callsAfter2 := codex.calls
	now = now.Add(2 * time.Minute)
	claude.outcomes = append(claude.outcomes[:claude.calls], fakeOutcome{writeBytes: []byte("claude")})
	require.Equal(t, stateClaudeModel, serve().Model)
	require.Equal(t, callsAfter2, codex.calls, "strike 2 holds for 3m")

	// After 3m expires, Strike 3 -> 5m hold.
	now = now.Add(65 * time.Second)
	failCodex()
	require.Equal(t, stateClaudeModel, serve().Model)
	require.Greater(t, codex.calls, callsAfter2, "strike 2 hold expired after 3m")
	callsAfter3 := codex.calls
	now = now.Add(4 * time.Minute)
	claude.outcomes = append(claude.outcomes[:claude.calls], fakeOutcome{writeBytes: []byte("claude")})
	require.Equal(t, stateClaudeModel, serve().Model)
	require.Equal(t, callsAfter3, codex.calls, "strike 3 holds for 5m")

	// After 5m expires, Strike 4 -> 10m cap.
	now = now.Add(65 * time.Second)
	failCodex()
	require.Equal(t, stateClaudeModel, serve().Model)
	require.Greater(t, codex.calls, callsAfter3, "strike 3 hold expired after 5m")
	callsAfter4 := codex.calls
	now = now.Add(9 * time.Minute)
	claude.outcomes = append(claude.outcomes[:claude.calls], fakeOutcome{writeBytes: []byte("claude")})
	require.Equal(t, stateClaudeModel, serve().Model)
	require.Equal(t, callsAfter4, codex.calls, "strike 4 holds for 10m")

	// After 10m expires, Codex succeeds -> resets strikes back to 1m on a future failure.
	now = now.Add(65 * time.Second)
	codex.outcomes = append(codex.outcomes[:codex.calls], fakeOutcome{writeBytes: []byte("codex ok")})
	require.Equal(t, stateCodexModel, serve().Model)

	failCodex()
	require.Equal(t, stateClaudeModel, serve().Model)
	callsAfterReset := codex.calls
	now = now.Add(65 * time.Second)
	codex.outcomes = append(codex.outcomes[:codex.calls], fakeOutcome{writeBytes: []byte("codex ok again")})
	require.Equal(t, stateCodexModel, serve().Model)
	require.Greater(t, codex.calls, callsAfterReset, "success reset backoff back to 1m")
}

func TestHeldSolePoolSkipsToPaidWhenCreditsAllowed(t *testing.T) {
	codex := &fakeClient{name: providers.ProviderOpenAI, outcomes: []fakeOutcome{{writeBytes: []byte("codex")}}}
	paid := &fakeClient{name: providers.ProviderOpenRouter, outcomes: []fakeOutcome{{writeBytes: []byte("paid")}}}
	svc := withHMMPorts(NewService(stateModelRouter{}, dispatch.NewClients(map[string]providers.Client{
		providers.ProviderOpenAI:     codex,
		providers.ProviderOpenRouter: paid,
	}), nil, nil, false, "", "", nil)).
		WithManagedSubscriptions(&stateModelLeaser{activeProviders: map[subscriptions.Provider]bool{subscriptions.ProviderCodex: true}})
	now := time.Date(2026, 11, 4, 6, 41, 0, 0, time.UTC)
	svc.clock = func() time.Time { return now }

	turnCtx := func() context.Context {
		ctx := context.WithValue(managedSubscriptionTestContext(), credentials.ManagedSubscriptionProvidersContextKey{}, map[auth.SubscriptionProvider]struct{}{auth.SubscriptionProviderCodex: {}})
		ctx = context.WithValue(ctx, requestcontext.InstallationIDContextKey{}, "11111111-1111-1111-1111-111111111111")
		ctx = context.WithValue(ctx, ClientIdentityContextKey{}, ClientIdentity{SessionID: "codex-only-session"})
		ctx = context.WithValue(ctx, requestcontext.InstallationSubscriptionModelsWhenActiveContextKey{}, []string{stateCodexModel})
		ctx = context.WithValue(ctx, requestcontext.InstallationSubscriptionModelsWhenInactiveContextKey{}, []string{statePaidModel})
		return requestcontext.WithTurnFailures(ctx)
	}

	held := turnCtx()
	markSubscriptionPoolUnavailable(held, subscriptions.ProviderCodex, now)
	svc.holdSessionOffSubscriptionPool(held, providers.ProviderOpenAI, stateCodexModel)

	ctx := turnCtx()
	req := router.Request{
		Candidates:       router.Candidates{AllowedModels: allowedModelsForRequest(ctx)},
		EnabledProviders: candidates.ModelSet([]string{providers.ProviderOpenAI, providers.ProviderOpenRouter}),
	}
	rec := httptest.NewRecorder()
	buffer := newPreludeBuffer(rec)
	var winner router.Decision
	_, err := fallbackFor(svc).Dispatch(ctx, dispatch.FailoverInputs{
		Writer: rec, Prelude: buffer, SubscriptionStateRequest: &req,
		SubscriptionStateWinnerProvider: new(string),
		InitialDecision:                 router.Decision{Model: stateCodexModel, Provider: providers.ProviderOpenAI},
		Purpose:                         inference.PurposeAnthropicMessages,
		BuildAlternative: func(router.Decision) (dispatch.UpstreamAttempt, error) {
			return func(attemptCtx context.Context, decision router.Decision, client dispatch.Upstream) error {
				buffer.Seal()
				return client.Proxy(attemptCtx, decision, providers.PreparedRequest{}, buffer, httptest.NewRequestWithContext(attemptCtx, http.MethodPost, "/v1/messages", nil))
			}, nil
		},
		OnAlternative: func(decision router.Decision) { winner = decision },
	})
	require.NoError(t, err)
	require.Equal(t, statePaidModel, winner.Model)
	require.Equal(t, 0, codex.calls, "held sole pool must skip Codex and go straight to paid fallback")
	require.Equal(t, 1, paid.calls)

	// When the request allowlist excludes all paid fallback models, the held
	// sole pool must still be tried as last resort rather than failing.
	narrowCtx := turnCtx()
	narrowReq := router.Request{
		Candidates:       router.Candidates{AllowedModels: candidates.ModelSet([]string{stateCodexModel})},
		EnabledProviders: candidates.ModelSet([]string{providers.ProviderOpenAI, providers.ProviderOpenRouter}),
	}
	narrowRec := httptest.NewRecorder()
	narrowBuf := newPreludeBuffer(narrowRec)
	var narrowWinner router.Decision
	_, err = fallbackFor(svc).Dispatch(narrowCtx, dispatch.FailoverInputs{
		Writer: narrowRec, Prelude: narrowBuf, SubscriptionStateRequest: &narrowReq,
		SubscriptionStateWinnerProvider: new(string),
		InitialDecision:                 router.Decision{Model: stateCodexModel, Provider: providers.ProviderOpenAI},
		Purpose:                         inference.PurposeAnthropicMessages,
		BuildAlternative: func(router.Decision) (dispatch.UpstreamAttempt, error) {
			return func(attemptCtx context.Context, decision router.Decision, client dispatch.Upstream) error {
				narrowBuf.Seal()
				return client.Proxy(attemptCtx, decision, providers.PreparedRequest{}, narrowBuf, httptest.NewRequestWithContext(attemptCtx, http.MethodPost, "/v1/messages", nil))
			}, nil
		},
		OnAlternative: func(decision router.Decision) { narrowWinner = decision },
	})
	require.NoError(t, err)
	require.Equal(t, stateCodexModel, narrowWinner.Model)
	require.Equal(t, 1, codex.calls, "held sole pool must be tried when request allowlist excludes paid fallback")
}

func TestSessionHoldCoversSiblingModelsOnThePool(t *testing.T) {
	svc := wireCredentialPorts(&Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts(), clock: time.Now})
	ctx := context.WithValue(credentials.WithManagedSubscriptionUsage(context.Background()), ClientIdentityContextKey{}, ClientIdentity{SessionID: "codex-session"})
	markSubscriptionPoolUnavailable(ctx, subscriptions.ProviderCodex, svc.clock.Now())
	svc.holdSessionOffSubscriptionPool(ctx, providers.ProviderOpenAI, stateCodexModel)

	sibling := "gpt-6-luna"
	_, known := catalog.ByID(sibling)
	require.True(t, known)
	require.Equal(t, []string{stateClaudeModel}, svc.withoutHeldSubscriptionModels(ctx, []string{stateCodexModel, sibling, stateClaudeModel}),
		"every model on the held pool stays out, not just the one that failed")
}
