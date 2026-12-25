package translate

import "github.com/tidwall/gjson"

func applyMaxCompletionTokensConversion(body []byte, supportsReasoning, hasMaxComp, hasMaxTokens bool, tokenCap int64, ov *EmitOverrides) {
	if supportsReasoning || !hasMaxComp || hasMaxTokens {
		return
	}
	val := gjson.GetBytes(body, "max_completion_tokens").Int()
	ov.SetMaxTokens = &val
	ov.DeleteKeys = append(ov.DeleteKeys, "max_completion_tokens")
	ov.ClampMaxTokensKey = "max_tokens"
	ov.ClampMaxTokensValue = tokenCap
}
