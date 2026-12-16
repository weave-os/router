package billing

import (
	"context"
	"errors"
	"time"

	"weave-os/router/internal/observability"
)

type DebitRecoveryQueue interface {
	ClaimDebitRecovery(context.Context) (int64, DebitParams, error)
	DeleteDebitRecovery(context.Context, int64) error
}

func (s *Service) RecoverDebit(ctx context.Context, queue DebitRecoveryQueue) (bool, error) {
	id, debit, err := queue.ClaimDebitRecovery(ctx)
	if err != nil || id == 0 {
		return false, err
	}
	balance, err := s.repo.DebitInference(ctx, debit)
	if err == nil {
		s.maybeSignalRecharge(ctx, OrganizationOwner(debit.OrganizationID), debit.DeltaUsdMicros+debit.FeeUsdMicros, balance)
	} else if !errors.Is(err, ErrDebitReplayed) {
		return true, err
	}
	return true, queue.DeleteDebitRecovery(ctx, id)
}

func (s *Service) RunDebitRecovery(ctx context.Context, queue DebitRecoveryQueue) {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			for range 32 {
				attempt, cancel := context.WithTimeout(ctx, 5*time.Second)
				found, err := s.RecoverDebit(attempt, queue)
				cancel()
				if err != nil && ctx.Err() == nil {
					observability.FromContext(ctx).Error("Failed to recover inference debit", "err", err)
				}
				if !found || ctx.Err() != nil {
					break
				}
			}
		}
	}
}
