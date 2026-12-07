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
}

type PlanResolver struct {
	reader  providers.SubscriptionPlanReader
	now     func() time.Time
	salt    []byte
	entries *lru.Cache[usage.CredentialKey, subscriptionPlanReading]
	seats   *lru.Cache[string, subscriptionPlanReading]
	lookups singleflight.Group
}

const seatPlanTTL = time.Hour

func NewPlanResolver(reader providers.SubscriptionPlanReader, now func() time.Time) *PlanResolver {
	if now == nil {
		now = time.Now
	}
	entries, _ := lru.New[usage.CredentialKey, subscriptionPlanReading](4096)
	seats, _ := lru.New[string, subscriptionPlanReading](4096)
	return &PlanResolver{reader: reader, now: now, salt: []byte(uuid.NewString()), entries: entries, seats: seats}
}

func (r *PlanResolver) RememberSeat(accountID string, plan providers.SubscriptionPlan) {
	if r == nil || accountID == "" || plan == providers.SubscriptionPlanUnknown {
		return
	}
	r.seats.Add(accountID, subscriptionPlanReading{plan: plan, expiresAt: r.now().Add(seatPlanTTL)})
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
	if err := ctx.Err(); err != nil {
		return providers.SubscriptionPlanUnknown
	}
	key := usage.KeyFor(r.salt, token)
	if reading, cached := r.entries.Get(key); cached && reading.expiresAt.After(r.now()) {
		return reading.plan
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
		ttl := 5 * time.Minute
		if err != nil || plan == providers.SubscriptionPlanUnknown {
			plan = providers.SubscriptionPlanUnknown
			ttl = 15 * time.Second
			if previous, seen := r.entries.Peek(key); err != nil && seen {
				plan = previous.plan
			}
		}
		reading := subscriptionPlanReading{plan: plan, expiresAt: r.now().Add(ttl)}
		r.entries.Add(key, reading)
		return reading, nil
	})
	select {
	case <-ctx.Done():
		return providers.SubscriptionPlanUnknown
	case outcome := <-result:
		reading, ok := outcome.Val.(subscriptionPlanReading)
		if !ok {
			observability.FromContext(ctx).Error("Claude subscription plan lookup returned an unexpected value", "value_type", fmt.Sprintf("%T", outcome.Val))
			return providers.SubscriptionPlanUnknown
		}
		return reading.plan
	}
}
