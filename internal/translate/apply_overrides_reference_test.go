package translate

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

func refApplyOverrides(body []byte, ov EmitOverrides) ([]byte, error) {
	out, err := refBlockRewrites(body, ov)
	if err != nil {
		return nil, err
	}
	if ov.SanitizeAnthropicToolSchemas {
		tools := gjson.GetBytes(out, "tools")
		if tools.Exists() && tools.IsArray() && tools.Get("#").Int() > 0 {
			raw, marshalErr := json.Marshal(sanitizeAnthropicTools(tools.Value()))
			if marshalErr != nil {
				return nil, fmt.Errorf("sanitize anthropic tool schemas: %w", marshalErr)
			}
			out, err = sjson.SetRawBytes(out, "tools", raw)
			if err != nil {
				return nil, fmt.Errorf("sanitize anthropic tool schemas: %w", err)
			}
		}
	}
	out, err = refTokenFields(out, ov)
	if err != nil {
		return nil, err
	}
	out, err = refEffortFields(out, ov)
	if err != nil {
		return nil, err
	}
	return refTailFields(out, ov)
}

func refBlockRewrites(body []byte, ov EmitOverrides) ([]byte, error) {
	steps := []struct {
		active       bool
		needsRewrite func(block gjson.Result) bool
		rewrite      func(blockRaw string) (string, error)
		label        string
	}{
		{ov.StripThinkingBlocks, isThinkingBlock, refDrop, "strip thinking blocks"},
		{!ov.StripThinkingBlocks && ov.StripUnsignedThinkingBlocks, isUnsignedThinkingBlock, refDrop, "strip unsigned thinking blocks"},
		{!ov.StripThinkingBlocks && ov.StripForeignSignedThinkingBlocks, isForeignSignedThinkingBlock, refDrop, "strip foreign-signed thinking blocks"},
		{ov.StripThoughtSignature, hasThoughtSignature, refDeleteThoughtSignature, "strip thought_signature"},
		{ov.SanitizeToolUseIDs, blockNeedsToolUseIDSanitize, sanitizeBlockToolUseID, "sanitize tool_use ids"},
	}
	out := body
	for _, step := range steps {
		if !step.active {
			continue
		}
		next, err := refRewriteMessageBlocks(out, step.needsRewrite, step.rewrite)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", step.label, err)
		}
		out = next
	}
	return out, nil
}

func refTokenFields(out []byte, ov EmitOverrides) ([]byte, error) {
	var err error
	if ov.Model != "" {
		out, err = sjson.SetBytes(out, "model", ov.Model)
		if err != nil {
			return nil, fmt.Errorf("set model: %w", err)
		}
	}
	if ov.SetMaxCompletionTokens != nil {
		out, err = sjson.SetBytes(out, "max_completion_tokens", *ov.SetMaxCompletionTokens)
		if err != nil {
			return nil, fmt.Errorf("set max_completion_tokens: %w", err)
		}
	}
	out, err = refFloorMaxTokens(out, ov)
	if err != nil {
		return nil, err
	}
	if ov.ClampMaxTokensKey != "" && ov.ClampMaxTokensValue > 0 {
		out = clampFieldBytes(out, ov.ClampMaxTokensKey, ov.ClampMaxTokensValue)
	}
	if ov.ClampMaxCompTokensValue > 0 {
		out = clampFieldBytes(out, "max_completion_tokens", ov.ClampMaxCompTokensValue)
	}
	return refDefaultAndStream(out, ov)
}

func refFloorMaxTokens(out []byte, ov EmitOverrides) ([]byte, error) {
	if ov.FloorMaxTokensValue <= 0 {
		return out, nil
	}
	if r := gjson.GetBytes(out, "max_tokens"); r.Type == gjson.Number && r.Int() < ov.FloorMaxTokensValue {
		floored, err := sjson.SetBytes(out, "max_tokens", ov.FloorMaxTokensValue)
		if err != nil {
			return nil, fmt.Errorf("floor max_tokens: %w", err)
		}
		return floored, nil
	}
	return out, nil
}

func refDefaultAndStream(out []byte, ov EmitOverrides) ([]byte, error) {
	var err error
	if ov.DefaultMaxTokensKey != "" && ov.DefaultMaxTokensValue > 0 && !gjson.GetBytes(out, ov.DefaultMaxTokensKey).Exists() {
		out, err = sjson.SetBytes(out, ov.DefaultMaxTokensKey, ov.DefaultMaxTokensValue)
		if err != nil {
			return nil, fmt.Errorf("set default %s: %w", ov.DefaultMaxTokensKey, err)
		}
	}
	if ov.InjectStreamUsage && gjson.GetBytes(out, "stream").Bool() {
		out, err = sjson.SetBytes(out, "stream_options.include_usage", true)
		if err != nil {
			return nil, fmt.Errorf("set stream_options.include_usage: %w", err)
		}
	}
	return out, nil
}

func refEffortFields(out []byte, ov EmitOverrides) ([]byte, error) {
	var err error
	if ov.RewriteThinkingAdaptive {
		out, err = refRewriteAdaptive(out, ov)
		if err != nil {
			return nil, err
		}
	}
	out, err = refClampEffort(out, ov)
	if err != nil {
		return nil, err
	}
	if ov.ForceOutputConfigEffort != "" {
		out, err = refForceEffort(out, ov.ForceOutputConfigEffort)
		if err != nil {
			return nil, err
		}
	}
	if ov.DowngradeForcedToolChoice {
		out, err = refDowngradeForcedToolChoice(out)
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

func refRewriteAdaptive(out []byte, ov EmitOverrides) ([]byte, error) {
	updated, err := sjson.SetBytes(out, "thinking", map[string]string{"type": "adaptive"})
	if err != nil {
		return nil, fmt.Errorf("rewrite thinking to adaptive: %w", err)
	}
	if ov.OutputConfigEffort == "" || gjson.GetBytes(updated, "output_config.effort").Exists() {
		return updated, nil
	}
	updated, err = sjson.SetBytes(updated, "output_config.effort", ov.OutputConfigEffort)
	if err != nil {
		return nil, fmt.Errorf("set output_config.effort: %w", err)
	}
	return updated, nil
}

func refClampEffort(out []byte, ov EmitOverrides) ([]byte, error) {
	if ov.ClampEffortXhighTo == "" {
		return out, nil
	}
	var err error
	for _, key := range []string{"effort", "output_config.effort"} {
		if gjson.GetBytes(out, key).String() != effortXhigh {
			continue
		}
		out, err = sjson.SetBytes(out, key, ov.ClampEffortXhighTo)
		if err != nil {
			return nil, fmt.Errorf("clamp %s: %w", key, err)
		}
	}
	return out, nil
}

func refForceEffort(out []byte, effort string) ([]byte, error) {
	updated, err := sjson.SetBytes(out, "output_config.effort", effort)
	if err != nil {
		return nil, fmt.Errorf("set output_config.effort (forced): %w", err)
	}
	updated, err = sjson.DeleteBytes(updated, "effort")
	if err != nil {
		return nil, fmt.Errorf("delete effort (forced): %w", err)
	}
	return updated, nil
}

func refTailFields(out []byte, ov EmitOverrides) ([]byte, error) {
	var err error
	for _, key := range ov.DeleteKeys {
		out, err = sjson.DeleteBytes(out, key)
		if err != nil {
			return nil, fmt.Errorf("delete %s: %w", key, err)
		}
	}
	if ov.StripOutputConfigFormat {
		out, err = refStripOutputConfigFormat(out)
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

func refRewriteMessageBlocks(
	body []byte,
	needsRewrite func(block gjson.Result) bool,
	rewrite func(blockRaw string) (string, error),
) ([]byte, error) {
	messages := gjson.GetBytes(body, "messages")
	if !messages.Exists() || !messages.IsArray() {
		return body, nil
	}
	var msgRaws []string
	changed := false
	dropped := false
	var walkErr error
	messages.ForEach(func(_, msg gjson.Result) bool {
		raw, msgDropped, msgChanged, err := refRewriteBlockMessage(msg, needsRewrite, rewrite)
		if err != nil {
			walkErr = err
			return false
		}
		changed = changed || msgChanged
		dropped = dropped || msgDropped
		if raw != "" {
			msgRaws = append(msgRaws, raw)
		}
		return true
	})
	if walkErr != nil {
		return nil, walkErr
	}
	if !changed {
		return body, nil
	}
	if dropped {
		msgRaws, _ = placeAnthropicSystemMessages(msgRaws)
	}
	return sjson.SetRawBytes(body, "messages", []byte("["+strings.Join(msgRaws, ",")+"]"))
}

func refRewriteBlockMessage(
	msg gjson.Result,
	needsRewrite func(block gjson.Result) bool,
	rewrite func(blockRaw string) (string, error),
) (raw string, dropped, changed bool, err error) {
	content := msg.Get("content")
	if !content.Exists() || !content.IsArray() {
		return msg.Raw, false, false, nil
	}
	if !refAnyBlockMatches(content, needsRewrite) {
		return msg.Raw, false, false, nil
	}
	var kept []string
	content.ForEach(func(_, block gjson.Result) bool {
		blockRaw := block.Raw
		if needsRewrite(block) {
			blockRaw, err = rewrite(blockRaw)
			if err != nil {
				return false
			}
		}
		if blockRaw != "" {
			kept = append(kept, blockRaw)
		}
		return true
	})
	if err != nil {
		return "", false, false, err
	}
	if len(kept) == 0 {
		return "", true, true, nil
	}
	newMsg, setErr := sjson.SetRaw(msg.Raw, "content", "["+strings.Join(kept, ",")+"]")
	if setErr != nil {
		return "", false, false, fmt.Errorf("replace content in message: %w", setErr)
	}
	return newMsg, false, true, nil
}

func refAnyBlockMatches(content gjson.Result, needsRewrite func(block gjson.Result) bool) bool {
	matched := false
	content.ForEach(func(_, block gjson.Result) bool {
		if needsRewrite(block) {
			matched = true
			return false
		}
		return true
	})
	return matched
}

func refDrop(string) (string, error) { return "", nil }

func refDeleteThoughtSignature(raw string) (string, error) {
	out, err := sjson.Delete(raw, "thought_signature")
	if err != nil {
		return "", fmt.Errorf("delete thought_signature: %w", err)
	}
	return out, nil
}

func refDowngradeForcedToolChoice(body []byte) ([]byte, error) {
	tc := gjson.GetBytes(body, "tool_choice")
	if !tc.IsObject() {
		return body, nil
	}
	switch tc.Get("type").String() {
	case "any", "tool":
	default:
		return body, nil
	}
	out, err := sjson.SetBytes(body, "tool_choice", map[string]string{"type": "auto"})
	if err != nil {
		return nil, fmt.Errorf("downgrade tool_choice: %w", err)
	}
	if dp := tc.Get("disable_parallel_tool_use"); dp.Exists() {
		out, err = sjson.SetRawBytes(out, "tool_choice.disable_parallel_tool_use", []byte(dp.Raw))
		if err != nil {
			return nil, fmt.Errorf("downgrade tool_choice: %w", err)
		}
	}
	return out, nil
}

func refStripOutputConfigFormat(body []byte) ([]byte, error) {
	if !gjson.GetBytes(body, "output_config.format").Exists() {
		return body, nil
	}
	out, err := sjson.DeleteBytes(body, "output_config.format")
	if err != nil {
		return nil, fmt.Errorf("delete output_config.format: %w", err)
	}
	if len(gjson.GetBytes(out, "output_config").Map()) > 0 {
		return out, nil
	}
	out, err = sjson.DeleteBytes(out, "output_config")
	if err != nil {
		return nil, fmt.Errorf("delete empty output_config: %w", err)
	}
	return out, nil
}
