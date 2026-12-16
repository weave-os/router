package postgres

import (
	"context"
	"fmt"

	"weave-os/router/internal/postgres/dbbudget"
	"weave-os/router/internal/sqlc"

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
