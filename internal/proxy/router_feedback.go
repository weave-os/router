package proxy

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/conversation"
	"weave-os/router/internal/feedback"
	"weave-os/router/internal/observability"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/router/policy"
	"weave-os/router/internal/router/sessionpin"
	"weave-os/router/internal/routingpolicy"
	"weave-os/router/internal/translate"

	"github.com/google/uuid"
)

type routerFeedbackPorts struct {
	s *Service
}

func (p routerFeedbackPorts) TurnBySequence(ctx context.Context, installationID uuid.UUID, sessionKey []byte, role string, sequence int) (conversation.FeedbackTurn, bool, error) {
	turn, err := p.s.turnTelemetry.repo.GetTelemetryBySessionSequence(ctx, installationID, sessionKey, role, sequence)
	if err != nil {
		return conversation.FeedbackTurn{}, errors.Is(err, sql.ErrNoRows), err
	}
	return conversation.FeedbackTurn{DecisionModel: turn.DecisionModel, RequestID: turn.RequestID, RouteID: turn.RouteID, Strategy: turn.Strategy}, false, nil
}

func (p routerFeedbackPorts) ServedModel(ctx context.Context, strategy router.Strategy, sessionKey [sessionpin.SessionKeyLen]byte, role string) string {
	pin := sessionpin.Pin{}
	if storedPin, found, err := p.s.pinStore.Get(ctx, sessionKey, role); err != nil {
		observability.FromContext(ctx).Error("/router-feedback: pin lookup failed", "err", err)
	} else if found && routingpolicy.PinMatchesEffectiveStrategy(strategy, storedPin) {
		pin = storedPin
	}
	forceHistory := p.s.loadForceModelHistory(ctx, sessionKey, role)
	servedModel, _ := switchHistoryFromPins(pin, forceHistory)
	if servedModel == "" {
		servedModel = pin.Model
	}
	return servedModel
}

func (p routerFeedbackPorts) UpsertRequestFeedback(ctx context.Context, request conversation.RequestFeedback) error {
	return p.s.lifecycle.FeedbackLinks().Repository().Upsert(ctx, feedback.UpsertFeedbackParams{
		InstallationID: request.InstallationID,
		ExternalID:     request.ExternalID,
		RequestID:      request.RequestID,
		Rating:         request.Rating,
		Comment:        &request.Comment,
		Source:         request.Source,
		RouterUserID:   request.RouterUserID,
	})
}

func (p routerFeedbackPorts) Reporter(strategy router.Strategy) (policy.FeedbackReporter, bool) {
	registered, ok := p.s.strategies[strategy]
	return registered.feedback, ok && registered.feedback != nil
}

func (p routerFeedbackPorts) Owns(strategy router.Strategy) bool {
	return p.s.strategyPorts.Ownership.Owns(strategy)
}

func newRouterFeedback(s *Service) conversation.RouterFeedback {
	ports := routerFeedbackPorts{s: s}
	recorder := conversation.RouterFeedback{
		Store:         s.lifecycle.RouterFeedbackStore(),
		Reporters:     ports,
		Now:           s.clock.Now,
		ReportTimeout: policyFeedbackReportTimeout,
	}
	if s.turnTelemetry.repo != nil {
		recorder.Turns = ports
	}
	if s.pinStore != nil {
		recorder.ServedModels = ports
	}
	if s.lifecycle.FeedbackLinks().Repository() != nil {
		recorder.Requests = ports
	}
	return recorder
}

type routerFeedbackCommand struct {
	w           http.ResponseWriter
	env         *translate.RequestEnvelope
	cmd         translate.RouterFeedbackResult
	target      routingpolicy.SessionTarget
	inputTokens int
	synthetic   bool
}

func (c routerFeedbackCommand) handle(ctx context.Context, s *Service) error {
	clientID := requestcontext.ClientIdentityFrom(ctx)
	ack := newCommandAcknowledgment(translate.CommandRouterFeedback)
	ack.clientApp = clientID.ClientApp
	externalID, _ := ctx.Value(requestcontext.ExternalIDContextKey{}).(string)
	rolloutID := clientID.RolloutID
	if persistedRolloutID, ok := ctx.Value(requestcontext.PolicyRolloutIDContextKey{}).(string); ok && persistedRolloutID != "" {
		rolloutID = persistedRolloutID
	}
	result, err := newRouterFeedback(s).Record(ctx, conversation.RouterFeedbackRequest{
		Command:         c.cmd,
		InstallationID:  c.target.InstallationID,
		SessionKey:      c.target.SessionKey,
		Strategy:        c.target.Strategy,
		Role:            roleForTier(catalog.TierFor(c.env.Model())),
		RequestedModel:  c.env.Model(),
		Client:          clientID,
		RouterUserID:    auth.UserIDFrom(ctx),
		ExternalID:      externalID,
		RolloutID:       rolloutID,
		TrainingAllowed: policyTrainingAllowedForRequest(ctx),
		TrainingDelta:   func() ([]router.ConversationMessage, bool) { return routerFeedbackTrainingDelta(c.env) },
	})
	if err != nil {
		return err
	}
	ack.feedback = feedbackAcknowledgment(result)
	if result == conversation.RouterFeedbackRecorded {
		ack.rating = c.cmd.Rating
	} else {
		ack.outcome.Disposition = translate.CommandRejected
	}
	if c.synthetic {
		return writeCommandAcknowledgment(ctx, c.w, c.env, ack, c.inputTokens)
	}
	return nil
}

const (
	maxRouterFeedbackTrainingDeltaBytes = 256 * 1024
	maxRouterFeedbackToolFieldBytes     = 80
	maxRouterFeedbackToolInputKeys      = 24
)

func routerFeedbackTrainingDelta(env *translate.RequestEnvelope) ([]router.ConversationMessage, bool) {
	messages := conversationMessagesForRouting(env)
	if len(messages) == 0 {
		return nil, false
	}
	ratedAssistant := -1
	for i := len(messages) - 1; i >= 0; i-- {
		if strings.EqualFold(strings.TrimSpace(messages[i].Role), "assistant") {
			ratedAssistant = i
			break
		}
	}
	if ratedAssistant < 0 {
		return nil, false
	}
	start := 0
	for i := ratedAssistant - 1; i >= 0; i-- {
		if strings.EqualFold(strings.TrimSpace(messages[i].Role), "assistant") {
			start = i + 1
			break
		}
	}
	if start == 0 {
		for start < ratedAssistant && !strings.EqualFold(strings.TrimSpace(messages[start].Role), "user") {
			start++
		}
	}
	return boundRouterFeedbackTrainingDelta(messages[start:ratedAssistant+1])
}

// boundRouterFeedbackTrainingDelta applies the same 256 KiB content budget as
// HMM's /route training delta. Newest messages and fields win; the output keeps
// the original chronological order. The caller sends the truncation bit only
// when a non-empty training delta is actually included.
func boundRouterFeedbackTrainingDelta(messages []router.ConversationMessage) ([]router.ConversationMessage, bool) {
	if len(messages) == 0 {
		return nil, false
	}
	out := make([]router.ConversationMessage, len(messages))
	remaining := maxRouterFeedbackTrainingDeltaBytes
	truncated := false

	for i := len(messages) - 1; i >= 0; i-- {
		message := messages[i]
		message.Text, truncated = clipRouterFeedbackTrainingText(message.Text, &remaining, truncated)

		if len(message.ToolCalls) > 0 {
			calls := make([]router.ConversationToolCall, len(message.ToolCalls))
			for j := len(message.ToolCalls) - 1; j >= 0; j-- {
				call := message.ToolCalls[j]
				var fieldTruncated bool
				call.Name, fieldTruncated = clipRouterFeedbackMetadata(call.Name, maxRouterFeedbackToolFieldBytes)
				truncated = truncated || fieldTruncated

				keys := call.InputKeys
				if len(keys) > maxRouterFeedbackToolInputKeys {
					keys = keys[:maxRouterFeedbackToolInputKeys]
					truncated = true
				}
				if len(keys) > 0 {
					call.InputKeys = make([]string, 0, len(keys))
					for _, key := range keys {
						clippedKey, keyTruncated := clipRouterFeedbackMetadata(key, maxRouterFeedbackToolFieldBytes)
						truncated = truncated || keyTruncated
						call.InputKeys = append(call.InputKeys, clippedKey)
					}
				}

				call.InputJSON, truncated = clipRouterFeedbackTrainingText(call.InputJSON, &remaining, truncated)
				calls[j] = call
			}
			message.ToolCalls = calls
		}

		if len(message.ToolResults) > 0 {
			results := make([]router.ConversationToolResult, len(message.ToolResults))
			for j := len(message.ToolResults) - 1; j >= 0; j-- {
				result := message.ToolResults[j]
				var fieldTruncated bool
				result.ToolUseID, fieldTruncated = clipRouterFeedbackMetadata(result.ToolUseID, maxRouterFeedbackToolFieldBytes)
				truncated = truncated || fieldTruncated
				result.Text, truncated = clipRouterFeedbackTrainingText(result.Text, &remaining, truncated)
				results[j] = result
			}
			message.ToolResults = results
		}
		out[i] = message
	}
	return out, truncated
}

func clipRouterFeedbackTrainingText(value string, remaining *int, alreadyTruncated bool) (string, bool) {
	value = strings.TrimSpace(value)
	if len(value) <= *remaining {
		*remaining -= len(value)
		return value, alreadyTruncated
	}
	end := max(*remaining, 0)
	for end > 0 && !utf8.RuneStart(value[end]) {
		end--
	}
	clipped := strings.TrimSpace(value[:end])
	*remaining -= len(clipped)
	return clipped, true
}

func clipRouterFeedbackMetadata(value string, limit int) (string, bool) {
	value = strings.TrimSpace(value)
	if len(value) <= limit {
		return value, false
	}
	end := limit
	for end > 0 && !utf8.RuneStart(value[end]) {
		end--
	}
	return strings.TrimSpace(value[:end]), true
}
