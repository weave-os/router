package dispatch_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/inference"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/catalog"
)

var errPoolExhausted = errors.New("subscription pool exhausted")

type fakeCoverage struct {
	stateModels       bool
	covered           bool
	paidForbidden     bool
	attempts          int
	apiOnlyEntered    bool
	intendedModel     string
	eligibilityErr    error
	mayTryAlternative func(error) bool
	mayTryCheckedErrs []error
}

func (c *fakeCoverage) Begin(ctx context.Context, _ dispatch.FailoverInputs) context.Context {
	return ctx
}
func (c *fakeCoverage) StateModelsEnabled(context.Context) bool         { return c.stateModels }
func (c *fakeCoverage) CoversWhenInactive(context.Context, string) bool { return c.covered }
func (c *fakeCoverage) OverflowEnabled(context.Context) bool            { return false }
func (c *fakeCoverage) AttemptOnly(context.Context) bool                { return false }
func (c *fakeCoverage) APIOnly(context.Context) bool                    { return false }
func (c *fakeCoverage) WithAttempt(ctx context.Context) context.Context {
	c.attempts++
	return ctx
}
func (c *fakeCoverage) WithAPIOnly(ctx context.Context) context.Context {
	c.apiOnlyEntered = true
	return ctx
}
func (c *fakeCoverage) PaidFallbackForbidden(context.Context) bool { return c.paidForbidden }
func (c *fakeCoverage) RotationBudgetSpent(context.Context) bool   { return false }
func (c *fakeCoverage) NoteIntendedModel(_ context.Context, model string) {
	c.intendedModel = model
}
func (c *fakeCoverage) EligibilityRefusal(context.Context, string) error { return c.eligibilityErr }
func (c *fakeCoverage) PoolExhausted(context.Context) error              { return errPoolExhausted }
func (c *fakeCoverage) MayTryAlternative(_ context.Context, _ router.Decision, err error) bool {
	c.mayTryCheckedErrs = append(c.mayTryCheckedErrs, err)
	if c.mayTryAlternative == nil {
		return err != nil
	}
	return c.mayTryAlternative(err)
}

type fakeFallbackCredentials struct {
	resolved []string
	cleared  int
}

func (f *fakeFallbackCredentials) ResolveCredentials(ctx context.Context, provider, _ string, _ http.Header) context.Context {
	f.resolved = append(f.resolved, provider)
	return ctx
}
func (f *fakeFallbackCredentials) ClearCredentials(ctx context.Context) context.Context {
	f.cleared++
	return ctx
}
func (f *fakeFallbackCredentials) InjectCredentials(ctx context.Context, _, _ string) context.Context {
	return ctx
}

type noBindings struct{}

func (noBindings) ResolveBindingsForDispatch(context.Context, router.Decision) []catalog.ProviderBinding {
	return nil
}

func fallbackWith(coverage *fakeCoverage, creds *fakeFallbackCredentials) dispatch.Fallback {
	return dispatch.Fallback{Coverage: coverage, Credentials: creds, Bindings: noBindings{}}
}

func TestFallbackRefusesDispatchWithoutPurpose(t *testing.T) {
	_, err := fallbackWith(&fakeCoverage{}, &fakeFallbackCredentials{}).Dispatch(context.Background(), dispatch.FailoverInputs{})
	require.ErrorIs(t, err, dispatch.ErrDispatchWithoutPurpose)
}

func TestFallbackRefusesModelOutsideInactiveSubscriptionCoverage(t *testing.T) {
	_, err := fallbackWith(&fakeCoverage{stateModels: true}, &fakeFallbackCredentials{}).Dispatch(context.Background(), dispatch.FailoverInputs{})
	require.ErrorIs(t, err, router.ErrAllowlistEmptiesPool)
}

func TestFallbackFlushesForcedModelWithoutBindings(t *testing.T) {
	var flushed error
	in := dispatch.FailoverInputs{
		Purpose:         inference.Purpose("messages"),
		InitialDecision: router.Decision{Model: "model-a", Provider: "provider-a", Reason: router.ReasonUserForceModel},
		Writer:          httptest.NewRecorder(),
		FlushErr:        func(_ http.ResponseWriter, err error) { flushed = err },
	}
	_, err := fallbackWith(&fakeCoverage{}, &fakeFallbackCredentials{}).Dispatch(context.Background(), in)

	var upstream *providers.UpstreamErrorResponse
	require.ErrorAs(t, err, &upstream)
	assert.Equal(t, http.StatusServiceUnavailable, upstream.Status)
	assert.Equal(t, err, flushed)
}

func TestFallbackReturnsBadGatewayWithoutBindingsForRoutedModel(t *testing.T) {
	flushed := false
	in := dispatch.FailoverInputs{
		Purpose:  inference.Purpose("messages"),
		FlushErr: func(http.ResponseWriter, error) { flushed = true },
	}
	_, err := fallbackWith(&fakeCoverage{}, &fakeFallbackCredentials{}).Dispatch(context.Background(), in)

	var status *providers.UpstreamStatusError
	require.ErrorAs(t, err, &status)
	assert.Equal(t, http.StatusBadGateway, status.Status)
	assert.False(t, flushed)
}

func TestFallbackAlternativesTryEachTargetThenRefuseWhenPaidFallbackForbidden(t *testing.T) {
	coverage := &fakeCoverage{paidForbidden: true}
	creds := &fakeFallbackCredentials{}
	in := dispatch.FailoverInputs{
		InitialDecision:  router.Decision{Model: "model-a", Provider: "provider-a"},
		Alternatives:     []router.Decision{{Model: "model-b", Provider: "provider-b"}},
		BuildAlternative: func(router.Decision) (dispatch.UpstreamAttempt, error) { return nil, nil },
	}
	_, err := fallbackWith(coverage, creds).Dispatch(context.Background(), in)

	require.ErrorIs(t, err, errPoolExhausted)
	assert.Equal(t, "model-a", coverage.intendedModel)
	assert.Equal(t, 2, coverage.attempts)
	assert.Equal(t, 1, creds.cleared)
	assert.Equal(t, []string{"provider-a", "provider-b"}, creds.resolved)
	assert.False(t, coverage.apiOnlyEntered)
}

func TestFallbackAlternativesFallBackToAPIOnlyWhenPaidFallbackAllowed(t *testing.T) {
	coverage := &fakeCoverage{}
	creds := &fakeFallbackCredentials{}
	in := dispatch.FailoverInputs{
		InitialDecision:  router.Decision{Model: "model-a", Provider: "provider-a"},
		Alternatives:     []router.Decision{{Model: "model-b", Provider: "provider-a"}},
		BuildAlternative: func(router.Decision) (dispatch.UpstreamAttempt, error) { return nil, nil },
	}
	_, err := fallbackWith(coverage, creds).Dispatch(context.Background(), in)

	require.ErrorIs(t, err, dispatch.ErrDispatchWithoutPurpose)
	assert.True(t, coverage.apiOnlyEntered)
	assert.Zero(t, creds.cleared)
	assert.Equal(t, []string{"provider-a", "provider-a", "provider-a"}, creds.resolved)
}

func TestFallbackAlternativesStopWhenMayTryAlternativeReturnsFalse(t *testing.T) {
	nonRetryable := &providers.UpstreamErrorResponse{Status: http.StatusBadRequest, Body: []byte(`{"error":{"type":"invalid_request_error"}}`)}
	for _, tc := range []struct {
		name          string
		paidForbidden bool
		deferFlush    bool
		nilFlushErr   bool
		wantFlushed   bool
	}{
		{name: "flushes and returns error when paid fallback allowed", wantFlushed: true},
		{name: "flushes and does not swallow as pool exhausted when paid fallback forbidden", paidForbidden: true, wantFlushed: true},
		{name: "respects DeferFlushOnExhaustion", paidForbidden: true, deferFlush: true, wantFlushed: false},
		{name: "handles nil FlushErr cleanly", nilFlushErr: true, wantFlushed: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			coverage := &fakeCoverage{
				paidForbidden:     tc.paidForbidden,
				eligibilityErr:    nonRetryable,
				mayTryAlternative: func(error) bool { return false },
			}
			creds := &fakeFallbackCredentials{}
			buildCalls := 0
			var flushed error
			in := dispatch.FailoverInputs{
				Purpose:                inference.Purpose("messages"),
				InitialDecision:        router.Decision{Model: "model-a", Provider: "provider-a"},
				Alternatives:           []router.Decision{{Model: "model-b", Provider: "provider-b"}},
				BuildAlternative:       func(router.Decision) (dispatch.UpstreamAttempt, error) { buildCalls++; return nil, nil },
				Writer:                 httptest.NewRecorder(),
				DeferFlushOnExhaustion: tc.deferFlush,
			}
			if !tc.nilFlushErr {
				in.FlushErr = func(_ http.ResponseWriter, err error) { flushed = err }
			}

			_, err := fallbackWith(coverage, creds).Dispatch(context.Background(), in)

			require.ErrorIs(t, err, nonRetryable)
			require.NotErrorIs(t, err, errPoolExhausted)
			assert.Equal(t, 1, coverage.attempts)
			assert.Equal(t, []error{nonRetryable}, coverage.mayTryCheckedErrs)
			assert.Zero(t, buildCalls)
			assert.Zero(t, creds.cleared)
			assert.Equal(t, []string{"provider-a"}, creds.resolved)
			assert.False(t, coverage.apiOnlyEntered)
			if tc.wantFlushed {
				assert.Equal(t, nonRetryable, flushed)
			} else {
				require.NoError(t, flushed)
			}
		})
	}
}

func TestFallbackAlternativesDoNotSwitchVendorForForcedModel(t *testing.T) {
	retryableErr := &providers.UpstreamErrorResponse{
		Status: http.StatusTooManyRequests,
		Body:   []byte(`{"error":{"type":"rate_limit_error"}}`),
	}
	coverage := &fakeCoverage{
		eligibilityErr:    retryableErr,
		mayTryAlternative: providers.IsRetryable,
	}
	creds := &fakeFallbackCredentials{}
	buildCalls := 0
	in := dispatch.FailoverInputs{
		Purpose:          inference.Purpose("messages"),
		InitialDecision:  router.Decision{Model: "model-a", Provider: "provider-a", Reason: router.ReasonUserForceModel},
		Alternatives:     []router.Decision{{Model: "model-b", Provider: "provider-b"}},
		BuildAlternative: func(router.Decision) (dispatch.UpstreamAttempt, error) { buildCalls++; return nil, nil },
	}
	_, err := fallbackWith(coverage, creds).Dispatch(context.Background(), in)

	require.ErrorIs(t, err, retryableErr)
	assert.Equal(t, 1, coverage.attempts)
	assert.Equal(t, []error{retryableErr}, coverage.mayTryCheckedErrs)
	assert.Zero(t, buildCalls)
	assert.Zero(t, creds.cleared)
	assert.True(t, coverage.apiOnlyEntered)
	assert.Equal(t, []string{"provider-a", "provider-a"}, creds.resolved)
}
