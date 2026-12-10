package credentials_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/requestcontext"
)

func TestManagedSubscriptionUsage_ClearSaveResetRestoreServed(t *testing.T) {
	var nilUsage *credentials.ManagedSubscriptionUsage
	nilUsage.ClearServed()
	nilUsage.ResetServed()
	nilUsage.RestoreServed(nilUsage.SaveServed())

	winning := &requestcontext.Credentials{Source: requestcontext.SourceSubscription, OAuth: true}
	googleRetry := &requestcontext.Credentials{Source: requestcontext.SourceBYOK, APIKey: []byte("sk-google-byok")}
	usage := &credentials.ManagedSubscriptionUsage{
		GoogleSignInRetryServedPaid:  true,
		GoogleSignInRetryCredentials: googleRetry,
		Served:                       true,
		SubscriptionAttempted:        true,
		CredentialSource:             requestcontext.SourceSubscription,
		OverageInUse:                 true,
		SubscriptionAccountID:        "seat-1",
		SubscriptionOwnerID:          "owner-1",
		SubscriptionTier:             auth.SubscriptionTierPersonal,
		IntendedModel:                "claude-haiku-4-5",
		Finished:                     true,
		WinningCredentials:           winning,
	}

	snap := usage.SaveServed()

	usage.ClearServed()
	assert.False(t, usage.Served)
	assert.Empty(t, usage.CredentialSource)
	assert.False(t, usage.OverageInUse)
	assert.Empty(t, usage.SubscriptionAccountID)
	assert.Empty(t, usage.SubscriptionOwnerID)
	assert.Empty(t, usage.SubscriptionTier)
	assert.True(t, usage.SubscriptionAttempted, "ClearServed must preserve attempt diagnostics")
	assert.Equal(t, "claude-haiku-4-5", usage.IntendedModel)
	assert.True(t, usage.Finished)
	assert.Equal(t, winning, usage.WinningCredentials)

	usage.ResetServed()
	assert.False(t, usage.Served)
	assert.False(t, usage.Finished)
	assert.Nil(t, usage.WinningCredentials)
	assert.False(t, usage.GoogleSignInRetryServedPaid, "ResetServed must clear GoogleSignInRetryServedPaid")
	assert.Nil(t, usage.GoogleSignInRetryCredentials, "ResetServed must clear GoogleSignInRetryCredentials")
	assert.Empty(t, usage.SubscriptionAccountID)
	assert.True(t, usage.SubscriptionAttempted)

	usage.RestoreServed(snap)
	assert.True(t, usage.Served)
	assert.Equal(t, requestcontext.SourceSubscription, usage.CredentialSource)
	assert.True(t, usage.OverageInUse)
	assert.Equal(t, "seat-1", usage.SubscriptionAccountID)
	assert.Equal(t, "owner-1", usage.SubscriptionOwnerID)
	assert.Equal(t, auth.SubscriptionTierPersonal, usage.SubscriptionTier)
	assert.True(t, usage.Finished)
	assert.Equal(t, winning, usage.WinningCredentials)
	assert.True(t, usage.GoogleSignInRetryServedPaid, "RestoreServed must restore GoogleSignInRetryServedPaid")
	assert.Equal(t, googleRetry, usage.GoogleSignInRetryCredentials, "RestoreServed must restore GoogleSignInRetryCredentials")
}
