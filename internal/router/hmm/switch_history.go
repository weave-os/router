package hmm

import (
	"context"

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
	historyProvider := usage.ServedProvider
	if !hasUsage {
		if prior := LoadHistory(ctx, rows, rec.SessionKey, rec.PinRole); prior.Provider != "" {
			historyProvider = prior.Provider
		}
	}
	role = upsertHistory(ctx, rows, rec, historyProvider)
	if !hasUsage {
		return role, false
	}
	writeHistoryUsage(ctx, rows, rec.SessionKey, role, usage)
	return role, true
}

func RecordDecisionHistory(ctx context.Context, rows continuity.HistoryRows, rec continuity.TurnHistoryRecord) {
	if rec.Usage.ServedModel == "" || rec.InstallationID == uuid.Nil || rec.SessionKey == ([sessionpin.SessionKeyLen]byte{}) {
		return
	}
	usage := rec.Usage
	if prior := LoadHistory(ctx, rows, rec.SessionKey, rec.PinRole); priorServedBase(prior) == candidates.BaseModelOf(usage.ServedModel) {
		usage.InputTokens = prior.LastInputTokens
		usage.CachedReadTokens = prior.LastCachedReadTokens
		usage.CachedWriteTokens = prior.LastCachedWriteTokens
		usage.OutputTokens = prior.LastOutputTokens
		usage.PromptTokens = routingpolicy.PriorPromptTokens(prior)
		usage.OutputLimitReached = candidates.MaxedOutServedModel(prior) != ""
	}
	role := upsertHistory(ctx, rows, rec, rec.Usage.ServedProvider)
	writeHistoryUsage(ctx, rows, rec.SessionKey, role, usage)
}

func upsertHistory(ctx context.Context, rows continuity.HistoryRows, rec continuity.TurnHistoryRecord, provider string) string {
	role := HistoryRole(rec.PinRole)
	routingpolicy.NewSessionPins(rows.Store, rows.Now, rows.Strategy).Upsert(ctx, sessionpin.Pin{
		SessionKey:     rec.SessionKey,
		Role:           role,
		InstallationID: rec.InstallationID,
		Provider:       provider,
		Reason:         historyStoredReason(rec.Fresh, rec.Decision),
		Strategy:       rows.Strategy,
		TurnCount:      1,
		PinnedUntil:    routingpolicy.PinExpiry(HistoryReason, rows.Now()),
	})
	return role
}

func writeHistoryUsage(ctx context.Context, rows continuity.HistoryRows, sessionKey [sessionpin.SessionKeyLen]byte, role string, usage sessionpin.Usage) {
	usage.Strategy = rows.Strategy
	usage.EndedAt = rows.Now()
	if err := rows.Store.UpdateUsage(ctx, sessionKey, role, usage); err != nil {
		observability.FromContext(ctx).Error("HMM switch-history writeback failed", "err", err)
	}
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

func priorServedBase(prior sessionpin.Pin) string {
	if prior.LastServedModel != "" {
		return candidates.BaseModelOf(prior.LastServedModel)
	}
	return candidates.BaseModelOf(prior.Model)
}
