package postgres

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"weave-os/router/internal/postgres/dbbudget"
	"weave-os/router/internal/sqlc"
)

type TelemetryRepo struct {
	tx                 sqlc.DBTX
	requests, attempts *sqlc.Queries
}

func NewTelemetryRepo(tx sqlc.DBTX) *TelemetryRepo {
	q := dbbudget.Queries(tx)
	return &TelemetryRepo{tx: tx, requests: q, attempts: q}
}

type batchSender interface {
	SendBatch(context.Context, *pgx.Batch) pgx.BatchResults
}

type telemetryWrite struct {
	query   string
	args    []any
	result  chan error
	claimed atomic.Bool
}
type TelemetryBatcher struct {
	sender   batchSender
	logger   *slog.Logger
	queue    chan *telemetryWrite
	mu       sync.RWMutex
	closed   bool
	done     chan struct{}
	ctx      context.Context
	cancel   context.CancelFunc
	failed   atomic.Uint64
	rejected atomic.Uint64
}

func (r *TelemetryRepo) StartBatchedWrites(pool batchSender, logger *slog.Logger) *TelemetryBatcher {
	ctx, cancel := context.WithCancel(context.Background())
	b := &TelemetryBatcher{sender: pool, logger: logger, queue: make(chan *telemetryWrite, 128), done: make(chan struct{}), ctx: ctx, cancel: cancel}
	r.requests = sqlc.New(batchInsert{r.tx, b, true})
	r.attempts = sqlc.New(batchInsert{r.tx, b, false})
	go b.run()
	return b
}

type batchInsert struct {
	sqlc.DBTX
	b    *TelemetryBatcher
	wait bool
}

func (q batchInsert) Exec(ctx context.Context, query string, args ...any) (pgconn.CommandTag, error) {
	var tag pgconn.CommandTag
	if err := ctx.Err(); err != nil {
		return tag, err
	}
	w := &telemetryWrite{query: query, args: args}
	if q.wait {
		w.result = make(chan error, 1)
	}
	if err := q.b.submit(w); err != nil {
		return tag, err
	}
	if !q.wait {
		return tag, nil
	}
	select {
	case err := <-w.result:
		return tag, err
	case <-ctx.Done():
		if w.claimed.CompareAndSwap(false, true) {
			q.b.rejected.Add(1)
			return tag, ctx.Err()
		}
		return tag, <-w.result
	}
}

func (b *TelemetryBatcher) submit(w *telemetryWrite) error {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if b.closed {
		b.rejected.Add(1)
		return errors.New("telemetry batcher closed")
	}
	select {
	case b.queue <- w:
		return nil
	default:
		b.rejected.Add(1)
		return errors.New("telemetry queue full")
	}
}

func (b *TelemetryBatcher) run() {
	defer close(b.done)
	defer b.cancel()
	timer := time.NewTicker(200 * time.Millisecond)
	defer timer.Stop()
	rows := make([]*telemetryWrite, 0, 50)
	flush := func() {
		if len(rows) == 0 {
			return
		}
		b.flush(rows)
		clear(rows)
		rows = rows[:0]
	}
	for {
		select {
		case w, ok := <-b.queue:
			if !ok {
				flush()
				return
			}
			rows = append(rows, w)
			if len(rows) == cap(rows) {
				flush()
			}
		case <-timer.C:
			flush()
		}
	}
}

func (b *TelemetryBatcher) flush(rows []*telemetryWrite) {
	active := rows[:0]
	for _, w := range rows {
		if w.result != nil && !w.claimed.CompareAndSwap(false, true) {
			continue
		}
		active = append(active, w)
	}
	if len(active) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(b.ctx, 1500*time.Millisecond)
	defer cancel()
	b.persist(ctx, active)
}

func (b *TelemetryBatcher) persist(ctx context.Context, active []*telemetryWrite) {
	err := ctx.Err()
	if err == nil {
		batch := new(pgx.Batch)
		for _, w := range active {
			batch.Queue(w.query, w.args...)
		}
		err = b.sender.SendBatch(ctx, batch).Close()
	}
	var pgErr *pgconn.PgError
	if len(active) > 1 && errors.As(err, &pgErr) && (strings.HasPrefix(pgErr.Code, "22") || strings.HasPrefix(pgErr.Code, "23")) {
		half := len(active) / 2
		b.persist(ctx, active[:half])
		b.persist(ctx, active[half:])
		return
	}
	if err != nil {
		failed := b.failed.Add(uint64(len(active)))
		code := ""
		if pgErr != nil {
			code = pgErr.Code
		}
		b.logger.Warn("Telemetry batch failed", "rows", len(active), "total_failed", failed, "queue_depth", len(b.queue), "sqlstate", code)
	} else {
		b.logger.Debug("Telemetry batch persisted", "rows", len(active), "queue_depth", len(b.queue), "total_rejected", b.rejected.Load())
	}
	for _, w := range active {
		if w.result != nil {
			w.result <- err
		}
	}
}

func (b *TelemetryBatcher) Close(ctx context.Context) error {
	b.mu.Lock()
	if !b.closed {
		b.closed = true
		close(b.queue)
	}
	b.mu.Unlock()
	select {
	case <-ctx.Done():
		b.cancel()
		return ctx.Err()
	case <-b.done:
		b.logger.Info("Telemetry queue drained", "failed", b.failed.Load(), "rejected", b.rejected.Load())
		return nil
	}
}
