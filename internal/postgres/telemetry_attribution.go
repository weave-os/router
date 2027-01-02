package postgres

import (
	"context"
	"time"

	"weave-os/router/internal/postgres/dbbudget"
	"weave-os/router/internal/sqlc"
	"weave-os/router/internal/telemetry/turnrecord"

	"github.com/jackc/pgx/v5/pgtype"
)

func (r *TelemetryRepo) GetTelemetryDashboardDrillDown(ctx context.Context, installationID string, from, to time.Time) ([]turnrecord.TelemetryDrillDownRow, error) {
	installation, err := dashboardInstallationFilter(installationID)
	if err != nil {
		return nil, err
	}
	rows, err := dbbudget.Queries(r.tx).GetTelemetryDashboardDrillDown(ctx, sqlc.GetTelemetryDashboardDrillDownParams{
		FromTime:       pgtype.Timestamptz{Time: from, Valid: true},
		ToTime:         pgtype.Timestamptz{Time: to, Valid: true},
		InstallationID: installation,
	})
	if err != nil {
		return nil, err
	}
	return mapRows(rows, func(row sqlc.GetTelemetryDashboardDrillDownRow) turnrecord.TelemetryDrillDownRow {
		return turnrecord.TelemetryDrillDownRow{
			AttributionLabel: row.AttributionLabel,
			TelemetryDashboardFact: turnrecord.TelemetryDashboardFact{
				Bucket:                 row.StartedAt.Time,
				DecisionModel:          row.DecisionModel,
				SubscriptionServed:     row.SubscriptionServed,
				DecisionType:           row.DecisionType,
				ComparisonRoutingModel: row.ComparisonRoutingModel,
				RequestCount:           row.RequestCount,
				InputTokens:            row.InputTokens,
				OutputTokens:           row.OutputTokens,
				CacheCreationTokens:    row.CacheCreationTokens,
				CacheReadTokens:        row.CacheReadTokens,
				ActualCostUSD:          microsToUSD(row.ActualCostUsd),
			},
			PersonID:       row.PersonID,
			Linked:         row.Linked,
			DisplayName:    row.DisplayName,
			Email:          row.Email,
			SessionID:      row.SessionID,
			ClientApp:      row.ClientApp,
			RequestedModel: row.RequestedModel,
			Providers:      row.Providers,
			StartedAt:      row.StartedAt.Time,
			FinishedAt:     row.FinishedAt.Time,
		}
	}), nil
}

func (r *TelemetryRepo) GetTelemetryDashboardIndividualFacts(ctx context.Context, installationID string, from, to time.Time, granularity string) ([]turnrecord.TelemetryIndividualFact, error) {
	installation, err := dashboardInstallationFilter(installationID)
	if err != nil {
		return nil, err
	}
	rows, err := dbbudget.Queries(r.tx).GetTelemetryDashboardIndividualFacts(ctx, sqlc.GetTelemetryDashboardIndividualFactsParams{
		Granularity:    granularity,
		FromTime:       pgtype.Timestamptz{Time: from, Valid: true},
		ToTime:         pgtype.Timestamptz{Time: to, Valid: true},
		InstallationID: installation,
	})
	if err != nil {
		return nil, err
	}
	return mapRows(rows, func(row sqlc.GetTelemetryDashboardIndividualFactsRow) turnrecord.TelemetryIndividualFact {
		return turnrecord.TelemetryIndividualFact{
			AttributionLabel: row.AttributionLabel,
			TelemetryDashboardFact: turnrecord.TelemetryDashboardFact{
				Bucket:                 row.Bucket.Time,
				DecisionModel:          row.DecisionModel,
				SubscriptionServed:     row.SubscriptionServed,
				DecisionType:           row.DecisionType,
				ComparisonRoutingModel: row.ComparisonRoutingModel,
				RequestCount:           row.RequestCount,
				InputTokens:            row.InputTokens,
				OutputTokens:           row.OutputTokens,
				CacheCreationTokens:    row.CacheCreationTokens,
				CacheReadTokens:        row.CacheReadTokens,
				ActualCostUSD:          microsToUSD(row.ActualCostUsd),
			},
			PersonID:    row.PersonID,
			Linked:      row.Linked,
			DisplayName: row.DisplayName,
			Email:       row.Email,
		}
	}), nil
}
