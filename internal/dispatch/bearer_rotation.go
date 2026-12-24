package dispatch

import (
	"context"

	"time"

	"weave-os/router/internal/credentials"
	"weave-os/router/internal/providers"
)

type targetRetry struct {
	executor *Executor
	cursor   credentials.BearerCursor
}

func (r targetRetry) prepare(ctx context.Context, transport Transport, attempt Attempt) (context.Context, error) {
	if transport.Prepare != nil {
		prepared, err := transport.Prepare(ctx, attempt)
		if err != nil {
			return nil, err
		}
		ctx = prepared
	}
	return r.cursor.Apply(ctx, attempt.Target.Provider)
}

func (r *targetRetry) retryDelay(ctx context.Context, transport Transport, attempt Attempt, err error, deadline time.Time, hasAttempts, singleTarget bool) (time.Duration, bool) {
	if !providers.IsUpstreamRateLimited(err) || !credentials.HasBearerPool(ctx, attempt.Target.Provider) {
		return r.executor.sameBindingRetryDelay(transport, attempt, err, deadline, singleTarget && hasAttempts)
	}
	if !hasAttempts || attempt.SameBindingRetry >= MaxSameBindingRetries || !r.executor.now().Before(deadline) || !transport.canFailover(attempt, err) {
		return 0, false
	}
	return 0, r.cursor.Advance(ctx)
}
