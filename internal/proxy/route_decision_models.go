package proxy

import (
	"context"
	"errors"
	"maps"
	"slices"

	"weave-os/router/internal/flags"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
)

var errNoRouteDecisionModel = errors.New("no route decision model is allowed for this installation")

func routeDecisionModels(ctx context.Context, roster map[string]struct{}) []string {
	configured := flags.RouteDecisionModelsFrom(ctx)
	if len(configured) == 1 && configured[0] == flags.RouteDecisionModelsAllRosterArms {
		configured = slices.Sorted(maps.Keys(roster))
	}
	return router.RouteDecisionModelsFor(requestcontext.RouteDecisionModelAliasesFromContext(ctx), configured)
}

func withRouteDecisionModels(ctx context.Context, roster map[string]struct{}) (context.Context, []string, error) {
	models := routeDecisionModels(ctx, roster)
	effective := router.RouteDecisionModelsAllowedBy(models, allowedModelsForRequest(ctx))
	if len(effective) == 0 {
		return ctx, nil, errNoRouteDecisionModel
	}
	prior, _ := ctx.Value(requestcontext.RequestAllowedModelsContextKey{}).(RequestAllowedModels)
	return context.WithValue(ctx, requestcontext.RequestAllowedModelsContextKey{}, RequestAllowedModels{Requested: models, Effective: effective, Caller: prior.Caller}), models, nil
}
