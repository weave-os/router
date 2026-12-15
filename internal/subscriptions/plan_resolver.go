package subscriptions

import (
	"context"
	"fmt"
	"time"

	"weave-os/router/internal/credentials/usage"
	"weave-os/router/internal/observability"
	"weave-os/router/internal/providers"

	"github.com/google/uuid"
	lru "github.com/hashicorp/golang-lru/v2"
	"golang.org/x/sync/singleflight"
)

type subscriptionPlanReading struct {
	plan      providers.SubscriptionPlan
	expiresAt time.Time
	reported  bool
}

type PlanResolver struct {
	reader  providers.SubscriptionPlanReader
	now     func() time.Time
	salt    []byte
	entries *lru.Cache[usage.CredentialKey, subscriptionPlanReading]
	seats   *lru.Cache[string, subscriptionPlanReading]
	lookups singleflight.Group
}

const seatPlanMemo = time.Hour

func NewPlanResolver(reader providers.SubscriptionPlanReader, now func() time.Time) *PlanResolver {
	if now == nil {
		now = time.Now
	}
	entries, _ := lru.New[usage.CredentialKey, subscriptionPlanReading](4096)
	seats, _ := lru.New[string, subscriptionPlanReading](4096)
	return &PlanResolver{reader: reader, now: now, salt: []byte(uuid.NewString()), entries: entries, seats: seats}
}

func (r *PlanResolver) ResolveSeat(ctx context.Context, accountID string, token []byte) providers.SubscriptionPlan {
	reading := r.resolve(ctx, token)
	if accountID != "" && reading.reported {
		r.seats.Add(accountID, subscriptionPlanReading{plan: reading.plan, expiresAt: r.now().Add(seatPlanMemo), reported: true})
	}
	return reading.plan
}

func (r *PlanResolver) SeatPlan(accountID string) providers.SubscriptionPlan {
	if r == nil {
		return providers.SubscriptionPlanUnknown
	}
	if reading, seen := r.seats.Get(accountID); seen && reading.expiresAt.After(r.now()) {
		return reading.plan
	}
	return providers.SubscriptionPlanUnknown
}

func (r *PlanResolver) Resolve(ctx context.Context, token []byte) providers.SubscriptionPlan {
	return r.resolve(ctx, token).plan
}

func (r *PlanResolver) resolve(ctx context.Context, token []byte) subscriptionPlanReading {
	if err := ctx.Err(); err != nil {
		return subscriptionPlanReading{plan: providers.SubscriptionPlanUnknown}
	}
	key := usage.KeyFor(r.salt, token)
	if reading, cached := r.entries.Get(key); cached && reading.expiresAt.After(r.now()) {
		return reading
	}
	result := r.lookups.DoChan(string(key), func() (lookupReading any, lookupErr error) {
		defer func() {
			if recover() != nil {
				observability.FromContext(ctx).Error("Claude subscription profile lookup panicked")
				reading := subscriptionPlanReading{plan: providers.SubscriptionPlanUnknown, expiresAt: r.now().Add(15 * time.Second)}
				r.entries.Add(key, reading)
				lookupReading, lookupErr = reading, nil
			}
		}()
		if reading, cached := r.entries.Get(key); cached && reading.expiresAt.After(r.now()) {
			return reading, nil
		}
		profileCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		plan, err := r.reader.SubscriptionPlan(profileCtx, token)
		if err != nil {
			observability.FromContext(ctx).Warn("Claude subscription profile unavailable", "err", err)
		}
		ttl, reported := 5*time.Minute, true
		if err != nil || plan == providers.SubscriptionPlanUnknown {
			reported = false
			plan = providers.SubscriptionPlanUnknown
			ttl = 15 * time.Second
			if previous, seen := r.entries.Peek(key); err != nil && seen {
				plan = previous.plan
			}
		}
		reading := subscriptionPlanReading{plan: plan, expiresAt: r.now().Add(ttl), reported: reported}
		r.entries.Add(key, reading)
		return reading, nil
	})
	select {
	case <-ctx.Done():
		return subscriptionPlanReading{plan: providers.SubscriptionPlanUnknown}
	case outcome := <-result:
		reading, ok := outcome.Val.(subscriptionPlanReading)
		if !ok {
			observability.FromContext(ctx).Error("Claude subscription plan lookup returned an unexpected value", "value_type", fmt.Sprintf("%T", outcome.Val))
			return subscriptionPlanReading{plan: providers.SubscriptionPlanUnknown}
		}
		return reading
	}
}
