package proxy

import (
	"strings"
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
	installation := indexReturnedModelNames(routeDecisionAliases)
	claimedBy := make(map[string]string)
	claimedByManyModels := make(map[string]struct{})
	for _, aliases := range gatewayModelAliases {
		for model, name := range aliases {
			addReturnedModelName(claimedBy, claimedByManyModels, strings.TrimSpace(name), model)
		}
	}
	names := make(map[string]map[string]string, len(gatewayModelAliases))
	for provider, aliases := range gatewayModelAliases {
		for model, name := range aliases {
			if !returnableGatewayName(installation, claimedByManyModels, name, model) {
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

func indexReturnableGatewayNames(routeDecisionAliases map[string]string, gatewayModelAliases map[string]map[string]string) returnedModelNameIndex {
	folded := make(map[string]string)
	ambiguousFolded := make(map[string]struct{})
	for _, aliases := range gatewayModelAliases {
		for model, name := range aliases {
			addReturnedModelName(folded, ambiguousFolded, foldRouteDecisionAlias(name), model)
		}
	}
	index := returnedModelNameIndex{exact: make(map[string]string), folded: make(map[string]string)}
	for _, aliases := range returnableGatewayNames(routeDecisionAliases, gatewayModelAliases) {
		for model, name := range aliases {
			name = strings.TrimSpace(name)
			index.exact[name] = model
			if _, ambiguous := ambiguousFolded[foldRouteDecisionAlias(name)]; !ambiguous {
				index.folded[foldRouteDecisionAlias(name)] = model
			}
		}
	}
	return index
}

func returnableGatewayName(installation returnedModelNameIndex, claimedByManyModels map[string]struct{}, name, model string) bool {
	name = strings.TrimSpace(name)
	if _, shared := claimedByManyModels[name]; shared || name == "" || strings.Contains(name, ",") {
		return false
	}
	if other, ok := installation.exact[name]; ok && other != model {
		return false
	}
	if other, ok := installation.folded[foldRouteDecisionAlias(name)]; ok && other != model {
		return false
	}
	canonical, _, known := resolveForceModel(name)
	return !known || canonical == model
}
