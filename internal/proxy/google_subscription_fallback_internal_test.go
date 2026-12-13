package proxy

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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

// The paid retry is the attempt that streamed, so a client that leaves during
// it still leaves the turn on router funding.
func TestGoogleSubscriptionPaidRetryInterruptedByTheClientStaysOnRouterFunding(t *testing.T) {
	ctx, cancel := context.WithCancel(credentials.WithManagedSubscriptionUsage(context.Background()))
	defer cancel()
	ctx = requestcontext.WithCredentials(ctx, &requestcontext.Credentials{APIKey: []byte("google-oauth-token"), Source: requestcontext.SourceGoogleSubscription, OAuth: true})
	attempts := 0
	attempt := func(context.Context, router.Decision, dispatch.Upstream) error {
		attempts++
		if attempts == 1 {
			return errors.New("cloud code quota exhausted")
		}
		cancel()
		return context.Canceled
	}

	err := withGoogleSubscriptionPaidFallback(attempt, func() bool { return false })(ctx, router.Decision{Provider: providers.ProviderGoogle, Model: "gemini-3.8-flash"}, dispatch.Upstream{})

	require.ErrorIs(t, err, context.Canceled)
	assert.True(t, managedSubscriptionUsageOf(ctx).GoogleSignInRetryServedPaid, "billing must see that router funding served the interrupted turn")
}
