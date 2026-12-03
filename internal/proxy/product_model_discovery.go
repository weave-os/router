package proxy

import (
	"context"
	"net/http"
	"sort"
	"strings"

	"weave-os/router/internal/credentials"
	"weave-os/router/internal/ingress"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/subscriptions/entitlement"
)

func isModelDiscoveryRequest(r *http.Request) bool {
	return r.Method == http.MethodGet && (r.URL.Path == "/v1/models" || strings.HasPrefix(r.URL.Path, "/v1/models/"))
}

func writeProductModelDiscovery(ctx context.Context, s *Service, w http.ResponseWriter, r *http.Request) (bool, error) {
	boundary := entitlement.ModelBoundaryFromContext(ctx)
	if !boundary.Restricts() {
		return false, nil
	}
	anthropic := r.Header.Get("anthropic-version") != ""
	surface := providers.ProviderOpenAI
	if anthropic {
		surface = providers.ProviderAnthropic
	}
	ctx = credentials.WithWeaveCreditsFunding(ctx, r.Header)
	eligibility, err := requestEligibility(ctx, s, surface, r.Header)
	if err != nil {
		return true, ingress.WriteProductModelDiscovery(w, r, nil, anthropic)
	}
	providersForCaller, custom := eligibility.EnabledProviders, eligibility.CustomBindings
	excluded := s.excludedModelsForRequest(ctx)
	ids := make([]string, 0)
	for id := range s.routableUniverse() {
		if _, blocked := excluded[id]; blocked || !catalog.PermittedBy(boundary, id) {
			continue
		}
		if _, available := catalog.ResolveBindingWithCustom(id, providersForCaller, custom); available {
			ids = append(ids, id)
		}
	}
	if len(ids) > 0 {
		ids = append(ids, string(router.ModelAutomatic))
	}
	sort.Strings(ids)
	return true, ingress.WriteProductModelDiscovery(w, r, ids, anthropic)
}
