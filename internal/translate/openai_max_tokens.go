package translate

import (
	"fmt"

	"weave-os/router/internal/providers"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

func isThirdPartyOpenAICompat(provider string) bool {
	return provider != "" &&
		provider != providers.ProviderOpenAI &&
		provider != providers.ProviderOpenAIGateway
}

func effectiveRewrittenMaxTokens(maxTokens, maxComp gjson.Result) (int64, bool) {
	comp := maxComp.Int()
	if maxTokens.Type != gjson.Number {
		return comp, true
	}
	cur := maxTokens.Int()
	if comp > 0 && (cur <= 0 || comp < cur) {
		return comp, true
	}
	return 0, false
}

func resolveOpenAIMaxTokenOverrides(body []byte, opts EmitOptions, supportsReasoning bool, ov *EmitOverrides) {
	maxTokens := gjson.GetBytes(body, "max_tokens")
	hasMaxTokens := maxTokens.Exists()
	maxComp := gjson.GetBytes(body, "max_completion_tokens")
	hasMaxComp := maxComp.Exists()

	if hasMaxTokens && supportsReasoning {
		if !hasMaxComp {
			val := maxTokens.Int()
			ov.SetMaxCompletionTokens = &val
		}
		ov.DeleteKeys = append(ov.DeleteKeys, "max_tokens")
	}

	rewriteMaxComp := hasMaxComp && !supportsReasoning && isThirdPartyOpenAICompat(opts.TargetProvider) && maxComp.Type == gjson.Number
	if rewriteMaxComp {
		if val, set := effectiveRewrittenMaxTokens(maxTokens, maxComp); set {
			ov.SetMaxTokens = &val
		}
		ov.DeleteKeys = append(ov.DeleteKeys, "max_completion_tokens")
	}

	tokenCap := modelOutputTokenLimit(opts.TargetModel)
	maxTokensDeleted := hasMaxTokens && supportsReasoning
	if (hasMaxTokens && !maxTokensDeleted) || ov.SetMaxTokens != nil {
		ov.ClampMaxTokensKey = "max_tokens"
		ov.ClampMaxTokensValue = tokenCap
	}
	if (hasMaxComp && !rewriteMaxComp) || ov.SetMaxCompletionTokens != nil {
		ov.ClampMaxCompTokensValue = tokenCap
	}

	if !hasMaxTokens && !hasMaxComp {
		if supportsReasoning {
			ov.DefaultMaxTokensKey = "max_completion_tokens"
		} else {
			ov.DefaultMaxTokensKey = "max_tokens"
		}
		imgBytes, imgCount := openAIImageBytes(body)
		ov.DefaultMaxTokensValue = defaultOutputTokensForPrompt(opts, densePromptTokens(len(body), imgBytes, imgCount))
	}
}

func applyMaxTokenOverrideFields(out []byte, ov EmitOverrides) ([]byte, error) {
	var err error
	if ov.SetMaxTokens != nil {
		out, err = sjson.SetBytes(out, "max_tokens", *ov.SetMaxTokens)
		if err != nil {
			return nil, fmt.Errorf("set max_tokens: %w", err)
		}
	}
	if ov.SetMaxCompletionTokens != nil {
		out, err = sjson.SetBytes(out, "max_completion_tokens", *ov.SetMaxCompletionTokens)
		if err != nil {
			return nil, fmt.Errorf("set max_completion_tokens: %w", err)
		}
	}
	return out, nil
}
