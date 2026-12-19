package dispatch_test

import (
	"context"
	"log/slog"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/inference"
	"weave-os/router/internal/providers"
)

type asyncSinkKey struct{}

type recordedAttempt struct {
	value string
	event inference.AttemptEvent
}

func TestAsyncAttemptSinkKeepsBackupAttemptOffStalledTelemetryDatabase(t *testing.T) {
	release := make(chan struct{})
	entered := make(chan struct{}, 4)
	sink := dispatch.NewAsyncAttemptSink(dispatch.AttemptSinkFunc(func(_ context.Context, _ inference.AttemptEvent) {
		entered <- struct{}{}
		<-release
	}), slog.Default(), 4)
	t.Cleanup(func() { _ = sink.Shutdown(context.Background()) })
	t.Cleanup(func() { close(release) })

	fw := &fakeUpstream{name: providers.ProviderFireworks, errs: []error{&providers.UpstreamErrorResponse{Status: http.StatusServiceUnavailable}}}
	or := &fakeUpstream{name: providers.ProviderOpenRouter}
	exec, err := dispatch.NewExecutor(dispatch.NewClients(map[string]providers.Client{
		providers.ProviderFireworks:  fw,
		providers.ProviderOpenRouter: or,
	}), dispatch.WithAttemptSink(sink), dispatch.WithSleep(func(context.Context, time.Duration) error { return nil }))
	require.NoError(t, err)

	type runOutcome struct {
		result dispatch.Result
		err    error
	}
	done := make(chan runOutcome, 1)
	go func() {
		result, runErr := exec.Run(context.Background(),
			inference.InvocationRequest{RequestID: "req-async"},
			fakePlan{selected: primary, alternatives: []inference.Target{backup}},
			dispatch.Transport{Attempt: attemptWith([]byte(`{"model":"kimi-k2.5"}`)), OperationID: "op-async"})
		done <- runOutcome{result: result, err: runErr}
	}()

	select {
	case out := <-done:
		require.NoError(t, out.err)
		assert.Equal(t, backup, out.result.Outcome.ServedTarget)
		assert.Equal(t, 2, out.result.Outcome.AttemptCount)
		assert.True(t, out.result.Outcome.FallbackUsed)
	case <-time.After(2 * time.Second):
		t.Fatal("stalled attempt telemetry delayed the backup attempt")
	}

	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("attempt event never reached the telemetry sink")
	}
}

func TestAsyncAttemptSinkFlushesQueuedEventsOnShutdown(t *testing.T) {
	var mu sync.Mutex
	var recorded []recordedAttempt
	sink := dispatch.NewAsyncAttemptSink(dispatch.AttemptSinkFunc(func(ctx context.Context, event inference.AttemptEvent) {
		mu.Lock()
		defer mu.Unlock()
		value, _ := ctx.Value(asyncSinkKey{}).(string)
		recorded = append(recorded, recordedAttempt{value: value, event: event})
	}), slog.Default(), 16)

	ctx := context.WithValue(context.Background(), asyncSinkKey{}, "installation-1")
	for index := range 5 {
		sink.RecordAttempt(ctx, inference.AttemptEvent{RequestID: "req-1", AttemptIndex: index})
	}

	require.NoError(t, sink.Shutdown(context.Background()))

	mu.Lock()
	defer mu.Unlock()
	require.Len(t, recorded, 5)
	for index, attempt := range recorded {
		assert.Equal(t, "installation-1", attempt.value)
		assert.Equal(t, index, attempt.event.AttemptIndex)
	}
	assert.Equal(t, int64(0), sink.Dropped())
}

func TestAsyncAttemptSinkCountsDroppedEventsWhenQueueIsFull(t *testing.T) {
	release := make(chan struct{})
	entered := make(chan struct{}, 1)
	sink := dispatch.NewAsyncAttemptSink(dispatch.AttemptSinkFunc(func(_ context.Context, _ inference.AttemptEvent) {
		entered <- struct{}{}
		<-release
	}), slog.Default(), 1)
	t.Cleanup(func() { _ = sink.Shutdown(context.Background()) })
	t.Cleanup(func() { close(release) })

	sink.RecordAttempt(context.Background(), inference.AttemptEvent{RequestID: "req-1"})
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("attempt event never reached the telemetry sink")
	}
	sink.RecordAttempt(context.Background(), inference.AttemptEvent{RequestID: "req-2"})
	sink.RecordAttempt(context.Background(), inference.AttemptEvent{RequestID: "req-3"})

	assert.Equal(t, int64(1), sink.Dropped())
}

func TestAsyncAttemptSinkDropsEventsAfterShutdown(t *testing.T) {
	var mu sync.Mutex
	recorded := 0
	sink := dispatch.NewAsyncAttemptSink(dispatch.AttemptSinkFunc(func(_ context.Context, _ inference.AttemptEvent) {
		mu.Lock()
		defer mu.Unlock()
		recorded++
	}), slog.Default(), 4)

	require.NoError(t, sink.Shutdown(context.Background()))
	sink.RecordAttempt(context.Background(), inference.AttemptEvent{RequestID: "req-1"})

	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, 0, recorded)
	assert.Equal(t, int64(1), sink.Dropped())
}

func TestAsyncAttemptSinkShutdownDeadlineStopsTheWriter(t *testing.T) {
	blocked := make(chan struct{})
	entered := make(chan struct{})
	var once sync.Once
	sink := dispatch.NewAsyncAttemptSink(dispatch.AttemptSinkFunc(func(ctx context.Context, event inference.AttemptEvent) {
		once.Do(func() { close(entered) })
		select {
		case <-ctx.Done():
		case <-blocked:
		}
	}), slog.Default(), 8)

	ctx := context.WithValue(context.Background(), asyncSinkKey{}, "installation-1")
	for index := range 4 {
		sink.RecordAttempt(ctx, inference.AttemptEvent{RequestID: "req-1", AttemptIndex: index})
	}
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("attempt event never reached the telemetry sink")
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	require.Error(t, sink.Shutdown(shutdownCtx))

	require.Eventually(t, func() bool { return sink.Dropped() >= 3 }, 2*time.Second, 10*time.Millisecond,
		"the shutdown deadline must cancel the in-flight write and drop the remaining backlog")
}

func TestAsyncAttemptSinkPersistsEventRecordedWithCancelledRequestContext(t *testing.T) {
	var mu sync.Mutex
	var recorded []recordedAttempt
	var innerErr error
	sink := dispatch.NewAsyncAttemptSink(dispatch.AttemptSinkFunc(func(ctx context.Context, event inference.AttemptEvent) {
		mu.Lock()
		defer mu.Unlock()
		value, _ := ctx.Value(asyncSinkKey{}).(string)
		recorded = append(recorded, recordedAttempt{value: value, event: event})
		innerErr = ctx.Err()
	}), slog.Default(), 4)

	ctx, cancel := context.WithCancel(context.WithValue(context.Background(), asyncSinkKey{}, "installation-1"))
	cancel()
	sink.RecordAttempt(ctx, inference.AttemptEvent{RequestID: "req-1"})

	require.NoError(t, sink.Shutdown(context.Background()))
	mu.Lock()
	defer mu.Unlock()
	require.Len(t, recorded, 1)
	assert.Equal(t, "installation-1", recorded[0].value)
	assert.Equal(t, "req-1", recorded[0].event.RequestID)
	assert.NoError(t, innerErr, "the queued event must outlive the cancelled request context")
}
