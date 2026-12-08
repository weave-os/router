package proxy

import (
	"context"
	"strings"

	"github.com/google/uuid"
	"github.com/tidwall/gjson"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/observability"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/turntype"
	"weave-os/router/internal/routingpolicy"
	"weave-os/router/internal/translate"
)

func weaveAutoBehavesAsModel() string {
	return "claude-opus-5-5"
}

func canonicalBehavesAsCandidate(model string) string {
	model, _ = translate.CanonicalModel(strings.ToLower(strings.TrimSpace(model)))
	_, model = routingpolicy.StripEffortSuffix(model)
	return routingpolicy.FoldModelSpelling(model)
}

func clientPickedBehavesAsModel(ctx context.Context, requestedModel string) bool {
	if !auth.ClientModelPassthroughFrom(ctx) {
		return false
	}
	if mode := auth.RoutingPolicyFrom(ctx).Mode; mode == auth.RoutingPolicyPassthrough || mode == auth.RoutingPolicyAssigned {
		return false
	}
	if _, source := callerRoutingState(ctx); source != callerRoutingSourceClientModel {
		return false
	}
	return canonicalBehavesAsCandidate(requestedModel) == weaveAutoBehavesAsModel()
}

func subagentBehavesAsReroute(ctx context.Context, requestedModel string, turnType turntype.TurnType) bool {
	return turnType == turntype.SubAgentDispatch && clientPickedBehavesAsModel(ctx, requestedModel)
}

func withSubagentBehavesAsRouting(ctx context.Context, requestedModel string, turnType turntype.TurnType) context.Context {
	if !subagentBehavesAsReroute(ctx, requestedModel, turnType) {
		return ctx
	}
	observability.FromContext(ctx).Info("Subagent requested the Weave Auto behavesAs model; routing instead",
		"subagent_behaves_as_routed", true, "model", requestedModel)
	return auth.WithoutClientModelPassthrough(ctx)
}

func newSubagentAwareTurnRoute(ctx context.Context, env *translate.RequestEnvelope, feats translate.RoutingFeatures, req router.Request, installationID uuid.UUID, strategy router.Strategy, subAgentHint string) (context.Context, routingpolicy.TurnRoute) {
	route := newTurnRoute(ctx, env, feats, req.EnabledProviders, installationID, strategy, subAgentHint)
	return withSubagentBehavesAsRouting(ctx, req.RequestedModel, route.TurnType), route
}

func withAdmittedSubagentBehavesAsRouting(ctx context.Context, body []byte, endpoint router.TranslationEndpoint) context.Context {
	requestedModel := gjson.GetBytes(body, "model").String()
	if !clientPickedBehavesAsModel(ctx, requestedModel) {
		return ctx
	}
	var env *translate.RequestEnvelope
	switch endpoint {
	case router.EndpointAnthropicMessages:
		env, _ = translate.ParseAnthropic(body)
	case router.EndpointOpenAIChat:
		env, _ = translate.ParseOpenAI(body)
	default:
	}
	turnType := turntype.MainLoop
	if turntype.IsSubAgent(env, subAgentHintForRequest(ctx, ""), openCodeCaller(requestcontext.ClientIdentityFrom(ctx))) {
		turnType = turntype.SubAgentDispatch
	}
	return withSubagentBehavesAsRouting(ctx, requestedModel, turnType)
}
