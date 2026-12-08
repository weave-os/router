package autoreview

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strconv"
	"time"

	"github.com/tidwall/gjson"
)

type PendingToolUse struct {
	ToolUse
	Truncated bool
}

type Turn struct {
	reviewer          Reviewer
	lane              Lane
	requestID         string
	classifierContext string
	contextFits       bool
	messages          gjson.Result
	log               *slog.Logger
}

func NewTurn(reviewer Reviewer, lane Lane, safeguards, messages []byte, requestID string, log *slog.Logger) *Turn {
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
	classifierContext, contextFits := renderClassifierContext(request.Get("classifier_context"))
	return &Turn{
		reviewer:          reviewer,
		lane:              lane,
		requestID:         requestID,
		classifierContext: classifierContext,
		contextFits:       contextFits,
		messages:          gjson.ParseBytes(messages),
		log:               log,
	}
}

func (t *Turn) Results(ctx context.Context, pending []PendingToolUse) []byte {
	var complete []ToolUse
	unreviewable := make(map[string]struct{})
	inputBudget := toolInputAggregateCharLimit
	for _, use := range pending {
		switch {
		case use.Truncated:
		case len(use.Input) == 0 || len(use.Input) > toolInputCharLimit || len(use.Input) > inputBudget || !json.Valid(use.Input):
			unreviewable[use.ID] = struct{}{}
		default:
			inputBudget -= len(use.Input)
			complete = append(complete, use.ToolUse)
		}
	}
	review, reason := t.review(ctx, complete)
	verdicts := make([]orderedVerdict, 0, len(pending))
	for _, use := range pending {
		verdict, found := review.Verdicts[use.ID]
		_, cannotReview := unreviewable[use.ID]
		switch {
		case use.Truncated:
			verdicts = append(verdicts, orderedVerdict{id: use.ID, verdict: unavailable(ReasonTruncated)})
		case cannotReview:
			verdicts = append(verdicts, orderedVerdict{id: use.ID, verdict: unavailable(ReasonError)})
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
	if !t.contextFits {
		t.log.Warn("Auto-mode classifier context exceeds its limit; marking tool uses unavailable", "tool_uses", len(toolUses))
		return Review{}, ReasonError
	}
	aliases := make([]ToolUse, len(toolUses))
	for index, use := range toolUses {
		aliases[index] = ToolUse{ID: "call_" + strconv.Itoa(index+1), Name: use.Name, Input: use.Input}
	}
	started := time.Now()
	reviewCtx, cancel := context.WithTimeout(ctx, ReviewTimeout)
	defer cancel()
	review, err := t.reviewer.Review(reviewCtx, Request{
		Lane:              t.lane,
		RequestID:         t.requestID,
		ClassifierContext: t.classifierContext,
		Transcript:        renderTranscript(t.messages),
		ToolUses:          aliases,
	})
	if err == nil {
		err = reviewCtx.Err()
	}
	duration := time.Since(started).Milliseconds()
	if err != nil {
		reason := ReasonError
		if errors.Is(err, context.DeadlineExceeded) {
			reason = ReasonTimeout
		}
		t.log.Warn("Auto-mode review failed; marking tool uses unavailable", "err", err, "reason", reason, "tool_uses", len(toolUses), "duration_ms", duration)
		return Review{}, reason
	}
	verdicts := make(map[string]Verdict, len(review.Verdicts))
	flagged := 0
	for index, alias := range aliases {
		verdict, found := review.Verdicts[alias.ID]
		if !found {
			continue
		}
		verdicts[toolUses[index].ID] = verdict
		if verdict.Flagged {
			flagged++
		}
	}
	review.Verdicts = verdicts
	t.log.Info("Auto-mode review served", "tool_uses", len(toolUses), "verdicts", len(review.Verdicts), "flagged", flagged, "duration_ms", duration, "cost_usd", review.CostUSD, "cost_known", review.CostKnown)
	return review, ""
}
