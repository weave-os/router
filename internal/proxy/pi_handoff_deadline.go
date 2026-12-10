package proxy

import (
	"context"
	"errors"
	"net/http"
	"time"

	"weave-os/router/internal/conversation"
)

const defaultHandoffPreparationTimeout = 5 * time.Second

func handoffPreparationBudget(s *Service) time.Duration {
	if s == nil || s.handoffPreparationTimeout <= 0 {
		return defaultHandoffPreparationTimeout
	}
	return s.handoffPreparationTimeout
}

func boundHandoffPreparation(ctx context.Context, s *Service) (context.Context, context.CancelFunc) {
	if !conversation.PreparingHandoff(ctx) {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, handoffPreparationBudget(s))
}

func handoffPreparationExpired(ctx context.Context, err error) bool {
	return conversation.PreparingHandoff(ctx) && errors.Is(err, context.DeadlineExceeded)
}

func handoffPreparationFailure(ctx context.Context, w http.ResponseWriter, err error) error {
	if !handoffPreparationExpired(ctx, err) {
		return err
	}
	return writePreparedHandoff(w, preparedHandoff{Bypass: true})
}
