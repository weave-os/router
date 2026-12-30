package policyclient

import (
	"context"
	"errors"
	"fmt"
	"time"

	"weave-os/router/internal/timing"
)

func (c *Client) doPolicyRequest(ctx context.Context, path string, body []byte) (int, []byte, error) {
	stage := timing.PathFrom(ctx).Start(timing.ClassifierRPC)
	defer stage.End()
	var lastErr, lastStatusErr error
	for attempt := 1; attempt <= defaultRouteAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return 0, nil, exhaustedPolicyErr(lastStatusErr, lastErr, err)
		}
		status, payload, done, attemptErr := c.doPolicyAttempt(ctx, attempt, path, body)
		if done {
			return status, payload, attemptErr
		}
		lastErr = attemptErr
		var statusErr *PolicyStatusError
		if errors.As(attemptErr, &statusErr) {
			lastStatusErr = attemptErr
		}
		if attempt == defaultRouteAttempts {
			break
		}
		timer := time.NewTimer(time.Duration(attempt) * routeRetryBackoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return 0, nil, exhaustedPolicyErr(lastStatusErr, lastErr, ctx.Err())
		case <-timer.C:
		}
	}
	return 0, nil, exhaustedPolicyErr(lastStatusErr, lastErr, nil)
}

func preferStatusErr(statusErr, lastErr error) error {
	if statusErr != nil {
		return statusErr
	}
	return lastErr
}

func exhaustedPolicyErr(statusErr, lastErr, ctxErr error) error {
	primary := preferStatusErr(statusErr, lastErr)
	deadline := cancellationSignal(ctxErr, lastErr, statusErr)
	switch {
	case primary == nil && deadline == nil:
		return errors.New("policy sidecar retries exhausted")
	case primary == nil:
		return fmt.Errorf("policy sidecar retries exhausted: %w", deadline)
	case deadline == nil || errors.Is(primary, deadline):
		return fmt.Errorf("policy sidecar retries exhausted: %w", primary)
	default:
		return fmt.Errorf("policy sidecar retries exhausted: %w: %w", primary, deadline)
	}
}

func cancellationSignal(candidates ...error) error {
	for _, candidate := range candidates {
		if candidate == nil {
			continue
		}
		if errors.Is(candidate, context.DeadlineExceeded) {
			return context.DeadlineExceeded
		}
		if errors.Is(candidate, context.Canceled) {
			return context.Canceled
		}
	}
	return nil
}
