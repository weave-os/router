package postgres

import (
	"context"
	"time"

	"weave-os/router/internal/postgres/dbbudget"
	"weave-os/router/internal/sqlc"
	"weave-os/router/internal/telemetry/turnrecord"

	"github.com/jackc/pgx/v5/pgtype"
)

func (r *TelemetryRepo) GetTelemetryDashboardFacts(ctx context.Context, installationID string, from, to time.Time, granularity string) ([]turnrecord.TelemetryDashboardFact, error) {
	installation, err := dashboardInstallationFilter(installationID)
	if err != nil {
		return nil, err
	}
	rows, err := dbbudget.Queries(r.tx).GetTelemetryDashboardFacts(ctx, sqlc.GetTelemetryDashboardFactsParams{
		Granularity:    granularity,
		FromTime:       pgtype.Timestamptz{Time: from, Valid: true},
		ToTime:         pgtype.Timestamptz{Time: to, Valid: true},
		InstallationID: installation,
	})
	if err != nil {
		return nil, err
	}
	return mapRows(rows, func(row sqlc.GetTelemetryDashboardFactsRow) turnrecord.TelemetryDashboardFact {
		return turnrecord.TelemetryDashboardFact{
			Bucket:                 row.Bucket.Time,
			DecisionModel:          row.DecisionModel,
			DecisionProvider:       row.DecisionProvider,
			SubscriptionServed:     row.SubscriptionServed,
			DecisionType:           row.DecisionType,
			ComparisonRoutingModel: row.ComparisonRoutingModel,
			RequestCount:           row.RequestCount,
			InputTokens:            row.InputTokens,
			OutputTokens:           row.OutputTokens,
			CacheCreationTokens:    row.CacheCreationTokens,
			CacheReadTokens:        row.CacheReadTokens,
			ActualCostUSD:          microsToUSD(row.ActualCostUsd),
		}
	}), nil
}
