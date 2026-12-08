package postgres_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"weave-os/router/internal/billing"
	"weave-os/router/internal/postgres"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDebitInference_IdempotencyKeyChargesOneTurnOnce(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	repo := postgres.NewBillingRepo(pool)
	org := uuid.NewString()

	_, err := pool.Exec(ctx, `INSERT INTO router.organization_credit_balance (organization_id, balance_usd_micros) VALUES ($1, 1000000)`, org)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM router.organization_credit_ledger WHERE organization_id = $1`, org)
		_, _ = pool.Exec(ctx, `DELETE FROM router.organization_credit_balance WHERE organization_id = $1`, org)
	})

	debit := billing.DebitParams{
		OrganizationID:     org,
		DeltaUsdMicros:     0,
		NotionalCostMicros: 2000,
		EntryType:          billing.EntryTypeInference,
		FeeUsdMicros:       -500,
		FeeEntryType:       billing.EntryTypeByokFee,
		RouterRequestID:    "req-idempotent",
		IdempotencyKey:     "turn-idempotent",
	}

	balance, err := repo.DebitInference(ctx, debit)
	require.NoError(t, err)
	assert.Equal(t, int64(999500), balance, "the BYOK fee moves the balance once")

	balance, err = repo.DebitInference(ctx, debit)
	require.ErrorIs(t, err, billing.ErrDebitReplayed)
	assert.Equal(t, int64(999500), balance, "a retried turn must report the committed balance, not debit again")

	var ledgerRows int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM router.organization_credit_ledger WHERE organization_id = $1`, org).Scan(&ledgerRows))
	assert.Equal(t, 2, ledgerRows, "one inference row and one fee row, no duplicates from the retry")

	var inferenceAfter, feeAfter int64
	require.NoError(t, pool.QueryRow(ctx, `SELECT balance_after_micros FROM router.organization_credit_ledger WHERE organization_id = $1 AND entry_type = 'inference'`, org).Scan(&inferenceAfter))
	require.NoError(t, pool.QueryRow(ctx, `SELECT balance_after_micros FROM router.organization_credit_ledger WHERE organization_id = $1 AND entry_type = 'byok_fee'`, org).Scan(&feeAfter))
	assert.Equal(t, int64(1_000_000), inferenceAfter, "the inference row records the pre-fee balance after the zero-delta turn")
	assert.Equal(t, int64(999_500), feeAfter, "the fee row records the true post-fee balance")
}

func TestDebitInference_ConcurrentRetriesChargeOneTurnOnce(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	repo := postgres.NewBillingRepo(pool)
	org := uuid.NewString()

	_, err := pool.Exec(ctx, `INSERT INTO router.organization_credit_balance (organization_id, balance_usd_micros) VALUES ($1, 1000000)`, org)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM router.organization_credit_ledger WHERE organization_id = $1`, org)
		_, _ = pool.Exec(ctx, `DELETE FROM router.organization_credit_balance WHERE organization_id = $1`, org)
	})

	debit := billing.DebitParams{
		OrganizationID:     org,
		DeltaUsdMicros:     -1000,
		NotionalCostMicros: 1000,
		EntryType:          billing.EntryTypeInference,
		RouterRequestID:    "req-concurrent",
		IdempotencyKey:     "turn-concurrent",
	}

	const attempts = 5
	var wg sync.WaitGroup
	errs := make(chan error, attempts)
	for range attempts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := repo.DebitInference(ctx, debit)
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	nilCount, replayCount := 0, 0
	for err := range errs {
		switch {
		case err == nil:
			nilCount++
		case errors.Is(err, billing.ErrDebitReplayed):
			replayCount++
		default:
			require.NoError(t, err, "concurrent retry failed")
		}
	}
	assert.Equal(t, 1, nilCount, "exactly one concurrent attempt admits the debit")
	assert.Equal(t, attempts-1, replayCount, "every other concurrent attempt is a replay")

	balance, err := repo.GetBalance(ctx, org)
	require.NoError(t, err)
	assert.Equal(t, int64(999000), balance, "concurrent retries must move the balance exactly once")

	var ledgerRows int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM router.organization_credit_ledger WHERE organization_id = $1`, org).Scan(&ledgerRows))
	assert.Equal(t, 1, ledgerRows, "concurrent retries must write one ledger row")

	var balanceAfter int64
	require.NoError(t, pool.QueryRow(ctx, `SELECT balance_after_micros FROM router.organization_credit_ledger WHERE organization_id = $1`, org).Scan(&balanceAfter))
	assert.Equal(t, int64(999000), balanceAfter, "the ledger row records the post-debit balance")
}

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

func TestBillingTablesExistDetectsMissingIdempotencyColumn(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback(ctx) }()

	ok, err := postgres.NewBillingRepo(tx).BillingTablesExist(ctx)
	require.NoError(t, err)
	require.True(t, ok, "the migrated schema carries the idempotency column and index")

	_, err = tx.Exec(ctx, "DROP INDEX router.organization_credit_ledger_idempotency_idx")
	require.NoError(t, err)
	_, err = tx.Exec(ctx, "ALTER TABLE router.organization_credit_ledger DROP COLUMN idempotency_key")
	require.NoError(t, err)

	ok, err = postgres.NewBillingRepo(tx).BillingTablesExist(ctx)
	require.NoError(t, err)
	assert.False(t, ok, "a missing idempotency schema must disable billing before the first debit")
}

func TestBillingTablesExistDetectsMissingIdempotencyIndex(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback(ctx) }()

	ok, err := postgres.NewBillingRepo(tx).BillingTablesExist(ctx)
	require.NoError(t, err)
	require.True(t, ok, "the migrated schema carries the partial unique index")

	_, err = tx.Exec(ctx, "DROP INDEX router.organization_credit_ledger_idempotency_idx")
	require.NoError(t, err)

	ok, err = postgres.NewBillingRepo(tx).BillingTablesExist(ctx)
	require.NoError(t, err)
	assert.False(t, ok, "the column alone is not enough: the unique index is what makes a retry a no-op")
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
