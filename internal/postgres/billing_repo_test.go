package postgres_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"weave-os/router/internal/billing"
	"weave-os/router/internal/postgres"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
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
		_, _ = pool.Exec(ctx, "DELETE FROM router.organization_monthly_spend WHERE organization_id=$1", org)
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
		_, _ = pool.Exec(ctx, "DELETE FROM router.organization_monthly_spend WHERE organization_id=$1", org)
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

	distinctErrs := make(chan error, attempts)
	for range attempts {
		charge := debit
		charge.RouterRequestID = uuid.NewString()
		charge.IdempotencyKey = charge.RouterRequestID
		go func() {
			_, err := repo.DebitInference(ctx, charge)
			distinctErrs <- err
		}()
	}
	for range attempts {
		require.NoError(t, <-distinctErrs)
	}
	var balances []int64
	require.NoError(t, pool.QueryRow(ctx, "SELECT array_agg(balance_after_micros ORDER BY balance_after_micros DESC) FROM router.organization_credit_ledger WHERE organization_id=$1", org).Scan(&balances))
	require.Equal(t, []int64{999000, 998000, 997000, 996000, 995000, 994000}, balances)
	var orgSpent int64
	require.NoError(t, pool.QueryRow(ctx, "SELECT SUM(spent_usd_micros) FROM router.organization_monthly_spend WHERE organization_id=$1", org).Scan(&orgSpent))
	require.EqualValues(t, 6000, orgSpent)
}

func TestBillingTablesExistDetectsMissingBillingTable(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()

	ok, err := postgres.NewBillingRepo(pool).BillingTablesExist(ctx)
	require.NoError(t, err)
	require.True(t, ok, "migrated database should report all billing tables present")

	tx, err := pool.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback(ctx) }()
	_, err = tx.Exec(ctx, "DROP TABLE router.organization_billing_overrides")
	require.NoError(t, err)

	ok, err = postgres.NewBillingRepo(tx).BillingTablesExist(ctx)
	require.NoError(t, err)
	assert.False(t, ok, "missing organization_billing_overrides must fail billing readiness")
}

func TestBillingIdempotencySchemaDetectsMissingIndex(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback(ctx) }()

	ready, err := postgres.NewBillingRepo(tx).BillingIdempotencySchemaExists(ctx)
	require.NoError(t, err)
	require.True(t, ready, "the migrated schema carries the idempotency column and partial unique index")

	_, err = tx.Exec(ctx, "DROP INDEX router.organization_credit_ledger_idempotency_idx")
	require.NoError(t, err)

	ready, err = postgres.NewBillingRepo(tx).BillingIdempotencySchemaExists(ctx)
	require.NoError(t, err)
	assert.False(t, ready, "without the unique index a retry is not idempotent, so the deploy must be refused")
}

func TestBillingIdempotencySchemaRejectsWrongIndex(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()

	for _, tc := range []struct {
		name      string
		statement string
	}{
		{
			name:      "non-unique index",
			statement: "CREATE INDEX organization_credit_ledger_idempotency_idx ON router.organization_credit_ledger (organization_id, idempotency_key, entry_type) WHERE idempotency_key IS NOT NULL",
		},
		{
			name:      "unique index on the wrong columns",
			statement: "CREATE UNIQUE INDEX organization_credit_ledger_idempotency_idx ON router.organization_credit_ledger (organization_id, idempotency_key) WHERE idempotency_key IS NOT NULL",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx, err := pool.Begin(ctx)
			require.NoError(t, err)
			defer func() { _ = tx.Rollback(ctx) }()

			_, err = tx.Exec(ctx, "DROP INDEX router.organization_credit_ledger_idempotency_idx")
			require.NoError(t, err)
			_, err = tx.Exec(ctx, tc.statement)
			require.NoError(t, err)

			ready, err := postgres.NewBillingRepo(tx).BillingIdempotencySchemaExists(ctx)
			require.NoError(t, err)
			assert.False(t, ready, "a mismatched index must not satisfy the debit arbiter check")
		})
	}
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

func TestDebitInference_DeadlineRecoveryAfterRestart(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	org := uuid.NewString()
	_, err := pool.Exec(ctx, "INSERT INTO router.organization_credit_balance (organization_id,balance_usd_micros) VALUES ($1,10000)", org)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, "DELETE FROM router.pending_inference_debits WHERE organization_id=$1", org)
		_, _ = pool.Exec(ctx, "DELETE FROM router.organization_credit_ledger WHERE organization_id=$1", org)
		_, _ = pool.Exec(ctx, "DELETE FROM router.organization_monthly_spend WHERE organization_id=$1", org)
		_, _ = pool.Exec(ctx, "DELETE FROM router.organization_credit_balance WHERE organization_id=$1", org)
	})
	lock, err := pool.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = lock.Rollback(ctx) }()
	_, err = lock.Exec(ctx, "SELECT 1 FROM router.organization_credit_balance WHERE organization_id=$1 FOR UPDATE", org)
	require.NoError(t, err)
	debit := billing.DebitParams{
		OrganizationID: org, RouterRequestID: "synthetic", IdempotencyKey: "synthetic",
		EntryType: billing.EntryTypeInference, DeltaUsdMicros: -1000, NotionalCostMicros: 1000,
		ServedAt: time.Date(2025, 1, 31, 23, 59, 59, 0, time.UTC),
	}
	// Server-side timeout confirms rollback before releasing the lock.
	config := pool.Config()
	config.ConnConfig.RuntimeParams["statement_timeout"] = "100ms"
	timeoutPool, err := pgxpool.NewWithConfig(ctx, config)
	require.NoError(t, err)
	defer timeoutPool.Close()
	repo := postgres.NewBillingRepo(timeoutPool)
	for range 2 {
		_, err = repo.DebitInference(ctx, debit)
		var pgErr *pgconn.PgError
		require.ErrorAs(t, err, &pgErr)
		require.Equal(t, "57014", pgErr.Code)
	}
	require.NoError(t, lock.Rollback(ctx))
	makeDue := func() {
		result, err := pool.Exec(ctx, "UPDATE router.pending_inference_debits SET retry_at=NOW() WHERE organization_id=$1", org)
		require.NoError(t, err)
		require.EqualValues(t, 1, result.RowsAffected())
	}
	makeDue()
	worker := postgres.NewBillingRepo(pool)
	id, frozen, err := worker.ClaimDebitRecovery(ctx)
	require.NoError(t, err)
	require.NotZero(t, id)
	require.Equal(t, debit, frozen)
	contenderID, _, err := repo.ClaimDebitRecovery(ctx)
	require.NoError(t, err)
	require.Zero(t, contenderID, "one worker owns the lease")
	// A crashed worker loses its lease before the ledger write.
	makeDue()
	restarted := postgres.NewBillingRepo(pool)
	svc := billing.NewService(restarted)
	found, err := svc.RecoverDebit(ctx, restarted)
	require.NoError(t, err)
	require.True(t, found)
	found, err = svc.RecoverDebit(ctx, restarted)
	require.NoError(t, err)
	require.False(t, found)
	_, err = restarted.DebitInference(ctx, frozen)
	require.ErrorIs(t, err, billing.ErrDebitReplayed)
	var pending int
	require.NoError(t, pool.QueryRow(ctx, "SELECT count(*) FROM router.pending_inference_debits WHERE organization_id=$1", org).Scan(&pending))
	require.Zero(t, pending)
	balance, err := restarted.GetBalance(ctx, org)
	require.NoError(t, err)
	require.EqualValues(t, 9000, balance)
	var spent int64
	require.NoError(t, pool.QueryRow(ctx, "SELECT spent_usd_micros FROM router.organization_monthly_spend WHERE organization_id=$1 AND month='2025-01-01'", org).Scan(&spent))
	require.EqualValues(t, 1000, spent)
}

func TestDebitInference_ReplayPreservesSpendCounters(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback(ctx) }()
	seedUsageFixture(t, ctx, tx)
	_, err = tx.Exec(ctx, "INSERT INTO router.organization_credit_balance (organization_id,balance_usd_micros) VALUES ($1,10000)", usageOrgID)
	require.NoError(t, err)
	repo := postgres.NewBillingRepo(tx)
	debit := billing.DebitParams{
		OrganizationID: usageOrgID, RouterRequestID: "counter", IdempotencyKey: "counter",
		EntryType: billing.EntryTypeInference, FeeEntryType: billing.EntryTypeByokFee, FeeUsdMicros: -120,
		APIKeyID: usageAPIKeyID, RouterUserID: usageUserID, DelegatedSessionID: "session", DelegatedTaskID: "task",
	}
	_, err = repo.DebitInference(ctx, debit)
	require.NoError(t, err)
	_, err = repo.DebitInference(ctx, debit)
	require.ErrorIs(t, err, billing.ErrDebitReplayed)
	apiKeySpent, _, found, err := repo.GetAPIKeySpend(ctx, usageAPIKeyID)
	require.NoError(t, err)
	require.True(t, found)
	require.EqualValues(t, 120, apiKeySpent)
	sessionSpent, taskSpent, err := repo.GetDelegatedTokenSpend(ctx, usageAPIKeyID, "session", "task")
	require.NoError(t, err)
	require.EqualValues(t, 120, sessionSpent)
	require.EqualValues(t, 120, taskSpent)
	var userSpent, orgSpent int64
	require.NoError(t, tx.QueryRow(ctx, "SELECT spent_usd_micros FROM router.model_router_user_monthly_spend WHERE router_user_id=$1", usageUserID).Scan(&userSpent))
	require.NoError(t, tx.QueryRow(ctx, "SELECT spent_usd_micros FROM router.organization_monthly_spend WHERE organization_id=$1", usageOrgID).Scan(&orgSpent))
	require.EqualValues(t, 120, userSpent)
	require.EqualValues(t, 120, orgSpent)
}

type crashBeforeLedger struct {
	*pgxpool.Pool
}

func (crashBeforeLedger) QueryRow(context.Context, string, ...any) pgx.Row {
	panic("crash before ledger")
}

func TestDebitInference_PersistBeforeLedger(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	org := uuid.NewString()
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, "DELETE FROM router.pending_inference_debits WHERE organization_id=$1", org)
	})
	repo := postgres.NewBillingRepo(crashBeforeLedger{pool})
	require.PanicsWithValue(t, "crash before ledger", func() {
		_, _ = repo.DebitInference(ctx, billing.DebitParams{OrganizationID: org, IdempotencyKey: "synthetic", EntryType: billing.EntryTypeInference, DeltaUsdMicros: -100})
	})
	var pending int
	require.NoError(t, pool.QueryRow(ctx, "SELECT count(*) FROM router.pending_inference_debits WHERE organization_id=$1", org).Scan(&pending))
	require.Equal(t, 1, pending)
}

func TestDebitInference_MissingBalanceKeepsOnlyOutstandingCharges(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback(ctx) }()
	repo := postgres.NewBillingRepo(tx)
	debit := billing.DebitParams{OrganizationID: uuid.NewString(), EntryType: billing.EntryTypeInference, NotionalCostMicros: 1000, IdempotencyKey: "subscription"}
	_, err = repo.DebitInference(ctx, debit)
	var costs []int64
	require.NoError(t, tx.QueryRow(ctx, "SELECT array_agg(notional_cost_micros) FROM router.organization_credit_ledger WHERE organization_id=$1", debit.OrganizationID).Scan(&costs))
	require.Equal(t, []int64{1000}, costs)
	require.NoError(t, err)
	_, err = repo.DebitInference(ctx, debit)
	require.ErrorIs(t, err, billing.ErrDebitReplayed)
	_, err = repo.GetBalance(ctx, debit.OrganizationID)
	require.ErrorIs(t, err, billing.ErrBalanceRowMissing)
	debit.IdempotencyKey = "fee"
	debit.FeeEntryType = billing.EntryTypeByokFee
	debit.FeeUsdMicros = -120
	_, err = repo.DebitInference(ctx, debit)
	require.ErrorIs(t, err, billing.ErrBalanceRowMissing)
	var keys []string
	require.NoError(t, tx.QueryRow(ctx, "SELECT array_agg(idempotency_key) FROM router.pending_inference_debits WHERE organization_id=$1", debit.OrganizationID).Scan(&keys))
	require.Equal(t, []string{"fee"}, keys)
}

// TestOrgMonthlySpend_ClampedClaimsDoNotStack pins the admission rule for the
// org monthly cap: a request that can only be funded by clamping into the
// leftover headroom must not be admitted while another reservation is still
// outstanding. Otherwise a burst of underfunded requests stacks: each holds a
// sliver of the cap, then each settles at its real (larger) cost, and the
// settled total overshoots the cap by far more than one request's cost.
//
// The interleaving below is the documented reproduction: a $1.00 cap, a $0.30
// per-request bound. Three requests reserve $0.30 each, a fourth clamps into
// the $0.10 left. The first three settle at $0.29 each, freeing $0.01 of
// headroom apiece, and three more requests clamp into those slivers. All four
// partially reserved requests settle at $0.30.
//
// With the admission rule enforced only one clamped request is admitted and the
// settled total lands one request's cost over the cap. Without it, four are
// admitted and the total reaches $2.07.
func TestOrgMonthlySpend_ClampedClaimsDoNotStack(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback(ctx) }()

	org := "org_clamp_" + uuid.NewString()[:8]
	repo := postgres.NewBillingRepo(tx)
	svc := billing.NewService(repo)

	_, err = tx.Exec(ctx, "INSERT INTO router.organization_credit_balance (organization_id, balance_usd_micros) VALUES ($1, 100000000)", org)
	require.NoError(t, err)
	_, err = tx.Exec(ctx, "INSERT INTO router.organization_spend_limits (organization_id, org_monthly_limit_usd_micros) VALUES ($1, 1000000)", org)
	require.NoError(t, err)

	const (
		capMicros     = int64(1_000_000)
		boundMicros   = int64(300_000)
		partialSettle = int64(290_000)
		fullSettle    = int64(300_000)
	)

	reserve := func(name string) (billing.OrgMonthlySpendReservation, bool) {
		res, err := svc.ReserveOrgMonthlySpend(ctx, org, boundMicros)
		require.NoError(t, err)
		if res.Reserved {
			t.Logf("%s admitted claimed=%d", name, res.ClaimedMicros)
		} else {
			t.Logf("%s refused", name)
		}
		return res, res.Reserved
	}
	settle := func(name string, micros int64) {
		_, err := repo.DebitInference(ctx, billing.DebitParams{
			OrganizationID:     org,
			DeltaUsdMicros:     -micros,
			NotionalCostMicros: micros,
			EntryType:          billing.EntryTypeInference,
			RouterRequestID:    name,
			IdempotencyKey:     name,
		})
		require.NoError(t, err)
	}
	release := func(name string, res billing.OrgMonthlySpendReservation) {
		require.NoError(t, svc.ReleaseOrgMonthlySpend(ctx, res.ReservationID))
		_ = name
	}

	// Three fully funded reservations.
	r1, ok := reserve("r1")
	require.True(t, ok)
	r2, ok := reserve("r2")
	require.True(t, ok)
	r3, ok := reserve("r3")
	require.True(t, ok)

	// A fourth can only be funded by clamping into the $0.10 left.
	r4, r4Admitted := reserve("r4")

	// The first three settle below their bound, freeing a sliver each; a new
	// request tries to clamp into that sliver every time.
	var clamped []billing.OrgMonthlySpendReservation
	for _, step := range []struct {
		name string
		res  billing.OrgMonthlySpendReservation
	}{
		{"r1", r1}, {"r2", r2}, {"r3", r3},
	} {
		settle(step.name, partialSettle)
		release(step.name, step.res)
		if extra, ok := reserve(step.name + "+"); ok {
			clamped = append(clamped, extra)
		}
	}

	// Every partially reserved request settles at its full cost.
	if r4Admitted {
		settle("r4", fullSettle)
		release("r4", r4)
	}
	for i, extra := range clamped {
		settle(fmt.Sprintf("clamped-%d", i), fullSettle)
		release(fmt.Sprintf("clamped-%d", i), extra)
	}

	var spent int64
	require.NoError(t, tx.QueryRow(ctx, "SELECT spent_usd_micros FROM router.organization_monthly_spend WHERE organization_id=$1", org).Scan(&spent))

	clampedAdmitted := len(clamped)
	if r4Admitted {
		clampedAdmitted++
	}
	t.Logf("spent=%d clamped_admitted=%d", spent, clampedAdmitted)

	assert.Equal(t, 1, clampedAdmitted, "only one clamped reservation may be outstanding at a time")
	assert.Equal(t, int64(1_170_000), spent, "final spend must be within one request's cost of the cap")
	assert.LessOrEqual(t, spent-capMicros, fullSettle, "overshoot must not exceed one request's cost")
}
