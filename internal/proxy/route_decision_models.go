package proxy

import (
	"context"
	"errors"

	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
)

var errNoRouteDecisionModel = errors.New("no route decision model is allowed for this installation")

func withRouteDecisionModels(ctx context.Context) (context.Context, error) {
	allowed := allowedModelsForRequest(ctx)
	var effective []string
	for _, model := range router.RouteDecisionModels() {
		if _, ok := allowed[model]; allowed == nil || ok {
			effective = append(effective, model)
		}
	}
	if len(effective) == 0 {
		return ctx, errNoRouteDecisionModel
	}
	return context.WithValue(ctx, requestcontext.RequestAllowedModelsContextKey{}, RequestAllowedModels{Requested: router.RouteDecisionModels(), Effective: effective}), nil
}

func routeDecisionModelSet() map[string]struct{} {
	set := make(map[string]struct{}, len(router.RouteDecisionModels()))
	for _, model := range router.RouteDecisionModels() {
		set[model] = struct{}{}
	}
	return set
}
