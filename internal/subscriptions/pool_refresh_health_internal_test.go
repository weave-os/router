package subscriptions

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/requestcontext"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type inFlightRefreshLeaseResult struct {
	acct    Account
	release func()
	err     error
}

type inFlightRefreshCase struct {
	name            string
	waiterExtra     bool
	mutate          func(*Pool) bool
	wantLeaderSeat  string
	wantWaiterSeat  string
	wantWaiterState auth.SubscriptionAccountState
}

func waitForLeasedCount(t *testing.T, p *Pool, accountID string, want int) {
	t.Helper()
	require.Eventually(t, func() bool {
		p.mu.Lock()
		defer p.mu.Unlock()
		state, ok := p.accounts[accountID]
		return ok && state.leased == want
	}, time.Second, time.Millisecond)
}

func assertNotLeased(t *testing.T, p *Pool, accountID string) {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	if state, ok := p.accounts[accountID]; ok {
		assert.Equal(t, 0, state.leased)
	}
}

func awaitLeaseResult(t *testing.T, ch <-chan inFlightRefreshLeaseResult, label string) inFlightRefreshLeaseResult {
	t.Helper()
	select {
	case res := <-ch:
		return res
	case <-time.After(5 * time.Second):
		t.Fatalf("%s lease did not return", label)
		return inFlightRefreshLeaseResult{}
	}
}

func runInFlightRefreshCase(t *testing.T, now time.Time, tc inFlightRefreshCase) {
	t.Helper()
	p := NewPool("owner", ProviderClaude, func() time.Time { return now })
	require.NoError(t, p.Upsert(Account{
		ID: "a", OwnerID: "owner", Provider: ProviderClaude,
		Enabled: true, State: auth.SubscriptionAccountStateActive, TokenRefreshVersion: 1,
	}))
	require.NoError(t, p.Upsert(Account{
		ID: "b", OwnerID: "owner", Provider: ProviderClaude,
		Enabled: true, State: auth.SubscriptionAccountStateActive, AccessToken: "backup-token",
	}))

	started := make(chan struct{})
	releaseRefresh := make(chan struct{})
	refresh := func(ctx context.Context, acct Account) (Account, error) {
		close(started)
		<-releaseRefresh
		acct.AccessToken = "fresh-token"
		acct.AccessTokenExpiresAt = now.Add(time.Hour)
		acct.TokenRefreshVersion = 2
		return acct, ctx.Err()
	}

	leaderDone := make(chan inFlightRefreshLeaseResult, 1)
	go func() {
		acct, rel, err := p.Lease(context.Background(), ProviderClaude, "shared-session", refresh)
		leaderDone <- inFlightRefreshLeaseResult{acct: acct, release: rel, err: err}
	}()
	<-started

	waiterCtx := context.Background()
	if tc.waiterExtra {
		waiterCtx = requestcontext.WithSubscriptionExtraUsage(waiterCtx)
	}
	waiterDone := make(chan inFlightRefreshLeaseResult, 1)
	go func() {
		acct, rel, err := p.Lease(waiterCtx, ProviderClaude, "shared-session", refresh)
		waiterDone <- inFlightRefreshLeaseResult{acct: acct, release: rel, err: err}
	}()
	waitForLeasedCount(t, p, "a", 2)

	require.True(t, tc.mutate(p))
	close(releaseRefresh)

	leader := awaitLeaseResult(t, leaderDone, "leader")
	require.NoError(t, leader.err)
	leader.release()
	assert.Equal(t, tc.wantLeaderSeat, leader.acct.ID)

	waiter := awaitLeaseResult(t, waiterDone, "waiter")
	require.NoError(t, waiter.err)
	waiter.release()
	assert.Equal(t, tc.wantWaiterSeat, waiter.acct.ID)
	if tc.wantWaiterState != "" {
		assert.Equal(t, tc.wantWaiterState, waiter.acct.State)
		assert.Equal(t, "fresh-token", waiter.acct.AccessToken)
	}
	assertNotLeased(t, p, "a")
	assertNotLeased(t, p, "b")

	followUp, rel, err := p.Lease(context.Background(), ProviderClaude, "", nil)
	require.NoError(t, err)
	rel()
	assert.Equal(t, "b", followUp.ID)
}

func TestPoolInFlightRefreshPreservesConcurrentHealthTransitions(t *testing.T) {
	now := time.Date(2026, 9, 20, 12, 0, 0, 0, time.UTC)
	cases := []inFlightRefreshCase{
		{
			name:           "cooldown rotates leader and coalesced waiter to healthy backup",
			mutate:         func(p *Pool) bool { return p.Cooldown("a", now.Add(time.Hour)) },
			wantLeaderSeat: "b",
			wantWaiterSeat: "b",
		},
		{
			name:           "disable rotates leader and coalesced waiter to healthy backup",
			mutate:         func(p *Pool) bool { return p.Disable("a") },
			wantLeaderSeat: "b",
			wantWaiterSeat: "b",
		},
		{
			name:           "reconnect required rotates leader and coalesced waiter to healthy backup",
			mutate:         func(p *Pool) bool { return p.ReconnectRequired("a") },
			wantLeaderSeat: "b",
			wantWaiterSeat: "b",
		},
		{
			name:           "remove rotates leader and coalesced waiter to healthy backup",
			mutate:         func(p *Pool) bool { return p.Remove("a") },
			wantLeaderSeat: "b",
			wantWaiterSeat: "b",
		},
		{
			name:            "exhaust rotates standard leader while Claude extra-usage waiter keeps Exhausted state",
			waiterExtra:     true,
			mutate:          func(p *Pool) bool { return p.Exhaust("a", now.Add(time.Hour)) },
			wantLeaderSeat:  "b",
			wantWaiterSeat:  "a",
			wantWaiterState: auth.SubscriptionAccountStateExhausted,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runInFlightRefreshCase(t, now, tc)
		})
	}
}

func TestPoolInFlightRefreshAdoptsStricterHealthFromRefresher(t *testing.T) {
	now := time.Date(2026, 9, 20, 12, 0, 0, 0, time.UTC)
	p := NewPool("owner", ProviderClaude, func() time.Time { return now })
	require.NoError(t, p.Upsert(Account{
		ID: "a", OwnerID: "owner", Provider: ProviderClaude,
		Enabled: true, State: auth.SubscriptionAccountStateActive, TokenRefreshVersion: 1,
	}))

	refresh := func(ctx context.Context, acct Account) (Account, error) {
		acct.AccessToken = "fresh-token"
		acct.AccessTokenExpiresAt = now.Add(time.Hour)
		acct.TokenRefreshVersion = 2
		acct.State = auth.SubscriptionAccountStateExhausted
		acct.CooldownTil = now.Add(time.Hour)
		return acct, ctx.Err()
	}

	extraCtx := requestcontext.WithSubscriptionExtraUsage(context.Background())
	acct, rel, err := p.Lease(extraCtx, ProviderClaude, "", refresh)
	require.NoError(t, err)
	rel()
	assert.Equal(t, auth.SubscriptionAccountStateExhausted, acct.State)
	assert.Equal(t, now.Add(time.Hour), acct.CooldownTil)
	assert.Equal(t, "fresh-token", acct.AccessToken)
}

func TestPoolInFlightRefreshHandlesConcurrentUpsertVersions(t *testing.T) {
	now := time.Date(2026, 9, 20, 12, 0, 0, 0, time.UTC)

	t.Run("newer empty-token upsert triggers one re-refresh on a single-seat pool", func(t *testing.T) {
		p := NewPool("owner", ProviderClaude, func() time.Time { return now })
		require.NoError(t, p.Upsert(Account{
			ID: "a", OwnerID: "owner", Provider: ProviderClaude,
			Enabled: true, State: auth.SubscriptionAccountStateActive, TokenRefreshVersion: 1,
		}))

		started := make(chan struct{})
		releaseFirst := make(chan struct{})
		var calls atomic.Int32
		refresh := func(ctx context.Context, acct Account) (Account, error) {
			if calls.Add(1) == 1 {
				close(started)
				<-releaseFirst
				acct.AccessToken = "stale-v2"
				acct.AccessTokenExpiresAt = now.Add(time.Hour)
				acct.TokenRefreshVersion = 2
				return acct, ctx.Err()
			}
			acct.AccessToken = "fresh-v4"
			acct.AccessTokenExpiresAt = now.Add(time.Hour)
			acct.TokenRefreshVersion = 4
			return acct, ctx.Err()
		}

		done := make(chan inFlightRefreshLeaseResult, 1)
		go func() {
			acct, rel, err := p.Lease(context.Background(), ProviderClaude, "", refresh)
			done <- inFlightRefreshLeaseResult{acct: acct, release: rel, err: err}
		}()
		<-started

		require.NoError(t, p.Upsert(Account{
			ID: "a", OwnerID: "owner", Provider: ProviderClaude,
			Enabled: true, State: auth.SubscriptionAccountStateActive, TokenRefreshVersion: 3,
		}))
		close(releaseFirst)

		got := awaitLeaseResult(t, done, "empty-token upsert")
		require.NoError(t, got.err)
		got.release()
		assert.Equal(t, "fresh-v4", got.acct.AccessToken)
		assert.Equal(t, int64(4), got.acct.TokenRefreshVersion)
		assert.Equal(t, int32(2), calls.Load())
	})

	t.Run("newer populated-token upsert is not overwritten by stale refresh", func(t *testing.T) {
		p := NewPool("owner", ProviderClaude, func() time.Time { return now })
		require.NoError(t, p.Upsert(Account{
			ID: "a", OwnerID: "owner", Provider: ProviderClaude,
			Enabled: true, State: auth.SubscriptionAccountStateActive, TokenRefreshVersion: 1,
		}))

		started := make(chan struct{})
		releaseRefresh := make(chan struct{})
		refresh := func(ctx context.Context, acct Account) (Account, error) {
			close(started)
			<-releaseRefresh
			acct.AccessToken = "stale-token"
			acct.AccessTokenExpiresAt = now.Add(time.Hour)
			acct.TokenRefreshVersion = 2
			return acct, ctx.Err()
		}

		done := make(chan inFlightRefreshLeaseResult, 1)
		go func() {
			acct, rel, err := p.Lease(context.Background(), ProviderClaude, "", refresh)
			done <- inFlightRefreshLeaseResult{acct: acct, release: rel, err: err}
		}()
		<-started

		require.NoError(t, p.Upsert(Account{
			ID: "a", OwnerID: "owner", Provider: ProviderClaude,
			Enabled: true, State: auth.SubscriptionAccountStateActive,
			AccessToken: "newer-token", AccessTokenExpiresAt: now.Add(2 * time.Hour), TokenRefreshVersion: 3,
		}))
		close(releaseRefresh)

		got := awaitLeaseResult(t, done, "populated-token upsert")
		require.NoError(t, got.err)
		got.release()
		assert.Equal(t, "newer-token", got.acct.AccessToken)
		assert.Equal(t, int64(3), got.acct.TokenRefreshVersion)
	})
}

func TestPoolInFlightRefreshRotatesPastUnusableRefreshResult(t *testing.T) {
	now := time.Date(2026, 9, 20, 12, 0, 0, 0, time.UTC)
	p := NewPool("owner", ProviderClaude, func() time.Time { return now })
	require.NoError(t, p.Upsert(Account{
		ID: "a", OwnerID: "owner", Provider: ProviderClaude,
		Enabled: true, State: auth.SubscriptionAccountStateActive, TokenRefreshVersion: 1,
	}))
	require.NoError(t, p.Upsert(Account{
		ID: "b", OwnerID: "owner", Provider: ProviderClaude,
		Enabled: true, State: auth.SubscriptionAccountStateActive, AccessToken: "backup-token",
	}))

	var calls atomic.Int32
	refresh := func(ctx context.Context, acct Account) (Account, error) {
		calls.Add(1)
		acct.AccessToken = ""
		acct.AccessTokenExpiresAt = time.Time{}
		return acct, ctx.Err()
	}

	got, rel, err := p.Lease(context.Background(), ProviderClaude, "sticky-session", refresh)
	require.NoError(t, err)
	rel()
	assert.Equal(t, "b", got.ID)
	assert.Equal(t, int32(1), calls.Load())
	assertNotLeased(t, p, "a")
	assertNotLeased(t, p, "b")
}

func TestPoolInFlightRefreshDoesNotRestoreCooldownAfterReconnectRequired(t *testing.T) {
	now := time.Date(2026, 9, 20, 12, 0, 0, 0, time.UTC)
	p := NewPool("owner", ProviderClaude, func() time.Time { return now })
	require.NoError(t, p.Upsert(Account{
		ID: "a", OwnerID: "owner", Provider: ProviderClaude,
		Enabled: true, State: auth.SubscriptionAccountStateActive,
		CooldownTil: now.Add(-time.Second), TokenRefreshVersion: 1,
	}))

	started := make(chan struct{})
	releaseRefresh := make(chan struct{})
	refresh := func(ctx context.Context, acct Account) (Account, error) {
		close(started)
		<-releaseRefresh
		acct.AccessToken = "fresh-token"
		acct.AccessTokenExpiresAt = now.Add(time.Hour)
		acct.TokenRefreshVersion = 2
		return acct, ctx.Err()
	}

	done := make(chan inFlightRefreshLeaseResult, 1)
	go func() {
		acct, rel, err := p.Lease(context.Background(), ProviderClaude, "", refresh)
		done <- inFlightRefreshLeaseResult{acct: acct, release: rel, err: err}
	}()
	<-started

	require.True(t, p.ReconnectRequired("a"))
	close(releaseRefresh)

	got := awaitLeaseResult(t, done, "reconnect-required")
	require.ErrorIs(t, got.err, ErrNoAvailableAccount)

	require.NoError(t, p.Upsert(Account{
		ID: "a", OwnerID: "owner", Provider: ProviderClaude,
		Enabled: true, State: auth.SubscriptionAccountStateActive,
		AccessToken: "reconnected-token", AccessTokenExpiresAt: now.Add(time.Hour), TokenRefreshVersion: 3,
	}))

	reconnected, rel, err := p.Lease(context.Background(), ProviderClaude, "", nil)
	require.NoError(t, err)
	rel()
	assert.Equal(t, "a", reconnected.ID)
	assert.Equal(t, "reconnected-token", reconnected.AccessToken)
	assert.Equal(t, auth.SubscriptionAccountStateActive, reconnected.State)
}

func TestPoolInFlightRefreshDoesNotPromoteExpiredCooldownOverLiveExhausted(t *testing.T) {
	now := time.Date(2026, 9, 20, 12, 0, 0, 0, time.UTC)
	p := NewPool("owner", ProviderClaude, func() time.Time { return now })
	require.NoError(t, p.Upsert(Account{
		ID: "a", OwnerID: "owner", Provider: ProviderClaude,
		Enabled: true, State: auth.SubscriptionAccountStateCooldown,
		CooldownTil: now.Add(-time.Second), TokenRefreshVersion: 1,
	}))

	started := make(chan struct{})
	releaseRefresh := make(chan struct{})
	refresh := func(ctx context.Context, acct Account) (Account, error) {
		close(started)
		<-releaseRefresh
		acct.AccessToken = "fresh-token"
		acct.AccessTokenExpiresAt = now.Add(time.Hour)
		acct.TokenRefreshVersion = 2
		return acct, ctx.Err()
	}

	extraCtx := requestcontext.WithSubscriptionExtraUsage(context.Background())
	done := make(chan inFlightRefreshLeaseResult, 1)
	go func() {
		acct, rel, err := p.Lease(extraCtx, ProviderClaude, "", refresh)
		done <- inFlightRefreshLeaseResult{acct: acct, release: rel, err: err}
	}()
	<-started

	futureReset := now.Add(time.Hour)
	require.True(t, p.Exhaust("a", futureReset))
	close(releaseRefresh)

	got := awaitLeaseResult(t, done, "expired-cooldown exhausted")
	require.NoError(t, got.err)
	got.release()
	assert.Equal(t, "a", got.acct.ID)
	assert.Equal(t, auth.SubscriptionAccountStateExhausted, got.acct.State)
	assert.Equal(t, futureReset, got.acct.CooldownTil)
	assert.Equal(t, "fresh-token", got.acct.AccessToken)
	assertNotLeased(t, p, "a")

	followUp, rel, err := p.Lease(extraCtx, ProviderClaude, "", nil)
	require.NoError(t, err)
	rel()
	assert.Equal(t, auth.SubscriptionAccountStateExhausted, followUp.State)
}
