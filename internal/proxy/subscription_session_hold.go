package proxy

import (
	"context"
	"errors"
	"time"

	"weave-os/router/internal/billing"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/observability"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/subscriptions"
)

func sessionHoldOwner(ctx context.Context) string {
	session := requestcontext.ClientIdentityFrom(ctx).SessionID
	if session == "" {
		return ""
	}
	installation, _ := ctx.Value(requestcontext.InstallationIDContextKey{}).(string)
	return installation + "\x00" + session
}

func (s *Service) holdSessionOffSubscriptionPool(ctx context.Context, provider, model string) {
	owner := sessionHoldOwner(ctx)
	pool, compatible := credentials.ManagedSubscriptionProviderFromUpstream(provider, model)
	if owner == "" || !compatible || !s.credentials.SubscriptionPoolUnavailable(ctx, provider, model) {
		return
	}
	hold, strikes := s.credentials.SessionHolds.HoldAdaptive(ctx, owner, pool, s.clock.Now())
	observability.FromContext(ctx).Info("Session held off subscription pool after capacity failure", "pool", pool, "hold", hold, "strikes", strikes)
}

func resetSessionSubscriptionHold(ctx context.Context, holds *credentials.SubscriptionSessionHolds, provider, model string) {
	owner := sessionHoldOwner(ctx)
	pool, compatible := credentials.ManagedSubscriptionProviderFromUpstream(provider, model)
	if owner == "" || !compatible {
		return
	}
	holds.Reset(ctx, owner, pool)
}

func canSkipHeldPoolToPaid(ctx context.Context, s *Service, request router.Request) bool {
	if billing.WeaveCreditsDeniedFromContext(ctx) || billing.SubscriptionOnlyFromContext(ctx) {
		return false
	}
	paidModels := installationSubscriptionModelsWhenInactiveFromContext(ctx)
	if len(paidModels) == 0 {
		return false
	}
	_, paidReq := s.subscriptionStateRequest(ctx, request, paidModels)
	excluded := s.excludedProvidersForRequest(ctx)
	for model := range paidReq.Candidates.AllowedModels {
		if hasEnabledPaidBinding(model, paidReq.EnabledProviders, excluded) {
			return true
		}
	}
	return false
}

func hasEnabledPaidBinding(model string, enabled, excluded map[string]struct{}) bool {
	entry, ok := catalog.ByID(model)
	if !ok {
		return false
	}
	for _, binding := range entry.Providers {
		if _, isExcluded := excluded[binding.Provider]; isExcluded {
			continue
		}
		if len(enabled) == 0 {
			return true
		}
		if _, ok := enabled[binding.Provider]; ok {
			return true
		}
	}
	return false
}

func markHeldPoolsUnavailable(ctx context.Context, s *Service, models []string) {
	owner := sessionHoldOwner(ctx)
	if owner == "" {
		return
	}
	now := s.clock.Now()
	checked := make(map[subscriptions.Provider]struct{}, 2)
	modelsOffPools(models, func(pool subscriptions.Provider) bool {
		if _, seen := checked[pool]; seen {
			return false
		}
		checked[pool] = struct{}{}
		if s.credentials.SessionHolds.Held(ctx, owner, pool, now) {
			markSubscriptionPoolUnavailable(ctx, pool, now)
		}
		return false
	})
}

func holdSessionOffThrottledPool(ctx context.Context, holds *credentials.SubscriptionSessionHolds, now time.Time, provider, model string, err error) {
	owner := sessionHoldOwner(ctx)
	pool, compatible := credentials.ManagedSubscriptionProviderFromUpstream(provider, model)
	if owner == "" || !compatible || !errors.Is(err, credentials.ErrLinkedSeatsThrottled) {
		return
	}
	hold, strikes := holds.HoldAdaptive(ctx, owner, pool, now)
	observability.FromContext(ctx).Info("Session held off subscription pool after provider rate-limit cooldown", "pool", pool, "hold", hold, "strikes", strikes)
}

func withUnservedHoldsReleased(ctx context.Context, holds *credentials.SubscriptionSessionHolds, enabledProviders map[string]struct{}, now time.Time) context.Context {
	owner := sessionHoldOwner(ctx)
	state, _ := ctx.Value(credentials.ManagedSubscriptionUsageContextKey{}).(*credentials.ManagedSubscriptionUsage)
	if owner == "" || state == nil || includedLaneVerdict(ctx) == nil {
		return ctx
	}
	for _, pool := range []subscriptions.Provider{subscriptions.ProviderClaude, subscriptions.ProviderCodex} {
		_, unavailable := state.UnavailableProviders[pool]
		if !unavailable && !credentials.SeatsThrottled(ctx, pool, now) {
			continue
		}
		if !otherSubscriptionPoolEnabled(pool, enabledProviders) {
			observability.FromContext(ctx).Info("Session hold kept; the turn could not use another included subscription pool", "pool", pool)
			continue
		}
		if holds.Release(ctx, owner, pool) {
			observability.FromContext(ctx).Info("Session hold released; no included subscription pool served the turn", "pool", pool)
		}
	}
	return ctx
}

func (s *Service) withoutHeldSubscriptionModels(ctx context.Context, models []string) []string {
	owner := sessionHoldOwner(ctx)
	if owner == "" {
		return models
	}
	now := s.clock.Now()
	checked := make(map[subscriptions.Provider]bool, 2)
	return modelsOffPools(models, func(pool subscriptions.Provider) bool {
		if held, seen := checked[pool]; seen {
			return held
		}
		held := s.credentials.SessionHolds.Held(ctx, owner, pool, now)
		checked[pool] = held
		return held
	})
}

func modelsOffPools(models []string, held func(subscriptions.Provider) bool) []string {
	kept := make([]string, 0, len(models))
	for _, model := range models {
		if !modelOnHeldPool(model, held) {
			kept = append(kept, model)
		}
	}
	return kept
}

func modelOnHeldPool(model string, held func(subscriptions.Provider) bool) bool {
	entry, ok := catalog.ByID(model)
	if !ok {
		return false
	}
	for _, binding := range entry.Providers {
		if pool, compatible := credentials.ManagedSubscriptionProviderFromUpstream(binding.Provider, model); compatible && held(pool) {
			return true
		}
	}
	return false
}

func otherSubscriptionPoolEnabled(pool subscriptions.Provider, enabledProviders map[string]struct{}) bool {
	if enabledProviders == nil {
		return true
	}
	for provider := range enabledProviders {
		if other, ok := subscriptions.PoolForUpstream(provider); ok && other != pool {
			return true
		}
	}
	return false
}
