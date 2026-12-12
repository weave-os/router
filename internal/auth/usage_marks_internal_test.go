package auth

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestLastUsedRefreshesDeferredRetryHonoursBackoff(t *testing.T) {
	var refreshes lastUsedRefreshes
	now := time.Now()

	if !refreshes.claim("key", now) {
		t.Fatal("the first claim must succeed")
	}
	if refreshes.claim("key", now.Add(time.Second)) {
		t.Fatal("a claim inside the coalescing interval must be refused")
	}

	refreshes.deferRetry("key", now)

	if refreshes.claim("key", now.Add(lastUsedRetryBackoff/2)) {
		t.Fatal("a deferred retry must not be allowed before the backoff elapses")
	}
	if !refreshes.claim("key", now.Add(lastUsedRetryBackoff)) {
		t.Fatal("a deferred retry must be allowed once the backoff elapses")
	}
}

func TestLastUsedRefreshesDeferredRetryPreservesNewerClaim(t *testing.T) {
	var refreshes lastUsedRefreshes
	now := time.Now()
	newer := now.Add(apiKeyLastUsedCoalesceInterval)

	if !refreshes.claim("key", now) {
		t.Fatal("the first claim must succeed")
	}
	refreshes.release("key", now)
	if !refreshes.claim("key", newer) {
		t.Fatal("the replacement claim must succeed")
	}

	refreshes.deferRetry("key", now)

	if got := refreshes.last["key"]; !got.Equal(newer) {
		t.Fatalf("a stale retry deferral replaced the newer claim: got %v, want %v", got, newer)
	}
}

func TestLastUsedRefreshesReleaseAllowsImmediateRetry(t *testing.T) {
	var refreshes lastUsedRefreshes
	now := time.Now()

	if !refreshes.claim("key", now) {
		t.Fatal("the first claim must succeed")
	}
	refreshes.release("key", now)
	if !refreshes.claim("key", now) {
		t.Fatal("a released claim must be retryable immediately")
	}
}

func TestLastUsedRefreshesEvictsAtCapacity(t *testing.T) {
	var refreshes lastUsedRefreshes
	now := time.Now()

	for index := range lastUsedRefreshCapacity {
		if !refreshes.claim(fmt.Sprintf("key-%d", index), now) {
			t.Fatalf("claim %d must succeed", index)
		}
	}

	if !refreshes.claim("fresh-key", now) {
		t.Fatal("a claim at capacity must evict an entry instead of dropping usage work")
	}
	if len(refreshes.last) != lastUsedRefreshCapacity {
		t.Fatalf("expected %d entries after eviction, got %d", lastUsedRefreshCapacity, len(refreshes.last))
	}
}

func TestLastUsedRefreshesSweepsExpiredEntriesAtCapacity(t *testing.T) {
	var refreshes lastUsedRefreshes
	old := time.Now().Add(-2 * apiKeyLastUsedCoalesceInterval)

	for index := range lastUsedRefreshCapacity {
		if !refreshes.claim(fmt.Sprintf("key-%d", index), old) {
			t.Fatalf("claim %d must succeed", index)
		}
	}
	if len(refreshes.last) != lastUsedRefreshCapacity {
		t.Fatalf("expected %d entries, got %d", lastUsedRefreshCapacity, len(refreshes.last))
	}

	if !refreshes.claim("fresh-key", time.Now()) {
		t.Fatal("a claim at capacity must succeed after sweeping expired entries")
	}
	if len(refreshes.last) != 1 {
		t.Fatalf("expired entries must be swept, got %d entries", len(refreshes.last))
	}
}

type usageMarkAPIKeyRepository struct {
	APIKeyRepository
	markUsedCalls        atomic.Int32
	refreshLastUsedCalls atomic.Int32
}

func (r *usageMarkAPIKeyRepository) MarkUsed(context.Context, string) (bool, bool, error) {
	r.markUsedCalls.Add(1)
	return false, true, nil
}

func (r *usageMarkAPIKeyRepository) RefreshLastUsed(context.Context, string) (bool, error) {
	r.refreshLastUsedCalls.Add(1)
	return true, nil
}

func TestFireMarkUsedConfirmsSuccessfulNonFirstUse(t *testing.T) {
	repo := &usageMarkAPIKeyRepository{}
	now := time.Now()
	svc := &Service{
		apiKeys:    repo,
		usageMarks: newUsageMarks(),
		now:        func() time.Time { return now },
	}
	key := &APIKey{ID: "key"}

	svc.fireMarkUsed(context.Background(), key, nil)
	require.Eventually(t, func() bool {
		return svc.usageMarks.firstUseKnown(key.ID)
	}, time.Second, time.Millisecond)

	svc.usageMarks.lastUsed.release(key.ID, now)
	svc.fireMarkUsed(context.Background(), key, nil)
	require.Eventually(t, func() bool {
		return repo.refreshLastUsedCalls.Load() == 1
	}, time.Second, time.Millisecond)
	if got := repo.markUsedCalls.Load(); got != 1 {
		t.Fatalf("confirmed first use must use the refresh path, got %d MarkUsed calls", got)
	}
}

type usageMarkInstallationRepository struct {
	InstallationRepository
	markFirstRequestServedCalls atomic.Int32
}

func (r *usageMarkInstallationRepository) MarkFirstRequestServed(context.Context, string) (bool, error) {
	r.markFirstRequestServedCalls.Add(1)
	return false, nil
}

func TestFireMarkFirstRequestServedConfirmsSuccessfulZeroRowWrite(t *testing.T) {
	repo := &usageMarkInstallationRepository{}
	svc := &Service{installations: repo, usageMarks: newUsageMarks()}
	installation := &Installation{ID: "installation"}

	svc.fireMarkFirstRequestServed(context.Background(), installation)
	require.Eventually(t, func() bool {
		return svc.usageMarks.firstRequestServedKnown(installation.ID)
	}, time.Second, time.Millisecond)

	require.Eventually(t, func() bool {
		svc.usageMarks.firstRequestServedInFlight.mu.Lock()
		defer svc.usageMarks.firstRequestServedInFlight.mu.Unlock()
		_, pending := svc.usageMarks.firstRequestServedInFlight.pending[installation.ID]
		return !pending
	}, time.Second, time.Millisecond)

	svc.fireMarkFirstRequestServed(context.Background(), installation)
	if got := repo.markFirstRequestServedCalls.Load(); got != 1 {
		t.Fatalf("a confirmed zero-row write must not be retried, got %d calls", got)
	}
}
