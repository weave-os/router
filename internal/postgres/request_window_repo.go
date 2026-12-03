package postgres

import (
	"context"
	"fmt"
	"time"

	"weave-os/router/internal/postgres/dbbudget"
	"weave-os/router/internal/ratelimit"
	"weave-os/router/internal/sqlc"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

type RequestWindowRepo struct{ pool *pgxpool.Pool }

func NewRequestWindowRepo(pool *pgxpool.Pool) *RequestWindowRepo {
	return &RequestWindowRepo{pool: pool}
}

func (r *RequestWindowRepo) AddRequests(ctx context.Context, key ratelimit.WindowKey, windowStart, previousWindowStart time.Time, count int64) (ratelimit.WindowTotals, error) {
	installationID, err := uuid.Parse(key.InstallationID)
	if err != nil {
		return ratelimit.WindowTotals{}, fmt.Errorf("parse installation id: %w", err)
	}
	row, err := dbbudget.Queries(r.pool).AddInstallationRequestWindowCount(ctx, sqlc.AddInstallationRequestWindowCountParams{
		InstallationID:      installationID,
		Surface:             string(key.Surface),
		WindowStart:         pgtype.Timestamptz{Time: windowStart, Valid: true},
		PreviousWindowStart: pgtype.Timestamptz{Time: previousWindowStart, Valid: true},
		RequestCount:        count,
	})
	if err != nil {
		return ratelimit.WindowTotals{}, err
	}
	return ratelimit.WindowTotals{Current: row.CurrentCount, Previous: row.PreviousCount}, nil
}

func (r *RequestWindowRepo) DeleteWindowsBefore(ctx context.Context, cutoff time.Time) error {
	_, err := dbbudget.Queries(r.pool).DeleteInstallationRequestWindowsBefore(ctx, pgtype.Timestamptz{Time: cutoff, Valid: true})
	return err
}
