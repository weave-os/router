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
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/catalog"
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

func TestRedoEarlyStop_ClearsAndRestoresGoogleSignInRetryAttribution(t *testing.T) {
	staleGoogleCreds := &requestcontext.Credentials{Source: requestcontext.SourceBYOK, APIKey: []byte("sk-google-retry")}
	redoCreds := &requestcontext.Credentials{Source: requestcontext.SourceBYOK, APIKey: []byte("sk-openai-redo")}

	newHarness := func(dispatchFn func(ctx context.Context, target router.Decision, bindings []catalog.ProviderBinding, attempt dispatch.UpstreamAttempt) (int, error)) (context.Context, *credentials.ManagedSubscriptionUsage, dispatch.EarlyStopRedo) {
		ctx := credentials.WithManagedSubscriptionUsage(context.Background())
		usage := managedSubscriptionUsageOf(ctx)
		usage.GoogleSignInRetryServedPaid = true
		usage.GoogleSignInRetryCredentials = staleGoogleCreds
		usage.WinningCredentials = staleGoogleCreds
		usage.Finished = true

		rec := httptest.NewRecorder()
		prelude := dispatch.NewPreludeBuffer(rec)
		gate := dispatch.NewEarlyStopGate(prelude, slog.Default())
		gate.Observe(true)
		gate.WriteHeader(http.StatusOK)
		_, _ = gate.Write([]byte("event: message_stop\ndata: {}\n\n"))

		dec := router.Decision{Provider: providers.ProviderGoogle, Model: "gemini-3-flash"}
		bindings := []catalog.ProviderBinding{{Provider: providers.ProviderGoogle}}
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
			Target:  router.Decision{Provider: providers.ProviderOpenAI, Model: "gpt-5.4"},
			Build: func(ctx context.Context, target router.Decision) (dispatch.UpstreamAttempt, []catalog.ProviderBinding, string, dispatch.EffortResolution, context.Context, error) {
				redoCtx := context.WithValue(ctx, requestcontext.CredentialsContextKey{}, redoCreds)
				return nil, []catalog.ProviderBinding{{Provider: target.Provider}}, "redo", dispatch.EffortResolution{}, redoCtx, nil
			},
			Dispatch: dispatchFn,
			Served: &dispatch.EarlyStopServed{
				Decision: &dec, Bindings: &bindings, Marker: &marker, WinnerIdx: &winnerIdx,
				Extractor: &extractor, Summary: &summary, ReqStats: &reqStats, FastServed: &fastServed,
				Effort: &effort, SubscriptionStateWinnerProvider: &subWinner,
			},
		}
		return ctx, usage, redo
	}

	t.Run("non-Gemini redo clears stale Google retry fields before recordServed", func(t *testing.T) {
		var svc Service
		ctx, usage, redo := newHarness(func(redoCtx context.Context, target router.Decision, _ []catalog.ProviderBinding, _ dispatch.UpstreamAttempt) (int, error) {
			loop := &accountLoop{subscriptionAccounts: &subscriptionAccounts{s: &svc}, decision: target}
			loop.recordServed(redoCtx, redoCtx, redoCtx, leasedAccount{})
			return 0, nil
		})
		redone, err := svc.redoEarlyStop(ctx, redo)
		require.NoError(t, err)
		assert.True(t, redone)
		assert.False(t, usage.GoogleSignInRetryServedPaid)
		assert.Nil(t, usage.GoogleSignInRetryCredentials)
		assert.Same(t, redoCreds, usage.WinningCredentials, "non-Gemini redo must not be overwritten with stale Google retry credentials")
	})

	t.Run("uncommitted redo failure restores Google retry fields", func(t *testing.T) {
		var svc Service
		ctx, usage, redo := newHarness(func(context.Context, router.Decision, []catalog.ProviderBinding, dispatch.UpstreamAttempt) (int, error) {
			return -1, errors.New("upstream failed before output")
		})
		redone, err := svc.redoEarlyStop(ctx, redo)
		require.NoError(t, err)
		assert.False(t, redone)
		assert.True(t, usage.GoogleSignInRetryServedPaid)
		assert.Same(t, staleGoogleCreds, usage.GoogleSignInRetryCredentials)
		assert.Same(t, staleGoogleCreds, usage.WinningCredentials)
		assert.True(t, usage.Finished)
	})

	t.Run("committed redo failure records redoCtx winning credentials when dispatch skips accountLoop", func(t *testing.T) {
		var svc Service
		midStreamErr := errors.New("stream cut mid-flight")
		var prelude *dispatch.PreludeBuffer
		ctx, usage, redo := newHarness(func(context.Context, router.Decision, []catalog.ProviderBinding, dispatch.UpstreamAttempt) (int, error) {
			prelude.Seal()
			prelude.WriteHeader(http.StatusOK)
			_, _ = prelude.Write([]byte("event: content_block_delta\ndata: {}\n\n"))
			prelude.Flush()
			return 0, midStreamErr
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
