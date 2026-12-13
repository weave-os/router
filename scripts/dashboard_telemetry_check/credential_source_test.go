// Run against a disposable database with router migrations applied:
//
//	ROUTER_TEST_DATABASE_URL=... go test ./scripts/dashboard_telemetry_check -count=1
package dashboard_telemetry_check_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/postgres"
	"weave-os/router/internal/telemetry/turnrecord"
)

func TestDashboardCredentialSourceAgainstPostgres(t *testing.T) {
	dsn := os.Getenv("ROUTER_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("ROUTER_TEST_DATABASE_URL not set")
	}
	config, err := pgx.ParseConfig(dsn)
	require.NoError(t, err)
	hosts := []string{config.Host}
	for _, fallback := range config.Fallbacks {
		hosts = append(hosts, fallback.Host)
	}
	for _, host := range hosts {
		require.True(t, isLoopbackFixtureHost(host), "refusing database writes to non-loopback host %q", host)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	conn, err := pgx.ConnectConfig(ctx, config)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, conn.Close(context.Background())) })
	tx, err := conn.Begin(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, tx.Rollback(context.Background())) })

	installation, err := postgres.NewRepository(tx, auth.NoOpEncryptor{}).Installations.Create(ctx, auth.CreateInstallationParams{
		ExternalID: uuid.NewString(), Name: "dashboard-credential-source-regression",
	})
	require.NoError(t, err)
	repo := postgres.NewTelemetryRepo(tx)
	from := time.Date(2026, time.January, 15, 10, 0, 0, 0, time.UTC)
	to := from.Add(time.Hour)
	sources := []struct {
		name                  string
		inputCost, outputCost float64
	}{
		{name: "", inputCost: 0.04, outputCost: 0.06},
		{name: "client", inputCost: 0.08, outputCost: 0.12},
		{name: "byok", inputCost: 0.12, outputCost: 0.18},
		{name: "subscription", inputCost: 0.02, outputCost: 0.03},
		{name: "codex_subscription", inputCost: 0.024, outputCost: 0.036},
		{name: "subscription_overage", inputCost: 0.16, outputCost: 0.24},
	}
	for i, source := range sources {
		require.NoError(t, repo.InsertRequestTelemetry(ctx, turnrecord.InsertTelemetryParams{
			InstallationID:      installation.ID,
			RequestID:           uuid.NewString(),
			TraceID:             uuid.NewString(),
			SpanType:            "router.upstream",
			Timestamp:           from.Add(time.Duration(i) * time.Minute),
			RequestedModel:      "test-model",
			DecisionModel:       "test-model",
			DecisionProvider:    "test-provider",
			CredentialSource:    source.name,
			InputTokens:         1000,
			OutputTokens:        100,
			ActualInputCostUSD:  source.inputCost,
			ActualOutputCostUSD: source.outputCost,
		}), "insert telemetry for credential source %q", source.name)
	}

	t.Run("dashboard facts", func(t *testing.T) {
		facts, err := repo.GetTelemetryDashboardFacts(ctx, installation.ID, from, to, "hour")
		require.NoError(t, err)
		requireDashboardCredentialTotals(t, facts)
	})
	t.Run("drill-down", func(t *testing.T) {
		rows, err := repo.GetTelemetryDashboardDrillDown(ctx, installation.ID, from, to)
		require.NoError(t, err)
		facts := make([]turnrecord.TelemetryDashboardFact, 0, len(rows))
		for _, row := range rows {
			facts = append(facts, row.TelemetryDashboardFact)
		}
		requireDashboardCredentialTotals(t, facts)
	})
	t.Run("individual facts", func(t *testing.T) {
		rows, err := repo.GetTelemetryDashboardIndividualFacts(ctx, installation.ID, from, to, "hour")
		require.NoError(t, err)
		facts := make([]turnrecord.TelemetryDashboardFact, 0, len(rows))
		for _, row := range rows {
			facts = append(facts, row.TelemetryDashboardFact)
		}
		requireDashboardCredentialTotals(t, facts)
	})
}

func isLoopbackFixtureHost(host string) bool {
	switch host {
	case "localhost", "127.0.0.1", "::1":
		return true
	}
	clean := filepath.Clean(host)
	parent, name := filepath.Dir(clean), filepath.Base(clean)
	return host == clean && (parent == "/private/tmp" || parent == "/tmp") &&
		len(name) > len("weave-dash-") && strings.HasPrefix(name, "weave-dash-")
}

func TestLoopbackFixtureHost(t *testing.T) {
	for _, host := range []string{"localhost", "127.0.0.1", "::1", "/private/tmp/weave-dash-fixture"} {
		require.True(t, isLoopbackFixtureHost(host), host)
	}
	for _, host := range []string{"db.example.invalid", "192.0.2.1", "/tmp/production", "", "/private/tmp/weave-dash-../other"} {
		require.False(t, isLoopbackFixtureHost(host), host)
	}
}

func requireDashboardCredentialTotals(t *testing.T, facts []turnrecord.TelemetryDashboardFact) {
	t.Helper()
	require.Len(t, facts, 2, "one aggregate for each subscription classification")
	var subscription, other *turnrecord.TelemetryDashboardFact
	for _, fact := range facts {
		if fact.SubscriptionServed {
			subscription = &fact
		} else {
			other = &fact
		}
	}
	require.NotNil(t, other)
	require.EqualValues(t, 4, other.RequestCount, "non-subscription requests")
	require.InDelta(t, 1.0, other.ActualCostUSD, 0.000001, "non-subscription cost in USD")
	require.NotNil(t, subscription)
	require.EqualValues(t, 2, subscription.RequestCount, "subscription requests")
	require.InDelta(t, 0.11, subscription.ActualCostUSD, 0.000001, "subscription cost in USD")
}
