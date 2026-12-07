package postgres_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/sqlc"
)

func TestServingAdmissionReadsAConvertedKeysRetiredSubject(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	installationID, subjectID, keyID := uuid.New(), uuid.New(), uuid.New()
	_, err := pool.Exec(ctx,
		"INSERT INTO router.model_router_installations (id, external_id, name) VALUES ($1, $2, $2)",
		installationID, "retired-subject-"+installationID.String()[:8])
	require.NoError(t, err)
	t.Cleanup(func() {
		_, cleanupErr := pool.Exec(context.Background(), "DELETE FROM router.model_router_api_keys WHERE installation_id = $1", installationID)
		require.NoError(t, cleanupErr)
		_, cleanupErr = pool.Exec(context.Background(), "DELETE FROM router.credential_subjects WHERE id = $1", subjectID)
		require.NoError(t, cleanupErr)
		_, cleanupErr = pool.Exec(context.Background(), "DELETE FROM router.model_router_installations WHERE id = $1", installationID)
		require.NoError(t, cleanupErr)
	})
	_, err = pool.Exec(ctx, "INSERT INTO router.credential_subjects (id, projection_complete) VALUES ($1, TRUE)", subjectID)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		INSERT INTO router.model_router_api_keys
			(id, installation_id, external_id, key_prefix, key_hash, key_suffix, retired_credential_subject_id)
		VALUES ($1, $2, $3, $4, $5, 'test', $6)`,
		keyID, installationID, keyID.String()[:8], "wv_"+keyID.String()[:8], "hash-"+keyID.String(), subjectID)
	require.NoError(t, err)

	row, err := sqlc.New(pool).GetServingCredentialForAdmission(ctx, sqlc.GetServingCredentialForAdmissionParams{
		APIKeyID: keyID, InstallationID: installationID,
	})
	require.NoError(t, err)

	assert.False(t, row.CredentialSubjectID.Valid, "a converted key has no live subject")
	require.True(t, row.RetiredCredentialSubjectID.Valid)
	assert.Equal(t, subjectID, uuid.UUID(row.RetiredCredentialSubjectID.Bytes))
}
