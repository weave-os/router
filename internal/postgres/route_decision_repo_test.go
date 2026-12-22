package postgres_test

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/postgres"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/hmm/pinstate"
	"weave-os/router/internal/router/sessionpin"
)

func TestSessionPinRepo_RouteDecisionIsConsumedOnceByItsInstallation(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	repo := postgres.NewSessionPinRepo(pool, pinstate.Accessor{})
	var key [sessionpin.SessionKeyLen]byte
	copy(key[:], uuid.New().String())
	decidedAt := time.Now().UTC().Truncate(time.Microsecond)
	stored := sessionpin.RouteDecision{
		RouteID: uuid.New(), InstallationID: uuid.New(), SessionKey: key, PinRole: sessionpin.DefaultRole,
		Target: sessionpin.RouteDecisionForceHistory, Strategy: router.StrategyHMMEmbedding,
		DecidedModel: "claude-opus-5-5", DecidedProvider: "anthropic", DecidedAt: decidedAt,
		PriorServedModel: "claude-sonnet-5-5", SessionEverSwitched: true, MessageCount: 7,
		CacheWriteTTL: time.Hour, Telemetry: []byte(`{"req": "req-1"}`), ResponseScope: bytes.Repeat([]byte{7}, 32),
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), "DELETE FROM router.route_decisions WHERE route_id = $1", stored.RouteID)
	})
	require.NoError(t, repo.InsertRouteDecision(ctx, stored, time.Hour))

	_, found, err := repo.ConsumeRouteDecision(ctx, stored.RouteID, uuid.New())
	require.ErrorIs(t, err, sessionpin.ErrRouteDecisionInstallationMismatch)
	assert.False(t, found)

	got, found, err := repo.ConsumeRouteDecision(ctx, stored.RouteID, stored.InstallationID)
	require.NoError(t, err)
	require.True(t, found)
	assert.JSONEq(t, string(stored.Telemetry), string(got.Telemetry))
	got.Telemetry = stored.Telemetry
	assert.True(t, got.DecidedAt.Equal(stored.DecidedAt))
	got.DecidedAt = stored.DecidedAt
	assert.Equal(t, stored, got)

	_, found, err = repo.ConsumeRouteDecision(ctx, stored.RouteID, stored.InstallationID)
	require.NoError(t, err)
	assert.False(t, found, "a consumed decision is not returned again")
	_, _, err = repo.ConsumeRouteDecision(ctx, stored.RouteID, uuid.New())
	require.ErrorIs(t, err, sessionpin.ErrRouteDecisionInstallationMismatch, "a consumed decision still refuses another installation")

	require.NoError(t, repo.ReleaseRouteDecision(ctx, stored.RouteID, stored.InstallationID))
	_, found, err = repo.ConsumeRouteDecision(ctx, stored.RouteID, stored.InstallationID)
	require.NoError(t, err)
	assert.True(t, found, "a released decision can be consumed by a retry")

	_, err = pool.Exec(ctx, "UPDATE router.route_decisions SET consumed_at = consumed_at - interval '1 hour' WHERE route_id = $1", stored.RouteID)
	require.NoError(t, err)
	_, found, err = repo.ConsumeRouteDecision(ctx, stored.RouteID, stored.InstallationID)
	require.NoError(t, err)
	assert.True(t, found, "a claim that never completed is taken again after its lease")

	require.NoError(t, repo.CompleteRouteDecision(ctx, stored.RouteID, stored.InstallationID))
	require.NoError(t, repo.ReleaseRouteDecision(ctx, stored.RouteID, stored.InstallationID))
	_, err = pool.Exec(ctx, "UPDATE router.route_decisions SET consumed_at = consumed_at - interval '1 hour' WHERE route_id = $1", stored.RouteID)
	require.NoError(t, err)
	_, found, err = repo.ConsumeRouteDecision(ctx, stored.RouteID, stored.InstallationID)
	require.NoError(t, err)
	assert.False(t, found, "a completed decision is never claimed again")
}

func TestSessionPinRepo_SweepRemovesExpiredRouteDecisions(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	repo := postgres.NewSessionPinRepo(pool, pinstate.Accessor{})
	expired := sessionpin.RouteDecision{
		RouteID: uuid.New(), InstallationID: uuid.New(), PinRole: sessionpin.DefaultRole,
		Target: sessionpin.RouteDecisionSwitchHistory, Strategy: router.StrategyHMMEmbedding,
		DecidedModel: "claude-sonnet-5-5", DecidedProvider: "anthropic", DecidedAt: time.Now(),
	}
	require.NoError(t, repo.InsertRouteDecision(ctx, expired, -time.Second))

	_, found, err := repo.ConsumeRouteDecision(ctx, expired.RouteID, expired.InstallationID)
	require.NoError(t, err)
	assert.False(t, found, "an expired decision is not consumed")
	require.NoError(t, repo.SweepExpired(ctx))

	var remaining int
	require.NoError(t, pool.QueryRow(ctx, "SELECT count(*) FROM router.route_decisions WHERE route_id = $1", expired.RouteID).Scan(&remaining))
	assert.Zero(t, remaining)
}
