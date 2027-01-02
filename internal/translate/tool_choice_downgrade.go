package translate

import "weave-os/router/internal/providers"

const TransformToolChoiceDowngraded = "tool_choice_downgraded"

var openAIForcedToolChoiceLabels = map[string]string{"any": "required", "tool": "function"}

func (e *RequestEnvelope) toolChoiceDowngradeStats(downgradedFrom string) providers.RequestMutationStats {
	if downgradedFrom == "" {
		return providers.RequestMutationStats{}
	}
	if e.format == FormatOpenAI {
		downgradedFrom = openAIForcedToolChoiceLabels[downgradedFrom]
	}
	return providers.RequestMutationStats{Transformations: []providers.RequestTransformation{{
		Code:     TransformToolChoiceDowngraded,
		Action:   providers.TransformationRewritten,
		Severity: providers.TransformationWarn,
		Path:     "tool_choice",
		Reason:   downgradedFrom + "->auto",
	}}}
}
