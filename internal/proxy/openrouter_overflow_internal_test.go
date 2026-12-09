package proxy

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/flags"
	"weave-os/router/internal/inference"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/candidates"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/subscriptions"

	"github.com/stretchr/testify/require"
)

type overflowDispatch struct {
	svc        *Service
	anthropic  *fakeClient
	openRouter *fakeClient
	served     []router.Decision
}

func newOverflowDispatch(activeProviders map[subscriptions.Provider]bool) *overflowDispatch {
	d := &overflowDispatch{
		anthropic:  &fakeClient{name: providers.ProviderAnthropic, outcomes: []fakeOutcome{{writeBytes: []byte("anthropic answer")}}},
		openRouter: &fakeClient{name: providers.ProviderOpenRouter, outcomes: []fakeOutcome{{writeBytes: []byte("openrouter answer")}}},
	}
	d.svc = withHMMPorts(NewService(stateModelRouter{}, dispatch.NewClients(map[string]providers.Client{providers.ProviderAnthropic: d.anthropic, providers.ProviderOpenRouter: d.openRouter}), nil, nil, false, "", "", nil)).
		WithManagedSubscriptions(&stateModelLeaser{activeProviders: activeProviders})
	d.svc.credentials.KeyedProviders = map[string]struct{}{providers.ProviderAnthropic: {}, providers.ProviderOpenAI: {}, providers.ProviderOpenRouter: {}}
	return d
}

func overflowContext(exhausted bool) context.Context {
	ctx := managedSubscriptionTestContext()
	if exhausted {
		ctx = exhaustedManagedSubscriptionContext()
	}
	return flags.WithOverrides(ctx, flags.Overrides{Bools: map[flags.Key]bool{flags.KeySubscriptionExhaustedOpenRouterOnly: true, flags.KeyClaudeEnterpriseOnly: false}})
}

func (d *overflowDispatch) attempt() dispatch.UpstreamAttempt {
	return func(attemptCtx context.Context, decision router.Decision, client dispatch.Upstream) error {
		d.served = append(d.served, decision)
		return client.Proxy(attemptCtx, decision, providers.PreparedRequest{}, httptest.NewRecorder(), httptest.NewRequestWithContext(attemptCtx, http.MethodPost, "/v1/messages", nil))
	}
}

func (d *overflowDispatch) run(ctx context.Context, laneRequest bool) error {
	rec := httptest.NewRecorder()
	in := dispatch.FailoverInputs{
		Writer: rec, Prelude: newPreludeBuffer(rec),
		InitialDecision:  router.Decision{Model: stateClaudeModel, Provider: providers.ProviderAnthropic},
		Bindings:         []catalog.ProviderBinding{{Provider: providers.ProviderAnthropic}},
		Attempt:          d.attempt(),
		Purpose:          inference.PurposeAnthropicMessages,
		BuildAlternative: func(router.Decision) (dispatch.UpstreamAttempt, error) { return d.attempt(), nil },
	}
	if laneRequest {
		in.SubscriptionStateRequest = &router.Request{
			Candidates: router.Candidates{
				AllowedModels: allowedModelsForRequest(ctx),
			},
			EnabledProviders: candidates.ModelSet([]string{providers.ProviderAnthropic, providers.ProviderOpenAI, providers.ProviderOpenRouter}),
		}
	}
	_, err := fallbackFor(d.svc).Dispatch(ctx, in)
	return err
}

func TestOpenRouterOverflowServesExhaustedSubscriptionOnOpenRouter(t *testing.T) {
	d := newOverflowDispatch(map[subscriptions.Provider]bool{})

	require.NoError(t, d.run(overflowContext(true), true))

	require.Equal(t, 0, d.anthropic.calls, "an exhausted subscription must not fall back to the direct Anthropic key")
	require.Equal(t, 1, d.openRouter.calls)
	require.Equal(t, []router.Decision{{Model: stateClaudeModel, Provider: providers.ProviderOpenRouter}}, servedTargets(d.served))
}

func TestOpenRouterOverflowKeepsLiveSubscriptionFirst(t *testing.T) {
	d := newOverflowDispatch(map[subscriptions.Provider]bool{subscriptions.ProviderClaude: true})

	require.NoError(t, d.run(overflowContext(false), true))

	require.Equal(t, 1, d.anthropic.calls)
	require.Equal(t, 0, d.openRouter.calls)
	require.Equal(t, []router.Decision{{Model: stateClaudeModel, Provider: providers.ProviderAnthropic}}, servedTargets(d.served))
}

func TestOpenRouterOverflowFailsClosedWhenOpenRouterExcluded(t *testing.T) {
	d := newOverflowDispatch(map[subscriptions.Provider]bool{})
	ctx := context.WithValue(overflowContext(true), requestcontext.InstallationExcludedProvidersContextKey{}, []string{providers.ProviderOpenRouter})

	require.Error(t, d.run(ctx, true))

	require.Equal(t, 0, d.anthropic.calls)
	require.Equal(t, 0, d.openRouter.calls)
}

func TestOpenRouterOverflowRewritesPaidRescueOutsideLane(t *testing.T) {
	d := newOverflowDispatch(map[subscriptions.Provider]bool{})

	require.NoError(t, d.run(subscriptionStatePaidRescueContext(overflowContext(true), stateClaudeModel), false))

	require.Equal(t, 0, d.anthropic.calls)
	require.Equal(t, []router.Decision{{Model: stateClaudeModel, Provider: providers.ProviderOpenRouter}}, servedTargets(d.served))
}

func TestOpenRouterOverflowOffKeepsDirectPaidFallback(t *testing.T) {
	d := newOverflowDispatch(map[subscriptions.Provider]bool{})
	ctx := context.WithValue(exhaustedManagedSubscriptionContext(), requestcontext.InstallationSubscriptionModelsWhenInactiveContextKey{}, []string{stateClaudeModel})

	require.NoError(t, d.run(ctx, true))

	require.Equal(t, 0, d.openRouter.calls)
	require.Equal(t, []router.Decision{{Model: stateClaudeModel, Provider: providers.ProviderAnthropic}}, servedTargets(d.served))
}

func TestOpenRouterOverflowModelsKeepOnlyOpenRouterServedModels(t *testing.T) {
	ctx := overflowContext(false)
	require.Contains(t, installationSubscriptionModelsWhenInactiveFromContext(ctx), stateClaudeModel)
	require.NotContains(t, installationSubscriptionModelsWhenInactiveFromContext(ctx), "claude-opus-4-0")

	configured := context.WithValue(ctx, requestcontext.InstallationSubscriptionModelsWhenInactiveContextKey{}, []string{"claude-opus-4-0", "gpt-5.4", "gemini-2.5-pro"})
	require.Equal(t, []string{"gpt-5.4"}, installationSubscriptionModelsWhenInactiveFromContext(configured))
}

func servedTargets(served []router.Decision) []router.Decision {
	out := make([]router.Decision, 0, len(served))
	for _, decision := range served {
		out = append(out, router.Decision{Model: decision.Model, Provider: decision.Provider})
	}
	return out
}

func TestOpenRouterOverflowServesConfiguredModelRoutingCannotSee(t *testing.T) {
	d := newOverflowDispatch(map[subscriptions.Provider]bool{})
	d.svc.credentials.KeyedProviders = map[string]struct{}{providers.ProviderAnthropic: {}, providers.ProviderOpenRouter: {}}
	ctx := context.WithValue(overflowContext(true), requestcontext.InstallationSubscriptionModelsWhenInactiveContextKey{}, []string{"gpt-5.4"})

	require.NoError(t, d.run(ctx, true))

	require.Equal(t, 0, d.anthropic.calls)
	require.Equal(t, []router.Decision{{Model: "gpt-5.4", Provider: providers.ProviderOpenRouter}}, servedTargets(d.served))
}

func TestOpenRouterOverflowSkipsForceModelOnlyBindings(t *testing.T) {
	ctx := flags.WithOverrides(context.Background(), flags.Overrides{Bools: map[flags.Key]bool{flags.KeySubscriptionExhaustedOpenRouterOnly: true}})

	neon := openRouterOverflowTarget(ctx, router.Decision{Model: router.ModelGemini4Neon, Provider: providers.ProviderGoogle})
	require.Equal(t, providers.ProviderGoogle, neon.Provider, "force-only bindings must stay out of the subscription overflow lane")

	entry, ok := catalog.ByID("deepseek/deepseek-v4-pro")
	require.True(t, ok)
	normal := false
	for _, b := range entry.Providers {
		if b.Provider == providers.ProviderOpenRouter && !b.ForceModelOnly {
			normal = true
		}
	}
	require.True(t, normal, "catalog fixture must include a normal OpenRouter binding")
	other := openRouterOverflowTarget(ctx, router.Decision{Model: entry.ID, Provider: providers.ProviderOpenAI})
	require.Equal(t, providers.ProviderOpenRouter, other.Provider)
}

func TestOpenRouterOverflowForcedPinRewritesButRequiresOwnKey(t *testing.T) {
	ctx := flags.WithOverrides(context.Background(), flags.Overrides{Bools: map[flags.Key]bool{flags.KeySubscriptionExhaustedOpenRouterOnly: true}})
	forced := router.Decision{Model: router.ModelGemini4Neon, Provider: providers.ProviderGoogle, Reason: router.ReasonUserForceModel}

	rewritten := openRouterOverflowTarget(ctx, forced)
	require.Equal(t, providers.ProviderOpenRouter, rewritten.Provider)

	d := newOverflowDispatch(map[subscriptions.Provider]bool{})
	d.svc.credentials.KeyedProviders = nil
	require.Empty(t, d.svc.openRouterOverflowBindings(ctx, rewritten), "a force-only binding must never be funded by the deployment key")

	d.svc.credentials.KeyedProviders = map[string]struct{}{providers.ProviderOpenRouter: {}}
	require.Empty(t, d.svc.openRouterOverflowBindings(ctx, rewritten), "the deployment OpenRouter key must not fund a force-only binding")

	byokCtx := context.WithValue(ctx, credentials.ExternalAPIKeysContextKey{}, []*auth.ExternalAPIKey{{Provider: providers.ProviderOpenRouter, Plaintext: []byte("synthetic-byok")}})
	require.Len(t, d.svc.openRouterOverflowBindings(byokCtx, rewritten), 1, "a caller-owned OpenRouter key funds the force-only binding")

	unforced := openRouterOverflowTarget(ctx, router.Decision{Model: router.ModelGemini4Neon, Provider: providers.ProviderGoogle})
	require.Equal(t, providers.ProviderGoogle, unforced.Provider)
}
