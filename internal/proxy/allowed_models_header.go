package proxy

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/observability"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/candidates"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/router/sessionpin"
	"weave-os/router/internal/routingpolicy"
	"weave-os/router/internal/translate"
)

const AllowlistOverrideReasonPrefix = "allowlist_override:"

type RequestAllowedModels struct {
	Requested []string
	Effective []string
	Caller    []string
}

type AllowedModelsHeaderError struct {
	Reason string
}

func (e *AllowedModelsHeaderError) Error() string {
	return fmt.Sprintf("invalid %s header: %s", requestcontext.AllowedModelsHeader, e.Reason)
}

func ParseAllowedModelsHeader(raw string, installationAllowed []string, routeDecisionAliases map[string]string, gatewayModelAliases map[string]map[string]string) (RequestAllowedModels, error) {
	requested := make([]string, 0, 4)
	seen := make(map[string]struct{}, 4)
	fromAlias := returnedModelNameResolver(routeDecisionAliases, gatewayModelAliases)
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		canonical, _, known := resolveForceModel(fromAlias(part))
		if !known {
			return RequestAllowedModels{}, &AllowedModelsHeaderError{Reason: fmt.Sprintf("%q is not a known model", part)}
		}
		if _, dup := seen[canonical]; dup {
			continue
		}
		seen[canonical] = struct{}{}
		requested = append(requested, canonical)
	}
	if len(requested) == 0 {
		return RequestAllowedModels{}, &AllowedModelsHeaderError{Reason: "no models listed"}
	}
	effective := requested
	if len(installationAllowed) > 0 {
		allowed := make(map[string]struct{}, len(installationAllowed))
		for _, m := range installationAllowed {
			allowed[m] = struct{}{}
		}
		effective = make([]string, 0, len(requested))
		for _, m := range requested {
			if _, ok := allowed[m]; ok {
				effective = append(effective, m)
			}
		}
		if len(effective) == 0 {
			return RequestAllowedModels{}, &AllowedModelsHeaderError{
				Reason: fmt.Sprintf("none of %s is on this organization's allowed-model list", strings.Join(requested, ", ")),
			}
		}
	}
	return RequestAllowedModels{Requested: requested, Effective: effective, Caller: requested}, nil
}

type returnedModelNameIndex struct {
	exact  map[string]string
	folded map[string]string
}

func returnedModelNameResolver(routeDecisionAliases map[string]string, gatewayModelAliases map[string]map[string]string) func(string) string {
	installation := indexReturnedModelNames(routeDecisionAliases)
	gatewayNames := indexReturnableGatewayNames(routeDecisionAliases, gatewayModelAliases)
	return func(name string) string {
		key := foldRouteDecisionAlias(name)
		for _, index := range []returnedModelNameIndex{installation, gatewayNames} {
			if model, ok := index.exact[name]; ok {
				return model
			}
			if model, ok := index.folded[key]; ok {
				return model
			}
		}
		return name
	}
}

func indexReturnedModelNames(aliases map[string]string) returnedModelNameIndex {
	index := returnedModelNameIndex{exact: make(map[string]string, len(aliases)), folded: make(map[string]string, len(aliases))}
	ambiguous := make(map[string]struct{})
	ambiguousFolded := make(map[string]struct{})
	for model, alias := range aliases {
		alias = strings.TrimSpace(alias)
		addReturnedModelName(index.exact, ambiguous, alias, model)
		addReturnedModelName(index.folded, ambiguousFolded, foldRouteDecisionAlias(alias), model)
	}
	for name := range ambiguous {
		delete(index.exact, name)
	}
	for key := range ambiguousFolded {
		delete(index.folded, key)
	}
	return index
}

func addReturnedModelName(names map[string]string, ambiguous map[string]struct{}, name, model string) {
	if existing, ok := names[name]; ok && existing != model {
		ambiguous[name] = struct{}{}
	}
	names[name] = model
}

func foldRouteDecisionAlias(name string) string {
	_, name = routingpolicy.StripEffortSuffix(name)
	return routingpolicy.FoldModelSpelling(strings.ToLower(strings.TrimSpace(name)))
}

func requestAllowedModelsFromContext(ctx context.Context) (RequestAllowedModels, bool) {
	v, ok := ctx.Value(requestcontext.RequestAllowedModelsContextKey{}).(RequestAllowedModels)
	return v, ok && len(v.Effective) > 0
}

func requestAllowedModelSet(ctx context.Context) map[string]struct{} {
	ram, ok := requestAllowedModelsFromContext(ctx)
	if !ok {
		return nil
	}
	out := make(map[string]struct{}, len(ram.Effective))
	for _, m := range ram.Effective {
		out[m] = struct{}{}
	}
	return out
}

func modelInRequestSubset(ctx context.Context, model string) bool {
	if !auth.DelegatedModelAllowed(ctx, model) {
		return false
	}
	subset := requestAllowedModelSet(ctx)
	if subset == nil {
		return true
	}
	_, ok := subset[model]
	return ok
}

func allowedModelsForRequest(ctx context.Context) map[string]struct{} {
	scope := auth.DelegatedModelScopeFrom(ctx)
	if planHasDedicatedServingPolicy(ctx) && !subscriptionStateModelsEnabled(ctx) {
		return scope
	}
	allowed := candidates.IntersectAllowed(installationAllowedModelSet(ctx), requestAllowedModelSet(ctx))
	return candidates.IntersectAllowed(allowed, scope)
}

func modelPermittedByAllowlist(ctx context.Context, model string) bool {
	if !auth.DelegatedModelAllowed(ctx, model) {
		return false
	}
	allowed := installationAllowedModelSet(ctx)
	_, ok := allowed[model]
	return allowed == nil || ok
}

func delegatedRouteError(ctx context.Context, model string, routeErr error) error {
	if routeErr == nil && !auth.DelegatedModelAllowed(ctx, model) {
		return dispatch.ErrDelegatedModelNotAllowed
	}
	return routeErr
}

func requestedAllowedModelsForTelemetry(ctx context.Context) []string {
	ram, ok := requestAllowedModelsFromContext(ctx)
	if !ok {
		return nil
	}
	out := append([]string(nil), ram.Requested...)
	sort.Strings(out)
	return out
}

func telemetryDecisionReason(ctx context.Context, reason string) string {
	if _, ok := requestAllowedModelsFromContext(ctx); !ok || routingpolicy.IsUserForcedReason(reason) {
		return reason
	}
	return AllowlistOverrideReasonPrefix + reason
}

func (s *Service) readmitForcedModel(
	ctx context.Context,
	req router.Request,
	env *translate.RequestEnvelope,
	feats translate.RoutingFeatures,
	pin sessionpin.Pin,
) map[string]struct{} {
	excluded := req.Candidates.ExcludedModels
	bypassesAllowlist := len(s.gatewayProvidersForRequest(ctx)) > 0 && !modelPermittedByAllowlist(ctx, pin.Model)
	if !bypassesAllowlist || !callerAllowsModel(ctx, pin.Model) {
		return excluded
	}
	if _, ok := excluded[pin.Model]; !ok {
		return excluded
	}
	if _, ok := s.forcePolicyExcludedModels(ctx)[pin.Model]; ok {
		return excluded
	}
	if candidates.AdvisorRejectsModel(env, pin.Model) {
		return excluded
	}
	if catalog.RequiresSignedToolHistory(pin.Model) && env.HasUnsignedToolCallHistory() {
		return excluded
	}
	outputReserve := contextWindowOutputReserve
	if feats.MaxTokens > outputReserve {
		outputReserve = feats.MaxTokens
	}
	estimate := env.ContextOverflowTokenEstimate()
	if candidates.StripsAnthropicSignatures(pin.Model) {
		estimate -= env.SignatureTokenSavings()
	}
	if estimate+outputReserve > candidates.ContextWindow(pin.Model, pin.Provider) {
		return excluded
	}
	out := make(map[string]struct{}, len(excluded))
	for m := range excluded {
		out[m] = struct{}{}
	}
	delete(out, pin.Model)
	return out
}

func requestAllowedModelsPresent(ctx context.Context) bool {
	_, ok := requestAllowedModelsFromContext(ctx)
	return ok
}

type requestSubsetForcePins struct {
	ctx context.Context
	res *routingpolicy.TurnRoute
}

const forcedPinDropOutsideAllowedModels = "outside_request_allowed_models"
const forcedPinDropOutsideDelegatedScope = "outside_delegated_model_scope"

func callerAllowsModel(ctx context.Context, model string) bool {
	allowed, _ := ctx.Value(requestcontext.RequestAllowedModelsContextKey{}).(RequestAllowedModels)
	return auth.DelegatedModelAllowed(ctx, model) && (len(allowed.Caller) == 0 || slices.Contains(allowed.Caller, model))
}

func (r requestSubsetForcePins) serves(pin sessionpin.Pin) bool {
	if callerAllowsModel(r.ctx, pin.Model) {
		return true
	}
	r.res.ForcedPinDropped = true
	r.res.ForcedPinModel = pin.Model
	reason := forcedPinDropOutsideAllowedModels
	if !auth.DelegatedModelAllowed(r.ctx, pin.Model) {
		reason = forcedPinDropOutsideDelegatedScope
	}
	r.res.ForcedPinDropReason = reason
	observability.FromContext(r.ctx).Info("Forced session pin dropped for this turn", "pin_model", pin.Model, "pin_provider", pin.Provider, "drop_reason", reason)
	return false
}

func (r requestSubsetForcePins) load(pin sessionpin.Pin, found, cleared bool) (sessionpin.Pin, bool, bool) {
	return pin, found && r.serves(pin), cleared
}

func (r requestSubsetForcePins) suppressed(pin sessionpin.Pin, cleared bool) bool {
	return cleared || !r.serves(pin)
}
