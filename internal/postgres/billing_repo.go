package postgres

import (
	"context"
	"errors"
	"time"

	"weave-os/router/internal/billing"
	"weave-os/router/internal/postgres/dbbudget"
	"weave-os/router/internal/sqlc"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

type BillingRepo struct {
	tx sqlc.DBTX
}

func NewBillingRepo(tx sqlc.DBTX) *BillingRepo {
	return &BillingRepo{tx: tx}
}

var _ billing.Repo = (*BillingRepo)(nil)

func (r *BillingRepo) GetBalance(ctx context.Context, orgID string) (int64, error) {
	q := dbbudget.Queries(r.tx)
	balance, err := q.GetOrgCreditBalance(ctx, orgID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, billing.ErrBalanceRowMissing
		}
		return 0, err
	}
	return balance, nil
}

func (r *BillingRepo) HasActiveOverride(ctx context.Context, orgID string) (bool, error) {
	q := dbbudget.Queries(r.tx)
	override, err := q.GetActiveBillingOverride(ctx, orgID)
	if err != nil {
		return false, err
	}
	return override, nil
}

func (r *BillingRepo) DebitInference(ctx context.Context, p billing.DebitParams) (int64, error) {
	if p.ServedAt.IsZero() {
		p.ServedAt = time.Now().UTC()
	}
	if p.IdempotencyKey != "" && p.EntryType == billing.EntryTypeInference {
		if err := r.scheduleRecovery(ctx, p); err != nil {
			return 0, err
		}
	}
	q := dbbudget.Queries(r.tx)
	feeEntryType := p.FeeEntryType
	if p.FeeUsdMicros == 0 {
		feeEntryType = p.EntryType
	}
	admission, err := q.DebitOrgCredits(ctx, sqlc.DebitOrgCreditsParams{
		OrganizationID:     p.OrganizationID,
		ServedAt:           pgtype.Timestamptz{Time: p.ServedAt, Valid: true},
		ChargedUsdMicros:   p.DeltaUsdMicros + p.FeeUsdMicros,
		DeltaUsdMicros:     p.DeltaUsdMicros,
		NotionalCostMicros: p.NotionalCostMicros,
		EntryType:          p.EntryType,
		FeeUsdMicros:       p.FeeUsdMicros,
		FeeEntryType:       feeEntryType,
		RouterRequestID:    stringPtrOrNil(p.RouterRequestID),
		RouterModel:        stringPtrOrNil(p.RouterModel),
		IdempotencyKey:     stringPtrOrNil(p.IdempotencyKey),
		APIKeyID:           uuidOrNil(p.APIKeyID),
		DelegatedSessionID: stringPtrOrNil(p.DelegatedSessionID),
		DelegatedTaskID:    stringPtrOrNil(p.DelegatedTaskID),
		RouterUserID:       uuidOrNil(p.RouterUserID),
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, billing.ErrBalanceRowMissing
		}
		return 0, err
	}
	if !admission.Eligible {
		return 0, billing.ErrBalanceRowMissing
	}
	if admission.Debited {
		return admission.UpdatedBalance, nil
	}
	if !admission.BalanceExists {
		return 0, billing.ErrDebitReplayed
	}
	balance, err := r.GetBalance(ctx, p.OrganizationID)
	if err != nil {
		return 0, err
	}
	return balance, billing.ErrDebitReplayed
}

func (r *BillingRepo) GetDelegatedTokenSpend(ctx context.Context, issuerKeyID, sessionID, taskID string) (int64, int64, error) {
	issuer, err := uuid.Parse(issuerKeyID)
	if err != nil {
		return 0, 0, err
	}
	row, err := dbbudget.Queries(r.tx).GetDelegatedTokenSpend(ctx, sqlc.GetDelegatedTokenSpendParams{IssuerKeyID: issuer, SessionID: sessionID, TaskID: taskID})
	if err != nil {
		return 0, 0, err
	}
	return row.SessionSpentUsdMicros, row.TaskSpentUsdMicros, nil
}

func (r *BillingRepo) GetAPIKeySpend(ctx context.Context, apiKeyID string) (int64, *int64, bool, error) {
	parsed, ok := parseOptionalUUID(apiKeyID)
	if !ok {
		return 0, nil, false, nil
	}
	q := dbbudget.Queries(r.tx)
	row, err := q.GetModelRouterAPIKeySpend(ctx, parsed)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, nil, false, nil
		}
		return 0, nil, false, err
	}
	return row.SpentUsdMicros, row.SpendCapUsdMicros, true, nil
}

func (r *BillingRepo) GetUserMonthlySpendAndLimit(ctx context.Context, organizationID, routerUserID string) (int64, *int64, int64, error) {
	parsed, ok := parseOptionalUUID(routerUserID)
	if !ok {
		return 0, nil, 0, nil
	}
	q := dbbudget.Queries(r.tx)
	row, err := q.GetUserMonthlySpendAndLimit(ctx, sqlc.GetUserMonthlySpendAndLimitParams{
		RouterUserID:   parsed,
		OrganizationID: organizationID,
	})
	if err != nil {
		return 0, nil, 0, err
	}
	limit := row.OrgDefaultLimitUsdMicros
	if row.HasOverride {
		limit = row.OverrideLimitUsdMicros
	}
	return row.SpentUsdMicros, limit, row.GrantedUsdMicros, nil
}

func (r *BillingRepo) GetOrgMonthlySpendAndLimit(ctx context.Context, organizationID string) (int64, *int64, error) {
	q := dbbudget.Queries(r.tx)
	row, err := q.GetOrgMonthlySpendAndLimit(ctx, organizationID)
	if err != nil {
		return 0, nil, err
	}
	return row.SpentUsdMicros, row.OrgLimitUsdMicros, nil
}

func (r *BillingRepo) ReserveOrgMonthlySpend(ctx context.Context, organizationID string, boundMicros int64) (billing.OrgMonthlySpendReservationRow, error) {
	limitMicros, hasCap, err := r.orgMonthlyLimit(ctx, organizationID)
	if err != nil || !hasCap {
		return billing.OrgMonthlySpendReservationRow{HasCap: false}, err
	}
	var (
		claimed      int64
		spent        int64
		reservedHeld int64
		reserved     bool
		bucket       time.Time
		reservation  uuid.UUID
	)
	beginner, ok := r.tx.(interface {
		Begin(ctx context.Context) (pgx.Tx, error)
	})
	if !ok {
		return billing.OrgMonthlySpendReservationRow{}, errors.New("org monthly spend reservation requires a transactional handle")
	}
	err = pgx.BeginFunc(ctx, beginner, func(tx pgx.Tx) error {
		q := dbbudget.Queries(tx)
		if err := q.CreateOrgMonthlySpendRowIfMissing(ctx, organizationID); err != nil {
			return err
		}
		row, err := q.GetOrgMonthlySpendForUpdate(ctx, organizationID)
		if err != nil {
			return err
		}
		spent = row.SpentUsdMicros
		reservedHeld = row.ReservedUsdMicros
		bucket = row.Month.Time
		remaining := limitMicros - row.SpentUsdMicros - row.ReservedUsdMicros
		if remaining <= 0 || (remaining < boundMicros && row.ReservedUsdMicros > 0) {
			return nil
		}
		claimed = min(boundMicros, remaining)
		if claimed <= 0 {
			claimed = 1
		}
		if claimed > remaining {
			claimed = remaining
		}
		if err := q.AddOrgMonthlySpendReservation(ctx, sqlc.AddOrgMonthlySpendReservationParams{
			OrganizationID: organizationID,
			AmountMicros:   claimed,
			Month:          row.Month,
		}); err != nil {
			return err
		}
		reservationID, err := q.InsertOrgMonthlySpendReservation(ctx, sqlc.InsertOrgMonthlySpendReservationParams{
			OrganizationID: organizationID,
			Month:          row.Month,
			AmountMicros:   claimed,
		})
		if err != nil {
			return err
		}
		reservation = reservationID
		reservedHeld += claimed
		reserved = true
		return nil
	})
	if err != nil {
		return billing.OrgMonthlySpendReservationRow{}, err
	}
	return billing.OrgMonthlySpendReservationRow{
		HasCap:         true,
		Reserved:       reserved,
		ClaimedMicros:  claimed,
		SpentMicros:    spent,
		ReservedMicros: reservedHeld,
		LimitUsdMicros: &limitMicros,
		Bucket:         bucket,
		ReservationID:  reservation,
	}, nil
}

func (r *BillingRepo) orgMonthlyLimit(ctx context.Context, organizationID string) (int64, bool, error) {
	limit, err := dbbudget.Queries(r.tx).GetOrgMonthlyLimitValue(ctx, organizationID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, false, nil
		}
		return 0, false, err
	}
	if limit == nil {
		return 0, false, nil
	}
	return *limit, true, nil
}

func (r *BillingRepo) ReleaseOrgMonthlySpend(ctx context.Context, reservationID uuid.UUID) error {
	_, err := dbbudget.Queries(r.tx).ReleaseOrgMonthlySpendReservation(ctx, reservationID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	return err
}

func (r *BillingRepo) GetAutopayConfig(ctx context.Context, owner billing.Owner) (bool, int64, error) {
	if err := owner.Validate(); err != nil {
		return false, 0, err
	}
	q := dbbudget.Queries(r.tx)
	var enabled bool
	var threshold int64
	var err error
	switch owner.Kind {
	case billing.OwnerKindOrganization:
		row, queryErr := q.GetAutopayConfig(ctx, owner.OrganizationID)
		enabled, threshold, err = row.Enabled, row.ThresholdUsdMicros, queryErr
	default:
		return false, 0, billing.ErrInvalidOwner
	}
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, 0, nil
		}
		return false, 0, err
	}
	return enabled, threshold, nil
}

func (r *BillingRepo) BillingTablesExist(ctx context.Context) (bool, error) {
	q := dbbudget.Queries(r.tx)
	return q.CheckBillingTablesExist(ctx)
}

const billingIdempotencySchemaQuery = `
SELECT (
    EXISTS (
        SELECT 1 FROM information_schema.columns
        WHERE table_schema = 'router'
          AND table_name = 'organization_credit_ledger'
          AND column_name = 'idempotency_key'
    )
    AND EXISTS (
        SELECT 1
        FROM pg_catalog.pg_index i
        JOIN pg_catalog.pg_class idx ON idx.oid = i.indexrelid
        JOIN pg_catalog.pg_namespace idx_ns ON idx_ns.oid = idx.relnamespace
        JOIN pg_catalog.pg_class tbl ON tbl.oid = i.indrelid
        JOIN pg_catalog.pg_namespace tbl_ns ON tbl_ns.oid = tbl.relnamespace
        WHERE idx_ns.nspname = 'router'
          AND idx.relname = 'organization_credit_ledger_idempotency_idx'
          AND tbl_ns.nspname = 'router'
          AND tbl.relname = 'organization_credit_ledger'
          AND i.indisunique
          AND i.indisvalid
          AND pg_get_expr(i.indpred, i.indrelid) = '(idempotency_key IS NOT NULL)'
          AND to_regclass('router.pending_inference_debits') IS NOT NULL
          AND i.indnkeyatts = 3
          AND i.indkey[0] = (SELECT a.attnum FROM pg_catalog.pg_attribute a WHERE a.attrelid = i.indrelid AND a.attname = 'organization_id' AND NOT a.attisdropped)
          AND i.indkey[1] = (SELECT a.attnum FROM pg_catalog.pg_attribute a WHERE a.attrelid = i.indrelid AND a.attname = 'idempotency_key' AND NOT a.attisdropped)
          AND i.indkey[2] = (SELECT a.attnum FROM pg_catalog.pg_attribute a WHERE a.attrelid = i.indrelid AND a.attname = 'entry_type' AND NOT a.attisdropped)
    )
)`

func (r *BillingRepo) BillingIdempotencySchemaExists(ctx context.Context) (bool, error) {
	var ready bool
	if err := r.tx.QueryRow(ctx, billingIdempotencySchemaQuery).Scan(&ready); err != nil {
		return false, err
	}
	return ready, nil
}

func parseOptionalUUID(value string) (uuid.UUID, bool) {
	parsed, err := uuid.Parse(value)
	return parsed, err == nil
}
