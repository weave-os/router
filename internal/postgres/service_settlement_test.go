package postgres_test

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"weave-os/router/internal/billing"
	"weave-os/router/internal/postgres"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestRouterServiceSettlementRollbackRecoveryAndReplay(t *testing.T) {
	ctx := context.Background()
	tx, err := testPool(t).Begin(ctx)
	require.NoError(t, err)
	defer func() { require.NoError(t, tx.Rollback(ctx)) }()
	repo := postgres.NewBillingRepo(tx)
	org := uuid.NewString()
	served := time.Date(2026, 5, 1, 0, 0, 1, 0, time.UTC)
	admission := served.Add(-2 * time.Second)
	debit := billing.DebitParams{
		OrganizationID: org, EntryType: billing.EntryTypeInference, IdempotencyKey: "turn",
		RouterRequestID: "turn", ServedAt: served, Settlement: &billing.ServiceSettlement{
			AdmittedAt: admission, Facts: billing.ServiceFacts{RequestID: "turn", CacheReadTokens: 900, LegacyFeeEnabled: true, ExclusionReason: "legacy_fee"},
		},
	}
	// The application migration is unavailable. Roll back even a zero-dollar ledger row.
	_, err = repo.DebitInference(ctx, debit)
	require.Error(t, err)
	var count int
	require.NoError(t, tx.QueryRow(ctx, "SELECT count(*) FROM router.organization_credit_ledger WHERE organization_id=$1", org).Scan(&count))
	require.Zero(t, count)

	ddl, err := os.ReadFile("../../db/fixtures/router_service_settlements.sql")
	require.NoError(t, err)
	_, err = tx.Exec(ctx, string(ddl))
	require.NoError(t, err)
	_, err = tx.Exec(ctx, "UPDATE router.pending_inference_debits SET retry_at=now()-interval '1 day' WHERE organization_id=$1", org)
	require.NoError(t, err)
	recovered, err := billing.NewService(repo).RecoverDebit(ctx, repo)
	require.NoError(t, err)
	require.True(t, recovered)

	debit.Settlement.Facts.CacheReadTokens = 1
	_, err = repo.DebitInference(ctx, debit)
	require.ErrorIs(t, err, billing.ErrDebitReplayed)
	var admittedAt, settledAt time.Time
	var raw []byte
	require.NoError(t, tx.QueryRow(ctx, "SELECT admitted_at, settled_at, facts FROM public.router_service_settlements WHERE organization_id=$1 AND action_id=$2", org, debit.IdempotencyKey).Scan(&admittedAt, &settledAt, &raw))
	require.True(t, admission.Equal(admittedAt))
	require.True(t, served.Equal(settledAt))
	var facts map[string]any
	require.NoError(t, json.Unmarshal(raw, &facts))
	require.InDelta(t, 900, facts["cache_read_tokens"], 0)
	require.Equal(t, true, facts["legacy_fee_enabled"])
	require.Equal(t, "legacy_fee", facts["exclusion_reason"])
	require.NoError(t, tx.QueryRow(ctx, "SELECT count(*) FROM router.pending_inference_debits WHERE organization_id=$1", org).Scan(&count))
	require.Zero(t, count)
}
