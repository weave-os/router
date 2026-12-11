package router

import (
	"maps"
	"slices"
)

func RouteDecisionModelsAllowedBy(models []string, allowed map[string]struct{}) []string {
	var effective []string
	for _, model := range models {
		if _, ok := allowed[model]; allowed == nil || ok {
			effective = append(effective, model)
		}
	}
	return effective
}

func RouteDecisionModelsFor(aliases map[string]string, configured []string, roster map[string]struct{}) []string {
	if len(aliases) > 0 {
		return slices.Sorted(maps.Keys(aliases))
	}
	if len(configured) > 0 {
		return append([]string(nil), configured...)
	}
	return slices.Sorted(maps.Keys(roster))
}
