package proxy

import (
	"context"
	"net/http"
	"time"

	"weave-os/router/internal/credentials"
	"weave-os/router/internal/observability"
	"weave-os/router/internal/router"
	"weave-os/router/internal/subscriptions"
)

const sessionSpentPlanHold = 24 * time.Hour

type sessionPlanLedger struct {
	owner       string
	now         time.Time
	spent       *credentials.SessionSpentPlans
	admission   seatAdmission
	callerPlans map[subscriptions.Provider]bool
}

func sessionPlanLedgerOf(ctx context.Context, s *Service, headers http.Header) sessionPlanLedger {
	codex, claude := credentials.PresentSubscriptionTokens(ctx, headers)
	return sessionPlanLedger{
		owner: sessionHoldOwner(ctx), now: s.clock.Now(), spent: &s.credentials.SessionSpentPlans, admission: seatAdmissionOf(s),
		callerPlans: map[subscriptions.Provider]bool{subscriptions.ProviderCodex: codex != "", subscriptions.ProviderClaude: claude != ""},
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
		if !l.callerPlans[pool] && credentials.LinkedPlanSpent(ctx, pool, l.now, func(candidate credentials.ManagedSubscriptionCandidate) bool {
			return pool == subscriptions.ProviderClaude && credentials.ClaudeSeatMayCarryOverage(ctx, l.admission.claudePlans.SeatPlan(candidate.AccountID))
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
	case pool == subscriptions.ProviderClaude && !l.callerPlans[pool] && credentials.LinkedPlanSpent(ctx, pool, l.now, func(candidate credentials.ManagedSubscriptionCandidate) bool {
		return l.admission.enterpriseSeat(ctx, candidate, provider, model)
	}):
		l.leave(ctx, pool)
	}
}

func (l sessionPlanLedger) leave(ctx context.Context, pool subscriptions.Provider) {
	if l.owner == "" || l.spent.Spent(l.owner, pool, l.now) {
		return
	}
	l.spent.Mark(l.owner, pool, l.now.Add(sessionSpentPlanHold))
	observability.FromContext(ctx).Info("Session left a spent subscription plan", "pool", pool)
}
