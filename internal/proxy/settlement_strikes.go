package proxy

import (
	"context"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/sessionpin"
	"weave-os/router/internal/routingpolicy"
	"weave-os/router/internal/telemetry/respobserve"

	"github.com/google/uuid"
)

type settlementStrikeFacts struct {
	run                        bool
	strategy                   router.Strategy
	installationID             uuid.UUID
	routeRes                   routingpolicy.TurnRoute
	decision                   router.Decision
	stickyHit                  bool
	proxyErr                   error
	committed                  bool
	finalProvider              string
	siblingRescueRan           bool
	primaryModelRescueRan      bool
	headerTimeoutStrikeRan     bool
	primaryFailureErr          error
	rescuedPrimaryErr          error
	primaryDecision            router.Decision
	rescuedPrimary             router.Decision
	subscriptionArmFailureErr  error
	deadArmRejected            bool
	baselineAttempted          bool
	overloadFirst              bool
	includeStrikeRescuedModels bool
	includeEvictPin            bool
	includeExpireDeadArm       bool
	includeExpireSubscription  bool
	stallOverwriteDemotion     bool
	repinRefusalObs            *respobserve.RefusalObserver
}

func strikeSettlementArms(ctx context.Context, s *Service, f settlementStrikeFacts) []any {
	armDemoted := ""
	var armDemotionReason sessionpin.DemotionReason
	rescuedArmDemoted := ""
	var rescuedArmDemotionReason sessionpin.DemotionReason
	if !f.run {
		return armStrikeLogFieldsWithPrimaryReason(armDemoted, armDemotionReason, rescuedArmDemoted, rescuedArmDemotionReason)
	}
	target := routingpolicy.SessionTarget{Strategy: f.strategy, InstallationID: f.installationID, SessionKey: f.routeRes.SessionKey}
	role := stickyStateRole(f.routeRes)
	disableOverload := func() {
		if !f.baselineAttempted {
			s.maybeDisableProviderAfterOverload(ctx, f.stickyHit, f.proxyErr, f.finalProvider, f.decision.Reason, target, role, f.routeRes.PinRole)
		}
	}
	if f.overloadFirst {
		disableOverload()
	}
	if f.includeEvictPin {
		s.maybeEvictPinAfterUpstreamErr(ctx, f.stickyHit, f.proxyErr, f.decision.Reason, target, role)
	}
	armDemoted = s.maybeDemoteArmAfterCommittedStreamFailure(ctx, f.committed, f.routeRes.HardPinned, f.proxyErr, f.decision.Model, f.decision.Reason, target, role, f.routeRes.PinRole)
	if armDemoted != "" {
		armDemotionReason = sessionpin.DemotionReasonCommittedStreamFailure
	}
	if providers.IsResponseHeaderTimeout(f.primaryFailureErr) && (f.primaryModelRescueRan || f.proxyErr != nil) {
		rescuedArmDemoted, rescuedArmDemotionReason = s.maybeStrikeArmAfterRescuedFailure(ctx, f.headerTimeoutStrikeRan, f.routeRes.HardPinned, f.primaryFailureErr, f.primaryDecision, target, role, f.routeRes.PinRole)
	} else {
		rescuedArmDemoted, rescuedArmDemotionReason = s.maybeStrikeArmAfterRescuedFailure(ctx, f.siblingRescueRan, f.routeRes.HardPinned, f.rescuedPrimaryErr, f.rescuedPrimary, target, role, f.routeRes.PinRole)
	}
	if f.includeStrikeRescuedModels {
		s.strikeRescuedModelsForTurn(ctx, f.proxyErr, f.decision, f.routeRes.HardPinned, f.routeRes.SessionKey, role, f.routeRes.PinRole)
	}
	if f.proxyErr != nil {
		unrescuedStallDemoted := s.maybeDemoteArmAfterUnrescuedStall(ctx, f.siblingRescueRan, f.committed, f.routeRes.HardPinned, f.subscriptionArmFailureErr, f.primaryDecision, target, role, f.routeRes.PinRole)
		if unrescuedStallDemoted != "" && (f.stallOverwriteDemotion || armDemoted == "") {
			armDemoted = unrescuedStallDemoted
			armDemotionReason = sessionpin.DemotionReasonUnrescuedStall
		}
	}
	if f.includeExpireDeadArm {
		s.maybeExpireDeadArmPin(ctx, f.strategy, f.deadArmRejected, f.decision.Reason, f.installationID, f.routeRes.SessionKey, role)
	}
	if f.includeExpireSubscription {
		s.maybeExpireSubscriptionArmPin(ctx, f.strategy, f.subscriptionArmFailureErr, f.decision.Reason, f.installationID, f.routeRes.SessionKey, role)
	}
	if !f.overloadFirst {
		disableOverload()
	}
	if f.repinRefusalObs != nil {
		s.maybeRepinOnRefusal(ctx, f.strategy, f.repinRefusalObs, f.routeRes.SessionKey, role, f.decision)
	}
	return armStrikeLogFieldsWithPrimaryReason(armDemoted, armDemotionReason, rescuedArmDemoted, rescuedArmDemotionReason)
}
