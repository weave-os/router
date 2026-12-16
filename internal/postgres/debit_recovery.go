package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"weave-os/router/internal/billing"
	"weave-os/router/internal/postgres/dbbudget"
	"weave-os/router/internal/sqlc"

	"github.com/jackc/pgx/v5"
)

func (r *BillingRepo) scheduleRecovery(ctx context.Context, debit billing.DebitParams) error {
	payload, err := json.Marshal(debit)
	if err != nil {
		return err
	}
	err = dbbudget.Queries(r.tx).InsertDebitRecovery(ctx, sqlc.InsertDebitRecoveryParams{
		OrganizationID: debit.OrganizationID, IdempotencyKey: debit.IdempotencyKey, Debit: payload,
	})
	if err != nil {
		return fmt.Errorf("persist failed inference debit: %w", err)
	}
	return nil
}

func (r *BillingRepo) ClaimDebitRecovery(ctx context.Context) (int64, billing.DebitParams, error) {
	row, err := dbbudget.Queries(r.tx).ClaimDebitRecovery(ctx)
	var debit billing.DebitParams
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, debit, nil
	}
	if err != nil {
		return 0, debit, err
	}
	if err = json.Unmarshal(row.Debit, &debit); err != nil {
		return 0, debit, err
	}
	if debit.IdempotencyKey == "" || debit.OrganizationID == "" || debit.EntryType != billing.EntryTypeInference || debit.ServedAt.IsZero() {
		return 0, debit, errors.New("invalid pending inference debit")
	}
	return row.ID, debit, nil
}

func (r *BillingRepo) DeleteDebitRecovery(ctx context.Context, id int64) error {
	return dbbudget.Queries(r.tx).DeleteDebitRecovery(ctx, id)
}
