package proxy_test

import (
	"context"
	"net/http"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/subscriptions"
)

const (
	goldenCodexAlternativeModel = "gpt-6-sol"
	goldenSeatModelDeniedBody   = `{"error":{"code":"model_not_found","message":"golden seat model unavailable"}}`
	goldenUsageLimitBody        = `{"error":{"type":"usage_limit_reached","message":"The usage limit has been reached","resets_in_seconds":3600}}`
	goldenAutoChatBody          = `{"model":"auto","stream":true,"messages":[{"role":"user","content":"Say hi"}]}`
	goldenAutoChatToolBody      = `{"model":"auto","stream":true,"messages":[{"role":"user","content":"Say hi"}],"tools":[{"type":"function","function":{"name":"read_file","parameters":{"type":"object"}}}]}`
)

// goldenSubscriptionPool is a managed-subscription pool: it leases the first
// enabled account the owner has not excluded and that is not cooling down.
type goldenSubscriptionPool struct {
	mu       sync.Mutex
	now      func() time.Time
	accounts []string
	cooling  map[string]time.Time
	disabled map[string]bool
	leases   int
}

func (p *goldenSubscriptionPool) leaseCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.leases
}

func newGoldenSubscriptionPool(now func() time.Time, accounts ...string) *goldenSubscriptionPool {
	return &goldenSubscriptionPool{now: now, accounts: accounts, cooling: map[string]time.Time{}, disabled: map[string]bool{}}
}

func (p *goldenSubscriptionPool) Lease(_ context.Context, owner auth.SubscriptionOwner, _ subscriptions.Provider, _ string) (subscriptions.Lease, bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.leases++
	for _, id := range p.accounts {
		if p.disabled[id] || p.cooling[id].After(p.now()) || slices.Contains(owner.ExcludedAccountIDs, id) {
			continue
		}
		return subscriptions.Lease{
			AccountID: id, OwnerID: "golden-owner", Tier: auth.SubscriptionTierPersonal,
			AccessToken: "golden-seat-" + id, ProviderAccount: "golden-provider-" + id,
		}, true, nil
	}
	return subscriptions.Lease{}, true, subscriptions.ErrNoAvailableAccount
}

func (p *goldenSubscriptionPool) Cooldown(_ context.Context, _ auth.SubscriptionOwner, _ subscriptions.Provider, accountID string, until time.Time) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.cooling[accountID] = until
	return nil
}

func (p *goldenSubscriptionPool) Disable(_ context.Context, _ auth.SubscriptionOwner, _ subscriptions.Provider, accountID string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.disabled[accountID] = true
	return nil
}

func withGoldenCodexPool(accounts ...string) func(*proxy.Service, *goldenHarness) *proxy.Service {
	return func(svc *proxy.Service, h *goldenHarness) *proxy.Service {
		return svc.WithManagedSubscriptions(newGoldenSubscriptionPool(h.clock.Now, accounts...))
	}
}

func goldenCodexPoolRequest(body string, accounts ...string) goldenRequest {
	enrolled := make([]*auth.SubscriptionAccount, 0, len(accounts))
	for _, id := range accounts {
		enrolled = append(enrolled, &auth.SubscriptionAccount{
			ID: id, Provider: auth.SubscriptionProviderCodex, Enabled: true, State: auth.SubscriptionAccountStateActive,
		})
	}
	return goldenRequest{body: body, decorateContext: func(ctx context.Context) context.Context {
		return credentials.WithManagedSubscriptionUsage(credentials.WithManagedSubscriptionCandidates(ctx, enrolled))
	}}
}

var goldenCodexAlternativeDecision = router.Decision{
	Provider: providers.ProviderOpenAI, Model: goldenCodexModel, Reason: "golden_route",
	Metadata: &router.RoutingMetadata{
		CandidateModels: []string{goldenCodexModel, goldenCodexAlternativeModel},
		SelectionTrace: &router.SelectionTrace{
			SelectedGroup:      "high",
			EffectiveOrders:    map[string][]string{"high": {goldenCodexModel, goldenCodexAlternativeModel}},
			CandidateRosterIDs: []string{goldenCodexModel, goldenCodexAlternativeModel},
		},
	},
}

// goldenSubscriptionAlternativeScenarios pin the walk across same-group
// alternatives on leased subscription seats before any paid key is used.
func goldenSubscriptionAlternativeScenarios() []goldenScenario {
	prefix := ingressOpenAI + "_stream_"
	deniedThenServed := map[string][]goldenStep{providers.ProviderOpenAI: {
		goldenUpstreamError(http.StatusNotFound, goldenSeatModelDeniedBody),
		goldenResponsesOK("on alternative seat")}}
	return []goldenScenario{
		{name: prefix + "subscription_alternative_after_seat_model_denied", ingress: ingressOpenAI,
			decisions: []router.Decision{goldenCodexAlternativeDecision},
			upstreams: deniedThenServed,
			requests:  []goldenRequest{goldenCodexPoolRequest(goldenAutoChatBody, "seat-a")},
			configure: withGoldenCodexPool("seat-a")},
		{name: prefix + "subscription_alternative_with_tools_after_seat_model_denied", ingress: ingressOpenAI,
			decisions: []router.Decision{goldenCodexAlternativeDecision},
			upstreams: deniedThenServed,
			requests:  []goldenRequest{goldenCodexPoolRequest(goldenAutoChatToolBody, "seat-a")},
			configure: withGoldenCodexPool("seat-a")},
		{name: prefix + "subscription_seat_rotation_before_alternative", ingress: ingressOpenAI,
			decisions: []router.Decision{goldenCodexAlternativeDecision},
			upstreams: map[string][]goldenStep{providers.ProviderOpenAI: {
				goldenUpstreamError(http.StatusTooManyRequests, goldenUsageLimitBody),
				goldenResponsesOK("on second seat")}},
			requests:  []goldenRequest{goldenCodexPoolRequest(goldenAutoChatBody, "seat-a", "seat-b")},
			configure: withGoldenCodexPool("seat-a", "seat-b")},
		{name: prefix + "subscription_pool_spent_falls_back_to_deployment_key", ingress: ingressOpenAI,
			decisions: []router.Decision{goldenCodexAlternativeDecision},
			upstreams: map[string][]goldenStep{providers.ProviderOpenAI: {
				goldenUpstreamError(http.StatusTooManyRequests, goldenUsageLimitBody),
				goldenResponsesOK("on deployment key")}},
			requests:  []goldenRequest{goldenCodexPoolRequest(goldenAutoChatBody, "seat-a")},
			configure: withGoldenCodexPool("seat-a")},
		goldenForcedModelSeatDeniedScenario(),
		goldenCodexOverloadedSiblingScenario(),
	}
}

// goldenForcedModelSeatDeniedScenario pins a forced model the only enrolled
// seat cannot serve: the seat's model denial is not included quota, so the
// turn is served on the deployment key instead of refused.
func goldenForcedModelSeatDeniedScenario() goldenScenario {
	req := goldenCodexPoolRequest(goldenAutoChatBody, "seat-a")
	req.headers = map[string]string{requestcontext.ForceModelHeader: goldenCodexModel}
	return goldenScenario{name: ingressOpenAI + "_stream_forced_model_seat_model_denied_served_on_deployment_key", ingress: ingressOpenAI,
		decisions: []router.Decision{{Provider: providers.ProviderOpenAI, Model: goldenCodexModel, Reason: "golden_route"}},
		upstreams: map[string][]goldenStep{providers.ProviderOpenAI: {
			goldenUpstreamError(http.StatusNotFound, goldenSeatModelDeniedBody),
			goldenResponsesOK("on deployment key")}},
		requests:  []goldenRequest{req},
		configure: withGoldenCodexPool("seat-a")}
}

// TestForcedModelSeatModelDeniedIsServed states the invariant the scenario
// pins: a seat that cannot serve the forced model leaves the turn to Weave
// credits rather than a subscription-pool refusal.
func TestForcedModelSeatModelDeniedIsServed(t *testing.T) {
	t.Parallel()
	sc := goldenForcedModelSeatDeniedScenario()
	h := newGoldenHarness(t, sc)
	served := h.serve(t, sc.ingress, sc.requests[0])
	require.Equal(t, http.StatusOK, served.Response.Status, "response: %+v", served.Response.Body)
	require.Len(t, served.Attempts, 2)
	require.Equal(t, "codex_subscription", served.Attempts[0].Credential)
	last := served.Attempts[1]
	require.Equal(t, goldenCodexModel, last.Model, "the forced model is kept")
	require.Empty(t, last.Credential, "the deployment key funds the turn")
	require.Equal(t, "ok", last.Outcome)
}
