package ingress

import (
	"context"
	"log/slog"

	"weave-os/router/internal/autoreview"
	"weave-os/router/internal/flags"
	"weave-os/router/internal/translate"
)

func (f Formats) AutoModeReviewTurn(ctx context.Context, env *translate.RequestEnvelope, requestID string, log *slog.Logger) *autoreview.Turn {
	if f.AutoModeReviewer == nil || !flags.BoolOr(ctx, flags.KeyAutoModeReview, f.AutoModeReviewDefault) {
		return nil
	}
	return autoreview.NewTurn(f.AutoModeReviewer, env.AnthropicField("safeguards"), env.AnthropicField("messages"), requestID, log)
}
