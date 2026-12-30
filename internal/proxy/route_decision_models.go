package proxy

import (
	"context"
	"errors"
	"slices"
	"strings"

	"weave-os/router/internal/flags"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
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
			if model == "" || (!callback && !slices.Contains(caller, model)) {
				continue
			}
		}
		models = append(models, model)
	}
	return models, hasHeaderOnly
}

func withRouteDecisionModels(ctx context.Context, roster map[string]struct{}) (context.Context, []string, error) {
	prior, _ := ctx.Value(requestcontext.RequestAllowedModelsContextKey{}).(RequestAllowedModels)
	models, hasHeaderOnly := routeDecisionModels(ctx, roster, prior.Caller, false)
	effective := router.RouteDecisionModelsAllowedBy(models, allowedModelsForRequest(ctx))
	if len(effective) == 0 {
		return ctx, nil, errNoRouteDecisionModel
	}
	if hasHeaderOnly {
		prior.Caller = effective
		models = effective
	}
	return context.WithValue(ctx, requestcontext.RequestAllowedModelsContextKey{}, RequestAllowedModels{Requested: models, Effective: effective, Caller: prior.Caller}), models, nil
}
