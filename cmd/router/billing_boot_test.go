package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"

	"github.com/cenkalti/backoff/v5"
	"github.com/stretchr/testify/require"
)

type billingSchemaResult struct {
	ok  bool
	err error
}

type fakeBillingSchema struct {
	tables     []billingSchemaResult
	ready      []billingSchemaResult
	tableCalls int
	readyCalls int
}

func (f *fakeBillingSchema) BillingTablesExist(context.Context) (bool, error) {
	if f.tableCalls >= len(f.tables) {
		return false, errors.New("unexpected extra BillingTablesExist call")
	}
	result := f.tables[f.tableCalls]
	f.tableCalls++
	return result.ok, result.err
}

func (f *fakeBillingSchema) BillingIdempotencySchemaExists(context.Context) (bool, error) {
	if f.readyCalls >= len(f.ready) {
		return false, errors.New("unexpected extra BillingIdempotencySchemaExists call")
	}
	result := f.ready[f.readyCalls]
	f.readyCalls++
	return result.ok, result.err
}

func testBillingLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func TestResolveManagedBillingRetriesTransientTableError(t *testing.T) {
	repo := &fakeBillingSchema{
		tables: []billingSchemaResult{{err: errors.New("connection reset")}, {ok: true}},
		ready:  []billingSchemaResult{{ok: true}},
	}

	plan, err := resolveManagedBilling(context.Background(), repo, testBillingLogger(), &backoff.ZeroBackOff{})

	require.NoError(t, err)
	require.True(t, plan.Enabled)
	require.Equal(t, 2, repo.tableCalls, "the transient error is retried")
}

func TestResolveManagedBillingRetriesTransientIndexError(t *testing.T) {
	repo := &fakeBillingSchema{
		tables: []billingSchemaResult{{ok: true}, {ok: true}},
		ready:  []billingSchemaResult{{err: errors.New("timeout")}, {ok: true}},
	}

	plan, err := resolveManagedBilling(context.Background(), repo, testBillingLogger(), &backoff.ZeroBackOff{})

	require.NoError(t, err)
	require.True(t, plan.Enabled)
	require.Equal(t, 2, repo.tableCalls)
	require.Equal(t, 2, repo.readyCalls)
}

func TestResolveManagedBillingMissingTablesFallsBackToBYOK(t *testing.T) {
	repo := &fakeBillingSchema{
		tables: []billingSchemaResult{{ok: false}},
	}

	plan, err := resolveManagedBilling(context.Background(), repo, testBillingLogger(), &backoff.ZeroBackOff{})

	require.NoError(t, err)
	require.True(t, plan.BYOKOnly)
	require.False(t, plan.Enabled)
	require.Equal(t, 1, repo.tableCalls)
	require.Zero(t, repo.readyCalls, "the index check only runs once the tables exist")
}

func TestResolveManagedBillingMissingMigrationIsPermanent(t *testing.T) {
	repo := &fakeBillingSchema{
		tables: []billingSchemaResult{{ok: true}},
		ready:  []billingSchemaResult{{ok: false}},
	}

	_, err := resolveManagedBilling(context.Background(), repo, testBillingLogger(), &backoff.ZeroBackOff{})

	require.ErrorContains(t, err, "0182_billing-debit-idempotency")
	require.Equal(t, 1, repo.readyCalls, "a missing migration is not a transient error")
}

func TestResolveManagedBillingGivesUpAfterAttempts(t *testing.T) {
	repo := &fakeBillingSchema{
		tables: []billingSchemaResult{
			{err: errors.New("dial tcp: connection refused")},
			{err: errors.New("dial tcp: connection refused")},
			{err: errors.New("dial tcp: connection refused")},
			{err: errors.New("dial tcp: connection refused")},
			{err: errors.New("dial tcp: connection refused")},
		},
	}

	_, err := resolveManagedBilling(context.Background(), repo, testBillingLogger(), &backoff.ZeroBackOff{})

	require.ErrorContains(t, err, "connection refused")
	require.Equal(t, 5, repo.tableCalls)
}
