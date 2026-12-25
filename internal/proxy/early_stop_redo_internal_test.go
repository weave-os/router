package proxy

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/credentials"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/inference"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/subscriptionlane"
	"weave-os/router/internal/telemetry"
	"weave-os/router/internal/translate"
)

func TestHigherTierCandidates_TopTierFirst(t *testing.T) {
	got := higherTierCandidates(catalog.TierLow,
		[]string{"claude-haiku-4-5", "claude-sonnet-4-6", "claude-opus-4-6", "claude-opus-4-7"},
		map[string]float32{"claude-opus-4-6": 0.9, "claude-opus-4-7": 0.4, "claude-sonnet-4-6": 0.99})
	assert.Equal(t, []string{"claude-opus-4-6", "claude-opus-4-7", "claude-sonnet-4-6"}, got)
	assert.Empty(t, higherTierCandidates(catalog.TierHigh, []string{"claude-haiku-4-5", "claude-opus-4-7"}, nil))
}

func TestLowerTierCandidates(t *testing.T) {
	assert.Equal(t, []string{"claude-haiku-4-5", "claude-sonnet-4-6"},
		lowerTierCandidates("claude-opus-4-7", []string{"claude-haiku-4-5", "claude-sonnet-4-6", "claude-opus-4-6", "claude-opus-4-7"}))
}

type earlyStopRedoHarnessConfig struct {
	initial   router.Decision
	target    router.Decision
	redoCreds *requestcontext.Credentials
	seedUsage func(*credentials.ManagedSubscriptionUsage)
	dispatch  func(ctx context.Context, target router.Decision, bindings []catalog.ProviderBinding, attempt dispatch.UpstreamAttempt) (int, error)
}

func newEarlyStopRedoHarness(ctx context.Context, cfg earlyStopRedoHarnessConfig) (context.Context, *credentials.ManagedSubscriptionUsage, dispatch.EarlyStopRedo) {
	ctx = credentials.WithManagedSubscriptionUsage(ctx)
	usage := managedSubscriptionUsageOf(ctx)
	if cfg.seedUsage != nil {
		cfg.seedUsage(usage)
	}

	rec := httptest.NewRecorder()
	prelude := dispatch.NewPreludeBuffer(rec)
	gate := dispatch.NewEarlyStopGate(prelude, slog.Default())
	gate.Observe(true)
	gate.WriteHeader(http.StatusOK)
	_, _ = gate.Write([]byte("event: message_stop\ndata: {}\n\n"))

	dec := cfg.initial
	bindings := []catalog.ProviderBinding{{Provider: dec.Provider}}
	marker := ""
	winnerIdx := 0
	var extractor *telemetry.UsageExtractor
	var summary translate.ResponseSummary
	var reqStats providers.RequestMutationStats
	var fastServed bool
	var effort dispatch.EffortResolution
	var subWinner string

	redo := dispatch.EarlyStopRedo{
		Gate:    gate,
		Prelude: prelude,
		Header:  rec.Header(),
		Log:     slog.Default(),
		Target:  cfg.target,
		Build: func(ctx context.Context, target router.Decision) (dispatch.UpstreamAttempt, []catalog.ProviderBinding, string, dispatch.EffortResolution, context.Context, error) {
			redoCtx := context.WithValue(ctx, requestcontext.CredentialsContextKey{}, cfg.redoCreds)
			return nil, []catalog.ProviderBinding{{Provider: target.Provider}}, "redo", dispatch.EffortResolution{}, redoCtx, nil
		},
		Dispatch: cfg.dispatch,
		Served: &dispatch.EarlyStopServed{
			Decision: &dec, Bindings: &bindings, Marker: &marker, WinnerIdx: &winnerIdx,
			Extractor: &extractor, Summary: &summary, ReqStats: &reqStats, FastServed: &fastServed,
			Effort: &effort, SubscriptionStateWinnerProvider: &subWinner,
		},
	}
	return ctx, usage, redo
}

func TestRedoEarlyStop_ClearsAndRestoresGoogleSignInRetryAttribution(t *testing.T) {
	staleGoogleCreds := &requestcontext.Credentials{Source: requestcontext.SourceBYOK, APIKey: []byte("sk-google-retry")}
	redoCreds := &requestcontext.Credentials{Source: requestcontext.SourceBYOK, APIKey: []byte("sk-openai-redo")}
	seedGoogleRetry := func(usage *credentials.ManagedSubscriptionUsage) {
		usage.GoogleSignInRetryServedPaid = true
		usage.GoogleSignInRetryCredentials = staleGoogleCreds
		usage.WinningCredentials = staleGoogleCreds
		usage.Served = true
		usage.Finished = true
	}
	initial := router.Decision{Provider: providers.ProviderGoogle, Model: catalog.ModelIDGemini31ProPreview.String()}
	target := router.Decision{Provider: providers.ProviderOpenAI, Model: catalog.ModelIDGPT55.String()}

	t.Run("non-Gemini redo clears stale Google retry fields before recordServed", func(t *testing.T) {
		var svc Service
		ctx, usage, redo := newEarlyStopRedoHarness(context.Background(), earlyStopRedoHarnessConfig{
			initial:   initial,
			target:    target,
			redoCreds: redoCreds,
			seedUsage: seedGoogleRetry,
			dispatch: func(redoCtx context.Context, target router.Decision, _ []catalog.ProviderBinding, _ dispatch.UpstreamAttempt) (int, error) {
				loop := &accountLoop{subscriptionAccounts: &subscriptionAccounts{s: &svc}, decision: target}
				loop.recordServed(redoCtx, redoCtx, redoCtx, leasedAccount{})
				return 0, nil
			},
		})
		redone, err := svc.redoEarlyStop(ctx, redo)
		require.NoError(t, err)
		assert.True(t, redone)
		assert.False(t, usage.Served)
		assert.False(t, usage.GoogleSignInRetryServedPaid)
		assert.Nil(t, usage.GoogleSignInRetryCredentials)
		assert.Same(t, redoCreds, usage.WinningCredentials, "non-Gemini redo must not be overwritten with stale Google retry credentials")
	})

	t.Run("uncommitted redo failure restores Google retry fields", func(t *testing.T) {
		var svc Service
		ctx, usage, redo := newEarlyStopRedoHarness(context.Background(), earlyStopRedoHarnessConfig{
			initial:   initial,
			target:    target,
			redoCreds: redoCreds,
			seedUsage: seedGoogleRetry,
			dispatch: func(context.Context, router.Decision, []catalog.ProviderBinding, dispatch.UpstreamAttempt) (int, error) {
				return -1, errors.New("upstream failed before output")
			},
		})
		redone, err := svc.redoEarlyStop(ctx, redo)
		require.NoError(t, err)
		assert.False(t, redone)
		assert.True(t, usage.Served)
		assert.True(t, usage.GoogleSignInRetryServedPaid)
		assert.Same(t, staleGoogleCreds, usage.GoogleSignInRetryCredentials)
		assert.Same(t, staleGoogleCreds, usage.WinningCredentials)
		assert.True(t, usage.Finished)
	})

	t.Run("committed redo failure records redoCtx winning credentials when dispatch skips accountLoop", func(t *testing.T) {
		var svc Service
		midStreamErr := errors.New("stream cut mid-flight")
		var prelude *dispatch.PreludeBuffer
		ctx, usage, redo := newEarlyStopRedoHarness(context.Background(), earlyStopRedoHarnessConfig{
			initial:   initial,
			target:    target,
			redoCreds: redoCreds,
			seedUsage: seedGoogleRetry,
			dispatch: func(context.Context, router.Decision, []catalog.ProviderBinding, dispatch.UpstreamAttempt) (int, error) {
				prelude.Seal()
				prelude.WriteHeader(http.StatusOK)
				_, _ = prelude.Write([]byte("event: content_block_delta\ndata: {}\n\n"))
				prelude.Flush()
				return 0, midStreamErr
			},
		})
		prelude = redo.Prelude
		redone, err := svc.redoEarlyStop(ctx, redo)
		require.ErrorIs(t, err, midStreamErr)
		assert.False(t, redone)
		assert.True(t, usage.Finished)
		assert.False(t, usage.Served)
		assert.False(t, usage.GoogleSignInRetryServedPaid)
		assert.Nil(t, usage.GoogleSignInRetryCredentials)
		assert.Same(t, redoCreds, usage.WinningCredentials)
	})
}

func newEarlyStopFundingBrokerage() *credentials.Brokerage {
	return &credentials.Brokerage{
		SubscriptionTransport: func(string) bool { return false },
		CallerPassthrough:     func(context.Context) bool { return false },
	}
}

func TestRedoEarlyStop_PreservesClaudeEnterpriseIsolation(t *testing.T) {
	var svc Service
	brokerage := newEarlyStopFundingBrokerage()
	claudeInitial := router.Decision{Provider: providers.ProviderAnthropic, Model: catalog.ModelIDClaudeHaiku45.String()}
	openaiTarget := router.Decision{Provider: providers.ProviderOpenAI, Model: catalog.ModelIDGPT55.String()}
	redoCreds := &requestcontext.Credentials{Source: requestcontext.SourceBYOK, APIKey: []byte("sk-paid-redo")}
	enterpriseSeat := &requestcontext.Credentials{
		Source:           requestcontext.SourceSubscription,
		OAuth:            true,
		APIKey:           []byte("sk-ant-oat01-enterprise-seat"),
		SubscriptionPlan: providers.SubscriptionPlanEnterprise,
	}

	baseCtx := credentials.WithClaudeEnterpriseTurn(context.Background(), claudeInitial)
	ctx, usage, redo := newEarlyStopRedoHarness(baseCtx, earlyStopRedoHarnessConfig{
		initial:   claudeInitial,
		target:    openaiTarget,
		redoCreds: redoCreds,
		seedUsage: func(usage *credentials.ManagedSubscriptionUsage) {
			usage.Served = true
			usage.CredentialSource = requestcontext.SourceSubscription
			usage.SubscriptionAccountID = "seat-ent"
			usage.Finished = true
			usage.WinningCredentials = enterpriseSeat
			usage.ClaudeSubscriptionPlan = providers.SubscriptionPlanEnterprise
			usage.AttemptedClaudeCredentials = enterpriseSeat
		},
		dispatch: func(redoCtx context.Context, target router.Decision, _ []catalog.ProviderBinding, _ dispatch.UpstreamAttempt) (int, error) {
			gotUsage := managedSubscriptionUsageOf(redoCtx)
			require.NotNil(t, gotUsage)
			assert.False(t, gotUsage.Served)
			assert.Empty(t, gotUsage.CredentialSource)
			assert.Empty(t, gotUsage.SubscriptionAccountID)
			assert.False(t, gotUsage.Finished)
			assert.Nil(t, gotUsage.WinningCredentials)

			assert.Equal(t, providers.SubscriptionPlanEnterprise, credentials.ClaudeSubscriptionPlan(redoCtx))
			assert.True(t, credentials.ClaudeEnterpriseOnly(redoCtx))
			assert.True(t, credentials.ClaudeEnterpriseTurn(redoCtx))
			assert.Equal(t, subscriptionlane.EnterpriseSeat, paidFallbackBinding(redoCtx))
			assert.True(t, paidAttemptForbidden(redoCtx, redoCreds))
			assert.Same(t, enterpriseSeat, gotUsage.AttemptedClaudeCredentials)

			authErr := brokerage.AuthorizeFunding(redoCtx, redoCtx, redoCreds, inference.Target{Provider: target.Provider, CatalogID: target.Model}, "", "")
			require.ErrorIs(t, authErr, credentials.ErrClaudeEnterpriseSubscriptionUnavailable)
			return -1, authErr
		},
	})
	require.True(t, credentials.ClaudeEnterpriseOnly(ctx))
	require.Equal(t, subscriptionlane.EnterpriseSeat, paidFallbackBinding(ctx))

	redone, err := svc.redoEarlyStop(ctx, redo)
	require.NoError(t, err)
	assert.False(t, redone)
	assert.True(t, usage.Served)
	assert.Equal(t, requestcontext.SourceSubscription, usage.CredentialSource)
	assert.Equal(t, "seat-ent", usage.SubscriptionAccountID)
	assert.True(t, usage.Finished)
	assert.Same(t, enterpriseSeat, usage.WinningCredentials)
	assert.Equal(t, providers.SubscriptionPlanEnterprise, credentials.ClaudeSubscriptionPlan(ctx))
	assert.True(t, credentials.ClaudeEnterpriseOnly(ctx))
	assert.True(t, credentials.ClaudeEnterpriseTurn(ctx))
	assert.Equal(t, subscriptionlane.EnterpriseSeat, paidFallbackBinding(ctx))
	assert.Same(t, enterpriseSeat, usage.AttemptedClaudeCredentials)
}

func TestRedoEarlyStop_PreservesUnverifiedClaudePlanIsolation(t *testing.T) {
	var svc Service
	brokerage := newEarlyStopFundingBrokerage()
	claudeInitial := router.Decision{Provider: providers.ProviderAnthropic, Model: catalog.ModelIDClaudeHaiku45.String()}
	googleTarget := router.Decision{Provider: providers.ProviderGoogle, Model: catalog.ModelIDGemini31ProPreview.String()}
	redoCreds := &requestcontext.Credentials{Source: requestcontext.SourceBYOK, APIKey: []byte("sk-paid-redo")}
	unknownSeat := &requestcontext.Credentials{
		Source:           requestcontext.SourceSubscription,
		OAuth:            true,
		APIKey:           []byte("sk-ant-oat01-unknown-seat"),
		SubscriptionPlan: providers.SubscriptionPlanUnknown,
	}

	baseCtx := credentials.WithClaudeEnterpriseTurn(context.Background(), claudeInitial)
	ctx, usage, redo := newEarlyStopRedoHarness(baseCtx, earlyStopRedoHarnessConfig{
		initial:   claudeInitial,
		target:    googleTarget,
		redoCreds: redoCreds,
		seedUsage: func(usage *credentials.ManagedSubscriptionUsage) {
			usage.Served = true
			usage.SubscriptionAccountID = "seat-unknown"
			usage.Finished = true
			usage.WinningCredentials = unknownSeat
			usage.ClaudeSubscriptionPlan = providers.SubscriptionPlanUnknown
			usage.AttemptedClaudeCredentials = unknownSeat
			usage.ClaudePlanUnverified = true
		},
		dispatch: func(redoCtx context.Context, target router.Decision, _ []catalog.ProviderBinding, _ dispatch.UpstreamAttempt) (int, error) {
			gotUsage := managedSubscriptionUsageOf(redoCtx)
			require.NotNil(t, gotUsage)
			assert.False(t, gotUsage.Served)
			assert.Empty(t, gotUsage.SubscriptionAccountID)
			assert.False(t, gotUsage.Finished)
			assert.Nil(t, gotUsage.WinningCredentials)

			assert.Equal(t, providers.SubscriptionPlanUnknown, credentials.ClaudeSubscriptionPlan(redoCtx))
			assert.True(t, gotUsage.ClaudePlanUnverified)
			assert.Same(t, unknownSeat, gotUsage.AttemptedClaudeCredentials)

			authErr := brokerage.AuthorizeFunding(redoCtx, redoCtx, redoCreds, inference.Target{Provider: target.Provider, CatalogID: target.Model}, "", "")
			require.ErrorIs(t, authErr, credentials.ErrSubscriptionPoolUnavailable)
			return -1, authErr
		},
	})

	redone, err := svc.redoEarlyStop(ctx, redo)
	require.NoError(t, err)
	assert.False(t, redone)
	assert.True(t, usage.Served)
	assert.Equal(t, "seat-unknown", usage.SubscriptionAccountID)
	assert.True(t, usage.Finished)
	assert.Same(t, unknownSeat, usage.WinningCredentials)
	assert.Equal(t, providers.SubscriptionPlanUnknown, credentials.ClaudeSubscriptionPlan(ctx))
	assert.True(t, usage.ClaudePlanUnverified)
	assert.Same(t, unknownSeat, usage.AttemptedClaudeCredentials)
}

func TestRedoEarlyStop_VerifiedNonEnterpriseClaudeSeatAllowsPaidRedo(t *testing.T) {
	brokerage := newEarlyStopFundingBrokerage()
	claudeInitial := router.Decision{Provider: providers.ProviderAnthropic, Model: catalog.ModelIDClaudeHaiku45.String()}
	googleTarget := router.Decision{Provider: providers.ProviderGoogle, Model: catalog.ModelIDGemini31ProPreview.String()}
	redoCreds := &requestcontext.Credentials{Source: requestcontext.SourceBYOK, APIKey: []byte("sk-paid-redo")}

	for _, plan := range []providers.SubscriptionPlan{providers.SubscriptionPlanPro, providers.SubscriptionPlanMax} {
		t.Run(string(plan), func(t *testing.T) {
			var svc Service
			seat := &requestcontext.Credentials{
				Source:           requestcontext.SourceSubscription,
				OAuth:            true,
				APIKey:           []byte("sk-ant-oat01-" + string(plan) + "-seat"),
				SubscriptionPlan: plan,
			}
			baseCtx := credentials.WithClaudeEnterpriseTurn(context.Background(), claudeInitial)
			ctx, usage, redo := newEarlyStopRedoHarness(baseCtx, earlyStopRedoHarnessConfig{
				initial:   claudeInitial,
				target:    googleTarget,
				redoCreds: redoCreds,
				seedUsage: func(usage *credentials.ManagedSubscriptionUsage) {
					usage.Served = true
					usage.CredentialSource = requestcontext.SourceSubscription
					usage.SubscriptionAccountID = "seat-" + string(plan)
					usage.Finished = true
					usage.WinningCredentials = seat
					usage.ClaudeSubscriptionPlan = plan
					usage.AttemptedClaudeCredentials = seat
				},
				dispatch: func(redoCtx context.Context, target router.Decision, _ []catalog.ProviderBinding, _ dispatch.UpstreamAttempt) (int, error) {
					gotUsage := managedSubscriptionUsageOf(redoCtx)
					require.NotNil(t, gotUsage)
					assert.False(t, gotUsage.Served)
					assert.Empty(t, gotUsage.CredentialSource)
					assert.Empty(t, gotUsage.SubscriptionAccountID)
					assert.False(t, gotUsage.Finished)
					assert.Nil(t, gotUsage.WinningCredentials)

					assert.Equal(t, plan, credentials.ClaudeSubscriptionPlan(redoCtx))
					assert.False(t, credentials.ClaudeEnterpriseOnly(redoCtx))
					assert.False(t, credentials.ClaudeEnterpriseTurn(redoCtx))
					assert.Equal(t, subscriptionlane.Unbound, paidFallbackBinding(redoCtx))
					assert.False(t, paidAttemptForbidden(redoCtx, redoCreds))
					require.NoError(t, brokerage.AuthorizeFunding(redoCtx, redoCtx, redoCreds, inference.Target{Provider: target.Provider, CatalogID: target.Model}, "", ""))
					return 0, nil
				},
			})

			redone, err := svc.redoEarlyStop(ctx, redo)
			require.NoError(t, err)
			assert.True(t, redone)
			assert.False(t, usage.Served)
			assert.Empty(t, usage.CredentialSource)
			assert.Empty(t, usage.SubscriptionAccountID)
			assert.True(t, usage.Finished)
			assert.Same(t, redoCreds, usage.WinningCredentials)
			assert.Equal(t, plan, credentials.ClaudeSubscriptionPlan(ctx))
			assert.False(t, credentials.ClaudeEnterpriseOnly(ctx))
			assert.Equal(t, subscriptionlane.Unbound, paidFallbackBinding(ctx))
		})
	}
}
