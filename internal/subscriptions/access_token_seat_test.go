package subscriptions_test

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/subscriptions"

	"github.com/stretchr/testify/require"
)

type accessTokenVerifierFunc func(context.Context, auth.SubscriptionProvider, []byte) (auth.SubscriptionAccessTokenIdentity, error)

func (f accessTokenVerifierFunc) VerifySubscriptionAccessToken(ctx context.Context, provider auth.SubscriptionProvider, token []byte) (auth.SubscriptionAccessTokenIdentity, error) {
	return f(ctx, provider, token)
}

func newAccessTokenSeatStore(expiresAt time.Time) *runtimeStore {
	store := newRuntimeStore(&auth.SubscriptionAccount{
		ID: "account-1", SubscriberID: "subscriber-1", EnrolledByAPIKeyID: "key-1", Provider: auth.SubscriptionProviderClaude,
		ExternalAccountID: "acct-1:org-1", Enabled: true,
	})
	store.refreshTokens["account-1"] = []byte("access-token-secret")
	store.credentialKinds = map[string]auth.SubscriptionCredentialKind{"account-1": auth.SubscriptionCredentialAccessToken}
	store.credentialExpiry = map[string]time.Time{"account-1": expiresAt}
	return store
}

func refusingRefresher(t *testing.T) runtimeRefreshFunc {
	t.Helper()
	return func(context.Context, subscriptions.Provider, string) (subscriptions.RefreshedToken, error) {
		t.Error("an access-token seat must never be sent to the OAuth refresh endpoint")
		return subscriptions.RefreshedToken{}, &subscriptions.OAuthRefreshError{Provider: subscriptions.ProviderClaude, Status: http.StatusBadRequest, Code: "invalid_grant"}
	}
}

func TestRuntimeAccessTokenSeatRevalidatesWithoutOAuthRefresh(t *testing.T) {
	now := time.Now()
	store := newAccessTokenSeatStore(now.Add(30 * 24 * time.Hour))
	var verified atomic.Int32
	runtime := subscriptions.NewRuntime(store, refusingRefresher(t), func() time.Time { return now }).
		WithAccessTokenVerifier(accessTokenVerifierFunc(func(_ context.Context, provider auth.SubscriptionProvider, token []byte) (auth.SubscriptionAccessTokenIdentity, error) {
			verified.Add(1)
			require.Equal(t, auth.SubscriptionProviderClaude, provider)
			require.Equal(t, "access-token-secret", string(token))
			return auth.SubscriptionAccessTokenIdentity{ExternalAccountID: "acct-1:org-1"}, nil
		}))

	lease, present, err := runtime.Lease(context.Background(), testOwner, subscriptions.ProviderClaude, "")
	require.NoError(t, err)
	require.True(t, present)
	require.Equal(t, "access-token-secret", lease.AccessToken)
	lease.Release()
	require.EqualValues(t, 1, verified.Load())
	require.Equal(t, "access-token-secret", string(store.refreshTokens["account-1"]), "the stored access token is kept as-is")
	require.WithinDuration(t, now.Add(time.Hour), store.accessExpiry["account-1"], time.Second, "the token is re-verified hourly")
}

func TestRuntimeAccessTokenSeatNeverOutlivesItsExpiry(t *testing.T) {
	now := time.Now()
	expiresAt := now.Add(20 * time.Minute)
	store := newAccessTokenSeatStore(expiresAt)
	runtime := subscriptions.NewRuntime(store, refusingRefresher(t), func() time.Time { return now }).
		WithAccessTokenVerifier(accessTokenVerifierFunc(func(context.Context, auth.SubscriptionProvider, []byte) (auth.SubscriptionAccessTokenIdentity, error) {
			return auth.SubscriptionAccessTokenIdentity{ExternalAccountID: "acct-1:org-1"}, nil
		}))

	lease, _, err := runtime.Lease(context.Background(), testOwner, subscriptions.ProviderClaude, "")
	require.NoError(t, err)
	lease.Release()
	require.Equal(t, expiresAt.UTC(), store.accessExpiry["account-1"].UTC())
}

func TestRuntimeExpiredAccessTokenSeatRequiresReconnect(t *testing.T) {
	now := time.Now()
	store := newAccessTokenSeatStore(now.Add(-time.Minute))
	runtime := subscriptions.NewRuntime(store, refusingRefresher(t), func() time.Time { return now }).
		WithAccessTokenVerifier(accessTokenVerifierFunc(func(context.Context, auth.SubscriptionProvider, []byte) (auth.SubscriptionAccessTokenIdentity, error) {
			t.Error("an expired access token must not be sent to the provider")
			return auth.SubscriptionAccessTokenIdentity{}, nil
		}))

	_, present, err := runtime.Lease(context.Background(), testOwner, subscriptions.ProviderClaude, "")
	require.ErrorIs(t, err, subscriptions.ErrNoAvailableAccount)
	require.True(t, present)
	require.False(t, store.accounts[0].Enabled)
	require.Equal(t, auth.SubscriptionAccountStateReconnectRequired, store.healthStates["account-1"])
}

func TestRuntimeRepeatedAccessTokenRejectionRequiresReconnect(t *testing.T) {
	store := newAccessTokenSeatStore(time.Now().Add(30 * 24 * time.Hour))
	clock := &steppedClock{now: time.Now()}
	runtime := subscriptions.NewRuntime(store, refusingRefresher(t), clock.Now).
		WithAccessTokenVerifier(accessTokenVerifierFunc(func(context.Context, auth.SubscriptionProvider, []byte) (auth.SubscriptionAccessTokenIdentity, error) {
			return auth.SubscriptionAccessTokenIdentity{}, &subscriptions.OAuthRefreshError{Provider: subscriptions.ProviderClaude, Status: http.StatusUnauthorized, Code: "access_token_rejected"}
		}))

	_, _, err := runtime.Lease(context.Background(), testOwner, subscriptions.ProviderClaude, "")
	require.ErrorIs(t, err, subscriptions.ErrNoAvailableAccount)
	require.True(t, store.accounts[0].Enabled, "one rejection only cools the seat down")

	clock.Advance(2 * time.Minute)
	expireStoreCooldown(store)
	_, _, err = runtime.Lease(context.Background(), testOwner, subscriptions.ProviderClaude, "")
	require.ErrorIs(t, err, subscriptions.ErrNoAvailableAccount)
	require.False(t, store.accounts[0].Enabled)
}

func TestRuntimeAccessTokenSeatInItsFinalMinuteRequiresReconnect(t *testing.T) {
	now := time.Now()
	store := newAccessTokenSeatStore(now.Add(30 * time.Second))
	runtime := subscriptions.NewRuntime(store, refusingRefresher(t), func() time.Time { return now }).
		WithAccessTokenVerifier(accessTokenVerifierFunc(func(context.Context, auth.SubscriptionProvider, []byte) (auth.SubscriptionAccessTokenIdentity, error) {
			t.Error("a token too close to expiry to lease must not be re-verified")
			return auth.SubscriptionAccessTokenIdentity{}, nil
		}))

	_, _, err := runtime.Lease(context.Background(), testOwner, subscriptions.ProviderClaude, "")
	require.ErrorIs(t, err, subscriptions.ErrNoAvailableAccount)
	require.Equal(t, auth.SubscriptionAccountStateReconnectRequired, store.healthStates["account-1"])
}

func TestRuntimeAccessTokenExpiringDuringVerificationIsNotLeased(t *testing.T) {
	start := time.Now()
	expiresAt := start.Add(90 * time.Second)
	var now atomic.Int64
	now.Store(start.UnixNano())
	verified := false
	store := newAccessTokenSeatStore(expiresAt)
	runtime := subscriptions.NewRuntime(store, refusingRefresher(t), func() time.Time { return time.Unix(0, now.Load()) }).
		WithAccessTokenVerifier(accessTokenVerifierFunc(func(context.Context, auth.SubscriptionProvider, []byte) (auth.SubscriptionAccessTokenIdentity, error) {
			verified = true
			now.Store(expiresAt.Add(time.Second).UnixNano())
			return auth.SubscriptionAccessTokenIdentity{ExternalAccountID: "acct-1:org-1"}, nil
		}))

	_, _, err := runtime.Lease(context.Background(), testOwner, subscriptions.ProviderClaude, "")
	require.True(t, verified)
	require.ErrorIs(t, err, subscriptions.ErrNoAvailableAccount)
	require.Equal(t, auth.SubscriptionAccountStateReconnectRequired, store.healthStates["account-1"])
}

func TestManualRefreshOfExpiredAccessTokenSeatRequiresReconnect(t *testing.T) {
	now := time.Now()
	store := newAccessTokenSeatStore(now.Add(-time.Minute))
	runtime := subscriptions.NewRuntime(store, refusingRefresher(t), func() time.Time { return now }).
		WithAccessTokenVerifier(accessTokenVerifierFunc(func(context.Context, auth.SubscriptionProvider, []byte) (auth.SubscriptionAccessTokenIdentity, error) {
			t.Error("an expired access token must not be sent to the provider")
			return auth.SubscriptionAccessTokenIdentity{}, nil
		}))

	_, err := runtime.RefreshAccount(context.Background(), testOwner, "account-1")
	require.Error(t, err)
	require.False(t, store.accounts[0].Enabled)
	require.Equal(t, auth.SubscriptionAccountStateReconnectRequired, store.healthStates["account-1"])
}

func TestManualRefreshOfRepeatedlyRejectedAccessTokenSeatRequiresReconnect(t *testing.T) {
	store := newAccessTokenSeatStore(time.Now().Add(30 * 24 * time.Hour))
	clock := &steppedClock{now: time.Now()}
	var verified atomic.Int32
	runtime := subscriptions.NewRuntime(store, refusingRefresher(t), clock.Now).
		WithAccessTokenVerifier(accessTokenVerifierFunc(func(context.Context, auth.SubscriptionProvider, []byte) (auth.SubscriptionAccessTokenIdentity, error) {
			verified.Add(1)
			return auth.SubscriptionAccessTokenIdentity{}, &subscriptions.OAuthRefreshError{Provider: subscriptions.ProviderClaude, Status: http.StatusUnauthorized, Code: "access_token_rejected"}
		}))

	_, err := runtime.RefreshAccount(context.Background(), testOwner, "account-1")
	require.Error(t, err)
	require.True(t, store.accounts[0].Enabled, "one rejection only cools the seat down")

	clock.Advance(2 * time.Minute)
	expireStoreCooldown(store)
	_, err = runtime.RefreshAccount(context.Background(), testOwner, "account-1")
	require.Error(t, err)
	require.EqualValues(t, 2, verified.Load())
	require.False(t, store.accounts[0].Enabled)
	require.Equal(t, auth.SubscriptionAccountStateReconnectRequired, store.healthStates["account-1"])
}

func TestRuntimeAccessTokenSeatRejectsADifferentAccount(t *testing.T) {
	store := newAccessTokenSeatStore(time.Now().Add(30 * 24 * time.Hour))
	runtime := subscriptions.NewRuntime(store, refusingRefresher(t), time.Now).
		WithAccessTokenVerifier(accessTokenVerifierFunc(func(context.Context, auth.SubscriptionProvider, []byte) (auth.SubscriptionAccessTokenIdentity, error) {
			return auth.SubscriptionAccessTokenIdentity{ExternalAccountID: "acct-2:org-1"}, nil
		}))

	_, _, err := runtime.Lease(context.Background(), testOwner, subscriptions.ProviderClaude, "")
	require.ErrorIs(t, err, subscriptions.ErrNoAvailableAccount)
	require.False(t, store.accounts[0].Enabled)
	require.Equal(t, auth.SubscriptionAccountStateReconnectRequired, store.healthStates["account-1"])
}

func TestManualRefreshOfAccessTokenSeatForADifferentAccountRequiresReconnect(t *testing.T) {
	store := newAccessTokenSeatStore(time.Now().Add(30 * 24 * time.Hour))
	runtime := subscriptions.NewRuntime(store, refusingRefresher(t), time.Now).
		WithAccessTokenVerifier(accessTokenVerifierFunc(func(context.Context, auth.SubscriptionProvider, []byte) (auth.SubscriptionAccessTokenIdentity, error) {
			return auth.SubscriptionAccessTokenIdentity{ExternalAccountID: "acct-2:org-1"}, nil
		}))

	_, err := runtime.RefreshAccount(context.Background(), testOwner, "account-1")
	require.Error(t, err)
	require.False(t, store.accounts[0].Enabled)
	require.Equal(t, auth.SubscriptionAccountStateReconnectRequired, store.healthStates["account-1"])
}

func TestRuntimeAccessTokenSeatWithoutAnExpiryRequiresReconnect(t *testing.T) {
	store := newAccessTokenSeatStore(time.Time{})
	runtime := subscriptions.NewRuntime(store, refusingRefresher(t), time.Now).
		WithAccessTokenVerifier(accessTokenVerifierFunc(func(context.Context, auth.SubscriptionProvider, []byte) (auth.SubscriptionAccessTokenIdentity, error) {
			t.Error("an access token without an expiry must not be sent to the provider")
			return auth.SubscriptionAccessTokenIdentity{}, nil
		}))

	_, _, err := runtime.Lease(context.Background(), testOwner, subscriptions.ProviderClaude, "")
	require.ErrorIs(t, err, subscriptions.ErrNoAvailableAccount)
	require.Equal(t, auth.SubscriptionAccountStateReconnectRequired, store.healthStates["account-1"])
}

func newCodexAccessTokenSeatStore() *runtimeStore {
	store := newRuntimeStore(&auth.SubscriptionAccount{
		ID: "account-1", SubscriberID: "subscriber-1", EnrolledByAPIKeyID: "key-1", Provider: auth.SubscriptionProviderCodex,
		ExternalAccountID: "workspace-1", ProviderUserID: "user-1", Enabled: true,
	})
	store.refreshTokens["account-1"] = []byte("access-token-secret")
	store.credentialKinds = map[string]auth.SubscriptionCredentialKind{"account-1": auth.SubscriptionCredentialAccessToken}
	store.credentialExpiry = map[string]time.Time{"account-1": time.Now().Add(30 * 24 * time.Hour)}
	return store
}

func codexIdentityVerifier(identity auth.SubscriptionAccessTokenIdentity) accessTokenVerifierFunc {
	return func(_ context.Context, provider auth.SubscriptionProvider, _ []byte) (auth.SubscriptionAccessTokenIdentity, error) {
		if provider != auth.SubscriptionProviderCodex {
			return auth.SubscriptionAccessTokenIdentity{}, errors.New("unexpected provider")
		}
		return identity, nil
	}
}

func TestRuntimeCodexAccessTokenSeatLeasesItsWorkspace(t *testing.T) {
	store := newCodexAccessTokenSeatStore()
	runtime := subscriptions.NewRuntime(store, refusingRefresher(t), time.Now).
		WithAccessTokenVerifier(codexIdentityVerifier(auth.SubscriptionAccessTokenIdentity{ExternalAccountID: "workspace-1", ProviderUserID: "user-1"}))

	lease, present, err := runtime.Lease(context.Background(), testOwner, subscriptions.ProviderCodex, "")
	require.NoError(t, err)
	require.True(t, present)
	require.Equal(t, "access-token-secret", lease.AccessToken)
	require.Equal(t, "workspace-1", lease.ProviderAccount)
	lease.Release()
}

func TestRuntimeCodexAccessTokenSeatRejectsADifferentIdentity(t *testing.T) {
	for name, identity := range map[string]auth.SubscriptionAccessTokenIdentity{
		"user":      {ExternalAccountID: "workspace-1", ProviderUserID: "user-2"},
		"workspace": {ExternalAccountID: "workspace-2", ProviderUserID: "user-1"},
	} {
		t.Run(name, func(t *testing.T) {
			store := newCodexAccessTokenSeatStore()
			runtime := subscriptions.NewRuntime(store, refusingRefresher(t), time.Now).
				WithAccessTokenVerifier(codexIdentityVerifier(identity))

			_, _, err := runtime.Lease(context.Background(), testOwner, subscriptions.ProviderCodex, "")
			require.ErrorIs(t, err, subscriptions.ErrNoAvailableAccount)
			require.Empty(t, store.accessTokens["account-1"])
			require.False(t, store.accounts[0].Enabled)
			require.Equal(t, auth.SubscriptionAccountStateReconnectRequired, store.healthStates["account-1"])
		})
	}
}
