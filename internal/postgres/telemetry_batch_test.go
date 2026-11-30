package postgres

import (
	"context"
	"errors"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
	"log/slog"
	"sync"
	"testing"
	"testing/synctest"
	"time"
	"weave-os/router/internal/telemetry"
	"weave-os/router/internal/telemetry/turnrecord"
)

type telemetryBatchResult struct {
	batch *pgx.Batch
	index int
	ctx   context.Context
	exec  func(context.Context, string) error
}

func (r *telemetryBatchResult) Exec() (pgconn.CommandTag, error) {
	if r.index >= len(r.batch.QueuedQueries) {
		return pgconn.CommandTag{}, errors.New("no more results in batch")
	}
	query := r.batch.QueuedQueries[r.index]
	r.index++
	if r.exec != nil {
		return pgconn.CommandTag{}, r.exec(r.ctx, query.SQL)
	}
	return pgconn.CommandTag{}, nil
}

func (r *telemetryBatchResult) Query() (pgx.Rows, error) {
	return nil, errors.New("query is not supported by the telemetry batch probe")
}

func (r *telemetryBatchResult) QueryRow() pgx.Row { return nil }

func (r *telemetryBatchResult) Close() error { return nil }

type batchProbe struct {
	calls     []int
	exec      func(context.Context, string) error
	commitErr error
	commits   int
	rollbacks int
}

func (p *batchProbe) Begin(context.Context) (batchTx, error) { return &probeTx{p: p}, nil }

type probeTx struct{ p *batchProbe }

func (t *probeTx) SendBatch(ctx context.Context, b *pgx.Batch) pgx.BatchResults {
	t.p.calls = append(t.p.calls, b.Len())
	return &telemetryBatchResult{batch: b, ctx: ctx, exec: t.p.exec}
}

func (t *probeTx) Commit(context.Context) error {
	t.p.commits++
	return t.p.commitErr
}

func (t *probeTx) Rollback(context.Context) error {
	t.p.rollbacks++
	return nil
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
		p := &batchProbe{exec: func(ctx context.Context, _ string) error { <-ctx.Done(); return ctx.Err() }}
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
			p := &batchProbe{exec: func(_ context.Context, query string) error {
				if query == "invalid" {
					return tc.err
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
			p := &batchProbe{exec: func(context.Context, string) error { return failure }}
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

func TestTelemetryBatchInstallationShare(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		started := make(chan struct{})
		var once sync.Once
		p := &batchProbe{exec: func(ctx context.Context, _ string) error {
			once.Do(func() { close(started) })
			<-ctx.Done()
			return ctx.Err()
		}}
		repo := NewTelemetryRepo(nil)
		b := repo.StartBatchedWrites(p, slog.Default())
		first := batchInsert{b: b, installationID: "installation-a"}
		for range 50 {
			_, err := first.Exec(t.Context(), "attempt")
			require.NoError(t, err)
		}
		<-started
		for range installationQueueShare {
			_, err := first.Exec(t.Context(), "attempt")
			require.NoError(t, err)
		}
		_, err := first.Exec(t.Context(), "attempt")
		require.Error(t, err)
		second := batchInsert{b: b, installationID: "installation-b"}
		_, err = second.Exec(t.Context(), "attempt")
		require.NoError(t, err)
		ctx, cancel := context.WithTimeout(t.Context(), time.Millisecond)
		defer cancel()
		require.ErrorIs(t, b.Close(ctx), context.DeadlineExceeded)
		require.NoError(t, b.Close(t.Context()))
	})
}

func TestTelemetryBatchBisectsAroundBadRow(t *testing.T) {
	p := &batchProbe{exec: func(_ context.Context, query string) error {
		if query == "invalid" {
			return &pgconn.PgError{Code: "23514"}
		}
		return nil
	}}
	repo := NewTelemetryRepo(nil)
	b := repo.StartBatchedWrites(p, slog.Default())
	first := make(chan error, 1)
	bad := make(chan error, 1)
	second := make(chan error, 1)
	require.NoError(t, b.submit(&telemetryWrite{query: "valid", result: first}))
	require.NoError(t, b.submit(&telemetryWrite{query: "invalid", result: bad}))
	require.NoError(t, b.submit(&telemetryWrite{query: "valid", result: second}))
	require.NoError(t, b.Close(t.Context()))
	require.NoError(t, <-first)
	require.Error(t, <-bad)
	require.NoError(t, <-second)
	require.Equal(t, []int{3, 1, 2, 1, 1}, p.calls)
	require.Equal(t, 3, p.rollbacks)
	require.Equal(t, 2, p.commits)
}

func TestTelemetryBatchKeepsHealthyRowsAroundManyBadRows(t *testing.T) {
	p := &batchProbe{exec: func(_ context.Context, query string) error {
		if query == "invalid" {
			return &pgconn.PgError{Code: "22021"}
		}
		return nil
	}}
	repo := NewTelemetryRepo(nil)
	b := repo.StartBatchedWrites(p, slog.Default())
	results := make([]chan error, 5)
	for i := range results {
		results[i] = make(chan error, 1)
		query := "valid"
		if i%2 == 0 {
			query = "invalid"
		}
		require.NoError(t, b.submit(&telemetryWrite{query: query, result: results[i]}))
	}
	require.NoError(t, b.Close(t.Context()))
	for i, result := range results {
		if i%2 == 0 {
			require.Error(t, <-result)
		} else {
			require.NoError(t, <-result)
		}
	}
	require.Equal(t, []int{5, 2, 1, 1, 3, 1, 2, 1, 1}, p.calls)
}

func TestTelemetryBatchStopsBisectingAtBudget(t *testing.T) {
	p := &batchProbe{exec: func(_ context.Context, query string) error {
		if query == "invalid" {
			return &pgconn.PgError{Code: "23514"}
		}
		return nil
	}}
	repo := NewTelemetryRepo(nil)
	b := repo.StartBatchedWrites(p, slog.Default())
	results := make([]chan error, 50)
	for i := range results {
		results[i] = make(chan error, 1)
		require.NoError(t, b.submit(&telemetryWrite{query: "invalid", result: results[i]}))
	}
	require.NoError(t, b.Close(t.Context()))
	for _, result := range results {
		require.Error(t, <-result)
	}
	require.Len(t, p.calls, isolationBudget(len(results)))
	require.Equal(t, 0, p.commits)
	require.EqualValues(t, 50, b.failed.Load())
}
