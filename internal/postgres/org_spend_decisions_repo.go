package postgres

import (
	"context"
	"time"

	"weave-os/router/internal/analytics"
	"weave-os/router/internal/postgres/dbbudget"
	"weave-os/router/internal/sqlc"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
)

const orgSpendDecisionQueryTimeout = 30 * time.Second

type OrgSpendDecisionRepo struct {
	tx sqlc.DBTX
}

func NewOrgSpendDecisionRepo(tx sqlc.DBTX) *OrgSpendDecisionRepo {
	return &OrgSpendDecisionRepo{tx: tx}
}

var _ analytics.OrgSpendDecisionRepository = (*OrgSpendDecisionRepo)(nil)

func (r *OrgSpendDecisionRepo) DeleteOrgSpendDecisionsBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	return dbbudget.QueriesWithTimeout(r.tx, orgSpendDecisionQueryTimeout).
		DeleteOrgMonthlySpendDecisionsBefore(ctx, pgtype.Timestamptz{Time: cutoff, Valid: true})
}

func (r *OrgSpendDecisionRepo) GetOrgSpendDecisions(ctx context.Context, q analytics.OrgSpendDecisionQuery) ([]analytics.OrgSpendDecision, error) {
	params := sqlc.GetOrgMonthlySpendDecisionsParams{
		OrganizationID: q.OrganizationID,
		FromTime:       pgtype.Timestamptz{Time: q.Start, Valid: true},
		ToTime:         pgtype.Timestamptz{Time: q.End, Valid: true},
		RowLimit:       int32(q.Limit),
	}
	if !q.Cursor.IsZero() {
		params.AfterTime = pgtype.Timestamptz{Time: q.Cursor.RecordedAt, Valid: true}
		if parsed, err := uuid.Parse(q.Cursor.ID); err == nil {
			params.AfterID = pgtype.UUID{Bytes: parsed, Valid: true}
		}
	}
	rows, err := dbbudget.QueriesWithTimeout(r.tx, orgSpendDecisionQueryTimeout).GetOrgMonthlySpendDecisions(ctx, params)
	if err != nil {
		return nil, err
	}
	return mapRows(rows, orgSpendDecisionFromSQL), nil
}

func orgSpendDecisionFromSQL(row sqlc.GetOrgMonthlySpendDecisionsRow) analytics.OrgSpendDecision {
	decision := analytics.OrgSpendDecision{
		ID:                row.ID.String(),
		OrganizationID:    row.OrganizationID,
		APIKeyID:          uuidStringPtr(row.APIKeyID),
		RequestID:         row.RequestID,
		Month:             row.Month.Time.UTC(),
		Kind:              analytics.OrgSpendDecisionKind(row.Kind),
		BoundUSDMicros:    row.BoundUsdMicros,
		UnitUSDMicros:     row.UnitUsdMicros,
		SpentUSDMicros:    row.SpentUsdMicros,
		ReservedUSDMicros: row.ReservedUsdMicros,
		LimitUSDMicros:    row.LimitUsdMicros,
		HeadroomUSDMicros: row.HeadroomUsdMicros,
		CreatedAt:         row.CreatedAt.Time.UTC(),
		ServedModel:       row.DecisionModel,
		ServedProvider:    row.DecisionProvider,
		RequestedModel:    row.RequestedModel,
		EstimatedInTokens: int32PtrToInt64(row.EstimatedInputTokens),
		InputTokens:       int32PtrToInt64(row.InputTokens),
		OutputTokens:      int32PtrToInt64(row.OutputTokens),
	}
	if row.ActualInputCostUsd != nil && row.ActualOutputCostUsd != nil {
		cost := *row.ActualInputCostUsd + *row.ActualOutputCostUsd
		decision.ActualCostMicros = &cost
	}
	return decision
}
