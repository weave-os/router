package proxy

import (
	"context"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/observability"
	"weave-os/router/internal/router/turntype"
	"weave-os/router/internal/translate"
)

// Keep this equal to behavesAs in CLAUDE_WEAVE_AUTO_OPTION in install/install.sh
// and in the Weave Auto option in install/npm/windows.js.
const weaveAutoStandInModel = "claude-opus-5-5"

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
	if env.Model() != weaveAutoStandInModel || !turntype.IsClaudeCodeSubAgentMarker(env.MetadataUserID(), env.AnthropicBillingHeader()) {
		return ctx
	}
	observability.FromContext(ctx).Debug("Routing Claude Code subagent stand-in model", "model", env.Model())
	return auth.WithoutClientModelPassthrough(ctx)
}
