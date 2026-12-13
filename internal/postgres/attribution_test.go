package postgres_test

import (
	"context"
	"testing"
	"time"

	"weave-os/router/internal/analytics"
	"weave-os/router/internal/auth"
	"weave-os/router/internal/postgres"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	pipelineKeyID       = "7a000000-0000-0000-0000-0000000000b2"
	secondPipelineKeyID = "7a000000-0000-0000-0000-0000000000b3"
)

func attributionFixture(t *testing.T) (context.Context, pgx.Tx) {
	t.Helper()
	ctx := context.Background()
	tx, err := testPool(t).Begin(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = tx.Rollback(ctx) })
	seedUsageFixture(t, ctx, tx)
	_, err = tx.Exec(ctx, "UPDATE router.model_router_request_telemetry SET credential_source = 'external_api_key' WHERE installation_id = $1 AND credential_source IS NULL", usageInstallation)
	require.NoError(t, err)
	for i, id := range []string{pipelineKeyID, secondPipelineKeyID} {
		label := []string{"Build", "QA"}[i]
		_, err := tx.Exec(ctx, `INSERT INTO router.model_router_api_keys
			(id, installation_id, external_id, name, key_prefix, key_hash, key_suffix, scope, attribution_kind, attribution_label)
			VALUES ($1, $2, $3::text, $3::text, 'rk_', $3::text, '0000', 'routing', 'pipeline', $3::text)`, id, usageInstallation, label)
		require.NoError(t, err)
		_, err = tx.Exec(ctx, `INSERT INTO router.model_router_request_telemetry
			(installation_id, request_id, trace_id, span_type, created_at, timestamp, router_user_id, api_key_id,
			 decision_model, decision_provider, requested_model, input_tokens, output_tokens, actual_input_cost_usd, actual_output_cost_usd, credential_source)
			VALUES ($1, $2, $2, 'router.upstream', '2026-11-20 10:30+00', '2026-11-20 10:30+00',
			        $3, $4, 'm-a', 'p-a', 'req-a', 15, 5, 400000, 100000, 'external_api_key')`, usageInstallation, label, usageUserID, id)
		require.NoError(t, err)
	}
	return ctx, tx
}

func TestUsageRepoAttributionGroupsAndFilters(t *testing.T) {
	ctx, tx := attributionFixture(t)
	repo := postgres.NewUsageRepo(tx)
	fetch := func(q analytics.UsageQuery) []analytics.UsageRow {
		q.Cursor.IngestedBefore = time.Date(2026, 11, 21, 0, 0, 0, 0, time.UTC)
		rows, err := repo.GetUsageRows(ctx, q)
		require.NoError(t, err)
		return rows
	}
	total := fetch(usageQuery())
	require.Len(t, total, 1)
	for _, groups := range [][]analytics.UsageGroup{
		{analytics.UsageGroupUser}, {analytics.UsageGroupAttribution},
		{analytics.UsageGroupUser, analytics.UsageGroupAttribution},
	} {
		for _, groupKey := range []bool{false, true} {
			q := usageQuery(groups...)
			if groupKey {
				q.Groups[analytics.UsageGroupAPIKey] = struct{}{}
			}
			rows := fetch(q)
			require.Len(t, rows, 3)
			assertUsageAttribution(t, q, rows, total[0])
			for offset, row := range rows {
				q.Limit, q.Cursor.Offset = 1, offset
				assert.Equal(t, []analytics.UsageRow{row}, fetch(q))
			}
			q.Cursor.Offset = len(rows)
			assert.Empty(t, fetch(q))
		}
	}

	q := usageQuery(analytics.UsageGroupUser, analytics.UsageGroupAttribution)
	q.Emails = []string{"dev@example.com"}
	rows := fetch(q)
	require.Len(t, rows, 1)
	assert.Equal(t, int64(2), rows[0].Requests)
	assert.Empty(t, rows[0].AttributionKind)

	for _, groups := range [][]analytics.UsageGroup{nil, {analytics.UsageGroupUser}} {
		q := usageQuery(groups...)
		q.APIKeyIDs = []string{pipelineKeyID}
		rows := fetch(q)
		require.Len(t, rows, 1)
		assertPipelineUsageRow(t, rows[0])
		assert.Equal(t, "Build", rows[0].AttributionLabel)
	}
}

func assertUsageAttribution(t *testing.T, q analytics.UsageQuery, rows []analytics.UsageRow, total analytics.UsageRow) {
	t.Helper()
	var cost, apiCost, input, output, cacheRead, cacheWrite int64
	var labels []string
	_, groupUser := q.Groups[analytics.UsageGroupUser]
	_, groupKey := q.Groups[analytics.UsageGroupAPIKey]
	for _, row := range rows {
		cost += row.CostUSDMicros
		apiCost += row.APIRateCostUSDMicros
		input += row.InputTokens
		output += row.OutputTokens
		cacheRead += row.CacheReadTokens
		cacheWrite += row.CacheWriteTokens
		if row.AttributionKind == "" {
			if groupUser {
				require.NotNil(t, row.RouterUserID)
				assert.Equal(t, usageUserID, *row.RouterUserID)
			} else {
				assert.Nil(t, row.RouterUserID)
			}
		} else {
			assertPipelineUsageRow(t, row)
			labels = append(labels, row.AttributionLabel)
		}
		assert.Equal(t, groupKey, row.APIKeyID != nil)
	}
	assert.ElementsMatch(t, []string{"Build", "QA"}, labels)
	assert.Equal(t,
		[]int64{total.CostUSDMicros, total.APIRateCostUSDMicros, total.InputTokens, total.OutputTokens, total.CacheReadTokens, total.CacheWriteTokens},
		[]int64{cost, apiCost, input, output, cacheRead, cacheWrite})
}

func assertPipelineUsageRow(t *testing.T, row analytics.UsageRow) {
	t.Helper()
	assert.Nil(t, row.RouterUserID)
	assert.Nil(t, row.Email)
	assert.Nil(t, row.DisplayName)
	assert.Equal(t, "pipeline", row.AttributionKind)
}

func TestTelemetryDashboardAttribution(t *testing.T) {
	ctx, tx := attributionFixture(t)
	repo := postgres.NewTelemetryRepo(tx)
	from := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	to := from.AddDate(0, 0, 1)
	facts, err := repo.GetTelemetryDashboardIndividualFacts(ctx, usageInstallation, from, to, "day")
	require.NoError(t, err)
	factLabels := map[string]string{}
	for _, row := range facts {
		if !row.Linked {
			factLabels[row.PersonID] = row.AttributionLabel
			assert.Empty(t, row.Email)
		}
	}
	drillDown, err := repo.GetTelemetryDashboardDrillDown(ctx, usageInstallation, from, to)
	require.NoError(t, err)
	drillLabels := map[string]string{}
	for _, row := range drillDown {
		if !row.Linked {
			drillLabels[row.PersonID] = row.AttributionLabel
			assert.Empty(t, row.Email)
		}
	}
	want := map[string]string{pipelineKeyID: "Build", secondPipelineKeyID: "QA"}
	assert.Equal(t, want, factLabels)
	assert.Equal(t, want, drillLabels)
}

func TestRotateAPIKeyKeepsAttribution(t *testing.T) {
	ctx, tx := attributionFixture(t)
	repo := postgres.NewRepository(tx, nil)
	svc := auth.NewService(nil, repo.APIKeys, nil, nil, auth.NoOpAPIKeyCache{}, nil, time.Now)
	key, _, err := svc.RotateAPIKey(ctx, usageInstallation, pipelineKeyID, nil)
	require.NoError(t, err)
	assert.NotEqual(t, pipelineKeyID, key.ID)
	assert.Equal(t, auth.AttributionPipeline, key.AttributionKind)
	assert.Equal(t, "Build", key.AttributionLabel)
}

func TestAPIKeyAttributionConstraintAndUpdate(t *testing.T) {
	ctx, tx := attributionFixture(t)
	rejectInvalidAttribution(t, ctx, tx)

	repo := postgres.NewRepository(tx, nil)
	svc := auth.NewService(nil, repo.APIKeys, nil, nil, auth.NoOpAPIKeyCache{}, nil, time.Now)
	key, err := svc.SetAPIKeyAttribution(ctx, usageInstallation, usageAPIKeyID, auth.APIKeyAttribution{Kind: auth.AttributionProject, Label: " Games "})
	require.NoError(t, err)
	assert.Equal(t, auth.AttributionProject, key.AttributionKind)
	assert.Equal(t, "Games", key.AttributionLabel)
	_, err = svc.SetAPIKeyAttribution(ctx, usageOtherInstallation, usageAPIKeyID, auth.APIKeyAttribution{Kind: auth.AttributionPerson})
	require.ErrorIs(t, err, auth.ErrAPIKeyNotFound)
}

func rejectInvalidAttribution(t *testing.T, ctx context.Context, tx pgx.Tx) {
	t.Helper()
	for _, invalid := range []auth.APIKeyAttribution{
		{Kind: auth.AttributionPerson, Label: "Not allowed"},
		{Kind: auth.AttributionPipeline},
		{Kind: auth.AttributionProject, Label: " "},
		{Kind: auth.AttributionProject, Label: "0123456789012345678901234567890123456789012345678901234567890123456"},
	} {
		// pgx implements a nested transaction as a savepoint so each
		// violation can be checked without aborting the test fixture.
		savepoint, err := tx.Begin(ctx)
		require.NoError(t, err)
		_, err = savepoint.Exec(ctx, `UPDATE router.model_router_api_keys
			SET attribution_kind = $2, attribution_label = NULLIF($3::text, '') WHERE id = $1`,
			usageAPIKeyID, string(invalid.Kind), invalid.Label)
		require.NoError(t, savepoint.Rollback(ctx))
		var pgErr *pgconn.PgError
		require.ErrorAs(t, err, &pgErr)
		assert.Equal(t, "23514", pgErr.Code)
		assert.Equal(t, "api_key_attribution_label_check", pgErr.ConstraintName)
	}
}

func TestUsageRepoRetaggingRebucketsPastSpend(t *testing.T) {
	ctx, tx := attributionFixture(t)
	usage := postgres.NewUsageRepo(tx)
	q := usageQuery(analytics.UsageGroupUser)
	q.APIKeyIDs = []string{pipelineKeyID}

	before, err := usage.GetUsageRows(ctx, q)
	require.NoError(t, err)
	require.Len(t, before, 1)
	assertPipelineUsageRow(t, before[0])

	repo := postgres.NewRepository(tx, nil)
	svc := auth.NewService(nil, repo.APIKeys, nil, nil, auth.NoOpAPIKeyCache{}, nil, time.Now)
	_, err = svc.SetAPIKeyAttribution(ctx, usageInstallation, pipelineKeyID, auth.APIKeyAttribution{Kind: auth.AttributionPerson})
	require.NoError(t, err)

	after, err := usage.GetUsageRows(ctx, q)
	require.NoError(t, err)
	require.Len(t, after, 1)
	want := before[0]
	userID, email, displayName := usageUserID, "dev@example.com", "Dev"
	want.RouterUserID, want.Email, want.DisplayName = &userID, &email, &displayName
	want.AttributionKind, want.AttributionLabel = "", ""
	assert.Equal(t, want, after[0], "only the reporting bucket changes")
}
