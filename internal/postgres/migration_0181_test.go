package postgres_test

import (
	"context"
	"os"
	"testing"
	"time"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/postgres"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/telemetry/turnrecord"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMigration0181ClearsWholeSecretDisplayPrefixes(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	migration, err := os.ReadFile("../../db/migrations/0181_clear-whole-secret-display-prefixes.up.sql")
	require.NoError(t, err)

	installationID := uuid.New()
	_, err = pool.Exec(ctx,
		`INSERT INTO router.model_router_installations (id, external_id, name) VALUES ($1, $2, $2)`,
		installationID, installationID.String()[:30])
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), "DELETE FROM router.model_router_installations WHERE id = $1", installationID)
	})

	keys := postgres.NewExternalAPIKeyRepo(pool, auth.NoOpEncryptor{})
	seedKey := func(provider, prefix, suffix string) string {
		externalID := auth.GenerateID("ekid")
		_, err := keys.Create(ctx, auth.CreateExternalAPIKeyParams{
			InstallationID: installationID.String(), ExternalID: externalID, Provider: provider,
			KeyCiphertext: []byte("synthetic-ciphertext"), KeyPrefix: prefix, KeySuffix: suffix,
			KeyFingerprint: auth.HashAPIKeySHA256(externalID), AuthType: auth.AuthTypeBearer,
		})
		require.NoError(t, err)
		return externalID
	}
	retiredShortKey := seedKey(providers.ProviderAnthropic, "sk-9876", "")
	require.NoError(t, keys.SoftDeleteByProvider(ctx, installationID.String(), providers.ProviderAnthropic))
	shortKey := seedKey(providers.ProviderAnthropic, "sk-1234", "")
	longKey := seedKey(providers.ProviderOpenAI, "sk-proj-", "wxyz")

	telemetry := postgres.NewTelemetryRepo(pool)
	seedTurn := func(prefix, suffix string) string {
		requestID := uuid.NewString()
		require.NoError(t, telemetry.InsertRequestTelemetry(ctx, turnrecord.InsertTelemetryParams{
			InstallationID: installationID.String(), RequestID: requestID, SpanType: "router.upstream",
			TraceID: uuid.NewString(), Timestamp: time.Now(),
			CredentialKeyPrefix: prefix, CredentialKeySuffix: suffix,
		}))
		return requestID
	}
	shortTurn := seedTurn("sk-1234", "")
	longTurn := seedTurn("sk-ant-o", "wxyz")

	for range 2 {
		_, err = pool.Exec(ctx, string(migration))
		require.NoError(t, err)
	}

	for externalID, want := range map[string][2]string{
		retiredShortKey: {"", ""},
		shortKey:        {"", ""},
		longKey:         {"sk-proj-", "wxyz"},
	} {
		var prefix, suffix string
		require.NoError(t, pool.QueryRow(ctx,
			"SELECT key_prefix, key_suffix FROM router.model_router_external_api_keys WHERE external_id = $1",
			externalID).Scan(&prefix, &suffix))
		assert.Equal(t, want, [2]string{prefix, suffix}, "external key %s", externalID)
	}

	turnParts := func(requestID string) (prefix, suffix *string) {
		require.NoError(t, pool.QueryRow(ctx,
			"SELECT credential_key_prefix, credential_key_suffix FROM router.model_router_request_telemetry WHERE installation_id = $1 AND request_id = $2",
			installationID, requestID).Scan(&prefix, &suffix))
		return prefix, suffix
	}
	prefix, suffix := turnParts(shortTurn)
	assert.Nil(t, prefix, "a whole short credential must not stay in the telemetry prefix")
	assert.Nil(t, suffix)
	prefix, suffix = turnParts(longTurn)
	require.NotNil(t, prefix)
	require.NotNil(t, suffix)
	assert.Equal(t, "sk-ant-o", *prefix)
	assert.Equal(t, "wxyz", *suffix)
}
