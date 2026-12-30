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

func routeDecisionModels(ctx context.Context, roster map[string]struct{}, caller []string, callback bool) ([]string, bool) {
	entries := router.RouteDecisionModelsFor(requestcontext.RouteDecisionModelAliasesFromContext(ctx), flags.RouteDecisionModelsFrom(ctx), roster)
	models := make([]string, 0, len(entries))
	hasHeaderOnly := false
	for _, entry := range entries {
		model, headerOnly := strings.CutPrefix(entry, flags.RouteDecisionHeaderPrefix)
		if headerOnly {
			hasHeaderOnly = true
			if !callback && !slices.Contains(caller, model) {
				continue
			}
		}
		models = append(models, model)
	}
	return models, hasHeaderOnly
}

func withRouteDecisionModels(ctx context.Context, roster map[string]struct{}) (context.Context, []string, error) {
	prior, _ := ctx.Value(requestcontext.RequestAllowedModelsContextKey{}).(RequestAllowedModels)
	allowed := allowedModelsForRequest(ctx)
	optedIn := router.RouteDecisionModelsAllowedBy(prior.explicitCatalogIDs, allowed)
	models, hasHeaderOnly := routeDecisionModels(ctx, roster, optedIn, false)
	if hasHeaderOnly {
		models = router.RouteDecisionModelsAllowedBy(models, candidates.ModelSet(prior.Caller))
		prior.Caller = models
	}
	effective := router.RouteDecisionModelsAllowedBy(models, allowed)
	if len(effective) == 0 {
		return ctx, nil, errNoRouteDecisionModel
	}
	return context.WithValue(ctx, requestcontext.RequestAllowedModelsContextKey{}, RequestAllowedModels{Requested: models, Effective: effective, Caller: prior.Caller}), models, nil
}
