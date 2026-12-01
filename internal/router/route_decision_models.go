package router

var routeDecisionModels = map[string]struct{}{
	"claude-opus-5-5":   {},
	"claude-sonnet-5-5": {},
	"claude-haiku-5-5":  {},
}

func IsRouteDecisionModel(model string) bool {
	_, ok := routeDecisionModels[model]
	return ok
}
