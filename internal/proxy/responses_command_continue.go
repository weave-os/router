package proxy

import (
	"context"

	"weave-os/router/internal/conversation"
	"weave-os/router/internal/observability"
	"weave-os/router/internal/translate"
)

func continueAfterCommand(ctx context.Context, outcome conversation.CommandOutcome) (context.Context, string, bool) {
	if !outcome.ForceModelContinued {
		return ctx, outcome.AgentForceModel, outcome.BodyChanged
	}
	if native, ok := stripNativeResponsesCommand(ctx, ctx.Value(nativeResponsesBodyContextKey{})); ok {
		ctx = context.WithValue(ctx, nativeResponsesBodyContextKey{}, native)
	}
	if codex, ok := stripNativeResponsesCommand(ctx, ctx.Value(codexResponsesBodyContextKey{})); ok {
		ctx = context.WithValue(ctx, codexResponsesBodyContextKey{}, codex)
	}
	return ctx, outcome.AgentForceModel, true
}

func stripNativeResponsesCommand(ctx context.Context, value any) ([]byte, bool) {
	native, ok := value.([]byte)
	if !ok || len(native) == 0 {
		return nil, false
	}
	stripped, err := translate.StripTrailingCommandFromResponsesInput(native)
	if err != nil {
		observability.FromContext(ctx).Warn("Failed to strip router command from native Responses body", "err", err)
		return nil, false
	}
	return stripped, true
}
