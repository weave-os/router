package proxy

import (
	"github.com/google/uuid"

	"context"
	"errors"
	"net/http"
	"testing"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/billing"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/subscriptions/entitlement"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// spendLimitRepo is the minimum billing.Repo surface needed to drive
// checkUserMonthlySpendLimit through every branch.
type spendLimitRepo struct {
	spent   int64
	limit   *int64
	granted int64
	err     error
}

func (r *spendLimitRepo) GetBalance(context.Context, string) (int64, error) { return 0, nil }
func (r *spendLimitRepo) HasActiveOverride(context.Context, string) (bool, error) {
	return false, nil
}
func (r *spendLimitRepo) DebitInference(context.Context, billing.DebitParams) (int64, error) {
	return 0, nil
}
func (r *spendLimitRepo) GetAPIKeySpend(context.Context, string) (int64, *int64, bool, error) {
	return 0, nil, false, nil
}
func (r *spendLimitRepo) GetUserMonthlySpendAndLimit(context.Context, string, string) (int64, *int64, int64, error) {
	return r.spent, r.limit, r.granted, r.err
}
func (r *spendLimitRepo) GetOrgMonthlySpendAndLimit(context.Context, string) (int64, *int64, error) {
	return 0, nil, nil
}
func (r *spendLimitRepo) ReserveOrgMonthlySpend(context.Context, string, int64) (billing.OrgMonthlySpendReservationRow, error) {
	return billing.OrgMonthlySpendReservationRow{HasCap: false}, nil
}
func (r *spendLimitRepo) ReleaseOrgMonthlySpend(context.Context, uuid.UUID) error {
	return nil
}
func (r *spendLimitRepo) GetAutopayConfig(context.Context, billing.Owner) (bool, int64, error) {
	return false, 0, nil
}
func (r *spendLimitRepo) BillingTablesExist(context.Context) (bool, error) { return true, nil }

func spendLimitCtx(userID string) context.Context {
	ctx := context.Background()
	if userID != "" {
		ctx = context.WithValue(ctx, auth.UserIDContextKey{}, userID)
	}
	if "org-1" != "" {
		ctx = context.WithValue(ctx, requestcontext.ExternalIDContextKey{}, "org-1")
	}
	return ctx
}

func micros(v int64) *int64 { return &v }

// spendLimitCheck drives checkUserMonthlySpendLimit with no header/route (the
// non-subscription paths never consult them), returning just the error.
func spendLimitCheck(s *Service, ctx context.Context) error {
	_, err := s.checkUserMonthlySpendLimit(ctx, http.Header{}, "")
	return err
}

// withUsageBypassSubscription layers a usage-bypass config plus a valid Claude
// subscription token onto ctx, exactly as the auth middleware would.
func withUsageBypassSubscription(ctx context.Context) context.Context {
	ctx = context.WithValue(ctx, requestcontext.InstallationUsageBypassContextKey{}, requestcontext.UsageBypassConfig{Enabled: true})
	return context.WithValue(ctx, credentials.AnthropicSubscriptionContextKey{}, "sk-ant-oat01-valid-token")
}

func TestCheckUserMonthlySpendLimit_NoBillingSkips(t *testing.T) {
	s := &Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts()}
	assert.NoError(t, spendLimitCheck(s, spendLimitCtx("u1")))
}

func TestCheckUserMonthlySpendLimit_NoIdentitySkips(t *testing.T) {
	s := &Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts(), billing: billing.NewService(&spendLimitRepo{spent: 10, limit: micros(1), err: errors.New("must not be called")})}
	assert.NoError(t, spendLimitCheck(s, spendLimitCtx("")),
		"a request with no resolvable user identity passes through")
}

func TestCheckUserMonthlySpendLimit_NoLimitPasses(t *testing.T) {
	s := &Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts(), billing: billing.NewService(&spendLimitRepo{spent: 999_999_999, limit: nil})}
	assert.NoError(t, spendLimitCheck(s, spendLimitCtx("u1")))
}

func TestCheckUserMonthlySpendLimit_UnderLimitPasses(t *testing.T) {
	s := &Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts(), billing: billing.NewService(&spendLimitRepo{spent: 999_999, limit: micros(1_000_000)})}
	assert.NoError(t, spendLimitCheck(s, spendLimitCtx("u1")))
}

func TestCheckUserMonthlySpendLimit_AtLimitRejected(t *testing.T) {
	s := &Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts(), billing: billing.NewService(&spendLimitRepo{spent: 1_000_000, limit: micros(1_000_000)})}
	err := spendLimitCheck(s, spendLimitCtx("u1"))
	require.Error(t, err)
	assert.ErrorIs(t, err, billing.ErrUserMonthlySpendLimitReached)
}

func TestCheckUserMonthlySpendLimit_ReadErrorFailsClosed(t *testing.T) {
	s := &Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts(), billing: billing.NewService(&spendLimitRepo{err: errors.New("pg down")})}
	err := spendLimitCheck(s, spendLimitCtx("u1"))
	require.Error(t, err)
	assert.ErrorIs(t, err, billing.ErrSpendLimitCheckUnavailable)
}

func TestCheckUserMonthlySpendLimit_OverrideSkips(t *testing.T) {
	// Even over the limit (and with a repo that would error), a billing-override
	// request bypasses engineer enforcement — WithBalanceCheck already let it in.
	s := &Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts(), billing: billing.NewService(&spendLimitRepo{spent: 1_000_000, limit: micros(1_000_000), err: errors.New("must not be called")})}
	ctx := context.WithValue(spendLimitCtx("u1"), billing.HasOverrideContextKey, true)
	assert.NoError(t, spendLimitCheck(s, ctx))
}

func TestCheckUserMonthlySpendLimit_CapReachedCoveringSubscriptionServesSubscriptionOnly(t *testing.T) {
	// The fix: cap reached, but a usage-bypass org presents a Claude subscription
	// that covers /v1/messages. Don't 402 — flag the returned ctx subscription-only
	// so the proxy serves free on the caller's own plan. Paid spend stays capped.
	s := &Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts(), billing: billing.NewService(&spendLimitRepo{spent: 1_000_000, limit: micros(1_000_000)})}
	ctx := withUsageBypassSubscription(spendLimitCtx("u1"))
	outCtx, err := s.checkUserMonthlySpendLimit(ctx, http.Header{}, requestcontext.RoutePathMessages)
	require.NoError(t, err, "a covered turn must not 402 when the cap is reached")
	assert.True(t, billing.SubscriptionOnlyFromContext(outCtx), "the returned ctx must carry the subscription-only flag")
	reason, _ := billing.SubscriptionOnlyReasonFromContext(outCtx)
	assert.Equal(t, billing.SubscriptionOnlySpendCapReached, reason)
}

func TestCheckUserMonthlySpendLimit_CapReachedNoSubscriptionStillRejects(t *testing.T) {
	// Usage-bypass on, but no subscription credential present: the turn would route
	// to a paid model, so a reached cap must still 402.
	s := &Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts(), billing: billing.NewService(&spendLimitRepo{spent: 1_000_000, limit: micros(1_000_000)})}
	ctx := context.WithValue(spendLimitCtx("u1"), requestcontext.InstallationUsageBypassContextKey{}, requestcontext.UsageBypassConfig{Enabled: true})
	_, err := s.checkUserMonthlySpendLimit(ctx, http.Header{}, requestcontext.RoutePathMessages)
	require.Error(t, err)
	assert.ErrorIs(t, err, billing.ErrUserMonthlySpendLimitReached)
}

func TestCheckUserMonthlySpendLimit_CapReachedSubscriptionWithoutBypassServesSubscriptionOnly(t *testing.T) {
	s := &Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts(), billing: billing.NewService(&spendLimitRepo{spent: 1_000_000, limit: micros(1_000_000)})}
	ctx := context.WithValue(spendLimitCtx("u1"), credentials.AnthropicSubscriptionContextKey{}, "sk-ant-oat01-valid-token")
	outCtx, err := s.checkUserMonthlySpendLimit(ctx, http.Header{}, requestcontext.RoutePathMessages)
	require.NoError(t, err)
	reason, ok := billing.SubscriptionOnlyReasonFromContext(outCtx)
	require.True(t, ok)
	assert.Equal(t, billing.SubscriptionOnlySpendCapReached, reason)
}

func TestCheckUserMonthlySpendLimit_CapReachedSubscriptionUncoveredRouteRejects(t *testing.T) {
	// A Claude subscription can't serve the OpenAI chat route, so the exemption is
	// route-scoped: a reached cap on an uncovered route must still 402.
	s := &Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts(), billing: billing.NewService(&spendLimitRepo{spent: 1_000_000, limit: micros(1_000_000)})}
	ctx := withUsageBypassSubscription(spendLimitCtx("u1"))
	_, err := s.checkUserMonthlySpendLimit(ctx, http.Header{}, requestcontext.RoutePathChatCompletions)
	require.Error(t, err, "a Claude sub must not exempt an OpenAI-route request")
	assert.ErrorIs(t, err, billing.ErrUserMonthlySpendLimitReached)
}

func TestCheckUserMonthlySpendLimit_UnderLimitDoesNotFlagSubscriptionOnly(t *testing.T) {
	// Below the cap, a subscription request routes normally: the returned ctx must
	// NOT be flagged subscription-only (that flag disables paid failover).
	s := &Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts(), billing: billing.NewService(&spendLimitRepo{spent: 500_000, limit: micros(1_000_000)})}
	ctx := withUsageBypassSubscription(spendLimitCtx("u1"))
	outCtx, err := s.checkUserMonthlySpendLimit(ctx, http.Header{}, requestcontext.RoutePathMessages)
	require.NoError(t, err)
	assert.False(t, billing.SubscriptionOnlyFromContext(outCtx), "an under-cap turn must not be forced subscription-only")
}

func TestCheckUserMonthlySpendLimit_ExemptsSubscriberAllowanceCoveredTurn(t *testing.T) {
	// A turn admitted against an individual Max/Boost allowance debits 0 and
	// settles against that allowance, so it never adds to the engineer's paid
	// spend and a reached cap must not 402 it.
	s := &Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts(), billing: billing.NewService(&spendLimitRepo{spent: 1_000_000, limit: micros(1_000_000)})}
	ctx := entitlement.WithCoverage(spendLimitCtx("u1"), entitlement.Coverage{
		SubscriberID:       "cs_max",
		EntitlementVersion: 1,
		Plan:               entitlement.PlanMax,
	})
	_, err := s.checkUserMonthlySpendLimit(ctx, http.Header{}, requestcontext.RoutePathMessages)
	assert.NoError(t, err, "an allowance-covered turn is not gated on the engineer's paid spend limit")
}

func TestCheckUserMonthlySpendLimit_AppliesToSubscriberPaidFallback(t *testing.T) {
	s := &Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts(), billing: billing.NewService(&spendLimitRepo{spent: 1_000_000, limit: micros(1_000_000)})}
	ctx := entitlement.WithProductScope(spendLimitCtx("u1"), entitlement.PlanMax)

	_, err := s.checkUserMonthlySpendLimit(ctx, http.Header{}, requestcontext.RoutePathMessages)

	require.Error(t, err)
	assert.ErrorIs(t, err, billing.ErrUserMonthlySpendLimitReached)
}

func TestCheckUserMonthlySpendLimit_MaxCoveringSubscriptionDoesNotExempt(t *testing.T) {
	s := &Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts(), billing: billing.NewService(&spendLimitRepo{spent: 1_000_000, limit: micros(1_000_000)})}
	ctx := entitlement.WithProductScope(withUsageBypassSubscription(spendLimitCtx("u1")), entitlement.PlanMax)
	_, err := s.checkUserMonthlySpendLimit(ctx, http.Header{}, requestcontext.RoutePathMessages)
	require.Error(t, err)
	assert.ErrorIs(t, err, billing.ErrUserMonthlySpendLimitReached)
}

func TestCheckUserMonthlySpendLimit_GrantRaisesCap(t *testing.T) {
	// Over the $1 base cap but under base plus a $0.50 grant for this month.
	s := &Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts(), billing: billing.NewService(&spendLimitRepo{spent: 1_200_000, limit: micros(1_000_000), granted: 500_000})}
	assert.NoError(t, spendLimitCheck(s, spendLimitCtx("u1")), "an approved grant lifts the effective cap")
}

func TestCheckUserMonthlySpendLimit_OverBasePlusGrantRejected(t *testing.T) {
	s := &Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts(), billing: billing.NewService(&spendLimitRepo{spent: 1_500_000, limit: micros(1_000_000), granted: 500_000})}
	err := spendLimitCheck(s, spendLimitCtx("u1"))
	require.Error(t, err)
	assert.ErrorIs(t, err, billing.ErrUserMonthlySpendLimitReached)
}

func TestCheckUserMonthlySpendLimit_GrantNeverCapsUncappedUser(t *testing.T) {
	s := &Service{engine: dispatch.NewEngine(nil), strategyServing: hmmPorts(), billing: billing.NewService(&spendLimitRepo{spent: 999_999_999, limit: nil, granted: 500_000})}
	assert.NoError(t, spendLimitCheck(s, spendLimitCtx("u1")))
}
