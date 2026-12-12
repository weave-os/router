package proxy

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
)

func TestGoogleSubscriptionFailureRetriesOnRouterFunding(t *testing.T) {
	ctx := credentials.WithManagedSubscriptionUsage(context.Background())
	ctx = requestcontext.WithCredentials(ctx, &requestcontext.Credentials{APIKey: []byte("google-oauth-token"), Source: requestcontext.SourceGoogleSubscription, OAuth: true})
	quotaExhausted := errors.New("cloud code quota exhausted")
	var attempted []*requestcontext.Credentials
	attempt := func(actx context.Context, _ router.Decision, _ dispatch.Upstream) error {
		attempted = append(attempted, requestcontext.CredentialsFromContext(actx))
		if len(attempted) == 1 {
			return quotaExhausted
		}
		return nil
	}

	err := withGoogleSubscriptionPaidFallback(attempt, func() bool { return false })(ctx, router.Decision{Provider: providers.ProviderGoogle, Model: "gemini-3.8-flash"}, dispatch.Upstream{})

	require.NoError(t, err)
	require.Len(t, attempted, 2)
	assert.Equal(t, requestcontext.SourceGoogleSubscription, attempted[0].Source)
	assert.Nil(t, attempted[1], "the retry must not reuse the Google sign-in")
	usage := managedSubscriptionUsageOf(ctx)
	assert.True(t, usage.GoogleSignInRetryServedPaid, "billing must see that router funding served the turn")
	assert.Nil(t, usage.GoogleSignInRetryCredentials)
}

func TestGoogleSubscriptionFailureAfterCommitIsNotRetried(t *testing.T) {
	ctx := requestcontext.WithCredentials(context.Background(), &requestcontext.Credentials{APIKey: []byte("google-oauth-token"), Source: requestcontext.SourceGoogleSubscription, OAuth: true})
	streamBroken := errors.New("stream broken")
	attempts := 0
	attempt := func(context.Context, router.Decision, dispatch.Upstream) error {
		attempts++
		return streamBroken
	}

	err := withGoogleSubscriptionPaidFallback(attempt, func() bool { return true })(ctx, router.Decision{Provider: providers.ProviderGoogle, Model: "gemini-3.8-flash"}, dispatch.Upstream{})

	require.ErrorIs(t, err, streamBroken)
	assert.Equal(t, 1, attempts)
}

func TestGoogleSubscriptionPaidFallback_CommittedRetryErrorRecordsPaidAttribution(t *testing.T) {
	t.Run("committed BYOK paid retry error records paid credentials and winning attribution", func(t *testing.T) {
		ctx := credentials.WithManagedSubscriptionUsage(context.Background())
		ctx = context.WithValue(ctx, credentials.ExternalAPIKeysContextKey{}, []*auth.ExternalAPIKey{{
			Provider:  providers.ProviderGoogle,
			Plaintext: []byte("sk-google-byok-paid"),
		}})
		googleSignIn := &requestcontext.Credentials{APIKey: []byte("google-oauth-token"), Source: requestcontext.SourceGoogleSubscription, OAuth: true}
		ctx = requestcontext.WithCredentials(ctx, googleSignIn)
		usage := managedSubscriptionUsageOf(ctx)
		require.NotNil(t, usage)
		usage.Served = true

		quotaExhausted := errors.New("cloud code quota exhausted")
		midStreamErr := errors.New("paid retry stream broken")
		hasCommitted := false
		var attempted []*requestcontext.Credentials
		attempt := func(actx context.Context, _ router.Decision, _ dispatch.Upstream) error {
			attempted = append(attempted, requestcontext.CredentialsFromContext(actx))
			if len(attempted) == 1 {
				return quotaExhausted
			}
			hasCommitted = true
			return midStreamErr
		}

		err := withGoogleSubscriptionPaidFallback(attempt, func() bool { return hasCommitted })(ctx, router.Decision{Provider: providers.ProviderGoogle, Model: "gemini-3.8-flash"}, dispatch.Upstream{})

		require.ErrorIs(t, err, midStreamErr)
		require.Len(t, attempted, 2)
		require.NotNil(t, attempted[0])
		assert.Equal(t, requestcontext.SourceGoogleSubscription, attempted[0].Source)
		require.NotNil(t, attempted[1])
		assert.Equal(t, requestcontext.SourceBYOK, attempted[1].Source)
		assert.True(t, usage.GoogleSignInRetryServedPaid, "committed paid retry failure must record paid retry attribution")
		assert.Same(t, attempted[1], usage.GoogleSignInRetryCredentials)

		recordAttemptWinningCredentials(ctx, ctx, true)
		assert.True(t, usage.Finished)
		assert.False(t, usage.Served)
		assert.Same(t, attempted[1], usage.WinningCredentials)
		assert.Same(t, attempted[1], credentials.CredentialsFromContext(ctx))
	})

	t.Run("committed router-funded paid retry error clears Google sign-in winning credentials", func(t *testing.T) {
		ctx := credentials.WithManagedSubscriptionUsage(context.Background())
		ctx = requestcontext.WithCredentials(ctx, &requestcontext.Credentials{APIKey: []byte("google-oauth-token"), Source: requestcontext.SourceGoogleSubscription, OAuth: true})
		usage := managedSubscriptionUsageOf(ctx)
		require.NotNil(t, usage)
		usage.Served = true
		usage.GoogleSignInRetryCredentials = &requestcontext.Credentials{Source: requestcontext.SourceBYOK, APIKey: []byte("sk-stale-google-retry")}

		quotaExhausted := errors.New("cloud code quota exhausted")
		midStreamErr := errors.New("router-funded stream broken")
		hasCommitted := false
		var attempted []*requestcontext.Credentials
		attempt := func(actx context.Context, _ router.Decision, _ dispatch.Upstream) error {
			attempted = append(attempted, requestcontext.CredentialsFromContext(actx))
			if len(attempted) == 1 {
				return quotaExhausted
			}
			hasCommitted = true
			return midStreamErr
		}

		err := withGoogleSubscriptionPaidFallback(attempt, func() bool { return hasCommitted })(ctx, router.Decision{Provider: providers.ProviderGoogle, Model: "gemini-3.8-flash"}, dispatch.Upstream{})

		require.ErrorIs(t, err, midStreamErr)
		require.Len(t, attempted, 2)
		assert.Nil(t, attempted[1])
		assert.True(t, usage.GoogleSignInRetryServedPaid)
		assert.Nil(t, usage.GoogleSignInRetryCredentials)

		recordAttemptWinningCredentials(ctx, ctx, true)
		assert.True(t, usage.Finished)
		assert.False(t, usage.Served)
		assert.Nil(t, usage.WinningCredentials)
		assert.Nil(t, credentials.CredentialsFromContext(ctx))
	})
}

func TestGoogleSubscriptionPaidFallback_UncommittedRetryErrorLeavesPaidAttributionUnset(t *testing.T) {
	ctx := credentials.WithManagedSubscriptionUsage(context.Background())
	ctx = context.WithValue(ctx, credentials.ExternalAPIKeysContextKey{}, []*auth.ExternalAPIKey{{
		Provider:  providers.ProviderGoogle,
		Plaintext: []byte("sk-google-byok-paid"),
	}})
	ctx = requestcontext.WithCredentials(ctx, &requestcontext.Credentials{APIKey: []byte("google-oauth-token"), Source: requestcontext.SourceGoogleSubscription, OAuth: true})
	usage := managedSubscriptionUsageOf(ctx)
	require.NotNil(t, usage)
	usage.GoogleSignInRetryServedPaid = true
	usage.GoogleSignInRetryCredentials = &requestcontext.Credentials{Source: requestcontext.SourceBYOK, APIKey: []byte("sk-stale-google-retry")}
	quotaExhausted := errors.New("cloud code quota exhausted")
	paidRejected := errors.New("paid retry rejected before output")
	attempts := 0
	attempt := func(context.Context, router.Decision, dispatch.Upstream) error {
		attempts++
		if attempts == 1 {
			return quotaExhausted
		}
		return paidRejected
	}

	err := withGoogleSubscriptionPaidFallback(attempt, func() bool { return false })(ctx, router.Decision{Provider: providers.ProviderGoogle, Model: "gemini-3.8-flash"}, dispatch.Upstream{})

	require.ErrorIs(t, err, paidRejected)
	assert.Equal(t, 2, attempts)
	assert.False(t, usage.GoogleSignInRetryServedPaid)
	assert.Nil(t, usage.GoogleSignInRetryCredentials)
}
