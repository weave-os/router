package dispatch

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"weave-os/router/internal/inference"
)

const DefaultAttemptSinkQueueSize = 1024

const workerUnwindBudget = 2 * time.Second

type queuedAttempt struct {
	ctx   context.Context
	event inference.AttemptEvent
}

type AsyncAttemptSink struct {
	inner        AttemptSink
	logger       *slog.Logger
	queue        chan queuedAttempt
	dropped      atomic.Int64
	closed       atomic.Bool
	closeMu      sync.RWMutex
	drained      chan struct{}
	workerCtx    context.Context
	workerCancel context.CancelFunc
}

func NewAsyncAttemptSink(inner AttemptSink, logger *slog.Logger, queueSize int) *AsyncAttemptSink {
	if inner == nil {
		return nil
	}
	if queueSize <= 0 {
		queueSize = DefaultAttemptSinkQueueSize
	}
	workerCtx, workerCancel := context.WithCancel(context.Background())
	sink := &AsyncAttemptSink{
		inner:        inner,
		logger:       logger,
		queue:        make(chan queuedAttempt, queueSize),
		drained:      make(chan struct{}),
		workerCtx:    workerCtx,
		workerCancel: workerCancel,
	}
	go sink.persist()
	return sink
}

func (s *AsyncAttemptSink) RecordAttempt(ctx context.Context, event inference.AttemptEvent) {
	if s == nil {
		return
	}
	s.closeMu.RLock()
	defer s.closeMu.RUnlock()
	if s.closed.Load() {
		s.dropped.Add(1)
		return
	}
	select {
	case s.queue <- queuedAttempt{ctx: context.WithoutCancel(ctx), event: event}:
	default:
		s.dropped.Add(1)
	}
}

func (s *AsyncAttemptSink) Dropped() int64 {
	if s == nil {
		return 0
	}
	return s.dropped.Load()
}

func (s *AsyncAttemptSink) Shutdown(ctx context.Context) error {
	if s == nil {
		return nil
	}
	s.closeMu.Lock()
	first := !s.closed.Swap(true)
	if first {
		close(s.queue)
	}
	s.closeMu.Unlock()

	var err error
	select {
	case <-s.drained:
	case <-ctx.Done():
		s.workerCancel()
		err = ctx.Err()
	}
	if err != nil {
		select {
		case <-s.drained:
		case <-time.After(workerUnwindBudget):
		}
	}
	if dropped := s.dropped.Load(); dropped > 0 && s.logger != nil {
		s.logger.Warn("Dropped inference attempt events", "count", dropped)
	}
	return err
}

func (s *AsyncAttemptSink) persist() {
	defer close(s.drained)
	for attempt := range s.queue {
		if s.workerCtx.Err() != nil {
			s.dropped.Add(1)
			continue
		}
		attemptCtx, cancel := context.WithCancel(attempt.ctx)
		stop := context.AfterFunc(s.workerCtx, cancel)
		s.inner.RecordAttempt(attemptCtx, attempt.event)
		stop()
		cancel()
	}
}
