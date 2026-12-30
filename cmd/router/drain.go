package main

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"weave-os/router/internal/observability/apm"
	"weave-os/router/internal/observability/otel"
)

const telemetryFlushTimeout = 1500 * time.Millisecond

func drainServer(ctx context.Context, srv *http.Server, logger *slog.Logger, waitForBackgroundWork func(context.Context)) {
	if err := srv.Shutdown(ctx); err != nil {
		logger.Error("Graceful shutdown failed", "err", err)
	}
	waitForBackgroundWork(ctx)
}

func flushTelemetry(emitter *otel.Emitter, logger *slog.Logger) {
	emitterCtx, emitterCancel := context.WithTimeout(context.Background(), telemetryFlushTimeout)
	defer emitterCancel()
	if err := emitter.Shutdown(emitterCtx); err != nil {
		logger.Warn("OTel emitter shutdown incomplete", "err", err)
	}
	apmCtx, apmCancel := context.WithTimeout(context.Background(), telemetryFlushTimeout)
	defer apmCancel()
	apm.ShutdownWithContext(apmCtx)
}
