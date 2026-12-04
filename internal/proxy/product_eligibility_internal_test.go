package proxy

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/billing"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/credentials/usage"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/ingress"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/router/eligibility"
	"weave-os/router/internal/router/turntype"
	"weave-os/router/internal/subscriptions/entitlement"
	"weave-os/router/internal/translate"

	"github.com/google/uuid"
)

func maxScopedContext() context.Context {
	return entitlement.WithProductScope(context.Background(), entitlement.PlanMax)
}

func TestMaxRequestCarriesTheBoundaryAndHardExclusions(t *testing.T) {
	svc := &Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts()}

	req := svc.withPolicyRequestContext(maxScopedContext(), router.Request{})

	assert.True(t, req.ProductEligibility.Restricts())
	// Desugared into the HARD set, not AutomaticExcludedModels: a router may
	// drop the soft set to keep a pool non-empty, which would serve exactly
	// the models Max does not sell.
	assert.Contains(t, req.Candidates.ExcludedModels, "claude-opus-4-8")
	assert.Contains(t, req.Candidates.ExcludedModels, "muse-spark-1.3")
	assert.NotContains(t, req.Candidates.ExcludedModels, "deepseek/deepseek-v4-pro")
	assert.NotContains(t, req.Candidates.AutomaticExcludedModels, "claude-opus-4-8")
}

func TestUnsubscribedRequestKeepsUnrestrictedRouting(t *testing.T) {
	svc := &Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts()}

	req := svc.withPolicyRequestContext(context.Background(), router.Request{})

	assert.False(t, req.ProductEligibility.Restricts())
	assert.Empty(t, req.Candidates.ExcludedModels)
}

// A router that reaches a closed-source model anyway — from a pin, a fallback
// table, or its deployed-set default — is refused rather than dispatched.
func TestMaxRouteRefusesAClosedSourceDecision(t *testing.T) {
	closedRouter := &registryRouter{decision: router.Decision{Model: "claude-opus-4-8", Provider: providers.ProviderAnthropic}}
	svc := serviceWithDefaultRouter(closedRouter)

	_, err := svc.Route(maxScopedContext(), router.Request{})

	require.ErrorIs(t, err, eligibility.ErrModelIneligible)
	assert.Contains(t, err.Error(), "claude-opus-4-8")
}

func TestMaxRouteRefusesAnUnknownSourceDecision(t *testing.T) {
	unknownRouter := &registryRouter{decision: router.Decision{Model: "muse-spark-1.3", Provider: providers.ProviderMeta}}
	svc := serviceWithDefaultRouter(unknownRouter)

	_, err := svc.Route(maxScopedContext(), router.Request{})

	require.ErrorIs(t, err, eligibility.ErrModelIneligible)
}

func TestMaxRouteServesOpenSourceDecision(t *testing.T) {
	openRouter := &registryRouter{decision: router.Decision{Model: "deepseek/deepseek-v4-pro", Provider: providers.ProviderFireworks}}
	svc := serviceWithDefaultRouter(openRouter)

	decision, err := svc.Route(maxScopedContext(), router.Request{})

	require.NoError(t, err)
	assert.Equal(t, "deepseek/deepseek-v4-pro", decision.Model)
}

// Funding is orthogonal to eligibility: prepaid capacity, a billing override,
// and a covered included allowance all leave the boundary exactly as it was.
// Max sells an open-source-only boundary, so no book paying for the turn can
// buy a closed-source model.
func TestFundingCannotWidenMaxEligibility(t *testing.T) {
	closedRouter := &registryRouter{decision: router.Decision{Model: "claude-opus-4-8", Provider: providers.ProviderAnthropic}}
	svc := serviceWithDefaultRouter(closedRouter)

	for name, ctx := range map[string]context.Context{
		// Included allowance paying for the turn.
		"included coverage": entitlement.WithCoverage(maxScopedContext(), entitlement.Coverage{Plan: entitlement.PlanMax}),
		// Allowance spent, so the turn falls through to the prepaid and
		// organization books that fund it; the stamped scope still holds.
		"allowance spent, other funds paying": maxScopedContext(),
		// The org-wide billing override, the broadest funding escape hatch.
		"billing override": context.WithValue(maxScopedContext(), billing.HasOverrideContextKey, true),
	} {
		t.Run(name, func(t *testing.T) {
			req := svc.withPolicyRequestContext(ctx, router.Request{})
			assert.Contains(t, req.Candidates.ExcludedModels, "claude-opus-4-8")

			_, err := svc.Route(ctx, router.Request{})
			require.ErrorIs(t, err, eligibility.ErrModelIneligible)
		})
	}
}

// The turn loop mints decisions the routed pool never produced — a session
// pin, a hard-pinned auxiliary turn, /force-model. They all reach the
// provider through dispatchWithFallback, which is where the boundary is
// terminal.
func TestDispatchRefusesAnIneligibleDecisionTheTurnLoopMinted(t *testing.T) {
	anthropic := &fakeClient{name: providers.ProviderAnthropic, outcomes: []fakeOutcome{{writeBytes: []byte("served")}}}
	svc := newServiceWithProviders(t, map[string]providers.Client{providers.ProviderAnthropic: anthropic})

	rec := httptest.NewRecorder()
	in := plannedInputs(t.Context(), rec, newPreludeBuffer(rec), []catalog.ProviderBinding{{Provider: providers.ProviderAnthropic}}, nil)
	in.InitialDecision = router.Decision{Model: "claude-opus-4-8", Provider: providers.ProviderAnthropic}

	_, err := fallbackFor(svc).Dispatch(maxScopedContext(), in)

	require.ErrorIs(t, err, eligibility.ErrModelIneligible)
	assert.Zero(t, anthropic.calls)
}

func TestDispatchServesAnEligibleDecision(t *testing.T) {
	fireworks := &fakeClient{name: providers.ProviderFireworks, outcomes: []fakeOutcome{{writeBytes: []byte("served")}}}
	svc := newServiceWithProviders(t, map[string]providers.Client{providers.ProviderFireworks: fireworks})

	rec := httptest.NewRecorder()
	in := plannedInputs(t.Context(), rec, newPreludeBuffer(rec), []catalog.ProviderBinding{{Provider: providers.ProviderFireworks}}, nil)

	_, err := fallbackFor(svc).Dispatch(maxScopedContext(), in)

	require.NoError(t, err)
	assert.Equal(t, 1, fireworks.calls)
}

// The subscription pass-through lane serves the requested model verbatim
// without routing, so an ineligible model disengages it and the turn falls
// through to routed dispatch instead.
func TestUsageBypassDisengagesForAnIneligibleModel(t *testing.T) {
	const token = "sk-ant-oat01-test-subscription-token"
	threshold := 0.80
	obs := usage.NewObserver([]byte("salt"), 10*time.Minute, time.Now)
	obs.Record(obs.Key([]byte(token)), usage.Snapshot{Primary: usage.Window{UsedPercent: 0.20, WindowMinutes: 300}})
	svc := &Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts(), credentials: credentials.Brokerage{UsageObserver: obs}}
	ctx := context.WithValue(maxScopedContext(), credentials.AnthropicSubscriptionContextKey{}, token)
	ctx = context.WithValue(ctx, requestcontext.InstallationUsageBypassContextKey{}, requestcontext.UsageBypassConfig{Enabled: true, Threshold: &threshold})

	_, engaged := svc.usageBypassDecision(ctx, http.Header{}, router.Request{
		RequestedModel:     "claude-sonnet-4-6",
		ProductEligibility: eligibility.MaxOpenSourceOnly,
	}, nil, turntype.MainLoop)

	assert.False(t, engaged)
}

// Agent-shadow evaluation forces a preplanned canonical model and skips the
// scorer entirely, so it is gated on the boundary directly.
func TestAgentShadowEvaluationRefusesAnIneligibleModel(t *testing.T) {
	svc := &Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts()}
	env := bypassAnthropicEnvelope(t)

	_, err := svc.runAgentShadowEvaluationRoute(
		maxScopedContext(), env, translate.RoutingFeatures{Model: "claude-opus-4-8"}, uuid.Nil,
		router.Request{ProductEligibility: eligibility.MaxOpenSourceOnly},
		requestcontext.AgentShadowEvaluation{Model: "claude-opus-4-8", RolloutID: "rollout-1", StateID: "state-1"},
	)

	require.ErrorIs(t, err, eligibility.ErrModelIneligible)
}

func TestAgentShadowEvaluationRefusesASignedHistoryModelOnUnsignedToolHistory(t *testing.T) {
	svc := &Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts()}
	env, err := translate.ParseAnthropic([]byte(`{"model":"claude-sonnet-5-5","messages":[{"role":"user","content":"look it up"},{"role":"assistant","content":[{"type":"tool_use","id":"toolu_1","name":"lookup","input":{}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"ok"}]}]}`))
	require.NoError(t, err)

	_, err = svc.runAgentShadowEvaluationRoute(
		context.Background(), env, translate.RoutingFeatures{Model: "claude-sonnet-5-5"}, uuid.Nil,
		router.Request{},
		requestcontext.AgentShadowEvaluation{Model: "gemini-4-carbon", RolloutID: "rollout-1", StateID: "state-1"},
	)

	require.ErrorIs(t, err, router.ErrNoEligibleProvider)
}

// A refusal is the caller's problem to fix (pick a covered model), not an
// upstream failure: it must not fall through to the generic 502.
func TestIneligibleModelIsAClassifiedClientError(t *testing.T) {
	cls, matched := ClassifyDispatchError(fmt.Errorf("strategy %q: %w", "cluster", eligibility.ErrModelIneligible))

	require.True(t, matched)
	assert.Equal(t, ingress.DispatchErrorProductIneligible, cls.Kind)
	assert.Equal(t, http.StatusForbidden, cls.Status)
	assert.True(t, cls.Kind.IsClientError())
}

// The operator escape hatch replaces the exclusion set wholesale; the
// product boundary still survives it.
func TestExcludedModelsOverrideCannotWidenTheBoundary(t *testing.T) {
	svc := (&Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts()}).WithExcludedModelsOverride([]string{"gpt-5.5"})

	excluded := svc.excludedModelsForRequest(maxScopedContext())

	assert.Contains(t, excluded, "claude-opus-4-8")
	assert.Contains(t, excluded, "muse-spark-1.3")
	assert.Contains(t, excluded, "gpt-5.5")
	assert.NotContains(t, excluded, "deepseek/deepseek-v4-pro")
	assert.NotContains(t, NewRoutingCatalog(svc).ExcludedModelsOverride(), "claude-opus-4-8")
}
