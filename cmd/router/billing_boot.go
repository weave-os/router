package main

import (
	"context"
	"fmt"
	"log/slog"
	"time"
)

// billingSchemaChecker is the slice of the billing repository the managed boot
// gate needs. *postgres.BillingRepo satisfies it.
type billingSchemaChecker interface {
	BillingTablesExist(ctx context.Context) (bool, error)
	BillingIdempotencySchemaExists(ctx context.Context) (bool, error)
}

// managedBillingPlan is the boot decision for a managed deployment.
type managedBillingPlan struct {
	// Enabled wires platform billing. It is set only when the schema was
	// verified, so the debit statement's ON CONFLICT arbiter exists.
	Enabled bool
	// BYOKOnly keeps managed mode up without platform keys because the billing
	// tables are absent. This is the documented fallback for an installation
	// that has not applied the credit-billing migration.
	BYOKOnly bool
}

// billingBootPolicy bounds the boot-time schema probe. Tests pass a no-op
// Sleep and small positive timeouts.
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

// resolveManagedBilling decides how a managed deployment wires billing.
//
// A transient database error (a timeout or a reset connection while Postgres is
// briefly unavailable) is retried with exponential backoff instead of exiting
// the process, so a router pod does not crash-loop through the outage. A schema
// that is definitively incomplete - the idempotency column or its unique index
// is missing - is still refused: serving billed turns without the debit arbiter
// would give inference away instead of failing visibly. Tables that are absent
// entirely keep the documented BYOK-only fallback.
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
					return managedBillingPlan{}, fmt.Errorf("billing schema is not ready: expected router.organization_credit_ledger.idempotency_key and a valid partial unique index organization_credit_ledger_idempotency_idx on (organization_id, idempotency_key, entry_type); apply migration 0176_billing-debit-idempotency or repair the index drift")
				}
				return managedBillingPlan{Enabled: true}, nil
			}
		} else if err == nil {
			// The query ran and reported absent tables, not a failed check.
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
