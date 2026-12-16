package proxy

import (
	"context"
	"net/http"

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
			ForcedCluster: f.forcedCluster,
			PolicyPin:     policyPinHonoured(ctx),
			Passthrough:   callerModelPassthroughActive(ctx),
			TaskAssigned:  f.taskArm.assigned,
			TaskArm:       f.taskArm.assignment.Arm,
		}),
		Delivered:        f.deliveryConfirmed(ctx),
		CredentialSource: source,
		FundingSource:    credentials.WinningFunding(ctx, source),
		Usage:            f.extractor.UsageFacts(),
	}
}

func (f settlementBillingFacts) deliveryConfirmed(ctx context.Context) bool {
	if f.proxyErr != nil || ctx.Err() != nil {
		return false
	}
	if buffer, ok := f.responseWriter.(*responseCostBuffer); ok {
		if buffer.FlushToClient() != nil || buffer.body.Len() == 0 || buffer.status < http.StatusOK || buffer.status >= http.StatusMultipleChoices {
			return false
		}
	}
	if deferred := deferredCallLogFrom(ctx); deferred != nil && deferred.finalizeResponse != nil {
		if deferred.finalizeResponse() != nil {
			return false
		}
	}
	return ctx.Err() == nil
}
