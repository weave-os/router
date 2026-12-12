// Run against a disposable database with router migrations applied:
//
//	ROUTER_TEST_DATABASE_URL=... go test ./scripts/mark_key_used_check -count=1
package mark_key_used_check_test

import (
	"context"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/postgres"
)

func TestMarkUsedSerializesFirstUseAndCoalescesLastUse(t *testing.T) {
	dsn := os.Getenv("ROUTER_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("ROUTER_TEST_DATABASE_URL not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	const callers = 16
	repos := make([]auth.APIKeyRepository, callers)
	var root *postgres.Repository
	var rootConn *pgx.Conn
	for i := range repos {
		conn, err := pgx.Connect(ctx, dsn)
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, conn.Close(context.Background())) })
		repo := postgres.NewRepository(conn, auth.NoOpEncryptor{})
		repos[i] = repo.APIKeys
		if i == 0 {
			root = repo
			rootConn = conn
		}
	}
	installation, err := root.Installations.Create(ctx, auth.CreateInstallationParams{
		ExternalID: uuid.NewString(), Name: "first-use-regression",
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, root.Installations.SoftDelete(context.Background(), installation.ExternalID, installation.ID))
	})

	for range 8 {
		keyHash := uuid.NewString()
		key, err := root.APIKeys.Create(ctx, auth.CreateAPIKeyParams{
			InstallationID: installation.ID, ExternalID: uuid.NewString(),
			KeyPrefix: "rk_test", KeyHash: keyHash, KeySuffix: "test", Scope: auth.ScopeRouting,
		})
		require.NoError(t, err)
		t.Cleanup(func() {
			_, err := root.APIKeys.SoftDelete(context.Background(), installation.ID, key.ID)
			require.NoError(t, err)
		})
		start := make(chan struct{})
		first := make([]bool, callers)
		errs := make([]error, callers)
		var workers sync.WaitGroup
		for i := range repos {
			workers.Add(1)
			go func() {
				defer workers.Done()
				<-start
				first[i], errs[i] = repos[i].MarkUsed(ctx, key.ID)
			}()
		}
		close(start)
		workers.Wait()
		count := 0
		for i := range first {
			require.NoError(t, errs[i])
			if first[i] {
				count++
			}
		}
		require.Equal(t, 1, count, "only one concurrent request may report first use")

		before, _, err := root.APIKeys.GetActiveByHashWithInstallation(ctx, keyHash)
		require.NoError(t, err)
		require.NotNil(t, before.LastUsedAt)
		firstUse, err := root.APIKeys.MarkUsed(ctx, key.ID)
		require.NoError(t, err)
		require.False(t, firstUse)
		after, _, err := root.APIKeys.GetActiveByHashWithInstallation(ctx, keyHash)
		require.NoError(t, err)
		require.Equal(t, *before.LastUsedAt, *after.LastUsedAt, "repeat use inside the coalescing interval must keep the stored timestamp")

		_, err = rootConn.Exec(ctx,
			`UPDATE router.model_router_api_keys SET last_used_at = NOW() - INTERVAL '2 minutes' WHERE id = $1`, uuid.MustParse(key.ID))
		require.NoError(t, err)
		beforeRefresh, _, err := root.APIKeys.GetActiveByHashWithInstallation(ctx, keyHash)
		require.NoError(t, err)
		firstUse, err = root.APIKeys.MarkUsed(ctx, key.ID)
		require.NoError(t, err)
		require.False(t, firstUse)
		afterRefresh, _, err := root.APIKeys.GetActiveByHashWithInstallation(ctx, keyHash)
		require.NoError(t, err)
		require.True(t, afterRefresh.LastUsedAt.After(*beforeRefresh.LastUsedAt), "repeat use after the coalescing interval must advance last_used_at")

		_, err = root.APIKeys.SoftDelete(ctx, installation.ID, key.ID)
		require.NoError(t, err)
		firstUse, err = root.APIKeys.MarkUsed(ctx, key.ID)
		require.NoError(t, err)
		require.False(t, firstUse, "deleted keys must not report first use")
	}
	firstUse, err := root.APIKeys.MarkUsed(ctx, uuid.NewString())
	require.NoError(t, err)
	require.False(t, firstUse, "missing keys must not report first use")
}

type countingDBTX struct {
	inner   *pgx.Conn
	execs   atomic.Int64
	queries atomic.Int64
}

func (c *countingDBTX) Exec(ctx context.Context, query string, args ...any) (pgconn.CommandTag, error) {
	c.execs.Add(1)
	return c.inner.Exec(ctx, query, args...)
}

func (c *countingDBTX) Query(ctx context.Context, query string, args ...any) (pgx.Rows, error) {
	c.queries.Add(1)
	return c.inner.Query(ctx, query, args...)
}

func (c *countingDBTX) QueryRow(ctx context.Context, query string, args ...any) pgx.Row {
	c.queries.Add(1)
	return c.inner.QueryRow(ctx, query, args...)
}

func (c *countingDBTX) total() int64 {
	return c.execs.Load() + c.queries.Load()
}

func TestVerifyAPIKeyWarmCacheHitIssuesNoUsageQueries(t *testing.T) {
	dsn := os.Getenv("ROUTER_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("ROUTER_TEST_DATABASE_URL not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	conn, err := pgx.Connect(ctx, dsn)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, conn.Close(context.Background())) })
	counting := &countingDBTX{inner: conn}
	repo := postgres.NewRepository(counting, auth.NoOpEncryptor{})

	installation, err := repo.Installations.Create(ctx, auth.CreateInstallationParams{
		ExternalID: uuid.NewString(), Name: "warm-cache-regression",
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, repo.Installations.SoftDelete(context.Background(), installation.ExternalID, installation.ID))
	})

	rawToken := "rk_" + uuid.NewString()
	keyHash, keyPrefix, keySuffix := auth.APITokenFingerprint(rawToken)
	key, err := repo.APIKeys.Create(ctx, auth.CreateAPIKeyParams{
		InstallationID: installation.ID, ExternalID: uuid.NewString(),
		KeyPrefix: keyPrefix, KeyHash: keyHash, KeySuffix: keySuffix, Scope: auth.ScopeRouting,
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, err := repo.APIKeys.SoftDelete(context.Background(), installation.ID, key.ID)
		require.NoError(t, err)
	})

	svc := auth.NewService(
		repo.Installations,
		repo.APIKeys,
		nil,
		nil,
		auth.NewLRUAPIKeyCache(16, 16, time.Minute, time.Minute),
		nil,
		time.Now,
	)

	_, _, _, _, err = svc.VerifyAPIKey(ctx, rawToken)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return counting.total() >= 3 }, 5*time.Second, 10*time.Millisecond,
		"the cold verification must read the key and record first use plus the installation's first served request")
	baseline := counting.total()

	for range 5 {
		_, _, _, _, err = svc.VerifyAPIKey(ctx, rawToken)
		require.NoError(t, err)
	}

	require.Never(t, func() bool { return counting.total() != baseline }, 500*time.Millisecond, 10*time.Millisecond,
		"a warm cache hit must not send a usage update")
}
