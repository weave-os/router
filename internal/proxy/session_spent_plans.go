package proxy

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"time"

	"weave-os/router/internal/credentials"
	"weave-os/router/internal/credentials/usage"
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

func sessionLeftPlanOf(s *Service) func(context.Context, subscriptions.Provider) bool {
	return func(ctx context.Context, pool subscriptions.Provider) bool {
		owner := sessionHoldOwner(ctx)
		return owner != "" && s.credentials.SessionSpentPlans.Spent(owner, pool, s.clock.Now())
	}
}

func sessionAttemptModels(ctx context.Context, s *Service, headers http.Header, included []string, fixedTarget bool, admits func(string) bool) (attempt, lastResort []string) {
	if fixedTarget {
		return included, included
	}
	lastResort = sessionPlanLedgerOf(ctx, s, headers).withoutSpentPlans(ctx, included, admits)
	return s.withoutHeldSubscriptionModels(ctx, lastResort), lastResort
}

func leaveFailedSubscriptionTarget(ctx context.Context, s *Service, headers http.Header, target router.Decision, err error) {
	s.holdSessionOffSubscriptionPool(ctx, target.Provider, target.Model)
	holdSessionOffThrottledPool(ctx, &s.credentials.SessionHolds, s.clock.Now(), target.Provider, target.Model, err)
	callerLoginReset, callerLoginSpent := claudeLoginSpentForTurn(target.Provider, err, s.clock.Now())
	if codexPlanSpentForTurn(ctx, headers, s.credentials.UsageObserver, target.Provider, err, s.codexSubscriptionExhausted(ctx, headers)) {
		callerLoginReset = codexLoginReset(ctx, headers, s.credentials.UsageObserver, err, s.clock.Now())
		callerLoginSpent = true
	}
	sessionPlanLedgerOf(ctx, s, headers).leaveFailed(ctx, target.Provider, target.Model, callerLoginSpent, callerLoginReset)
}

func claudeLoginSpentForTurn(provider string, err error, now time.Time) (time.Time, bool) {
	var upstream *providers.UpstreamErrorResponse
	if provider != providers.ProviderAnthropic || !errors.As(err, &upstream) || upstream.Status != http.StatusTooManyRequests {
		return time.Time{}, false
	}
	snapshot, observed := usage.ParseAnthropicUnifiedHeaders(upstream.Headers)
	snapshot.ObservedAt = now
	if !observed || !snapshot.ExhaustedAsOf(now) {
		return time.Time{}, false
	}
	return snapshot.ExhaustedUntil(now), true
}

func (l sessionPlanLedger) withoutSpentPlans(ctx context.Context, models []string, admits func(string) bool) []string {
	if l.owner == "" {
		return models
	}
	l.leaveRecorded(ctx)
	kept := modelsOffPools(models, func(pool subscriptions.Provider) bool {
		return l.spent.Spent(l.owner, pool, l.now)
	})
	if slices.ContainsFunc(kept, admits) {
		return kept
	}
	return modelsOffPools(models, func(pool subscriptions.Provider) bool {
		resetAt, _ := l.spent.RecordedReset(l.owner, pool)
		return l.spent.Spent(l.owner, pool, l.now) &&
			(l.now.Before(resetAt) || !credentials.SessionPlanRecovered(ctx, l.headers, pool, l.now))
	})
}

func (l sessionPlanLedger) leaveRecorded(ctx context.Context) {
	for _, pool := range []subscriptions.Provider{subscriptions.ProviderClaude, subscriptions.ProviderCodex} {
		if credentials.SessionPlanSpent(ctx, l.headers, pool, l.now, false, l.servesPastQuota(ctx, pool, credentials.ClaudeSeatMayCarryOverage)) {
			l.leave(ctx, pool, time.Time{})
		}
	}
}

func (l sessionPlanLedger) leaveFailed(ctx context.Context, provider, model string, callerLoginSpent bool, callerLoginReset time.Time) {
	pool, compatible := credentials.ManagedSubscriptionProviderFromUpstream(provider, model)
	if compatible && credentials.SessionPlanSpent(ctx, l.headers, pool, l.now, callerLoginSpent, l.servesPastQuota(ctx, pool, credentials.ClaudeSeatCarriesOverage)) {
		l.leave(ctx, pool, callerLoginReset)
	}
}

func (l sessionPlanLedger) servesPastQuota(ctx context.Context, pool subscriptions.Provider, claudeOverage func(context.Context, providers.SubscriptionPlan) bool) func(credentials.ManagedSubscriptionCandidate) bool {
	return func(candidate credentials.ManagedSubscriptionCandidate) bool {
		return pool == subscriptions.ProviderClaude &&
			(requestcontext.SubscriptionExtraUsageFrom(ctx) || claudeOverage(ctx, l.admission.claudePlans.SeatPlan(candidate.AccountID)))
	}
}

func (l sessionPlanLedger) leave(ctx context.Context, pool subscriptions.Provider, callerLoginReset time.Time) {
	if l.owner == "" {
		return
	}
	resetAt := credentials.EarliestSpentSeatReset(ctx, pool, l.now)
	if resetAt.IsZero() {
		resetAt = callerLoginReset
	}
	recordedReset, recorded := l.spent.RecordedReset(l.owner, pool)
	learnsLaterReset := recorded && recordedReset.Before(resetAt)
	recordedResetPassed := recorded && !recordedReset.IsZero() && !l.now.Before(recordedReset)
	if l.spent.Spent(l.owner, pool, l.now) && !recordedResetPassed && !learnsLaterReset {
		return
	}
	l.spent.Mark(l.owner, pool, l.now.Add(sessionSpentPlanHold), resetAt)
	observability.FromContext(ctx).Info("Session left a spent subscription plan", "pool", pool)
}
