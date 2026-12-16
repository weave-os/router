package main

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/cenkalti/backoff/v5"
)

type billingSchemaChecker interface {
	BillingTablesExist(ctx context.Context) (bool, error)
	BillingIdempotencySchemaExists(ctx context.Context) (bool, error)
}

type managedBillingPlan struct {
	Enabled  bool
	BYOKOnly bool
}

func resolveManagedBilling(ctx context.Context, repo billingSchemaChecker, logger *slog.Logger, delays backoff.BackOff) (managedBillingPlan, error) {
	return backoff.Retry(ctx, func() (managedBillingPlan, error) {
		checkCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		tablesExist, err := repo.BillingTablesExist(checkCtx)
		if err != nil {
			return managedBillingPlan{}, err
		}
		if !tablesExist {
			return managedBillingPlan{BYOKOnly: true}, nil
		}
		ready, err := repo.BillingIdempotencySchemaExists(checkCtx)
		if err != nil {
			return managedBillingPlan{}, err
		}
		if !ready {
			return managedBillingPlan{}, backoff.Permanent(fmt.Errorf("billing schema is not ready: expected router.pending_inference_debits, router.organization_credit_ledger.idempotency_key and a valid partial unique index organization_credit_ledger_idempotency_idx on (organization_id, idempotency_key, entry_type); apply migration 0182_billing-debit-idempotency or repair the index drift"))
		}
		return managedBillingPlan{Enabled: true}, nil
	}, backoff.WithBackOff(delays), backoff.WithMaxTries(5), backoff.WithNotify(func(err error, delay time.Duration) {
		logger.Warn("Billing schema check failed; retrying", "backoff", delay, "err", err)
	}))
}
