package postgres_test

import (
	"context"
	"testing"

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

func TestDebitDoesNotMoveAnotherOrgsKeySpend(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = tx.Rollback(ctx) })

	const (
		orgA = "tenant-scope-org-a"
		orgB = "tenant-scope-org-b"
	)
	instA, instB := uuid.New(), uuid.New()
	keyB := uuid.New()
	_, err = tx.Exec(ctx, `
		INSERT INTO router.model_router_installations (id, external_id, name) VALUES
			($1, $3, 'tenant-a'),
			($2, $4, 'tenant-b')`, instA, instB, orgA, orgB)
	require.NoError(t, err)
	_, err = tx.Exec(ctx, `
		INSERT INTO router.organization_credit_balance (organization_id, balance_usd_micros)
		VALUES ($1, 1000000)`, orgA)
	require.NoError(t, err)
	_, err = tx.Exec(ctx, `
		INSERT INTO router.model_router_api_keys
			(id, installation_id, external_id, key_prefix, key_hash, key_suffix, scope)
		VALUES ($1, $2, 'ext', 'rk_tenant', 'hash-tenant-scope', '0000', 'routing')`, keyB, instB)
	require.NoError(t, err)

	repo := postgres.NewBillingRepo(tx)
	balance, err := repo.DebitInference(ctx, billing.DebitParams{
		OrganizationID: orgA,
		APIKeyID:       keyB.String(),
		DeltaUsdMicros: -500_000,
		EntryType:      billing.EntryTypeInference,
	})
	require.NoError(t, err)
	assert.Equal(t, int64(500_000), balance, "org A pays for its own debit")

	spent, _, found, err := repo.GetAPIKeySpend(ctx, keyB.String())
	require.NoError(t, err)
	require.True(t, found)
	assert.Zero(t, spent, "org B's key spend must not move on org A's debit")

	keyA := uuid.New()
	_, err = tx.Exec(ctx, `
		INSERT INTO router.model_router_api_keys
			(id, installation_id, external_id, key_prefix, key_hash, key_suffix, scope)
		VALUES ($1, $2, 'ext-a', 'rk_tenant_a', 'hash-tenant-scope-a', '0001', 'routing')`, keyA, instA)
	require.NoError(t, err)
	_, err = repo.DebitInference(ctx, billing.DebitParams{
		OrganizationID: orgA,
		APIKeyID:       keyA.String(),
		DeltaUsdMicros: -200_000,
		EntryType:      billing.EntryTypeInference,
	})
	require.NoError(t, err)

	spent, _, found, err = repo.GetAPIKeySpend(ctx, keyA.String())
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, int64(200_000), spent, "org A's own key spend still moves")

	spent, _, found, err = repo.GetAPIKeySpend(ctx, keyB.String())
	require.NoError(t, err)
	require.True(t, found)
	assert.Zero(t, spent, "org B's key spend must not move on org A's debit")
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
