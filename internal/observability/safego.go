package observability

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

var (
	safeGoMu           sync.Mutex
	safeGoActive       int
	safeGoIdle         chan struct{}
	safeGoClosingCount int
)

func SafeGo(log *slog.Logger, timeout time.Duration, name string, fn func(ctx context.Context)) {
	SafeGoContext(context.Background(), log, timeout, name, fn)
}

func SafeGoContext(parent context.Context, log *slog.Logger, timeout time.Duration, name string, fn func(ctx context.Context)) {
	safeGoMu.Lock()
	if safeGoClosingCount > 0 {
		safeGoMu.Unlock()
		if log != nil {
			log.Warn("Skipping background goroutine during shutdown", "goroutine", name)
		}
		return
	}
	if safeGoActive == 0 {
		safeGoIdle = make(chan struct{})
	}
	safeGoActive++
	safeGoMu.Unlock()
	go func() {
		defer func() {
			safeGoMu.Lock()
			safeGoActive--
			if safeGoActive == 0 && safeGoIdle != nil {
				close(safeGoIdle)
				safeGoIdle = nil
			}
			safeGoMu.Unlock()
		}()
		defer func() {
			if r := recover(); r != nil {
				log.Error("Background goroutine panicked", "goroutine", name, "panic", r)
			}
		}()
		ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), timeout)
		defer cancel()
		fn(ctx)
	}()
}

func BeginSafeGoShutdown() func() {
	safeGoMu.Lock()
	safeGoClosingCount++
	safeGoMu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			safeGoMu.Lock()
			if safeGoClosingCount > 0 {
				safeGoClosingCount--
			}
			safeGoMu.Unlock()
		})
	}
}

func DrainSafeGo(ctx context.Context) error {
	for {
		safeGoMu.Lock()
		idle := safeGoIdle
		safeGoMu.Unlock()
		if idle == nil {
			return nil
		}
		select {
		case <-idle:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}
