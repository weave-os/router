package main

import (
	"context"
	"fmt"
	"log/slog"
	"time"
)

type billingSchemaChecker interface {
	BillingTablesExist(ctx context.Context) (bool, error)
	BillingIdempotencySchemaExists(ctx context.Context) (bool, error)
}

type managedBillingPlan struct {
	Enabled  bool
	BYOKOnly bool
}

type billingBootPolicy struct {
	Attempts       int
	CheckTimeout   time.Duration
	InitialBackoff time.Duration
	MaxBackoff     time.Duration
	Sleep          func(time.Duration)
}

func defaultBillingBootPolicy() billingBootPolicy {
	return billingBootPolicy{
		Attempts:       5,
		CheckTimeout:   5 * time.Second,
		InitialBackoff: time.Second,
		MaxBackoff:     8 * time.Second,
		Sleep:          time.Sleep,
	}
}

func resolveManagedBilling(ctx context.Context, repo billingSchemaChecker, logger *slog.Logger, policy billingBootPolicy) (managedBillingPlan, error) {
	if policy.Attempts < 1 {
		policy.Attempts = 1
	}
	if policy.CheckTimeout <= 0 {
		policy.CheckTimeout = defaultBillingBootPolicy().CheckTimeout
	}
	if policy.Sleep == nil {
		policy.Sleep = time.Sleep
	}
	if policy.MaxBackoff <= 0 {
		policy.MaxBackoff = policy.InitialBackoff
	}

	backoff := policy.InitialBackoff
	var lastErr error
	for attempt := 1; attempt <= policy.Attempts; attempt++ {
		tablesExist, err := checkBillingSchema(ctx, policy.CheckTimeout, repo.BillingTablesExist)
		if err == nil && tablesExist {
			var ready bool
			ready, err = checkBillingSchema(ctx, policy.CheckTimeout, repo.BillingIdempotencySchemaExists)
			if err == nil {
				if !ready {
					return managedBillingPlan{}, fmt.Errorf("billing schema is not ready: expected router.pending_inference_debits, router.organization_credit_ledger.idempotency_key and a valid partial unique index organization_credit_ledger_idempotency_idx on (organization_id, idempotency_key, entry_type); apply migration 0182_billing-debit-idempotency or repair the index drift")
				}
				return managedBillingPlan{Enabled: true}, nil
			}
		} else if err == nil {

			return managedBillingPlan{BYOKOnly: true}, nil
		}

		lastErr = err
		if attempt == policy.Attempts {
			break
		}
		logger.Warn("Billing schema check failed; retrying",
			"attempt", attempt,
			"max_attempts", policy.Attempts,
			"backoff", backoff,
			"err", err,
		)
		policy.Sleep(backoff)
		if backoff < policy.MaxBackoff {
			backoff *= 2
			if backoff > policy.MaxBackoff {
				backoff = policy.MaxBackoff
			}
		}
	}
	return managedBillingPlan{}, fmt.Errorf("billing schema check failed after %d attempts: %w", policy.Attempts, lastErr)
}

func checkBillingSchema(ctx context.Context, timeout time.Duration, check func(context.Context) (bool, error)) (bool, error) {
	checkCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return check(checkCtx)
}
