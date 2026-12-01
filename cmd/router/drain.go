package main

import (
	"context"
	"log/slog"
	"net/http"

	"weave-os/router/internal/observability"
)

func drainServer(ctx context.Context, srv *http.Server, logger *slog.Logger, waitForBackgroundWork func(context.Context)) {
	if err := srv.Shutdown(ctx); err != nil {
		logger.Error("Graceful shutdown failed", "err", err)
	}
	waitForBackgroundWork(ctx)
	if err := observability.DrainSafeGo(ctx); err != nil {
		logger.Warn("Background SafeGo drain incomplete", "err", err)
	}
}
