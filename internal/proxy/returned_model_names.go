package proxy

import (
	"strings"

	"weave-os/router/internal/router"
)

func CompactRouteModelName(routeDecisionAliases map[string]string, gatewayModelAliases map[string]map[string]string, provider, model string) string {
	if name, ok := routeDecisionAliases[model]; ok {
		return name
	}
	if name, ok := returnableGatewayNames(routeDecisionAliases, gatewayModelAliases)[provider][model]; ok {
		return name
	}
	return model
}

func returnableGatewayNames(routeDecisionAliases map[string]string, gatewayModelAliases map[string]map[string]string) map[string]map[string]string {
	claimedBy := make(map[string]string)
	ambiguous := make(map[string]struct{})
	claim := func(name, model string) {
		key := foldRouteDecisionAlias(name)
		if existing, ok := claimedBy[key]; ok && existing != model {
			ambiguous[key] = struct{}{}
		}
		claimedBy[key] = model
	}
	for model, name := range routeDecisionAliases {
		claim(name, model)
	}
	for _, aliases := range gatewayModelAliases {
		for model, name := range aliases {
			claim(name, model)
		}
	}
	names := make(map[string]map[string]string, len(gatewayModelAliases))
	for provider, aliases := range gatewayModelAliases {
		for model, name := range aliases {
			if _, claimedByManyModels := ambiguous[foldRouteDecisionAlias(name)]; claimedByManyModels || !returnableGatewayName(name, model) {
				continue
			}
			if names[provider] == nil {
				names[provider] = make(map[string]string, len(aliases))
			}
			names[provider][model] = name
		}
	}
	return names
}

func returnableGatewayName(name, model string) bool {
	name = strings.TrimSpace(name)
	if name == "" || strings.Contains(name, ",") || router.IsRoutingModel(name) {
		return false
	}
	canonical, _, known := resolveForceModel(name)
	return !known || canonical == model
}
