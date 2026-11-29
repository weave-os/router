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
	maxRouterFeedbackTrainingMessages   = 96
	maxRouterFeedbackTrainingToolItems  = 256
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
	return boundRouterFeedbackTrainingDelta(messages[start : ratedAssistant+1])
}

// boundRouterFeedbackTrainingDelta bounds both content and structure. The
// newest messages and tool payloads win; the returned slice stays chronological.
func boundRouterFeedbackTrainingDelta(messages []router.ConversationMessage) ([]router.ConversationMessage, bool) {
	if len(messages) == 0 {
		return nil, false
	}
	truncated := false
	if len(messages) > maxRouterFeedbackTrainingMessages {
		messages = messages[len(messages)-maxRouterFeedbackTrainingMessages:]
		truncated = true
	}

	remainingBytes := maxRouterFeedbackTrainingDeltaBytes
	remainingToolItems := maxRouterFeedbackTrainingToolItems

	boundedMessages := make([]router.ConversationMessage, 0, len(messages))
	for i := len(messages) - 1; i >= 0; i-- {
		message := messages[i]
		role := strings.TrimSpace(message.Role)
		if role == "" || len(role) > maxRouterFeedbackToolFieldBytes || len(role) > remainingBytes {
			truncated = true
			continue
		}
		message.Role = role
		remainingBytes -= len(role)
		message.Text, truncated = clipRouterFeedbackTrainingText(message.Text, &remainingBytes, truncated)

		calls := message.ToolCalls
		if len(calls) > remainingToolItems {
			calls = calls[len(calls)-remainingToolItems:]
			truncated = true
		}
		boundedCalls := make([]router.ConversationToolCall, 0, len(calls))
		for j := len(calls) - 1; j >= 0; j-- {
			call := calls[j]
			var fieldTruncated bool
			call.Name, fieldTruncated = clipRouterFeedbackMetadata(call.Name, maxRouterFeedbackToolFieldBytes, &remainingBytes)
			truncated = truncated || fieldTruncated
			if call.Name == "" {
				truncated = true
				continue
			}

			keys := call.InputKeys
			if len(keys) > maxRouterFeedbackToolInputKeys {
				keys = keys[:maxRouterFeedbackToolInputKeys]
				truncated = true
			}
			call.InputKeys = make([]string, 0, len(keys))
			for _, key := range keys {
				clippedKey, keyTruncated := clipRouterFeedbackMetadata(key, maxRouterFeedbackToolFieldBytes, &remainingBytes)
				truncated = truncated || keyTruncated
				if clippedKey != "" {
					call.InputKeys = append(call.InputKeys, clippedKey)
				}
			}
			call.InputJSON, truncated = clipRouterFeedbackTrainingText(call.InputJSON, &remainingBytes, truncated)
			boundedCalls = append(boundedCalls, call)
		}
		for left, right := 0, len(boundedCalls)-1; left < right; left, right = left+1, right-1 {
			boundedCalls[left], boundedCalls[right] = boundedCalls[right], boundedCalls[left]
		}
		message.ToolCalls = boundedCalls
		remainingToolItems -= len(boundedCalls)
		if remainingToolItems < 0 {
			remainingToolItems = 0
		}

		results := message.ToolResults
		if len(results) > remainingToolItems {
			results = results[len(results)-remainingToolItems:]
			truncated = true
		}
		boundedResults := make([]router.ConversationToolResult, 0, len(results))
		for j := len(results) - 1; j >= 0; j-- {
			result := results[j]
			var fieldTruncated bool
			result.ToolUseID, fieldTruncated = clipRouterFeedbackMetadata(result.ToolUseID, maxRouterFeedbackToolFieldBytes, &remainingBytes)
			truncated = truncated || fieldTruncated
			result.ExitCategory, fieldTruncated = clipRouterFeedbackMetadata(result.ExitCategory, maxRouterFeedbackToolFieldBytes, &remainingBytes)
			truncated = truncated || fieldTruncated
			result.Text, truncated = clipRouterFeedbackTrainingText(result.Text, &remainingBytes, truncated)
			boundedResults = append(boundedResults, result)
		}
		for left, right := 0, len(boundedResults)-1; left < right; left, right = left+1, right-1 {
			boundedResults[left], boundedResults[right] = boundedResults[right], boundedResults[left]
		}
		message.ToolResults = boundedResults
		remainingToolItems -= len(boundedResults)
		if remainingToolItems < 0 {
			remainingToolItems = 0
		}
		if message.Role != "" {
			boundedMessages = append(boundedMessages, message)
		} else {
			truncated = true
		}
	}
	for left, right := 0, len(boundedMessages)-1; left < right; left, right = left+1, right-1 {
		boundedMessages[left], boundedMessages[right] = boundedMessages[right], boundedMessages[left]
	}
	return boundedMessages, truncated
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

func clipRouterFeedbackMetadata(value string, limit int, remaining *int) (string, bool) {
	value = strings.TrimSpace(value)
	truncated := false
	if len(value) > limit {
		end := limit
		for end > 0 && !utf8.RuneStart(value[end]) {
			end--
		}
		value = strings.TrimSpace(value[:end])
		truncated = true
	}
	clipped, budgetTruncated := clipRouterFeedbackTrainingText(value, remaining, false)
	return clipped, truncated || budgetTruncated
}
