package proxy

import (
	"context"

	"weave-os/router/internal/flags"
	"weave-os/router/internal/router"
	"weave-os/router/internal/routingpolicy"
	"weave-os/router/internal/translate"
)

func messagesEmitOptions(ctx context.Context, s *Service, body []byte, env *translate.RequestEnvelope, routeRes routingpolicy.TurnRoute, outputReserve int) translate.EmitOptions {
	return translate.EmitOptions{
		TargetModel:                       routeRes.Decision.Model,
		TargetProvider:                    routeRes.Decision.Provider,
		Capabilities:                      router.Lookup(routeRes.Decision.Model),
		IncludeStreamUsage:                s.usageRequired(),
		SessionAffinity:                   sessionAffinityHint(routeRes.SessionKey),
		ModelSwitched:                     routeRes.ModelSwitched(),
		StripThinkingHistory:              routeRes.StripThinkingBlocks,
		EnableExtendedContext:             shouldEnableExtendedContext(env.FullTokenEstimate(), outputReserve),
		EnableServerSideFallback:          serverSideFallbackEnabled(ctx, s.rescueConfig.AnthropicServerSideFallbackEnabled(ctx)),
		KeepCrossVendorOrchestrationTools: flags.BoolOr(ctx, flags.KeyCCOrchToolsCrossVendor, s.ingress.CCOrchToolsCrossVendor),
		KeepCrossVendorTaskTools:          s.ingress.TaskToolsCrossVendor(ctx),
		AppendAutonomySystem:              s.autonomySystemAppendApplies(ctx, body, env, routeRes.TurnType),
		AppendWorkspaceSystem:             s.workspaceSystemAppendApplies(ctx, body, env, routeRes.TurnType),
	}
}
