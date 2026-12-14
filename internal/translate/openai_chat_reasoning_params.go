package translate

import (
	"strings"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
)

func resolveReasoningEffortFor(opts EmitOptions) string {
	if opts.ForceEffort != "" {
		return ResolveForceEffort(opts.Capabilities, opts.ForceEffort)
	}
	return opts.ForceReasoningEffort
}

func reasoningEffortAcceptedOnChatCompletions(opts EmitOptions, hasTools bool) bool {
	if strings.HasPrefix(opts.TargetModel, "gpt-5") {
		return false
	}
	if hasTools && providers.IsGateway(opts.TargetProvider) {
		return false
	}
	return true
}

func toolTurnNeedsExplicitEffortNone(opts EmitOptions, hasTools bool) bool {
	return hasTools && opts.TargetProvider == providers.ProviderOpenAI &&
		strings.HasPrefix(opts.TargetModel, "gpt-5.6")
}

func samplersAccepted(opts EmitOptions) bool {
	return !opts.Capabilities.Supports(router.CapReasoning) ||
		!isOpenAIReasoningTarget(opts)
}

func isOpenAIReasoningTarget(opts EmitOptions) bool {
	return opts.TargetProvider == providers.ProviderOpenAI ||
		strings.HasPrefix(opts.TargetModel, "gpt-") || strings.HasPrefix(opts.TargetModel, "o")
}
