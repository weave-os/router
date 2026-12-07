package proxy

import (
	"context"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/conversation"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/turntype"
	"weave-os/router/internal/routingpolicy"
	"weave-os/router/internal/translate"
)

const pickedModelNoticeAdvice = "Pick Weave Auto in `/model` to turn routing back on."

func pickedModelNotice(model string) string {
	return "✦ **Weave Router** · not routing: " + model + " was picked, so it's served as-is. " + pickedModelNoticeAdvice + "\n\n"
}

func pickedModelNoticeDue(ctx context.Context, res routingpolicy.TurnRoute, env *translate.RequestEnvelope, model string, ledger conversation.UserNoticeLedger) bool {
	if !res.CallerModelPassthrough || res.HardPinned || res.SuggestionMode || res.TurnType != turntype.MainLoop || !env.HasTools() || env.TranslationRequirements(router.EndpointAnthropicMessages).StructuredOutput {
		return false
	}
	if _, source := callerRoutingState(ctx); source != callerRoutingSourceClientModel {
		return false
	}
	return !callerModelPassthroughActive(auth.WithoutClientModelPassthrough(ctx)) && !reconnectNudgeEchoed(ctx, pickedModelNoticeAdvice) &&
		!ledger.RecentlyShown(ctx, userNoticeAudience(ctx), conversation.UserNoticePickedModel, model)
}
