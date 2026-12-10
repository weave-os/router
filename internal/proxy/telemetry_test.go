package proxy_test

import (
	"context"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/inference"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/telemetry"
)

type stalledAttemptStore struct {
	mu       sync.Mutex
	attempts []telemetry.InsertInferenceAttemptParams
	release  chan struct{}
}

func (s *stalledAttemptStore) InsertInferenceAttempt(_ context.Context, p telemetry.InsertInferenceAttemptParams) error {
	s.mu.Lock()
	s.attempts = append(s.attempts, p)
	s.mu.Unlock()
	if s.release != nil {
		<-s.release
	}
	return nil
}

func (s *stalledAttemptStore) recorded() []telemetry.InsertInferenceAttemptParams {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]telemetry.InsertInferenceAttemptParams(nil), s.attempts...)
}

func TestAttemptSinkDoesNotBlockOnStalledTelemetryDatabase(t *testing.T) {
	store := &stalledAttemptStore{release: make(chan struct{})}
	sink := dispatch.NewAsyncAttemptSink(proxy.NewAttemptSink(store, slog.Default()), slog.Default(), 4)
	t.Cleanup(func() { _ = sink.Shutdown(context.Background()) })
	t.Cleanup(func() { close(store.release) })

	ctx := context.WithValue(context.Background(), requestcontext.InstallationIDContextKey{}, "installation-1")
	done := make(chan struct{})
	go func() {
		defer close(done)
		sink.RecordAttempt(ctx, inference.AttemptEvent{RequestID: "req-1"})
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("recording an attempt waited for the stalled telemetry store")
	}
}

func TestAttemptSinkKeepsInstallationAcrossAsyncPersist(t *testing.T) {
	store := &stalledAttemptStore{}
	sink := dispatch.NewAsyncAttemptSink(proxy.NewAttemptSink(store, slog.Default()), slog.Default(), 4)

	ctx := context.WithValue(context.Background(), requestcontext.InstallationIDContextKey{}, "installation-1")
	sink.RecordAttempt(ctx, inference.AttemptEvent{RequestID: "req-1"})
	require.NoError(t, sink.Shutdown(context.Background()))

	attempts := store.recorded()
	require.Len(t, attempts, 1)
	assert.Equal(t, "installation-1", attempts[0].InstallationID)
	assert.Equal(t, "req-1", attempts[0].Event.RequestID)
}
