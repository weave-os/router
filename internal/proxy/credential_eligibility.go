package proxy

import (
	"context"
	"maps"
	"net/http"

	"weave-os/router/internal/credentials"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
)

func preferredProviderForRequest(ctx context.Context) string {
	if planHasDedicatedServingPolicy(ctx) {
		return ""
	}
	out, _ := ctx.Value(requestcontext.InstallationPreferredProviderContextKey{}).(string)
	return out
}

func planProvidersForRequest(ctx context.Context, s *Service, headers http.Header) map[string]struct{} {
	plans := s.credentials.PlanProviders(ctx, headers, s.excludedProvidersForRequest(ctx))
	maps.DeleteFunc(plans, func(provider string, _ struct{}) bool { return !s.supportsSubscriptionTransport(provider) })
	return plans
}

func requestEligibility(ctx context.Context, s *Service, surface string, headers http.Header) (credentials.Eligibility, error) {
	plans := planProvidersForRequest(ctx, s, headers)
	enabled := s.enabledProvidersForRequest(ctx, surface, headers)
	if (surface != providers.ProviderGoogle || geminiCrossFormatAllowed(ctx)) && credentials.PaidCapacityUnfunded(ctx) {
		enabled = restrictToCustomerFundedProviders(ctx, headers, enabled)
		if _, plan := plans[providers.ProviderAnthropic]; !plan && len(enabled) > 1 &&
			credentials.UsableBYOK(ctx, providers.ProviderAnthropic) == nil && s.anthropicSubscriptionObservedExhausted(ctx, headers) {
			delete(enabled, providers.ProviderAnthropic)
		}
	}
	enabled, err := credentials.ApplyWeaveCreditsPolicy(ctx, enabled)
	if err != nil {
		return credentials.Eligibility{}, err
	}
	return credentials.Eligibility{
		EnabledProviders:  enabled,
		CustomBindings:    s.customBindingsForRequest(ctx),
		GatewayProviders:  s.gatewayProvidersForRequest(ctx),
		PreferredProvider: preferredProviderForRequest(ctx),
		PlanProviders:     plans,
	}, nil
}

func providersReachableIgnoringSessionStrikeOuts(ctx context.Context, s *Service, surface string, headers http.Header) (map[string]struct{}, error) {
	eligibility, err := requestEligibility(context.WithValue(ctx, SessionDisabledProvidersContextKey{}, []string(nil)), s, surface, headers)
	return eligibility.EnabledProviders, err
}
