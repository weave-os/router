package main

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"weave-os/router/internal/observability"
)

type syncLogBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncLogBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncLogBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestDrainServerDrainsSafeGoWithDedicatedBudget(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var finished atomic.Bool

	observability.SafeGo(slog.Default(), 2*time.Second, "drain-server-test", func(ctx context.Context) {
		close(started)
		<-release
		finished.Store(true)
	})
	<-started

	// Even if the HTTP shutdown context already expired, drainServer must still
	// wait using its dedicated safeGoCtx budget.
	expiredHTTP, cancelHTTP := context.WithCancel(context.Background())
	cancelHTTP()

	var okLogs syncLogBuffer
	okLogger := slog.New(slog.NewTextHandler(&okLogs, nil))

	go func() {
		time.Sleep(25 * time.Millisecond)
		close(release)
	}()

	reopen := drainServer(expiredHTTP, 2*time.Second, &http.Server{}, okLogger, func(context.Context) {})
	t.Cleanup(reopen)
	assert.True(t, finished.Load(), "drainServer must wait for pending SafeGo work")
	assert.NotContains(t, okLogs.String(), "Background SafeGo drain incomplete")

	// Late SafeGo calls after drainServer closes admission must not start new work.
	var lateRan atomic.Bool
	observability.SafeGo(okLogger, time.Second, "late-after-drain", func(ctx context.Context) {
		lateRan.Store(true)
	})
	assert.False(t, lateRan.Load(), "late SafeGo work must be rejected once shutdown admission is closed")
	assert.Contains(t, okLogs.String(), "Skipping background goroutine during shutdown")
	reopen()

	// When the dedicated SafeGo drain budget expires while SafeGo work is still blocked, drainServer must warn.
	stuckStarted := make(chan struct{})
	stuckRelease := make(chan struct{})
	observability.SafeGo(slog.Default(), 2*time.Second, "drain-server-timeout", func(ctx context.Context) {
		close(stuckStarted)
		<-stuckRelease
	})
	<-stuckStarted

	var warnLogs syncLogBuffer
	warnLogger := slog.New(slog.NewTextHandler(&warnLogs, nil))

	reopenWarn := drainServer(context.Background(), 20*time.Millisecond, &http.Server{}, warnLogger, func(context.Context) {})
	t.Cleanup(func() {
		reopenWarn()
		close(stuckRelease)
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = observability.DrainSafeGo(cleanupCtx)
	})
	assert.Contains(t, warnLogs.String(), "Background SafeGo drain incomplete")
}
