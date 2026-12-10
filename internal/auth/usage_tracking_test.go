package auth

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type usageTestKeyRepo struct {
	mu     sync.Mutex
	byHash map[string]struct {
		key     *APIKey
		install *Installation
	}
	markUsed    []string
	refreshUsed []string
	firstUsed   map[string]bool
	markErr     error
	refreshErr  error
	refreshNoOp bool
	markNoOp    bool
	markDelay   time.Duration
	markStarted chan struct{}
	markRelease chan struct{}
}

func (r *usageTestKeyRepo) Create(context.Context, CreateAPIKeyParams) (*APIKey, error) {
	return nil, nil
}

func (r *usageTestKeyRepo) GetActiveByHashWithInstallation(_ context.Context, keyHash string) (*APIKey, *Installation, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	row := r.byHash[keyHash]
	keyCopy := *row.key
	instCopy := *row.install
	return &keyCopy, &instCopy, nil
}

func (r *usageTestKeyRepo) ListForInstallation(context.Context, string) ([]*APIKey, error) {
	return nil, nil
}

func (r *usageTestKeyRepo) SoftDelete(context.Context, string, string) (int64, error) {
	return 0, nil
}

func (r *usageTestKeyRepo) MarkUsed(ctx context.Context, id string) (bool, error) {
	firstUse, _, err := r.MarkUsedWithStatus(ctx, id)
	return firstUse, err
}

func (r *usageTestKeyRepo) MarkUsedWithStatus(_ context.Context, id string) (bool, bool, error) {
	if r.markStarted != nil {
		select {
		case r.markStarted <- struct{}{}:
		default:
		}
	}
	if r.markRelease != nil {
		<-r.markRelease
	}
	if r.markDelay > 0 {
		time.Sleep(r.markDelay)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.markUsed = append(r.markUsed, id)
	if r.markErr != nil {
		return false, false, r.markErr
	}
	if r.markNoOp {
		return false, false, nil
	}
	if r.firstUsed == nil {
		r.firstUsed = make(map[string]bool)
	}
	if r.firstUsed[id] {
		return false, true, nil
	}
	r.firstUsed[id] = true
	return true, true, nil
}

func (r *usageTestKeyRepo) RefreshLastUsed(_ context.Context, id string) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.refreshUsed = append(r.refreshUsed, id)
	if r.refreshErr != nil {
		return false, r.refreshErr
	}
	return !r.refreshNoOp, nil
}

func (r *usageTestKeyRepo) counts() (markCount, refreshCount int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.markUsed), len(r.refreshUsed)
}

type usageTestInstallRepo struct {
	InstallationRepository
	mu      sync.Mutex
	calls   []string
	err     error
	started chan struct{}
	release chan struct{}
}

func (r *usageTestInstallRepo) MarkFirstRequestServed(_ context.Context, id string) error {
	if r.started != nil {
		select {
		case r.started <- struct{}{}:
		default:
		}
	}
	if r.release != nil {
		<-r.release
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, id)
	return r.err
}

func (r *usageTestInstallRepo) callCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.calls)
}

type recordingOnboarding struct {
	count atomic.Int32
}

func (o *recordingOnboarding) APIKeyFirstUsed(APIKeyFirstUsedEvent) {
	o.count.Add(1)
}

func (*recordingOnboarding) SubscriptionConnected(SubscriptionConnectedEvent) {}

func (*recordingOnboarding) HarnessLifecycle(HarnessLifecycleEvent) {}

func newUsageTrackingTestFixture(key *APIKey, install *Installation, clock Clock) (*Service, *usageTestKeyRepo, *usageTestInstallRepo, *recordingOnboarding) {
	keyRepo := &usageTestKeyRepo{
		byHash: map[string]struct {
			key     *APIKey
			install *Installation
		}{
			key.KeyHash: {key: key, install: install},
		},
	}
	installRepo := &usageTestInstallRepo{}
	onboarding := &recordingOnboarding{}
	cache := NewLRUAPIKeyCache(128, 128, 5*time.Minute, time.Minute)
	svc := NewService(installRepo, keyRepo, nil, nil, cache, nil, clock).WithOnboardingObserver(onboarding)
	return svc, keyRepo, installRepo, onboarding
}

func TestVerifyAPIKey_WarmCacheCoalescesUsageAndSkipsFirstMarkers(t *testing.T) {
	rawToken := "rk_warm_cache_usage_test_token"
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	var clockMu sync.Mutex
	clock := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	install := &Installation{ID: "inst-1", ExternalID: "org-1"}
	key := &APIKey{ID: "key-1", InstallationID: install.ID, KeyHash: HashAPIKeySHA256(rawToken), Scope: ScopeRouting}
	svc, keyRepo, installRepo, onboarding := newUsageTrackingTestFixture(key, install, clock)

	_, _, _, _, err := svc.VerifyAPIKey(context.Background(), rawToken)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		marks, _ := keyRepo.counts()
		return marks == 1 && installRepo.callCount() == 1 && onboarding.count.Load() == 1
	}, time.Second, 10*time.Millisecond)

	for range 20 {
		_, _, _, _, err = svc.VerifyAPIKey(context.Background(), rawToken)
		require.NoError(t, err)
	}
	assert.Never(t, func() bool {
		marks, refreshes := keyRepo.counts()
		return marks > 1 || refreshes > 0 || installRepo.callCount() > 1
	}, 100*time.Millisecond, 10*time.Millisecond)

	clockMu.Lock()
	now = now.Add(apiKeyMarkInterval + time.Second)
	clockMu.Unlock()

	for range 10 {
		_, _, _, _, err = svc.VerifyAPIKey(context.Background(), rawToken)
		require.NoError(t, err)
	}
	require.Eventually(t, func() bool {
		_, refreshes := keyRepo.counts()
		return refreshes == 1
	}, time.Second, 10*time.Millisecond)

	assert.Never(t, func() bool {
		marks, refreshes := keyRepo.counts()
		return marks > 1 || refreshes > 1 || installRepo.callCount() > 1
	}, 100*time.Millisecond, 10*time.Millisecond)
}

func TestVerifyAPIKey_PreStampedRecordsSkipFirstUseAndFirstRequest(t *testing.T) {
	rawToken := "rk_prestamped_usage_test_token"
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	recent := now.Add(-20 * time.Second)
	install := &Installation{ID: "inst-2", ExternalID: "org-2", FirstRequestServedAt: &recent}
	key := &APIKey{ID: "key-2", InstallationID: install.ID, KeyHash: HashAPIKeySHA256(rawToken), Scope: ScopeRouting, LastUsedAt: &recent}
	svc, keyRepo, installRepo, _ := newUsageTrackingTestFixture(key, install, func() time.Time { return now })

	for range 5 {
		_, _, _, _, err := svc.VerifyAPIKey(context.Background(), rawToken)
		require.NoError(t, err)
	}
	assert.Never(t, func() bool {
		marks, refreshes := keyRepo.counts()
		return marks > 0 || refreshes > 0 || installRepo.callCount() > 0
	}, 100*time.Millisecond, 10*time.Millisecond)
}

func TestVerifyAPIKey_DatabaseErrorsAllowRetryAndPreserveFirstUseEvent(t *testing.T) {
	rawToken := "rk_error_retry_usage_test_token"
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	install := &Installation{ID: "inst-3", ExternalID: "org-3"}
	key := &APIKey{ID: "key-3", InstallationID: install.ID, KeyHash: HashAPIKeySHA256(rawToken), Scope: ScopeRouting}
	svc, keyRepo, installRepo, onboarding := newUsageTrackingTestFixture(key, install, func() time.Time { return now })

	keyRepo.markErr = errors.New("db unavailable")
	installRepo.err = errors.New("db unavailable")

	_, _, _, _, err := svc.VerifyAPIKey(context.Background(), rawToken)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		marks, _ := keyRepo.counts()
		return marks == 1 && installRepo.callCount() == 1
	}, time.Second, 10*time.Millisecond)
	assert.Zero(t, onboarding.count.Load())

	keyRepo.mu.Lock()
	keyRepo.markErr = nil
	keyRepo.mu.Unlock()
	installRepo.mu.Lock()
	installRepo.err = nil
	installRepo.mu.Unlock()

	require.Eventually(t, func() bool {
		_, _, _, _, verifyErr := svc.VerifyAPIKey(context.Background(), rawToken)
		if verifyErr != nil {
			return false
		}
		marks, _ := keyRepo.counts()
		return marks == 2 && installRepo.callCount() == 2 && onboarding.count.Load() == 1
	}, time.Second, 10*time.Millisecond)
}

func TestAPIKeyUsageTracker_BoundsLocalState(t *testing.T) {
	tracker := apiKeyUsageTracker{maxEntries: 2}
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

	for _, id := range []string{"k1", "k2", "k3"} {
		shouldRun, _, token := tracker.claimAPIKey(&APIKey{ID: id}, now)
		require.True(t, shouldRun)
		tracker.completeAPIKey(id, token, now, true, true, false)
	}
	assert.Equal(t, 2, tracker.apiKeys.Len())

	shouldRun, _, _ := tracker.claimAPIKey(&APIKey{ID: "k1"}, now)
	assert.True(t, shouldRun, "evicted key must fall back cleanly to SQL")
}

func TestVerifyAPIKey_NoOpRefreshDoesNotAdvanceLocalWindow(t *testing.T) {
	rawToken := "rk_noop_refresh_usage_test_token"
	var clockMu sync.Mutex
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	install := &Installation{ID: "inst-noop", ExternalID: "org-noop"}
	key := &APIKey{ID: "key-noop", InstallationID: install.ID, KeyHash: HashAPIKeySHA256(rawToken), Scope: ScopeRouting}
	svc, keyRepo, _, _ := newUsageTrackingTestFixture(key, install, clock)

	_, _, _, _, err := svc.VerifyAPIKey(context.Background(), rawToken)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		marks, _ := keyRepo.counts()
		return marks == 1
	}, time.Second, 10*time.Millisecond)

	// Simulate another replica having refreshed last_used_at at t=61s so this
	// replica's refresh at t=95s affects 0 rows in Postgres.
	clockMu.Lock()
	now = now.Add(95 * time.Second)
	clockMu.Unlock()
	keyRepo.mu.Lock()
	keyRepo.refreshNoOp = true
	keyRepo.mu.Unlock()

	_, _, _, _, err = svc.VerifyAPIKey(context.Background(), rawToken)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		_, refreshes := keyRepo.counts()
		return refreshes == 1
	}, time.Second, 10*time.Millisecond)

	// At t=122s (27s after the no-op, well under 1m), Postgres is due again.
	// Because the t=95s no-op must not advance the local suppression window,
	// this request must execute a refresh and persist it.
	clockMu.Lock()
	now = now.Add(27 * time.Second)
	clockMu.Unlock()
	keyRepo.mu.Lock()
	keyRepo.refreshNoOp = false
	keyRepo.mu.Unlock()

	require.Eventually(t, func() bool {
		_, _, _, _, verifyErr := svc.VerifyAPIKey(context.Background(), rawToken)
		if verifyErr != nil {
			return false
		}
		_, refreshes := keyRepo.counts()
		return refreshes >= 2
	}, time.Second, 10*time.Millisecond)

	// Once persisted at t=122s, subsequent warm hits within a minute are suppressed.
	_, refreshesAfterPersist := keyRepo.counts()
	for range 5 {
		_, _, _, _, err = svc.VerifyAPIKey(context.Background(), rawToken)
		require.NoError(t, err)
	}
	assert.Never(t, func() bool {
		marks, refreshes := keyRepo.counts()
		return marks > 1 || refreshes > refreshesAfterPersist
	}, 100*time.Millisecond, 10*time.Millisecond)
}

func TestVerifyAPIKey_ConcurrentInFlightWritesCoalesceToOne(t *testing.T) {
	rawToken := "rk_concurrent_inflight_usage_test_token"
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	install := &Installation{ID: "inst-conc", ExternalID: "org-conc"}
	key := &APIKey{ID: "key-conc", InstallationID: install.ID, KeyHash: HashAPIKeySHA256(rawToken), Scope: ScopeRouting}
	svc, keyRepo, installRepo, onboarding := newUsageTrackingTestFixture(key, install, func() time.Time { return now })

	keyRepo.markStarted = make(chan struct{}, 1)
	keyRepo.markRelease = make(chan struct{})
	installRepo.started = make(chan struct{}, 1)
	installRepo.release = make(chan struct{})

	_, _, _, _, err := svc.VerifyAPIKey(context.Background(), rawToken)
	require.NoError(t, err)
	waitForSignal(t, keyRepo.markStarted, "MarkUsedWithStatus did not start")
	waitForSignal(t, installRepo.started, "MarkFirstRequestServed did not start")

	var wg sync.WaitGroup
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, _, _, verifyErr := svc.VerifyAPIKey(context.Background(), rawToken)
			assert.NoError(t, verifyErr)
		}()
	}
	wg.Wait()

	close(keyRepo.markRelease)
	close(installRepo.release)

	require.Eventually(t, func() bool {
		marks, _ := keyRepo.counts()
		return marks == 1 && installRepo.callCount() == 1 && onboarding.count.Load() == 1
	}, time.Second, 10*time.Millisecond)
	assert.Never(t, func() bool {
		marks, refreshes := keyRepo.counts()
		return marks > 1 || refreshes > 0 || installRepo.callCount() > 1
	}, 100*time.Millisecond, 10*time.Millisecond)
}

func waitForSignal(t *testing.T, ch <-chan struct{}, msg string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(time.Second):
		t.Fatal(msg)
	}
}

func TestVerifyAPIKey_FirstUseNoOpSeedsLocalWindowForWarmHits(t *testing.T) {
	rawToken := "rk_first_use_noop_usage_test_token"
	var clockMu sync.Mutex
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	install := &Installation{ID: "inst-fn", ExternalID: "org-fn"}
	key := &APIKey{ID: "key-fn", InstallationID: install.ID, KeyHash: HashAPIKeySHA256(rawToken), Scope: ScopeRouting}
	svc, keyRepo, _, _ := newUsageTrackingTestFixture(key, install, clock)
	keyRepo.markNoOp = true

	_, _, _, _, err := svc.VerifyAPIKey(context.Background(), rawToken)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		marks, _ := keyRepo.counts()
		return marks == 1
	}, time.Second, 10*time.Millisecond)

	for range 10 {
		_, _, _, _, err = svc.VerifyAPIKey(context.Background(), rawToken)
		require.NoError(t, err)
	}
	assert.Never(t, func() bool {
		marks, refreshes := keyRepo.counts()
		return marks > 1 || refreshes > 0
	}, 100*time.Millisecond, 10*time.Millisecond)

	clockMu.Lock()
	now = now.Add(apiKeyMarkInterval + time.Second)
	clockMu.Unlock()
	_, _, _, _, err = svc.VerifyAPIKey(context.Background(), rawToken)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		_, refreshes := keyRepo.counts()
		return refreshes == 1
	}, time.Second, 10*time.Millisecond)
}
