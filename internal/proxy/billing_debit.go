package proxy

import (
	"context"
	"errors"
	"time"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/billing"
	"weave-os/router/internal/observability"
	"weave-os/router/internal/requestcontext"
)

const billingDebitAttempts = 3

var billingRetryDelays = []time.Duration{100 * time.Millisecond, 250 * time.Millisecond}

func billingRetrySleep(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (s *Service) fireBilling(ctx context.Context, p billing.DebitInferenceParams) billingDebitResult {
	if s.billing == nil {
		return billingDebitResult{}
	}
	if session := auth.DelegatedSessionFrom(ctx); session != nil {
		p.DelegatedSessionID, p.DelegatedTaskID = session.SessionID, session.TaskID
	}
	if p.OrganizationID == "" {
		observability.FromContext(ctx).Debug("Billing debit skipped: no organization_id on request")
		return billingDebitResult{}
	}
	if p.IdempotencyKey == "" {
		p.IdempotencyKey = p.RouterRequestID
	}
	p.ServedAt = s.clock.Now().UTC()
	retrySafe := p.IdempotencyKey != ""
	if _, internalTest := requestcontext.InternalTestIdentityFrom(ctx); internalTest {
		retrySafe = false
	}
	dbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	var lastErr error
	for attempt := 0; attempt < billingDebitAttempts; attempt++ {
		balance, err := s.billing.DebitForInference(dbCtx, p)
		if err == nil {
			observability.FromContext(ctx).Debug("Billing debit complete",
				"organization_id", p.OrganizationID,
				"router_request_id", p.RouterRequestID,
				"model", p.Model,
				"balance_usd_micros", balance,
				"override", p.HasOverride,
				"subscription_served", p.SubscriptionServed,
				"byok_served", p.ByokServed,
				"attempt", attempt+1,
			)
			return billingDebitResult{attempted: true, billed: true}
		}
		lastErr = err
		if !retrySafe || !billingDebitRetryable(err) || attempt == billingDebitAttempts-1 {
			break
		}
		if sleepErr := billingRetrySleep(dbCtx, billingRetryDelays[attempt]); sleepErr != nil {
			break
		}
	}
	logBillingDebitFailure(ctx, p, lastErr)
	return billingDebitResult{
		attempted:        true,
		allowanceSettled: errors.Is(lastErr, billing.ErrAllowanceSettledBeforeDebit) || errors.Is(lastErr, billing.ErrAllowanceHoldStands),
	}
}

func billingDebitRetryable(err error) bool {
	return errors.Is(err, billing.ErrPrepaidDebitFailed) &&
		!errors.Is(err, billing.ErrAllowanceSettledBeforeDebit) &&
		!errors.Is(err, billing.ErrAllowanceHoldStands) &&
		!errors.Is(err, billing.ErrBalanceRowMissing) &&
		!errors.Is(err, billing.ErrInvalidOwner) &&
		!errors.Is(err, billing.ErrOwnerKindUnsupported)
}

func logBillingDebitFailure(ctx context.Context, p billing.DebitInferenceParams, err error) {
	observability.FromContext(ctx).Error("router_billing_debit_failed",
		"err", err,
		"organization_id", p.OrganizationID,
		"router_request_id", p.RouterRequestID,
		"model", p.Model,
		"provider", p.Provider,
		"input_tokens", p.InputTokens,
		"output_tokens", p.OutputTokens,
		"cache_creation_tokens", p.CacheCreation,
		"cache_read_tokens", p.CacheRead,
		"has_override", p.HasOverride,
		"subscription_served", p.SubscriptionServed,
		"byok_served", p.ByokServed,
	)
}
