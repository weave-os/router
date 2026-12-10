package translate

import (
	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
)

const TransformToolChoiceDowngraded = "tool_choice_downgraded"

func (e *RequestEnvelope) toolChoiceDowngradeStats(capabilities router.ModelSpec) providers.RequestMutationStats {
	if !capabilities.Supports(router.CapAutoToolChoiceOnly) {
		return providers.RequestMutationStats{}
	}
	forced := e.forcedToolChoiceLabel()
	if forced == "" {
		return providers.RequestMutationStats{}
	}
	return providers.RequestMutationStats{Transformations: []providers.RequestTransformation{{
		Code:     TransformToolChoiceDowngraded,
		Action:   providers.TransformationRewritten,
		Severity: providers.TransformationWarn,
		Path:     "tool_choice",
		Reason:   forced + "->auto",
	}}}
}

var forcedToolChoiceLabels = map[Format]map[toolChoiceKind]string{
	FormatAnthropic: {toolChoiceRequired: "any", toolChoiceNamed: "tool"},
	FormatOpenAI:    {toolChoiceRequired: "required", toolChoiceNamed: "function"},
}

func (e *RequestEnvelope) forcedToolChoiceLabel() string {
	var kind toolChoiceKind
	switch e.format {
	case FormatAnthropic:
		kind, _ = anthropicToolChoice(e.body)
	case FormatOpenAI:
		kind, _ = openAIToolChoice(e.body)
	default:
		return ""
	}
	return forcedToolChoiceLabels[e.format][kind]
}
