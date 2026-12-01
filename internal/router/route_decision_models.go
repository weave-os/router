package router

var defaultRouteDecisionModels = []string{"claude-opus-5-5", "claude-sonnet-5-5", "claude-haiku-5-5"}

func RouteDecisionModels(configured []string) []string {
	if len(configured) == 0 {
		configured = defaultRouteDecisionModels
	}
	return append([]string(nil), configured...)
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
