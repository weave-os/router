package postgres_test

import (
	"context"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/postgres"
)

func seedUserTestInstallation(t *testing.T, pool *pgxpool.Pool) uuid.UUID {
	t.Helper()
	installationID := uuid.New()
	_, err := pool.Exec(context.Background(),
		"INSERT INTO router.model_router_installations (id, external_id, name) VALUES ($1, $2, $2)",
		installationID, "user-test-"+installationID.String()[:8])
	require.NoError(t, err)
	t.Cleanup(func() {
		_, cleanupErr := pool.Exec(context.Background(), "DELETE FROM router.model_router_installations WHERE id = $1", installationID)
		require.NoError(t, cleanupErr)
	})
	return installationID
}

func seedUserTestSubject(t *testing.T, pool *pgxpool.Pool, installationID uuid.UUID) uuid.UUID {
	t.Helper()
	subjectID := uuid.New()
	_, err := pool.Exec(context.Background(),
		"INSERT INTO router.credential_subjects (id, projection_complete) VALUES ($1, TRUE)",
		subjectID)
	require.NoError(t, err)
	_, err = pool.Exec(context.Background(),
		"INSERT INTO router.credential_subject_installations (subject_id, installation_id, access_enabled) VALUES ($1, $2, TRUE)",
		subjectID, installationID)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, cleanupErr := pool.Exec(context.Background(),
			"DELETE FROM router.model_router_users WHERE installation_id = $1 AND credential_subject_id = $2",
			installationID, subjectID)
		require.NoError(t, cleanupErr)
		_, cleanupErr = pool.Exec(context.Background(),
			"DELETE FROM router.credential_subject_installations WHERE subject_id = $1 AND installation_id = $2",
			subjectID, installationID)
		require.NoError(t, cleanupErr)
		_, cleanupErr = pool.Exec(context.Background(),
			"DELETE FROM router.credential_subjects WHERE id = $1",
			subjectID)
		require.NoError(t, cleanupErr)
	})
	return subjectID
}

func TestUserRepo_UpsertByAccountUUIDReusesExistingEmailRow(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	installationID := seedUserTestInstallation(t, pool)
	accountUUID := uuid.New().String()
	email := "alice-" + installationID.String()[:8] + "@example.com"
	repo := postgres.NewUserRepository(pool)

	emailUser, err := repo.UpsertByEmail(ctx, auth.UpsertUserParams{
		InstallationID:    installationID.String(),
		Email:             email,
		ClaudeAccountUUID: &accountUUID,
	})
	require.NoError(t, err)

	name := "Alice"
	accountUser, err := repo.UpsertByAccountUUID(ctx, auth.UpsertUserByAccountUUIDParams{
		InstallationID:    installationID.String(),
		ClaudeAccountUUID: accountUUID,
		DisplayName:       &name,
	})
	require.NoError(t, err)
	assert.Equal(t, emailUser.ID, accountUser.ID, "must reuse existing email-identified row")
	assert.Equal(t, email, accountUser.Email)
	require.NotNil(t, accountUser.DisplayName)
	assert.Equal(t, name, *accountUser.DisplayName)

	users, err := repo.ListForInstallation(ctx, installationID.String())
	require.NoError(t, err)
	assert.Len(t, users, 1, "must not create a duplicate email=NULL row")
}

func TestUserRepo_UpsertByAccountUUIDPrefersIdentifiedRowWhenDuplicatesExist(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	installationID := seedUserTestInstallation(t, pool)
	accountUUID := uuid.New()
	email := "alice-" + installationID.String()[:8] + "@example.com"

	// Simulate pre-existing duplicate rows: an older email=NULL row and a newer email-identified row.
	var nullEmailRowID, emailRowID uuid.UUID
	err := pool.QueryRow(ctx,
		`INSERT INTO router.model_router_users (installation_id, email, claude_account_uuid, first_seen_at)
		 VALUES ($1, NULL, $2, CURRENT_TIMESTAMP - INTERVAL '1 hour') RETURNING id`,
		installationID, accountUUID).Scan(&nullEmailRowID)
	require.NoError(t, err)
	err = pool.QueryRow(ctx,
		`INSERT INTO router.model_router_users (installation_id, email, claude_account_uuid, first_seen_at)
		 VALUES ($1, $2, $3, CURRENT_TIMESTAMP) RETURNING id`,
		installationID, email, accountUUID).Scan(&emailRowID)
	require.NoError(t, err)

	repo := postgres.NewUserRepository(pool)
	got, err := repo.UpsertByAccountUUID(ctx, auth.UpsertUserByAccountUUIDParams{
		InstallationID:    installationID.String(),
		ClaudeAccountUUID: accountUUID.String(),
	})
	require.NoError(t, err)
	assert.Equal(t, emailRowID.String(), got.ID, "must prefer email-identified row over email=NULL duplicate")
	assert.NotEqual(t, nullEmailRowID.String(), got.ID)

	users, err := repo.ListForInstallation(ctx, installationID.String())
	require.NoError(t, err)
	assert.Len(t, users, 2, "must not insert a third duplicate row")
}

func TestUserRepo_UpsertByAccountUUIDWithCredentialSubjectAndEmailPromotion(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	installationID := seedUserTestInstallation(t, pool)
	subjectID := seedUserTestSubject(t, pool, installationID)
	accountUUID := uuid.New().String()
	credentialSubjectID := subjectID.String()
	email := "bob-" + installationID.String()[:8] + "@example.com"
	repo := postgres.NewUserRepository(pool)

	// 1. Request with claude_account_uuid + credential_subject_id (email == "").
	created, err := repo.UpsertByAccountUUID(ctx, auth.UpsertUserByAccountUUIDParams{
		InstallationID:      installationID.String(),
		ClaudeAccountUUID:   accountUUID,
		CredentialSubjectID: &credentialSubjectID,
	})
	require.NoError(t, err)
	require.NotNil(t, created.ClaudeAccountUUID)
	assert.Equal(t, accountUUID, *created.ClaudeAccountUUID)
	require.NotNil(t, created.CredentialSubjectID)
	assert.Equal(t, credentialSubjectID, *created.CredentialSubjectID)

	// 2. Subsequent request with only credential_subject_id resolves to the same row.
	bySubject, err := repo.UpsertByCredentialSubject(ctx, auth.UpsertUserByCredentialSubjectParams{
		InstallationID:      installationID.String(),
		CredentialSubjectID: credentialSubjectID,
	})
	require.NoError(t, err)
	assert.Equal(t, created.ID, bySubject.ID, "subject-only request must reuse existing account+subject row")

	// 3. Subsequent request with only claude_account_uuid resolves to the same row and keeps subject.
	byAccount, err := repo.UpsertByAccountUUID(ctx, auth.UpsertUserByAccountUUIDParams{
		InstallationID:    installationID.String(),
		ClaudeAccountUUID: accountUUID,
	})
	require.NoError(t, err)
	assert.Equal(t, created.ID, byAccount.ID)
	require.NotNil(t, byAccount.CredentialSubjectID)
	assert.Equal(t, credentialSubjectID, *byAccount.CredentialSubjectID)

	// 4. Later email-bearing request with the same claude_account_uuid promotes the row in place.
	promoted, err := repo.UpsertByEmail(ctx, auth.UpsertUserParams{
		InstallationID:    installationID.String(),
		Email:             email,
		ClaudeAccountUUID: &accountUUID,
	})
	require.NoError(t, err)
	assert.Equal(t, created.ID, promoted.ID, "email arrival must promote existing row in place")
	assert.Equal(t, email, promoted.Email)
	require.NotNil(t, promoted.CredentialSubjectID)
	assert.Equal(t, credentialSubjectID, *promoted.CredentialSubjectID)

	// 5. Follow-up subject-only request still resolves to the promoted email row.
	afterPromotion, err := repo.UpsertByCredentialSubject(ctx, auth.UpsertUserByCredentialSubjectParams{
		InstallationID:      installationID.String(),
		CredentialSubjectID: credentialSubjectID,
	})
	require.NoError(t, err)
	assert.Equal(t, created.ID, afterPromotion.ID)
	assert.Equal(t, email, afterPromotion.Email)

	users, err := repo.ListForInstallation(ctx, installationID.String())
	require.NoError(t, err)
	assert.Len(t, users, 1, "all requests must converge onto a single row")
}

func TestUserRepo_UpsertByAccountUUIDBackfillsSubjectRespectingUniqueIndex(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	installationID := seedUserTestInstallation(t, pool)
	subjectFree := seedUserTestSubject(t, pool, installationID).String()
	subjectOwned := seedUserTestSubject(t, pool, installationID).String()
	repo := postgres.NewUserRepository(pool)

	// Case A: email row exists with claude_account_uuid and NULL subject; subjectFree is unclaimed.
	accountA := uuid.New().String()
	emailA := "carol-" + installationID.String()[:8] + "@example.com"
	rowA, err := repo.UpsertByEmail(ctx, auth.UpsertUserParams{
		InstallationID:    installationID.String(),
		Email:             emailA,
		ClaudeAccountUUID: &accountA,
	})
	require.NoError(t, err)

	gotA, err := repo.UpsertByAccountUUID(ctx, auth.UpsertUserByAccountUUIDParams{
		InstallationID:      installationID.String(),
		ClaudeAccountUUID:   accountA,
		CredentialSubjectID: &subjectFree,
	})
	require.NoError(t, err)
	assert.Equal(t, rowA.ID, gotA.ID)
	require.NotNil(t, gotA.CredentialSubjectID)
	assert.Equal(t, subjectFree, *gotA.CredentialSubjectID, "unclaimed subject must be backfilled")

	// Case B: another email=NULL row already owns subjectOwned; backfilling onto rowB must be skipped cleanly.
	_, err = repo.UpsertByCredentialSubject(ctx, auth.UpsertUserByCredentialSubjectParams{
		InstallationID:      installationID.String(),
		CredentialSubjectID: subjectOwned,
	})
	require.NoError(t, err)

	accountB := uuid.New().String()
	emailB := "dave-" + installationID.String()[:8] + "@example.com"
	rowB, err := repo.UpsertByEmail(ctx, auth.UpsertUserParams{
		InstallationID:    installationID.String(),
		Email:             emailB,
		ClaudeAccountUUID: &accountB,
	})
	require.NoError(t, err)

	gotB, err := repo.UpsertByAccountUUID(ctx, auth.UpsertUserByAccountUUIDParams{
		InstallationID:      installationID.String(),
		ClaudeAccountUUID:   accountB,
		CredentialSubjectID: &subjectOwned,
	})
	require.NoError(t, err)
	assert.Equal(t, rowB.ID, gotB.ID, "must still reuse existing account-matched email row")
	assert.Nil(t, gotB.CredentialSubjectID, "must not duplicate credential_subject_id already owned by an email=NULL row")
}

func TestUserRepo_UpsertByAccountUUIDReusesExistingSubjectOnlyRow(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	installationID := seedUserTestInstallation(t, pool)
	subjectID := seedUserTestSubject(t, pool, installationID).String()
	accountUUID := uuid.New().String()
	email := "erin-" + installationID.String()[:8] + "@example.com"
	repo := postgres.NewUserRepository(pool)

	// 1. Subject-only row created first (e.g., request with neither email nor account UUID).
	subjectRow, err := repo.UpsertByCredentialSubject(ctx, auth.UpsertUserByCredentialSubjectParams{
		InstallationID:      installationID.String(),
		CredentialSubjectID: subjectID,
	})
	require.NoError(t, err)

	// 2. Request with account_uuid + same credential_subject_id reuses that row and records account_uuid.
	enriched, err := repo.UpsertByAccountUUID(ctx, auth.UpsertUserByAccountUUIDParams{
		InstallationID:      installationID.String(),
		ClaudeAccountUUID:   accountUUID,
		CredentialSubjectID: &subjectID,
	})
	require.NoError(t, err)
	assert.Equal(t, subjectRow.ID, enriched.ID, "must reuse existing subject-only row")
	require.NotNil(t, enriched.ClaudeAccountUUID)
	assert.Equal(t, accountUUID, *enriched.ClaudeAccountUUID)

	// 3. Email arrives later with account_uuid and promotes the same row in place.
	promoted, err := repo.UpsertByEmail(ctx, auth.UpsertUserParams{
		InstallationID:    installationID.String(),
		Email:             email,
		ClaudeAccountUUID: &accountUUID,
	})
	require.NoError(t, err)
	assert.Equal(t, subjectRow.ID, promoted.ID)
	assert.Equal(t, email, promoted.Email)

	users, err := repo.ListForInstallation(ctx, installationID.String())
	require.NoError(t, err)
	assert.Len(t, users, 1)
}

func TestUserRepo_UpsertByAccountUUIDConcurrentAttachment(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	installationID := seedUserTestInstallation(t, pool)
	repo := postgres.NewUserRepository(pool)

	for range 10 {
		subjectID := seedUserTestSubject(t, pool, installationID).String()
		accountUUID := uuid.New().String()

		_, err := repo.UpsertByCredentialSubject(ctx, auth.UpsertUserByCredentialSubjectParams{
			InstallationID:      installationID.String(),
			CredentialSubjectID: subjectID,
		})
		require.NoError(t, err)

		start := make(chan struct{})
		var (
			wg           sync.WaitGroup
			personalUser *auth.User
			personalErr  error
			sharedUser   *auth.User
			sharedErr    error
		)
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			personalUser, personalErr = repo.UpsertByAccountUUID(ctx, auth.UpsertUserByAccountUUIDParams{
				InstallationID:      installationID.String(),
				ClaudeAccountUUID:   accountUUID,
				CredentialSubjectID: &subjectID,
			})
		}()
		go func() {
			defer wg.Done()
			<-start
			sharedUser, sharedErr = repo.UpsertByAccountUUID(ctx, auth.UpsertUserByAccountUUIDParams{
				InstallationID:    installationID.String(),
				ClaudeAccountUUID: accountUUID,
			})
		}()
		close(start)
		wg.Wait()

		require.NoError(t, personalErr)
		require.NoError(t, sharedErr)
		require.NotNil(t, personalUser)
		require.NotNil(t, sharedUser)
		assert.NotEmpty(t, personalUser.ID)
		assert.NotEmpty(t, sharedUser.ID)
	}
}
