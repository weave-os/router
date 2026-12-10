package proxy

import (
	"context"
	"errors"
	"net/http"
	"time"

	"weave-os/router/internal/conversation"
)

const defaultHandoffPreparationTimeout = 5 * time.Second

var handoffPreparationTimeout = defaultHandoffPreparationTimeout

func boundHandoffPreparation(ctx context.Context) (context.Context, context.CancelFunc) {
	if !conversation.PreparingHandoff(ctx) {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, handoffPreparationTimeout)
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
