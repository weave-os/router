package middleware

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"weave-os/router/internal/observability"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric"
	"golang.org/x/sync/semaphore"
)

const (
	orgSpendDecisionWriteTimeout = 5 * time.Second
	orgSpendDecisionMaxInFlight  = 64
)

const orgSpendDecisionDroppedMetric = "router.org_spend_decisions.dropped"

type orgSpendDecisionWriter struct {
	inFlight *semaphore.Weighted
	once     sync.Once
	dropped  metric.Int64Counter
	drops    atomic.Int64
}

func newOrgSpendDecisionWriter(maxInFlight int64) *orgSpendDecisionWriter {
	return &orgSpendDecisionWriter{inFlight: semaphore.NewWeighted(maxInFlight)}
}

func (w *orgSpendDecisionWriter) init() {
	w.once.Do(func() {
		w.dropped, _ = otel.Meter(middlewareTracerName).Int64Counter(
			orgSpendDecisionDroppedMetric,
			metric.WithDescription("Org spend decisions dropped because the analytics writer was saturated."),
		)
	})
}

func (w *orgSpendDecisionWriter) Submit(ctx context.Context, log *slog.Logger, write func(context.Context)) {
	w.init()
	if !w.inFlight.TryAcquire(1) {
		w.drops.Add(1)
		w.dropped.Add(ctx, 1)
		return
	}
	observability.SafeGoContext(ctx, log, orgSpendDecisionWriteTimeout, "recordOrgSpendDecision", func(ctx context.Context) {
		defer w.inFlight.Release(1)
		write(ctx)
	})
}

func (w *orgSpendDecisionWriter) Dropped() int64 {
	return w.drops.Load()
}

var orgSpendDecisionWrites = newOrgSpendDecisionWriter(orgSpendDecisionMaxInFlight)
