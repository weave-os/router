package postgres

import (
	"context"

	"weave-os/router/internal/billing"
	"weave-os/router/internal/postgres/dbbudget"
	"weave-os/router/internal/sqlc"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
)

type OrgSpendDecisionRecorder struct {
	tx sqlc.DBTX
}

func NewOrgSpendDecisionRecorder(tx sqlc.DBTX) *OrgSpendDecisionRecorder {
	return &OrgSpendDecisionRecorder{tx: tx}
}

var _ billing.OrgSpendDecisionRecorder = (*OrgSpendDecisionRecorder)(nil)

func (r *OrgSpendDecisionRecorder) RecordOrgSpendDecision(ctx context.Context, in billing.OrgSpendDecisionRecord) error {
	params := sqlc.InsertOrgMonthlySpendDecisionParams{
		OrganizationID:    in.OrganizationID,
		RequestID:         in.RequestID,
		Month:             pgtype.Date{Time: in.Month, Valid: !in.Month.IsZero()},
		Kind:              in.Kind,
		BoundUsdMicros:    in.BoundUSDMicros,
		UnitUsdMicros:     in.UnitUSDMicros,
		SpentUsdMicros:    in.SpentUSDMicros,
		ReservedUsdMicros: in.ReservedUSDMicros,
		LimitUsdMicros:    in.LimitUSDMicros,
		HeadroomUsdMicros: in.HeadroomUSDMicros,
	}
	if parsed, err := uuid.Parse(in.InstallationID); err == nil {
		params.InstallationID = pgtype.UUID{Bytes: parsed, Valid: true}
	}
	if parsed, err := uuid.Parse(in.APIKeyID); err == nil {
		params.APIKeyID = pgtype.UUID{Bytes: parsed, Valid: true}
	}
	return dbbudget.Queries(r.tx).InsertOrgMonthlySpendDecision(ctx, params)
}
