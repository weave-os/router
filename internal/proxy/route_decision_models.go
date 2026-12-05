package proxy

import (
	"context"
	"errors"

	"weave-os/router/internal/flags"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
)

var errNoRouteDecisionModel = errors.New("no route decision model is allowed for this installation")

func withRouteDecisionModels(ctx context.Context) (context.Context, []string, error) {
	models := router.RouteDecisionModelsFor(requestcontext.RouteDecisionModelAliasesFromContext(ctx), flags.RouteDecisionModelsFrom(ctx))
	effective := router.RouteDecisionModelsAllowedBy(models, allowedModelsForRequest(ctx))
	if len(effective) == 0 {
		return ctx, nil, errNoRouteDecisionModel
	}
	caller, _ := ctx.Value(requestcontext.RequestAllowedModelsContextKey{}).(RequestAllowedModels)
	return context.WithValue(ctx, requestcontext.RequestAllowedModelsContextKey{}, RequestAllowedModels{Requested: models, Effective: effective, Caller: caller.Caller}), models, nil
}
