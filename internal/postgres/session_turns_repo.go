package postgres

import (
	"context"

	"weave-os/router/internal/postgres/dbbudget"
	"weave-os/router/internal/sqlc"
	"weave-os/router/internal/telemetry/turnrecord"

	"github.com/google/uuid"
)

var _ turnrecord.SessionTurnsRepository = (*TelemetryRepo)(nil)

func (r *TelemetryRepo) GetSessionTurns(ctx context.Context, installationID, sessionID string, limit int32) ([]turnrecord.SessionTurn, error) {
	id, err := uuid.Parse(installationID)
	if err != nil {
		return nil, err
	}
	q := dbbudget.Queries(r.tx)
	rows, err := q.GetSessionTurns(ctx, sqlc.GetSessionTurnsParams{
		InstallationID: id,
		SessionID:      sessionID,
		RowLimit:       limit,
	})
	if err != nil {
		return nil, err
	}
	out := make([]turnrecord.SessionTurn, 0, len(rows))
	for _, row := range rows {
		out = append(out, turnrecord.SessionTurn{
			Timestamp:               row.Timestamp.Time,
			RequestID:               row.RequestID,
			TurnType:                row.TurnType,
			RequestedModel:          row.RequestedModel,
			DecisionModel:           row.DecisionModel,
			DecisionProvider:        row.DecisionProvider,
			DecisionReason:          row.DecisionReason,
			ClassifierLabel:         row.ClassifierPredictedLabel,
			FallbackReason:          row.FallbackReason,
			StickyHit:               row.StickyHit,
			ClassifierProbabilities: row.ClassifierProbabilities,
			CandidateScores:         row.CandidateScores,
			InputTokens:             row.InputTokens,
			OutputTokens:            row.OutputTokens,
			ActualCostUSDMicros:     row.ActualCostUsdMicros,
			RequestedCostUSDMicros:  row.RequestedCostUsdMicros,
			TotalLatencyMs:          row.TotalLatencyMs,
			BlindExperiment:         row.BlindExperiment,
		})
	}
	return out, nil
}
