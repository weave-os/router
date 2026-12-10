package postgres_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/postgres"
	"weave-os/router/internal/sqlc"
)

func TestUpdateExcludedProvidersClearsExcludedPreferredProvider(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	q := sqlc.New(pool)

	installationID := uuid.New()
	externalID := installationID.String()[:30]
	_, err := pool.Exec(ctx,
		`INSERT INTO router.model_router_installations (id, external_id, name, preferred_provider)
		 VALUES ($1, $2, $2, 'openrouter')`,
		installationID, externalID)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), "DELETE FROM router.model_router_installations WHERE id = $1", installationID)
	})

	preferredAfterExcluding := func(excluded []string) string {
		_, err := q.UpdateModelRouterInstallationExcludedProviders(ctx, sqlc.UpdateModelRouterInstallationExcludedProvidersParams{
			ID: installationID, ExternalID: externalID, ExcludedProviders: excluded,
		})
		require.NoError(t, err)
		var preferred string
		require.NoError(t, pool.QueryRow(ctx,
			"SELECT preferred_provider FROM router.model_router_installations WHERE id = $1",
			installationID).Scan(&preferred))
		return preferred
	}

	assert.Equal(t, "openrouter", preferredAfterExcluding([]string{"openai"}))
	assert.Empty(t, preferredAfterExcluding([]string{"openai", "openrouter"}))
	assert.Empty(t, preferredAfterExcluding([]string{}))

	preferredAfterExcluding([]string{"openrouter"})
	installations := postgres.NewRepository(pool, nil).Installations
	require.ErrorIs(t, installations.UpdatePreferredProvider(ctx, externalID, installationID.String(), "openrouter"), auth.ErrPreferredProviderExcluded)
	require.ErrorIs(t, installations.UpdatePreferredProvider(ctx, externalID, uuid.NewString(), "openrouter"), auth.ErrInstallationNotFound)
}
