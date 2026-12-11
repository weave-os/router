package credentials

import (
	"context"
	"errors"
	"fmt"

	"weave-os/router/internal/billing"
	"weave-os/router/internal/refusal"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/subscriptionlane"
	"weave-os/router/internal/subscriptions/entitlement"
)

var ErrWeaveCreditsDisabled = errors.New("weave credits are disabled and no customer plan or provider key can serve this request")

type UnresolvedCallerWeaveCreditsError struct {
	Plan entitlement.Plan
}

func (e *UnresolvedCallerWeaveCreditsError) Error() string {
	return fmt.Sprintf("weave %s seat identity unresolved: %v", e.Plan, ErrWeaveCreditsDisabled)
}

func (e *UnresolvedCallerWeaveCreditsError) Unwrap() error { return ErrWeaveCreditsDisabled }

func WeaveCreditsDisabledError(ctx context.Context) error {
	if plan, ok := entitlement.UnresolvedCallerPlanFromContext(ctx); ok {
		return &UnresolvedCallerWeaveCreditsError{Plan: plan}
	}
	return ErrWeaveCreditsDisabled
}

func UnresolvedCallerWeaveCreditsMessage(plan entitlement.Plan) string {
	planName := "subscriber"
	switch plan {
	case entitlement.PlanMax:
		planName = "Max"
	case entitlement.PlanBoost:
		planName = "Boost"
	}
	return fmt.Sprintf("Your organization uses a Weave %s plan, but this shared key request did not match a subscriber seat. Pass the X-Weave-User-Email header with your %s seat email or use a personal router key, or allow Weave credits or BYOK provider keys in settings. Provider keys: %s", planName, planName, refusal.ProvidersURL)
}

func CustomerFunded(creds *requestcontext.Credentials) bool {
	if creds == nil || creds.CredentialError != nil || len(creds.APIKey) == 0 {
		return false
	}
	return creds.OAuth || creds.Source == requestcontext.SourceBYOK || creds.Source == requestcontext.SourceClient
}

func CustomerKeyFunded(creds *requestcontext.Credentials) bool {
	return CustomerFunded(creds) && creds.Source == requestcontext.SourceBYOK
}

func UnfundedKeyFunds(ctx context.Context, creds *requestcontext.Credentials) bool {
	return CustomerKeyFunded(creds) && !billing.ByokFeeUnpayable(ctx)
}

type PreferredFundingProviderKey struct{}

func WithPreferredFundingProvider(ctx context.Context, provider string) context.Context {
	return context.WithValue(ctx, PreferredFundingProviderKey{}, provider)
}

func PreferredKeyFunds(ctx context.Context, creds *requestcontext.Credentials, provider string) bool {
	preferred, _ := ctx.Value(PreferredFundingProviderKey{}).(string)
	return preferred != "" && preferred == provider && UnfundedKeyFunds(ctx, creds)
}

func QuotaProofExempt(ctx context.Context, creds *requestcontext.Credentials) bool {
	return creds != nil && creds.OAuth || PaidCapacityUnfunded(ctx) && UnfundedKeyFunds(ctx, creds)
}

func PaidCapacityUnfunded(ctx context.Context) bool {
	return !subscriptionlane.Permits(billing.SubscriptionLaneFromContext(ctx), subscriptionlane.OrganizationCreditsServed)
}
