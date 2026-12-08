package proxy

import (
	"context"
	"strings"

	"github.com/google/uuid"
	"github.com/tidwall/gjson"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/observability"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/turntype"
	"weave-os/router/internal/routingpolicy"
	"weave-os/router/internal/translate"
)

func weaveAutoBehavesAsModel() string {
	return routingpolicy.ForceModelAliases["opus"]
}

func canonicalBehavesAsCandidate(model string) string {
	model, _ = translate.CanonicalModel(strings.ToLower(strings.TrimSpace(model)))
	_, model = routingpolicy.StripEffortSuffix(model)
	return routingpolicy.FoldModelSpelling(model)
}

func subagentBehavesAsReroute(ctx context.Context, requestedModel string, turnType turntype.TurnType) bool {
	if turnType != turntype.SubAgentDispatch || !auth.ClientModelPassthroughFrom(ctx) {
		return false
	}
	if requestcontext.ClientIdentityFrom(ctx).ClientApp != requestcontext.ClientAppClaudeCode {
		return false
	}
	if _, source := callerRoutingState(ctx); source != callerRoutingSourceClientModel {
		return false
	}
	if mode := auth.RoutingPolicyFrom(ctx).Mode; mode == auth.RoutingPolicyPassthrough || mode == auth.RoutingPolicyAssigned {
		return false
	}
	return canonicalBehavesAsCandidate(requestedModel) == weaveAutoBehavesAsModel()
}

func withSubagentBehavesAsRouting(ctx context.Context, requestedModel string, turnType turntype.TurnType) context.Context {
	if !subagentBehavesAsReroute(ctx, requestedModel, turnType) {
		return ctx
	}
	observability.FromContext(ctx).Info("Subagent requested the Weave Auto behavesAs model; routing instead",
		"subagent_behaves_as_routed", true, "model", requestedModel)
	return auth.WithoutClientModelPassthrough(ctx)
}

func withSubagentBehavesAsFunding(ctx, admitted context.Context, requestedModel string, route routingpolicy.TurnRoute) context.Context {
	if route.CallerModelPassthrough || !subagentBehavesAsReroute(admitted, requestedModel, route.TurnType) {
		return ctx
	}
	return credentials.FundOnOwnPlan(ctx, route.Decision.Provider)
}

func newSubagentAwareTurnRoute(ctx context.Context, env *translate.RequestEnvelope, feats translate.RoutingFeatures, req router.Request, installationID uuid.UUID, strategy router.Strategy, subAgentHint string) (context.Context, routingpolicy.TurnRoute) {
	route := newTurnRoute(ctx, env, feats, req.EnabledProviders, installationID, strategy, subAgentHint)
	return withSubagentBehavesAsRouting(ctx, req.RequestedModel, route.TurnType), route
}

func withAdmittedSubagentBehavesAsRouting(ctx context.Context, body []byte, endpoint router.TranslationEndpoint) context.Context {
	requestedModel := gjson.GetBytes(body, "model").String()
	if !auth.ClientModelPassthroughFrom(ctx) || canonicalBehavesAsCandidate(requestedModel) != weaveAutoBehavesAsModel() {
		return ctx
	}
	var env *translate.RequestEnvelope
	var err error
	switch endpoint {
	case router.EndpointAnthropicMessages:
		env, err = translate.ParseAnthropic(body)
	case router.EndpointOpenAIChat:
		env, err = translate.ParseOpenAI(body)
	default:
		return ctx
	}
	if err != nil {
		return ctx
	}
	turnType := turntype.Detect(env, env.RoutingFeatures(), subAgentHintForRequest(ctx, ""), openCodeCaller(requestcontext.ClientIdentityFrom(ctx)))
	return withSubagentBehavesAsRouting(ctx, requestedModel, turnType)
}
