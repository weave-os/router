package subscriptions_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/observability"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/subscriptions"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var testOwner = auth.SubscriptionOwner{SubscriberID: "subscriber-1", APIKeyID: "key-1"}

func TestExhaustedLeaseRequiresVerifiedEnterpriseOverage(t *testing.T) {
	now := time.Now()
	lease := subscriptions.Lease{State: auth.SubscriptionAccountStateExhausted, CooldownUntil: now.Add(time.Hour)}
	for _, plan := range []providers.SubscriptionPlan{providers.SubscriptionPlanPro, providers.SubscriptionPlanMax, providers.SubscriptionPlanTeam, providers.SubscriptionPlanEnterprise, providers.SubscriptionPlanUnknown} {
		require.False(t, lease.AllowsPlanAttempt(plan, false, now))
		require.Equal(t, plan == providers.SubscriptionPlanEnterprise, lease.AllowsPlanAttempt(plan, true, now))
		require.True(t, lease.AllowsPlanAttempt(plan, false, now.Add(2*time.Hour)), "an expired cooldown is routable for every plan")
	}
}

type runtimeStore struct {
	clock                func() time.Time
	refreshedAt          map[string]time.Time
	mu                   sync.Mutex
	accounts             []*auth.SubscriptionAccount
	refreshTokens        map[string][]byte
	accessTokens         map[string][]byte
	accessExpiry         map[string]time.Time
	tokenRefreshVersions map[string]int64
	leaseIDs             map[string]string
	leaseUntil           map[string]time.Time
	rotatedTokens        map[string][]byte
	enabledUpdates       map[string]bool
	cooldowns            map[string]time.Time
	healthStates         map[string]auth.SubscriptionAccountState
	persistFailures      int
	persistCalls         int
	stateErr             error
	extendErr            error
	extendCount          atomic.Int32
	rejections           map[string]auth.SubscriptionCredentialRejection
	rejectionReasons     map[string]string
	credentialKinds      map[string]auth.SubscriptionCredentialKind
	credentialExpiry     map[string]time.Time
}

// ListSubscriptionCandidates mirrors the candidate SQL: every subscriber-assigned
// account is admitted in enrollment order and tiered against the requester
// for attribution only.
func (s *runtimeStore) ListSubscriptionCandidates(_ context.Context, owner auth.SubscriptionOwner) ([]*auth.SubscriptionAccount, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if owner.SubscriberID == "" {
		return nil, nil
	}
	candidates := make([]*auth.SubscriptionAccount, 0, len(s.accounts))
	for _, account := range s.accounts {
		if account.SubscriberID == "" {
			continue
		}
		copied := *account
		copied.TokenRefreshVersion = s.tokenRefreshVersions[account.ID]
		_, hasAccessToken := s.accessTokens[account.ID]
		copied.AccessTokenMissing = !hasAccessToken
		copied.Tier = auth.SubscriptionTierShared
		if account.SubscriberID == owner.SubscriberID {
			copied.Tier = auth.SubscriptionTierPersonal
		}
		candidates = append(candidates, &copied)
	}
	return candidates, nil
}

// ListSubscriptionAccounts mirrors the storage ownership predicate: a
// subscriber-owned row answers to its subscriber, a legacy row only to the key
// that enrolled it.
func (s *runtimeStore) ListSubscriptionAccounts(_ context.Context, owner auth.SubscriptionOwner) ([]*auth.SubscriptionAccount, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	accounts := make([]*auth.SubscriptionAccount, 0, len(s.accounts))
	for _, account := range s.accounts {
		owned := account.SubscriberID != "" && account.SubscriberID == owner.SubscriberID
		legacy := account.SubscriberID == "" && account.EnrolledByAPIKeyID == owner.APIKeyID
		if !owned && !legacy {
			continue
		}
		copied := *account
		accounts = append(accounts, &copied)
	}
	return accounts, nil
}

func (s *runtimeStore) SubscriptionRefreshToken(_ context.Context, _ auth.SubscriptionOwner, accountID string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]byte(nil), s.refreshTokens[accountID]...), nil
}

func (s *runtimeStore) UpdateSubscriptionRefreshToken(_ context.Context, _ auth.SubscriptionOwner, accountID string, token []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rotatedTokens[accountID] = append([]byte(nil), token...)
	return nil
}

func (s *runtimeStore) TryAcquireSubscriptionRefreshLease(ctx context.Context, _ auth.SubscriptionOwner, accountID, leaseID string, ttl time.Duration) (auth.RefreshLeaseAcquisition, error) {
	return s.acquireRefreshLease(ctx, accountID, leaseID, ttl, false)
}

func (s *runtimeStore) TryAcquireSubscriptionMaintenanceRefreshLease(ctx context.Context, _ auth.SubscriptionOwner, accountID, leaseID string, ttl time.Duration) (auth.RefreshLeaseAcquisition, error) {
	return s.acquireRefreshLease(ctx, accountID, leaseID, ttl, true)
}

func (s *runtimeStore) acquireRefreshLease(ctx context.Context, accountID, leaseID string, leaseTTL time.Duration, maintenance bool) (auth.RefreshLeaseAcquisition, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	for _, account := range s.accounts {
		allowOverage := maintenance && account.State == auth.SubscriptionAccountStateExhausted || requestcontext.SubscriptionExtraUsageFrom(ctx) && account.Provider == auth.SubscriptionProviderClaude && account.State == auth.SubscriptionAccountStateExhausted
		if account.ID == accountID && (!account.Enabled || (!allowOverage && account.CooldownUntil != nil && account.CooldownUntil.After(now))) {
			return auth.RefreshLeaseAcquisition{}, nil
		}
	}
	if current := s.leaseUntil[accountID]; current.After(now) {
		return auth.RefreshLeaseAcquisition{}, nil
	}
	_, tookOver := s.leaseIDs[accountID]
	s.leaseIDs[accountID] = leaseID
	s.leaseUntil[accountID] = now.Add(leaseTTL)
	return auth.RefreshLeaseAcquisition{Acquired: true, TookOver: tookOver}, nil
}

func (s *runtimeStore) ExtendSubscriptionRefreshLease(_ context.Context, _ auth.SubscriptionOwner, accountID, leaseID string, leaseTTL time.Duration) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.extendCount.Add(1)
	if s.extendErr != nil {
		return false, s.extendErr
	}
	for _, account := range s.accounts {
		if account.ID == accountID && !account.Enabled {
			return false, nil
		}
	}
	if s.leaseIDs[accountID] != leaseID {
		return false, nil
	}
	s.leaseUntil[accountID] = time.Now().Add(leaseTTL)
	return true, nil
}

func (s *runtimeStore) ReleaseSubscriptionRefreshLease(ctx context.Context, _ auth.SubscriptionOwner, accountID, leaseID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.leaseIDs[accountID] == leaseID {
		delete(s.leaseIDs, accountID)
		delete(s.leaseUntil, accountID)
	}
	return nil
}

func (s *runtimeStore) LoadSubscriptionCredentials(_ context.Context, _ auth.SubscriptionOwner, accountID string) (auth.SubscriptionCredentials, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	enabled := true
	var cooldownUntil *time.Time
	var providerUserID, externalAccountID string
	var state auth.SubscriptionAccountState
	for _, account := range s.accounts {
		if account.ID == accountID {
			providerUserID, externalAccountID = account.ProviderUserID, account.ExternalAccountID
			state = account.State
			enabled = account.Enabled
			cooldownUntil = account.CooldownUntil
			break
		}
	}
	credentials := auth.SubscriptionCredentials{
		ExternalAccountID:   externalAccountID,
		ProviderUserID:      providerUserID,
		RefreshToken:        append([]byte(nil), s.refreshTokens[accountID]...),
		AccessToken:         append([]byte(nil), s.accessTokens[accountID]...),
		TokenRefreshVersion: s.tokenRefreshVersions[accountID],
		TokenRefreshLeaseID: s.leaseIDs[accountID],
		Enabled:             enabled,
		State:               state,
		CooldownUntil:       cooldownUntil,
	}
	if refreshed := s.refreshedAt[accountID]; !refreshed.IsZero() {
		credentials.TokenRefreshedAt = &refreshed
	}
	if expiry := s.accessExpiry[accountID]; !expiry.IsZero() {
		value := expiry
		credentials.AccessTokenExpiresAt = &value
	}
	credentials.CredentialKind = s.credentialKinds[accountID]
	if expiry := s.credentialExpiry[accountID]; !expiry.IsZero() {
		credentials.CredentialExpiresAt = &expiry
	}
	return credentials, nil
}

func (s *runtimeStore) PersistSubscriptionTokens(ctx context.Context, _ auth.SubscriptionOwner, accountID, leaseID string, expectedVersion int64, refreshToken, accessToken []byte, expiresAt time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	s.persistCalls++
	if s.persistFailures > 0 {
		s.persistFailures--
		return errors.New("synthetic token storage unavailable")
	}

	for _, account := range s.accounts {
		if account.ID == accountID && !account.Enabled {
			return auth.ErrSubscriptionRefreshConflict
		}
	}
	if s.leaseIDs[accountID] != leaseID || s.tokenRefreshVersions[accountID] != expectedVersion {
		return auth.ErrSubscriptionRefreshConflict
	}
	s.refreshTokens[accountID] = append([]byte(nil), refreshToken...)
	s.accessTokens[accountID] = append([]byte(nil), accessToken...)
	s.accessExpiry[accountID] = expiresAt
	if s.clock != nil {
		s.refreshedAt[accountID] = s.clock()
	} else {
		s.refreshedAt[accountID] = time.Now()
	}
	s.tokenRefreshVersions[accountID]++
	delete(s.leaseIDs, accountID)
	delete(s.leaseUntil, accountID)
	s.rotatedTokens[accountID] = append([]byte(nil), refreshToken...)
	delete(s.rejectionReasons, accountID)
	return nil
}

func (s *runtimeStore) UpdateSubscriptionAccountState(_ context.Context, _ auth.SubscriptionOwner, accountID string, enabled bool, _ *time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.enabledUpdates[accountID] = enabled
	return s.stateErr
}

func (s *runtimeStore) UpdateSubscriptionAccountCooldown(_ context.Context, _ auth.SubscriptionOwner, accountID string, cooldownUntil time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cooldowns[accountID] = cooldownUntil
	return s.stateErr
}

func (s *runtimeStore) UpdateSubscriptionAccountHealth(_ context.Context, _ auth.SubscriptionOwner, accountID string, state auth.SubscriptionAccountState, enabled bool, cooldownUntil *time.Time) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stateErr != nil {
		return false, s.stateErr
	}
	disconnected := false
	for _, account := range s.accounts {
		if account.ID != accountID {
			continue
		}
		disconnected = state == auth.SubscriptionAccountStateReconnectRequired && account.State != state
		account.Enabled = account.Enabled && enabled
		// Mirror SQL: activation preserves an unexpired cooldown.
		if state == auth.SubscriptionAccountStateActive && account.CooldownUntil != nil && account.CooldownUntil.After(time.Now()) {
			state = account.State
			cooldownUntil = account.CooldownUntil
		}
		account.State = state
		account.CooldownUntil = cooldownUntil
	}
	s.healthStates[accountID] = state
	s.enabledUpdates[accountID] = enabled
	if cooldownUntil != nil {
		s.cooldowns[accountID] = *cooldownUntil
	}
	return disconnected, nil
}

func (s *runtimeStore) ReactivateSubscriptionAccountQuota(_ context.Context, _ auth.SubscriptionOwner, accountID string, probedCooldown time.Time) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stateErr != nil {
		return false, s.stateErr
	}
	for _, account := range s.accounts {
		if account.ID == accountID && account.Enabled && account.State == auth.SubscriptionAccountStateExhausted &&
			account.CooldownUntil != nil && account.CooldownUntil.Equal(probedCooldown) {
			account.State = auth.SubscriptionAccountStateActive
			account.CooldownUntil = nil
			s.healthStates[accountID] = account.State
			return true, nil
		}
	}
	return false, nil
}

type runtimeRefreshFunc func(context.Context, subscriptions.Provider, string) (subscriptions.RefreshedToken, error)

func (f runtimeRefreshFunc) Refresh(ctx context.Context, provider subscriptions.Provider, token string) (subscriptions.RefreshedToken, error) {
	return f(ctx, provider, token)
}

func newRuntimeStore(accounts ...*auth.SubscriptionAccount) *runtimeStore {
	return &runtimeStore{
		accounts: accounts, refreshedAt: make(map[string]time.Time), refreshTokens: make(map[string][]byte),
		accessTokens: make(map[string][]byte), accessExpiry: make(map[string]time.Time),
		tokenRefreshVersions: make(map[string]int64), leaseIDs: make(map[string]string), leaseUntil: make(map[string]time.Time),
		rotatedTokens: make(map[string][]byte), enabledUpdates: make(map[string]bool), cooldowns: make(map[string]time.Time),
		healthStates: make(map[string]auth.SubscriptionAccountState),
	}
}

func TestRuntimeClaudeOverageCanLeasePersistedExhaustion(t *testing.T) {
	for _, test := range []struct {
		name       string
		state      auth.SubscriptionAccountState
		provider   auth.SubscriptionProvider
		extraUsage bool
		allowed    bool
	}{
		{name: "included quota only", state: auth.SubscriptionAccountStateExhausted, provider: auth.SubscriptionProviderClaude},
		{name: "Enterprise overage", state: auth.SubscriptionAccountStateExhausted, provider: auth.SubscriptionProviderClaude, extraUsage: true, allowed: true},
		{name: "real cooldown stays blocked", state: auth.SubscriptionAccountStateCooldown, provider: auth.SubscriptionProviderClaude, extraUsage: true},
		{name: "revoked credentials stay blocked", state: auth.SubscriptionAccountStateReconnectRequired, provider: auth.SubscriptionProviderClaude, extraUsage: true},
		{name: "Codex exhaustion stays blocked", state: auth.SubscriptionAccountStateExhausted, provider: auth.SubscriptionProviderCodex, extraUsage: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			resetAt := time.Now().Add(time.Hour)
			store := newRuntimeStore(&auth.SubscriptionAccount{ID: "account-1", SubscriberID: "subscriber-1", EnrolledByAPIKeyID: "key-1", Provider: test.provider, State: test.state, Enabled: true, CooldownUntil: &resetAt})
			store.refreshTokens["account-1"] = []byte("synthetic-refresh-token")
			runtime := subscriptions.NewRuntime(store, runtimeRefreshFunc(func(context.Context, subscriptions.Provider, string) (subscriptions.RefreshedToken, error) {
				return subscriptions.RefreshedToken{AccessToken: "synthetic-overage-token", RefreshToken: "synthetic-refresh-token", ExpiresAt: time.Now().Add(time.Hour)}, nil
			}), nil)
			ctx := context.Background()
			if test.extraUsage {
				ctx = requestcontext.WithSubscriptionExtraUsage(ctx)
			}
			lease, _, err := runtime.Lease(ctx, testOwner, subscriptions.Provider(test.provider), "")
			if test.allowed {
				require.NoError(t, err)
				require.Equal(t, "synthetic-overage-token", lease.AccessToken)
				lease.Release()
			} else {
				require.ErrorIs(t, err, subscriptions.ErrNoAvailableAccount)
			}
		})
	}
}

func TestRuntimeCooldownDoesNotWriteEnabledState(t *testing.T) {
	store := newRuntimeStore(&auth.SubscriptionAccount{
		ID: "account-1", SubscriberID: "subscriber-1", EnrolledByAPIKeyID: "key-1", Provider: auth.SubscriptionProviderClaude, Enabled: true,
	})
	store.refreshTokens["account-1"] = []byte("refresh-secret")
	runtime := subscriptions.NewRuntime(store, runtimeRefreshFunc(func(context.Context, subscriptions.Provider, string) (subscriptions.RefreshedToken, error) {
		return subscriptions.RefreshedToken{AccessToken: "access", RefreshToken: "refresh-secret", ExpiresAt: time.Now().Add(time.Hour)}, nil
	}), nil)
	lease, present, err := runtime.Lease(context.Background(), testOwner, subscriptions.ProviderClaude, "")
	require.NoError(t, err)
	require.True(t, present)
	lease.Release()

	resetAt := time.Now().Add(time.Minute)
	require.NoError(t, runtime.Cooldown(context.Background(), testOwner, subscriptions.ProviderClaude, "account-1", resetAt))
	require.Equal(t, resetAt, store.cooldowns["account-1"])
	require.Empty(t, store.enabledUpdates)
}

func TestRuntimePersistsExhaustedAndReconnectHealth(t *testing.T) {
	store := newRuntimeStore(&auth.SubscriptionAccount{
		ID: "account-1", SubscriberID: "subscriber-1", EnrolledByAPIKeyID: "key-1",
		Provider: auth.SubscriptionProviderClaude, Enabled: true, State: auth.SubscriptionAccountStateUnknown,
	})
	store.refreshTokens["account-1"] = []byte("refresh-secret")
	runtime := subscriptions.NewRuntime(store, runtimeRefreshFunc(func(context.Context, subscriptions.Provider, string) (subscriptions.RefreshedToken, error) {
		return subscriptions.RefreshedToken{AccessToken: "access", RefreshToken: "refresh-secret", ExpiresAt: time.Now().Add(time.Hour)}, nil
	}), nil)
	lease, present, err := runtime.Lease(context.Background(), testOwner, subscriptions.ProviderClaude, "")
	require.NoError(t, err)
	require.True(t, present)
	lease.Release()

	require.NoError(t, runtime.Activate(context.Background(), testOwner, subscriptions.ProviderClaude, "account-1"))
	lease, present, err = runtime.Lease(context.Background(), testOwner, subscriptions.ProviderClaude, "")
	require.NoError(t, err)
	require.True(t, present)
	require.Equal(t, auth.SubscriptionAccountStateActive, lease.State)
	lease.Release()

	resetAt := time.Now().Add(time.Hour)
	require.NoError(t, runtime.Exhaust(context.Background(), testOwner, subscriptions.ProviderClaude, "account-1", resetAt))
	require.Equal(t, auth.SubscriptionAccountStateExhausted, store.healthStates["account-1"])
	require.Equal(t, resetAt, store.cooldowns["account-1"])

	require.NoError(t, runtime.ReconnectRequired(context.Background(), testOwner, subscriptions.ProviderClaude, "account-1"))
	require.Equal(t, auth.SubscriptionAccountStateReconnectRequired, store.healthStates["account-1"])
	require.False(t, store.enabledUpdates["account-1"])
}

func TestRuntimeCoalescesRefreshAndPersistsRotation(t *testing.T) {
	store := newRuntimeStore(&auth.SubscriptionAccount{
		ID: "account-1", SubscriberID: "subscriber-1", EnrolledByAPIKeyID: "key-1", Provider: auth.SubscriptionProviderCodex,
		ExternalAccountID: "chatgpt-1", ProviderUserID: "provider-user-1", Enabled: true,
	})
	store.refreshTokens["account-1"] = []byte("refresh-old")
	var refreshes atomic.Int32
	refresher := runtimeRefreshFunc(func(_ context.Context, provider subscriptions.Provider, token string) (subscriptions.RefreshedToken, error) {
		refreshes.Add(1)
		require.Equal(t, subscriptions.ProviderCodex, provider)
		require.Equal(t, "refresh-old", token)
		time.Sleep(10 * time.Millisecond)
		return subscriptions.RefreshedToken{
			AccessToken: "access", RefreshToken: "refresh-new", AccountID: "chatgpt-1", UserID: "provider-user-1",
			ExpiresAt: time.Now().Add(time.Hour),
		}, nil
	})
	runtime := subscriptions.NewRuntime(store, refresher, nil)

	var wait sync.WaitGroup
	for range 8 {
		wait.Add(1)
		go func() {
			defer wait.Done()
			lease, present, err := runtime.Lease(context.Background(), testOwner, subscriptions.ProviderCodex, "session-1")
			assert.NoError(t, err)
			assert.True(t, present)
			assert.Equal(t, "access", lease.AccessToken)
			assert.Equal(t, "chatgpt-1", lease.ProviderAccount)
			lease.Release()
		}()
	}
	wait.Wait()

	require.Equal(t, int32(1), refreshes.Load())
	require.Equal(t, []byte("refresh-new"), store.rotatedTokens["account-1"])
}

func TestRuntimeCoordinatesRefreshAcrossRuntimes(t *testing.T) {
	store := newRuntimeStore(&auth.SubscriptionAccount{
		ID: "account-1", SubscriberID: "subscriber-1", EnrolledByAPIKeyID: "key-1", Provider: auth.SubscriptionProviderClaude, Enabled: true,
	})
	store.refreshTokens["account-1"] = []byte("refresh-old")
	refreshStarted := make(chan struct{})
	allowRefresh := make(chan struct{})
	var refreshes atomic.Int32
	refresher := runtimeRefreshFunc(func(ctx context.Context, provider subscriptions.Provider, token string) (subscriptions.RefreshedToken, error) {
		refreshes.Add(1)
		require.Equal(t, subscriptions.ProviderClaude, provider)
		require.Equal(t, "refresh-old", token)
		select {
		case refreshStarted <- struct{}{}:
		case <-ctx.Done():
			return subscriptions.RefreshedToken{}, ctx.Err()
		}
		select {
		case <-allowRefresh:
			return subscriptions.RefreshedToken{AccessToken: "access-shared", RefreshToken: "refresh-new", ExpiresAt: time.Now().Add(time.Hour)}, nil
		case <-ctx.Done():
			return subscriptions.RefreshedToken{}, ctx.Err()
		}
	})
	runtimeA := subscriptions.NewRuntime(store, refresher, nil)
	runtimeB := subscriptions.NewRuntime(store, refresher, nil)
	type leaseResult struct {
		lease   subscriptions.Lease
		present bool
		err     error
	}
	leaseResults := make(chan leaseResult, 2)
	go func() {
		lease, present, err := runtimeA.Lease(context.Background(), testOwner, subscriptions.ProviderClaude, "session-a")
		leaseResults <- leaseResult{lease: lease, present: present, err: err}
	}()
	go func() {
		lease, present, err := runtimeB.Lease(context.Background(), testOwner, subscriptions.ProviderClaude, "session-b")
		leaseResults <- leaseResult{lease: lease, present: present, err: err}
	}()
	<-refreshStarted
	require.Eventually(t, func() bool { return refreshes.Load() == 1 }, time.Second, time.Millisecond)
	close(allowRefresh)
	first, second := <-leaseResults, <-leaseResults
	require.NoError(t, first.err)
	require.NoError(t, second.err)
	require.True(t, first.present)
	require.True(t, second.present)
	require.Equal(t, "access-shared", first.lease.AccessToken)
	require.Equal(t, "access-shared", second.lease.AccessToken)
	first.lease.Release()
	second.lease.Release()
	require.Equal(t, int32(1), refreshes.Load())
	require.Equal(t, []byte("refresh-new"), store.refreshTokens["account-1"])
}

func TestRuntimeAdoptsAccessTokenWhileAnotherRuntimeRefreshes(t *testing.T) {
	store := newRuntimeStore(&auth.SubscriptionAccount{
		ID: "account-1", SubscriberID: "subscriber-1", EnrolledByAPIKeyID: "key-1", Provider: auth.SubscriptionProviderClaude, Enabled: true,
	})
	store.refreshTokens["account-1"] = []byte("refresh-current")
	store.accessTokens["account-1"] = []byte("access-winner")
	store.accessExpiry["account-1"] = time.Now().Add(time.Hour)
	leaseID := "00000000-0000-0000-0000-000000000001"
	acquisition, err := store.TryAcquireSubscriptionRefreshLease(context.Background(), testOwner, "account-1", leaseID, time.Minute)
	require.NoError(t, err)
	require.True(t, acquisition.Acquired)
	var refreshes atomic.Int32
	runtime := subscriptions.NewRuntime(store, runtimeRefreshFunc(func(context.Context, subscriptions.Provider, string) (subscriptions.RefreshedToken, error) {
		refreshes.Add(1)
		return subscriptions.RefreshedToken{}, errors.New("refresh should not be called")
	}), nil)

	lease, present, err := runtime.Lease(context.Background(), testOwner, subscriptions.ProviderClaude, "session-1")
	require.NoError(t, err)
	require.True(t, present)
	require.Equal(t, "access-winner", lease.AccessToken)
	require.Equal(t, int32(0), refreshes.Load())
	lease.Release()
}

func TestRuntimeTakesOverExpiredRefreshLease(t *testing.T) {
	store := newRuntimeStore(&auth.SubscriptionAccount{
		ID: "account-1", SubscriberID: "subscriber-1", EnrolledByAPIKeyID: "key-1", Provider: auth.SubscriptionProviderClaude, Enabled: true,
	})
	store.refreshTokens["account-1"] = []byte("refresh-old")
	store.leaseIDs["account-1"] = "expired-holder"
	store.leaseUntil["account-1"] = time.Now().Add(-time.Second)
	seedSustainedRejections(store)
	var refreshes atomic.Int32
	runtime := subscriptions.NewRuntime(store, runtimeRefreshFunc(func(context.Context, subscriptions.Provider, string) (subscriptions.RefreshedToken, error) {
		refreshes.Add(1)
		return subscriptions.RefreshedToken{AccessToken: "access-recovered", RefreshToken: "refresh-new", ExpiresAt: time.Now().Add(time.Hour)}, nil
	}), nil)

	lease, present, err := runtime.Lease(context.Background(), testOwner, subscriptions.ProviderClaude, "session-1")
	require.NoError(t, err)
	require.True(t, present)
	require.Equal(t, "access-recovered", lease.AccessToken)
	require.Equal(t, int32(1), refreshes.Load())
	lease.Release()
}

func TestRuntimeDoesNotDisableAfterStaleTerminalRefresh(t *testing.T) {
	store := newRuntimeStore(&auth.SubscriptionAccount{
		ID: "account-1", SubscriberID: "subscriber-1", EnrolledByAPIKeyID: "key-1", Provider: auth.SubscriptionProviderClaude, Enabled: true,
	})
	store.refreshTokens["account-1"] = []byte("refresh-old")
	runtime := subscriptions.NewRuntime(store, runtimeRefreshFunc(func(context.Context, subscriptions.Provider, string) (subscriptions.RefreshedToken, error) {
		store.mu.Lock()
		store.refreshTokens["account-1"] = []byte("refresh-new")
		store.accessTokens["account-1"] = []byte("access-winner")
		store.accessExpiry["account-1"] = time.Now().Add(time.Hour)
		store.tokenRefreshVersions["account-1"]++
		store.leaseIDs["account-1"] = "winner"
		store.leaseUntil["account-1"] = time.Now().Add(time.Minute)
		store.mu.Unlock()
		return subscriptions.RefreshedToken{}, &subscriptions.OAuthRefreshError{Provider: subscriptions.ProviderClaude, Status: 401}
	}), nil)

	lease, present, err := runtime.Lease(context.Background(), testOwner, subscriptions.ProviderClaude, "session-1")
	require.NoError(t, err)
	require.True(t, present)
	require.Equal(t, "access-winner", lease.AccessToken)
	require.Equal(t, "winner", store.leaseIDs["account-1"])
	require.Empty(t, store.enabledUpdates)
	lease.Release()
}

func TestRuntimeDisablesAccountAfterSustainedRefreshRejections(t *testing.T) {
	store := newRuntimeStore(&auth.SubscriptionAccount{
		ID: "account-1", SubscriberID: "subscriber-1", EnrolledByAPIKeyID: "key-1", Provider: auth.SubscriptionProviderClaude,
		ExternalAccountID: "claude-1", Enabled: true,
	})
	store.refreshTokens["account-1"] = []byte("rejected")
	seedSustainedRejections(store)
	refresher := runtimeRefreshFunc(func(context.Context, subscriptions.Provider, string) (subscriptions.RefreshedToken, error) {
		return subscriptions.RefreshedToken{}, &subscriptions.OAuthRefreshError{Provider: subscriptions.ProviderClaude, Status: 401}
	})
	runtime := subscriptions.NewRuntime(store, refresher, nil)

	_, present, err := runtime.Lease(context.Background(), testOwner, subscriptions.ProviderClaude, "")
	require.ErrorIs(t, err, subscriptions.ErrNoAvailableAccount)
	require.True(t, present)
	require.Contains(t, store.enabledUpdates, "account-1")
	require.False(t, store.enabledUpdates["account-1"])
}

func TestRuntimeDoesNotCooldownCanceledRefresh(t *testing.T) {
	store := newRuntimeStore(&auth.SubscriptionAccount{
		ID: "account-1", SubscriberID: "subscriber-1", EnrolledByAPIKeyID: "key-1", Provider: auth.SubscriptionProviderClaude, Enabled: true,
	})
	store.refreshTokens["account-1"] = []byte("refresh-secret")
	runtime := subscriptions.NewRuntime(store, runtimeRefreshFunc(func(context.Context, subscriptions.Provider, string) (subscriptions.RefreshedToken, error) {
		return subscriptions.RefreshedToken{}, context.Canceled
	}), nil)

	_, present, err := runtime.Lease(context.Background(), testOwner, subscriptions.ProviderClaude, "")
	require.ErrorIs(t, err, context.Canceled)
	require.True(t, present)
	require.Empty(t, store.enabledUpdates)
}

func TestRuntimePreservesTerminalClassificationWhenStatePersistenceFails(t *testing.T) {
	store := newRuntimeStore(&auth.SubscriptionAccount{
		ID: "account-1", SubscriberID: "subscriber-1", EnrolledByAPIKeyID: "key-1", Provider: auth.SubscriptionProviderClaude, Enabled: true,
	})
	store.refreshTokens["account-1"] = []byte("refresh-secret")
	seedSustainedRejections(store)
	store.stateErr = errors.New("database unavailable")
	runtime := subscriptions.NewRuntime(store, runtimeRefreshFunc(func(context.Context, subscriptions.Provider, string) (subscriptions.RefreshedToken, error) {
		return subscriptions.RefreshedToken{}, &subscriptions.OAuthRefreshError{Provider: subscriptions.ProviderClaude, Status: 401}
	}), nil)

	_, present, err := runtime.Lease(context.Background(), testOwner, subscriptions.ProviderClaude, "")
	require.ErrorIs(t, err, subscriptions.ErrNoAvailableAccount)
	require.True(t, present)
	require.Contains(t, store.enabledUpdates, "account-1")
	require.False(t, store.enabledUpdates["account-1"])
}

func (s *runtimeStore) DisableSubscriptionAccountIfRefreshHolder(_ context.Context, _ auth.SubscriptionOwner, accountID, leaseID string, expectedVersion int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.leaseIDs[accountID] != leaseID || s.tokenRefreshVersions[accountID] != expectedVersion {
		return auth.ErrSubscriptionRefreshConflict
	}
	s.enabledUpdates[accountID] = false
	if s.stateErr != nil {
		return s.stateErr
	}
	s.healthStates[accountID] = auth.SubscriptionAccountStateReconnectRequired
	for _, account := range s.accounts {
		if account.ID == accountID {
			account.Enabled = false
			account.State = auth.SubscriptionAccountStateReconnectRequired
			account.CooldownUntil = nil
		}
	}
	delete(s.leaseIDs, accountID)
	delete(s.leaseUntil, accountID)
	return nil
}

func (s *runtimeStore) CooldownSubscriptionAccountIfRefreshHolder(_ context.Context, _ auth.SubscriptionOwner, accountID, leaseID string, expectedVersion int64, cooldownUntil time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.leaseIDs[accountID] != leaseID || s.tokenRefreshVersions[accountID] != expectedVersion {
		return auth.ErrSubscriptionRefreshConflict
	}
	s.cooldowns[accountID] = cooldownUntil
	if s.stateErr != nil {
		return s.stateErr
	}
	for _, account := range s.accounts {
		if account.ID == accountID {
			account.CooldownUntil = &cooldownUntil
		}
	}
	delete(s.leaseIDs, accountID)
	delete(s.leaseUntil, accountID)
	return nil
}

type refreshFailureRaceStore struct {
	*runtimeStore
	beforeFailure func()
}

func (s *refreshFailureRaceStore) DisableSubscriptionAccountIfRefreshHolder(ctx context.Context, owner auth.SubscriptionOwner, accountID, leaseID string, expectedVersion int64) error {
	s.beforeFailure()
	return s.runtimeStore.DisableSubscriptionAccountIfRefreshHolder(ctx, owner, accountID, leaseID, expectedVersion)
}

func (s *refreshFailureRaceStore) CooldownSubscriptionAccountIfRefreshHolder(ctx context.Context, owner auth.SubscriptionOwner, accountID, leaseID string, expectedVersion int64, cooldownUntil time.Time) error {
	s.beforeFailure()
	return s.runtimeStore.CooldownSubscriptionAccountIfRefreshHolder(ctx, owner, accountID, leaseID, expectedVersion, cooldownUntil)
}

func TestRuntimeFencesFailureAfterCredentialReload(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusServiceUnavailable} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			store := &refreshFailureRaceStore{runtimeStore: newRuntimeStore(&auth.SubscriptionAccount{
				ID: "account-1", SubscriberID: "subscriber-1", EnrolledByAPIKeyID: "key-1", Provider: auth.SubscriptionProviderClaude, Enabled: true,
			})}
			store.refreshTokens["account-1"] = []byte("refresh-old")
			store.beforeFailure = func() {
				store.mu.Lock()
				store.leaseIDs["account-1"] = "winner"
				store.leaseUntil["account-1"] = time.Now().Add(time.Minute)
				store.mu.Unlock()
				require.NoError(t, store.PersistSubscriptionTokens(context.Background(), testOwner, "account-1", "winner", 0,
					[]byte("refresh-new"), []byte("access-winner"), time.Now().Add(time.Hour)))
			}
			runtime := subscriptions.NewRuntime(store, runtimeRefreshFunc(func(context.Context, subscriptions.Provider, string) (subscriptions.RefreshedToken, error) {
				return subscriptions.RefreshedToken{}, &subscriptions.OAuthRefreshError{Provider: subscriptions.ProviderClaude, Status: status}
			}), nil)
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			lease, present, err := runtime.Lease(ctx, testOwner, subscriptions.ProviderClaude, "")
			require.NoError(t, err)
			require.True(t, present)
			require.Equal(t, "access-winner", lease.AccessToken)
			require.Empty(t, store.enabledUpdates)
			require.Empty(t, store.cooldowns)
			lease.Release()
		})
	}
}

func TestRuntimeReleasesCanceledRefreshLease(t *testing.T) {
	for _, requestErr := range []error{context.Canceled, context.DeadlineExceeded} {
		t.Run(requestErr.Error(), func(t *testing.T) {
			store := newRuntimeStore(&auth.SubscriptionAccount{
				ID: "account-1", SubscriberID: "subscriber-1", EnrolledByAPIKeyID: "key-1", Provider: auth.SubscriptionProviderClaude, Enabled: true,
			})
			store.refreshTokens["account-1"] = []byte("refresh-current")
			ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
			defer cancel()
			runtime := subscriptions.NewRuntime(store, runtimeRefreshFunc(func(context.Context, subscriptions.Provider, string) (subscriptions.RefreshedToken, error) {
				if errors.Is(requestErr, context.Canceled) {
					cancel()
				}
				<-ctx.Done()
				return subscriptions.RefreshedToken{}, ctx.Err()
			}), nil)
			_, present, err := runtime.Lease(ctx, testOwner, subscriptions.ProviderClaude, "")
			require.ErrorIs(t, err, requestErr)
			require.True(t, present)
			// The detached refresh releases its lease after the caller returns.
			require.Eventually(t, func() bool {
				store.mu.Lock()
				defer store.mu.Unlock()
				return len(store.leaseIDs) == 0 && len(store.leaseUntil) == 0
			}, time.Second, time.Millisecond)
			store.mu.Lock()
			require.Empty(t, store.enabledUpdates)
			require.Empty(t, store.cooldowns)
			store.mu.Unlock()
			acquisition, err := store.TryAcquireSubscriptionRefreshLease(context.Background(), testOwner, "account-1", "next-holder", time.Minute)
			require.NoError(t, err)
			require.True(t, acquisition.Acquired)
		})
	}
}

func TestRuntimeReleasesOwnedLeaseWhenAdoptingNewCredentials(t *testing.T) {
	store := newRuntimeStore(&auth.SubscriptionAccount{
		ID: "account-1", SubscriberID: "subscriber-1", EnrolledByAPIKeyID: "key-1", Provider: auth.SubscriptionProviderClaude, Enabled: true,
	})
	store.refreshTokens["account-1"] = []byte("refresh-old")
	runtime := subscriptions.NewRuntime(store, runtimeRefreshFunc(func(context.Context, subscriptions.Provider, string) (subscriptions.RefreshedToken, error) {
		store.mu.Lock()
		defer store.mu.Unlock()
		store.tokenRefreshVersions["account-1"]++
		store.refreshTokens["account-1"] = []byte("refresh-new")
		store.accessTokens["account-1"] = []byte("access-new")
		store.accessExpiry["account-1"] = time.Now().Add(time.Hour)
		return subscriptions.RefreshedToken{}, &subscriptions.OAuthRefreshError{Provider: subscriptions.ProviderClaude, Status: http.StatusUnauthorized}
	}), nil)
	lease, present, err := runtime.Lease(context.Background(), testOwner, subscriptions.ProviderClaude, "")
	require.NoError(t, err)
	require.True(t, present)
	require.Equal(t, "access-new", lease.AccessToken)
	require.Empty(t, store.leaseIDs)
	require.Empty(t, store.leaseUntil)
	require.Empty(t, store.enabledUpdates)
	lease.Release()
}

type refreshReleaseStore struct {
	*runtimeStore
	releasedLeaseIDs chan string
}

func (s *refreshReleaseStore) ReleaseSubscriptionRefreshLease(ctx context.Context, owner auth.SubscriptionOwner, accountID, leaseID string) error {
	if err := s.runtimeStore.ReleaseSubscriptionRefreshLease(ctx, owner, accountID, leaseID); err != nil {
		return err
	}
	s.releasedLeaseIDs <- leaseID
	return nil
}

func TestRuntimeStaleTerminalFailureBeforeWinnerPersists(t *testing.T) {
	store := &refreshReleaseStore{
		runtimeStore: newRuntimeStore(&auth.SubscriptionAccount{
			ID: "account-1", SubscriberID: "subscriber-1", EnrolledByAPIKeyID: "key-1", Provider: auth.SubscriptionProviderClaude, Enabled: true,
		}),
		releasedLeaseIDs: make(chan string, 10),
	}
	store.refreshTokens["account-1"] = []byte("refresh-old")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	startedA, startedB := make(chan struct{}), make(chan struct{})
	finishA, finishB := make(chan struct{}), make(chan struct{})
	runtimeA := subscriptions.NewRuntime(store, runtimeRefreshFunc(func(ctx context.Context, _ subscriptions.Provider, _ string) (subscriptions.RefreshedToken, error) {
		close(startedA)
		select {
		case <-finishA:
			return subscriptions.RefreshedToken{}, &subscriptions.OAuthRefreshError{Provider: subscriptions.ProviderClaude, Status: http.StatusUnauthorized}
		case <-ctx.Done():
			return subscriptions.RefreshedToken{}, ctx.Err()
		}
	}), nil)
	runtimeB := subscriptions.NewRuntime(store, runtimeRefreshFunc(func(ctx context.Context, _ subscriptions.Provider, _ string) (subscriptions.RefreshedToken, error) {
		close(startedB)
		select {
		case <-finishB:
			return subscriptions.RefreshedToken{AccessToken: "access-winner", RefreshToken: "refresh-new", ExpiresAt: time.Now().Add(time.Hour)}, nil
		case <-ctx.Done():
			return subscriptions.RefreshedToken{}, ctx.Err()
		}
	}), nil)
	type leaseResult struct {
		lease subscriptions.Lease
		err   error
	}
	leaseResults := make(chan leaseResult, 2)
	go func() {
		lease, _, err := runtimeA.Lease(ctx, testOwner, subscriptions.ProviderClaude, "session-a")
		leaseResults <- leaseResult{lease: lease, err: err}
	}()
	select {
	case <-startedA:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	store.mu.Lock()
	loserID := store.leaseIDs["account-1"]
	store.leaseUntil["account-1"] = time.Now().Add(-time.Second)
	store.mu.Unlock()
	go func() {
		lease, _, err := runtimeB.Lease(ctx, testOwner, subscriptions.ProviderClaude, "session-b")
		leaseResults <- leaseResult{lease: lease, err: err}
	}()
	select {
	case <-startedB:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	close(finishA)
	select {
	case leaseID := <-store.releasedLeaseIDs:
		require.Equal(t, loserID, leaseID)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	store.mu.Lock()
	disabled := len(store.enabledUpdates) > 0
	winnerLeaseID := store.leaseIDs["account-1"]
	store.mu.Unlock()
	require.False(t, disabled)
	require.NotEmpty(t, winnerLeaseID)
	require.NotEqual(t, loserID, winnerLeaseID)
	close(finishB)
	for range 2 {
		select {
		case completedLease := <-leaseResults:
			require.NoError(t, completedLease.err)
			require.Equal(t, "access-winner", completedLease.lease.AccessToken)
			completedLease.lease.Release()
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	require.Equal(t, []byte("refresh-new"), store.refreshTokens["account-1"])
	require.True(t, store.accounts[0].Enabled)
	require.Empty(t, store.leaseIDs)
}

func TestRuntimeCurrentRefreshFailureSetsCooldownAndReleases(t *testing.T) {
	store := newRuntimeStore(&auth.SubscriptionAccount{
		ID: "account-1", SubscriberID: "subscriber-1", EnrolledByAPIKeyID: "key-1", Provider: auth.SubscriptionProviderClaude, Enabled: true,
	})
	store.refreshTokens["account-1"] = []byte("refresh-current")
	now := time.Now()
	runtime := subscriptions.NewRuntime(store, runtimeRefreshFunc(func(context.Context, subscriptions.Provider, string) (subscriptions.RefreshedToken, error) {
		return subscriptions.RefreshedToken{}, &subscriptions.OAuthRefreshError{Provider: subscriptions.ProviderClaude, Status: http.StatusServiceUnavailable}
	}), func() time.Time { return now })
	_, present, err := runtime.Lease(context.Background(), testOwner, subscriptions.ProviderClaude, "")
	require.ErrorIs(t, err, subscriptions.ErrNoAvailableAccount)
	require.True(t, present)
	require.Equal(t, now.Add(time.Minute), store.cooldowns["account-1"])
	require.True(t, store.accounts[0].Enabled)
	require.Empty(t, store.leaseIDs)
}

// Amin's PR 1353 case: a provider call that outlives one lease window must not
// let a peer take over and double-spend the refresh token.
func TestRuntimeHeartbeatKeepsLeaseDuringSlowRefresh(t *testing.T) {
	store := newRuntimeStore(&auth.SubscriptionAccount{
		ID: "account-1", SubscriberID: "subscriber-1", EnrolledByAPIKeyID: "key-1", Provider: auth.SubscriptionProviderClaude, Enabled: true,
	})
	store.refreshTokens["account-1"] = []byte("refresh-old")
	const leaseTTL = 60 * time.Millisecond
	peerBlocked := make(chan bool, 1)
	runtime := subscriptions.NewRuntime(store, runtimeRefreshFunc(func(ctx context.Context, _ subscriptions.Provider, _ string) (subscriptions.RefreshedToken, error) {
		// Outlive the original lease window by several heartbeats.
		time.Sleep(4 * leaseTTL)
		acquisition, err := store.TryAcquireSubscriptionRefreshLease(ctx, testOwner, "account-1", "peer", leaseTTL)
		require.NoError(t, err)
		peerBlocked <- !acquisition.Acquired
		return subscriptions.RefreshedToken{AccessToken: "access-new", RefreshToken: "refresh-new", ExpiresAt: time.Now().Add(time.Hour)}, nil
	}), nil)
	subscriptions.SetRefreshLeaseTimingForTest(runtime, leaseTTL, leaseTTL/3)

	lease, present, err := runtime.Lease(context.Background(), testOwner, subscriptions.ProviderClaude, "")
	require.NoError(t, err)
	require.True(t, present)
	require.Equal(t, "access-new", lease.AccessToken)
	require.True(t, <-peerBlocked, "peer acquired a lease that the heartbeat should have kept alive")
	require.GreaterOrEqual(t, store.extendCount.Load(), int32(1))
	require.Equal(t, []byte("refresh-new"), store.refreshTokens["account-1"])
	require.True(t, store.accounts[0].Enabled)
	require.Empty(t, store.enabledUpdates)
	lease.Release()
}

func TestRuntimeLostHeartbeatCancelsRefreshWithoutDisabling(t *testing.T) {
	store := newRuntimeStore(&auth.SubscriptionAccount{
		ID: "account-1", SubscriberID: "subscriber-1", EnrolledByAPIKeyID: "key-1", Provider: auth.SubscriptionProviderClaude, Enabled: true,
	})
	store.refreshTokens["account-1"] = []byte("refresh-old")
	const leaseTTL = 60 * time.Millisecond
	var refreshes atomic.Int32
	runtime := subscriptions.NewRuntime(store, runtimeRefreshFunc(func(ctx context.Context, _ subscriptions.Provider, _ string) (subscriptions.RefreshedToken, error) {
		if refreshes.Add(1) == 1 {
			// Simulate an operator reset that nulls the lease while we are in flight.
			store.mu.Lock()
			delete(store.leaseIDs, "account-1")
			delete(store.leaseUntil, "account-1")
			store.mu.Unlock()
			<-ctx.Done()
			return subscriptions.RefreshedToken{}, ctx.Err()
		}
		return subscriptions.RefreshedToken{AccessToken: "access-new", RefreshToken: "refresh-new", ExpiresAt: time.Now().Add(time.Hour)}, nil
	}), nil)
	subscriptions.SetRefreshLeaseTimingForTest(runtime, leaseTTL, leaseTTL/3)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	lease, present, err := runtime.Lease(ctx, testOwner, subscriptions.ProviderClaude, "")
	require.NoError(t, err)
	require.True(t, present)
	require.Equal(t, "access-new", lease.AccessToken, "lost lease should retry with a clean acquire")
	require.Equal(t, int32(2), refreshes.Load())
	require.Empty(t, store.enabledUpdates)
	require.Empty(t, store.cooldowns)
	lease.Release()
}

func TestRuntimeExtendErrorDoesNotCancelRefresh(t *testing.T) {
	store := newRuntimeStore(&auth.SubscriptionAccount{
		ID: "account-1", SubscriberID: "subscriber-1", EnrolledByAPIKeyID: "key-1", Provider: auth.SubscriptionProviderClaude, Enabled: true,
	})
	store.refreshTokens["account-1"] = []byte("refresh-old")
	store.extendErr = errors.New("database blip")
	const leaseTTL = 60 * time.Millisecond
	runtime := subscriptions.NewRuntime(store, runtimeRefreshFunc(func(ctx context.Context, _ subscriptions.Provider, _ string) (subscriptions.RefreshedToken, error) {
		select {
		case <-time.After(3 * leaseTTL):
		case <-ctx.Done():
			return subscriptions.RefreshedToken{}, ctx.Err()
		}
		return subscriptions.RefreshedToken{AccessToken: "access-new", RefreshToken: "refresh-new", ExpiresAt: time.Now().Add(time.Hour)}, nil
	}), nil)
	subscriptions.SetRefreshLeaseTimingForTest(runtime, leaseTTL, leaseTTL/3)

	lease, present, err := runtime.Lease(context.Background(), testOwner, subscriptions.ProviderClaude, "")
	require.NoError(t, err)
	require.True(t, present)
	require.Equal(t, "access-new", lease.AccessToken)
	require.GreaterOrEqual(t, store.extendCount.Load(), int32(1))
	lease.Release()
}

// A holder that took over an expired lease cannot tell a revoked token from one
// the previous holder already rotated, so it must fail closed instead of
// disabling the account.
func TestRuntimeTakeoverTerminalRefreshDoesNotDisable(t *testing.T) {
	store := newRuntimeStore(&auth.SubscriptionAccount{
		ID: "account-1", SubscriberID: "subscriber-1", EnrolledByAPIKeyID: "key-1", Provider: auth.SubscriptionProviderClaude, Enabled: true,
	})
	store.refreshTokens["account-1"] = []byte("refresh-spent")
	store.leaseIDs["account-1"] = "crashed-holder"
	store.leaseUntil["account-1"] = time.Now().Add(-time.Second)
	seedSustainedRejections(store)
	var refreshes atomic.Int32
	runtime := subscriptions.NewRuntime(store, runtimeRefreshFunc(func(context.Context, subscriptions.Provider, string) (subscriptions.RefreshedToken, error) {
		refreshes.Add(1)
		return subscriptions.RefreshedToken{}, &subscriptions.OAuthRefreshError{Provider: subscriptions.ProviderClaude, Status: http.StatusBadRequest}
	}), nil)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, present, err := runtime.Lease(ctx, testOwner, subscriptions.ProviderClaude, "")
	require.True(t, present)
	require.ErrorIs(t, err, subscriptions.ErrNoAvailableAccount)
	// First attempt took over and failed closed; the retry acquired cleanly and
	// completed the strike that requires reconnect. In-memory pool state must not have disabled after
	// the first attempt, or the second would never have run.
	require.Equal(t, int32(2), refreshes.Load())
	require.Contains(t, store.enabledUpdates, "account-1")
	require.False(t, store.enabledUpdates["account-1"])
	require.Empty(t, store.cooldowns)
}

func TestRuntimeTakeoverTerminalRefreshAdoptsWinnerOnRetry(t *testing.T) {
	store := newRuntimeStore(&auth.SubscriptionAccount{
		ID: "account-1", SubscriberID: "subscriber-1", EnrolledByAPIKeyID: "key-1", Provider: auth.SubscriptionProviderClaude, Enabled: true,
	})
	store.refreshTokens["account-1"] = []byte("refresh-spent")
	store.leaseIDs["account-1"] = "slow-holder"
	store.leaseUntil["account-1"] = time.Now().Add(-time.Second)
	seedSustainedRejections(store)
	var refreshes atomic.Int32
	runtime := subscriptions.NewRuntime(store, runtimeRefreshFunc(func(context.Context, subscriptions.Provider, string) (subscriptions.RefreshedToken, error) {
		refreshes.Add(1)
		// The slow holder finishes its persist out of band after our takeover
		// (lease id/version fencing already rejects it in the real store; here we
		// model the state it leaves behind: a usable access token published).
		store.mu.Lock()
		store.accessTokens["account-1"] = []byte("access-winner")
		store.accessExpiry["account-1"] = time.Now().Add(time.Hour)
		store.mu.Unlock()
		return subscriptions.RefreshedToken{}, &subscriptions.OAuthRefreshError{Provider: subscriptions.ProviderClaude, Status: http.StatusBadRequest}
	}), nil)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	lease, present, err := runtime.Lease(ctx, testOwner, subscriptions.ProviderClaude, "")
	require.NoError(t, err)
	require.True(t, present)
	require.Equal(t, "access-winner", lease.AccessToken)
	require.Equal(t, int32(1), refreshes.Load())
	require.Empty(t, store.enabledUpdates)
	require.Empty(t, store.cooldowns)
	lease.Release()
}

// A subscriber presenting a second harness key must reach the pool its first
// key populated, and a legacy api-key owner must not.
func TestRuntimeSharesPoolAcrossSubscriberKeys(t *testing.T) {
	store := newRuntimeStore(&auth.SubscriptionAccount{
		ID: "account-1", SubscriberID: "subscriber-1", EnrolledByAPIKeyID: "key-1",
		Provider: auth.SubscriptionProviderClaude, ExternalAccountID: "claude-1", Enabled: true,
	})
	store.refreshTokens["account-1"] = []byte("refresh-secret")
	runtime := subscriptions.NewRuntime(store, runtimeRefreshFunc(func(context.Context, subscriptions.Provider, string) (subscriptions.RefreshedToken, error) {
		return subscriptions.RefreshedToken{AccessToken: "access", RefreshToken: "refresh-secret", ExpiresAt: time.Now().Add(time.Hour)}, nil
	}), nil)

	lease, present, err := runtime.Lease(context.Background(),
		auth.SubscriptionOwner{SubscriberID: "subscriber-1", APIKeyID: "key-1"}, subscriptions.ProviderClaude, "")
	require.NoError(t, err)
	require.True(t, present)
	lease.Release()

	rotated := auth.SubscriptionOwner{SubscriberID: "subscriber-1", APIKeyID: "key-2"}
	resetAt := time.Now().Add(time.Minute)
	require.NoError(t, runtime.Cooldown(context.Background(), rotated, subscriptions.ProviderClaude, "account-1", resetAt))
	require.Equal(t, resetAt, store.cooldowns["account-1"])

	legacy := auth.SubscriptionOwner{APIKeyID: "key-1"}
	require.ErrorIs(t, runtime.Cooldown(context.Background(), legacy, subscriptions.ProviderClaude, "account-1", resetAt),
		subscriptions.ErrNoAvailableAccount)
}

func TestRuntimeActivateDuringCooldownPreservesCooldown(t *testing.T) {
	cooldownUntil := time.Now().Add(time.Hour)
	store := newRuntimeStore(&auth.SubscriptionAccount{
		ID: "account-1", SubscriberID: "subscriber-1", EnrolledByAPIKeyID: "key-1", Provider: auth.SubscriptionProviderClaude,
		Enabled: true, State: auth.SubscriptionAccountStateExhausted, CooldownUntil: &cooldownUntil,
	})
	runtime := subscriptions.NewRuntime(store, nil, nil)
	require.NoError(t, runtime.Activate(context.Background(), testOwner, subscriptions.ProviderClaude, "account-1"))
	require.Equal(t, auth.SubscriptionAccountStateExhausted, store.healthStates["account-1"])
	require.Equal(t, cooldownUntil, store.cooldowns["account-1"])
}

// A pooled seat serves when the requester's own is excluded and is attributed to its owner.
func TestRuntimeLeasesAnotherMembersSharedAccountWhenPersonalExcluded(t *testing.T) {
	store := newRuntimeStore(
		&auth.SubscriptionAccount{ID: "personal-account", SubscriberID: "subscriber-1", EnrolledByAPIKeyID: "key-1",
			Provider: auth.SubscriptionProviderClaude, ExternalAccountID: "claude-personal", Enabled: true},
		&auth.SubscriptionAccount{ID: "shared-account", SubscriberID: "subscriber-2", EnrolledByAPIKeyID: "key-2",
			Provider: auth.SubscriptionProviderClaude, ExternalAccountID: "claude-shared", Enabled: true},
	)
	store.refreshTokens["shared-account"] = []byte("refresh-shared")
	store.refreshTokens["personal-account"] = []byte("refresh-personal")
	runtime := subscriptions.NewRuntime(store, runtimeRefreshFunc(func(_ context.Context, _ subscriptions.Provider, token string) (subscriptions.RefreshedToken, error) {
		return subscriptions.RefreshedToken{AccessToken: "access-" + token, RefreshToken: token, ExpiresAt: time.Now().Add(time.Hour)}, nil
	}), nil)

	personal, present, err := runtime.Lease(context.Background(), testOwner, subscriptions.ProviderClaude, "")
	require.NoError(t, err)
	require.True(t, present)
	require.Equal(t, "personal-account", personal.AccountID)
	require.Equal(t, auth.SubscriptionTierPersonal, personal.Tier)
	personal.Release()

	excluded := testOwner
	excluded.ExcludedAccountIDs = []string{"personal-account"}
	shared, present, err := runtime.Lease(context.Background(), excluded, subscriptions.ProviderClaude, "")
	require.NoError(t, err)
	require.True(t, present)
	require.Equal(t, "shared-account", shared.AccountID)
	require.Equal(t, "subscriber-2", shared.OwnerID)
	require.Equal(t, auth.SubscriptionTierShared, shared.Tier)
	shared.Release()
}

func TestRuntimeQuotaAwareSelectionRanksRequesterSeatsWithThePool(t *testing.T) {
	now := time.Date(2026, time.November, 9, 12, 0, 0, 0, time.UTC)
	store := newRuntimeStore(
		&auth.SubscriptionAccount{ID: "personal-later", SubscriberID: "subscriber-1", EnrolledByAPIKeyID: "key-1", Provider: auth.SubscriptionProviderClaude, Enabled: true},
		&auth.SubscriptionAccount{ID: "personal-sooner", SubscriberID: "subscriber-1", EnrolledByAPIKeyID: "key-1", Provider: auth.SubscriptionProviderClaude, Enabled: true},
		&auth.SubscriptionAccount{ID: "shared-sooner", SubscriberID: "subscriber-2", EnrolledByAPIKeyID: "key-2", Provider: auth.SubscriptionProviderClaude, Enabled: true},
	)
	for _, accountID := range []string{"personal-later", "personal-sooner", "shared-sooner"} {
		store.refreshTokens[accountID] = []byte("refresh-" + accountID)
	}
	runtime := subscriptions.NewRuntime(store, runtimeRefreshFunc(func(_ context.Context, _ subscriptions.Provider, token string) (subscriptions.RefreshedToken, error) {
		return subscriptions.RefreshedToken{AccessToken: "access-" + token, RefreshToken: token, ExpiresAt: now.Add(time.Hour)}, nil
	}), func() time.Time { return now })
	runtime.WithCandidateSignal(func(accountID string, _ subscriptions.Provider, _ time.Time) subscriptions.CandidateSignal {
		switch accountID {
		case "personal-later":
			return subscriptions.CandidateSignal{Observed: true, UsedFraction: 0.2, ResetAt: now.Add(2 * time.Hour)}
		case "personal-sooner":
			return subscriptions.CandidateSignal{Observed: true, UsedFraction: 0.6, ResetAt: now.Add(5 * time.Minute)}
		default:
			return subscriptions.CandidateSignal{Observed: true, UsedFraction: 0.9, ResetAt: now.Add(time.Minute)}
		}
	})
	lease, present, err := runtime.Lease(context.Background(), testOwner, subscriptions.ProviderClaude, "")
	require.NoError(t, err)
	require.True(t, present)
	require.Equal(t, "shared-sooner", lease.AccountID, "the requester's seats get no priority over pooled seats")
	lease.Release()
}

func TestRuntimeQuotaAwareSelectionLeavesUnknownAfterKnownHeadroom(t *testing.T) {
	now := time.Date(2026, time.November, 9, 12, 0, 0, 0, time.UTC)
	store := newRuntimeStore(
		&auth.SubscriptionAccount{ID: "unknown", SubscriberID: "subscriber-1", EnrolledByAPIKeyID: "key-1", Provider: auth.SubscriptionProviderClaude, Enabled: true},
		&auth.SubscriptionAccount{ID: "known", SubscriberID: "subscriber-1", EnrolledByAPIKeyID: "key-1", Provider: auth.SubscriptionProviderClaude, Enabled: true},
	)
	store.refreshTokens["unknown"] = []byte("refresh-unknown")
	store.refreshTokens["known"] = []byte("refresh-known")
	runtime := subscriptions.NewRuntime(store, runtimeRefreshFunc(func(_ context.Context, _ subscriptions.Provider, token string) (subscriptions.RefreshedToken, error) {
		return subscriptions.RefreshedToken{AccessToken: "access-" + token, RefreshToken: token, ExpiresAt: now.Add(time.Hour)}, nil
	}), func() time.Time { return now })
	runtime.WithCandidateSignal(func(accountID string, _ subscriptions.Provider, _ time.Time) subscriptions.CandidateSignal {
		if accountID == "known" {
			return subscriptions.CandidateSignal{Observed: true, UsedFraction: 0.3, ResetAt: now.Add(time.Hour)}
		}
		return subscriptions.CandidateSignal{}
	})
	lease, present, err := runtime.Lease(context.Background(), testOwner, subscriptions.ProviderClaude, "")
	require.NoError(t, err)
	require.True(t, present)
	require.Equal(t, "known", lease.AccountID)
	lease.Release()
}

func TestRuntimeQuotaAwareSelectionLeavesExhaustedAccountLast(t *testing.T) {
	now := time.Date(2026, time.November, 9, 12, 0, 0, 0, time.UTC)
	store := newRuntimeStore(
		&auth.SubscriptionAccount{ID: "exhausted", SubscriberID: "subscriber-1", EnrolledByAPIKeyID: "key-1", Provider: auth.SubscriptionProviderClaude, Enabled: true},
		&auth.SubscriptionAccount{ID: "healthy", SubscriberID: "subscriber-1", EnrolledByAPIKeyID: "key-1", Provider: auth.SubscriptionProviderClaude, Enabled: true},
	)
	store.refreshTokens["exhausted"] = []byte("refresh-exhausted")
	store.refreshTokens["healthy"] = []byte("refresh-healthy")
	runtime := subscriptions.NewRuntime(store, runtimeRefreshFunc(func(_ context.Context, _ subscriptions.Provider, token string) (subscriptions.RefreshedToken, error) {
		return subscriptions.RefreshedToken{AccessToken: "access-" + token, RefreshToken: token, ExpiresAt: now.Add(time.Hour)}, nil
	}), func() time.Time { return now })
	runtime.WithCandidateSignal(func(accountID string, _ subscriptions.Provider, _ time.Time) subscriptions.CandidateSignal {
		if accountID == "exhausted" {
			return subscriptions.CandidateSignal{Observed: true, Exhausted: true, UsedFraction: 1, ResetAt: now.Add(time.Hour)}
		}
		return subscriptions.CandidateSignal{Observed: true, UsedFraction: 0.2, ResetAt: now.Add(time.Hour)}
	})
	lease, present, err := runtime.Lease(context.Background(), testOwner, subscriptions.ProviderClaude, "")
	require.NoError(t, err)
	require.True(t, present)
	require.Equal(t, "healthy", lease.AccountID)
	lease.Release()
}

func TestRuntimeQuotaAwareSelectionDropsAffinityWhenSignalsDiffer(t *testing.T) {
	now := time.Date(2026, time.November, 9, 12, 0, 0, 0, time.UTC)
	store := newRuntimeStore(
		&auth.SubscriptionAccount{ID: "preferred", SubscriberID: "subscriber-1", EnrolledByAPIKeyID: "key-1", Provider: auth.SubscriptionProviderClaude, Enabled: true},
		&auth.SubscriptionAccount{ID: "better", SubscriberID: "subscriber-1", EnrolledByAPIKeyID: "key-1", Provider: auth.SubscriptionProviderClaude, Enabled: true},
	)
	store.refreshTokens["preferred"] = []byte("refresh-preferred")
	store.refreshTokens["better"] = []byte("refresh-better")
	signals := map[string]subscriptions.CandidateSignal{
		"preferred": {Observed: true, UsedFraction: 0.2, ResetAt: now.Add(time.Hour)},
		"better":    {Observed: true, UsedFraction: 0.2, ResetAt: now.Add(time.Hour)},
	}
	runtime := subscriptions.NewRuntime(store, runtimeRefreshFunc(func(_ context.Context, _ subscriptions.Provider, token string) (subscriptions.RefreshedToken, error) {
		return subscriptions.RefreshedToken{AccessToken: "access-" + token, RefreshToken: token, ExpiresAt: now.Add(time.Hour)}, nil
	}), func() time.Time { return now })
	runtime.WithCandidateSignal(func(accountID string, _ subscriptions.Provider, _ time.Time) subscriptions.CandidateSignal {
		return signals[accountID]
	})
	first, present, err := runtime.Lease(context.Background(), testOwner, subscriptions.ProviderClaude, "session-1")
	require.NoError(t, err)
	require.True(t, present)
	require.Equal(t, "preferred", first.AccountID)
	first.Release()

	signals["preferred"] = subscriptions.CandidateSignal{Observed: true, UsedFraction: 0.9, ResetAt: now.Add(time.Hour)}
	second, present, err := runtime.Lease(context.Background(), testOwner, subscriptions.ProviderClaude, "session-1")
	require.NoError(t, err)
	require.True(t, present)
	require.Equal(t, "better", second.AccountID)
	second.Release()
}

func TestRuntimeKeepsLegacyAccountsOutOfSubscriberPool(t *testing.T) {
	store := newRuntimeStore(&auth.SubscriptionAccount{
		ID: "legacy-account", EnrolledByAPIKeyID: "key-1",
		Provider: auth.SubscriptionProviderClaude, ExternalAccountID: "claude-legacy", Enabled: true,
	})
	store.refreshTokens["legacy-account"] = []byte("refresh-secret")
	runtime := subscriptions.NewRuntime(store, runtimeRefreshFunc(func(context.Context, subscriptions.Provider, string) (subscriptions.RefreshedToken, error) {
		return subscriptions.RefreshedToken{AccessToken: "access", RefreshToken: "refresh-secret", ExpiresAt: time.Now().Add(time.Hour)}, nil
	}), nil)

	// Unassigned legacy capacity is quarantined until an administrator assigns it.
	enrolling := auth.SubscriptionOwner{APIKeyID: "key-1"}
	lease, present, err := runtime.Lease(context.Background(), enrolling, subscriptions.ProviderClaude, "")
	require.NoError(t, err)
	require.False(t, present)
	require.Empty(t, lease.AccountID)

	// A second key of that subscriber must not reach it through the shared pool.
	sibling := auth.SubscriptionOwner{SubscriberID: "subscriber-1", APIKeyID: "key-2"}
	_, present, err = runtime.Lease(context.Background(), sibling, subscriptions.ProviderClaude, "")
	require.NoError(t, err)
	require.False(t, present)
	require.ErrorIs(t, runtime.Cooldown(context.Background(), sibling, subscriptions.ProviderClaude, "legacy-account", time.Now().Add(time.Minute)),
		subscriptions.ErrNoAvailableAccount)
}

func TestRuntimeRejectsDifferentCodexUserInSameWorkspace(t *testing.T) {
	store := newRuntimeStore(&auth.SubscriptionAccount{
		ID: "account-1", SubscriberID: "subscriber-1", EnrolledByAPIKeyID: "key-1", Provider: auth.SubscriptionProviderCodex,
		ExternalAccountID: "shared-workspace", ProviderUserID: "provider-user-a", Enabled: true,
	})
	store.refreshTokens["account-1"] = []byte("refresh-old")
	refresher := runtimeRefreshFunc(func(context.Context, subscriptions.Provider, string) (subscriptions.RefreshedToken, error) {
		return subscriptions.RefreshedToken{AccessToken: "access", RefreshToken: "refresh-new", AccountID: "shared-workspace", UserID: "provider-user-b", ExpiresAt: time.Now().Add(time.Hour)}, nil
	})
	runtime := subscriptions.NewRuntime(store, refresher, nil)
	lease, _, err := runtime.Lease(context.Background(), testOwner, subscriptions.ProviderCodex, "session-1")
	require.Error(t, err)
	require.Empty(t, lease.AccessToken)
	require.Empty(t, store.rotatedTokens["account-1"])
	require.False(t, store.enabledUpdates["account-1"])
	require.False(t, store.accounts[0].Enabled)
}

func TestRuntimeRejectsClaudeRefreshForADifferentAccount(t *testing.T) {
	const enrolled = "11111111-1111-4111-8111-111111111111:22222222-2222-4222-8222-222222222222"
	store := newRuntimeStore(&auth.SubscriptionAccount{
		ID: "account-1", SubscriberID: "subscriber-1", EnrolledByAPIKeyID: "key-1", Provider: auth.SubscriptionProviderClaude,
		ExternalAccountID: enrolled, Enabled: true,
	})
	store.refreshTokens["account-1"] = []byte("refresh-old")
	refresher := runtimeRefreshFunc(func(context.Context, subscriptions.Provider, string) (subscriptions.RefreshedToken, error) {
		return subscriptions.RefreshedToken{AccessToken: "access", RefreshToken: "refresh-new",
			AccountID: "33333333-3333-4333-8333-333333333333:44444444-4444-4444-8444-444444444444", ExpiresAt: time.Now().Add(time.Hour)}, nil
	})
	runtime := subscriptions.NewRuntime(store, refresher, nil)
	lease, _, err := runtime.Lease(context.Background(), testOwner, subscriptions.ProviderClaude, "session-1")
	require.Error(t, err)
	require.Empty(t, lease.AccessToken)
	require.Empty(t, store.rotatedTokens["account-1"], "a token for another Claude account is never persisted")
	require.Equal(t, []byte("refresh-old"), store.refreshTokens["account-1"])
	require.False(t, store.accounts[0].Enabled)
}

func TestRuntimeAcceptsClaudeRefreshForTheEnrolledAccount(t *testing.T) {
	const enrolled = "11111111-1111-4111-8111-111111111111:22222222-2222-4222-8222-222222222222"
	for name, accountID := range map[string]string{"matching account": enrolled, "account omitted": ""} {
		t.Run(name, func(t *testing.T) {
			store := newRuntimeStore(&auth.SubscriptionAccount{
				ID: "account-1", SubscriberID: "subscriber-1", EnrolledByAPIKeyID: "key-1", Provider: auth.SubscriptionProviderClaude,
				ExternalAccountID: enrolled, Enabled: true,
			})
			store.refreshTokens["account-1"] = []byte("refresh-old")
			refresher := runtimeRefreshFunc(func(context.Context, subscriptions.Provider, string) (subscriptions.RefreshedToken, error) {
				return subscriptions.RefreshedToken{AccessToken: "access-new", RefreshToken: "refresh-new", AccountID: accountID, ExpiresAt: time.Now().Add(time.Hour)}, nil
			})
			runtime := subscriptions.NewRuntime(store, refresher, nil)
			lease, present, err := runtime.Lease(context.Background(), testOwner, subscriptions.ProviderClaude, "session-1")
			require.NoError(t, err)
			require.True(t, present)
			defer lease.Release()
			require.Equal(t, "access-new", lease.AccessToken)
			require.Equal(t, []byte("refresh-new"), store.refreshTokens["account-1"])
			require.True(t, store.accounts[0].Enabled)
		})
	}
}

func TestRuntimeRetriesSavingRotatedTokenWithoutRefreshingAgain(t *testing.T) {
	store := newRejectionStore(auth.SubscriptionProviderClaude)
	store.persistFailures = 1
	var refreshCalls atomic.Int32
	runtime := subscriptions.NewRuntime(store, runtimeRefreshFunc(func(context.Context, subscriptions.Provider, string) (subscriptions.RefreshedToken, error) {
		refreshCalls.Add(1)
		return subscriptions.RefreshedToken{AccessToken: "access-rotated", RefreshToken: "refresh-rotated", ExpiresAt: time.Now().Add(time.Hour)}, nil
	}), nil)
	lease, _, err := runtime.Lease(context.Background(), testOwner, subscriptions.ProviderClaude, "")
	require.NoError(t, err)
	defer lease.Release()
	require.Equal(t, int32(1), refreshCalls.Load(), "the provider has already consumed the old refresh token")
	require.Equal(t, "access-rotated", lease.AccessToken)
	require.Equal(t, []byte("refresh-rotated"), store.refreshTokens["account-1"])
	require.Equal(t, 2, store.persistCalls)
	require.Empty(t, store.rejections)
}

func TestRuntimeSavesRotatedTokenAfterCallerCancels(t *testing.T) {
	store := newRejectionStore(auth.SubscriptionProviderClaude)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runtime := subscriptions.NewRuntime(store, runtimeRefreshFunc(func(context.Context, subscriptions.Provider, string) (subscriptions.RefreshedToken, error) {
		cancel()
		return subscriptions.RefreshedToken{AccessToken: "access-after-cancel", RefreshToken: "refresh-after-cancel", ExpiresAt: time.Now().Add(time.Hour)}, nil
	}), nil)
	lease, _, _ := runtime.Lease(ctx, testOwner, subscriptions.ProviderClaude, "")
	defer lease.Release()
	require.Eventually(t, func() bool {
		store.mu.Lock()
		defer store.mu.Unlock()
		return string(store.refreshTokens["account-1"]) == "refresh-after-cancel" && len(store.leaseIDs) == 0
	}, time.Second, time.Millisecond, "the detached refresh must save its consumed token after the caller returns")
	store.mu.Lock()
	defer store.mu.Unlock()
	require.Empty(t, store.rejections)
}

func TestRuntimeReportsExhaustedTokenSaveRetriesWithoutProviderReplay(t *testing.T) {
	store := newRejectionStore(auth.SubscriptionProviderClaude)
	store.persistFailures = 10
	var logBytes bytes.Buffer
	ctx := observability.WithLogger(context.Background(), slog.New(slog.NewJSONHandler(&logBytes, nil)))
	var refreshCalls atomic.Int32
	runtime := subscriptions.NewRuntime(store, runtimeRefreshFunc(func(context.Context, subscriptions.Provider, string) (subscriptions.RefreshedToken, error) {
		refreshCalls.Add(1)
		return subscriptions.RefreshedToken{AccessToken: "access-do-not-log", RefreshToken: "refresh-do-not-log", ExpiresAt: time.Now().Add(time.Hour)}, nil
	}), nil)
	_, _, err := runtime.Lease(ctx, testOwner, subscriptions.ProviderClaude, "")
	require.ErrorIs(t, err, subscriptions.ErrNoAvailableAccount)
	require.Equal(t, int32(1), refreshCalls.Load())
	require.Equal(t, 3, store.persistCalls)
	require.Empty(t, store.rejections, "database failures are not evidence that a provider rejected credentials")
	require.True(t, store.accounts[0].Enabled)
	require.Contains(t, logBytes.String(), `"retries_exhausted":true`)
	require.Contains(t, logBytes.String(), string(auth.SubscriptionCredentialEventPersistenceFailed))
	require.Contains(t, logBytes.String(), `"token_refresh_version":0`)
	require.NotContains(t, logBytes.String(), "refresh-do-not-log")
	require.NotContains(t, logBytes.String(), "access-do-not-log")
}
