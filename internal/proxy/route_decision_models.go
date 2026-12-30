package proxy

import (
	"context"
	"errors"
	"slices"
	"strings"

	"weave-os/router/internal/flags"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/candidates"
)

var errNoRouteDecisionModel = errors.New("no route decision model is allowed for this installation")

func routeDecisionModels(ctx context.Context, roster map[string]struct{}, explicitIDs []string) (models, optedIn []string, hasHeaderOnly bool) {
	entries := router.RouteDecisionModelsFor(requestcontext.RouteDecisionModelAliasesFromContext(ctx), flags.RouteDecisionModelsFrom(ctx), roster)
	models = make([]string, 0, len(entries))
	for _, entry := range entries {
		model, headerOnly := strings.CutPrefix(entry, flags.RouteDecisionHeaderPrefix)
		if headerOnly {
			hasHeaderOnly = true
			if !slices.Contains(explicitIDs, model) {
				continue
			}
			optedIn = append(optedIn, model)
		}
		models = append(models, model)
	}
	return models, optedIn, hasHeaderOnly
}

func withRouteDecisionModels(ctx context.Context, roster map[string]struct{}) (context.Context, []string, error) {
	prior, _ := ctx.Value(requestcontext.RequestAllowedModelsContextKey{}).(RequestAllowedModels)
	allowed := allowedModelsForRequest(ctx)
	explicitIDs := router.RouteDecisionModelsAllowedBy(prior.explicitCatalogIDs, allowed)
	models, optedIn, hasHeaderOnly := routeDecisionModels(ctx, roster, explicitIDs)
	if hasHeaderOnly {
		models = router.RouteDecisionModelsAllowedBy(models, candidates.ModelSet(prior.Caller))
		prior.Caller = models
	}
	effective := router.RouteDecisionModelsAllowedBy(models, allowed)
	if len(effective) == 0 {
		return ctx, nil, errNoRouteDecisionModel
	}
	subset := RequestAllowedModels{Requested: models, Effective: effective, Caller: prior.Caller, explicitCatalogIDs: optedIn}
	return context.WithValue(ctx, requestcontext.RequestAllowedModelsContextKey{}, subset), models, nil
}
