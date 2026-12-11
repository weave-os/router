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

type callerSubscriptionHeadersContextKey struct{}

func withCallerSubscriptionHeaders(ctx context.Context, headers http.Header) context.Context {
	if headers == nil {
		return ctx
	}
	logins := http.Header{}
	for _, name := range []string{"Authorization", "X-Api-Key", requestcontext.ChatGPTAccountIDHeader} {
		if v := headers.Get(name); v != "" {
			logins.Set(name, v)
		}
	}
	return context.WithValue(ctx, callerSubscriptionHeadersContextKey{}, logins)
}

func planProvidersForRequest(ctx context.Context, s *Service, headers http.Header) map[string]struct{} {
	if headers == nil {
		headers, _ = ctx.Value(callerSubscriptionHeadersContextKey{}).(http.Header)
	}
	plans := s.credentials.PlanProviders(ctx, headers, s.excludedProvidersForRequest(ctx))
	maps.DeleteFunc(plans, func(provider string, _ struct{}) bool { return !s.supportsSubscriptionTransport(provider) })
	return plans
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
		PlanProviders:     planProvidersForRequest(ctx, s, headers),
	}, nil
}

func providersReachableIgnoringSessionStrikeOuts(ctx context.Context, s *Service, surface string, headers http.Header) (map[string]struct{}, error) {
	eligibility, err := requestEligibility(context.WithValue(ctx, SessionDisabledProvidersContextKey{}, []string(nil)), s, surface, headers)
	return eligibility.EnabledProviders, err
}
