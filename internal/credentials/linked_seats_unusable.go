package credentials

import (
	"context"
	"errors"
	"slices"
	"time"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/subscriptions"
)

var (
	ErrLinkedSeatsUnusable  = errors.New("every linked subscription account is disabled, disconnected or spent")
	ErrLinkedSeatsThrottled = errors.New("every usable linked subscription account is in a provider rate-limit cooldown")
)

const longestProviderThrottleCooldown = 24 * time.Hour

type linkedSeatAvailability int

const (
	linkedSeatUsable linkedSeatAvailability = iota
	linkedSeatThrottled
	linkedSeatUnusable
)

func linkedSeatAvailabilityOf(ctx context.Context, pool subscriptions.Provider, candidate ManagedSubscriptionCandidate, now time.Time) linkedSeatAvailability {
	resetPending := candidate.ResetAt.IsZero() || candidate.ResetAt.After(now)
	extraUsage := pool == subscriptions.ProviderClaude && requestcontext.SubscriptionExtraUsageFrom(ctx)
	turn, _ := ctx.Value(ManagedSubscriptionUsageContextKey{}).(*ManagedSubscriptionUsage)
	switch {
	case !candidate.Enabled || candidate.State == auth.SubscriptionAccountStateDisabled || candidate.State == auth.SubscriptionAccountStateReconnectRequired:
		return linkedSeatUnusable
	case candidate.State == auth.SubscriptionAccountStateExhausted && resetPending && !extraUsage:
		return linkedSeatUnusable
	case candidate.State == auth.SubscriptionAccountStateCooldown && resetPending && !candidate.CredentialRejected && !candidate.ResetAt.IsZero() && !candidate.ResetAt.After(now.Add(longestProviderThrottleCooldown)):
		return linkedSeatThrottled
	case candidate.State == auth.SubscriptionAccountStateCooldown && resetPending:
		return linkedSeatUnusable
	case turn != nil && turn.ThrottledAccounts[candidate.AccountID].After(now) && !turn.ThrottledAccounts[candidate.AccountID].After(now.Add(longestProviderThrottleCooldown)):
		return linkedSeatThrottled
	case turn != nil && turn.ThrottledAccounts[candidate.AccountID].After(now):
		return linkedSeatUnusable
	}
	return linkedSeatUsable
}

func LinkedClaudeSeatConnected(ctx context.Context) bool {
	if !ManagedSubscriptionEnrolled(ctx, subscriptions.ProviderClaude) {
		return false
	}
	candidates, snapshotPresent := ctx.Value(ManagedSubscriptionCandidatesContextKey{}).([]ManagedSubscriptionCandidate)
	return !snapshotPresent || slices.ContainsFunc(candidates, func(candidate ManagedSubscriptionCandidate) bool {
		return candidate.Provider == auth.SubscriptionProviderClaude && candidate.Enabled &&
			candidate.State != auth.SubscriptionAccountStateDisabled && candidate.State != auth.SubscriptionAccountStateReconnectRequired
	})
}

func linkedSeatsAvailability(ctx context.Context, pool subscriptions.Provider, now time.Time) linkedSeatAvailability {
	candidates, _ := ctx.Value(ManagedSubscriptionCandidatesContextKey{}).([]ManagedSubscriptionCandidate)
	turn, _ := ctx.Value(ManagedSubscriptionUsageContextKey{}).(*ManagedSubscriptionUsage)
	availability := linkedSeatUsable
	turnExhaustedOnly := false
	for _, candidate := range candidates {
		if candidate.Provider != auth.SubscriptionProvider(pool) {
			continue
		}
		switch linkedSeatAvailabilityOf(ctx, pool, candidate, now) {
		case linkedSeatUsable:
			if turn != nil && turn.QuotaExhaustedAccounts[candidate.AccountID].After(now) {
				turnExhaustedOnly = true
				continue
			}
			return linkedSeatUsable
		case linkedSeatThrottled:
			availability = linkedSeatThrottled
		case linkedSeatUnusable:
			if availability == linkedSeatUsable {
				availability = linkedSeatUnusable
			}
		}
	}
	if turnExhaustedOnly && availability != linkedSeatThrottled {
		return linkedSeatUsable
	}
	return availability
}

func LinkedPoolExhausted(ctx context.Context, pool subscriptions.Provider, now time.Time) error {
	switch linkedSeatsAvailability(ctx, pool, now) {
	case linkedSeatThrottled:
		return errors.Join(SubscriptionPoolExhausted(ctx), ErrLinkedSeatsThrottled)
	case linkedSeatUnusable:
		return errors.Join(SubscriptionPoolExhausted(ctx), ErrLinkedSeatsUnusable)
	case linkedSeatUsable:
	}
	return SubscriptionPoolExhausted(ctx)
}

func LinkedPlanSpent(ctx context.Context, pool subscriptions.Provider, now time.Time, servesPastQuota func(ManagedSubscriptionCandidate) bool) bool {
	candidates, _ := ctx.Value(ManagedSubscriptionCandidatesContextKey{}).([]ManagedSubscriptionCandidate)
	turn, _ := ctx.Value(ManagedSubscriptionUsageContextKey{}).(*ManagedSubscriptionUsage)
	spent := false
	for _, candidate := range candidates {
		exhausted := candidate.State == auth.SubscriptionAccountStateExhausted && candidate.ResetAt.After(now) ||
			turn != nil && turn.QuotaExhaustedAccounts[candidate.AccountID].After(now)
		switch {
		case candidate.Provider != auth.SubscriptionProvider(pool):
		case !candidate.Enabled || candidate.State == auth.SubscriptionAccountStateDisabled || candidate.State == auth.SubscriptionAccountStateReconnectRequired:
		case exhausted && !servesPastQuota(candidate):
			spent = true
		default:
			return false
		}
	}
	return spent
}

func EarliestSpentSeatReset(ctx context.Context, pool subscriptions.Provider, now time.Time) time.Time {
	candidates, _ := ctx.Value(ManagedSubscriptionCandidatesContextKey{}).([]ManagedSubscriptionCandidate)
	turn, _ := ctx.Value(ManagedSubscriptionUsageContextKey{}).(*ManagedSubscriptionUsage)
	var earliest time.Time
	for _, candidate := range candidates {
		if candidate.Provider != auth.SubscriptionProvider(pool) || !candidate.Enabled ||
			candidate.State == auth.SubscriptionAccountStateDisabled || candidate.State == auth.SubscriptionAccountStateReconnectRequired {
			continue
		}
		reset := candidate.ResetAt
		if turn != nil && turn.QuotaExhaustedAccounts[candidate.AccountID].After(reset) {
			reset = turn.QuotaExhaustedAccounts[candidate.AccountID]
		}
		if reset.After(now) && (earliest.IsZero() || reset.Before(earliest)) {
			earliest = reset
		}
	}
	return earliest
}

func linkedSeatsConnected(ctx context.Context, pool subscriptions.Provider) bool {
	if ManagedSubscriptionEnrollmentUnavailable(ctx) {
		return true
	}
	candidates, _ := ctx.Value(ManagedSubscriptionCandidatesContextKey{}).([]ManagedSubscriptionCandidate)
	return slices.ContainsFunc(candidates, func(candidate ManagedSubscriptionCandidate) bool {
		return candidate.Provider == auth.SubscriptionProvider(pool) && candidate.Enabled &&
			candidate.State != auth.SubscriptionAccountStateDisabled && candidate.State != auth.SubscriptionAccountStateReconnectRequired
	})
}
