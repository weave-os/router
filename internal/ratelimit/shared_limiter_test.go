package ratelimit

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

type memoryWindowStore struct {
	mu      sync.Mutex
	counts  map[string]map[time.Time]int64
	failing bool
	pruned  []time.Time
}

func newMemoryWindowStore() *memoryWindowStore {
	return &memoryWindowStore{counts: make(map[string]map[time.Time]int64)}
}

func (s *memoryWindowStore) AddRequests(_ context.Context, installationID string, windowStart, previousWindowStart time.Time, count int64) (WindowTotals, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failing {
		return WindowTotals{}, errors.New("store unavailable")
	}
	windows := s.counts[installationID]
	if windows == nil {
		windows = make(map[time.Time]int64)
		s.counts[installationID] = windows
	}
	windows[windowStart] += count
	return WindowTotals{Current: windows[windowStart], Previous: windows[previousWindowStart]}, nil
}

func (s *memoryWindowStore) DeleteWindowsBefore(_ context.Context, cutoff time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruned = append(s.pruned, cutoff)
	return nil
}

func (s *memoryWindowStore) total(installationID string, windowStart time.Time) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.counts[installationID][windowStart]
}

type testClock struct{ at time.Time }

func (c *testClock) now() time.Time { return c.at }

var (
	windowOrigin       = time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	testInstallationID = "11111111-1111-1111-1111-111111111111"
)

func admitN(t *testing.T, limiter *SharedLimiter, installationID string, perMinute, n int) int {
	t.Helper()
	allowed := 0
	for range n {
		if limiter.Admit(installationID, perMinute).Allowed {
			allowed++
		}
	}
	return allowed
}

func TestSharedLimiterEnforcesOneLimitAcrossReplicas(t *testing.T) {
	store := newMemoryWindowStore()
	clock := &testClock{at: windowOrigin.Add(10 * time.Second)}
	first := NewSharedLimiter(store, clock.now, nil)
	second := NewSharedLimiter(store, clock.now, nil)

	if got := admitN(t, first, testInstallationID, 10, 6); got != 6 {
		t.Fatalf("first replica admitted %d, want 6", got)
	}
	if got := admitN(t, second, testInstallationID, 10, 1); got != 1 {
		t.Fatalf("second replica admitted %d, want 1", got)
	}
	first.Sync(context.Background())
	second.Sync(context.Background())

	if got := admitN(t, second, testInstallationID, 10, 10); got != 3 {
		t.Fatalf("second replica admitted %d after sync, want the 3 left in the shared limit", got)
	}
	decision := second.Admit(testInstallationID, 10)
	if decision.Allowed || decision.RetryAfter < time.Second {
		t.Fatalf("decision = %+v, want a rejection with a Retry-After of at least 1s", decision)
	}
	second.Sync(context.Background())
	if got := store.total(testInstallationID, windowOrigin); got != 10 {
		t.Fatalf("shared count = %d, want 10 admitted requests", got)
	}
}

func TestSharedLimiterSlidesPreviousWindow(t *testing.T) {
	store := newMemoryWindowStore()
	clock := &testClock{at: windowOrigin.Add(30 * time.Second)}
	limiter := NewSharedLimiter(store, clock.now, nil)
	if got := admitN(t, limiter, testInstallationID, 10, 10); got != 10 {
		t.Fatalf("admitted %d, want 10", got)
	}
	limiter.Sync(context.Background())

	clock.at = windowOrigin.Add(Window + 30*time.Second)
	if got := admitN(t, limiter, testInstallationID, 10, 10); got != 5 {
		t.Fatalf("admitted %d halfway through the next window, want 5 (half the previous window still counts)", got)
	}

	clock.at = windowOrigin.Add(3 * Window)
	if got := admitN(t, limiter, testInstallationID, 10, 10); got != 10 {
		t.Fatalf("admitted %d after the old windows expired, want 10", got)
	}
}

func TestSharedLimiterKeepsCountsWhenSyncFails(t *testing.T) {
	store := newMemoryWindowStore()
	store.failing = true
	clock := &testClock{at: windowOrigin.Add(5 * time.Second)}
	var syncErrors int
	limiter := NewSharedLimiter(store, clock.now, func(error) { syncErrors++ })

	if got := admitN(t, limiter, testInstallationID, 10, 3); got != 3 {
		t.Fatalf("admitted %d, want 3", got)
	}
	limiter.Sync(context.Background())
	if syncErrors != 1 {
		t.Fatalf("sync errors = %d, want 1 per sync", syncErrors)
	}
	if got := admitN(t, limiter, testInstallationID, 10, 10); got != 7 {
		t.Fatalf("admitted %d while the store is down, want the local limit of 7 left", got)
	}

	store.failing = false
	limiter.Sync(context.Background())
	if got := store.total(testInstallationID, windowOrigin); got != 10 {
		t.Fatalf("shared count = %d after recovery, want all 10 admitted requests flushed", got)
	}
}

func TestSharedLimiterKeysAreIndependent(t *testing.T) {
	clock := &testClock{at: windowOrigin}
	limiter := NewSharedLimiter(newMemoryWindowStore(), clock.now, nil)
	other := "22222222-2222-2222-2222-222222222222"
	admitN(t, limiter, testInstallationID, 2, 2)
	if !limiter.Admit(other, 2).Allowed {
		t.Fatal("another installation was limited by the first installation's requests")
	}
}

func TestSharedLimiterEvictsIdleKeysAndPrunesWindows(t *testing.T) {
	store := newMemoryWindowStore()
	clock := &testClock{at: windowOrigin}
	limiter := NewSharedLimiter(store, clock.now, nil)
	admitN(t, limiter, testInstallationID, 10, 1)
	limiter.Sync(context.Background())

	clock.at = windowOrigin.Add(5 * Window)
	limiter.Sync(context.Background())
	if len(limiter.keys) != 0 {
		t.Fatalf("tracked keys = %d, want idle key evicted", len(limiter.keys))
	}
	if len(store.pruned) != 2 || !store.pruned[1].Equal(windowOrigin.Add(2*Window)) {
		t.Fatalf("pruned cutoffs = %v, want one prune per minute keeping 3 windows", store.pruned)
	}
}

func TestSharedLimiterRunStopsWithContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		NewSharedLimiter(newMemoryWindowStore(), nil, nil).Run(ctx, time.Millisecond)
		close(done)
	}()
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Run did not stop after its context was cancelled")
	}
}

type hookedWindowStore struct {
	*memoryWindowStore
	duringAdd func()
}

func (s *hookedWindowStore) AddRequests(ctx context.Context, installationID string, windowStart, previousWindowStart time.Time, count int64) (WindowTotals, error) {
	if s.duringAdd != nil {
		s.duringAdd()
	}
	return s.memoryWindowStore.AddRequests(ctx, installationID, windowStart, previousWindowStart, count)
}

func TestSharedLimiterCountsRequestsWhileTheirSyncIsInFlight(t *testing.T) {
	store := &hookedWindowStore{memoryWindowStore: newMemoryWindowStore()}
	clock := &testClock{at: windowOrigin.Add(5 * time.Second)}
	limiter := NewSharedLimiter(store, clock.now, nil)
	if got := admitN(t, limiter, testInstallationID, 10, 10); got != 10 {
		t.Fatalf("admitted %d, want 10", got)
	}
	inFlightAdmits := -1
	store.duringAdd = func() { inFlightAdmits = admitN(t, limiter, testInstallationID, 10, 5) }
	limiter.Sync(context.Background())
	if inFlightAdmits != 0 {
		t.Fatalf("admitted %d while the batch was being written, want 0", inFlightAdmits)
	}
}

func TestSharedLimiterKeepsUnflushedPreviousWindowCounts(t *testing.T) {
	store := newMemoryWindowStore()
	store.failing = true
	clock := &testClock{at: windowOrigin.Add(55 * time.Second)}
	limiter := NewSharedLimiter(store, clock.now, nil)
	if got := admitN(t, limiter, testInstallationID, 10, 10); got != 10 {
		t.Fatalf("admitted %d, want 10", got)
	}
	clock.at = windowOrigin.Add(Window + time.Second)
	limiter.Sync(context.Background())
	if got := admitN(t, limiter, testInstallationID, 10, 5); got != 0 {
		t.Fatalf("admitted %d with the previous minute unflushed and nearly unweighted, want 0", got)
	}
}

func TestSharedLimiterIgnoresOlderTimestampsAfterRollover(t *testing.T) {
	store := newMemoryWindowStore()
	clock := &testClock{at: windowOrigin.Add(30 * time.Second)}
	limiter := NewSharedLimiter(store, clock.now, nil)
	admitN(t, limiter, testInstallationID, 10, 4)
	limiter.Sync(context.Background())
	clock.at = windowOrigin.Add(Window)
	admitN(t, limiter, testInstallationID, 10, 1)
	clock.at = windowOrigin.Add(Window - time.Millisecond)
	admitN(t, limiter, testInstallationID, 10, 1)
	if got := limiter.keys[testInstallationID].shared.Previous; got != 4 {
		t.Fatalf("previous window = %d after an older timestamp, want the synced 4 kept", got)
	}
}

func TestSharedLimiterRetryAfterCountsUnflushedPreviousWindow(t *testing.T) {
	store := newMemoryWindowStore()
	store.failing = true
	clock := &testClock{at: windowOrigin.Add(55 * time.Second)}
	limiter := NewSharedLimiter(store, clock.now, nil)
	admitN(t, limiter, testInstallationID, 10, 10)
	clock.at = windowOrigin.Add(Window + 3*time.Second)
	decision := limiter.Admit(testInstallationID, 10)
	if decision.Allowed || decision.RetryAfter != 3*time.Second {
		t.Fatalf("decision = %+v, want rejected with RetryAfter 3s until the previous minute weighs below 9", decision)
	}
}
