package proxy

import (
	"weave-os/router/internal/router"
	"weave-os/router/internal/translate"
)

func routeDecisionEffort(env *translate.RequestEnvelope, caps router.ModelSpec, resolved string) string {
	if resolved != "" {
		return resolved
	}
	intent := env.ReasoningIntent()
	if intent.Kind != translate.ReasoningLevel {
		return ""
	}
	return translate.ClampReasoningLevel(caps, router.CanonicalizeEffort(intent.Level))
}
