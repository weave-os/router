package main

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"weave-os/router/internal/observability"
)

func drainServer(ctx context.Context, safeGoTimeout time.Duration, srv *http.Server, logger *slog.Logger, waitForBackgroundWork func(context.Context)) func() {
	if err := srv.Shutdown(ctx); err != nil {
		logger.Error("Graceful shutdown failed", "err", err)
	}
	waitForBackgroundWork(ctx)
	reopen := observability.BeginSafeGoShutdown()
	safeGoCtx, cancel := context.WithTimeout(context.Background(), safeGoTimeout)
	defer cancel()
	if err := observability.DrainSafeGo(safeGoCtx); err != nil {
		logger.Warn("Background SafeGo drain incomplete", "err", err)
	}
	return reopen
}
