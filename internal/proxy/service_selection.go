package proxy

import (
	"context"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/billing"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/routingpolicy"
)

func serviceSelection(ctx context.Context, s *Service, f settlementBillingFacts) *billing.ServiceSelection {
	if !s.billing.CapturesRouterService() {
		return nil
	}
	_, _, source := s.credentialKeyParts(ctx)
	return &billing.ServiceSelection{
		SharedKey:    auth.IsUnidentifiedKeyUser(ctx, requestcontext.APIKeyIDFromContext(ctx)),
		RequestStart: f.requestStart,
		Provider:     f.finalProvider,
		Reason:       f.decision.Reason,
		Automatic: f.routeRes.AutomaticSelection(f.decision, routingpolicy.SelectionContext{
			PolicyPin:    policyPinHonoured(ctx),
			Passthrough:  callerModelPassthroughActive(ctx),
			TaskAssigned: f.taskArm.assigned,
			TaskArm:      f.taskArm.assignment.Arm,
		}),
		Delivered:        f.proxyErr == nil && ctx.Err() == nil,
		CredentialSource: source,
		FundingSource:    credentials.WinningFunding(ctx, source),
		Usage:            f.extractor.UsageFacts(),
	}
}
