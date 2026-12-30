package dispatch_test

import (
	"context"
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/inference"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/timing"

	"github.com/stretchr/testify/require"
)

type timedUpstream struct {
	fakeUpstream
	headerDelay time.Duration
	outputDelay time.Duration
	streamDelay time.Duration
}

func (u *timedUpstream) Proxy(ctx context.Context, decision router.Decision, prep providers.PreparedRequest, w http.ResponseWriter, r *http.Request) error {
	attempt := timing.BeginUpstream(ctx)
	defer attempt.End()
	time.Sleep(u.headerDelay)
	attempt.StampUpstreamHeaders()
	time.Sleep(u.outputDelay)
	if err := u.fakeUpstream.Proxy(ctx, decision, prep, w, r); err != nil {
		return err
	}
	attempt.MarkSemanticOutput()
	time.Sleep(u.streamDelay)
	return nil
}

func newTimedUpstream(errs ...error) *timedUpstream {
	return &timedUpstream{
		fakeUpstream: fakeUpstream{errs: errs},
		headerDelay:  20 * time.Millisecond, outputDelay: 30 * time.Millisecond, streamDelay: 80 * time.Millisecond,
	}
}

func timedExecutor(t *testing.T, client providers.Client, events *recorder) *dispatch.Executor {
	t.Helper()
	executor, err := dispatch.NewExecutor(dispatch.NewClients(map[string]providers.Client{providers.ProviderFireworks: client}), dispatch.WithAttemptSink(events))
	require.NoError(t, err)
	return executor
}

func TestCriticalPathSeparatesRetryWaitFromAttempts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, path := timing.WithCriticalPath(t.Context(), time.Now)
		client := newTimedUpstream(&providers.UpstreamErrorResponse{Status: http.StatusServiceUnavailable})
		result, err := timedExecutor(t, client, &recorder{}).Run(ctx, inference.InvocationRequest{}, fakePlan{selected: primary},
			dispatch.Transport{Attempt: attemptWith([]byte(`{"model":"kimi-k2.5"}`))})
		require.NoError(t, err)
		require.Equal(t, 2, result.Outcome.AttemptCount)

		summary := path.Summary()
		require.Equal(t, 430*time.Millisecond, summary.Request.Total)
		require.Zero(t, summary.Request.Unattributed)
		require.Zero(t, summary.PreDispatch.Total)
		require.Equal(t, 250*time.Millisecond, summary.Request.Stages[timing.RetryWait])
		require.Equal(t, 40*time.Millisecond, summary.Request.Stages[timing.Transport])
		require.Equal(t, 30*time.Millisecond, summary.Request.Stages[timing.UpstreamBody], "the failed attempt produced no output")
		require.Equal(t, 80*time.Millisecond, summary.Request.Stages[timing.Streaming])
		require.Equal(t, 350*time.Millisecond, summary.FirstOutput)
	})
}

func TestCriticalPathStopsAtCancellationDuringRetryWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		traced, path := timing.WithCriticalPath(t.Context(), time.Now)
		ctx, cancel := context.WithTimeout(traced, 90*time.Millisecond)
		defer cancel()
		client := newTimedUpstream(&providers.UpstreamErrorResponse{Status: http.StatusServiceUnavailable})
		result, err := timedExecutor(t, client, &recorder{}).Run(ctx, inference.InvocationRequest{}, fakePlan{selected: primary},
			dispatch.Transport{Attempt: attemptWith([]byte(`{"model":"kimi-k2.5"}`))})
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.Equal(t, 1, result.Outcome.AttemptCount)

		summary := path.Summary()
		require.Equal(t, 90*time.Millisecond, summary.Request.Total)
		require.Zero(t, summary.Request.Unattributed)
		require.Equal(t, 40*time.Millisecond, summary.Request.Stages[timing.RetryWait])
		require.False(t, summary.HasOutput)
	})
}

func TestHelperInferenceIsNotTheFirstDispatch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, path := timing.WithCriticalPath(t.Context(), time.Now)
		client := newTimedUpstream()
		executor := timedExecutor(t, client, &recorder{})
		helper := dispatch.Buffered{Prepare: func(ctx context.Context, _ dispatch.Attempt) (providers.PreparedRequest, *http.Request, error) {
			request, err := http.NewRequestWithContext(ctx, http.MethodPost, "/v1/messages", nil)
			return providers.PreparedRequest{Body: []byte(`{"model":"kimi-k2.5"}`)}, request, err
		}}
		_, err := executor.Run(ctx, inference.InvocationRequest{}, fakePlan{selected: primary}, helper.Transport())
		require.NoError(t, err)
		time.Sleep(5 * time.Millisecond)
		_, err = executor.Run(ctx, inference.InvocationRequest{}, fakePlan{selected: primary}, dispatch.Transport{Attempt: attemptWith([]byte(`{"model":"kimi-k2.5"}`))})
		require.NoError(t, err)

		summary := path.Summary()
		require.Equal(t, 135*time.Millisecond, summary.PreDispatch.Total)
		require.Equal(t, 130*time.Millisecond, summary.PreDispatch.Stages[timing.HelperInference])
		require.Equal(t, 5*time.Millisecond, summary.PreDispatch.Unattributed)
		require.Equal(t, 185*time.Millisecond, summary.FirstOutput, "helper output is not the client's first output")
	})
}

func TestTracingLeavesAttemptsUnchanged(t *testing.T) {
	run := func(t *testing.T, tracing bool) (attempts []inference.AttemptEvent, elapsed time.Duration) {
		t.Helper()
		synctest.Test(t, func(t *testing.T) {
			ctx := t.Context()
			if tracing {
				ctx, _ = timing.WithCriticalPath(ctx, time.Now)
			}
			events := &recorder{}
			started := time.Now()
			client := newTimedUpstream(&providers.UpstreamErrorResponse{Status: http.StatusServiceUnavailable}, &providers.UpstreamErrorResponse{Status: http.StatusBadRequest})
			_, err := timedExecutor(t, client, events).Run(ctx, inference.InvocationRequest{RequestID: "synthetic"}, fakePlan{selected: primary},
				dispatch.Transport{Attempt: attemptWith([]byte(`{"model":"kimi-k2.5"}`))})
			require.Error(t, err)
			attempts, elapsed = events.events, time.Since(started)
		})
		return attempts, elapsed
	}
	untracedAttempts, untracedElapsed := run(t, false)
	tracedAttempts, tracedElapsed := run(t, true)
	require.Len(t, untracedAttempts, 2)
	require.Equal(t, untracedAttempts, tracedAttempts)
	require.Equal(t, untracedElapsed, tracedElapsed)
}
