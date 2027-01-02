package middleware

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Regression: every decision spawned its own goroutine with only a per-goroutine
// timeout, so a burst could open unbounded goroutines competing for the same
// Postgres pool admission needs. The writer must bound in-flight writes, drop
// (and count) the overflow instead of queueing it, and never block the caller.
func TestOrgSpendDecisionWriter_BoundsInFlightAndDropsOverflow(t *testing.T) {
	const maxInFlight = 4
	writer := newOrgSpendDecisionWriter(maxInFlight)

	release := make(chan struct{})
	var running atomic.Int64
	var started sync.WaitGroup
	started.Add(maxInFlight)

	submit := func() {
		writer.Submit(context.Background(), slog.Default(), func(context.Context) {
			running.Add(1)
			started.Done()
			<-release
		})
	}

	for range maxInFlight {
		submit()
	}
	started.Wait()
	require.Equal(t, int64(maxInFlight), running.Load(), "every slot is filled and blocked")

	peak := running.Load()
	const overflow = 50
	for range overflow {
		submit()
	}

	assert.LessOrEqual(t, running.Load(), peak, "a saturated writer must not open more in-flight writes")
	assert.Equal(t, int64(overflow), writer.Dropped(), "the overflow is dropped, not queued")

	close(release)
	require.Eventually(t, func() bool { return running.Load() <= int64(maxInFlight) }, time.Second, 5*time.Millisecond)
}

func TestOrgSpendDecisionWriter_AdmissionIsNotBlockedWhenSaturated(t *testing.T) {
	writer := newOrgSpendDecisionWriter(1)

	block := make(chan struct{})
	entered := make(chan struct{})
	writer.Submit(context.Background(), slog.Default(), func(context.Context) {
		close(entered)
		<-block
	})
	<-entered

	done := make(chan struct{})
	go func() {
		writer.Submit(context.Background(), slog.Default(), func(context.Context) {})
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("a saturated writer blocked the caller; admission must never wait on analytics")
	}
	assert.Equal(t, int64(1), writer.Dropped())
	close(block)
}
