package proxy

import (
	"context"
	"maps"
	"net/http"

	"weave-os/router/internal/credentials"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/candidates"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/timing"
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
	stage := timing.PathFrom(ctx).Start(timing.Credentials)
	defer stage.End()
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

func automaticFundedProviders(ctx context.Context, s *Service, req router.Request, headers http.Header, forced bool) map[string]struct{} {
	enabled := req.EnabledProviders
	_, hasPlan := req.PlanProviders[providers.ProviderAnthropic]
	_, hasClaude := enabled[providers.ProviderAnthropic]
	if forced || req.ForceModel != "" || hasPlan || !hasClaude || len(enabled) < 2 || !credentials.PaidCapacityUnfunded(ctx) ||
		!s.anthropicSubscriptionObservedExhausted(ctx, headers) {
		return enabled
	}
	if req.TranslationRequirements.Endpoint != router.EndpointAnthropicMessages {
		headers = nil
	}
	key := credentials.Resolve(credentials.RequestFactsFrom(ctx, headers), providers.ProviderAnthropic, credentials.Suppression{Claude: true}).Credentials
	if credentials.CustomerFunded(key) {
		return enabled
	}
	funded := credentials.UsableBYOKProviders(ctx)
	maps.DeleteFunc(funded, func(provider string, _ struct{}) bool {
		_, on := enabled[provider]
		return !on
	})
	if len(funded) == 0 {
		return enabled
	}
	for model := range s.routableUniverse() {
		if _, blocked := req.Candidates.HardFilterViolation(model); blocked || req.Candidates.AutomaticallyExcludes(model) || !catalog.PermittedBy(req.ProductEligibility, model) {
			continue
		}
		if provider, ok := siblingProvider(model, nil, funded, req.ImageCount); ok && !paidFallbackForbiddenForModelOnProvider(ctx, provider, model) {
			return candidates.WithoutProviders(enabled, []string{providers.ProviderAnthropic})
		}
	}
	return enabled
}

func providersReachableIgnoringSessionStrikeOuts(ctx context.Context, s *Service, surface string, headers http.Header) (map[string]struct{}, error) {
	eligibility, err := requestEligibility(context.WithValue(ctx, SessionDisabledProvidersContextKey{}, []string(nil)), s, surface, headers)
	return eligibility.EnabledProviders, err
}
