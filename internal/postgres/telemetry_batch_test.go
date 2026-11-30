package postgres

import (
	"context"
	"errors"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
	"log/slog"
	"testing"
	"testing/synctest"
	"time"
	"weave-os/router/internal/telemetry"
	"weave-os/router/internal/telemetry/turnrecord"
)

type telemetryBatchResult struct {
	pgx.BatchResults
	err error
}

func (r telemetryBatchResult) Close() error { return r.err }

type batchProbe struct {
	calls []int
	send  func(context.Context, *pgx.Batch) error
}

func (p *batchProbe) SendBatch(ctx context.Context, b *pgx.Batch) pgx.BatchResults {
	p.calls = append(p.calls, b.Len())
	var err error
	if p.send != nil {
		err = p.send(ctx, b)
	}
	return telemetryBatchResult{err: err}
}

func TestTelemetryBatchThresholdTimerAndDrain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := new(batchProbe)
		repo := NewTelemetryRepo(nil)
		b := repo.StartBatchedWrites(p, slog.Default())
		const id = "00000000-0000-0000-0000-000000000001"
		attempt := func() error {
			return repo.InsertInferenceAttempt(t.Context(), telemetry.InsertInferenceAttemptParams{InstallationID: id})
		}
		result := make(chan error, 1)
		go func() {
			result <- repo.InsertRequestTelemetry(t.Context(), turnrecord.InsertTelemetryParams{InstallationID: id})
		}()
		synctest.Wait()
		for range 49 {
			require.NoError(t, attempt())
		}
		require.NoError(t, <-result)
		require.Equal(t, []int{50}, p.calls)
		require.NoError(t, attempt())
		synctest.Wait()
		require.Len(t, p.calls, 1)
		time.Sleep(201 * time.Millisecond)
		synctest.Wait()
		require.Equal(t, []int{50, 1}, p.calls)
		require.NoError(t, attempt())
		require.NoError(t, b.Close(t.Context()))
		require.Equal(t, []int{50, 1, 1}, p.calls)
		require.Error(t, attempt())
	})
}

func TestTelemetryBatchFullAndDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &batchProbe{send: func(ctx context.Context, _ *pgx.Batch) error { <-ctx.Done(); return ctx.Err() }}
		repo := NewTelemetryRepo(nil)
		b := repo.StartBatchedWrites(p, slog.Default())
		q := batchInsert{b: b}
		for range 50 {
			_, err := q.Exec(t.Context(), "attempt")
			require.NoError(t, err)
		}
		synctest.Wait()
		for range 96 {
			_, err := q.Exec(t.Context(), "attempt")
			require.NoError(t, err)
		}
		_, err := q.Exec(t.Context(), "overflow")
		require.Error(t, err)
		for range 32 {
			require.NoError(t, b.submit(&telemetryWrite{query: "request", result: make(chan error, 1)}))
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Millisecond)
		defer cancel()
		require.ErrorIs(t, b.Close(ctx), context.DeadlineExceeded)
		require.NoError(t, b.Close(t.Context()))
		require.Equal(t, []int{50}, p.calls)
		require.EqualValues(t, 178, b.failed.Load())
	})
}

func TestTelemetryBatchFailurePolicy(t *testing.T) {
	for _, tc := range []struct {
		name  string
		err   error
		calls []int
	}{{"constraint", &pgconn.PgError{Code: "23514"}, []int{2, 1, 1}}, {"ambiguous", errors.New("lost connection"), []int{2}}} {
		t.Run(tc.name, func(t *testing.T) {
			p := &batchProbe{send: func(_ context.Context, b *pgx.Batch) error {
				for _, q := range b.QueuedQueries {
					if q.SQL == "invalid" {
						return tc.err
					}
				}
				return nil
			}}
			repo := NewTelemetryRepo(nil)
			b := repo.StartBatchedWrites(p, slog.Default())
			r := make(chan error, 1)
			require.NoError(t, b.submit(&telemetryWrite{query: "invalid", result: r}))
			require.NoError(t, b.submit(&telemetryWrite{query: "valid"}))
			require.NoError(t, b.Close(t.Context()))
			require.ErrorIs(t, <-r, tc.err)
			require.Equal(t, tc.calls, p.calls)
		})
	}
}

func TestRequestTelemetryWaitResult(t *testing.T) {
	for _, cancelled := range []bool{true, false} {
		synctest.Test(t, func(t *testing.T) {
			failure := errors.New("batch unavailable")
			p := &batchProbe{send: func(context.Context, *pgx.Batch) error { return failure }}
			repo := NewTelemetryRepo(nil)
			b := repo.StartBatchedWrites(p, slog.Default())
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			result := make(chan error, 1)
			go func() {
				result <- repo.InsertRequestTelemetry(ctx, turnrecord.InsertTelemetryParams{InstallationID: "00000000-0000-0000-0000-000000000001"})
			}()
			synctest.Wait()
			if cancelled {
				cancel()
				require.ErrorIs(t, <-result, context.Canceled)
			}
			require.NoError(t, b.Close(t.Context()))
			if !cancelled {
				require.ErrorIs(t, <-result, failure)
			}
			require.Equal(t, []int{1}, p.calls)
		})
	}
}
