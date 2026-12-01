package proxy

import (
	"context"
	"errors"

	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/candidates"
)

var errNoRouteDecisionModel = errors.New("no route decision model is allowed for this installation")

func withRouteDecisionModels(ctx context.Context) (context.Context, error) {
	effective := router.RouteDecisionModelsAllowedBy(allowedModelsForRequest(ctx))
	if len(effective) == 0 {
		return ctx, errNoRouteDecisionModel
	}
	return context.WithValue(ctx, requestcontext.RequestAllowedModelsContextKey{}, RequestAllowedModels{Requested: router.RouteDecisionModels(), Effective: effective}), nil
}

func routeDecisionModelSet() map[string]struct{} {
	return candidates.ModelSet(router.RouteDecisionModels())
}
