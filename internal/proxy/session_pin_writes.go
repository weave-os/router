package proxy

import (
	"context"
	"time"
	"weave-os/router/internal/observability"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/bandswap"
	"weave-os/router/internal/router/candidates"
	"weave-os/router/internal/router/continuity"
	"weave-os/router/internal/router/sessionpin"
	"weave-os/router/internal/router/turntype"
	"weave-os/router/internal/routingpolicy"

	"github.com/google/uuid"
)

func (s *Service) recordSwitchHistory(ctx context.Context, res routingpolicy.TurnRoute, rec continuity.TurnHistoryRecord) {
	if rec.Usage.ServedModel == "" || res.InstallationID == uuid.Nil || res.SessionKey == ([sessionpin.SessionKeyLen]byte{}) {
		return
	}
	strategy := routingpolicy.StrategyForTurnRoute(res)
	role, usageRecorded := s.strategyPorts.History.RecordTurnHistory(routingpolicy.StrategyContext(ctx, strategy), routingpolicy.NewSessionPins(s.pinStore, s.clock.Now, strategy).HistoryRows(), rec)
	if usageRecorded {
		s.recordTokenizerObservation(ctx, res, role, rec.Usage.ServedProvider, rec.Usage.InputTokens, rec.Usage.CachedWriteTokens, rec.Usage.CachedReadTokens)
	}
}

func recordDecisionHistory(ctx context.Context, ports continuity.StrategyPorts, store sessionpin.Store, now func() time.Time, res routingpolicy.TurnRoute, decision router.Decision) (continuity.TurnHistoryRecord, bool) {
	if store == nil || res.HardPinned || res.CallerModelPassthrough || !isHMMTurn(ports, res) || !sessionpin.Enabled(ctx) {
		return continuity.TurnHistoryRecord{}, false
	}
	strategy := routingpolicy.StrategyForTurnRoute(res)
	rec := switchHistoryRecord(res, sessionpin.Usage{ServedModel: decision.ServedIdentity(), ServedProvider: decision.Provider, EndedAt: now().Truncate(time.Microsecond)})
	return rec, ports.History.RecordDecisionHistory(routingpolicy.StrategyContext(ctx, strategy), routingpolicy.NewSessionPins(store, now, strategy).HistoryRows(), rec)
}

func switchHistoryRecord(res routingpolicy.TurnRoute, served sessionpin.Usage) continuity.TurnHistoryRecord {
	served.PriorServedModel = res.PriorServedModel
	served.SessionEverSwitched = res.SessionEverSwitched
	served.PromptTokens = servedPromptTokens(served.ServedProvider, served.InputTokens, served.CachedReadTokens, served.CachedWriteTokens)
	served.MessageCount = res.CacheShape().MessageCount
	served.CacheWriteTTL = res.CacheShape().CacheWriteTTL
	return continuity.TurnHistoryRecord{
		SessionKey:             res.SessionKey,
		InstallationID:         res.InstallationID,
		PinRole:                res.PinRole,
		Fresh:                  res.Fresh,
		Decision:               res.Decision,
		Usage:                  served,
		DowngradeVotes:         res.DowngradeVotes(),
		PreserveDowngradeVotes: res.PreserveDowngradeVotes(),
	}
}

func (s *Service) bandSwapServed(ctx context.Context, turnType turntype.TurnType, pin sessionpin.Pin, fresh router.Decision, req router.Request) router.Decision {
	anchor := pin.Decision()
	if s.bandSwap == nil || pin.PairedModel == "" || turnType != turntype.MainLoop {
		return anchor
	}
	if fresh.Metadata == nil || len(fresh.Metadata.Embedding) != bandswap.EmbedDim {
		return anchor
	}
	action, band, ok := s.bandSwap.PredictBand(fresh.Metadata.Embedding)
	if !ok {
		return anchor
	}
	served := candidates.BandSwapTarget(pin, band)
	if served.Model != pin.Model {
		eligibility := candidates.BandSwapEligibility{
			Available:        s.routing.AvailableModels(),
			Excluded:         req.Candidates.ExcludedModels,
			EnabledProviders: req.EnabledProviders,
			HasImages:        req.HasImages,
			ImageCount:       req.ImageCount,
		}
		if !eligibility.Admits(served) ||
			candidates.ModelInSet(req.Candidates.ExcludedModels, served.Model) ||
			candidates.AutomaticallyDisabled(req, served.Model) ||
			!candidates.AutomaticPinModelPermitted(req, served.Model) ||
			!modelInRequestSubset(ctx, served.Model) {
			return anchor
		}
		if candidates.ModelInSet(s.globalAutomaticExcludedModels(ctx), served.Model) {
			return anchor
		}
		if !s.engine.Clients().Has(served.Provider) {
			return anchor
		}
	}
	observability.FromContext(ctx).Info("band swap served",
		"predicted_action", action,
		"band", band,
		"served_model", served.Model,
		"served_provider", served.Provider,
		"anchor_model", pin.Model,
		"paired_model", pin.PairedModel,
	)
	return served
}

func isAuthoritativePinHoldMismatch(res routingpolicy.TurnRoute, served router.Decision) bool {
	if served.Metadata != nil {
		return false
	}
	switch routingpolicy.AuthoritativePinTier(res.PinTier) {
	case routingpolicy.PinTierAuthoritativeExcludedPin,
		routingpolicy.PinTierAuthoritativeUpgradeConfidenceLow,
		routingpolicy.PinTierAuthoritativeDowngradeConfidenceLow,
		routingpolicy.PinTierAuthoritativeDowngradeHysteresis:
		return true
	default:
		return false
	}
}
