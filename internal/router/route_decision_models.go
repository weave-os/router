package router

var routeDecisionModels = []string{"claude-opus-5-5", "claude-sonnet-5-5", "claude-haiku-5-5"}

func RouteDecisionModels() []string {
	return append([]string(nil), routeDecisionModels...)
}

func IsRouteDecisionModel(model string) bool {
	for _, allowed := range routeDecisionModels {
		if model == allowed {
			return true
		}
	}
	return false
}
