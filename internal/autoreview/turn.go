package autoreview

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/tidwall/gjson"
)

type PendingToolUse struct {
	ToolUse
	Truncated bool
}

type Turn struct {
	reviewer          Reviewer
	requestID         string
	classifierContext string
	messages          gjson.Result
	log               *slog.Logger
}

func NewTurn(reviewer Reviewer, safeguards, messages []byte, requestID string, log *slog.Logger) *Turn {
	if reviewer == nil || len(safeguards) == 0 {
		return nil
	}
	request, ok := requestedReview(gjson.ParseBytes(safeguards))
	if !ok {
		return nil
	}
	if log == nil {
		log = slog.Default()
	}
	return &Turn{
		reviewer:          reviewer,
		requestID:         requestID,
		classifierContext: renderClassifierContext(request.Get("classifier_context")),
		messages:          gjson.ParseBytes(messages),
		log:               log,
	}
}

func (t *Turn) Results(ctx context.Context, pending []PendingToolUse) []byte {
	var complete []ToolUse
	for _, use := range pending {
		if !use.Truncated {
			complete = append(complete, use.ToolUse)
		}
	}
	review, reason := t.review(ctx, complete)
	verdicts := make([]orderedVerdict, 0, len(pending))
	for _, use := range pending {
		verdict, found := review.Verdicts[use.ID]
		switch {
		case use.Truncated:
			verdicts = append(verdicts, orderedVerdict{id: use.ID, verdict: unavailable(ReasonTruncated)})
		case reason != "":
			verdicts = append(verdicts, orderedVerdict{id: use.ID, verdict: unavailable(reason)})
		case !found:
			verdicts = append(verdicts, orderedVerdict{id: use.ID, verdict: unavailable(ReasonError)})
		default:
			verdicts = append(verdicts, orderedVerdict{id: use.ID, verdict: evaluated(verdict)})
		}
	}
	return renderResults(verdicts)
}

func (t *Turn) review(ctx context.Context, toolUses []ToolUse) (Review, UnavailableReason) {
	if len(toolUses) == 0 {
		return Review{}, ""
	}
	for index := range toolUses {
		if len(toolUses[index].Input) == 0 || !json.Valid(toolUses[index].Input) {
			toolUses[index].Input = json.RawMessage(`{}`)
		}
	}
	started := time.Now()
	reviewCtx, cancel := context.WithTimeout(ctx, ReviewTimeout)
	defer cancel()
	review, err := t.reviewer.Review(reviewCtx, Request{
		RequestID:         t.requestID,
		ClassifierContext: t.classifierContext,
		Transcript:        renderTranscript(t.messages),
		ToolUses:          toolUses,
	})
	duration := time.Since(started).Milliseconds()
	if err != nil {
		reason := ReasonError
		if errors.Is(err, context.DeadlineExceeded) {
			reason = ReasonTimeout
		}
		t.log.Warn("Auto-mode review failed; marking tool uses unavailable", "err", err, "reason", reason, "tool_uses", len(toolUses), "duration_ms", duration)
		return Review{}, reason
	}
	flagged := 0
	for _, verdict := range review.Verdicts {
		if verdict.Flagged {
			flagged++
		}
	}
	t.log.Info("Auto-mode review served", "tool_uses", len(toolUses), "verdicts", len(review.Verdicts), "flagged", flagged, "duration_ms", duration, "cost_usd", review.CostUSD, "cost_known", review.CostKnown)
	return review, ""
}
