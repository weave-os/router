// Run against a disposable, migrated PostgreSQL fixture:
//
//	ROUTER_TEST_DATABASE_URL=... go test ./scripts/telemetry_aggregate_check -count=1 -v
package telemetry_aggregate_check_test

import (
	"context"
	"math"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/postgres"
	"weave-os/router/internal/telemetry/turnrecord"
)

const fixtureModel = "token-total-fixture"

type tokenPair struct{ input, output *int32 }

func tokens(input, output int32) tokenPair {
	return tokenPair{input: &input, output: &output}
}

func TestTelemetryTokenTotals(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	conn := connectFixture(t, ctx)
	defer func() { _ = conn.Close(ctx) }()

	from := time.Date(2002, time.April, 2, 12, 0, 0, 0, time.UTC)
	to := from.Add(time.Hour)
	partialInput, partialOutput := int32(5), int32(7)
	for _, tc := range []struct {
		name  string
		rows  []tokenPair
		total int64
	}{
		{"int32_limit", []tokenPair{tokens(math.MaxInt32-1, 1)}, math.MaxInt32},
		{"one_above_int32", []tokenPair{tokens(math.MaxInt32, 1)}, int64(math.MaxInt32) + 1},
		{"both_counters_at_int32_limit", []tokenPair{tokens(math.MaxInt32, math.MaxInt32)}, 2 * int64(math.MaxInt32)},
		{"sum_across_rows_above_int32", []tokenPair{tokens(math.MaxInt32, 0), tokens(1, 0)}, int64(math.MaxInt32) + 1},
		{"historical_null_counters", []tokenPair{{input: &partialInput}, {output: &partialOutput}, {}}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx, err := conn.Begin(ctx)
			require.NoError(t, err)
			defer rollbackFixture(t, ctx, tx)
			_, err = tx.Exec(ctx, "SET LOCAL TIME ZONE 'UTC'")
			require.NoError(t, err)

			installation := insertInstallation(t, ctx, tx)
			for _, pair := range tc.rows {
				insertSpan(t, ctx, tx, installation, "router.upstream", from, pair)
			}
			other := insertInstallation(t, ctx, tx)
			insertSpan(t, ctx, tx, other, "router.upstream", from, tokens(10, 20))
			overflow := tokens(math.MaxInt32, math.MaxInt32)
			insertSpan(t, ctx, tx, installation, "router.decision", from, overflow)
			insertSpan(t, ctx, tx, installation, "router.upstream", to, overflow)

			for _, scope := range []struct {
				name       string
				all        bool
				tokenTotal int64
				requests   int64
			}{
				{"installation", false, tc.total, int64(len(tc.rows))},
				{"all_installations", true, tc.total + 30, int64(len(tc.rows)) + 1},
			} {
				t.Run(scope.name+"/summary", func(t *testing.T) {
					repo := repoForQuery(t, ctx, tx)
					var summary turnrecord.TelemetrySummary
					var err error
					if scope.all {
						summary, err = repo.GetTelemetrySummaryAll(ctx, from, to)
					} else {
						summary, err = repo.GetTelemetrySummary(ctx, installation, from, to)
					}
					require.NoError(t, err)
					require.Equal(t, scope.tokenTotal, summary.TotalTokens)
					require.Equal(t, scope.requests, summary.RequestCount)
				})
				for _, bucket := range []struct {
					granularity string
					start       time.Time
				}{
					{"hour", from},
					{"day", from.Truncate(24 * time.Hour)},
					{"week", time.Date(2002, time.April, 1, 0, 0, 0, 0, time.UTC)},
				} {
					t.Run(scope.name+"/model/"+bucket.granularity, func(t *testing.T) {
						repo := repoForQuery(t, ctx, tx)
						var rows []turnrecord.TelemetryModelBucket
						var err error
						if scope.all {
							rows, err = repo.GetTelemetryModelBreakdownAll(ctx, from, to, bucket.granularity)
						} else {
							rows, err = repo.GetTelemetryModelBreakdown(ctx, installation, from, to, bucket.granularity)
						}
						require.NoError(t, err)
						require.Len(t, rows, 1)
						require.True(t, rows[0].Bucket.Equal(bucket.start), "bucket = %s, want %s", rows[0].Bucket, bucket.start)
						require.Equal(t, fixtureModel, rows[0].DecisionModel)
						require.Equal(t, scope.tokenTotal, rows[0].TotalTokens)
						require.Equal(t, scope.requests, rows[0].RequestCount)
					})
				}
			}
		})
	}
}

func connectFixture(t *testing.T, ctx context.Context) *pgx.Conn {
	t.Helper()
	dsn := os.Getenv("ROUTER_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("ROUTER_TEST_DATABASE_URL must name a disposable, migrated PostgreSQL fixture")
	}
	config, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal("invalid ROUTER_TEST_DATABASE_URL")
	}
	require.True(t, localFixtureHost(config.Host), "fixture database must use a loopback IP or /private/tmp/weave-dash-* socket directory")
	for _, fallback := range config.Fallbacks {
		require.True(t, localFixtureHost(fallback.Host), "fixture database fallback must also be local")
	}
	conn, err := pgx.ConnectConfig(ctx, config)
	require.NoError(t, err)
	return conn
}

func localFixtureHost(host string) bool {
	ip, err := netip.ParseAddr(host)
	if err == nil {
		return ip.Unmap().IsLoopback()
	}
	dir, name := filepath.Split(host)
	return dir == "/private/tmp/" && strings.HasPrefix(name, "weave-dash-")
}

func insertInstallation(t *testing.T, ctx context.Context, tx pgx.Tx) string {
	t.Helper()
	id := uuid.NewString()
	_, err := tx.Exec(ctx, `INSERT INTO router.model_router_installations (id, external_id, name)
		VALUES ($1, $2, 'Token total fixture')`, id, id)
	require.NoError(t, err)
	return id
}

func insertSpan(t *testing.T, ctx context.Context, tx pgx.Tx, installation, span string, at time.Time, pair tokenPair) {
	t.Helper()
	request := uuid.NewString()
	if pair.input != nil && pair.output != nil {
		require.NoError(t, postgres.NewTelemetryRepo(tx).InsertRequestTelemetry(ctx, turnrecord.InsertTelemetryParams{
			InstallationID: installation,
			RequestID:      request,
			TraceID:        request,
			SpanType:       span,
			Timestamp:      at,
			DecisionModel:  fixtureModel,
			InputTokens:    *pair.input,
			OutputTokens:   *pair.output,
		}))
		return
	}
	// Legacy rows can contain NULL counters, which the writer cannot emit.
	_, err := tx.Exec(ctx, `INSERT INTO router.model_router_request_telemetry
		(installation_id, request_id, trace_id, span_type, timestamp, decision_model, input_tokens, output_tokens)
		VALUES ($1, $2, $2, $3, $4, $5, $6, $7)`, installation, request, span, at, fixtureModel, pair.input, pair.output)
	require.NoError(t, err)
}

func repoForQuery(t *testing.T, ctx context.Context, tx pgx.Tx) *postgres.TelemetryRepo {
	t.Helper()
	// Roll back to a savepoint so each assertion can run after a SQL error.
	queryTx, err := tx.Begin(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { rollbackFixture(t, ctx, queryTx) })
	return postgres.NewTelemetryRepo(queryTx)
}

func rollbackFixture(t *testing.T, parent context.Context, tx pgx.Tx) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), 5*time.Second)
	defer cancel()
	require.NoError(t, tx.Rollback(ctx))
}
