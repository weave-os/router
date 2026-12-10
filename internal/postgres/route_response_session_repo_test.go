package postgres_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/postgres"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/hmm/pinstate"
	"weave-os/router/internal/router/sessionpin"
	"weave-os/router/internal/routingpolicy"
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

func TestSessionPinRepo_UpdateUsageAndResponseLinkCommitTogether(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	repo := postgres.NewSessionPinRepo(pool, pinstate.Accessor{})
	installationID := uuid.New()
	_, err := pool.Exec(ctx, "INSERT INTO router.model_router_installations (id, external_id, name) VALUES ($1, $2, $2)", installationID, installationID.String())
	require.NoError(t, err)
	t.Cleanup(func() {
		_, err := pool.Exec(ctx, "DELETE FROM router.route_response_sessions WHERE installation_id = $1", installationID)
		assert.NoError(t, err)
		_, err = pool.Exec(ctx, "DELETE FROM router.model_router_installations WHERE id = $1", installationID)
		assert.NoError(t, err)
	})

	key, oldKey := [sessionpin.SessionKeyLen]byte(uuid.New()), [sessionpin.SessionKeyLen]byte(uuid.New())
	link := sessionpin.ResponseSessionLink{
		InstallationID: installationID, Digest: sessionpin.ResponseDigest([]byte("key-1"), "resp_1"), TTL: time.Hour,
	}
	decidedAt := time.Now().UTC().Truncate(time.Microsecond)
	const model = "claude-sonnet-4-5"
	require.NoError(t, repo.Upsert(ctx, sessionpin.Pin{
		SessionKey: key, Role: sessionpin.DefaultRole, InstallationID: installationID, Model: model,
		Provider: providers.ProviderAnthropic, Strategy: router.StrategyHMMEmbedding, TurnCount: 1, PinnedUntil: decidedAt.Add(time.Hour),
	}))
	require.NoError(t, repo.UpdateUsage(ctx, key, sessionpin.DefaultRole, sessionpin.Usage{
		Strategy: router.StrategyHMMEmbedding, EndedAt: decidedAt, ServedModel: model,
	}))
	require.NoError(t, repo.LinkResponseSession(ctx, installationID, link.Digest, oldKey, link.TTL))

	holder, err := pool.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = holder.Rollback(ctx) }()
	_, err = holder.Exec(ctx, "SELECT 1 FROM router.route_response_sessions WHERE installation_id = $1 AND response_digest = $2 FOR UPDATE", installationID, link.Digest[:])
	require.NoError(t, err)
	usage := sessionpin.Usage{
		Strategy: router.StrategyHMMEmbedding, ServedModel: model, EndedAt: decidedAt.Add(time.Second),
		OutputTokens: 30, ReplacesTurnEndedAt: decidedAt, ReplacesServedModel: model, ResponseLink: &link,
	}

	require.ErrorContains(t, repo.UpdateUsage(ctx, key, sessionpin.DefaultRole, usage), "link response to session")
	pin, found, err := repo.Get(ctx, key, sessionpin.DefaultRole)
	require.NoError(t, err)
	require.True(t, found)
	assert.True(t, decidedAt.Equal(pin.LastTurnEndedAt), "a failed link leaves the decision timestamp in place")
	assert.Zero(t, pin.LastOutputTokens)
	require.NoError(t, holder.Rollback(ctx))

	require.NoError(t, repo.UpdateUsage(ctx, key, sessionpin.DefaultRole, usage))
	pin, found, err = repo.Get(ctx, key, sessionpin.DefaultRole)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, 30, pin.LastOutputTokens)
	got, found, err := repo.ResponseSession(ctx, installationID, link.Digest)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, key, got)

	link.Digest = sessionpin.ResponseDigest([]byte("key-1"), "resp_superseded")
	require.ErrorIs(t, repo.UpdateUsage(ctx, key, sessionpin.DefaultRole, usage), sessionpin.ErrUsageSuperseded)
	_, found, err = repo.ResponseSession(ctx, installationID, link.Digest)
	require.NoError(t, err)
	assert.False(t, found)

	for _, tc := range []struct {
		name     string
		role     string
		strategy router.Strategy
	}{
		{"missing history", routingpolicy.ForceModelHistoryRole(sessionpin.DefaultRole), router.StrategyHMMEmbedding},
		{"strategy mismatch", sessionpin.DefaultRole, router.StrategyHMMBeta},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response := link
			response.Digest = sessionpin.ResponseDigest([]byte("key-1"), tc.name)
			require.NoError(t, repo.UpdateUsage(ctx, key, tc.role, sessionpin.Usage{
				Strategy: tc.strategy, ServedModel: model, EndedAt: usage.EndedAt.Add(time.Second),
				OutputTokens: 45, ResponseLink: &response,
			}))
			got, found, err := repo.ResponseSession(ctx, installationID, response.Digest)
			require.NoError(t, err)
			require.True(t, found)
			assert.Equal(t, key, got)
		})
	}
	pin, found, err = repo.Get(ctx, key, sessionpin.DefaultRole)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, 30, pin.LastOutputTokens)
}
