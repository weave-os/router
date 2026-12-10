package proxy_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/billing"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/flags"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/router"
	"weave-os/router/internal/subscriptions"
)

const goldenSecondClaudeModel = "claude-sonnet-4-5"

var goldenSpentPlanModels = []string{goldenAnthropicModel, goldenSecondClaudeModel, goldenCodexModel}

// goldenClaudeFirstPicks has the router prefer two Claude models, each on the
// Claude plan, before the Codex model on the Codex plan.
var goldenClaudeFirstPicks = []router.Decision{
	decision(providers.ProviderAnthropic, goldenAnthropicModel),
	decision(providers.ProviderAnthropic, goldenSecondClaudeModel),
	decision(providers.ProviderOpenAI, goldenCodexModel),
}

func goldenSessionSeat(id string, provider auth.SubscriptionProvider, spent bool) *auth.SubscriptionAccount {
	account := &auth.SubscriptionAccount{ID: id, Provider: provider, Enabled: true, State: auth.SubscriptionAccountStateActive}
	if spent {
		reset := goldenClaudeSeatReset
		account.State, account.CooldownUntil = auth.SubscriptionAccountStateExhausted, &reset
	}
	return account
}

func goldenSessionPlanCtx(enterpriseOnly bool, seats ...*auth.SubscriptionAccount) func(context.Context) context.Context {
	return func(ctx context.Context) context.Context {
		ctx = flags.WithOverrides(ctx, flags.Overrides{Bools: map[flags.Key]bool{flags.KeyClaudeEnterpriseOnly: enterpriseOnly}})
		ctx = proxy.WithSubscriptionStateModels(ctx, goldenSpentPlanModels, goldenSpentPlanModels)
		ctx = credentials.WithManagedSubscriptionCandidates(ctx, seats)
		return billing.WithOrganizationPrepaid(credentials.WithManagedSubscriptionUsage(ctx))
	}
}

// withSessionPools enrolls the named seats. spentClaudeLease makes every
// leased Claude seat report a spent state, as a Max seat past its included
// usage does; otherwise a leased seat serves (an Enterprise seat on overage).
func withSessionPools(codex, claude []string, spentClaudeLease bool, cooling ...string) func(*proxy.Service, *goldenHarness) *proxy.Service {
	return func(svc *proxy.Service, h *goldenHarness) *proxy.Service {
		claudePool := newGoldenSubscriptionPool(h.clock.Now, claude...)
		for _, id := range cooling {
			claudePool.cooling[id] = goldenClaudeSeatReset
		}
		pools := goldenProviderPools{
			subscriptions.ProviderCodex:  newGoldenSubscriptionPool(h.clock.Now, codex...),
			subscriptions.ProviderClaude: claudePool,
		}
		h.sessionPools = pools
		if spentClaudeLease {
			return svc.WithManagedSubscriptions(goldenPlanIneligiblePools{pools})
		}
		return svc.WithManagedSubscriptions(pools)
	}
}

func goldenSessionTurns(decorate func(context.Context) context.Context, advances ...time.Duration) []goldenRequest {
	out := make([]goldenRequest, len(advances))
	for i, advance := range advances {
		out[i] = goldenRequest{body: goldenCodexPortableToolTurn, headers: goldenCodexSessionHeadersFor("5e55"), decorateContext: decorate, advance: advance}
	}
	return out
}

var goldenUnusedClaudeSteps = []goldenStep{anthropicOK(true, "claude 1"), anthropicOK(true, "claude 2"), anthropicOK(true, "claude 3")}

func spentClaudePlanScenario(enterpriseOnly bool, name string) goldenScenario {
	seats := goldenSessionPlanCtx(enterpriseOnly, goldenSessionSeat("codex-seat", auth.SubscriptionProviderCodex, false), goldenSessionSeat("claude-seat", auth.SubscriptionProviderClaude, true))
	return goldenScenario{
		name: ingressResponses + "_stream_" + name, ingress: ingressResponses,
		decisions: goldenClaudeFirstPicks,
		upstreams: map[string][]goldenStep{
			providers.ProviderOpenAI:    {goldenResponsesOK("codex turn 1"), goldenResponsesOK("codex turn 2"), goldenResponsesOK("codex turn 3")},
			providers.ProviderAnthropic: goldenUnusedClaudeSteps,
		},
		requests:  goldenSessionTurns(seats, 0, 10*time.Second, 2*time.Hour),
		configure: withSessionPools([]string{"codex-seat"}, []string{"claude-seat"}, true),
	}
}

// goldenSessionSpentPlanScenarios pin the session failover rule: try the
// routed model; when its plan is out, move to a model on a different plan;
// when that plan is out too, pay for the routed model; never go back to a plan
// that ran out for the rest of the session.
func goldenSessionSpentPlanScenarios() []goldenScenario {
	bothPlansSpentCtx := goldenSessionPlanCtx(true, goldenSessionSeat("codex-seat", auth.SubscriptionProviderCodex, false), goldenSessionSeat("claude-seat", auth.SubscriptionProviderClaude, true))
	siblingSeatCtx := goldenSessionPlanCtx(false, goldenSessionSeat("claude-seat-a", auth.SubscriptionProviderClaude, true), goldenSessionSeat("claude-seat-b", auth.SubscriptionProviderClaude, false))
	enterpriseOverageCtx := goldenSessionPlanCtx(true, goldenSessionSeat("codex-seat", auth.SubscriptionProviderCodex, false), goldenSessionSeat("claude-seat", auth.SubscriptionProviderClaude, true))
	return []goldenScenario{
		spentClaudePlanScenario(true, "enterprise_only_spent_claude_plan_left_for_codex_for_rest_of_session"),
		spentClaudePlanScenario(false, "spent_claude_plan_left_for_codex_for_rest_of_session"),
		{
			name: ingressResponses + "_stream_both_plans_spent_pays_once_per_turn_for_rest_of_session", ingress: ingressResponses,
			decisions: goldenClaudeFirstPicks,
			upstreams: map[string][]goldenStep{
				providers.ProviderOpenAI: {
					goldenUpstreamError(http.StatusTooManyRequests, goldenCodexModelUsageLimitBody),
					goldenResponsesOK("paid turn 1"), goldenResponsesOK("paid turn 2"), goldenResponsesOK("paid turn 3"),
				},
				providers.ProviderAnthropic: goldenUnusedClaudeSteps,
			},
			requests:  goldenSessionTurns(bothPlansSpentCtx, 0, 10*time.Second, 10*time.Second),
			configure: withSessionPools([]string{"codex-seat"}, []string{"claude-seat"}, true),
		},
		{
			name: ingressResponses + "_stream_codex_overload_hold_outlives_paid_turn_then_codex_returns", ingress: ingressResponses,
			decisions: goldenClaudeFirstPicks,
			upstreams: map[string][]goldenStep{
				providers.ProviderOpenAI: {
					goldenUpstreamError(http.StatusBadGateway, goldenCodexOverloadBody),
					goldenResponsesOK("paid turn 1"), goldenResponsesOK("paid turn 2"), goldenResponsesOK("codex seat back"),
				},
				providers.ProviderAnthropic: goldenUnusedClaudeSteps,
			},
			requests:  goldenSessionTurns(bothPlansSpentCtx, 0, 40*time.Second, 6*time.Minute),
			configure: withSessionPools([]string{"codex-seat"}, []string{"claude-seat"}, true),
		},
		{
			name: ingressResponses + "_stream_spent_claude_seat_rotates_to_sibling_seat_and_keeps_plan", ingress: ingressResponses,
			decisions: goldenClaudeFirstPicks,
			upstreams: map[string][]goldenStep{
				providers.ProviderAnthropic: {anthropicOK(true, "sibling seat turn 1"), anthropicOK(true, "sibling seat turn 2")},
			},
			requests:  goldenSessionTurns(siblingSeatCtx, 0, 10*time.Second),
			configure: withSessionPools(nil, []string{"claude-seat-a", "claude-seat-b"}, false, "claude-seat-a"),
		},
		{
			name: ingressResponses + "_stream_spent_enterprise_seat_on_overage_keeps_claude_plan", ingress: ingressResponses,
			decisions: goldenClaudeFirstPicks,
			upstreams: map[string][]goldenStep{
				providers.ProviderOpenAI:    {goldenResponsesOK("codex unused")},
				providers.ProviderAnthropic: {anthropicOK(true, "overage turn 1"), anthropicOK(true, "overage turn 2")},
			},
			requests: goldenSessionTurns(enterpriseOverageCtx, 0, 10*time.Second),
			configure: func(svc *proxy.Service, h *goldenHarness) *proxy.Service {
				return withSessionPools([]string{"codex-seat"}, []string{"claude-seat"}, true)(svc, h).WithClaudeSubscriptionPlanReader(goldenClaudePlan(providers.SubscriptionPlanEnterprise))
			},
		},
	}
}

type sessionTurn struct {
	routed            []string
	funding           string
	subscriptionTried []string
	claudeLeases      int
	codexLeases       int
}

func serveSessionTurns(t *testing.T, sc goldenScenario) []sessionTurn {
	t.Helper()
	h := newGoldenHarness(t, sc)
	out := make([]sessionTurn, 0, len(sc.requests))
	for i, req := range sc.requests {
		claudeBefore, codexBefore := h.sessionPools[subscriptions.ProviderClaude].leaseCount(), h.sessionPools[subscriptions.ProviderCodex].leaseCount()
		trace := h.serve(t, sc.ingress, req)
		require.Equal(t, http.StatusOK, trace.Response.Status, "turn %d response: %+v", i+1, trace.Response.Body)
		turn := sessionTurn{
			claudeLeases: h.sessionPools[subscriptions.ProviderClaude].leaseCount() - claudeBefore,
			codexLeases:  h.sessionPools[subscriptions.ProviderCodex].leaseCount() - codexBefore,
		}
		for _, route := range trace.Routes {
			if route.Model != "" {
				turn.routed = append(turn.routed, route.Model)
			}
		}
		for _, attempt := range trace.Attempts {
			switch {
			case attempt.Credential == "":
			case attempt.Outcome == "ok":
				turn.funding = attempt.Credential
			default:
				turn.subscriptionTried = append(turn.subscriptionTried, attempt.Model)
			}
		}
		out = append(out, turn)
	}
	return out
}

// TestSpentClaudePlanIsLeftForTheRestOfTheSession: the routed Claude model's
// plan is spent, so the turn moves to the Codex model on the Codex plan
// without trying the other Claude model, and no later turn asks the Claude
// plan for a seat again, even after the spent seat's reset time.
func TestSpentClaudePlanIsLeftForTheRestOfTheSession(t *testing.T) {
	t.Parallel()
	for i, sc := range goldenSessionSpentPlanScenarios()[:2] {
		enterpriseOnly := i == 0
		t.Run(sc.name, func(t *testing.T) {
			t.Parallel()
			turns := serveSessionTurns(t, sc)
			require.Contains(t, turns[0].routed, goldenAnthropicModel, "turn 1 tries the routed Claude model first")
			if enterpriseOnly {
				require.Positive(t, turns[0].claudeLeases, "turn 1 asks the Claude plan for a seat before leaving it")
			}
			for i, turn := range turns {
				require.NotContains(t, turn.routed, goldenSecondClaudeModel, "turn %d walked a second model on the spent Claude plan", i+1)
				require.Equal(t, "codex_subscription", turn.funding, "turn %d", i+1)
				if i > 0 {
					require.Zero(t, turn.claudeLeases, "turn %d went back to the spent Claude plan", i+1)
				}
			}
		})
	}
}

// TestBothPlansSpentPayOncePerTurn: once the Claude and Codex plans have both
// run out, every later turn pays for the routed model and asks neither plan
// for a seat.
func TestBothPlansSpentPayOncePerTurn(t *testing.T) {
	t.Parallel()
	turns := serveSessionTurns(t, goldenSessionSpentPlanScenarios()[2])
	require.Equal(t, []string{goldenCodexModel}, turns[0].subscriptionTried, "turn 1 tries the Codex plan once")
	require.NotContains(t, turns[0].routed, goldenSecondClaudeModel, "turn 1 tries one model on the spent Claude plan")
	for i, turn := range turns {
		require.Empty(t, turn.funding, "turn %d is paid", i+1)
		if i > 0 {
			require.Empty(t, turn.subscriptionTried, "turn %d", i+1)
			require.Zero(t, turn.claudeLeases+turn.codexLeases, "turn %d asked a spent plan for a seat", i+1)
		}
	}
}

// TestCodexOverloadHoldOutlivesPaidTurn: an overloaded Codex seat is a
// temporary outage, not a spent plan. With the Claude plan spent, the held
// Codex plan skips straight to paid while the capacity hold is active (40s
// < 1m) and returns to the recovered Codex plan once the hold expires (6m).
// The spent Claude plan is never asked for a seat after the first turn.
func TestCodexOverloadHoldOutlivesPaidTurn(t *testing.T) {
	t.Parallel()
	turns := serveSessionTurns(t, goldenSessionSpentPlanScenarios()[3])
	require.Empty(t, turns[0].funding, "turn 1 is paid after the overload")
	require.Empty(t, turns[1].funding, "turn 2 stays on paid while the 1m capacity hold is active")
	require.Zero(t, turns[1].codexLeases, "turn 2 skips Codex during active capacity hold")
	require.Equal(t, "codex_subscription", turns[2].funding, "turn 3 returns to the recovered Codex plan after hold expires")
	for i, turn := range turns[1:] {
		require.Zero(t, turn.claudeLeases, "turn %d went back to the spent Claude plan", i+2)
	}
}

// TestPlansThatCanStillServeAreKept guards the rule's edges: one spent seat
// is not a spent plan when a sibling seat still serves, and a spent
// Enterprise seat that keeps serving on overage is not a spent plan either.
func TestPlansThatCanStillServeAreKept(t *testing.T) {
	t.Parallel()
	for _, sc := range goldenSessionSpentPlanScenarios()[4:] {
		t.Run(sc.name, func(t *testing.T) {
			t.Parallel()
			for i, turn := range serveSessionTurns(t, sc) {
				require.Equal(t, "subscription", turn.funding, "turn %d", i+1)
				require.Equal(t, []string{goldenAnthropicModel}, turn.routed, "turn %d", i+1)
			}
		})
	}
}

type goldenMixedStatePools struct {
	goldenProviderPools
	spent map[string]time.Time
}

func (p goldenMixedStatePools) Lease(ctx context.Context, owner auth.SubscriptionOwner, provider subscriptions.Provider, model string) (subscriptions.Lease, bool, error) {
	lease, ok, err := p.goldenProviderPools.Lease(ctx, owner, provider, model)
	if err == nil {
		if until, isSpent := p.spent[lease.AccountID]; isSpent {
			lease.State, lease.CooldownUntil = auth.SubscriptionAccountStateExhausted, until
		}
	}
	return lease, ok, err
}

func goldenThrottledSeat(id string, provider auth.SubscriptionProvider, until time.Time) *auth.SubscriptionAccount {
	return &auth.SubscriptionAccount{
		ID:            id,
		Provider:      provider,
		Enabled:       true,
		State:         auth.SubscriptionAccountStateCooldown,
		CooldownUntil: &until,
	}
}

// TestThrottledClaudePoolHoldsSessionOffClaudeUntilHoldExpires reproduces a
// mixed pool where most Claude seats are spent until reset and the remaining
// seat is in a short 429 rate-limit cooldown. Moving the turn to Codex must
// hold the session off Claude for the adaptive hold window so later turns
// do not ping-pong back to Claude when the shorter seat cooldown clears,
// then return to Claude once the session hold expires.
func TestThrottledClaudePoolHoldsSessionOffClaudeUntilHoldExpires(t *testing.T) {
	t.Parallel()
	const throttleBody = `{"type":"error","error":{"type":"rate_limit_error","message":"Rate limit exceeded"}}`
	throttleStep := goldenStep{err: &providers.UpstreamErrorResponse{
		Status: http.StatusTooManyRequests,
		Headers: http.Header{
			"Content-Type": {"application/json"},
			"Retry-After":  {"30"},
		},
		Body:      []byte(throttleBody),
		BodyBytes: int64(len(throttleBody)),
	}}

	for _, tc := range []struct {
		name           string
		alreadyCooling bool
		anthropicSteps []goldenStep
	}{
		{
			name:           "throttled_on_turn",
			alreadyCooling: false,
			anthropicSteps: []goldenStep{
				throttleStep,
				anthropicOK(true, "claude recovered"),
			},
		},
		{
			name:           "already_cooling",
			alreadyCooling: true,
			anthropicSteps: []goldenStep{
				anthropicOK(true, "claude recovered"),
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			throttleUntil := goldenEpoch.Add(30 * time.Second)
			throttledSeat := goldenSessionSeat("claude-throttled", auth.SubscriptionProviderClaude, false)
			if tc.alreadyCooling {
				throttledSeat = goldenThrottledSeat("claude-throttled", auth.SubscriptionProviderClaude, throttleUntil)
			}
			seats := goldenSessionPlanCtx(
				true,
				goldenSessionSeat("codex-seat", auth.SubscriptionProviderCodex, false),
				goldenSessionSeat("claude-spent", auth.SubscriptionProviderClaude, true),
				throttledSeat,
			)
			sc := goldenScenario{
				name:      ingressResponses + "_stream_throttled_claude_pool_holds_session_" + tc.name,
				ingress:   ingressResponses,
				decisions: goldenClaudeFirstPicks,
				upstreams: map[string][]goldenStep{
					providers.ProviderOpenAI:    {goldenResponsesOK("codex 1"), goldenResponsesOK("codex 2"), goldenResponsesOK("codex 3")},
					providers.ProviderAnthropic: tc.anthropicSteps,
				},
				requests: goldenSessionTurns(seats, 0, 10*time.Second, 45*time.Second, 2*time.Minute),
				configure: func(svc *proxy.Service, h *goldenHarness) *proxy.Service {
					claudePool := newGoldenSubscriptionPool(h.clock.Now, "claude-spent", "claude-throttled")
					if tc.alreadyCooling {
						claudePool.cooling["claude-throttled"] = throttleUntil
					}
					pools := goldenProviderPools{
						subscriptions.ProviderCodex:  newGoldenSubscriptionPool(h.clock.Now, "codex-seat"),
						subscriptions.ProviderClaude: claudePool,
					}
					h.sessionPools = pools
					return svc.WithManagedSubscriptions(goldenMixedStatePools{
						goldenProviderPools: pools,
						spent:               map[string]time.Time{"claude-spent": goldenClaudeSeatReset},
					}).WithClaudeSubscriptionPlanReader(goldenClaudePlan(providers.SubscriptionPlanTeam))
				},
			}

			turns := serveSessionTurns(t, sc)
			require.NotContains(t, turns[0].routed, goldenSecondClaudeModel, "turn 1 must not walk a second model on the throttled Claude pool")
			require.Equal(t, "codex_subscription", turns[0].funding, "turn 1 falls back to Codex")
			require.Equal(t, "codex_subscription", turns[1].funding, "turn 2 stays on Codex during cooldown")
			require.Zero(t, turns[1].claudeLeases, "turn 2 must not re-lease Claude while session hold is active")
			require.Equal(t, "codex_subscription", turns[2].funding, "turn 3 stays on Codex even after 30s seat cooldown expires")
			require.Zero(t, turns[2].claudeLeases, "turn 3 must not flip back to Claude before session hold expires")
			require.Equal(t, "subscription", turns[3].funding, "turn 4 returns to Claude after the session hold expires")
		})
	}
}

// TestKnownNonEnterpriseSpentClaudeSeatSkippedBeforeLease verifies that once a
// Claude seat's plan is known to be non-Enterprise (e.g. Team) and its quota
// is spent until reset, even a stateless request skips Claude pre-dispatch
// without leasing the spent seat.
func TestKnownNonEnterpriseSpentClaudeSeatSkippedBeforeLease(t *testing.T) {
	t.Parallel()
	seats := goldenSessionPlanCtx(
		true,
		goldenSessionSeat("codex-seat", auth.SubscriptionProviderCodex, false),
		goldenSessionSeat("claude-seat", auth.SubscriptionProviderClaude, true),
	)
	sc := goldenScenario{
		name:      ingressResponses + "_stream_known_team_spent_claude_seat_skipped_before_lease",
		ingress:   ingressResponses,
		decisions: goldenClaudeFirstPicks,
		upstreams: map[string][]goldenStep{
			providers.ProviderOpenAI:    {goldenResponsesOK("session 1 codex"), goldenResponsesOK("stateless codex")},
			providers.ProviderAnthropic: goldenUnusedClaudeSteps,
		},
		requests: []goldenRequest{
			{body: goldenCodexPortableToolTurn, headers: goldenCodexSessionHeadersFor("5e51"), decorateContext: seats},
			{body: goldenCodexPortableToolTurn, decorateContext: seats, advance: 10 * time.Second},
		},
		configure: func(svc *proxy.Service, h *goldenHarness) *proxy.Service {
			return withSessionPools([]string{"codex-seat"}, []string{"claude-seat"}, true)(svc, h).
				WithClaudeSubscriptionPlanReader(goldenClaudePlan(providers.SubscriptionPlanTeam))
		},
	}

	turns := serveSessionTurns(t, sc)
	require.Equal(t, "codex_subscription", turns[0].funding, "turn 1 falls back to Codex after discovering seat is Team")
	require.Equal(t, "codex_subscription", turns[1].funding, "turn 2 routes straight to Codex")
	require.Zero(t, turns[1].claudeLeases, "turn 2 must skip the known non-Enterprise spent Claude seat before leasing")
}
