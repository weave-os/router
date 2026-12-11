package main

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"strconv"
	"time"

	"weave-os/router/internal/billing"
	"weave-os/router/internal/config"
	"weave-os/router/internal/postgres"
	servingpostgres "weave-os/router/internal/postgres/serving"
	"weave-os/router/internal/server"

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
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	tablesExist, err := repo.BillingTablesExist(ctx)
	cancel()
	switch {
	case err != nil:
		logger.Warn("Boot billing health check errored; defaulting to billing-enabled in managed mode", "err", err)
	case !tablesExist:
		logger.Warn("Billing tables missing from router schema; staying in BYOK-only mode. Apply db migration 0006_credit_billing to enable billing.")
		return nil
	default:
		logger.Info("Router billing enabled", "min_balance_usd_micros", billing.MinBalanceMicros, "byok_fee_rate", rate)
	}
	return billing.NewService(repo).WithByokFeeRate(rate).
		WithInternalTestPrepaid(servingpostgres.NewInternalTestBook(pool)).
		WithDelegatedSpend(repo).
		WithOrgSpendDecisionRecorder(postgres.NewOrgSpendDecisionRecorder(pool))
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
