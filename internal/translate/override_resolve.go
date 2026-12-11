package translate

import (
	"fmt"
	"slices"

	"weave-os/router/internal/router"

	"github.com/tidwall/gjson"
)

func emitOpenAIWithModelOverride(e *RequestEnvelope, opts EmitOptions) ([]byte, error) {
	model, err := newObjectModel(e.body)
	if err != nil {
		return nil, fmt.Errorf("parse request object: %w", err)
	}
	ov := resolveOpenAIOverrides(model, e, opts)
	return e.emitChatWithClampedToolCallIDs(ov, model)
}

func openAICompatRejectedKeys(model *objectModel, opts EmitOptions) []string {
	var rejectedKeys []string
	if opts.Capabilities.Supports(router.CapReasoning) {
		for _, key := range []string{"presence_penalty", "frequency_penalty"} {
			if model.has(key) {
				rejectedKeys = append(rejectedKeys, key)
			}
		}
	}
	if opts.Capabilities.Supports(router.CapRejectsStopSequences) && model.has("stop") {
		rejectedKeys = append(rejectedKeys, "stop")
	}
	return rejectedKeys
}

func resolveOpenAIOverrides(model *objectModel, e *RequestEnvelope, opts EmitOptions) EmitOverrides {
	ov := EmitOverrides{
		Model: opts.TargetModel,
	}

	ov.DeleteKeys = append(ov.DeleteKeys, "thinking")

	if model.has("reasoning_effort") &&
		(!opts.Capabilities.Supports(router.CapReasoning) ||
			!reasoningEffortAcceptedOnChatCompletions(opts, model.hasNonEmptyArray("tools"))) {
		ov.DeleteKeys = append(ov.DeleteKeys, "reasoning_effort")
	}

	supportsReasoning := opts.Capabilities.Supports(router.CapReasoning)
	ov.DeleteKeys = append(ov.DeleteKeys, openAICompatRejectedKeys(model, opts)...)

	if !samplersAccepted(opts) {
		for _, key := range []string{"temperature", "top_p"} {
			if model.has(key) {
				ov.DeleteKeys = append(ov.DeleteKeys, key)
			}
		}
	}

	hasMaxTokens := model.has("max_tokens")
	hasMaxComp := model.has("max_completion_tokens")

	if hasMaxTokens && supportsReasoning {
		if !hasMaxComp {
			val := model.get("max_tokens").Int()
			ov.SetMaxCompletionTokens = &val
		}
		ov.DeleteKeys = append(ov.DeleteKeys, "max_tokens")
	}

	tokenCap := modelOutputTokenLimit(opts.TargetModel)
	maxTokensDeleted := hasMaxTokens && supportsReasoning
	if hasMaxTokens && !maxTokensDeleted {
		ov.ClampMaxTokensKey = "max_tokens"
		ov.ClampMaxTokensValue = tokenCap
	}
	if hasMaxComp || ov.SetMaxCompletionTokens != nil {
		ov.ClampMaxCompTokensValue = tokenCap
	}

	if !hasMaxTokens && !hasMaxComp {
		if supportsReasoning {
			ov.DefaultMaxTokensKey = "max_completion_tokens"
		} else {
			ov.DefaultMaxTokensKey = "max_tokens"
		}
		imgBytes, imgCount := e.base64ImageStats()
		ov.DefaultMaxTokensValue = defaultOutputTokensForPrompt(opts, densePromptTokens(len(e.body), imgBytes, imgCount))
	}

	if opts.IncludeStreamUsage {
		ov.InjectStreamUsage = true
	}

	return ov
}

func resolveAnthropicOverrides(model *objectModel, opts EmitOptions) EmitOverrides {
	ov := EmitOverrides{
		Model:                        opts.TargetModel,
		SanitizeToolUseIDs:           true,
		StripThoughtSignature:        true,
		SanitizeAnthropicToolSchemas: true,
	}
	if opts.Capabilities.Supports(router.CapSamplingParamsUnsupported) {
		for _, key := range anthropicSamplingParams {
			if model.has(key) {
				ov.DeleteKeys = append(ov.DeleteKeys, key)
			}
		}
	}

	if forced := resolveForceEffort(opts); forced != "" && opts.Capabilities.Supports(router.CapAdaptiveThinking) {
		ov.RewriteThinkingAdaptive = true
		ov.OutputConfigEffort = forced
		ov.ForceOutputConfigEffort = forced
	}

	thinkingResult := model.get("thinking")
	if thinkingResult.Exists() {
		applyAnthropicThinkingOverride(&ov, thinkingResult, model, opts)
	}

	if !opts.Capabilities.Supports(router.CapAdaptiveThinking) {
		for _, key := range []string{"context_management", "effort", "output_config"} {
			if model.has(key) {
				ov.DeleteKeys = append(ov.DeleteKeys, key)
			}
		}
	}

	ov.StripOutputConfigFormat = opts.StripOutputConfigFormat

	if opts.Capabilities.Supports(router.CapAdaptiveThinking) && !opts.Capabilities.Supports(router.CapXhighEffort) {
		ov.ClampEffortXhighTo = effortMax
	}

	if !opts.Capabilities.Supports(router.CapAdaptiveThinking) && !opts.Capabilities.Supports(router.CapExtendedThinking) {
		ov.StripThinkingBlocks = true
	}

	if StripsThinkingHistory(opts) {
		ov.StripThinkingBlocks = true
	}

	ov.DowngradeForcedToolChoice = opts.Capabilities.Supports(router.CapAutoToolChoiceOnly)

	ov.StripUnsignedThinkingBlocks = true
	ov.StripForeignSignedThinkingBlocks = true

	if !model.has("max_tokens") {
		ov.DefaultMaxTokensKey = "max_tokens"
		ov.DefaultMaxTokensValue = defaultAnthropicOutputTokens(opts.TargetModel, opts.Capabilities)
	}

	return ov
}

func applyAnthropicThinkingOverride(ov *EmitOverrides, thinkingResult gjson.Result, model *objectModel, opts EmitOptions) {
	thinkingType := thinkingResult.Get("type").String()
	shouldDelete := false
	switch thinkingType {
	case "adaptive":
		shouldDelete = !opts.Capabilities.Supports(router.CapAdaptiveThinking)
	case "enabled":
		if opts.Capabilities.Supports(router.CapExtendedThinking) {
		} else if opts.Capabilities.Supports(router.CapAdaptiveThinking) {
			ov.RewriteThinkingAdaptive = true
			ov.OutputConfigEffort = effortForBudget(thinkingResult.Get("budget_tokens").Int())
		} else {
			shouldDelete = true
		}
	case "disabled":
		if opts.Capabilities.Supports(router.CapExtendedThinking) {
		} else if opts.Capabilities.Supports(router.CapAdaptiveThinking) &&
			!opts.Capabilities.Reasoning().AlwaysOn {
		} else if opts.Capabilities.Supports(router.CapAdaptiveThinking) {
			ov.RewriteThinkingAdaptive = true
			ov.OutputConfigEffort = effortLow
			ov.FloorMaxTokensValue = minReasoningOutputTokens
			if model.has("temperature") && !slices.Contains(ov.DeleteKeys, "temperature") {
				ov.DeleteKeys = append(ov.DeleteKeys, "temperature")
			}
		} else {
			shouldDelete = true
		}
	default:
		shouldDelete = !opts.Capabilities.Supports(router.CapAdaptiveThinking) && !opts.Capabilities.Supports(router.CapExtendedThinking)
	}
	if shouldDelete {
		ov.DeleteKeys = append(ov.DeleteKeys, "thinking")
	}
}

func resolvePassthroughOverrides(model *objectModel) (EmitOverrides, bool) {
	var deleteKeys []string
	for _, key := range []string{"effort", "thinking", "context_management", "output_config"} {
		if model.has(key) {
			deleteKeys = append(deleteKeys, key)
		}
	}
	if len(deleteKeys) == 0 {
		return EmitOverrides{}, false
	}
	return EmitOverrides{
		Model:      model.get("model").String(),
		DeleteKeys: deleteKeys,
	}, true
}
