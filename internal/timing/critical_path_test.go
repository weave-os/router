package timing_test

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"weave-os/router/internal/timing"

	"github.com/stretchr/testify/require"
)

const ms = time.Millisecond

func TestCriticalPathCountsConcurrentWaitsOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, path := timing.WithCriticalPath(t.Context(), time.Now)
		billing := path.Start(timing.Billing)
		finished := make(chan struct{})
		go func() {
			defer close(finished)
			credentials := timing.PathFrom(ctx).Start(timing.Credentials)
			time.Sleep(40 * ms)
			credentials.End()
		}()
		time.Sleep(20 * ms)
		billing.End()
		<-finished
		time.Sleep(2 * ms)
		attempt := timing.BeginUpstream(ctx)
		time.Sleep(10 * ms)
		attempt.StampUpstreamHeaders()
		time.Sleep(20 * ms)
		attempt.MarkSemanticOutput()
		time.Sleep(30 * ms)
		attempt.MarkSemanticOutput()
		attempt.End()

		summary := path.Summary()
		require.Equal(t, 42*ms, summary.PreDispatch.Total)
		require.Equal(t, 2*ms, summary.PreDispatch.Unattributed)
		require.Equal(t, 20*ms, summary.PreDispatch.Stages[timing.Billing])
		require.Equal(t, 40*ms, summary.PreDispatch.Stages[timing.Credentials])
		require.Zero(t, summary.PreDispatch.Stages[timing.Transport])
		require.Equal(t, 102*ms, summary.Request.Total)
		require.Equal(t, 2*ms, summary.Request.Unattributed)
		require.Equal(t, 10*ms, summary.Request.Stages[timing.Transport])
		require.Equal(t, 20*ms, summary.Request.Stages[timing.AwaitOutput])
		require.Equal(t, 30*ms, summary.Request.Stages[timing.Streaming])
		require.Equal(t, 72*ms, summary.FirstOutput)
		require.False(t, summary.Observed(timing.Settlement))
	})
}

func TestCriticalPathReportsUnexplainedPreparationAsCoarse(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, path := timing.WithCriticalPath(t.Context(), time.Now)
		path.PrepareUntilDispatch()
		time.Sleep(30 * ms)
		translation := path.Start(timing.Translation)
		time.Sleep(50 * ms)
		translation.End()
		attempt := timing.BeginUpstream(ctx)
		time.Sleep(20 * ms)
		attempt.End()

		summary := path.Summary()
		require.Equal(t, 80*ms, summary.PreDispatch.Total)
		require.Zero(t, summary.PreDispatch.Unattributed)
		require.Equal(t, 30*ms, summary.PreDispatch.Coarse)
		require.Equal(t, 80*ms, summary.Request.Stages[timing.Preparation], "preparation must stop at first dispatch")
	})
}

func TestCriticalPathKeepsTheFirstPreparationStart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, path := timing.WithCriticalPath(t.Context(), time.Now)
		path.PrepareUntilDispatch()
		time.Sleep(7 * ms)
		path.PrepareUntilDispatch()
		time.Sleep(3 * ms)
		attempt := timing.BeginUpstream(ctx)
		attempt.End()

		summary := path.Summary()
		require.Equal(t, 10*ms, summary.PreDispatch.Coarse)
		require.Zero(t, summary.PreDispatch.Unattributed, "a handler that wraps another must not lose its own preparation time")
	})
}

func TestCriticalPathWithoutDispatchReportsMissingEvidence(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		_, path := timing.WithCriticalPath(t.Context(), time.Now)
		path.PrepareUntilDispatch()
		time.Sleep(15 * ms)

		summary := path.Summary()
		require.False(t, summary.Dispatched)
		require.False(t, summary.HasOutput)
		require.Equal(t, summary.Request, summary.PreDispatch)
		require.Equal(t, 15*ms, summary.PreDispatch.Coarse)
	})
}

func TestCriticalPathBoundsRepeatedIntervals(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		_, path := timing.WithCriticalPath(t.Context(), time.Now)
		for range 1000 {
			stage := path.Start(timing.RetryWait)
			time.Sleep(ms)
			stage.End()
			stage.End()
		}

		summary := path.Summary()
		require.Positive(t, summary.DroppedIntervals)
		require.Equal(t, time.Duration(summary.DroppedIntervals)*ms, summary.Request.Unattributed)
		require.Equal(t, summary.Request.Total, summary.Request.Unattributed+summary.Request.Stages[timing.RetryWait])
	})
}

func TestUpstreamAttemptWithoutTracingKeepsExistingStamps(t *testing.T) {
	require.NotPanics(t, func() {
		attempt := timing.BeginUpstream(context.Background())
		attempt.StampUpstreamHeaders()
		attempt.MarkSemanticOutput()
		attempt.End()
	})
	ctx, stamps := timing.WithTiming(context.Background())
	attempt := timing.BeginUpstream(ctx)
	attempt.StampUpstreamHeaders()
	attempt.End()
	require.False(t, attempt.Tracing())
	require.NotZero(t, stamps.UpstreamRequestNanos.Load())
	require.NotZero(t, stamps.UpstreamHeadersNanos.Load())
}

func BenchmarkCriticalPath(b *testing.B) {
	for name, tracing := range map[string]bool{"disabled": false, "recording": true} {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				ctx, _ := timing.WithTiming(context.Background())
				var path *timing.CriticalPath
				if tracing {
					ctx, path = timing.WithCriticalPath(ctx, time.Now)
				}
				for stage := timing.Authentication; stage <= timing.Translation; stage++ {
					measured := timing.PathFrom(ctx).Start(stage)
					measured.End()
				}
				attempt := timing.BeginUpstream(ctx)
				attempt.StampUpstreamHeaders()
				attempt.MarkSemanticOutput()
				attempt.End()
				if tracing {
					_ = path.Summary()
				}
			}
		})
	}
}
