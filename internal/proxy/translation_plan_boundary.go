package proxy

import (
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/catalog"
)

func boundaryServableOnProviders(req router.Request, providerSet map[string]struct{}) bool {
	if !req.ProductEligibility.Restricts() || len(req.GatewayProviders) > 0 || len(req.CustomBindings) > 0 {
		return true
	}
	for _, model := range catalog.Models {
		if !catalog.PermittedBy(req.ProductEligibility, model.ID) {
			continue
		}
		for _, binding := range catalog.RoutableBindings(model) {
			if _, ok := providerSet[binding.Provider]; ok {
				return true
			}
		}
	}
	return false
}
