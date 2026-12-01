package proxy

import (
	"context"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/router/turntype"
	"weave-os/router/internal/routingpolicy"
)

const pickedModelNoticeAdvice = "Pick Weave Auto in `/model` to turn routing back on."

func pickedModelNotice(model string) string {
	return "✦ **Weave Router** · not routing: " + model + " was picked, so it's served as-is. " + pickedModelNoticeAdvice + "\n\n"
}

func pickedModelNoticeDue(ctx context.Context, res routingpolicy.TurnRoute, hasTools bool) bool {
	if !res.CallerModelPassthrough || res.HardPinned || res.SuggestionMode || res.TurnType != turntype.MainLoop || !hasTools {
		return false
	}
	if _, source := callerRoutingState(ctx); source != callerRoutingSourceClientModel {
		return false
	}
	return !auth.RoutingPassthroughFrom(auth.WithoutClientModelPassthrough(ctx)) && !reconnectNudgeEchoed(ctx, pickedModelNoticeAdvice)
}
