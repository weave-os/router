package proxy

import (
	"context"
	"net/http"
	"time"

	"weave-os/router/internal/credentials"
	"weave-os/router/internal/observability"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/subscriptions"
)

const sessionSpentPlanHold = 24 * time.Hour

type sessionPlanLedger struct {
	owner     string
	now       time.Time
	headers   http.Header
	spent     *credentials.SessionSpentPlans
	admission seatAdmission
}

func sessionPlanLedgerOf(ctx context.Context, s *Service, headers http.Header) sessionPlanLedger {
	return sessionPlanLedger{
		owner: sessionHoldOwner(ctx), now: s.clock.Now(), headers: headers,
		spent: &s.credentials.SessionSpentPlans, admission: seatAdmissionOf(s),
	}
}

func sessionAttemptModels(ctx context.Context, s *Service, headers http.Header, included []string, fixedTarget bool) (attempt, lastResort []string) {
	if fixedTarget {
		return included, included
	}
	lastResort = sessionPlanLedgerOf(ctx, s, headers).withoutSpentPlans(ctx, included)
	return s.withoutHeldSubscriptionModels(ctx, lastResort), lastResort
}

func leaveFailedSubscriptionTarget(ctx context.Context, s *Service, headers http.Header, target router.Decision, err error) {
	s.holdSessionOffSubscriptionPool(ctx, target.Provider, target.Model)
	codexPlanSpent := codexPlanSpentForTurn(ctx, headers, s.credentials.UsageObserver, target.Provider, err, s.codexSubscriptionExhausted(ctx, headers))
	sessionPlanLedgerOf(ctx, s, headers).leaveFailed(ctx, target.Provider, target.Model, codexPlanSpent)
}

func (l sessionPlanLedger) withoutSpentPlans(ctx context.Context, models []string) []string {
	if l.owner == "" {
		return models
	}
	l.leaveRecorded(ctx)
	return modelsOffPools(models, func(pool subscriptions.Provider) bool {
		return l.spent.Spent(l.owner, pool, l.now)
	})
}

func (l sessionPlanLedger) leaveRecorded(ctx context.Context) {
	for _, pool := range []subscriptions.Provider{subscriptions.ProviderClaude, subscriptions.ProviderCodex} {
		if credentials.SessionPlanSpent(ctx, l.headers, pool, l.now, false, l.servesPastQuota(ctx, pool, credentials.ClaudeSeatMayCarryOverage)) {
			l.leave(ctx, pool)
		}
	}
}

func (l sessionPlanLedger) leaveFailed(ctx context.Context, provider, model string, codexPlanSpent bool) {
	pool, compatible := credentials.ManagedSubscriptionProviderFromUpstream(provider, model)
	if compatible && credentials.SessionPlanSpent(ctx, l.headers, pool, l.now, pool == subscriptions.ProviderCodex && codexPlanSpent, l.servesPastQuota(ctx, pool, credentials.ClaudeSeatCarriesOverage)) {
		l.leave(ctx, pool)
	}
}
func (l sessionPlanLedger) servesPastQuota(ctx context.Context, pool subscriptions.Provider, claudeOverage func(context.Context, providers.SubscriptionPlan) bool) func(credentials.ManagedSubscriptionCandidate) bool {
	return func(candidate credentials.ManagedSubscriptionCandidate) bool {
		switch pool {
		case subscriptions.ProviderCodex:
			return l.admission.codexExtraCredits
		case subscriptions.ProviderClaude:
			return requestcontext.SubscriptionExtraUsageFrom(ctx) || claudeOverage(ctx, l.admission.claudePlans.SeatPlan(candidate.AccountID))
		}
		return false
	}
}

func (l sessionPlanLedger) leave(ctx context.Context, pool subscriptions.Provider) {
	if l.owner == "" || l.spent.Spent(l.owner, pool, l.now) {
		return
	}
	l.spent.Mark(l.owner, pool, l.now.Add(sessionSpentPlanHold))
	observability.FromContext(ctx).Info("Session left a spent subscription plan", "pool", pool)
}
