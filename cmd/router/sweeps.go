package main

import (
	"context"
	"log/slog"
	"time"

	"weave-os/router/internal/observability"
	"weave-os/router/internal/postgres"
	"weave-os/router/internal/router/sessionpin"

	"github.com/jackc/pgx/v5/pgxpool"
)

const orgSpendDecisionRetention = 90 * 24 * time.Hour

func runSessionPinSweep(ctx context.Context, store sessionpin.Store) {
	logger := observability.Get()
	ticker := time.NewTicker(1 * time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			sweepCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
			if err := store.SweepExpired(sweepCtx); err != nil {
				logger.Error("Session pin sweep failed", "err", err)
			}
			cancel()
		}
	}
}

func startSessionRetentionSweeps(
	logger *slog.Logger,
	clock *postgres.SessionTurnClockRepo,
	decisions orgSpendDecisionSweeper,
) {
	safeGo(logger, "session-turn-clock-sweep", func() { runSessionTurnClockSweep(context.Background(), clock) })
	safeGo(logger, "org-spend-decision-sweep", func() { runOrgSpendDecisionSweep(context.Background(), decisions) })
}

func runSessionTurnClockSweep(ctx context.Context, store *postgres.SessionTurnClockRepo) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			sweepCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
			if err := store.SweepExpired(sweepCtx); err != nil {
				observability.FromContext(ctx).Error("Session turn clock sweep failed", "err", err)
			}
			cancel()
		}
	}
}

type orgSpendDecisionSweeper interface {
	DeleteOrgSpendDecisionsBefore(ctx context.Context, cutoff time.Time) (int64, error)
}

func runOrgSpendDecisionSweep(ctx context.Context, store orgSpendDecisionSweeper) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			sweepCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
			deleted, err := store.DeleteOrgSpendDecisionsBefore(sweepCtx, time.Now().Add(-orgSpendDecisionRetention))
			if err != nil {
				observability.FromContext(ctx).Error("Org spend decision sweep failed", "err", err)
			} else if deleted > 0 {
				observability.FromContext(ctx).Info("Org spend decision sweep removed rows", "deleted", deleted)
			}
			cancel()
		}
	}
}

func runEscalationSweep(ctx context.Context, store escalationStateSweeper) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			sweepCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
			if err := store.SweepExpired(sweepCtx); err != nil {
				observability.FromContext(ctx).Error("Escalation state sweep failed", "err", err)
			}
			cancel()
		}
	}
}

func runOrgMonthlySpendReservationSweep(ctx context.Context, sweeper *postgres.OrgMonthlySpendReservationSweeper) {
	ticker := time.NewTicker(15 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			sweepCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
			reclaimed, err := sweeper.SweepExpired(sweepCtx)
			if err != nil {
				observability.FromContext(ctx).Error("Org monthly spend reservation sweep failed", "err", err)
			} else if reclaimed > 0 {
				observability.FromContext(ctx).Info("Reclaimed stranded org monthly spend reservations", "reservations", reclaimed)
			}
			cancel()
		}
	}
}

func startOrgMonthlySpendReservationSweep(logger *slog.Logger, pool *pgxpool.Pool) {
	safeGo(logger, "org-monthly-spend-reservation-sweep", func() {
		runOrgMonthlySpendReservationSweep(context.Background(), postgres.NewOrgMonthlySpendReservationSweeper(pool))
	})
}
