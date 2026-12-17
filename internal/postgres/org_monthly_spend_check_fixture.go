package postgres

import (
	"context"
	"fmt"
	"time"

	"weave-os/router/internal/postgres/dbbudget"
	"weave-os/router/internal/sqlc"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

type OrgMonthlySpendCheckFixture struct {
	queries *sqlc.Queries
	orgID   string
}

func NewOrgMonthlySpendCheckFixture(pool *pgxpool.Pool, orgID string) *OrgMonthlySpendCheckFixture {
	return &OrgMonthlySpendCheckFixture{queries: dbbudget.Queries(pool), orgID: orgID}
}

func (f *OrgMonthlySpendCheckFixture) CreateCap(ctx context.Context, limitMicros int64) error {
	return f.queries.CreateOrgMonthlySpendCheckCap(ctx, sqlc.CreateOrgMonthlySpendCheckCapParams{
		OrganizationID: f.orgID,
		LimitUsdMicros: limitMicros,
	})
}

func (f *OrgMonthlySpendCheckFixture) Reserved(ctx context.Context) (int64, error) {
	return f.queries.GetOrgMonthlySpendCheckReserved(ctx, f.orgID)
}

func (f *OrgMonthlySpendCheckFixture) AgeReservation(ctx context.Context, reservationID uuid.UUID, age time.Duration) error {
	return f.queries.MarkOrgMonthlySpendCheckReservationStale(ctx, sqlc.MarkOrgMonthlySpendCheckReservationStaleParams{
		ReservationID:  reservationID,
		OrganizationID: f.orgID,
		Age:            pgtype.Interval{Microseconds: int64(age / time.Microsecond), Valid: true},
	})
}

func (f *OrgMonthlySpendCheckFixture) BackdateRelease(ctx context.Context, reservationID uuid.UUID, age time.Duration) error {
	return f.queries.MarkOrgMonthlySpendCheckReservationReleased(ctx, sqlc.MarkOrgMonthlySpendCheckReservationReleasedParams{
		ReservationID:  reservationID,
		OrganizationID: f.orgID,
		Age:            pgtype.Interval{Microseconds: int64(age / time.Microsecond), Valid: true},
	})
}

func (f *OrgMonthlySpendCheckFixture) HasReservation(ctx context.Context, reservationID uuid.UUID) (bool, error) {
	return f.queries.HasOrgMonthlySpendCheckReservation(ctx, sqlc.HasOrgMonthlySpendCheckReservationParams{
		ReservationID:  reservationID,
		OrganizationID: f.orgID,
	})
}

func (f *OrgMonthlySpendCheckFixture) Cleanup(ctx context.Context) error {
	if err := f.queries.DeleteOrgMonthlySpendCheckReservations(ctx, f.orgID); err != nil {
		return fmt.Errorf("delete org monthly spend reservations: %w", err)
	}
	if err := f.queries.DeleteOrgMonthlySpendCheckCounter(ctx, f.orgID); err != nil {
		return fmt.Errorf("delete org monthly spend counter: %w", err)
	}
	if err := f.queries.DeleteOrgMonthlySpendCheckFixture(ctx, f.orgID); err != nil {
		return fmt.Errorf("delete org monthly spend cap: %w", err)
	}
	return nil
}
