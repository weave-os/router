package main

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"weave-os/router/internal/config"
	"weave-os/router/internal/postgres"
)

func configurePool(cfg *pgxpool.Config, logger *slog.Logger) {
	maxConns, minConns, err := config.PostgresPoolLimits()
	if err != nil {
		panic(err)
	}
	cfg.MaxConns = maxConns
	cfg.MinConns = minConns
	cfg.MaxConnLifetime = 30 * time.Minute
	cfg.MaxConnIdleTime = 10 * time.Minute
	cfg.HealthCheckPeriod = time.Minute
	if cfg.ConnConfig.DefaultQueryExecMode == pgx.QueryExecModeSimpleProtocol {
		logger.Warn("Simple query protocol is incompatible with per-row telemetry commits; using the extended protocol", "configured_mode", "simple_protocol")
		cfg.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeExec
	}
}

func startTelemetryWrites(repo *postgres.Repository, pool *pgxpool.Pool, logger *slog.Logger) func() {
	writer := repo.Telemetry.StartBatchedWrites(postgres.NewBatchSender(pool), logger)
	return sync.OnceFunc(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
		defer cancel()
		if err := writer.Close(ctx); err != nil {
			logger.Warn("Telemetry batch drain incomplete", "err", err)
		}
	})
}
