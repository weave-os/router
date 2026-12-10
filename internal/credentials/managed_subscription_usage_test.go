package credentials_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/inference"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
)

func TestManagedSubscriptionUsage_ClearSaveResetRestoreServed(t *testing.T) {
	var nilUsage *credentials.ManagedSubscriptionUsage
	nilUsage.ClearServed()
	nilUsage.ResetServed()
	nilUsage.RestoreServed(nilUsage.SaveServed())

	winning := &requestcontext.Credentials{Source: requestcontext.SourceSubscription, OAuth: true}
	googleRetry := &requestcontext.Credentials{Source: requestcontext.SourceBYOK, APIKey: []byte("sk-google-byok")}
	attemptedClaude := &requestcontext.Credentials{
		Source:           requestcontext.SourceSubscription,
		OAuth:            true,
		APIKey:           []byte("sk-ant-oat01-enterprise-seat"),
		SubscriptionPlan: providers.SubscriptionPlanEnterprise,
	}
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
		ClaudeSubscriptionPlan:       providers.SubscriptionPlanEnterprise,
		AttemptedClaudeCredentials:   attemptedClaude,
		ClaudePlanUnverified:         true,
		ClaudeEnterpriseCapRefused:   true,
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
	assert.Same(t, winning, usage.WinningCredentials)
	assert.Equal(t, providers.SubscriptionPlanEnterprise, usage.ClaudeSubscriptionPlan)
	assert.Same(t, attemptedClaude, usage.AttemptedClaudeCredentials)
	assert.True(t, usage.ClaudePlanUnverified)
	assert.True(t, usage.ClaudeEnterpriseCapRefused)

	usage.ResetServed()
	assert.False(t, usage.Served)
	assert.False(t, usage.Finished)
	assert.Nil(t, usage.WinningCredentials)
	assert.False(t, usage.GoogleSignInRetryServedPaid, "ResetServed must clear GoogleSignInRetryServedPaid")
	assert.Nil(t, usage.GoogleSignInRetryCredentials, "ResetServed must clear GoogleSignInRetryCredentials")
	assert.Empty(t, usage.ClaudeSubscriptionPlan, "ResetServed must clear ClaudeSubscriptionPlan")
	assert.Nil(t, usage.AttemptedClaudeCredentials, "ResetServed must clear AttemptedClaudeCredentials")
	assert.False(t, usage.ClaudePlanUnverified, "ResetServed must clear ClaudePlanUnverified")
	assert.False(t, usage.ClaudeEnterpriseCapRefused, "ResetServed must clear ClaudeEnterpriseCapRefused")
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
	assert.Same(t, winning, usage.WinningCredentials)
	assert.True(t, usage.GoogleSignInRetryServedPaid, "RestoreServed must restore GoogleSignInRetryServedPaid")
	assert.Same(t, googleRetry, usage.GoogleSignInRetryCredentials, "RestoreServed must restore GoogleSignInRetryCredentials")
	assert.Equal(t, providers.SubscriptionPlanEnterprise, usage.ClaudeSubscriptionPlan, "RestoreServed must restore ClaudeSubscriptionPlan")
	assert.Same(t, attemptedClaude, usage.AttemptedClaudeCredentials, "RestoreServed must restore AttemptedClaudeCredentials")
	assert.True(t, usage.ClaudePlanUnverified, "RestoreServed must restore ClaudePlanUnverified")
	assert.True(t, usage.ClaudeEnterpriseCapRefused, "RestoreServed must restore ClaudeEnterpriseCapRefused")
}

func TestManagedSubscriptionUsage_ResetServedClearsClaudePlanAndRestoresOnFailure(t *testing.T) {
	brokerage := &credentials.Brokerage{
		SubscriptionTransport: func(string) bool { return false },
		CallerPassthrough:     func(context.Context) bool { return false },
	}
	nonManagedTarget := inference.Target{Provider: providers.ProviderGoogle, CatalogID: "gemini-2.5-pro"}

	t.Run("discarded managed Claude Enterprise seat does not bind non-managed redo", func(t *testing.T) {
		enterpriseSeat := &requestcontext.Credentials{
			Source:           requestcontext.SourceSubscription,
			OAuth:            true,
			APIKey:           []byte("sk-ant-oat01-enterprise-seat"),
			SubscriptionPlan: providers.SubscriptionPlanEnterprise,
		}
		ctx := credentials.WithManagedSubscriptionUsage(context.Background())
		ctx = context.WithValue(ctx, credentials.ClaudeSubscriptionTurnKey{}, true)
		ctx = context.WithValue(ctx, credentials.ExternalAPIKeysContextKey{}, []*auth.ExternalAPIKey{{
			Provider:  providers.ProviderAnthropic,
			Plaintext: []byte("sk-ant-byok"),
		}})
		usage, ok := ctx.Value(credentials.ManagedSubscriptionUsageContextKey{}).(*credentials.ManagedSubscriptionUsage)
		require.True(t, ok)
		require.NotNil(t, usage)
		usage.Served = true
		usage.Finished = true
		usage.WinningCredentials = enterpriseSeat
		usage.ClaudeSubscriptionPlan = providers.SubscriptionPlanEnterprise
		usage.AttemptedClaudeCredentials = enterpriseSeat
		usage.ClaudePlanUnverified = true
		usage.ClaudeEnterpriseCapRefused = true

		redoCtx := credentials.ClearCredentials(ctx)
		require.Equal(t, providers.SubscriptionPlanEnterprise, credentials.ClaudeSubscriptionPlan(redoCtx))
		require.True(t, credentials.ClaudeEnterpriseOnly(redoCtx))
		require.True(t, credentials.ClaudeEnterpriseTurn(redoCtx))
		require.True(t, credentials.ClaudeEnterpriseCapRescue(redoCtx))
		require.ErrorIs(t, brokerage.AuthorizeFunding(redoCtx, redoCtx, nil, nonManagedTarget, "", ""), credentials.ErrClaudeEnterpriseSubscriptionUnavailable)

		snap := usage.SaveServed()
		usage.ResetServed()

		assert.Empty(t, credentials.ClaudeSubscriptionPlan(redoCtx))
		assert.False(t, credentials.ClaudeEnterpriseOnly(redoCtx))
		assert.False(t, credentials.ClaudeEnterpriseTurn(redoCtx))
		assert.False(t, credentials.ClaudeEnterpriseCapRescue(redoCtx))
		assert.Nil(t, usage.AttemptedClaudeCredentials)
		assert.False(t, usage.ClaudePlanUnverified)
		assert.False(t, usage.ClaudeEnterpriseCapRefused)
		require.NoError(t, brokerage.AuthorizeFunding(redoCtx, redoCtx, nil, nonManagedTarget, "", ""))

		usage.RestoreServed(snap)

		assert.Equal(t, providers.SubscriptionPlanEnterprise, credentials.ClaudeSubscriptionPlan(redoCtx))
		assert.True(t, credentials.ClaudeEnterpriseOnly(redoCtx))
		assert.True(t, credentials.ClaudeEnterpriseTurn(redoCtx))
		assert.True(t, credentials.ClaudeEnterpriseCapRescue(redoCtx))
		assert.Same(t, enterpriseSeat, usage.AttemptedClaudeCredentials)
		assert.True(t, usage.ClaudePlanUnverified)
		assert.True(t, usage.ClaudeEnterpriseCapRefused)
		require.ErrorIs(t, brokerage.AuthorizeFunding(redoCtx, redoCtx, nil, nonManagedTarget, "", ""), credentials.ErrClaudeEnterpriseSubscriptionUnavailable)
	})

	t.Run("unverified Claude plan does not block non-managed redo and restores on failure", func(t *testing.T) {
		ctx := credentials.WithManagedSubscriptionUsage(context.Background())
		usage, ok := ctx.Value(credentials.ManagedSubscriptionUsageContextKey{}).(*credentials.ManagedSubscriptionUsage)
		require.True(t, ok)
		require.NotNil(t, usage)
		usage.ClaudeSubscriptionPlan = providers.SubscriptionPlanUnknown
		usage.ClaudePlanUnverified = true

		require.ErrorIs(t, brokerage.AuthorizeFunding(ctx, ctx, nil, nonManagedTarget, "", ""), credentials.ErrSubscriptionPoolUnavailable)

		snap := usage.SaveServed()
		usage.ResetServed()

		assert.Empty(t, credentials.ClaudeSubscriptionPlan(ctx))
		assert.False(t, usage.ClaudePlanUnverified)
		require.NoError(t, brokerage.AuthorizeFunding(ctx, ctx, nil, nonManagedTarget, "", ""))

		usage.RestoreServed(snap)

		assert.Equal(t, providers.SubscriptionPlanUnknown, credentials.ClaudeSubscriptionPlan(ctx))
		assert.True(t, usage.ClaudePlanUnverified)
		require.ErrorIs(t, brokerage.AuthorizeFunding(ctx, ctx, nil, nonManagedTarget, "", ""), credentials.ErrSubscriptionPoolUnavailable)
	})
}
