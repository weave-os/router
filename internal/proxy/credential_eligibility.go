package proxy

import (
	"context"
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

func requestEligibility(ctx context.Context, s *Service, surface string, headers http.Header) (credentials.Eligibility, error) {
	enabled := s.enabledProvidersForRequest(ctx, surface, headers)
	if (surface != providers.ProviderGoogle || geminiCrossFormatAllowed(ctx)) && credentials.PaidCapacityUnfunded(ctx) {
		enabled = restrictToCustomerFundedProviders(ctx, headers, enabled)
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
		PlanProviders:     s.credentials.PlanProviders(ctx, s.excludedProvidersForRequest(ctx)),
	}, nil
}

func providersReachableIgnoringSessionStrikeOuts(ctx context.Context, s *Service, surface string, headers http.Header) (map[string]struct{}, error) {
	eligibility, err := requestEligibility(context.WithValue(ctx, SessionDisabledProvidersContextKey{}, []string(nil)), s, surface, headers)
	return eligibility.EnabledProviders, err
}
