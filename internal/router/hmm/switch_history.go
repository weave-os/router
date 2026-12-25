package hmm

import (
	"cmp"
	"context"
	"errors"
	"time"

	"github.com/google/uuid"

	"weave-os/router/internal/observability"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/candidates"
	"weave-os/router/internal/router/continuity"
	"weave-os/router/internal/router/sessionpin"
	"weave-os/router/internal/routingpolicy"
)

func HistoryRole(role string) string {
	if role == "" {
		role = sessionpin.DefaultRole
	}
	return role + "_hmm_history"
}

func LoadHistory(ctx context.Context, rows continuity.HistoryRows, sessionKey [sessionpin.SessionKeyLen]byte, role string) sessionpin.Pin {
	pin, found, err := rows.Store.Get(ctx, sessionKey, HistoryRole(role))
	if err != nil {
		observability.FromContext(ctx).Error("HMM switch-history store unavailable", "err", err)
		return sessionpin.Pin{}
	}
	if !found {
		return sessionpin.Pin{}
	}
	if !routingpolicy.PinMatchesEffectiveStrategy(rows.Strategy, pin) {
		return sessionpin.Pin{}
	}
	return pin
}

func RecordTurnHistory(ctx context.Context, rows continuity.HistoryRows, rec continuity.TurnHistoryRecord) (role string, usageRecorded bool) {
	usage := rec.Usage
	hasUsage := usage.InputTokens != 0 || usage.OutputTokens != 0 || usage.CachedWriteTokens != 0 || usage.CachedReadTokens != 0
	var prior sessionpin.Pin
	servedDiffers := rec.Usage.ServedModel != "" && candidates.BaseModelOf(rec.Usage.ServedModel) != candidates.BaseModelOf(rec.Decision.Model)
	if !hasUsage || routingpolicy.DecisionPolicyGroup(rec.Decision) == "" || servedDiffers || rec.PreserveDowngradeVotes {
		prior = LoadHistory(ctx, rows, rec.SessionKey, rec.PinRole)
	}
	historyProvider := usage.ServedProvider
	if !hasUsage && prior.Provider != "" {
		historyProvider = prior.Provider
	}
	role = upsertHistory(ctx, rows, rec, prior, historyProvider)
	if !hasUsage {
		return role, false
	}
	writeHistoryUsage(ctx, rows, rec.SessionKey, role, usage, rows.Now())
	return role, true
}

func RecordDecisionHistory(ctx context.Context, rows continuity.HistoryRows, rec continuity.TurnHistoryRecord) bool {
	if rec.Usage.ServedModel == "" || rec.InstallationID == uuid.Nil || rec.SessionKey == ([sessionpin.SessionKeyLen]byte{}) {
		return false
	}
	usage := rec.Usage
	prior := LoadHistory(ctx, rows, rec.SessionKey, rec.PinRole)
	if candidates.BaseModelOf(cmp.Or(prior.LastServedModel, prior.Model)) == candidates.BaseModelOf(usage.ServedModel) {
		usage.InputTokens = prior.LastInputTokens
		usage.CachedReadTokens = prior.LastCachedReadTokens
		usage.CachedWriteTokens = prior.LastCachedWriteTokens
		usage.OutputTokens = prior.LastOutputTokens
		usage.PromptTokens = routingpolicy.PriorPromptTokens(prior)
		usage.OutputLimitReached = candidates.MaxedOutServedModel(prior) != ""
	}
	role := upsertHistory(ctx, rows, rec, prior, rec.Usage.ServedProvider)
	return writeHistoryUsage(ctx, rows, rec.SessionKey, role, usage, rec.Usage.EndedAt)
}

func RecordRouteUsage(ctx context.Context, rows continuity.HistoryRows, rec continuity.RouteUsageRecord) (bool, error) {
	role := HistoryRole(rec.PinRole)
	decided, found, err := rows.Store.Get(ctx, rec.SessionKey, role)
	if err != nil {
		return false, err
	}
	stillDecided := found && routingpolicy.PinMatchesEffectiveStrategy(rows.Strategy, decided) && decided.LastServedModel == rec.DecidedModel && decided.LastTurnEndedAt.Equal(rec.DecidedAt)
	if !stillDecided {
		return false, nil
	}
	usage := rec.Usage
	usage.Strategy = rows.Strategy
	usage.EndedAt = rows.Now()
	usage.ReplacesTurnEndedAt, usage.ReplacesServedModel = rec.DecidedAt, rec.DecidedModel
	usage.ClearPolicyGroup = usage.ServedModel != "" && candidates.BaseModelOf(usage.ServedModel) != candidates.BaseModelOf(rec.DecidedModel)
	err = rows.Store.UpdateUsage(ctx, rec.SessionKey, role, usage)
	if errors.Is(err, sessionpin.ErrUsageSuperseded) {
		return false, nil
	}
	return err == nil, err
}

func upsertHistory(ctx context.Context, rows continuity.HistoryRows, rec continuity.TurnHistoryRecord, prior sessionpin.Pin, provider string) string {
	role := HistoryRole(rec.PinRole)
	downgradeVotes := rec.DowngradeVotes
	if rec.PreserveDowngradeVotes {
		downgradeVotes = prior.ConsecutiveDowngradeVotes
	}
	routingpolicy.NewSessionPins(rows.Store, rows.Now, rows.Strategy).Upsert(ctx, sessionpin.Pin{
		SessionKey:                rec.SessionKey,
		Role:                      role,
		InstallationID:            rec.InstallationID,
		Provider:                  provider,
		Reason:                    historyStoredReason(rec.Fresh, rec.Decision),
		Strategy:                  rows.Strategy,
		PolicyGroup:               historyStoredPolicyGroup(rec, prior),
		ConsecutiveDowngradeVotes: downgradeVotes,
		TurnCount:                 1,
		PinnedUntil:               routingpolicy.PinExpiry(HistoryReason, rows.Now()),
	})
	return role
}

func writeHistoryUsage(ctx context.Context, rows continuity.HistoryRows, sessionKey [sessionpin.SessionKeyLen]byte, role string, usage sessionpin.Usage, endedAt time.Time) bool {
	usage.Strategy = rows.Strategy
	usage.EndedAt = endedAt
	if err := rows.Store.UpdateUsage(ctx, sessionKey, role, usage); err != nil {
		observability.FromContext(ctx).Error("HMM switch-history writeback failed", "err", err)
		return false
	}
	return true
}

const temporaryHistoryReason = "hmm_history_turn_only"

func historyStoredReason(fresh, decision router.Decision) string {
	if decision.Metadata != nil && decision.Metadata.Escalation != nil && decision.Metadata.Escalation.TurnOnlyTarget != "" {
		return temporaryHistoryReason
	}
	if IsDecision(fresh) {
		return fresh.Reason
	}
	if IsDecision(decision) {
		return decision.Reason
	}
	return HistoryReason
}

func historyStoredPolicyGroup(rec continuity.TurnHistoryRecord, prior sessionpin.Pin) string {
	servedModel := candidates.BaseModelOf(cmp.Or(rec.Usage.ServedModel, rec.Decision.Model))
	if servedModel == "" {
		return ""
	}
	if servedModel == candidates.BaseModelOf(rec.Decision.Model) {
		if group := routingpolicy.DecisionPolicyGroup(rec.Decision); group != "" {
			return group
		}
	}
	if servedModel == candidates.BaseModelOf(rec.Fresh.Model) {
		if group := routingpolicy.DecisionPolicyGroup(rec.Fresh); group != "" {
			return group
		}
	}
	if servedModel == candidates.BaseModelOf(cmp.Or(prior.LastServedModel, prior.Model)) {
		return prior.PolicyGroup
	}
	return ""
}
