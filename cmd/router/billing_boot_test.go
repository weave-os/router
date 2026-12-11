package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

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

func billingBootTestPolicy(attempts int, sleeps *[]time.Duration) billingBootPolicy {
	return billingBootPolicy{
		Attempts:       attempts,
		CheckTimeout:   time.Second,
		InitialBackoff: time.Second,
		MaxBackoff:     2 * time.Second,
		Sleep: func(d time.Duration) {
			if sleeps != nil {
				*sleeps = append(*sleeps, d)
			}
		},
	}
}

func testBillingLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func TestResolveManagedBillingRetriesTransientTableError(t *testing.T) {
	repo := &fakeBillingSchema{
		tables: []billingSchemaResult{{err: errors.New("connection reset")}, {ok: true}},
		ready:  []billingSchemaResult{{ok: true}},
	}
	var sleeps []time.Duration

	plan, err := resolveManagedBilling(context.Background(), repo, testBillingLogger(), billingBootTestPolicy(3, &sleeps))

	require.NoError(t, err)
	require.True(t, plan.Enabled)
	require.Equal(t, 2, repo.tableCalls, "the transient error is retried")
	require.Equal(t, []time.Duration{time.Second}, sleeps)
}

func TestResolveManagedBillingRetriesTransientIndexError(t *testing.T) {
	repo := &fakeBillingSchema{
		tables: []billingSchemaResult{{ok: true}, {ok: true}},
		ready:  []billingSchemaResult{{err: errors.New("timeout")}, {ok: true}},
	}
	var sleeps []time.Duration

	plan, err := resolveManagedBilling(context.Background(), repo, testBillingLogger(), billingBootTestPolicy(3, &sleeps))

	require.NoError(t, err)
	require.True(t, plan.Enabled)
	require.Equal(t, 2, repo.tableCalls)
	require.Equal(t, 2, repo.readyCalls)
	require.Equal(t, []time.Duration{time.Second}, sleeps)
}

func TestResolveManagedBillingMissingTablesFallsBackToBYOK(t *testing.T) {
	repo := &fakeBillingSchema{
		tables: []billingSchemaResult{{ok: false}},
	}

	plan, err := resolveManagedBilling(context.Background(), repo, testBillingLogger(), billingBootTestPolicy(3, nil))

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
	var sleeps []time.Duration

	_, err := resolveManagedBilling(context.Background(), repo, testBillingLogger(), billingBootTestPolicy(3, &sleeps))

	require.ErrorContains(t, err, "0176_billing-debit-idempotency")
	require.Equal(t, 1, repo.readyCalls, "a missing migration is not a transient error")
	require.Empty(t, sleeps)
}

func TestResolveManagedBillingGivesUpAfterAttempts(t *testing.T) {
	repo := &fakeBillingSchema{
		tables: []billingSchemaResult{
			{err: errors.New("dial tcp: connection refused")},
			{err: errors.New("dial tcp: connection refused")},
			{err: errors.New("dial tcp: connection refused")},
		},
	}
	var sleeps []time.Duration

	_, err := resolveManagedBilling(context.Background(), repo, testBillingLogger(), billingBootTestPolicy(3, &sleeps))

	require.ErrorContains(t, err, "after 3 attempts")
	require.ErrorContains(t, err, "connection refused")
	require.Equal(t, 3, repo.tableCalls)
	require.Equal(t, []time.Duration{time.Second, 2 * time.Second}, sleeps, "backoff grows but stays capped")
}
