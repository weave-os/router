package proxy

import (
	"context"
	"fmt"
	"net/http"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
)

type GeminiRouteDecider struct{ s *Service }

func NewGeminiRouteDecider(svc *Service) GeminiRouteDecider { return GeminiRouteDecider{s: svc} }

func (d GeminiRouteDecider) RouteGeminiRequest(ctx context.Context, endpoint router.TranslationEndpoint, body []byte, headers http.Header) (router.RouteResult, error) {
	if endpoint != router.EndpointGeminiGenerate {
		return router.RouteResult{}, fmt.Errorf("%w: unsupported Gemini endpoint %q", router.ErrRouteInputInvalid, endpoint)
	}
	return routeTurnDecision(withoutCodexFundingForGeminiCrossFormat(ctx), d.s, endpoint, body, headers)
}

func restrictToGeminiRouteProviders(enabled, configured map[string]struct{}, crossFormat bool) (map[string]struct{}, error) {
	if crossFormat {
		return enabled, nil
	}
	narrowed := make(map[string]struct{}, 1)
	if _, ok := enabled[providers.ProviderGoogle]; ok {
		narrowed[providers.ProviderGoogle] = struct{}{}
	}
	if len(configuredProviders(narrowed, configured)) == 0 {
		return nil, fmt.Errorf("%w: %w: target family %q", ErrTranslationCompatibleProviderUnavailable, router.ErrTranslationProviderUnavailable, familyName(providers.FamilyGemini))
	}
	return narrowed, nil
}
