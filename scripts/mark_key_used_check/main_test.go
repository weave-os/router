// Run against a disposable database with router migrations applied:
//
//	ROUTER_TEST_DATABASE_URL=... go test ./scripts/mark_key_used_check -count=1
package mark_key_used_check_test

import (
	"context"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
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

type sqlQueryCounter struct {
	mu      sync.Mutex
	queries []string
	errs    []error
}

type tracedSQLKey struct{}

func (c *sqlQueryCounter) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	return context.WithValue(ctx, tracedSQLKey{}, data.SQL)
}

func (c *sqlQueryCounter) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryEndData) {
	sqlText, _ := ctx.Value(tracedSQLKey{}).(string)
	c.mu.Lock()
	c.queries = append(c.queries, sqlText)
	if data.Err != nil {
		c.errs = append(c.errs, data.Err)
	}
	c.mu.Unlock()
}

func (c *sqlQueryCounter) reset() {
	c.mu.Lock()
	c.queries = nil
	c.errs = nil
	c.mu.Unlock()
}

func (c *sqlQueryCounter) snapshot() ([]string, []error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.queries...), append([]error(nil), c.errs...)
}

func TestVerifyAPIKeyWarmCacheSkipsNoOpUsageUpdates(t *testing.T) {
	dsn := os.Getenv("ROUTER_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("ROUTER_TEST_DATABASE_URL not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	cfg, err := pgxpool.ParseConfig(dsn)
	require.NoError(t, err)
	counter := &sqlQueryCounter{}
	cfg.ConnConfig.Tracer = counter
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	require.NoError(t, err)
	t.Cleanup(pool.Close)

	repo := postgres.NewRepository(pool, auth.NoOpEncryptor{})
	installation, err := repo.Installations.Create(ctx, auth.CreateInstallationParams{
		ExternalID: uuid.NewString(), Name: "warm-cache-usage-regression",
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, repo.Installations.SoftDelete(context.Background(), installation.ExternalID, installation.ID))
	})

	rawToken := "rk_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	key, err := repo.APIKeys.Create(ctx, auth.CreateAPIKeyParams{
		InstallationID: installation.ID, ExternalID: uuid.NewString(),
		KeyPrefix: "rk_test", KeyHash: auth.HashAPIKeySHA256(rawToken), KeySuffix: "test", Scope: auth.ScopeRouting,
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, err := repo.APIKeys.SoftDelete(context.Background(), installation.ID, key.ID)
		require.NoError(t, err)
	})

	var clockMu sync.Mutex
	now := time.Now().UTC()
	cache := auth.NewLRUAPIKeyCache(128, 128, 5*time.Minute, time.Minute)
	svc := auth.NewService(repo.Installations, repo.APIKeys, nil, nil, cache, nil, func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	})

	counter.reset()
	_, _, _, _, err = svc.VerifyAPIKey(ctx, rawToken)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		queries, errs := counter.snapshot()
		return len(errs) == 0 && len(queries) >= 3
	}, 2*time.Second, 10*time.Millisecond)

	counter.reset()
	for range 20 {
		_, _, _, _, err = svc.VerifyAPIKey(ctx, rawToken)
		require.NoError(t, err)
	}
	require.Never(t, func() bool {
		queries, errs := counter.snapshot()
		return len(queries) > 0 || len(errs) > 0
	}, 200*time.Millisecond, 10*time.Millisecond, "warm cache hits within one minute must issue zero usage queries")

	var lastUsedBefore time.Time
	err = pool.QueryRow(ctx, `
		UPDATE router.model_router_api_keys
		SET last_used_at = NOW() - INTERVAL '2 minutes'
		WHERE id = $1
		RETURNING last_used_at`, uuid.MustParse(key.ID)).Scan(&lastUsedBefore)
	require.NoError(t, err)

	clockMu.Lock()
	now = now.Add(2 * time.Minute)
	clockMu.Unlock()

	counter.reset()
	for range 10 {
		_, _, _, _, err = svc.VerifyAPIKey(ctx, rawToken)
		require.NoError(t, err)
	}
	require.Eventually(t, func() bool {
		queries, errs := counter.snapshot()
		return len(errs) == 0 && len(queries) == 1
	}, 2*time.Second, 10*time.Millisecond, "after one minute only a single last_used_at refresh query may run")
	require.Never(t, func() bool {
		queries, errs := counter.snapshot()
		return len(queries) > 1 || len(errs) > 0
	}, 200*time.Millisecond, 10*time.Millisecond)
	queries, errs := counter.snapshot()
	require.Empty(t, errs)
	require.Len(t, queries, 1)
	require.Contains(t, queries[0], "INTERVAL '1 minute'")

	refreshedKey, _, err := repo.APIKeys.GetActiveByHashWithInstallation(ctx, auth.HashAPIKeySHA256(rawToken))
	require.NoError(t, err)
	require.NotNil(t, refreshedKey.LastUsedAt)
	require.True(t, refreshedKey.LastUsedAt.After(lastUsedBefore), "refresh must advance the stored last_used_at")
}
