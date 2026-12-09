package router

import "slices"

var defaultRouteDecisionModels = []string{"claude-opus-5-5", "claude-sonnet-5-5", "claude-haiku-5-5"}

func RouteDecisionModels(configured []string) []string {
	if len(configured) == 0 {
		configured = defaultRouteDecisionModels
	}
	return append([]string(nil), configured...)
}

func RouteDecisionRosterModels(roster map[string]struct{}) []string {
	models := make([]string, 0, len(roster))
	for model := range roster {
		models = append(models, model)
	}
	slices.Sort(models)
	return models
}

func RouteDecisionModelsAllowedBy(models []string, allowed map[string]struct{}) []string {
	var effective []string
	for _, model := range models {
		if _, ok := allowed[model]; allowed == nil || ok {
			effective = append(effective, model)
		}
	}
	return effective
}

func RouteDecisionModelsFor(aliases map[string]string, configured []string) []string {
	if len(aliases) == 0 {
		return RouteDecisionModels(configured)
	}
	models := make([]string, 0, len(aliases))
	for model := range aliases {
		models = append(models, model)
	}
	slices.Sort(models)
	return models
}
