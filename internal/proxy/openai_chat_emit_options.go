package proxy

import (
	"context"

	"weave-os/router/internal/router"
	"weave-os/router/internal/routingpolicy"
	"weave-os/router/internal/timing"
	"weave-os/router/internal/translate"
)

func chatEmitOptions(ctx context.Context, s *Service, env *translate.RequestEnvelope, routeRes routingpolicy.TurnRoute, outputReserve int) translate.EmitOptions {
	decision := routeRes.Decision
	return translate.EmitOptions{
		TargetModel:              decision.Model,
		TargetProvider:           decision.Provider,
		Capabilities:             router.Lookup(decision.Model),
		IncludeStreamUsage:       s.usageRequired(),
		SessionAffinity:          sessionAffinityHint(routeRes.SessionKey),
		EnableServerSideFallback: s.rescueConfig.AnthropicServerSideFallbackEnabled(ctx),
		StripThinkingHistory:     routeRes.StripsAllThinkingHistory(),
		ClientEffort:             nativeResponsesEffort(ctx),
		EnableExtendedContext:    shouldEnableExtendedContext(timing.Measure(ctx, timing.RequestAnalysis, env.FullTokenEstimate), outputReserve),
	}
}
