package auth

import (
	"fmt"
	"testing"
	"time"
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
