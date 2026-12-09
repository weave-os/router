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
	debounced := IsSwitchDebounceReason(rec.PlannerReason)
	var prior sessionpin.Pin
	if !hasUsage || debounced {
		prior = LoadHistory(ctx, rows, rec.SessionKey, rec.PinRole)
	}
	historyProvider := usage.ServedProvider
	if !hasUsage && prior.Provider != "" {
		historyProvider = prior.Provider
	}
	pendingSwitchVotes := 0
	if debounced {
		pendingSwitchVotes = PendingSwitchVotes(prior) + 1
	}
	role = upsertHistory(ctx, rows, rec, historyProvider, pendingSwitchVotes)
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
	role := upsertHistory(ctx, rows, rec, rec.Usage.ServedProvider, PendingSwitchVotes(prior))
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
	err = rows.Store.UpdateUsage(ctx, rec.SessionKey, role, usage)
	if errors.Is(err, sessionpin.ErrUsageSuperseded) {
		return false, nil
	}
	return err == nil, err
}

func upsertHistory(ctx context.Context, rows continuity.HistoryRows, rec continuity.TurnHistoryRecord, provider string, pendingSwitchVotes int) string {
	role := HistoryRole(rec.PinRole)
	routingpolicy.NewSessionPins(rows.Store, rows.Now, rows.Strategy).Upsert(ctx, sessionpin.Pin{
		SessionKey:              rec.SessionKey,
		Role:                    role,
		InstallationID:          rec.InstallationID,
		Provider:                provider,
		Reason:                  historyStoredReason(rec.Fresh, rec.Decision),
		Strategy:                rows.Strategy,
		TurnCount:               1,
		PinnedUntil:             routingpolicy.PinExpiry(HistoryReason, rows.Now()),
		ConsecutiveUpgradeVotes: pendingSwitchVotes,
	})
	return role
}

func PendingSwitchVotes(history sessionpin.Pin) int {
	return history.ConsecutiveUpgradeVotes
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

func historyStoredReason(fresh, decision router.Decision) string {
	if IsDecision(fresh) {
		return fresh.Reason
	}
	if IsDecision(decision) {
		return decision.Reason
	}
	return HistoryReason
}
