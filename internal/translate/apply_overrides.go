package translate

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

type messagesPlan struct {
	stripThinking bool
	stripUnsigned bool
	stripForeign  bool
	stripSig      bool
	sanitizeIDs   bool
}

func (p messagesPlan) active() bool {
	return p.stripThinking || p.stripUnsigned || p.stripForeign || p.stripSig || p.sanitizeIDs
}

func (p messagesPlan) drop(block gjson.Result) bool {
	if p.stripThinking {
		return isThinkingBlock(block)
	}
	return (p.stripUnsigned && isUnsignedThinkingBlock(block)) ||
		(p.stripForeign && isForeignSignedThinkingBlock(block))
}

func (p messagesPlan) matches(block gjson.Result) bool {
	if p.drop(block) {
		return true
	}
	if p.stripSig && hasThoughtSignature(block) {
		return true
	}
	return p.sanitizeIDs && blockNeedsToolUseIDSanitize(block)
}

func (p messagesPlan) dropRaw(block []byte) bool {
	if p.stripThinking {
		return rawBlockIsThinking(block)
	}
	return (p.stripUnsigned && rawBlockIsUnsignedThinking(block)) ||
		(p.stripForeign && rawBlockIsForeignSignedThinking(block))
}

func (p messagesPlan) matchesRaw(block []byte) bool {
	if p.dropRaw(block) {
		return true
	}
	if p.stripSig && rawBlockHasThoughtSignature(block) {
		return true
	}
	return p.sanitizeIDs && rawBlockNeedsToolUseIDSanitize(block)
}

func hasNonEmptyTools(body []byte) bool {
	return rawIsNonEmptyArray(rawTopLevelTools(body))
}

func applyOverrides(body []byte, ov EmitOverrides) ([]byte, error) {
	return applyOverridesWithModel(body, nil, ov)
}

func applyOverridesWithModel(body []byte, model *objectModel, ov EmitOverrides) ([]byte, error) {
	plan := messagesPlan{
		stripThinking: ov.StripThinkingBlocks,
		stripUnsigned: ov.StripUnsignedThinkingBlocks,
		stripForeign:  ov.StripForeignSignedThinkingBlocks,
		stripSig:      ov.StripThoughtSignature,
		sanitizeIDs:   ov.SanitizeToolUseIDs,
	}
	if !plan.active() && !ov.SanitizeAnthropicToolSchemas && !ov.touchesTopLevel() {
		return body, nil
	}

	if model == nil {
		built, err := newObjectModel(body)
		if err != nil {
			return nil, fmt.Errorf("parse request object: %w", err)
		}
		model = built
	}

	messagesChanged := false
	if plan.active() {
		rewritten, changed, err := rewriteMessages(model.raw("messages"), plan)
		if err != nil {
			return nil, err
		}
		if changed {
			model.setRaw("messages", rewritten)
			messagesChanged = true
		}
	}

	toolsChanged := false
	if ov.SanitizeAnthropicToolSchemas {
		rewritten, changed, err := anthropicToolSchemasRaw(model.raw("tools"))
		if err != nil {
			return nil, fmt.Errorf("sanitize anthropic tool schemas: %w", err)
		}
		if changed {
			model.setRaw("tools", rewritten)
			toolsChanged = true
		}
	}

	if !messagesChanged && !toolsChanged && !ov.touchesTopLevel() {
		return body, nil
	}
	if err := applyObjectOverrides(model, ov); err != nil {
		return nil, err
	}
	return model.emit(), nil
}

func (ov EmitOverrides) touchesTopLevel() bool {
	return ov.Model != "" ||
		ov.SetMaxCompletionTokens != nil ||
		ov.FloorMaxTokensValue > 0 ||
		(ov.ClampMaxTokensKey != "" && ov.ClampMaxTokensValue > 0) ||
		ov.ClampMaxCompTokensValue > 0 ||
		(ov.DefaultMaxTokensKey != "" && ov.DefaultMaxTokensValue > 0) ||
		ov.InjectStreamUsage ||
		ov.RewriteThinkingAdaptive ||
		ov.ClampEffortXhighTo != "" ||
		ov.ForceOutputConfigEffort != "" ||
		ov.DowngradeForcedToolChoice ||
		len(ov.DeleteKeys) > 0 ||
		ov.StripOutputConfigFormat
}

func anthropicToolSchemasRaw(toolsRaw []byte) ([]byte, bool, error) {
	if len(toolsRaw) == 0 {
		return nil, false, nil
	}
	tools := gjson.ParseBytes(toolsRaw)
	if !tools.IsArray() || tools.Get("#").Int() == 0 {
		return nil, false, nil
	}
	raw, err := json.Marshal(sanitizeAnthropicTools(tools.Value()))
	if err != nil {
		return nil, false, err
	}
	return raw, true, nil
}

func applyObjectOverrides(model *objectModel, ov EmitOverrides) error {
	applyTokenOverrides(model, ov)
	if err := applyThinkingOverrides(model, ov); err != nil {
		return err
	}
	if ov.DowngradeForcedToolChoice {
		if err := downgradeForcedToolChoice(model); err != nil {
			return err
		}
	}
	for _, key := range ov.DeleteKeys {
		model.delete(key)
	}
	if ov.StripOutputConfigFormat {
		stripOutputConfigFormat(model)
	}
	return nil
}

func applyTokenOverrides(model *objectModel, ov EmitOverrides) {
	if ov.Model != "" {
		model.setString("model", ov.Model)
	}
	if ov.SetMaxCompletionTokens != nil {
		model.setInt("max_completion_tokens", *ov.SetMaxCompletionTokens)
	}
	if ov.FloorMaxTokensValue > 0 {
		if r := model.get("max_tokens"); r.Type == gjson.Number && r.Int() < ov.FloorMaxTokensValue {
			model.setInt("max_tokens", ov.FloorMaxTokensValue)
		}
	}
	if ov.ClampMaxTokensKey != "" && ov.ClampMaxTokensValue > 0 {
		clampField(model, ov.ClampMaxTokensKey, ov.ClampMaxTokensValue)
	}
	if ov.ClampMaxCompTokensValue > 0 {
		clampField(model, "max_completion_tokens", ov.ClampMaxCompTokensValue)
	}
	if ov.DefaultMaxTokensKey != "" && ov.DefaultMaxTokensValue > 0 {
		if !model.get(ov.DefaultMaxTokensKey).Exists() {
			model.setInt(ov.DefaultMaxTokensKey, ov.DefaultMaxTokensValue)
		}
	}
}

func applyThinkingOverrides(model *objectModel, ov EmitOverrides) error {
	if ov.InjectStreamUsage && jsonResultBool(model.get("stream")) {
		if err := model.setNested("stream_options", "include_usage", []byte("true")); err != nil {
			return fmt.Errorf("set stream_options.include_usage: %w", err)
		}
	}
	if ov.RewriteThinkingAdaptive {
		model.setRaw("thinking", []byte(`{"type":"adaptive"}`))
		if ov.OutputConfigEffort != "" && !model.nestedExists("output_config", "effort") {
			if err := model.setNested("output_config", "effort", jsonStringRaw(ov.OutputConfigEffort)); err != nil {
				return fmt.Errorf("set output_config.effort: %w", err)
			}
		}
	}
	if ov.ClampEffortXhighTo != "" {
		clampEffort(model, "effort", ov.ClampEffortXhighTo)
		clampEffortNested(model, "output_config", "effort", ov.ClampEffortXhighTo)
	}
	if ov.ForceOutputConfigEffort != "" {
		if err := model.setNested("output_config", "effort", jsonStringRaw(ov.ForceOutputConfigEffort)); err != nil {
			return fmt.Errorf("set output_config.effort (forced): %w", err)
		}
		model.delete("effort")
	}
	return nil
}

func clampField(model *objectModel, key string, maxVal int64) {
	r := model.get(key)
	if !r.Exists() || r.Type != gjson.Number {
		return
	}
	if r.Num <= float64(maxVal) {
		return
	}
	model.setInt(key, maxVal)
}

func clampEffort(model *objectModel, key, replacement string) {
	if model.get(key).String() != effortXhigh {
		return
	}
	model.setString(key, replacement)
}

func clampEffortNested(model *objectModel, parent, child, replacement string) {
	member := model.entry(parent)
	if member == nil {
		return
	}
	sub, err := newObjectModel(member.value)
	if err != nil {
		return
	}
	if sub.get(child).String() != effortXhigh {
		return
	}
	sub.setString(child, replacement)
	member.value = sub.emit()
}

func downgradeForcedToolChoice(model *objectModel) error {
	tc := model.get("tool_choice")
	if !tc.IsObject() {
		return nil
	}
	switch tc.Get("type").String() {
	case "any", "tool":
	default:
		return nil
	}
	dp := tc.Get("disable_parallel_tool_use")
	model.setRaw("tool_choice", []byte(`{"type":"auto"}`))
	if dp.Exists() {
		if err := model.setNested("tool_choice", "disable_parallel_tool_use", []byte(dp.Raw)); err != nil {
			return fmt.Errorf("downgrade tool_choice: %w", err)
		}
	}
	return nil
}

func stripOutputConfigFormat(model *objectModel) {
	if !model.nestedExists("output_config", "format") {
		return
	}
	model.deleteNested("output_config", "format")
	if model.hasMembers("output_config") {
		return
	}
	model.delete("output_config")
}

func jsonResultBool(r gjson.Result) bool {
	switch r.Type {
	case gjson.True:
		return true
	case gjson.Number:
		return r.Num != 0
	case gjson.String:
		return parseJSONBool(r.Str)
	default:
		return false
	}
}

func parseJSONBool(value string) bool {
	switch strings.ToLower(value) {
	case "1", "t", "true":
		return true
	default:
		return false
	}
}

func rewriteMessages(messagesRaw []byte, plan messagesPlan) ([]byte, bool, error) {
	if !plan.active() || len(messagesRaw) == 0 {
		return nil, false, nil
	}
	anyChanged := false
	droppedMessage := false
	var parts [][]byte
	var walkErr error
	forEachRawArrayElement(messagesRaw, func(msgRaw []byte) bool {
		raw, dropped, changed, err := rewriteMessageRaw(msgRaw, plan)
		if err != nil {
			walkErr = err
			return false
		}
		if changed {
			anyChanged = true
		}
		if dropped {
			droppedMessage = true
		}
		if len(raw) > 0 {
			parts = append(parts, raw)
		}
		return true
	})
	if walkErr != nil {
		return nil, false, walkErr
	}
	if !anyChanged {
		return nil, false, nil
	}
	if droppedMessage && !plan.stripThinking && plan.stripUnsigned && plan.stripForeign {
		return rewriteMessagesSequential(messagesRaw, plan)
	}
	if droppedMessage {
		parts = relocateDroppedMessages(parts)
	}
	return joinRawArray(parts), true, nil
}

func rewriteMessagesSequential(messagesRaw []byte, plan messagesPlan) ([]byte, bool, error) {
	current := messagesRaw
	anyChanged := false
	passes := []messagesPlan{
		{stripUnsigned: true},
		{stripForeign: true},
		{stripSig: plan.stripSig},
		{sanitizeIDs: plan.sanitizeIDs},
	}
	for _, pass := range passes {
		if !pass.active() {
			continue
		}
		rewritten, changed, err := rewriteMessages(current, pass)
		if err != nil {
			return nil, false, err
		}
		if changed {
			current = rewritten
			anyChanged = true
		}
	}
	if !anyChanged {
		return nil, false, nil
	}
	return current, true, nil
}

func rewriteMessageRaw(msgRaw []byte, plan messagesPlan) ([]byte, bool, bool, error) {
	content, ok := rawMemberValueSpan(msgRaw, "content")
	if !ok || !rawIsArray(content) {
		return msgRaw, false, false, nil
	}
	affected := false
	forEachRawArrayElement(content, func(block []byte) bool {
		if plan.matchesRaw(block) {
			affected = true
			return false
		}
		return true
	})
	if !affected {
		return msgRaw, false, false, nil
	}
	raw, dropped, changed, err := rewriteMessage(gjson.ParseBytes(msgRaw), plan)
	if err != nil {
		return nil, false, false, err
	}
	return []byte(raw), dropped, changed, nil
}

func relocateDroppedMessages(parts [][]byte) [][]byte {
	raws := make([]string, len(parts))
	for i, part := range parts {
		raws[i] = string(part)
	}
	raws, _ = placeAnthropicSystemMessages(raws)
	out := make([][]byte, len(raws))
	for i, raw := range raws {
		out[i] = []byte(raw)
	}
	return out
}

func joinRawArray(parts [][]byte) []byte {
	size := 2
	for _, part := range parts {
		size += len(part) + 1
	}
	out := make([]byte, 0, size)
	out = append(out, '[')
	for i, part := range parts {
		if i > 0 {
			out = append(out, ',')
		}
		out = append(out, part...)
	}
	out = append(out, ']')
	return out
}

func rewriteMessage(msg gjson.Result, plan messagesPlan) (raw string, dropped, changed bool, err error) {
	content := msg.Get("content")
	if !content.Exists() || !content.IsArray() {
		return msg.Raw, false, false, nil
	}

	affected := false
	content.ForEach(func(_, block gjson.Result) bool {
		if plan.matches(block) {
			affected = true
			return false
		}
		return true
	})
	if !affected {
		return msg.Raw, false, false, nil
	}

	var kept []string
	content.ForEach(func(_, block gjson.Result) bool {
		if plan.drop(block) {
			return true
		}
		blockRaw := block.Raw
		if plan.stripSig && hasThoughtSignature(block) {
			rewritten, sigErr := deleteThoughtSignature(blockRaw)
			if sigErr != nil {
				err = sigErr
				return false
			}
			blockRaw = rewritten
		}
		if plan.sanitizeIDs && blockNeedsToolUseIDSanitize(block) {
			rewritten, rewriteErr := sanitizeBlockToolUseID(blockRaw)
			if rewriteErr != nil {
				err = rewriteErr
				return false
			}
			blockRaw = rewritten
		}
		kept = append(kept, blockRaw)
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
