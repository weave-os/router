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
	"weave-os/router/internal/router/catalog"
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
		IntendedModel:                catalog.ModelIDClaudeHaiku45.String(),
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
	assert.Equal(t, catalog.ModelIDClaudeHaiku45.String(), usage.IntendedModel)
	assert.True(t, usage.Finished)
	assert.Same(t, winning, usage.WinningCredentials)
	assert.True(t, usage.GoogleSignInRetryServedPaid)
	assert.Same(t, googleRetry, usage.GoogleSignInRetryCredentials)
	assert.Equal(t, providers.SubscriptionPlanEnterprise, usage.ClaudeSubscriptionPlan)
	assert.Same(t, attemptedClaude, usage.AttemptedClaudeCredentials)
	assert.True(t, usage.ClaudePlanUnverified)
	assert.True(t, usage.ClaudeEnterpriseCapRefused)

	usage.ResetServed()
	assert.False(t, usage.Served)
	assert.Empty(t, usage.CredentialSource)
	assert.False(t, usage.OverageInUse)
	assert.Empty(t, usage.SubscriptionAccountID)
	assert.Empty(t, usage.SubscriptionOwnerID)
	assert.Empty(t, usage.SubscriptionTier)
	assert.False(t, usage.Finished)
	assert.Nil(t, usage.WinningCredentials)
	assert.False(t, usage.GoogleSignInRetryServedPaid, "ResetServed must clear GoogleSignInRetryServedPaid")
	assert.Nil(t, usage.GoogleSignInRetryCredentials, "ResetServed must clear GoogleSignInRetryCredentials")
	assert.True(t, usage.SubscriptionAttempted)
	assert.Equal(t, providers.SubscriptionPlanEnterprise, usage.ClaudeSubscriptionPlan, "ResetServed must preserve turn-level ClaudeSubscriptionPlan")
	assert.Same(t, attemptedClaude, usage.AttemptedClaudeCredentials, "ResetServed must preserve AttemptedClaudeCredentials")
	assert.True(t, usage.ClaudePlanUnverified, "ResetServed must preserve ClaudePlanUnverified")
	assert.True(t, usage.ClaudeEnterpriseCapRefused, "ResetServed must preserve ClaudeEnterpriseCapRefused")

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
	assert.Equal(t, providers.SubscriptionPlanEnterprise, usage.ClaudeSubscriptionPlan)
	assert.Same(t, attemptedClaude, usage.AttemptedClaudeCredentials)
	assert.True(t, usage.ClaudePlanUnverified)
	assert.True(t, usage.ClaudeEnterpriseCapRefused)
}

func newClaudePlanFundingBrokerage() *credentials.Brokerage {
	return &credentials.Brokerage{
		SubscriptionTransport: func(string) bool { return false },
		CallerPassthrough:     func(context.Context) bool { return false },
	}
}

// ResetServed clears served-seat and Google sign-in retry attribution before an
// early-stop redo, while intentionally preserving turn-level Claude plan
// diagnostics (ClaudeSubscriptionPlan, AttemptedClaudeCredentials,
// ClaudePlanUnverified, ClaudeEnterpriseCapRefused) so claude_enterprise_only
// and unverified-plan funding-isolation guards cannot be bypassed across redos.
func TestManagedSubscriptionUsage_ResetServedPreservesEnterpriseIsolation(t *testing.T) {
	brokerage := newClaudePlanFundingBrokerage()
	nonManagedTarget := inference.Target{Provider: providers.ProviderGoogle, CatalogID: catalog.ModelIDGemini31ProPreview.String()}
	googleBYOK := &requestcontext.Credentials{Source: requestcontext.SourceBYOK, APIKey: []byte("sk-google-byok")}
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
	usage.CredentialSource = requestcontext.SourceSubscription
	usage.SubscriptionAccountID = "seat-ent"
	usage.Finished = true
	usage.WinningCredentials = enterpriseSeat
	usage.GoogleSignInRetryServedPaid = true
	usage.GoogleSignInRetryCredentials = googleBYOK
	usage.ClaudeSubscriptionPlan = providers.SubscriptionPlanEnterprise
	usage.AttemptedClaudeCredentials = enterpriseSeat
	usage.ClaudeEnterpriseCapRefused = true

	redoCtx := credentials.ClearCredentials(ctx)
	require.ErrorIs(t, brokerage.AuthorizeFunding(redoCtx, redoCtx, nil, nonManagedTarget, "", ""), credentials.ErrClaudeEnterpriseSubscriptionUnavailable)
	require.ErrorIs(t, brokerage.AuthorizeFunding(redoCtx, redoCtx, googleBYOK, nonManagedTarget, "", ""), credentials.ErrClaudeEnterpriseSubscriptionUnavailable)

	snap := usage.SaveServed()
	usage.ResetServed()

	assert.False(t, usage.Served)
	assert.Empty(t, usage.CredentialSource)
	assert.Empty(t, usage.SubscriptionAccountID)
	assert.False(t, usage.Finished)
	assert.Nil(t, usage.WinningCredentials)
	assert.False(t, usage.GoogleSignInRetryServedPaid)
	assert.Nil(t, usage.GoogleSignInRetryCredentials)

	assert.Equal(t, providers.SubscriptionPlanEnterprise, credentials.ClaudeSubscriptionPlan(redoCtx))
	assert.True(t, credentials.ClaudeEnterpriseOnly(redoCtx))
	assert.True(t, credentials.ClaudeEnterpriseTurn(redoCtx))
	assert.True(t, credentials.ClaudeEnterpriseCapRescue(redoCtx))
	assert.Same(t, enterpriseSeat, usage.AttemptedClaudeCredentials)
	assert.True(t, usage.ClaudeEnterpriseCapRefused)
	require.ErrorIs(t, brokerage.AuthorizeFunding(redoCtx, redoCtx, nil, nonManagedTarget, "", ""), credentials.ErrClaudeEnterpriseSubscriptionUnavailable, "ResetServed must not allow Weave credits spillover for an enterprise-seat turn")
	require.ErrorIs(t, brokerage.AuthorizeFunding(redoCtx, redoCtx, googleBYOK, nonManagedTarget, "", ""), credentials.ErrClaudeEnterpriseSubscriptionUnavailable, "ResetServed must not allow BYOK spillover for an enterprise-seat turn")

	usage.RestoreServed(snap)

	assert.True(t, usage.Served)
	assert.Equal(t, requestcontext.SourceSubscription, usage.CredentialSource)
	assert.Equal(t, "seat-ent", usage.SubscriptionAccountID)
	assert.True(t, usage.Finished)
	assert.Same(t, enterpriseSeat, usage.WinningCredentials)
	assert.True(t, usage.GoogleSignInRetryServedPaid)
	assert.Same(t, googleBYOK, usage.GoogleSignInRetryCredentials)
	require.ErrorIs(t, brokerage.AuthorizeFunding(redoCtx, redoCtx, nil, nonManagedTarget, "", ""), credentials.ErrClaudeEnterpriseSubscriptionUnavailable)
}

func TestManagedSubscriptionUsage_ResetServedPreservesUnverifiedPlanIsolation(t *testing.T) {
	brokerage := newClaudePlanFundingBrokerage()
	nonManagedTarget := inference.Target{Provider: providers.ProviderGoogle, CatalogID: catalog.ModelIDGemini31ProPreview.String()}
	googleBYOK := &requestcontext.Credentials{Source: requestcontext.SourceBYOK, APIKey: []byte("sk-google-byok")}
	unknownSeat := &requestcontext.Credentials{
		Source:           requestcontext.SourceSubscription,
		OAuth:            true,
		APIKey:           []byte("sk-ant-oat01-unknown-seat"),
		SubscriptionPlan: providers.SubscriptionPlanUnknown,
	}

	ctx := credentials.WithManagedSubscriptionUsage(context.Background())
	usage, ok := ctx.Value(credentials.ManagedSubscriptionUsageContextKey{}).(*credentials.ManagedSubscriptionUsage)
	require.True(t, ok)
	require.NotNil(t, usage)
	usage.Served = true
	usage.SubscriptionAccountID = "seat-unknown"
	usage.Finished = true
	usage.WinningCredentials = unknownSeat
	usage.ClaudeSubscriptionPlan = providers.SubscriptionPlanUnknown
	usage.AttemptedClaudeCredentials = unknownSeat
	usage.ClaudePlanUnverified = true

	redoCtx := credentials.ClearCredentials(ctx)
	require.ErrorIs(t, brokerage.AuthorizeFunding(redoCtx, redoCtx, nil, nonManagedTarget, "", ""), credentials.ErrSubscriptionPoolUnavailable)
	require.ErrorIs(t, brokerage.AuthorizeFunding(redoCtx, redoCtx, googleBYOK, nonManagedTarget, "", ""), credentials.ErrSubscriptionPoolUnavailable)

	snap := usage.SaveServed()
	usage.ResetServed()

	assert.False(t, usage.Served)
	assert.Empty(t, usage.SubscriptionAccountID)
	assert.False(t, usage.Finished)
	assert.Nil(t, usage.WinningCredentials)

	assert.Equal(t, providers.SubscriptionPlanUnknown, credentials.ClaudeSubscriptionPlan(redoCtx))
	assert.True(t, usage.ClaudePlanUnverified)
	assert.Same(t, unknownSeat, usage.AttemptedClaudeCredentials)
	require.ErrorIs(t, brokerage.AuthorizeFunding(redoCtx, redoCtx, nil, nonManagedTarget, "", ""), credentials.ErrSubscriptionPoolUnavailable, "ResetServed must not allow Weave credits spillover while Claude plan is unverified")
	require.ErrorIs(t, brokerage.AuthorizeFunding(redoCtx, redoCtx, googleBYOK, nonManagedTarget, "", ""), credentials.ErrSubscriptionPoolUnavailable, "ResetServed must not allow BYOK spillover while Claude plan is unverified")

	usage.RestoreServed(snap)

	assert.True(t, usage.Served)
	assert.Equal(t, "seat-unknown", usage.SubscriptionAccountID)
	assert.True(t, usage.Finished)
	assert.Same(t, unknownSeat, usage.WinningCredentials)
	require.ErrorIs(t, brokerage.AuthorizeFunding(redoCtx, redoCtx, nil, nonManagedTarget, "", ""), credentials.ErrSubscriptionPoolUnavailable)
}

func TestManagedSubscriptionUsage_ResetServedAllowsVerifiedNonEnterprisePaidRedo(t *testing.T) {
	brokerage := newClaudePlanFundingBrokerage()
	nonManagedTarget := inference.Target{Provider: providers.ProviderGoogle, CatalogID: catalog.ModelIDGemini31ProPreview.String()}
	googleBYOK := &requestcontext.Credentials{Source: requestcontext.SourceBYOK, APIKey: []byte("sk-google-byok")}

	for _, plan := range []providers.SubscriptionPlan{providers.SubscriptionPlanPro, providers.SubscriptionPlanMax} {
		t.Run(string(plan), func(t *testing.T) {
			seat := &requestcontext.Credentials{
				Source:           requestcontext.SourceSubscription,
				OAuth:            true,
				APIKey:           []byte("sk-ant-oat01-" + string(plan) + "-seat"),
				SubscriptionPlan: plan,
			}
			ctx := credentials.WithManagedSubscriptionUsage(context.Background())
			ctx = context.WithValue(ctx, credentials.ClaudeSubscriptionTurnKey{}, true)
			usage, ok := ctx.Value(credentials.ManagedSubscriptionUsageContextKey{}).(*credentials.ManagedSubscriptionUsage)
			require.True(t, ok)
			require.NotNil(t, usage)
			usage.Served = true
			usage.CredentialSource = requestcontext.SourceSubscription
			usage.SubscriptionAccountID = "seat-" + string(plan)
			usage.Finished = true
			usage.WinningCredentials = seat
			usage.ClaudeSubscriptionPlan = plan
			usage.AttemptedClaudeCredentials = seat

			redoCtx := credentials.ClearCredentials(ctx)
			usage.ResetServed()

			assert.False(t, usage.Served)
			assert.Empty(t, usage.CredentialSource)
			assert.Empty(t, usage.SubscriptionAccountID)
			assert.False(t, usage.Finished)
			assert.Nil(t, usage.WinningCredentials)

			assert.Equal(t, plan, credentials.ClaudeSubscriptionPlan(redoCtx))
			assert.Same(t, seat, usage.AttemptedClaudeCredentials)
			assert.False(t, credentials.ClaudeEnterpriseOnly(redoCtx))
			assert.False(t, credentials.ClaudeEnterpriseTurn(redoCtx))
			assert.False(t, usage.ClaudePlanUnverified)
			require.NoError(t, brokerage.AuthorizeFunding(redoCtx, redoCtx, nil, nonManagedTarget, "", ""))
			require.NoError(t, brokerage.AuthorizeFunding(redoCtx, redoCtx, googleBYOK, nonManagedTarget, "", ""))
		})
	}
}
