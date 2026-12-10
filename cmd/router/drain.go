package main

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/telemetry"
)

const attemptTelemetryDrainBudget = 5 * time.Second

func newAttemptTelemetrySink(store telemetry.InferenceAttemptStore, logger *slog.Logger) *dispatch.AsyncAttemptSink {
	return dispatch.NewAsyncAttemptSink(proxy.NewAttemptSink(store, logger), logger, dispatch.DefaultAttemptSinkQueueSize)
}

func drainServer(ctx context.Context, srv *http.Server, logger *slog.Logger, attemptTelemetry *dispatch.AsyncAttemptSink, waitForBackgroundWork func(context.Context)) {
	if err := srv.Shutdown(ctx); err != nil {
		logger.Error("Graceful shutdown failed", "err", err)
	}
	waitForBackgroundWork(ctx)
	telemetryCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), attemptTelemetryDrainBudget)
	defer cancel()
	if err := attemptTelemetry.Shutdown(telemetryCtx); err != nil {
		logger.Warn("Inference attempt telemetry drain incomplete", "err", err)
	}
}
