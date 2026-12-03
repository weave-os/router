package postgres_test

import (
	"context"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/postgres"
	"weave-os/router/internal/providers"
)

func TestKeyReplacementRollsBackOnInsertFailure(t *testing.T) {
	dsn := os.Getenv("ROUTER_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("ROUTER_TEST_DATABASE_URL not set")
	}
	u, err := url.Parse(dsn)
	require.NoError(t, err)
	require.Contains(t, []string{"localhost", "127.0.0.1", "::1"}, u.Hostname())
	pool := testPool(t)
	ctx := t.Context()
	repos := postgres.NewRepository(pool, auth.NoOpEncryptor{})
	installation, err := repos.Installations.Create(ctx, auth.CreateInstallationParams{ExternalID: uuid.NewString()[:24], Name: "key replacement rollback fixture"})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM router.model_router_installations WHERE id = $1`, installation.ID)
	})
	svc := auth.NewService(repos.Installations, repos.APIKeys, repos.ExternalAPIKeys, repos.Users, auth.NoOpAPIKeyCache{}, nil, time.Now).WithEncryptor(auth.NoOpEncryptor{})
	tooLong := strings.Repeat("f", 256)
	t.Run("provider update", func(t *testing.T) {
		params := auth.UpsertExternalAPIKeyParams{Provider: providers.ProviderAnthropic, RawKey: "synthetic-provider-secret"}
		old, err := svc.UpsertExternalAPIKey(ctx, installation.ID, params)
		require.NoError(t, err)
		params.Name = &tooLong
		params.RawKey = "synthetic-replacement-secret"
		_, err = svc.UpsertExternalAPIKey(ctx, installation.ID, params)
		var pgErr *pgconn.PgError
		require.ErrorAs(t, err, &pgErr)
		require.Equal(t, "22001", pgErr.Code)
		keys, err := repos.ExternalAPIKeys.GetForInstallation(ctx, installation.ID)
		require.NoError(t, err)
		require.Len(t, keys, 1)
		require.Equal(t, old.ID, keys[0].ID)
	})
	t.Run("router key rotation", func(t *testing.T) {
		old, token, err := svc.IssueScopedAPIKey(ctx, installation.ID, auth.ScopeRouting, nil, nil)
		require.NoError(t, err)
		key, raw, err := svc.RotateAPIKey(ctx, installation.ID, old.ID, &tooLong)
		var pgErr *pgconn.PgError
		require.ErrorAs(t, err, &pgErr)
		require.Equal(t, "22001", pgErr.Code)
		require.Nil(t, key)
		require.Empty(t, raw)
		hash, _, _ := auth.APITokenFingerprint(token)
		active, _, err := repos.APIKeys.GetActiveByHashWithInstallation(ctx, hash)
		require.NoError(t, err)
		require.Equal(t, old.ID, active.ID)
	})
}
