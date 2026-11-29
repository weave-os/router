package postgres_test

import (
	"context"
	"testing"
	"time"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/billing"
	"weave-os/router/internal/postgres"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBillingTablesExistDetectsMissingAutopayConfig(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()

	ok, err := postgres.NewBillingRepo(pool).BillingTablesExist(ctx)
	require.NoError(t, err)
	require.True(t, ok, "migrated database should report all billing tables present")

	tx, err := pool.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback(ctx) }()
	_, err = tx.Exec(ctx, "DROP TABLE router.subscriber_autopay_config")
	require.NoError(t, err)

	ok, err = postgres.NewBillingRepo(tx).BillingTablesExist(ctx)
	require.NoError(t, err)
	assert.False(t, ok, "missing subscriber_autopay_config must fail billing readiness")
}

func TestMalformedSpendIDsEnforceNoCapWithoutError(t *testing.T) {
	repo := postgres.NewBillingRepo(nil)
	ctx := context.Background()

	spent, keyCap, found, err := repo.GetAPIKeySpend(ctx, "not-a-uuid")
	require.NoError(t, err)
	assert.False(t, found)
	assert.Nil(t, keyCap)
	assert.Zero(t, spent)

	spent, limit, granted, err := repo.GetUserMonthlySpendAndLimit(ctx, "org", "not-a-uuid")
	require.NoError(t, err)
	assert.Nil(t, limit)
	assert.Zero(t, spent)
	assert.Zero(t, granted)
}

func TestMissingSpendGrantsFailsUserGateClosedWithoutDisablingBilling(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback(ctx) }()
	_, err = tx.Exec(ctx, "DROP TABLE router.model_router_user_spend_grants")
	require.NoError(t, err)

	tablesExist, err := postgres.NewBillingRepo(tx).BillingTablesExist(ctx)
	require.NoError(t, err)
	require.True(t, tablesExist, "a missing grants table must not switch billing off for the whole fleet")

	_, err = billing.CheckUserMonthlySpendLimit(ctx, billing.NewService(postgres.NewBillingRepo(tx)), "spend-grant-missing-org", "7c000000-0000-0000-0000-0000000000a1", func() bool { return false })
	assert.ErrorIs(t, err, billing.ErrSpendLimitCheckUnavailable, "the user gate fails closed for that request instead")
}

func TestAPIKeySpendBudgetSurvivesRotationAndLateDebit(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	installationID := uuid.New()
	originalKeyID := uuid.New()
	successorKeyID := uuid.New()
	organizationID := uuid.NewString()

	_, err := pool.Exec(ctx,
		"INSERT INTO router.model_router_installations (id, external_id, name) VALUES ($1, $2, $3)",
		installationID, installationID.String(), "spend-budget-lineage-test",
	)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, "DELETE FROM router.model_router_api_keys WHERE installation_id = $1", installationID)
		_, _ = pool.Exec(ctx, "DELETE FROM router.model_router_installations WHERE id = $1", installationID)
		_, _ = pool.Exec(ctx, "DELETE FROM router.organization_credit_ledger WHERE organization_id = $1", organizationID)
		_, _ = pool.Exec(ctx, "DELETE FROM router.organization_monthly_spend WHERE organization_id = $1", organizationID)
		_, _ = pool.Exec(ctx, "DELETE FROM router.organization_credit_balance WHERE organization_id = $1", organizationID)
	})
	_, err = pool.Exec(ctx,
		"INSERT INTO router.organization_credit_balance (organization_id, balance_usd_micros) VALUES ($1, $2)",
		organizationID, int64(10_000_000),
	)
	require.NoError(t, err)

	const (
		spendCapMicros = int64(5_000_000)
		initialSpend   = int64(2_000_000)
	)
	_, err = pool.Exec(ctx, `
		INSERT INTO router.model_router_api_keys
			(id, spend_budget_id, installation_id, external_id, key_prefix, key_hash, key_suffix, scope, spend_cap_usd_micros, spent_usd_micros)
		VALUES ($1, $1, $2, $3, 'rk_', $4, '0000', 'routing', $5, $6)
	`, originalKeyID, installationID, originalKeyID.String(), "spend-budget-original-"+originalKeyID.String(), spendCapMicros, initialSpend)
	require.NoError(t, err)

	// Rotation soft-deletes the old credential but deliberately leaves its row
	// as the durable owner for the replacement and any already-admitted calls.
	_, err = pool.Exec(ctx,
		"UPDATE router.model_router_api_keys SET deleted_at = NOW() WHERE id = $1",
		originalKeyID,
	)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		INSERT INTO router.model_router_api_keys
			(id, spend_budget_id, installation_id, external_id, key_prefix, key_hash, key_suffix, scope)
		VALUES ($1, $2, $3, $4, 'rk_', $5, '1111', 'routing')
	`, successorKeyID, originalKeyID, installationID, successorKeyID.String(), "spend-budget-successor-"+successorKeyID.String())
	require.NoError(t, err)

	repo := postgres.NewBillingRepo(pool)
	spent, cap, found, err := repo.GetAPIKeySpend(ctx, successorKeyID.String())
	require.NoError(t, err)
	require.True(t, found)
	require.NotNil(t, cap)
	require.Equal(t, spendCapMicros, *cap)
	require.Equal(t, initialSpend, spent)

	// The old request may already have authenticated before rotation. Its
	// spend-cap gate must still resolve the shared owner, not interpret the
	// revoked request-key row as an uncapped/missing credential.
	spent, cap, found, err = repo.GetAPIKeySpend(ctx, originalKeyID.String())
	require.NoError(t, err)
	require.True(t, found, "in-flight requests retain access to the shared cap record")
	require.NotNil(t, cap)
	require.Equal(t, spendCapMicros, *cap)
	require.Equal(t, initialSpend, spent)

	// This debit arrives after rotation and still carries the old authenticated
	// key ID. It must increment the shared owner rather than the revoked row.
	_, err = repo.DebitInference(ctx, billing.DebitParams{
		OrganizationID:     organizationID,
		DeltaUsdMicros:     -1_250_000,
		NotionalCostMicros: 1_250_000,
		EntryType:          "inference",
		APIKeyID:           originalKeyID.String(),
	})
	require.NoError(t, err)

	// Subsequent usage from the new key increments the same counter.
	_, err = repo.DebitInference(ctx, billing.DebitParams{
		OrganizationID:     organizationID,
		DeltaUsdMicros:     -250_000,
		NotionalCostMicros: 250_000,
		EntryType:          "inference",
		APIKeyID:           successorKeyID.String(),
	})
	require.NoError(t, err)

	spent, cap, found, err = repo.GetAPIKeySpend(ctx, successorKeyID.String())
	require.NoError(t, err)
	require.True(t, found)
	require.NotNil(t, cap)
	assert.Equal(t, spendCapMicros, *cap, "rotation must preserve the original cap")
	assert.Equal(t, int64(3_500_000), spent, "late old-key and new-key debits must accumulate on one budget")
}


func TestAPIKeyRepositoryCreatesAndRotatesStableSpendBudget(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	repositories := postgres.NewRepository(pool, auth.NoOpEncryptor{})

	installation, err := repositories.Installations.Create(ctx, auth.CreateInstallationParams{
		ExternalID: uuid.NewString(),
		Name:       "api-key-spend-budget-lineage",
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, "DELETE FROM router.model_router_api_keys WHERE installation_id = $1", uuid.MustParse(installation.ID))
		_, _ = pool.Exec(ctx, "DELETE FROM router.model_router_installations WHERE id = $1", uuid.MustParse(installation.ID))
	})

	capMicros := int64(5_000_000)
	original, err := repositories.APIKeys.Create(ctx, auth.CreateAPIKeyParams{
		InstallationID:    installation.ID,
		ExternalID:        uuid.NewString(),
		KeyPrefix:         "rk_",
		KeyHash:           uuid.NewString(),
		KeySuffix:         "0000",
		Scope:             auth.ScopeRouting,
		SpendCapUsdMicros: &capMicros,
	})
	require.NoError(t, err)
	require.Equal(t, original.ID, original.SpendBudgetID, "a newly issued key owns its own budget row")
	require.NotNil(t, original.SpendCapUsdMicros)
	require.Equal(t, capMicros, *original.SpendCapUsdMicros)

	service := auth.NewService(
		repositories.Installations,
		repositories.APIKeys,
		repositories.ExternalAPIKeys,
		repositories.Users,
		auth.NoOpAPIKeyCache{},
		nil,
		time.Now,
	)
	firstReplacement, _, err := service.RotateAPIKey(ctx, installation.ID, original.ID, nil)
	require.NoError(t, err)
	secondReplacement, _, err := service.RotateAPIKey(ctx, installation.ID, firstReplacement.ID, nil)
	require.NoError(t, err)

	for _, replacement := range []*auth.APIKey{firstReplacement, secondReplacement} {
		require.Equal(t, original.SpendBudgetID, replacement.SpendBudgetID,
			"every generation must retain the original spend owner")
		require.NotNil(t, replacement.SpendCapUsdMicros)
		require.Equal(t, capMicros, *replacement.SpendCapUsdMicros)
		spent, cap, found, err := postgres.NewBillingRepo(pool).GetAPIKeySpend(ctx, replacement.ID)
		require.NoError(t, err)
		require.True(t, found)
		require.NotNil(t, cap)
		require.Equal(t, capMicros, *cap)
		require.Zero(t, spent)
	}
}


func TestPersonalCredentialRotationPreservesSpendBudget(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	installationID := uuid.New()
	externalID := uuid.NewString()
	_, err := pool.Exec(ctx,
		"INSERT INTO router.model_router_installations (id, external_id, name) VALUES ($1, $2, $3)",
		installationID, externalID, "personal-spend-budget-lineage",
	)
	require.NoError(t, err)

	var subjectID uuid.UUID
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, "DELETE FROM router.model_router_api_keys WHERE installation_id = $1", installationID)
		_, _ = pool.Exec(ctx, "DELETE FROM router.credential_subject_installations WHERE installation_id = $1", installationID)
		_, _ = pool.Exec(ctx, "DELETE FROM router.credential_subjects WHERE id = $1", subjectID)
		_, _ = pool.Exec(ctx, "DELETE FROM router.model_router_installations WHERE id = $1", installationID)
	})

	repo := postgres.NewCredentialSubjectRepo(pool)
	original, err := repo.CreatePending(ctx, externalID, auth.CreateAPIKeyParams{
		InstallationID: installationID.String(),
		ExternalID:     uuid.NewString(),
		KeyPrefix:      "rk_",
		KeyHash:        uuid.NewString(),
		KeySuffix:      "0000",
		Scope:          auth.ScopeRouting,
	})
	require.NoError(t, err)
	subjectID = uuid.MustParse(original.CredentialSubjectID)

	const (
		spendCapMicros = int64(5_000_000)
		spentMicros    = int64(2_250_000)
	)
	_, err = pool.Exec(ctx, "UPDATE router.credential_subject_installations SET access_enabled = TRUE WHERE subject_id = $1 AND installation_id = $2", subjectID, installationID)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, "UPDATE router.credential_subjects SET projection_complete = TRUE WHERE id = $1", subjectID)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, "UPDATE router.model_router_api_keys SET spend_cap_usd_micros = $2, spent_usd_micros = $3 WHERE id = $1", uuid.MustParse(original.ID), spendCapMicros, spentMicros)
	require.NoError(t, err)

	replacement, err := repo.Rotate(ctx, externalID, subjectID.String(), original.ID, auth.CreateAPIKeyParams{
		InstallationID: installationID.String(),
		ExternalID:     uuid.NewString(),
		KeyPrefix:      "rk_",
		KeyHash:        uuid.NewString(),
		KeySuffix:      "1111",
		Scope:          auth.ScopeRouting,
	})
	require.NoError(t, err)
	require.Equal(t, original.SpendBudgetID, replacement.SpendBudgetID)
	require.NotNil(t, replacement.SpendCapUsdMicros)
	require.Equal(t, spendCapMicros, *replacement.SpendCapUsdMicros)

	spent, cap, found, err := postgres.NewBillingRepo(pool).GetAPIKeySpend(ctx, replacement.ID)
	require.NoError(t, err)
	require.True(t, found)
	require.NotNil(t, cap)
	require.Equal(t, spendCapMicros, *cap)
	require.Equal(t, spentMicros, spent, "personal rotation must retain the original lifetime spend")
}
