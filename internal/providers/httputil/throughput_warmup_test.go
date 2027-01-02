package httputil

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

func TestThroughputWatchdogExcludesWarmup(t *testing.T) {
	for _, tc := range []struct {
		name                    string
		warmupMarks, firstMarks int
		want                    error
	}{
		{"warmup cannot turn silence into a slow window", 1, 0, nil},
		{"warmup burst cannot mask two slow windows", 8, 1, ErrUpstreamSlowThroughput},
		{"at floor resets streak", 0, 8, nil},
		{"two slow windows", 0, 1, ErrUpstreamSlowThroughput},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancelCause(t.Context())
				defer cancel(nil)
				mark, stop := StartThroughputWatchdog(ctx, cancel, 20*time.Second, 90*time.Second, 8, ErrUpstreamSlowThroughput)
				defer stop()
				time.Sleep(89 * time.Second)
				for range tc.warmupMarks {
					mark()
				}
				time.Sleep(2 * time.Second)
				for range tc.firstMarks {
					mark()
				}
				time.Sleep(23 * time.Second)
				mark()
				// At 129s the second post-warmup window is still incomplete.
				time.Sleep(15 * time.Second)
				require.NoError(t, context.Cause(ctx))
				time.Sleep(time.Second)
				synctest.Wait()
				require.ErrorIs(t, context.Cause(ctx), tc.want)
			})
		})
	}
}

func TestThroughputWatchdogWarmupBetweenTicks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancelCause(t.Context())
		defer cancel(nil)
		mark, stop := StartThroughputWatchdog(ctx, cancel, 20*time.Second, 91*time.Second, 8, ErrUpstreamSlowThroughput)
		defer stop()
		time.Sleep(92 * time.Second)
		for range 8 {
			mark()
		}
		time.Sleep(25 * time.Second)
		mark()
		time.Sleep(20 * time.Second)
		require.NoError(t, context.Cause(ctx))
	})
}

func TestThroughputWatchdogCountsFirstMarkAtWarmupDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancelCause(t.Context())
		defer cancel(nil)
		mark, stop := StartThroughputWatchdog(ctx, cancel, 20*time.Second, 90*time.Second, 8, ErrUpstreamSlowThroughput)
		defer stop()
		time.Sleep(90 * time.Second)
		mark()
		time.Sleep(21 * time.Second)
		mark()
		time.Sleep(19 * time.Second)
		synctest.Wait()
		require.ErrorIs(t, context.Cause(ctx), ErrUpstreamSlowThroughput)
	})
}

// A real timer wakes slightly late. Virtual time alone hides the resulting rate error.
func TestWallClockThroughputFloor(t *testing.T) {
	const window = 80 * time.Millisecond
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	mark, stop := StartThroughputWatchdog(ctx, cancel, window, 0, 8, ErrUpstreamSlowThroughput)
	defer stop()
	start := time.Now()
	for i := range 3 {
		time.Sleep(time.Until(start.Add(time.Duration(i)*window + window/2)))
		for range 8 {
			mark()
		}
	}
	time.Sleep(time.Until(start.Add(3*window + window/3)))
	if ctx.Err() != nil {
		t.Fatalf("eight marks per window cancelled: %v", context.Cause(ctx))
	}
}
