package proxy

import (
	"context"

	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/inference"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/continuity"
	"weave-os/router/internal/routingpolicy"
	"weave-os/router/internal/telemetry/turnrecord"
)

func applyServedTurnTelemetry(ctx context.Context, ports continuity.StrategyPorts, tel *turnrecord.InsertTelemetryParams, routeRes routingpolicy.TurnRoute, decision router.Decision, effortServed dispatch.EffortResolution) {
	applyServedGroupTelemetry(ports, ctx, tel, routeRes, decision)
	applyPlannerTelemetry(tel, routeRes)
	applyEffortTelemetry(tel, effortServed)
	applyBlindExperimentTelemetry(ctx, tel, &routeRes)
	applyPolicyPinTelemetry(ctx, tel, decision.Metadata)
	if _, managed := requestcontext.ServingIdentityFromContext(ctx); managed && decision.Metadata != nil {
		tel.ServingRecipe.PolicySHA256 = decision.Metadata.SelectionPolicySHA256
	}
	applySubscriberTelemetry(ctx, tel)
	applyAgreementShadowTelemetry(ports, ctx, tel, routeRes)
	applyOrdinalTailShadowTelemetry(ctx, tel, routeRes)
}

func applyTelemetrySettlement(tel *turnrecord.InsertTelemetryParams, billable bool, settlement subscriberSettlementState) {
	if billable {
		applySubscriberSettlementTelemetry(settlement, tel)
	} else {
		markSubscriberTelemetryUnsettled(tel)
	}
	applyBillingAccountingOutcome(tel, settlement.billing)
}

func applyBillingAccountingOutcome(tel *turnrecord.InsertTelemetryParams, debitResult billingDebitResult) {
	if !debitResult.attempted || debitResult.billed {
		return
	}
	if debitResult.allowanceSettled {
		tel.AccountingOutcome = inference.AccountingOutcomeAllowanceSettled
		return
	}
	tel.AccountingOutcome = inference.AccountingOutcomeUnbilled
}
