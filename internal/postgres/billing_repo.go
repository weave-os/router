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
	q := dbbudget.Queries(r.tx)
	feeEntryType := p.FeeEntryType
	if p.FeeUsdMicros == 0 {
		feeEntryType = p.EntryType
	}
	balanceAfter, err := q.DebitOrgCredits(ctx, sqlc.DebitOrgCreditsParams{
		OrganizationID:     p.OrganizationID,
		ChargedUsdMicros:   p.DeltaUsdMicros + p.FeeUsdMicros,
		DeltaUsdMicros:     p.DeltaUsdMicros,
		NotionalCostMicros: p.NotionalCostMicros,
		EntryType:          p.EntryType,
		FeeUsdMicros:       p.FeeUsdMicros,
		FeeEntryType:       feeEntryType,
		RouterRequestID:    stringPtrOrNil(p.RouterRequestID),
		RouterModel:        stringPtrOrNil(p.RouterModel),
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
	return balanceAfter, nil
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
		remaining := limitMicros - row.SpentUsdMicros - row.ReservedUsdMicros
		if remaining <= 0 {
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
		}); err != nil {
			return err
		}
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
		Bucket:         orgMonthlyBucket(time.Now()),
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

func orgMonthlyBucket(now time.Time) time.Time {
	y, m, _ := now.UTC().Date()
	return time.Date(y, m, 1, 0, 0, 0, 0, time.UTC)
}

func (r *BillingRepo) ReleaseOrgMonthlySpend(ctx context.Context, organizationID string, amountMicros int64, bucket time.Time) error {
	return dbbudget.Queries(r.tx).ReleaseOrgMonthlySpendReservation(ctx, sqlc.ReleaseOrgMonthlySpendReservationParams{
		OrganizationID: organizationID,
		AmountMicros:   amountMicros,
		Bucket:         pgtype.Date{Time: bucket, Valid: true},
	})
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

func parseOptionalUUID(value string) (uuid.UUID, bool) {
	parsed, err := uuid.Parse(value)
	return parsed, err == nil
}
