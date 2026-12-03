package main

import (
	"context"
	"log/slog"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"weave-os/router/internal/config"
	"weave-os/router/internal/postgres"
	"weave-os/router/internal/ratelimit"
	"weave-os/router/internal/server"

	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	routeRateLimiterErrorLogInterval     = time.Minute
	routeDefaultRequestsPerMinuteEnv     = "ROUTER_ROUTE_DEFAULT_REQUESTS_PER_MINUTE"
	managedRouteDefaultRequestsPerMinute = 2000
)

func withRouteRateLimiter(ctx context.Context, features server.Features, pool *pgxpool.Pool, mode server.DeploymentMode, logger *slog.Logger) server.Features {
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
	features.RouteDefaultRequestsPerMinute = routeDefaultRequestsPerMinute(config.GetOr(routeDefaultRequestsPerMinuteEnv, ""), mode, logger)
	return features
}

func routeDefaultRequestsPerMinute(raw string, mode server.DeploymentMode, logger *slog.Logger) int {
	fallback := 0
	if mode == server.DeploymentModeManaged {
		fallback = managedRouteDefaultRequestsPerMinute
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return fallback
	}
	perMinute, err := strconv.Atoi(raw)
	if err != nil || perMinute < 0 {
		logger.Warn("Ignoring invalid default route request limit", "env", routeDefaultRequestsPerMinuteEnv, "value", raw, "default", fallback)
		return fallback
	}
	return perMinute
}
