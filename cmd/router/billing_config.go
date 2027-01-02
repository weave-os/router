package main

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"weave-os/router/internal/billing"
	"weave-os/router/internal/config"
	"weave-os/router/internal/flags"
	"weave-os/router/internal/postgres"
	servingpostgres "weave-os/router/internal/postgres/serving"
	"weave-os/router/internal/server"

	"github.com/cenkalti/backoff/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func configureBilling(mode server.DeploymentMode, logger *slog.Logger, pool *pgxpool.Pool) *billing.Service {
	if mode != server.DeploymentModeManaged {
		return nil
	}
	rate, err := configuredByokFeeRate()
	if err != nil {
		logger.Error("Refusing to boot with invalid billing configuration", "err", err)
		panic(err)
	}
	repo := postgres.NewBillingRepo(pool)
	delays := backoff.NewExponentialBackOff()
	delays.InitialInterval = time.Second
	delays.MaxInterval = 8 * time.Second
	plan, err := resolveManagedBilling(context.Background(), repo, logger, delays)
	if err != nil {
		logger.Error("Refusing to boot with unverified billing schema", "err", err)
		panic(err)
	}
	if !plan.Enabled {
		logger.Warn("Billing tables missing from router schema; staying in BYOK-only mode. Apply billing migrations to enable billing.")
		return nil
	}
	logger.Info("Router billing enabled", "min_balance_usd_micros", billing.MinBalanceMicros, "byok_fee_rate", rate)
	return billing.NewService(repo).WithByokFeeRate(rate).
		WithRouterServiceCapture(routerServiceCaptureEnabled()).
		WithInternalTestPrepaid(servingpostgres.NewInternalTestBook(pool)).
		WithDelegatedSpend(repo)
}

func routerServiceCaptureEnabled() bool {
	def, ok := flags.Lookup(flags.KeyRouterServiceCapture)
	if !ok {
		panic("router service capture flag is not registered")
	}
	return config.GetOr(def.EnvVar, "false") == "true"
}

func configuredByokFeeRate() (float64, error) {
	raw := config.GetOr("BYOK_FEE_RATE", "")
	if raw == "" {
		return billing.DefaultByokFeeRate, nil
	}
	rate, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(rate) || math.IsInf(rate, 0) {
		return 0, errors.New("BYOK_FEE_RATE must be a finite number")
	}
	if rate < 0 {
		return 0, errors.New("BYOK_FEE_RATE must not be negative")
	}
	if rate > billing.MaxByokFeeRate {
		return 0, errors.New("BYOK_FEE_RATE must not exceed 1 (100%)")
	}
	return rate, nil
}

func startProcessWithDebitRecovery(svc *billing.Service, pool *pgxpool.Pool) (context.Context, context.CancelFunc) {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	if svc == nil {
		return ctx, stop
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		svc.RunDebitRecovery(ctx, postgres.NewBillingRepo(pool))
	}()
	return ctx, func() { stop(); <-done }
}
