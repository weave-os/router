package postgres_test

import (
	"context"
	"database/sql"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/postgres"
)

func TestGetSubscriberForEmailRequiresCompleteProjection(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	installationID, subjectID := uuid.New(), uuid.New()
	email := "caller-" + subjectID.String()[:8] + "@example.com"
	_, err := pool.Exec(ctx,
		"INSERT INTO router.model_router_installations (id, external_id, name) VALUES ($1, $2, $2)",
		installationID, "caller-email-"+installationID.String()[:8])
	require.NoError(t, err)
	t.Cleanup(func() {
		for _, statement := range []string{
			"DELETE FROM router.credential_subject_identities WHERE installation_id = $1",
			"DELETE FROM router.credential_subject_installations WHERE installation_id = $1",
		} {
			_, cleanupErr := pool.Exec(context.Background(), statement, installationID)
			require.NoError(t, cleanupErr)
		}
		_, cleanupErr := pool.Exec(context.Background(), "DELETE FROM router.credential_subjects WHERE id = $1", subjectID)
		require.NoError(t, cleanupErr)
		_, cleanupErr = pool.Exec(context.Background(), "DELETE FROM router.model_router_installations WHERE id = $1", installationID)
		require.NoError(t, cleanupErr)
	})
	_, err = pool.Exec(ctx, "INSERT INTO router.credential_subjects (id, projection_complete) VALUES ($1, FALSE)", subjectID)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, "INSERT INTO router.credential_subject_installations (subject_id, installation_id, access_enabled) VALUES ($1, $2, TRUE)", subjectID, installationID)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, "INSERT INTO router.credential_subject_identities (subject_id, installation_id, email) VALUES ($1, $2, $3)", subjectID, installationID, email)
	require.NoError(t, err)
	repo := postgres.NewCredentialSubjectRepo(pool)

	_, err = repo.GetSubscriberForEmail(ctx, installationID.String(), email)
	require.ErrorIs(t, err, sql.ErrNoRows, "an incomplete projection must not fund a turn")
	_, err = repo.GetEmailForSubject(ctx, installationID.String(), subjectID.String())
	require.ErrorIs(t, err, sql.ErrNoRows, "an incomplete projection must not attribute a turn")

	_, err = pool.Exec(ctx, "UPDATE router.credential_subjects SET projection_complete = TRUE WHERE id = $1", subjectID)
	require.NoError(t, err)
	subscriberID, err := repo.GetSubscriberForEmail(ctx, installationID.String(), email)
	require.NoError(t, err)
	assert.Equal(t, subjectID.String(), subscriberID)

	gotEmail, err := repo.GetEmailForSubject(ctx, installationID.String(), subjectID.String())
	require.NoError(t, err)
	assert.Equal(t, email, gotEmail)

	_, err = pool.Exec(ctx, "UPDATE router.credential_subject_installations SET access_enabled = FALSE WHERE subject_id = $1 AND installation_id = $2", subjectID, installationID)
	require.NoError(t, err)
	_, err = repo.GetEmailForSubject(ctx, installationID.String(), subjectID.String())
	require.ErrorIs(t, err, sql.ErrNoRows, "disabled installation access must not resolve owner email")

	_, err = pool.Exec(ctx, "UPDATE router.credential_subject_installations SET access_enabled = TRUE WHERE subject_id = $1 AND installation_id = $2", subjectID, installationID)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, "UPDATE router.credential_subject_identities SET revoked_at = CURRENT_TIMESTAMP WHERE subject_id = $1 AND installation_id = $2", subjectID, installationID)
	require.NoError(t, err)
	_, err = repo.GetEmailForSubject(ctx, installationID.String(), subjectID.String())
	require.ErrorIs(t, err, sql.ErrNoRows, "revoked identity must not resolve owner email")

	_, err = pool.Exec(ctx, "UPDATE router.credential_subject_identities SET revoked_at = NULL WHERE subject_id = $1 AND installation_id = $2", subjectID, installationID)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, "UPDATE router.credential_subjects SET revoked_at = CURRENT_TIMESTAMP WHERE id = $1", subjectID)
	require.NoError(t, err)
	_, err = repo.GetEmailForSubject(ctx, installationID.String(), subjectID.String())
	require.ErrorIs(t, err, sql.ErrNoRows, "revoked subject must not resolve owner email")
}
