package postgres_test

import (
	"context"
	"testing"
	"time"

	"weave-os/router/internal/postgres"
	"weave-os/router/internal/telemetry/turnrecord"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The facts query groups by the turn-type expression, not by its projection
// ordinal: that ordinal sits past the aggregate columns, and Postgres rejects
// grouping by an aggregate, which would fail every series and the report
// summary rather than only the activity chart. Gated on ROUTER_TEST_DATABASE_URL
// (see flag_definitions_test.go).
func TestDashboardFactsGroupByTurnTypeAgainstPostgres(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)
	exec := func(ctx context.Context, sql string, args ...any) error {
		_, err := pool.Exec(ctx, sql, args...)
		return err
	}
	repo := postgres.NewTelemetryRepo(pool)

	from := time.Date(2001, 3, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(2001, 3, 2, 0, 0, 0, 0, time.UTC)
	at := time.Date(2001, 3, 1, 9, 0, 0, 0, time.UTC)

	installation := uuid.New()
	require.NoError(t, exec(ctx, "INSERT INTO router.model_router_installations (id, external_id, name) VALUES ($1, $2, $2)", installation, installation.String()[:30]))
	t.Cleanup(func() {
		assert.NoError(t, exec(context.WithoutCancel(ctx), "DELETE FROM router.model_router_request_telemetry WHERE installation_id = $1", installation))
		assert.NoError(t, exec(context.WithoutCancel(ctx), "DELETE FROM router.model_router_installations WHERE id = $1", installation))
	})

	for _, turnType := range []string{"main_loop", "tool_result", "compaction", "", "legacy"} {
		require.NoError(t, repo.InsertRequestTelemetry(ctx, turnrecord.InsertTelemetryParams{
			InstallationID:     installation.String(),
			RequestID:          uuid.NewString(),
			SpanType:           "router.upstream",
			TraceID:            uuid.NewString(),
			SessionID:          "session-" + turnType,
			Timestamp:          at,
			RequestedModel:     "claude-haiku-4-5",
			DecisionModel:      "claude-haiku-4-5",
			DecisionProvider:   "anthropic",
			CredentialSource:   "api",
			InputTokens:        10,
			OutputTokens:       5,
			ActualInputCostUSD: 0.01,
			TurnType:           turnType,
		}))
	}

	// Rows written before the turn_type column existed hold NULL, not ''.
	require.NoError(t, exec(ctx, "UPDATE router.model_router_request_telemetry SET turn_type = NULL WHERE installation_id = $1 AND turn_type = 'legacy'", installation))

	facts, err := repo.GetTelemetryDashboardFacts(ctx, installation.String(), from, to, "day")
	require.NoError(t, err)

	byTurnType := map[string]int64{}
	for _, fact := range facts {
		byTurnType[fact.TurnType] += fact.RequestCount
	}
	assert.Equal(t, map[string]int64{"main_loop": 1, "tool_result": 1, "compaction": 1, "": 2}, byTurnType)

	drillDown, err := repo.GetTelemetryDashboardDrillDown(ctx, installation.String(), from, to)
	require.NoError(t, err)
	drillTurnTypes := map[string]bool{}
	for _, row := range drillDown {
		drillTurnTypes[row.TurnType] = true
	}
	for turnType := range byTurnType {
		assert.True(t, drillTurnTypes[turnType], "drill-down dropped turn type %q", turnType)
	}
}
