package proxy_test

import (
	"context"
	"encoding/json"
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
	"weave-os/router/internal/subscriptions"
)

// withEnterpriseClaudeSeat enrolls one Claude seat whose profile reports an
// Enterprise plan, so it keeps serving through overage after its included
// usage is spent.
func withEnterpriseClaudeSeat(svc *proxy.Service, h *goldenHarness) *proxy.Service {
	return svc.WithManagedSubscriptions(goldenProviderPools{
		subscriptions.ProviderClaude: newGoldenSubscriptionPool(h.clock.Now, "claude-seat"),
	}).WithClaudeSubscriptionPlanReader(goldenClaudePlan(providers.SubscriptionPlanEnterprise))
}

func goldenSpentEnterpriseClaudeSeatCtx(ctx context.Context) context.Context {
	ctx = requestcontext.WithClientIdentity(ctx, requestcontext.ClientIdentity{ClientApp: requestcontext.ClientAppCodex, SessionID: "golden-codex-session"})
	models := []string{goldenAnthropicModel}
	ctx = proxy.WithSubscriptionStateModels(ctx, models, models)
	reset := goldenCodexSeatReset
	ctx = credentials.WithManagedSubscriptionCandidates(ctx, []*auth.SubscriptionAccount{
		{ID: "claude-seat", Provider: auth.SubscriptionProviderClaude, Enabled: true, State: auth.SubscriptionAccountStateExhausted, CooldownUntil: &reset},
	})
	return billing.WithOrganizationPrepaid(credentials.WithManagedSubscriptionUsage(ctx))
}

// goldenEnterpriseSeatPreleaseLabelScenario pins two Responses turns served by
// a spent Enterprise Claude seat through overage. The Responses marker is
// sent before any seat is leased.
func goldenEnterpriseSeatPreleaseLabelScenario() goldenScenario {
	request := goldenRequest{body: goldenResponsesBody(true), headers: goldenCodexHeaders, decorateContext: goldenSpentEnterpriseClaudeSeatCtx}
	return goldenScenario{
		name: ingressResponses + "_stream_spent_enterprise_claude_seat_serves_overage", ingress: ingressResponses,
		decisions: []router.Decision{decision(providers.ProviderAnthropic, goldenAnthropicModel)},
		upstreams: anthropicUp(anthropicOK(true, "first turn on enterprise seat"), anthropicOK(true, "second turn on enterprise seat")),
		requests:  []goldenRequest{request, request},
		configure: withEnterpriseClaudeSeat,
	}
}

// TestKnownEnterpriseSeatIsNotPreLabelledAsPaid states the invariant: once a
// seat is known to be on an Enterprise plan, a Responses turn it may still
// fund through overage is not announced as paid capacity before the lease.
func TestKnownEnterpriseSeatIsNotPreLabelledAsPaid(t *testing.T) {
	t.Parallel()
	sc := goldenEnterpriseSeatPreleaseLabelScenario()
	h := newGoldenHarness(t, sc)
	for turn, request := range sc.requests {
		served := h.serve(t, sc.ingress, request)
		require.Nil(t, served.DispatchError, "dispatch error: %+v", served.DispatchError)
		require.Equal(t, http.StatusOK, served.Response.Status, "response: %+v", served.Response.Body)
		last := served.Attempts[len(served.Attempts)-1]
		require.Equal(t, providers.ProviderAnthropic, last.Provider)
		require.Equal(t, "ok", last.Outcome)
		require.NotEmpty(t, last.Credential, "the Enterprise seat serves the turn")
		for _, record := range served.Billing {
			entry, ok := record.(map[string]any)
			require.True(t, ok, "billing record: %T", record)
			require.NotContains(t, entry, "DeltaUsdMicros", "an overage turn on a seat spends no Weave credits")
		}
		raw, err := json.Marshal(served.Response)
		require.NoError(t, err)
		deltas := goldenNoticeDeltas(string(raw))
		require.NotEmpty(t, deltas)
		if turn == 0 {
			require.Contains(t, strings.Join(deltas, ""), "funded by Weave credits", "no lease has reported the seat's plan before the first turn")
			continue
		}
		for _, marker := range deltas {
			require.NotContains(t, marker, "funded by Weave credits", "markers: %v", deltas)
		}
	}
}
