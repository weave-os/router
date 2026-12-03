package postgres_test

import (
	"context"
	"testing"
	"time"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/postgres"
	"weave-os/router/internal/ratelimit"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRouteRequestsPerMinuteRoundTrip(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	installationID := uuid.New()
	externalID := installationID.String()[:30]
	_, err := pool.Exec(ctx, `INSERT INTO router.model_router_installations (id, external_id, name) VALUES ($1, $2, $2)`, installationID, externalID)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), "DELETE FROM router.model_router_installations WHERE id = $1", installationID)
	})
	installations := postgres.NewRepository(pool, nil).Installations

	perMinute := 10000
	require.NoError(t, installations.UpdateRouteRequestsPerMinute(ctx, installationID.String(), &perMinute))
	stored, err := installations.Get(ctx, externalID, installationID.String())
	require.NoError(t, err)
	require.NotNil(t, stored.RouteRequestsPerMinute)
	assert.Equal(t, perMinute, *stored.RouteRequestsPerMinute)

	require.NoError(t, installations.UpdateRouteRequestsPerMinute(ctx, installationID.String(), nil))
	stored, err = installations.Get(ctx, externalID, installationID.String())
	require.NoError(t, err)
	assert.Nil(t, stored.RouteRequestsPerMinute)

	require.ErrorIs(t, installations.UpdateRouteRequestsPerMinute(ctx, uuid.NewString(), &perMinute), auth.ErrInstallationNotFound)
	require.ErrorIs(t, installations.UpdateRouteRequestsPerMinute(ctx, "not-a-uuid", &perMinute), auth.ErrInstallationNotFound)
}

func TestRequestWindowRepoSharesCountsAcrossReplicas(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	key := ratelimit.WindowKey{InstallationID: uuid.NewString(), Surface: ratelimit.SurfaceRoute}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), "DELETE FROM router.installation_request_windows WHERE installation_id = $1", key.InstallationID)
	})
	repo := postgres.NewRequestWindowRepo(pool)
	previous := time.Now().UTC().Truncate(ratelimit.Window).Add(-ratelimit.Window)
	current := previous.Add(ratelimit.Window)

	_, err := repo.AddRequests(ctx, key, previous, previous.Add(-ratelimit.Window), 7)
	require.NoError(t, err)
	totals, err := repo.AddRequests(ctx, key, current, previous, 3)
	require.NoError(t, err)
	assert.Equal(t, ratelimit.WindowTotals{Current: 3, Previous: 7}, totals)
	totals, err = repo.AddRequests(ctx, key, current, previous, 0)
	require.NoError(t, err)
	assert.Equal(t, ratelimit.WindowTotals{Current: 3, Previous: 7}, totals)
	totals, err = repo.AddRequests(ctx, key, current, previous, 2)
	require.NoError(t, err)
	assert.Equal(t, ratelimit.WindowTotals{Current: 5, Previous: 7}, totals)

	require.NoError(t, repo.DeleteWindowsBefore(ctx, current))
	totals, err = repo.AddRequests(ctx, key, current, previous, 0)
	require.NoError(t, err)
	assert.Equal(t, ratelimit.WindowTotals{Current: 5}, totals)
}
