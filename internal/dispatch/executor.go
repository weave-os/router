package dispatch

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"time"

	"weave-os/router/internal/inference"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/timing"
)

type AttemptFunc func(ctx context.Context, attempt Attempt, client providers.Client) error

type Attempt struct {
	Index            int
	Target           inference.Target
	SameBindingRetry int
}

type Transport struct {
	FailedContext func(context.Context) context.Context
	Attempt       AttemptFunc
	Committed     func() bool
	Reset         func()
	Prepare       func(ctx context.Context, attempt Attempt) (context.Context, error)
	Terminal      func(attempt Attempt, err error) bool
	Bound         func(attempt Attempt, err error) bool
	RetryDelay    func(attempt Attempt, err error, backoff time.Duration) (delay time.Duration, retry bool)
	OperationID   string
	Describe      func(attempt Attempt, err error) inference.AttemptDiagnosis
}

type AttemptSink interface {
	RecordAttempt(ctx context.Context, event inference.AttemptEvent)
}

type AttemptSinkFunc func(ctx context.Context, event inference.AttemptEvent)

func (f AttemptSinkFunc) RecordAttempt(ctx context.Context, event inference.AttemptEvent) {
	f(ctx, event)
}

const (
	MaxSameBindingRetries  = 2
	sameBindingBackoffBase = 250 * time.Millisecond
	sameBindingRetryBudget = 10 * time.Second
)

type FailureReason string

const (
	FailureReasonProviderNotConfigured               = "provider_not_configured"
	FailureReasonTargetMismatch                      = "target_mismatch"
	FailureReasonUpstreamStatus                      = "upstream_status"
	FailureReasonUpstreamModelNotFound               = "upstream_model_not_found"
	FailureReasonUpstreamBilling                     = "upstream_billing_blocked"
	FailureReasonTransport                           = "transport"
	FailureReasonCanceled                            = "canceled"
	FailureReasonCommitted                           = "committed"
	FailureReasonPrepare                             = "prepare"
	FailureReasonAttemptBudget                       = "attempt_budget_exhausted"
	FailureReasonAuthorization         FailureReason = "funding_authorization"
)

type Result struct {
	Outcome    inference.ExecutionOutcome
	Summary    inference.OperationSummary
	FinalError error
}

type Executor struct {
	clients *Clients
	sink    AttemptSink
	now     func() time.Time
	sleep   func(context.Context, time.Duration) error
}

type Option func(*Executor)

func WithAttemptSink(sink AttemptSink) Option { return func(e *Executor) { e.sink = sink } }

func WithClock(now func() time.Time) Option { return func(e *Executor) { e.now = now } }

func WithSleep(sleep func(context.Context, time.Duration) error) Option {
	return func(e *Executor) { e.sleep = sleep }
}

func NewExecutor(clients *Clients, opts ...Option) (*Executor, error) {
	if clients == nil {
		return nil, errors.New("dispatch executor requires a client registry")
	}
	e := &Executor{clients: clients, now: time.Now, sleep: sleepWithContext}
	for _, opt := range opts {
		opt(e)
	}
	return e, nil
}

func (e *Executor) Clients() *Clients { return e.clients }

func (e *Executor) Bind(transport Transport) inference.Executor {
	return boundExecutor{executor: e, transport: transport}
}

type boundExecutor struct {
	executor  *Executor
	transport Transport
}

func (b boundExecutor) Execute(ctx context.Context, req inference.InvocationRequest, plan inference.ResolvedPlan) (inference.ExecutionOutcome, error) {
	result, err := b.executor.Run(ctx, req, plan, b.transport)
	return result.Outcome, err
}

func (e *Executor) Run(ctx context.Context, req inference.InvocationRequest, plan inference.ResolvedPlan, transport Transport) (Result, error) {
	if plan == nil {
		return Result{}, errors.New("dispatch: nil plan")
	}
	if transport.Attempt == nil {
		return Result{}, errors.New("dispatch: transport has no attempt")
	}
	targets := append([]inference.Target{plan.SelectedTarget()}, plan.AlternativeTargets()...)
	maxAttempts := plan.Budget().MaxAttempts
	if maxAttempts > 0 && len(targets) > maxAttempts {
		targets = targets[:maxAttempts]
	}
	operationID := transport.OperationID
	if operationID == "" {
		operationID = string(plan.Purpose())
	}
	provenance := inference.Provenance{
		Purpose:          plan.Purpose(),
		PolicyID:         plan.PolicyID(),
		RegistryRevision: inference.PolicyRevision(plan.RegistryRevision()),
		PolicyRevision:   plan.PolicyRevision(),
	}
	result := Result{
		Outcome: inference.ExecutionOutcome{PolicySelectedTarget: plan.SelectedTarget()},
		Summary: inference.OperationSummary{
			Provenance:        provenance,
			PlanTarget:        plan.SelectedTarget(),
			AccountingOutcome: inference.AccountingOutcomeFailed,
		},
	}
	record := func(attempt Attempt, outcome inference.AttemptOutcome, reason string, attemptErr error, started time.Time) {
		result.Outcome.AttemptCount++
		e.recordAttempt(ctx, inference.AttemptEvent{
			Provenance:    provenance,
			RequestID:     req.RequestID,
			OperationID:   operationID,
			AttemptIndex:  result.Outcome.AttemptCount - 1,
			Target:        attempt.Target,
			Outcome:       outcome,
			FailureReason: reason,
		}, attempt, attemptErr, started, transport.Describe)
	}
	fail := func(err error, reason string) (Result, error) {
		result.FinalError = err
		result.Summary.ServedTarget = inference.Target{}
		result.Summary.FallbackReason = reason
		result.Outcome.ResponseCommitted = transport.committed()
		return result, err
	}

	var lastErr error
	authorize := AuthorizationFromContext(ctx)
	for i, target := range targets {
		if maxAttempts > 0 && result.Outcome.AttemptCount >= maxAttempts {
			transport.reset()
			return fail(lastErr, failureReason(lastErr))
		}
		attempt := Attempt{Index: i, Target: target}
		if i > 0 {
			transport.reset()
		}
		if err := ctx.Err(); err != nil {
			return fail(err, FailureReasonCanceled)
		}
		client, err := e.clients.Client(target.Provider)
		if err != nil {
			record(attempt, inference.AttemptOutcomeSkipped, FailureReasonProviderNotConfigured, err, time.Time{})
			lastErr = err
			if i < len(targets)-1 {
				continue
			}
			return fail(err, FailureReasonProviderNotConfigured)
		}
		if authorize != nil {
			client = authorizationGuard{Client: client, target: target, authorize: authorize}
		}

		retryDeadline := e.now().Add(sameBindingRetryBudget)
		var attemptErr error
		rotation := targetRetry{executor: e}
		for sb := 0; ; sb++ {
			attempt.SameBindingRetry = sb
			attemptCtx, prepErr := rotation.prepare(ctx, transport, attempt)
			callerErr := ctx.Err()
			started := e.now()
			retryExpired := sb > 0 && !started.Before(retryDeadline)
			if prepErr != nil || retryExpired || callerErr != nil {
				if prepErr != nil && !retryExpired {
					record(attempt, inference.AttemptOutcomeAborted, FailureReasonPrepare, prepErr, time.Time{})
				}
				transport.reset()
				if err := ctx.Err(); err != nil {
					return fail(err, FailureReasonCanceled)
				}
				if retryExpired {
					return fail(attemptErr, failureReason(attemptErr))
				}
				return fail(prepErr, FailureReasonPrepare)
			}
			attemptErr = transport.Attempt(attemptCtx, attempt, client)
			if attemptErr == nil {
				record(attempt, inference.AttemptOutcomeServed, "", nil, started)
				result.Outcome.ServedTarget = target
				result.Outcome.FallbackUsed = i > 0
				result.Outcome.ResponseCommitted = transport.committed()
				result.Summary.ServedTarget = target
				result.Summary.AccountingOutcome = inference.AccountingOutcomeUsageUnknown
				if i > 0 {
					result.Summary.FallbackReason = failureReason(lastErr)
				}
				return result, nil
			}
			lastErr = attemptErr
			reason := failureReason(attemptErr)
			if transport.committed() {
				record(attempt, inference.AttemptOutcomeFailed, reason, attemptErr, started)
				return fail(attemptErr, FailureReasonCommitted)
			}
			record(attempt, inference.AttemptOutcomeFailed, reason, attemptErr, started)
			if err := ctx.Err(); err != nil {
				transport.reset()
				return fail(err, FailureReasonCanceled)
			}
			if errors.Is(attemptErr, ErrTargetMismatch) {
				transport.reset()
				return fail(attemptErr, FailureReasonTargetMismatch)
			}
			if errors.Is(attemptErr, ErrAuthorizationDenied) {
				transport.reset()
				return fail(attemptErr, string(FailureReasonAuthorization))
			}
			hasAttempts := maxAttempts <= 0 || result.Outcome.AttemptCount < maxAttempts
			delay, retry := rotation.retryDelay(attemptCtx, transport, attempt, attemptErr, retryDeadline, hasAttempts, len(targets) == 1)
			if err := ctx.Err(); err != nil {
				transport.reset()
				return fail(err, FailureReasonCanceled)
			}
			if !retry {
				break
			}
			transport.reset()
			ready, err := e.waitBeforeRetry(ctx, attemptCtx, delay, retryDeadline)
			if err != nil {
				return fail(err, FailureReasonCanceled)
			}
			if !ready {
				return fail(attemptErr, reason)
			}
		}

		if !transport.canFailover(attempt, attemptErr) || i == len(targets)-1 {
			transport.reset()
			err := cmp.Or(ctx.Err(), attemptErr)
			return fail(err, failureReason(err))
		}
	}
	return fail(fmt.Errorf("dispatch: %s", FailureReasonAttemptBudget), FailureReasonAttemptBudget)
}

func (e *Executor) recordAttempt(ctx context.Context, event inference.AttemptEvent, attempt Attempt, err error, started time.Time, describe func(Attempt, error) inference.AttemptDiagnosis) {
	if e.sink == nil && describe == nil {
		return
	}
	if !started.IsZero() {
		event.Latency = e.now().Sub(started)
	}
	if describe != nil {
		event.Diagnosis = describe(attempt, err)
	}
	if e.sink == nil {
		return
	}
	if event.Outcome == inference.AttemptOutcomeFailed {
		event.UpstreamStatusCode = upstreamStatus(err)
	}
	e.sink.RecordAttempt(ctx, event)
}

func (e *Executor) sameBindingRetryDelay(transport Transport, attempt Attempt, err error, retryDeadline time.Time, hasAttempts bool) (time.Duration, bool) {
	if transport.Terminal != nil && transport.Terminal(attempt, err) {
		return 0, false
	}
	if !hasAttempts || attempt.SameBindingRetry >= MaxSameBindingRetries || !isRetryableDispatchFailure(err) ||
		errors.Is(err, providers.ErrUpstreamIdleTimeout) || errors.Is(err, providers.ErrUpstreamOutputStall) ||
		errors.Is(err, providers.ErrUpstreamSlowThroughput) {
		return 0, false
	}
	remaining := retryDeadline.Sub(e.now())
	if remaining <= 0 {
		return 0, false
	}
	delay := sameBindingBackoffBase << attempt.SameBindingRetry
	if transport.RetryDelay == nil {
		return delay, delay < remaining
	}
	chosen, retry := transport.RetryDelay(attempt, err, delay)
	remaining = retryDeadline.Sub(e.now())
	return chosen, retry && remaining > 0 && chosen < remaining
}

func (e *Executor) waitBeforeRetry(ctx, attemptCtx context.Context, delay time.Duration, retryDeadline time.Time) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	remaining := retryDeadline.Sub(e.now())
	if remaining <= 0 || delay >= remaining {
		return false, nil
	}
	retry := timing.PathFrom(ctx).Start(timing.RetryWait)
	sleepErr := e.sleep(attemptCtx, delay)
	retry.End()
	return sleepErr == nil && e.now().Before(retryDeadline), ctx.Err()
}

func (t Transport) committed() bool {
	return t.Committed != nil && t.Committed()
}

func (t Transport) reset() {
	if t.Reset != nil {
		t.Reset()
	}
}

func failureReason(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, ErrTargetMismatch):
		return FailureReasonTargetMismatch
	case errors.Is(err, ErrAuthorizationDenied):
		return string(FailureReasonAuthorization)
	case errors.Is(err, ErrProviderNotConfigured):
		return FailureReasonProviderNotConfigured
	case providers.IsUpstreamModelNotFound(err):
		return FailureReasonUpstreamModelNotFound
	case providers.IsUpstreamProviderBillingBlocked(err):
		return FailureReasonUpstreamBilling
	case upstreamStatus(err) != 0:
		return FailureReasonUpstreamStatus
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return FailureReasonCanceled
	default:
		return FailureReasonTransport
	}
}

func upstreamStatus(err error) int {
	var buffered *providers.UpstreamErrorResponse
	if errors.As(err, &buffered) {
		return buffered.Status
	}
	var flushed *providers.UpstreamStatusError
	if errors.As(err, &flushed) {
		return flushed.Status
	}
	return 0
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func (t Transport) canFailover(attempt Attempt, attemptErr error) bool {
	canFailover := isRetryableDispatchFailure(attemptErr) ||
		providers.IsUpstreamModelNotFound(attemptErr) ||
		providers.IsUpstreamProviderBillingBlocked(attemptErr)
	if t.Terminal != nil && t.Terminal(attempt, attemptErr) {
		canFailover = false
	}
	if t.Bound != nil && t.Bound(attempt, attemptErr) {
		canFailover = false
	}
	return canFailover
}
