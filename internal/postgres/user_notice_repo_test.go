package postgres_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/conversation"
	"weave-os/router/internal/postgres"
)

func TestUserNoticeRepoRoundTrip(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	var installationID uuid.UUID
	require.NoError(t, pool.QueryRow(ctx, `INSERT INTO router.model_router_installations (external_id, name) VALUES ($1, 'user notice test') RETURNING id`, uuid.NewString()).Scan(&installationID))
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM router.model_router_installations WHERE id = $1`, installationID)
	})
	repo := postgres.NewUserNoticeRepo(pool)
	audience := conversation.UserNoticeAudience{InstallationID: installationID, RouterUserID: uuid.NewString()}

	_, found, err := repo.LastUserNoticeShown(ctx, audience, conversation.UserNoticePickedModel)
	require.NoError(t, err)
	require.False(t, found)

	first := time.Date(2026, 1, 5, 9, 0, 0, 0, time.UTC)
	require.NoError(t, repo.RecordUserNoticeShown(ctx, audience, conversation.UserNoticePickedModel, conversation.UserNoticeShown{Subject: "claude-opus-5", ShownAt: first}))
	require.NoError(t, repo.RecordUserNoticeShown(ctx, audience, conversation.UserNoticePickedModel, conversation.UserNoticeShown{Subject: "claude-sonnet-5", ShownAt: first.Add(time.Hour)}))

	shown, found, err := repo.LastUserNoticeShown(ctx, audience, conversation.UserNoticePickedModel)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, "claude-sonnet-5", shown.Subject)
	require.True(t, first.Add(time.Hour).Equal(shown.ShownAt))

	_, found, err = repo.LastUserNoticeShown(ctx, audience, conversation.UserNoticeClaudePlanSpent)
	require.NoError(t, err)
	require.False(t, found, "each notice keeps its own record")

	_, found, err = repo.LastUserNoticeShown(ctx, conversation.UserNoticeAudience{InstallationID: installationID, RouterUserID: "not-a-uuid"}, conversation.UserNoticePickedModel)
	require.NoError(t, err)
	require.False(t, found)
}
