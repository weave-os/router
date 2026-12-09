package credentials

import (
	"context"
	"sync"
	"time"

	lru "github.com/hashicorp/golang-lru/v2"

	"weave-os/router/internal/observability"
	"weave-os/router/internal/subscriptions"
)

const (
	sessionHoldStrikeResetWindow = 30 * time.Minute
	sessionHoldStoreTimeout      = 2 * time.Second
)

var sessionHoldBackoff = []time.Duration{
	1 * time.Minute,
	3 * time.Minute,
	5 * time.Minute,
	10 * time.Minute,
}

type SessionHold struct {
	HeldUntil time.Time
	Strikes   int
	unsaved   bool
}

type SessionHoldStore interface {
	GetSessionHold(ctx context.Context, owner string, pool subscriptions.Provider) (SessionHold, bool, error)
	UpsertSessionHold(ctx context.Context, owner string, pool subscriptions.Provider, until time.Time, strikes int) error
	DeleteSessionHold(ctx context.Context, owner string, pool subscriptions.Provider) (bool, error)
}

type SubscriptionSessionHolds struct {
	Store   SessionHoldStore
	once    sync.Once
	mu      sync.Mutex
	entries *lru.Cache[string, SessionHold]
}

func (h *SubscriptionSessionHolds) cache() *lru.Cache[string, SessionHold] {
	h.once.Do(func() { h.entries, _ = lru.New[string, SessionHold](8192) })
	return h.entries
}

func (h *SubscriptionSessionHolds) Hold(owner string, pool subscriptions.Provider, until time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.cache().Add(sessionHoldKey(owner, pool), SessionHold{HeldUntil: until, Strikes: 1})
}

func (h *SubscriptionSessionHolds) HoldAdaptive(ctx context.Context, owner string, pool subscriptions.Provider, now time.Time) (time.Duration, int) {
	prior, ok := h.get(ctx, owner, pool)
	strikes := 1
	if ok && !prior.HeldUntil.IsZero() && now.Sub(prior.HeldUntil) <= sessionHoldStrikeResetWindow {
		strikes = prior.Strikes + 1
	}
	duration := sessionHoldDuration(strikes)
	until := now.Add(duration)
	entry := SessionHold{HeldUntil: until, Strikes: strikes}
	if h.Store != nil {
		writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sessionHoldStoreTimeout)
		defer cancel()
		if err := h.Store.UpsertSessionHold(writeCtx, owner, pool, until, strikes); err != nil {
			entry.unsaved = true
			observability.FromContext(ctx).Warn("Failed to persist session subscription hold", "pool", pool, "err", err)
		}
	}
	h.mu.Lock()
	h.cache().Add(sessionHoldKey(owner, pool), entry)
	h.mu.Unlock()
	return duration, strikes
}

func (h *SubscriptionSessionHolds) Held(ctx context.Context, owner string, pool subscriptions.Provider, now time.Time) bool {
	hold, ok := h.get(ctx, owner, pool)
	return ok && now.Before(hold.HeldUntil)
}

func (h *SubscriptionSessionHolds) Release(ctx context.Context, owner string, pool subscriptions.Provider) bool {
	key := sessionHoldKey(owner, pool)
	h.mu.Lock()
	removed := h.cache().Remove(key)
	h.mu.Unlock()
	if h.Store != nil {
		writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sessionHoldStoreTimeout)
		defer cancel()
		deleted, err := h.Store.DeleteSessionHold(writeCtx, owner, pool)
		if err != nil {
			observability.FromContext(ctx).Warn("Failed to release persisted session subscription hold", "pool", pool, "err", err)
			return removed
		}
		return deleted || removed
	}
	return removed
}

func (h *SubscriptionSessionHolds) Reset(ctx context.Context, owner string, pool subscriptions.Provider) {
	key := sessionHoldKey(owner, pool)
	h.mu.Lock()
	h.cache().Remove(key)
	h.mu.Unlock()
	if h.Store == nil {
		return
	}
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sessionHoldStoreTimeout)
	defer cancel()
	if _, err := h.Store.DeleteSessionHold(writeCtx, owner, pool); err != nil {
		observability.FromContext(ctx).Warn("Failed to reset persisted session subscription hold", "pool", pool, "err", err)
	}
}

func (h *SubscriptionSessionHolds) get(ctx context.Context, owner string, pool subscriptions.Provider) (SessionHold, bool) {
	key := sessionHoldKey(owner, pool)
	if h.Store != nil {
		readCtx, cancel := context.WithTimeout(ctx, sessionHoldStoreTimeout)
		defer cancel()
		hold, ok, err := h.Store.GetSessionHold(readCtx, owner, pool)
		if err == nil {
			h.mu.Lock()
			defer h.mu.Unlock()
			if ok {
				if local, hasLocal := h.cache().Get(key); hasLocal && local.unsaved && local.HeldUntil.After(hold.HeldUntil) {
					return local, true
				}
				h.cache().Add(key, hold)
				return hold, true
			}
			if local, hasLocal := h.cache().Get(key); hasLocal && local.unsaved {
				return local, true
			}
			h.cache().Remove(key)
			return SessionHold{}, false
		}
		observability.FromContext(ctx).Warn("Failed to read persisted session subscription hold; using local cache", "pool", pool, "err", err)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.cache().Get(key)
}

func sessionHoldDuration(strikes int) time.Duration {
	if strikes <= 1 {
		return sessionHoldBackoff[0]
	}
	idx := min(strikes-1, len(sessionHoldBackoff)-1)
	return sessionHoldBackoff[idx]
}

func sessionHoldKey(owner string, pool subscriptions.Provider) string {
	return owner + "\x00" + string(pool)
}

type SessionSpentPlans struct {
	once    sync.Once
	marking sync.Mutex
	entries *lru.Cache[string, spentPlan]
}

type spentPlan struct {
	until, resetAt time.Time
}

func (p *SessionSpentPlans) cache() *lru.Cache[string, spentPlan] {
	p.once.Do(func() { p.entries, _ = lru.New[string, spentPlan](65536) })
	return p.entries
}

func (p *SessionSpentPlans) Mark(owner string, pool subscriptions.Provider, until, resetAt time.Time) {
	p.marking.Lock()
	defer p.marking.Unlock()
	key := sessionHoldKey(owner, pool)
	if plan, ok := p.cache().Peek(key); ok && plan.resetAt.After(resetAt) {
		resetAt = plan.resetAt
	}
	p.cache().Add(key, spentPlan{until: until, resetAt: resetAt})
}

func (p *SessionSpentPlans) Spent(owner string, pool subscriptions.Provider, now time.Time) bool {
	plan, ok := p.cache().Get(sessionHoldKey(owner, pool))
	return ok && now.Before(plan.until)
}

func (p *SessionSpentPlans) RecordedReset(owner string, pool subscriptions.Provider) (time.Time, bool) {
	plan, ok := p.cache().Get(sessionHoldKey(owner, pool))
	return plan.resetAt, ok
}
