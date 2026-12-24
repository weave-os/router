package proxy_test

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/policy"
	"weave-os/router/internal/subscriptions"
)

// withThrottledCodexPool enrolls a Codex pool with two free seats and no
// Claude pool, so a rate-limited Codex turn has no included rescue.
func withThrottledCodexPool(svc *proxy.Service, h *goldenHarness) *proxy.Service {
	return svc.WithManagedSubscriptions(goldenProviderPools{
		subscriptions.ProviderCodex: newGoldenSubscriptionPool(h.clock.Now, "codex-seat-a", "codex-seat-b"),
	})
}

func goldenThrottledCodexCreditsDeniedCtx(ctx context.Context) context.Context {
	ctx = goldenCreditsDeniedCtx(ctx)
	ctx = credentials.WithManagedSubscriptionCandidates(ctx, []*auth.SubscriptionAccount{
		{ID: "codex-seat-a", Provider: auth.SubscriptionProviderCodex, Enabled: true, State: auth.SubscriptionAccountStateActive},
		{ID: "codex-seat-b", Provider: auth.SubscriptionProviderCodex, Enabled: true, State: auth.SubscriptionAccountStateActive},
	})
	return credentials.WithManagedSubscriptionUsage(ctx)
}

// goldenSubscriptionThrottleScenarios pin a subscription-only installation
// whose every Codex seat is rate-limited: the paid baseline failover is refused
// because Weave credits are off, and the client must still learn the seats are
// rate-limited rather than that the turn can never be funded.
func goldenSubscriptionThrottleScenarios() []goldenScenario {
	return []goldenScenario{{
		name: ingressAnthropic + "_stream_codex_pool_throttled_credits_denied_stays_retryable", ingress: ingressAnthropic,
		decisions: []router.Decision{decision(providers.ProviderOpenAI, goldenCodexModel)},
		// What the HMM policy returns once every arm it may rank is excluded.
		noCandidateErr: fmt.Errorf("hmm_embedding: arm selection: %w", policy.ErrNoEligibleArm),
		upstreams: map[string][]goldenStep{
			providers.ProviderOpenAI: {
				goldenUpstreamError(http.StatusTooManyRequests, goldenRateLimitBody),
				goldenUpstreamError(http.StatusTooManyRequests, goldenRateLimitBody),
			},
			providers.ProviderAnthropic: {anthropicOK(true, "must not be served on Weave credits")},
		},
		requests:  []goldenRequest{{body: goldenAnthropicBody(true), decorateContext: goldenThrottledCodexCreditsDeniedCtx}},
		configure: withThrottledCodexPool,
	}}
}

// TestThrottledPoolWithCreditsDeniedIsRetryable states the invariant the
// scenario pins: rate-limited seats are a transient condition, so the refused
// paid failover must not turn it into a non-retryable credits refusal.
func TestThrottledPoolWithCreditsDeniedIsRetryable(t *testing.T) {
	t.Parallel()
	sc := goldenSubscriptionThrottleScenarios()[0]
	h := newGoldenHarness(t, sc)
	trace := h.serve(t, sc.ingress, sc.requests[0])
	for _, attempt := range trace.Attempts {
		require.NotEqual(t, providers.ProviderAnthropic, attempt.Provider, "Weave credits are off: no Anthropic attempt may be dispatched")
	}
	require.Empty(t, trace.Billing, "a refused turn must not be billed")
	require.NotNil(t, trace.DispatchError, "response: %+v", trace.Response)
	require.Equal(t, http.StatusTooManyRequests, trace.DispatchError.Status, "dispatch error: %+v", trace.DispatchError)
	require.True(t, trace.DispatchError.RetryAfter, "dispatch error: %+v", trace.DispatchError)
	require.False(t, trace.DispatchError.NoClientRetry, "dispatch error: %+v", trace.DispatchError)
}

func goldenClaudeBYOKRescues() []goldenScenario {
	primary := withCandidates(goldenAnthropicDecision,
		map[string]string{goldenAnthropicDecision.Model: providers.ProviderAnthropic, goldenCodexChatModel: providers.ProviderOpenAI},
		goldenAnthropicDecision.Model, goldenCodexChatModel)
	c := credentialCase{
		name: "claude_quota_openai_byok", stream: true,
		supplies:  []string{goldenSubscription, goldenBYOKOpenAI},
		decisions: []router.Decision{primary, goldenCodexChatDecision},
		upstreams: map[string][]goldenStep{
			providers.ProviderAnthropic: {goldenUpstreamError(http.StatusTooManyRequests, goldenRateLimitBody)},
			providers.ProviderOpenAI:    {credentialResponsesOK()},
		},
		ctx: chainCtx(goldenSubscriptionOnlyCtx, goldenSubscriptionCtx,
			withBYOK(byokKey(providers.ProviderOpenAI, goldenBYOKOpenAI, auth.FundingPriorityPlanFirst))),
	}
	unknownQuota := c.scenario()
	unknownQuota.configure = func(s *proxy.Service, _ *goldenHarness) *proxy.Service {
		return s.WithDeploymentKeyedProviders(map[string]struct{}{providers.ProviderAnthropic: {}})
	}
	unknownQuota.requests[0].body = strings.Replace(unknownQuota.requests[0].body, "claude-sonnet-4-5", "weave-auto", 1)
	c.name = "claude_known_quota_openai_byok"
	c.configure = exhaustSubscription
	knownQuota := c.scenario()
	knownQuota.requests[0].body = unknownQuota.requests[0].body
	return []goldenScenario{unknownQuota, knownQuota}
}

func TestExhaustedClaudeKeepsExplicitPick(t *testing.T) {
	sc := goldenClaudeBYOKRescues()[1]
	sc.requests[0].body = goldenPickedModelBody("", true)
	sc.requests[0].decorateContext = chainCtx(sc.requests[0].decorateContext, goldenPickedModelCtx)
	sc.upstreams[providers.ProviderAnthropic] = []goldenStep{anthropicOK(true, "ok")}
	h := newGoldenHarness(t, sc)
	trace := h.serve(t, sc.ingress, sc.requests[0])
	require.Len(t, trace.Attempts, 1, "response: %+v", trace.Response)
	require.Equal(t, providers.ProviderAnthropic, trace.Attempts[0].Provider)
	require.Equal(t, "subscription", trace.Attempts[0].Credential)
	require.Len(t, trace.Billing, 1)
}

func TestManagedClaudeQuotaUsesCustomerBinding(t *testing.T) {
	sc := goldenClaudeBYOKRescues()[0]
	sc.configure = withTwoClaudeSeats
	sc.credentials["golden-seat-claude-seat-a"] = "claude-seat-a"
	sc.credentials["golden-seat-claude-seat-b"] = "claude-seat-b"
	sc.decisions[0].Metadata.CandidateProviders[goldenCodexChatModel] = providers.ProviderConcentrate
	sc.requests[0].decorateContext = chainCtx(goldenSubscriptionOnlyCtx,
		withBYOK(byokKey(providers.ProviderOpenAI, goldenBYOKOpenAI, auth.FundingPriorityPlanFirst)),
		func(ctx context.Context) context.Context {
			return credentials.WithManagedSubscriptionCandidates(ctx, []*auth.SubscriptionAccount{
				{ID: "claude-seat-a", Provider: auth.SubscriptionProviderClaude, Enabled: true, State: auth.SubscriptionAccountStateActive},
				{ID: "claude-seat-b", Provider: auth.SubscriptionProviderClaude, Enabled: true, State: auth.SubscriptionAccountStateActive},
			})
		})
	h := newGoldenHarness(t, sc)
	trace := h.serve(t, sc.ingress, sc.requests[0])
	require.Len(t, trace.Attempts, 3, "response: %+v", trace.Response)
	require.Equal(t, "claude-seat-a", trace.Attempts[0].Resolved.Label)
	require.Equal(t, "claude-seat-b", trace.Attempts[1].Resolved.Label)
	require.Equal(t, providers.ProviderOpenAI, trace.Attempts[2].Provider)
	require.Equal(t, goldenCredentialLabels[goldenBYOKOpenAI], trace.Attempts[2].Resolved.Label)
	require.Len(t, trace.Billing, 1)
}
