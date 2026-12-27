package main

import (
	"os"
	"testing"
	"time"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/postgres"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/hmm/pinstate"
	"weave-os/router/internal/router/sessionpin"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSessionPinExpiryAcrossTimeZones(t *testing.T) {
	dsn := os.Getenv("ROUTER_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("ROUTER_TEST_DATABASE_URL must point to a disposable migrated database")
	}
	for _, zone := range []string{"UTC", "Asia/Kolkata", "America/Los_Angeles"} {
		t.Run(zone, func(t *testing.T) {
			ctx := t.Context()
			cfg, err := pgx.ParseConfig(dsn)
			require.NoError(t, err)
			cfg.RuntimeParams["timezone"] = zone
			conn, err := pgx.ConnectConfig(ctx, cfg)
			require.NoError(t, err)
			defer func() { assert.NoError(t, conn.Close(ctx)) }()
			tx, err := conn.Begin(ctx)
			require.NoError(t, err)
			defer func() { assert.NoError(t, tx.Rollback(ctx)) }()

			repos := postgres.NewRepository(tx, auth.NoOpEncryptor{})
			inst, err := repos.Installations.Create(ctx, auth.CreateInstallationParams{
				ExternalID: uuid.NewString(), Name: "pin expiry",
			})
			require.NoError(t, err)
			store := postgres.NewSessionPinRepo(tx, pinstate.Accessor{})
			pin := sessionpin.Pin{
				InstallationID: uuid.MustParse(inst.ID), Role: sessionpin.DefaultRole,
				Provider: providers.ProviderAnthropic, Model: modelPrimary,
				Strategy: router.StrategyHMMEmbedding, Reason: "expiry check", TurnCount: 1,
			}
			now := time.Now()
			for _, tc := range []struct {
				offset        time.Duration
				consume, keep bool
			}{
				{time.Hour, true, false},
				{-time.Hour, false, true},
				{-23 * time.Hour, false, true},
				{-25 * time.Hour, false, false},
			} {
				pin.SessionKey = uuid.New()
				pin.PinnedUntil = now.Add(tc.offset)
				require.NoError(t, store.Upsert(ctx, pin))
				_, consumed, err := store.Consume(ctx, pin.SessionKey, pin.Role, pin.Strategy)
				require.NoError(t, err)
				assert.Equal(t, tc.consume, consumed, "consume with expiry offset %s", tc.offset)
				require.NoError(t, store.SweepExpired(ctx))
				_, kept, err := store.Get(ctx, pin.SessionKey, pin.Role)
				require.NoError(t, err)
				assert.Equal(t, tc.keep, kept, "retention with expiry offset %s", tc.offset)
			}
		})
	}
}
