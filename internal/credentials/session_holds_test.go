package credentials

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/subscriptions"
)

type memSessionHoldStore struct {
	mu      sync.Mutex
	holds   map[string]SessionHold
	err     error
	deletes int
}

func (s *memSessionHoldStore) GetSessionHold(_ context.Context, owner string, pool subscriptions.Provider) (SessionHold, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return SessionHold{}, false, s.err
	}
	hold, ok := s.holds[sessionHoldKey(owner, pool)]
	return hold, ok, nil
}

func (s *memSessionHoldStore) UpsertSessionHold(_ context.Context, owner string, pool subscriptions.Provider, until time.Time, strikes int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	if s.holds == nil {
		s.holds = make(map[string]SessionHold)
	}
	s.holds[sessionHoldKey(owner, pool)] = SessionHold{HeldUntil: until, Strikes: strikes}
	return nil
}

func (s *memSessionHoldStore) DeleteSessionHold(_ context.Context, owner string, pool subscriptions.Provider) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.deletes++
	if s.err != nil {
		return false, s.err
	}
	key := sessionHoldKey(owner, pool)
	_, existed := s.holds[key]
	delete(s.holds, key)
	return existed, nil
}

func TestSubscriptionSessionHoldsAdaptiveBackoffAndDecay(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	var holds SubscriptionSessionHolds

	expected := []time.Duration{time.Minute, 3 * time.Minute, 5 * time.Minute, 10 * time.Minute, 10 * time.Minute}
	for i, want := range expected {
		d, strikes := holds.HoldAdaptive(ctx, "inst\x00sess", subscriptions.ProviderCodex, now)
		assert.Equal(t, want, d)
		assert.Equal(t, i+1, strikes)
		assert.True(t, holds.Held(ctx, "inst\x00sess", subscriptions.ProviderCodex, now.Add(want-time.Second)))
		assert.False(t, holds.Held(ctx, "inst\x00sess", subscriptions.ProviderCodex, now.Add(want)))
		now = now.Add(want + time.Second)
	}

	// Stale strike beyond the 30m decay window starts fresh at 1m.
	now = now.Add(31 * time.Minute)
	d, strikes := holds.HoldAdaptive(ctx, "inst\x00sess", subscriptions.ProviderCodex, now)
	assert.Equal(t, time.Minute, d)
	assert.Equal(t, 1, strikes)
}

func TestSubscriptionSessionHoldsSharedStoreAndReset(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	store := &memSessionHoldStore{}
	instA := SubscriptionSessionHolds{Store: store}
	instB := SubscriptionSessionHolds{Store: store}
	instC := SubscriptionSessionHolds{Store: store}

	// Instance A records strike 1; instance B immediately observes the hold.
	d, strikes := instA.HoldAdaptive(ctx, "inst\x00sess", subscriptions.ProviderCodex, now)
	require.Equal(t, time.Minute, d)
	require.Equal(t, 1, strikes)
	assert.True(t, instB.Held(ctx, "inst\x00sess", subscriptions.ProviderCodex, now.Add(30*time.Second)))

	// A cold replica (instC, no prior local cache entry) serving a forced turn
	// and calling Reset must still clear the shared hold in Postgres.
	instC.Reset(ctx, "inst\x00sess", subscriptions.ProviderCodex)
	assert.Equal(t, 1, store.deletes)
	assert.False(t, instA.Held(ctx, "inst\x00sess", subscriptions.ProviderCodex, now.Add(35*time.Second)))

	// Next failure on instance A starts back at strike 1 (1m).
	d, strikes = instA.HoldAdaptive(ctx, "inst\x00sess", subscriptions.ProviderCodex, now.Add(2*time.Minute))
	assert.Equal(t, time.Minute, d)
	assert.Equal(t, 1, strikes)
}

func TestSubscriptionSessionHoldsFallsBackToLocalCacheOnStoreError(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	store := &memSessionHoldStore{err: errors.New("db down")}
	holds := SubscriptionSessionHolds{Store: store}

	d, strikes := holds.HoldAdaptive(ctx, "inst\x00sess", subscriptions.ProviderCodex, now)
	assert.Equal(t, time.Minute, d)
	assert.Equal(t, 1, strikes)
	assert.True(t, holds.Held(ctx, "inst\x00sess", subscriptions.ProviderCodex, now.Add(30*time.Second)))

	// When the store recovers with no row, the unsaved local hold is preserved
	// until expiry or explicit release.
	store.err = nil
	assert.True(t, holds.Held(ctx, "inst\x00sess", subscriptions.ProviderCodex, now.Add(45*time.Second)))

	assert.True(t, holds.Release(ctx, "inst\x00sess", subscriptions.ProviderCodex))
	assert.False(t, holds.Held(ctx, "inst\x00sess", subscriptions.ProviderCodex, now.Add(45*time.Second)))
}
