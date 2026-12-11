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

func resolveOpenAIMaxTokenOverrides(body []byte, opts EmitOptions, supportsReasoning bool, ov *EmitOverrides) {
	hasMaxTokens := gjson.GetBytes(body, "max_tokens").Exists()
	maxComp := gjson.GetBytes(body, "max_completion_tokens")
	hasMaxComp := maxComp.Exists()

	if hasMaxTokens && supportsReasoning {
		if !hasMaxComp {
			val := gjson.GetBytes(body, "max_tokens").Int()
			ov.SetMaxCompletionTokens = &val
		}
		ov.DeleteKeys = append(ov.DeleteKeys, "max_tokens")
	}

	rewriteMaxComp := hasMaxComp && !supportsReasoning && isThirdPartyOpenAICompat(opts.TargetProvider) && maxComp.Type == gjson.Number
	if rewriteMaxComp {
		if !hasMaxTokens {
			val := maxComp.Int()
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
