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
	batch    *pgx.Batch
	index    int
	ctx      context.Context
	exec     func(context.Context, string) error
	closeErr error
	err      error
}

func (r *telemetryBatchResult) Exec() (pgconn.CommandTag, error) {
	if r.err != nil {
		return pgconn.CommandTag{}, r.err
	}
	if r.index >= len(r.batch.QueuedQueries) {
		return pgconn.CommandTag{}, errors.New("no more results in batch")
	}
	query := r.batch.QueuedQueries[r.index]
	r.index++
	if r.exec != nil {
		if err := r.exec(r.ctx, query.SQL); err != nil {
			r.err = err
			return pgconn.CommandTag{}, err
		}
	}
	return pgconn.CommandTag{}, nil
}

func (r *telemetryBatchResult) Query() (pgx.Rows, error) {
	return nil, errors.New("query is not supported by the telemetry batch probe")
}

func (r *telemetryBatchResult) QueryRow() pgx.Row { return nil }

func (r *telemetryBatchResult) Close() error {
	if r.err != nil {
		return r.err
	}
	return r.closeErr
}

type batchProbe struct {
	calls    []int
	execs    []string
	exec     func(context.Context, string) error
	closeErr error
}

func (p *batchProbe) SendBatch(ctx context.Context, b *pgx.Batch) pgx.BatchResults {
	p.calls = append(p.calls, b.Len())
	return &telemetryBatchResult{batch: b, ctx: ctx, exec: p.exec, closeErr: p.closeErr}
}

func (p *batchProbe) Exec(ctx context.Context, query string, _ ...any) (pgconn.CommandTag, error) {
	p.execs = append(p.execs, query)
	if p.exec != nil {
		if err := p.exec(ctx, query); err != nil {
			return pgconn.CommandTag{}, err
		}
	}
	return pgconn.CommandTag{}, nil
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
		execs []string
	}{{"constraint", &pgconn.PgError{Code: "23514"}, []int{2}, []string{"invalid", "valid"}}, {"ambiguous", errors.New("lost connection"), []int{2}, nil}} {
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
			require.Equal(t, tc.execs, p.execs)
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

func TestTelemetryBatchRetriesEachRowAfterBadBatch(t *testing.T) {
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
	require.Equal(t, []int{3}, p.calls)
	require.Equal(t, []string{"valid", "invalid", "valid"}, p.execs)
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
	require.Equal(t, []int{5}, p.calls)
	require.Equal(t, []string{"invalid", "valid", "invalid", "valid", "invalid"}, p.execs)
}

func TestTelemetryBatchTestsEveryBadRow(t *testing.T) {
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
	require.Equal(t, []int{50}, p.calls)
	require.Len(t, p.execs, len(results))
	require.EqualValues(t, len(results), b.failed.Load())
}

func TestTelemetryBatchCloseFailureSettlesAll(t *testing.T) {
	p := &batchProbe{closeErr: errors.New("lost connection")}
	repo := NewTelemetryRepo(nil)
	b := repo.StartBatchedWrites(p, slog.Default())
	r := make(chan error, 1)
	require.NoError(t, b.submit(&telemetryWrite{query: "valid", result: r}))
	require.NoError(t, b.submit(&telemetryWrite{query: "valid"}))
	require.NoError(t, b.Close(t.Context()))
	require.ErrorIs(t, <-r, p.closeErr)
	require.Equal(t, []int{2}, p.calls)
}
