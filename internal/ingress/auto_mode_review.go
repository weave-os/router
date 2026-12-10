package ingress

import (
	"context"
	"log/slog"

	"weave-os/router/internal/autoreview"
	"weave-os/router/internal/flags"
	"weave-os/router/internal/translate"
)

func (f Formats) AutoModeReviewTurn(ctx context.Context, env *translate.RequestEnvelope, lane func() (autoreview.Lane, bool), requestID string, log *slog.Logger) *autoreview.Turn {
	if f.AutoModeReviewer == nil || !flags.BoolOr(ctx, flags.KeyAutoModeReview, f.AutoModeReviewDefault) {
		return nil
	}
	safeguards := env.AnthropicField("safeguards")
	if len(safeguards) == 0 {
		return nil
	}
	selected, ok := lane()
	if !ok {
		return nil
	}
	return autoreview.NewTurn(f.AutoModeReviewer, selected, safeguards, env.AnthropicField("messages"), requestID, log)
}
