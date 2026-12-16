package dispatch_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/inference"
	"weave-os/router/internal/providers"
)

type executorCancellationCase struct {
	name                 string
	wantPrepares, wantIO int
	wantErr              error
	wantReason           string
}

func TestExecutorRun_StopsOnCallerCancellation(t *testing.T) {
	unavailable := &providers.UpstreamErrorResponse{Status: http.StatusServiceUnavailable}
	for _, tc := range []executorCancellationCase{
		{name: "before dispatch", wantErr: context.Canceled, wantReason: dispatch.FailureReasonCanceled},
		{name: "during prepare", wantPrepares: 1, wantErr: context.Canceled, wantReason: dispatch.FailureReasonCanceled},
		{name: "before failover", wantPrepares: 1, wantIO: 1, wantErr: context.Canceled, wantReason: dispatch.FailureReasonCanceled},
		{name: "during backoff", wantPrepares: 1, wantIO: 1, wantErr: context.Canceled, wantReason: dispatch.FailureReasonCanceled},
		{name: "when backoff completes", wantPrepares: 1, wantIO: 1, wantErr: context.Canceled, wantReason: dispatch.FailureReasonCanceled},
		{name: "after commit", wantPrepares: 1, wantIO: 1, wantErr: unavailable, wantReason: dispatch.FailureReasonCommitted},
		{name: "live failover", wantPrepares: 2, wantIO: 2, wantReason: dispatch.FailureReasonUpstreamStatus},
		{name: "after successful failover", wantPrepares: 2, wantIO: 2, wantReason: dispatch.FailureReasonUpstreamStatus},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkExecutorCancellation(t, tc, unavailable)
		})
	}
}

func checkExecutorCancellation(t *testing.T, tc executorCancellationCase, unavailable *providers.UpstreamErrorResponse) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if tc.name == "before dispatch" {
		cancel()
	}
	first := &fakeUpstream{errs: []error{unavailable}}
	second := &fakeUpstream{}
	attempts := &recorder{}
	backoff := tc.name == "during backoff" || tc.name == "when backoff completes"
	slept := false
	executor, err := dispatch.NewExecutor(dispatch.NewClients(map[string]providers.Client{
		primary.Provider: first, backup.Provider: second,
	}), dispatch.WithAttemptSink(attempts), dispatch.WithSleep(func(_ context.Context, _ time.Duration) error {
		slept = true
		cancel()
		if tc.name == "when backoff completes" {
			return nil
		}
		return ctx.Err()
	}))
	require.NoError(t, err)
	plan := fakePlan{selected: primary}
	if !backoff {
		plan.alternatives = []inference.Target{backup}
	}
	prepares := 0
	result, err := executor.Run(ctx, inference.InvocationRequest{}, plan, dispatch.Transport{
		Prepare: func(ctx context.Context, _ dispatch.Attempt) (context.Context, error) {
			prepares++
			if tc.name == "during prepare" {
				cancel()
			}
			return ctx, nil
		},
		Attempt: func(ctx context.Context, attempt dispatch.Attempt, client providers.Client) error {
			attemptErr := attemptWith([]byte(`{"model":"kimi-k2.5"}`))(ctx, attempt, client)
			if tc.name == "before failover" || tc.name == "after commit" || (tc.name == "after successful failover" && attemptErr == nil) {
				cancel()
			}
			return attemptErr
		},
		Committed: func() bool { return tc.name == "after commit" },
	})
	assert.Equal(t, tc.wantPrepares, prepares, "transport preparations")
	assert.Equal(t, tc.wantIO, len(first.models)+len(second.models), "provider calls")
	assert.Equal(t, tc.wantIO, result.Outcome.AttemptCount)
	assert.Equal(t, backoff, slept, "retry backoff entered")
	assert.Equal(t, tc.wantReason, result.Summary.FallbackReason)
	assert.Equal(t, tc.name == "after commit", result.Outcome.ResponseCommitted)
	require.ErrorIs(t, err, tc.wantErr)
	require.ErrorIs(t, result.FinalError, tc.wantErr)
	if tc.wantErr != nil {
		assert.Equal(t, inference.Target{}, result.Outcome.ServedTarget)
		assert.Equal(t, inference.AccountingOutcomeFailed, result.Summary.AccountingOutcome)
	} else {
		assert.Equal(t, backup, result.Outcome.ServedTarget)
		assert.True(t, result.Outcome.FallbackUsed)
	}
	require.Len(t, attempts.events, tc.wantIO)
	if tc.wantIO > 0 {
		assert.Equal(t, http.StatusServiceUnavailable, attempts.events[0].UpstreamStatusCode)
		assert.Equal(t, inference.AttemptOutcomeFailed, attempts.events[0].Outcome)
	}
}

func TestBufferedTransport_SkipsProviderAfterPreparationCancels(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	upstream := &fakeUpstream{}
	executor := newExecutor(t, map[string]providers.Client{primary.Provider: upstream}, &recorder{})
	transport := dispatch.Buffered{
		Prepare: func(ctx context.Context, _ dispatch.Attempt) (providers.PreparedRequest, *http.Request, error) {
			cancel()
			req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/chat/completions", nil)
			return providers.PreparedRequest{Body: []byte(`{"model":"kimi-k2.5"}`)}, req, nil
		},
	}.Transport()
	result, err := executor.Run(ctx, inference.InvocationRequest{}, fakePlan{selected: primary}, transport)
	require.ErrorIs(t, err, context.Canceled)
	assert.Empty(t, upstream.models, "provider must not run after buffered preparation cancels")
	assert.Equal(t, dispatch.FailureReasonCanceled, result.Summary.FallbackReason)
}
