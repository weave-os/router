package postgres_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The provider CHECK on model_router_external_api_keys is an allowlist
// maintained by migration (0172 for Concentrate, 0181 for AI/ML API): a
// provider the dashboard offers must be insertable against the migrated
// schema. Gated on ROUTER_TEST_DATABASE_URL (see flag_definitions_test.go).
func TestExternalAPIKeyProviderCheckAcceptsAIMLAPI(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	installationID := uuid.New()
	_, err := pool.Exec(ctx, "INSERT INTO router.model_router_installations (id, external_id, name) VALUES ($1, $2, $2)", installationID, installationID.String()[:30])
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), "DELETE FROM router.model_router_installations WHERE id = $1", installationID)
	})

	insert := func(provider string) error {
		_, err := pool.Exec(ctx, `INSERT INTO router.model_router_external_api_keys
			(installation_id, external_id, provider, key_ciphertext, key_prefix, key_suffix, key_fingerprint)
			VALUES ($1, $2, $3, $4, $5, $6, $7)`,
			installationID, uuid.NewString(), provider, []byte("ciphertext"), "sk-aiml", "abcd", "fingerprint")
		return err
	}

	require.NoError(t, insert("aimlapi"), "an AI/ML API BYOK key must insert against the migrated schema")

	var stored string
	err = pool.QueryRow(ctx, "SELECT provider FROM router.model_router_external_api_keys WHERE installation_id = $1 AND provider = 'aimlapi'", installationID).Scan(&stored)
	require.NoError(t, err)
	assert.Equal(t, "aimlapi", stored)

	// The allowlist still rejects providers nobody added.
	assert.Error(t, insert("not-a-provider"))
}
