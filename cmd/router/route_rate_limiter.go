package main

import (
	"context"
	"log/slog"
	"sync/atomic"
	"time"

	"weave-os/router/internal/postgres"
	"weave-os/router/internal/ratelimit"
	"weave-os/router/internal/server"

	"github.com/jackc/pgx/v5/pgxpool"
)

const routeRateLimiterErrorLogInterval = time.Minute

func withRouteRateLimiter(ctx context.Context, features server.Features, pool *pgxpool.Pool, logger *slog.Logger) server.Features {
	var lastLogged atomic.Int64
	limiter := ratelimit.NewSharedLimiter(postgres.NewRequestWindowRepo(pool), time.Now, func(err error) {
		now := time.Now()
		last := lastLogged.Load()
		if now.UnixNano()-last < int64(routeRateLimiterErrorLogInterval) || !lastLogged.CompareAndSwap(last, now.UnixNano()) {
			return
		}
		logger.Warn("Failed to sync installation route request counts", "err", err)
	})
	go limiter.Run(ctx, ratelimit.DefaultSyncInterval)
	features.RouteRateLimiter = limiter
	return features
}
