package postgres

import (
	"context"
	"errors"
	"log/slog"
	"math/bits"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	"weave-os/router/internal/inference"
	"weave-os/router/internal/postgres/dbbudget"
	"weave-os/router/internal/sqlc"
)

const (
	telemetryQueueSize        = 128
	reservedRequestSlots      = 32
	installationQueueShare    = telemetryQueueSize / 2
	telemetryIsolationRetries = 3
)

type TelemetryRepo struct {
	tx                 sqlc.DBTX
	requests, attempts *sqlc.Queries
	batch              *TelemetryBatcher
}

func NewTelemetryRepo(tx sqlc.DBTX) *TelemetryRepo {
	q := dbbudget.Queries(tx)
	return &TelemetryRepo{tx: tx, requests: q, attempts: q}
}

type batchTx interface {
	SendBatch(context.Context, *pgx.Batch) pgx.BatchResults
	Commit(context.Context) error
	Rollback(context.Context) error
}

type batchSender interface {
	Begin(context.Context) (batchTx, error)
}

type poolBatchSender struct {
	pool *pgxpool.Pool
}

func NewBatchSender(pool *pgxpool.Pool) batchSender {
	return poolBatchSender{pool: pool}
}

func (s poolBatchSender) Begin(ctx context.Context) (batchTx, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return tx, nil
}

type telemetryWrite struct {
	query          string
	args           []any
	result         chan error
	installationID string
	operationID    string
	attemptIndex   int
}
type TelemetryBatcher struct {
	sender   batchSender
	logger   *slog.Logger
	queue    chan *telemetryWrite
	mu       sync.RWMutex
	closed   bool
	counts   map[string]int
	done     chan struct{}
	ctx      context.Context
	cancel   context.CancelFunc
	failed   atomic.Uint64
	rejected atomic.Uint64
}

func (r *TelemetryRepo) StartBatchedWrites(pool batchSender, logger *slog.Logger) *TelemetryBatcher {
	ctx, cancel := context.WithCancel(context.Background())
	b := &TelemetryBatcher{sender: pool, logger: logger, queue: make(chan *telemetryWrite, telemetryQueueSize), counts: make(map[string]int), done: make(chan struct{}), ctx: ctx, cancel: cancel}
	r.batch = b
	go b.run()
	return b
}

type batchInsert struct {
	sqlc.DBTX
	b              *TelemetryBatcher
	wait           bool
	installationID string
	operationID    string
	attemptIndex   int
}

func (q batchInsert) Exec(ctx context.Context, query string, args ...any) (pgconn.CommandTag, error) {
	var tag pgconn.CommandTag
	if err := ctx.Err(); err != nil {
		return tag, err
	}
	w := &telemetryWrite{query: query, args: args, installationID: q.installationID, operationID: q.operationID, attemptIndex: q.attemptIndex}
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
		return tag, ctx.Err()
	}
}

func (b *TelemetryBatcher) submit(w *telemetryWrite) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		b.rejected.Add(1)
		return errors.New("telemetry batcher closed")
	}
	if w.result == nil && len(b.queue) >= cap(b.queue)-reservedRequestSlots {
		b.rejected.Add(1)
		return errors.New("telemetry attempt queue full")
	}
	if w.installationID != "" && b.counts[w.installationID] >= installationQueueShare {
		b.rejected.Add(1)
		return errors.New("telemetry installation queue share exhausted")
	}
	select {
	case b.queue <- w:
		if w.installationID != "" {
			b.counts[w.installationID]++
		}
		return nil
	default:
		b.rejected.Add(1)
		return errors.New("telemetry queue full")
	}
}

func (b *TelemetryBatcher) dequeued(w *telemetryWrite) {
	if w.installationID == "" {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if n := b.counts[w.installationID]; n > 1 {
		b.counts[w.installationID] = n - 1
	} else {
		delete(b.counts, w.installationID)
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
			b.dequeued(w)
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
	ctx, cancel := context.WithTimeout(b.ctx, 1500*time.Millisecond)
	defer cancel()
	b.persist(ctx, rows)
}

func (b *TelemetryBatcher) persist(ctx context.Context, active []*telemetryWrite) {
	budget := isolationBudget(len(active))
	logged := false
	b.persistSegment(ctx, active, &budget, &logged)
}

func isolationBudget(rows int) int {
	if rows < 2 {
		return 1
	}
	return 4*bits.Len(uint(rows-1)) + 4
}

func (b *TelemetryBatcher) persistSegment(ctx context.Context, segment []*telemetryWrite, budget *int, logged *bool) {
	if len(segment) == 0 {
		return
	}
	*budget--
	executed, err := b.send(ctx, segment)
	if err == nil {
		for _, w := range segment {
			b.settle(w, nil)
		}
		return
	}
	b.logFailure(segment, executed, err, logged)
	if executed < 0 || executed == len(segment) || len(segment) == 1 || *budget < 2 {
		for _, w := range segment {
			b.settle(w, err)
		}
		return
	}
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || (!strings.HasPrefix(pgErr.Code, "22") && !strings.HasPrefix(pgErr.Code, "23")) {
		for _, w := range segment {
			b.settle(w, err)
		}
		return
	}
	middle := len(segment) / 2
	b.persistSegment(ctx, segment[:middle], budget, logged)
	if *budget <= 0 {
		for _, w := range segment[middle:] {
			b.settle(w, err)
		}
		return
	}
	b.persistSegment(ctx, segment[middle:], budget, logged)
}

func (b *TelemetryBatcher) send(ctx context.Context, active []*telemetryWrite) (int, error) {
	if err := ctx.Err(); err != nil {
		return -1, err
	}
	tx, err := b.sender.Begin(ctx)
	if err != nil {
		return -1, err
	}
	batch := new(pgx.Batch)
	for _, w := range active {
		batch.Queue(w.query, w.args...)
	}
	batchCtx, span := otel.Tracer(tracerName).Start(ctx, "postgres.telemetry.batch", trace.WithSpanKind(trace.SpanKindClient), trace.WithAttributes(attribute.Int("db.operation.batch.size", batch.Len()), attribute.String("db.system.name", "postgresql")))
	results := tx.SendBatch(batchCtx, batch)
	executed := 0
	var execErr error
	for range active {
		if _, execErr = results.Exec(); execErr != nil {
			break
		}
		executed++
	}
	closeErr := results.Close()
	if execErr != nil || closeErr != nil {
		_ = tx.Rollback(ctx)
		err := execErr
		if err == nil {
			err = closeErr
		}
		span.SetStatus(codes.Error, "telemetry batch failed")
		span.End()
		return executed, err
	}
	if err := tx.Commit(ctx); err != nil {
		span.SetStatus(codes.Error, "telemetry batch commit failed")
		span.End()
		return executed, err
	}
	span.End()
	return executed, nil
}

func (b *TelemetryBatcher) logFailure(active []*telemetryWrite, executed int, err error, logged *bool) {
	code := ""
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		code = pgErr.Code
	}
	if !*logged {
		*logged = true
		b.logger.Warn("Telemetry batch failed", "rows", len(active), "executed", executed, "queue_depth", len(b.queue), "sqlstate", code, "err", err)
		return
	}
	b.logger.Debug("Telemetry batch failed", "rows", len(active), "executed", executed, "queue_depth", len(b.queue), "sqlstate", code, "err", err)
}

func (b *TelemetryBatcher) settle(w *telemetryWrite, err error) {
	if err != nil {
		b.failed.Add(1)
		if w.result == nil {
			b.logger.Warn("Inference attempt persist failed", "operation_id", w.operationID, "attempt_index", w.attemptIndex, "err", err)
		}
	}
	if w.result != nil {
		w.result <- err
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

func (r *TelemetryRepo) requestQueries(installationID string) *sqlc.Queries {
	if r.batch == nil {
		return r.requests
	}
	return sqlc.New(batchInsert{DBTX: r.tx, b: r.batch, wait: true, installationID: installationID})
}

func (r *TelemetryRepo) attemptQueries(installationID string, event inference.AttemptEvent) *sqlc.Queries {
	if r.batch == nil {
		return r.attempts
	}
	return sqlc.New(batchInsert{DBTX: r.tx, b: r.batch, installationID: installationID, operationID: event.OperationID, attemptIndex: event.AttemptIndex})
}
