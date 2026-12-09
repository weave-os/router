package proxy

import (
	"context"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/ingress"
	"weave-os/router/internal/observability"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/turntype"
	"weave-os/router/internal/routingpolicy"
	"weave-os/router/internal/translate"
)

func weaveAutoStandInModel() string {
	return routingpolicy.ForceModelAliases["opus"]
}

func parseMessagesAndClearStandIn(ctx context.Context, s *Service, body []byte) (context.Context, ingress.MessagesRequest, error) {
	parsed, err := s.ingress.Anthropic.ParseMessages(ctx, body)
	if err != nil {
		return ctx, parsed, err
	}
	if !auth.ClientModelPassthroughFrom(ctx) {
		return ctx, parsed, nil
	}
	ctx = clearStandInSubagentPassthrough(ctx, parsed.Envelope)
	if auth.ClientModelPassthroughFrom(ctx) {
		return ctx, parsed, nil
	}
	ctx, err = s.withClassifierInput(ctx, router.StrategyFromContext(ctx), parsed.Body, router.EndpointAnthropicMessages)
	return ctx, parsed, err
}

func clearStandInSubagentPassthrough(ctx context.Context, env *translate.RequestEnvelope) context.Context {
	if env == nil || !auth.ClientModelPassthroughFrom(ctx) {
		return ctx
	}
	if mode := auth.RoutingPolicyFrom(ctx).Mode; mode == auth.RoutingPolicyPassthrough || mode == auth.RoutingPolicyAssigned {
		return ctx
	}
	if _, active := auth.BlindExperimentFrom(ctx); active {
		return ctx
	}
	if env.Model() != weaveAutoStandInModel() || !turntype.IsClaudeCodeSubAgentMarker(env.MetadataUserID(), env.AnthropicBillingHeader()) {
		return ctx
	}
	observability.FromContext(ctx).Debug("Routing Claude Code subagent stand-in model", "model", env.Model())
	return auth.WithoutClientModelPassthrough(ctx)
}
