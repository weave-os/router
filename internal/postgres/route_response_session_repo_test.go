package postgres_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/postgres"
	"weave-os/router/internal/router/hmm/pinstate"
	"weave-os/router/internal/router/sessionpin"
)

func TestSessionPinRepo_ResponseSessionResolvesOnlyForItsInstallationAndCredential(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	repo := postgres.NewSessionPinRepo(pool, pinstate.Accessor{})
	installationID := uuid.New()
	var key [sessionpin.SessionKeyLen]byte
	copy(key[:], uuid.New().String())
	digest := sessionpin.ResponseDigest([]byte("key-1"), "resp_1")
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), "DELETE FROM router.route_response_sessions WHERE installation_id = $1", installationID)
	})
	require.NoError(t, repo.LinkResponseSession(ctx, installationID, digest, key, time.Hour))

	got, found, err := repo.ResponseSession(ctx, installationID, digest)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, key, got)

	_, found, err = repo.ResponseSession(ctx, uuid.New(), digest)
	require.NoError(t, err)
	assert.False(t, found, "another installation cannot resolve the response")
	_, found, err = repo.ResponseSession(ctx, installationID, sessionpin.ResponseDigest([]byte("key-2"), "resp_1"))
	require.NoError(t, err)
	assert.False(t, found, "another credential cannot resolve the response")

	require.NoError(t, repo.LinkResponseSession(ctx, installationID, digest, key, -time.Second))
	_, found, err = repo.ResponseSession(ctx, installationID, digest)
	require.NoError(t, err)
	assert.False(t, found, "an expired link is not returned")
	require.NoError(t, repo.SweepExpired(ctx))
	var rows int
	require.NoError(t, pool.QueryRow(ctx, "SELECT count(*) FROM router.route_response_sessions WHERE installation_id = $1", installationID).Scan(&rows))
	assert.Zero(t, rows, "the session-pin sweep deletes expired links")
}
