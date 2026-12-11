package postgres_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"weave-os/router/internal/billing"
	"weave-os/router/internal/postgres"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/router/catalog"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type billingFundsFixture struct {
	pool           *pgxpool.Pool
	orgID          string
	installationID uuid.UUID
	apiKeyID       uuid.UUID
	userID         uuid.UUID
}

func newBillingFundsFixture(t *testing.T, balanceMicros int64) billingFundsFixture {
	t.Helper()
	pool := testPool(t)
	ctx := context.Background()
	suffix := uuid.NewString()
	f := billingFundsFixture{
		pool:           pool,
		orgID:          suffix,
		installationID: uuid.New(),
		apiKeyID:       uuid.New(),
		userID:         uuid.New(),
	}
	t.Cleanup(func() {
		cleanupCtx := context.Background()
		for _, statement := range []string{
			"DELETE FROM router.organization_credit_ledger WHERE organization_id = $1",
			"DELETE FROM router.organization_monthly_spend WHERE organization_id = $1",
			"DELETE FROM router.organization_credit_balance WHERE organization_id = $1",
		} {
			_, err := pool.Exec(cleanupCtx, statement, f.orgID)
			require.NoError(t, err)
		}
		_, err := pool.Exec(cleanupCtx, "DELETE FROM router.model_router_installations WHERE id = $1", f.installationID)
		require.NoError(t, err)
	})

	_, err := pool.Exec(ctx, "INSERT INTO router.model_router_installations (id, external_id, name) VALUES ($1, $2, $3)", f.installationID, f.orgID, "billing funds guard")
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO router.model_router_api_keys
		(id, installation_id, external_id, name, key_prefix, key_hash, key_suffix)
		VALUES ($1, $2, $3, 'billing-funds', 'rk_', $4, '0000')`, f.apiKeyID, f.installationID, f.apiKeyID.String(), "billing-funds-"+suffix)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, "INSERT INTO router.model_router_users (id, installation_id, email) VALUES ($1, $2, $3)", f.userID, f.installationID, "billing-funds-"+suffix+"@example.com")
	require.NoError(t, err)
	_, err = pool.Exec(ctx, "INSERT INTO router.organization_credit_balance (organization_id, balance_usd_micros) VALUES ($1, $2)", f.orgID, balanceMicros)
	require.NoError(t, err)
	return f
}

func (f billingFundsFixture) service() *billing.Service {
	return billing.NewService(postgres.NewBillingRepo(f.pool))
}

func (f billingFundsFixture) params(requestID string, inputTokens int) billing.DebitInferenceParams {
	return billing.DebitInferenceParams{
		OrganizationID:     f.orgID,
		RouterRequestID:    requestID,
		Model:              catalog.ModelIDClaudeSonnet46.String(),
		Provider:           providers.ProviderAnthropic,
		InputTokens:        inputTokens,
		Pricing:            catalog.Pricing{InputUSDPer1M: 1.00},
		APIKeyID:           f.apiKeyID.String(),
		RouterUserID:       f.userID.String(),
		DelegatedSessionID: "session-" + requestID,
		DelegatedTaskID:    "task-" + requestID,
	}
}

func (f billingFundsFixture) balance(t *testing.T) int64 {
	t.Helper()
	balance, err := f.service().PrepaidBalance(context.Background(), billing.OrganizationOwner(f.orgID))
	require.NoError(t, err)
	return balance
}

func (f billingFundsFixture) sideEffects(t *testing.T) (ledgerRows, delegatedRows, userMonthRows, orgMonthRows int, keySpend int64) {
	t.Helper()
	ctx := context.Background()
	err := f.pool.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM router.organization_credit_ledger WHERE organization_id = $1),
		(SELECT count(*) FROM router.delegated_token_spend WHERE issuer_key_id = $2),
		(SELECT count(*) FROM router.model_router_user_monthly_spend WHERE router_user_id = $3),
		(SELECT count(*) FROM router.organization_monthly_spend WHERE organization_id = $1),
		(SELECT spent_usd_micros FROM router.model_router_api_keys WHERE id = $2)`, f.orgID, f.apiKeyID, f.userID).
		Scan(&ledgerRows, &delegatedRows, &userMonthRows, &orgMonthRows, &keySpend)
	require.NoError(t, err)
	return ledgerRows, delegatedRows, userMonthRows, orgMonthRows, keySpend
}

func (f billingFundsFixture) requireNoSideEffects(t *testing.T) {
	t.Helper()
	ledgerRows, delegatedRows, userMonthRows, orgMonthRows, keySpend := f.sideEffects(t)
	assert.Zero(t, ledgerRows, "refused debit must write no inference or fee ledger rows")
	assert.Zero(t, delegatedRows, "refused debit must write no delegated spend counters")
	assert.Zero(t, userMonthRows, "refused debit must write no user monthly counter")
	assert.Zero(t, orgMonthRows, "refused debit must write no organization monthly counter")
	assert.Zero(t, keySpend, "refused debit must leave API-key lifetime spend unchanged")
}

func TestBillingRepoInsufficientFundsIsAtomicThroughService(t *testing.T) {
	f := newBillingFundsFixture(t, 500_000)
	ctx := context.Background()

	balance, err := f.service().DebitForInference(ctx, f.params("over-funds", 1_000_000))
	require.ErrorIs(t, err, billing.ErrInsufficientCredits)
	assert.Zero(t, balance)
	assert.Equal(t, int64(500_000), f.balance(t), "refusal must leave the prepaid balance unchanged")
	f.requireNoSideEffects(t)

	balance, err = f.service().DebitForInference(ctx, f.params("affordable", 100_000))
	require.NoError(t, err)
	assert.Equal(t, int64(400_000), balance)
	assert.Equal(t, int64(400_000), f.balance(t))
}

func TestBillingRepoConcurrentDebitsCannotOverdraw(t *testing.T) {
	f := newBillingFundsFixture(t, 1_000_000)
	ctx := context.Background()
	start := make(chan struct{})
	results := make(chan error, 2)
	var wg sync.WaitGroup
	for i := range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := f.service().DebitForInference(ctx, f.params(fmt.Sprintf("concurrent-%d", i), 1_000_000))
			results <- err
		}()
	}
	close(start)
	wg.Wait()
	close(results)

	var successes, insufficient int
	for err := range results {
		switch {
		case err == nil:
			successes++
		case errors.Is(err, billing.ErrInsufficientCredits):
			insufficient++
		default:
			require.NoError(t, err)
		}
	}
	assert.Equal(t, 1, successes, "funds cover exactly one of the two debits")
	assert.Equal(t, 1, insufficient, "the other debit must be refused")
	assert.Zero(t, f.balance(t), "the successful debit consumes all available funds")
	ledgerRows, delegatedRows, userMonthRows, orgMonthRows, keySpend := f.sideEffects(t)
	assert.Equal(t, 1, ledgerRows, "exactly one inference ledger row may be written")
	assert.Equal(t, 2, delegatedRows, "only the successful debit writes its session and task counters")
	assert.Equal(t, 1, userMonthRows)
	assert.Equal(t, 1, orgMonthRows)
	assert.Equal(t, int64(1_000_000), keySpend)
}

func TestBillingRepoMissingBalanceRowClassificationSurvivesFundsGuard(t *testing.T) {
	pool := testPool(t)
	orgID := uuid.NewString()
	repo := postgres.NewBillingRepo(pool)
	_, err := billing.NewService(repo).DebitForInference(context.Background(), billing.DebitInferenceParams{
		OrganizationID: orgID,
		Model:          catalog.ModelIDClaudeSonnet46.String(),
		Provider:       providers.ProviderAnthropic,
		InputTokens:    1_000_000,
		Pricing:        catalog.Pricing{InputUSDPer1M: 1.00},
	})
	require.ErrorIs(t, err, billing.ErrBalanceRowMissing)
	assert.NotErrorIs(t, err, billing.ErrInsufficientCredits)
}

func TestBillingRepoNonnegativeAndAffordableByokRowsSurviveFundsGuard(t *testing.T) {
	t.Run("affordable BYOK fee writes inference and fee rows", func(t *testing.T) {
		f := newBillingFundsFixture(t, 100_000)
		params := f.params("byok-affordable", 1_000_000)
		params.ByokServed = true
		balance, err := f.service().WithByokFeeRate(0.05).DebitForInference(context.Background(), params)
		require.NoError(t, err)
		assert.Equal(t, int64(50_000), balance)
		assert.Equal(t, int64(50_000), f.balance(t))

		rows, err := f.pool.Query(context.Background(), `SELECT entry_type, delta_usd_micros, notional_cost_micros, balance_after_micros
			FROM router.organization_credit_ledger WHERE organization_id = $1 ORDER BY entry_type`, f.orgID)
		require.NoError(t, err)
		defer rows.Close()
		type ledgerRow struct {
			entryType string
			delta     int64
			notional  int64
			after     int64
		}
		var got []ledgerRow
		for rows.Next() {
			var row ledgerRow
			require.NoError(t, rows.Scan(&row.entryType, &row.delta, &row.notional, &row.after))
			got = append(got, row)
		}
		require.NoError(t, rows.Err())
		assert.Equal(t, []ledgerRow{
			{entryType: billing.EntryTypeByokFee, delta: -50_000, notional: 0, after: 50_000},
			{entryType: billing.EntryTypeInference, delta: 0, notional: 1_000_000, after: 100_000},
		}, got)
	})

	t.Run("zero-delta override row survives a negative legacy balance", func(t *testing.T) {
		f := newBillingFundsFixture(t, -100_000)
		params := f.params("zero-delta", 1_000_000)
		params.HasOverride = true
		balance, err := f.service().DebitForInference(context.Background(), params)
		require.NoError(t, err)
		assert.Equal(t, int64(-100_000), balance)
		assert.Equal(t, int64(-100_000), f.balance(t))
		ledgerRows, _, _, _, keySpend := f.sideEffects(t)
		assert.Equal(t, 1, ledgerRows)
		assert.Zero(t, keySpend)
	})

	t.Run("positive top-up applies to a negative legacy balance", func(t *testing.T) {
		f := newBillingFundsFixture(t, -100_000)
		balance, err := f.service().DebitPrepaid(context.Background(), billing.PrepaidDebit{
			Owner:              billing.OrganizationOwner(f.orgID),
			DeltaUsdMicros:     250_000,
			NotionalCostMicros: 0,
			EntryType:          "topup",
			RouterRequestID:    "legacy-topup",
			RouterModel:        catalog.ModelIDClaudeSonnet46.String(),
		})
		require.NoError(t, err)
		assert.Equal(t, int64(150_000), balance)
		assert.Equal(t, int64(150_000), f.balance(t))
		var delta int64
		var entryType string
		require.NoError(t, f.pool.QueryRow(context.Background(), `SELECT delta_usd_micros, entry_type
			FROM router.organization_credit_ledger WHERE organization_id = $1`, f.orgID).Scan(&delta, &entryType))
		assert.Equal(t, int64(250_000), delta)
		assert.Equal(t, "topup", entryType)
	})
}
