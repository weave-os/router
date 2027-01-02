package postgres

import (
	"context"
	"fmt"
	"time"

	"weave-os/router/internal/postgres/dbbudget"
	"weave-os/router/internal/sqlc"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	orgMonthlySpendReservationLease     = 2 * time.Hour
	orgMonthlySpendReservationRetention = 7 * 24 * time.Hour
	orgMonthlySpendSweepBatchSize       = 256
)

type OrgMonthlySpendReservationSweeper struct {
	pool *pgxpool.Pool
}

func NewOrgMonthlySpendReservationSweeper(pool *pgxpool.Pool) *OrgMonthlySpendReservationSweeper {
	return &OrgMonthlySpendReservationSweeper{pool: pool}
}

func (s *OrgMonthlySpendReservationSweeper) SweepExpired(ctx context.Context) (int64, error) {
	queries := dbbudget.Queries(s.pool)
	reclaimed, err := queries.SweepStaleOrgMonthlySpendReservations(ctx, sqlc.SweepStaleOrgMonthlySpendReservationsParams{
		Lease:     pgtype.Interval{Microseconds: int64(orgMonthlySpendReservationLease / time.Microsecond), Valid: true},
		BatchSize: orgMonthlySpendSweepBatchSize,
	})
	if err != nil {
		return 0, fmt.Errorf("sweep stale org monthly spend reservations: %w", err)
	}
	if _, err := queries.DeleteReleasedOrgMonthlySpendReservations(ctx, pgtype.Interval{
		Microseconds: int64(orgMonthlySpendReservationRetention / time.Microsecond),
		Valid:        true,
	}); err != nil {
		return reclaimed, fmt.Errorf("prune released org monthly spend reservations: %w", err)
	}
	return reclaimed, nil
}
