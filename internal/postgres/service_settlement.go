package postgres

import (
	"context"
	"encoding/json"
	"errors"

	"weave-os/router/internal/billing"
	"weave-os/router/internal/postgres/dbbudget"
	"weave-os/router/internal/sqlc"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

func (r *BillingRepo) debitWithSettlement(ctx context.Context, p billing.DebitParams) (int64, error) {
	var balance int64
	var debitErr error
	err := pgx.BeginFunc(ctx, dbbudget.NewDBTX(r.tx), func(tx pgx.Tx) error {
		balance, debitErr = NewBillingRepo(tx).applyDebit(ctx, p)
		if errors.Is(debitErr, billing.ErrDebitReplayed) {
			return nil
		}
		if debitErr != nil {
			return debitErr
		}
		facts, err := json.Marshal(p.Settlement.Facts)
		if err != nil {
			return err
		}
		return dbbudget.Queries(tx).InsertRouterServiceSettlement(ctx, sqlc.InsertRouterServiceSettlementParams{
			OrganizationID: p.OrganizationID,
			ActionID:       p.IdempotencyKey,
			AdmittedAt:     pgtype.Timestamptz{Time: p.Settlement.AdmittedAt, Valid: true},
			SettledAt:      pgtype.Timestamptz{Time: p.ServedAt, Valid: true},
			Facts:          facts,
		})
	})
	if err != nil {
		return 0, err
	}
	return balance, debitErr
}
