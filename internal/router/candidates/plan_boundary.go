package candidates

import (
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/catalog"
)

func PlanBoundaryServableOn(req router.Request, providerSet map[string]struct{}) bool {
	if !req.ProductEligibility.Restricts() {
		return true
	}
	for _, model := range catalog.Models {
		if catalog.PermittedBy(req.ProductEligibility, model.ID) && len(planBindings(model.ID, req, providerSet)) > 0 {
			return true
		}
	}
	return false
}

func planBindings(id string, req router.Request, providerSet map[string]struct{}) []catalog.IndexedBinding {
	if len(req.GatewayProviders) == 0 {
		return catalog.EnumerateBindingsWithCustom(id, providerSet, req.CustomBindings)
	}
	aliased := make(map[string]struct{}, len(req.CustomBindings[id]))
	for _, provider := range req.CustomBindings[id] {
		_, gateway := req.GatewayProviders[provider]
		_, remaining := providerSet[provider]
		if gateway && remaining {
			aliased[provider] = struct{}{}
		}
	}
	if len(aliased) == 0 {
		return nil
	}
	return catalog.EnumerateBindingsWithCustom(id, aliased, req.CustomBindings)
}
