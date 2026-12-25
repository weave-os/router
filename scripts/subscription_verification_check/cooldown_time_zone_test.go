package subscription_verification_check_test

import (
	"context"
	"math"
	"net/url"
	"os"
	"slices"
	"testing"
	"time"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/postgres"
	"weave-os/router/internal/postgres/poolconfig"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type cooldownRepository interface {
	auth.SubscriptionAccountRepository
	auth.SubscriptionKeepWarmRepository
	UpdateSubscriptionAccountHealth(context.Context, string, auth.SubscriptionOwner, auth.SubscriptionAccountState, bool, *time.Time) (bool, error)
}

func TestVerificationSQLCooldownExpiryAcrossTimeZones(t *testing.T) {
	dsn := os.Getenv("ROUTER_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("local Postgres integration requires ROUTER_TEST_DATABASE_URL")
	}
	parsed, err := url.Parse(dsn)
	require.NoError(t, err)
	require.Contains(t, []string{"localhost", "127.0.0.1", "::1"}, parsed.Hostname())
	for _, zone := range []string{"UTC", "Asia/Kolkata", "America/Los_Angeles"} {
		t.Run(zone, func(t *testing.T) {
			ctx := t.Context()
			config, err := pgxpool.ParseConfig(dsn)
			require.NoError(t, err)
			config.ConnConfig.RuntimeParams["timezone"] = zone
			poolconfig.ConfigureTimeouts(config)
			conn, err := pgx.ConnectConfig(ctx, config.ConnConfig)
			require.NoError(t, err)
			defer func() { _ = conn.Close(ctx) }()
			tx, err := conn.Begin(ctx)
			require.NoError(t, err)
			defer func() { _ = tx.Rollback(ctx) }()
			installationID, keyID := uuid.New(), uuid.New()
			_, err = tx.Exec(ctx, `INSERT INTO router.model_router_installations(id,external_id,name) VALUES($1,$2,'cooldown-verification')`, installationID, installationID.String())
			require.NoError(t, err)
			_, err = tx.Exec(ctx, `INSERT INTO router.model_router_api_keys(id,installation_id,external_id,key_prefix,key_hash,key_suffix) VALUES($1,$2,$3,'verify',$3,'test')`, keyID, installationID, keyID.String())
			require.NoError(t, err)
			repo := mustAs[cooldownRepository](t, postgres.NewSubscriptionAccountRepo(tx))
			owner := auth.SubscriptionOwner{APIKeyID: keyID.String()}
			now := time.Now()
			for _, tc := range []struct {
				offset  time.Duration
				elapsed bool
				state   auth.SubscriptionAccountState
			}{
				{-time.Hour, true, auth.SubscriptionAccountStateActive},
				{time.Hour, false, auth.SubscriptionAccountStateCooldown},
			} {
				accountID := uuid.New()
				_, err = tx.Exec(ctx, `INSERT INTO router.model_router_subscription_accounts(id,api_key_id,provider,external_account_id,refresh_token_ciphertext,health_state,enabled,token_refreshed_at) VALUES($1,$2,$3,$4,'synthetic-ciphertext','active',TRUE,CURRENT_TIMESTAMP-INTERVAL '2 hours')`, accountID, keyID, string(auth.SubscriptionProviderClaude), accountID.String())
				require.NoError(t, err)
				require.NoError(t, repo.UpdateSubscriptionAccountCooldown(ctx, accountID.String(), owner, now.Add(tc.offset)))

				due, err := repo.ListSubscriptionAccountsDueForKeepWarm(ctx, now.Add(-time.Hour), math.MaxInt32)
				require.NoError(t, err)
				listed := slices.ContainsFunc(due, func(account *auth.SubscriptionAccount) bool { return account.ID == accountID.String() })
				assert.Equal(t, tc.elapsed, listed, "keep-warm with cooldown offset %s", tc.offset)

				acquisition, err := repo.TryAcquireSubscriptionRefreshLease(ctx, accountID.String(), owner, uuid.NewString(), time.Minute)
				require.NoError(t, err)
				assert.Equal(t, tc.elapsed, acquisition.Acquired, "refresh lease with cooldown offset %s", tc.offset)

				_, err = repo.UpdateSubscriptionAccountHealth(ctx, accountID.String(), owner, auth.SubscriptionAccountStateActive, true, nil)
				require.NoError(t, err)
				var state string
				require.NoError(t, tx.QueryRow(ctx, `SELECT health_state FROM router.model_router_subscription_accounts WHERE id=$1`, accountID).Scan(&state))
				assert.Equal(t, string(tc.state), state, "active health write with cooldown offset %s", tc.offset)
			}
		})
	}
}
