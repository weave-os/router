package proxy

import (
	"context"
	"net/http"
	"time"

	"weave-os/router/internal/credentials"
	"weave-os/router/internal/observability"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/subscriptions"
)

const sessionSpentPlanHold = 24 * time.Hour

type sessionPlanLedger struct {
	owner     string
	now       time.Time
	spent     *credentials.SessionSpentPlans
	admission seatAdmission
}

func sessionPlanLedgerOf(ctx context.Context, s *Service) sessionPlanLedger {
	return sessionPlanLedger{owner: sessionHoldOwner(ctx), now: s.clock.Now(), spent: &s.credentials.SessionSpentPlans, admission: seatAdmissionOf(s)}
}

func sessionAttemptModels(ctx context.Context, s *Service, included []string, fixedTarget bool) (attempt, lastResort []string) {
	if fixedTarget {
		return included, included
	}
	lastResort = sessionPlanLedgerOf(ctx, s).withoutSpentPlans(ctx, included)
	return s.withoutHeldSubscriptionModels(ctx, lastResort), lastResort
}

func leaveFailedSubscriptionTarget(ctx context.Context, s *Service, headers http.Header, target router.Decision, err error) {
	s.holdSessionOffSubscriptionPool(ctx, target.Provider, target.Model)
	codexPlanSpent := codexPlanSpentForTurn(ctx, headers, s.credentials.UsageObserver, target.Provider, err, s.codexSubscriptionExhausted(ctx, headers))
	sessionPlanLedgerOf(ctx, s).leaveFailed(ctx, target.Provider, target.Model, codexPlanSpent)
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
		if credentials.LinkedPlanSpent(ctx, pool, l.now, func(candidate credentials.ManagedSubscriptionCandidate) bool {
			return pool == subscriptions.ProviderClaude && l.mayBeEnterpriseSeat(ctx, candidate.AccountID)
		}) {
			l.leave(ctx, pool)
		}
	}
}

func (l sessionPlanLedger) leaveFailed(ctx context.Context, provider, model string, codexPlanSpent bool) {
	pool, compatible := credentials.ManagedSubscriptionProviderFromUpstream(provider, model)
	switch {
	case !compatible:
	case pool == subscriptions.ProviderCodex && codexPlanSpent:
		l.leave(ctx, pool)
	case pool == subscriptions.ProviderClaude && credentials.LinkedPlanSpent(ctx, pool, l.now, func(candidate credentials.ManagedSubscriptionCandidate) bool {
		return l.admission.enterpriseSeat(ctx, candidate, provider, model)
	}):
		l.leave(ctx, pool)
	}
}

func (l sessionPlanLedger) mayBeEnterpriseSeat(ctx context.Context, accountID string) bool {
	plan := l.admission.claudePlans.SeatPlan(accountID)
	return credentials.ClaudeEnterpriseEnabled(ctx) && (plan == providers.SubscriptionPlanUnknown || plan == providers.SubscriptionPlanEnterprise)
}

func (l sessionPlanLedger) leave(ctx context.Context, pool subscriptions.Provider) {
	if l.owner == "" || l.spent.Spent(l.owner, pool, l.now) {
		return
	}
	l.spent.Mark(l.owner, pool, l.now.Add(sessionSpentPlanHold))
	observability.FromContext(ctx).Info("Session left a spent subscription plan", "pool", pool)
}
