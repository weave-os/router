package proxy_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/billing"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/policy"
	"weave-os/router/internal/subscriptions"
)

// withSpentCodexAndClaudePools enrolls a Codex pool and a Claude pool whose
// only seats are both spent until their reset.
func withSpentCodexAndClaudePools(svc *proxy.Service, h *goldenHarness) *proxy.Service {
	codex := newGoldenSubscriptionPool(h.clock.Now, "codex-seat")
	claude := newGoldenSubscriptionPool(h.clock.Now, "claude-seat")
	claude.cooling["claude-seat"] = goldenCodexSeatReset
	return svc.WithManagedSubscriptions(goldenProviderPools{
		subscriptions.ProviderCodex:  codex,
		subscriptions.ProviderClaude: claude,
	})
}

func goldenSpentCodexAndClaudeCtx(ctx context.Context) context.Context {
	ctx = requestcontext.WithClientIdentity(ctx, requestcontext.ClientIdentity{ClientApp: requestcontext.ClientAppCodex, SessionID: "golden-codex-session"})
	models := []string{goldenCodexModel, goldenAnthropicModel}
	ctx = proxy.WithSubscriptionStateModels(ctx, models, models)
	ctx = credentials.WithManagedSubscriptionCandidates(ctx, []*auth.SubscriptionAccount{
		{ID: "codex-seat", Provider: auth.SubscriptionProviderCodex, Enabled: true, State: auth.SubscriptionAccountStateActive},
		{ID: "claude-seat", Provider: auth.SubscriptionProviderClaude, Enabled: true, State: auth.SubscriptionAccountStateExhausted, CooldownUntil: &goldenCodexSeatReset},
	})
	return billing.WithOrganizationPrepaid(credentials.WithManagedSubscriptionUsage(ctx))
}

// goldenUnadmittedAlternativeNoticeScenarios pin a Codex turn whose Codex and
// Claude seats are all spent: the Claude alternative is refused before any
// upstream call and the turn is served by OpenAI on paid capacity.
func goldenUnadmittedAlternativeNoticeScenarios() []goldenScenario {
	return []goldenScenario{{
		name: ingressOpenAI + "_stream_codex_seat_overloaded_claude_pool_spent_served_on_paid_key", ingress: ingressOpenAI,
		decisions:      []router.Decision{decision(providers.ProviderOpenAI, goldenCodexModel), decision(providers.ProviderAnthropic, goldenAnthropicModel)},
		noCandidateErr: fmt.Errorf("hmm_embedding: arm selection: %w", policy.ErrNoEligibleArm),
		upstreams: map[string][]goldenStep{
			providers.ProviderOpenAI: {
				goldenUpstreamError(http.StatusBadGateway, `{"error":{"message":"upstream overloaded"}}`),
				goldenResponsesOK("served on paid key"),
			},
		},
		requests:  []goldenRequest{{body: ingressBody(ingressOpenAI, true), headers: goldenCodexHeaders, decorateContext: goldenSpentCodexAndClaudeCtx}},
		configure: withSpentCodexAndClaudePools,
	}}
}

// TestUnadmittedAlternativeIsNotAnnounced states the invariant the scenario
// pins: a model whose subscription seats refuse it before any upstream call is
// never announced as the routed model, and the last marker names the funding
// of the attempt that served, not the seat that failed first.
func TestUnadmittedAlternativeIsNotAnnounced(t *testing.T) {
	t.Parallel()
	sc := goldenUnadmittedAlternativeNoticeScenarios()[0]
	h := newGoldenHarness(t, sc)
	served := h.serve(t, sc.ingress, sc.requests[0])
	require.Equal(t, http.StatusOK, served.Response.Status, "response: %+v", served.Response.Body)
	for _, attempt := range served.Attempts {
		require.NotEqual(t, providers.ProviderAnthropic, attempt.Provider, "the spent Claude pool cannot be attempted")
	}
	last := served.Attempts[len(served.Attempts)-1]
	require.Equal(t, providers.ProviderOpenAI, last.Provider)
	require.Empty(t, last.Credential)
	require.Equal(t, "ok", last.Outcome)
	raw, err := json.Marshal(served.Response)
	require.NoError(t, err)
	require.Contains(t, string(raw), "Weave Router** → ")
	require.NotContains(t, string(raw), "Weave Router** → "+goldenAnthropicModel)
	deltas := goldenNoticeDeltas(string(raw))
	require.NotEmpty(t, deltas)
	require.Contains(t, deltas[len(deltas)-1], "funded by Weave credits", "markers: %v", deltas)
}

func goldenNoticeDeltas(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, "Weave Router")[1:] {
		end := strings.Index(part, `\n`)
		if end < 0 {
			end = len(part)
		}
		out = append(out, part[:end])
	}
	return out
}
