package translate

import (
	"bytes"
	"fmt"
	"slices"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const overrideValueKey = "v"

type overridePlan struct {
	body     []byte
	members  []rootMember
	edits    map[string]string
	deletes  map[string]struct{}
	appended []string
}

func applyOverrides(body []byte, ov EmitOverrides) ([]byte, error) {
	plan, err := newOverridePlan(body)
	if err != nil {
		return nil, err
	}
	if err := plan.applyMessageEdits(ov); err != nil {
		return nil, err
	}
	if err := plan.applyTokenEdits(ov); err != nil {
		return nil, err
	}
	if err := plan.applyEffortEdits(ov); err != nil {
		return nil, err
	}
	if err := plan.applyToolChoiceEdits(ov); err != nil {
		return nil, err
	}
	for _, key := range ov.DeleteKeys {
		if err := plan.deletePath(key); err != nil {
			return nil, fmt.Errorf("delete %s: %w", key, err)
		}
	}
	if ov.StripOutputConfigFormat {
		if err := plan.stripOutputConfigFormat(); err != nil {
			return nil, err
		}
	}
	return plan.render()
}

func newOverridePlan(body []byte) (*overridePlan, error) {
	members, ok := scanRootMembers(body)
	if !ok {
		return nil, fmt.Errorf("apply overrides: %w", ErrNotJSONObject)
	}
	return &overridePlan{
		body:    body,
		members: members,
		edits:   map[string]string{},
		deletes: map[string]struct{}{},
	}, nil
}

func (p *overridePlan) applyMessageEdits(ov EmitOverrides) error {
	if ov.StripThinkingBlocks {
		if err := p.rewriteMessages(isThinkingBlock, dropMatchedBlock); err != nil {
			return fmt.Errorf("strip thinking blocks: %w", err)
		}
	} else {
		if ov.StripUnsignedThinkingBlocks {
			if err := p.rewriteMessages(isUnsignedThinkingBlock, dropMatchedBlock); err != nil {
				return fmt.Errorf("strip unsigned thinking blocks: %w", err)
			}
		}
		if ov.StripForeignSignedThinkingBlocks {
			if err := p.rewriteMessages(isForeignSignedThinkingBlock, dropMatchedBlock); err != nil {
				return fmt.Errorf("strip foreign-signed thinking blocks: %w", err)
			}
		}
	}
	if ov.StripThoughtSignature {
		if err := p.rewriteMessages(hasThoughtSignature, deleteThoughtSignature); err != nil {
			return fmt.Errorf("strip thought_signature: %w", err)
		}
	}
	if ov.SanitizeToolUseIDs {
		if err := p.rewriteMessages(blockNeedsToolUseIDSanitize, sanitizeBlockToolUseID); err != nil {
			return fmt.Errorf("sanitize tool_use ids: %w", err)
		}
	}
	if ov.SanitizeAnthropicToolSchemas {
		raw, changed, err := sanitizeAnthropicToolSchemasRaw(p.get("tools"))
		if err != nil {
			return fmt.Errorf("sanitize anthropic tool schemas: %w", err)
		}
		if changed {
			if err := p.setRaw("tools", raw); err != nil {
				return fmt.Errorf("sanitize anthropic tool schemas: %w", err)
			}
		}
	}
	return nil
}

func (p *overridePlan) applyTokenEdits(ov EmitOverrides) error {
	if err := p.applyModelEdits(ov); err != nil {
		return err
	}
	if err := p.applyMaxTokenEdits(ov); err != nil {
		return err
	}
	if err := p.applyStreamEdits(ov); err != nil {
		return err
	}
	return nil
}

func (p *overridePlan) applyModelEdits(ov EmitOverrides) error {
	if ov.Model != "" {
		if err := p.setValue("model", ov.Model); err != nil {
			return fmt.Errorf("set model: %w", err)
		}
	}
	if ov.SetMaxCompletionTokens != nil {
		if err := p.setValue("max_completion_tokens", *ov.SetMaxCompletionTokens); err != nil {
			return fmt.Errorf("set max_completion_tokens: %w", err)
		}
	}
	if ov.SetMaxTokens != nil {
		if err := p.setValue("max_tokens", *ov.SetMaxTokens); err != nil {
			return fmt.Errorf("set max_tokens: %w", err)
		}
	}
	return nil
}

func (p *overridePlan) applyMaxTokenEdits(ov EmitOverrides) error {
	if ov.FloorMaxTokensValue > 0 {
		if r := p.get("max_tokens"); r.Type == gjson.Number && r.Int() < ov.FloorMaxTokensValue {
			if err := p.setValue("max_tokens", ov.FloorMaxTokensValue); err != nil {
				return fmt.Errorf("floor max_tokens: %w", err)
			}
		}
	}
	if ov.ClampMaxTokensKey != "" && ov.ClampMaxTokensValue > 0 {
		if err := p.clampField(ov.ClampMaxTokensKey, ov.ClampMaxTokensValue); err != nil {
			return fmt.Errorf("clamp %s: %w", ov.ClampMaxTokensKey, err)
		}
	}
	if ov.ClampMaxCompTokensValue > 0 {
		if err := p.clampField("max_completion_tokens", ov.ClampMaxCompTokensValue); err != nil {
			return fmt.Errorf("clamp max_completion_tokens: %w", err)
		}
	}
	if ov.DefaultMaxTokensKey != "" && ov.DefaultMaxTokensValue > 0 && !p.get(ov.DefaultMaxTokensKey).Exists() {
		if err := p.setValue(ov.DefaultMaxTokensKey, ov.DefaultMaxTokensValue); err != nil {
			return fmt.Errorf("set default %s: %w", ov.DefaultMaxTokensKey, err)
		}
	}
	return nil
}

func (p *overridePlan) applyStreamEdits(ov EmitOverrides) error {
	if !ov.InjectStreamUsage || !p.get("stream").Bool() {
		return nil
	}
	if err := p.setValue("stream_options.include_usage", true); err != nil {
		return fmt.Errorf("set stream_options.include_usage: %w", err)
	}
	return nil
}

func (p *overridePlan) applyEffortEdits(ov EmitOverrides) error {
	if ov.RewriteThinkingAdaptive {
		if err := p.setValue("thinking", map[string]string{"type": "adaptive"}); err != nil {
			return fmt.Errorf("rewrite thinking to adaptive: %w", err)
		}
		if ov.OutputConfigEffort != "" && !p.get("output_config.effort").Exists() {
			if err := p.setValue("output_config.effort", ov.OutputConfigEffort); err != nil {
				return fmt.Errorf("set output_config.effort: %w", err)
			}
		}
	}
	if ov.ClampEffortXhighTo != "" {
		for _, key := range []string{"effort", "output_config.effort"} {
			if p.get(key).String() != effortXhigh {
				continue
			}
			if err := p.setValue(key, ov.ClampEffortXhighTo); err != nil {
				return fmt.Errorf("clamp %s: %w", key, err)
			}
		}
	}
	if ov.ForceOutputConfigEffort != "" {
		if err := p.setValue("output_config.effort", ov.ForceOutputConfigEffort); err != nil {
			return fmt.Errorf("set output_config.effort (forced): %w", err)
		}
		if err := p.deletePath("effort"); err != nil {
			return fmt.Errorf("delete effort (forced): %w", err)
		}
	}
	return nil
}

func (p *overridePlan) applyToolChoiceEdits(ov EmitOverrides) error {
	if !ov.DowngradeForcedToolChoice {
		return nil
	}
	tc := p.get("tool_choice")
	if !tc.IsObject() {
		return nil
	}
	switch tc.Get("type").String() {
	case "any", "tool":
	default:
		return nil
	}
	if err := p.setValue("tool_choice", map[string]string{"type": "auto"}); err != nil {
		return fmt.Errorf("downgrade tool_choice: %w", err)
	}
	if dp := tc.Get("disable_parallel_tool_use"); dp.Exists() {
		if err := p.setRaw("tool_choice.disable_parallel_tool_use", dp.Raw); err != nil {
			return fmt.Errorf("downgrade tool_choice: %w", err)
		}
	}
	return nil
}

func (p *overridePlan) stripOutputConfigFormat() error {
	if !p.get("output_config.format").Exists() {
		return nil
	}
	if err := p.deletePath("output_config.format"); err != nil {
		return fmt.Errorf("delete output_config.format: %w", err)
	}
	if len(p.get("output_config").Map()) > 0 {
		return nil
	}
	if err := p.deletePath("output_config"); err != nil {
		return fmt.Errorf("delete empty output_config: %w", err)
	}
	return nil
}

func (p *overridePlan) clampField(key string, maxVal int64) error {
	r := p.get(key)
	if !r.Exists() || r.Type != gjson.Number {
		return nil
	}
	if r.Num <= float64(maxVal) {
		return nil
	}
	return p.setValue(key, maxVal)
}

func (p *overridePlan) rewriteMessages(needsRewrite func(block gjson.Result) bool, rewrite func(blockRaw string) (string, error)) error {
	messages := p.get("messages")
	if !messages.Exists() || !messages.IsArray() {
		return nil
	}
	raw, changed, err := rewriteMessageBlocksArray(messages, needsRewrite, rewrite)
	if err != nil {
		return err
	}
	if !changed {
		return nil
	}
	return p.setRaw("messages", raw)
}

func (p *overridePlan) get(path string) gjson.Result {
	key, sub := splitRootPath(path)
	if _, dropped := p.deletes[key]; dropped {
		return gjson.Result{}
	}
	if raw, edited := p.edits[key]; edited {
		value := gjson.Parse(raw)
		if sub == "" {
			return value
		}
		return value.Get(sub)
	}
	if !p.hasMember(key) {
		return gjson.Result{}
	}
	return gjson.GetBytes(p.body, path)
}

func (p *overridePlan) current(key string) (gjson.Result, bool) {
	if _, dropped := p.deletes[key]; dropped {
		return gjson.Result{}, false
	}
	if raw, edited := p.edits[key]; edited {
		return gjson.Parse(raw), true
	}
	if !p.hasMember(key) {
		return gjson.Result{}, false
	}
	return gjson.GetBytes(p.body, key), true
}

func (p *overridePlan) hasMember(key string) bool {
	for _, member := range p.members {
		if member.key == key {
			return true
		}
	}
	return false
}

func (p *overridePlan) assign(key, raw string) {
	_, wasDeleted := p.deletes[key]
	delete(p.deletes, key)
	if (wasDeleted || !p.hasMember(key)) && !slices.Contains(p.appended, key) {
		p.appended = append(p.appended, key)
	}
	p.edits[key] = raw
}

func (p *overridePlan) setRaw(path, raw string) error {
	key, sub := splitRootPath(path)
	base := "{}"
	if value, ok := p.current(key); ok {
		base = value.Raw
	}
	if sub == "" {
		p.assign(key, raw)
		return nil
	}
	updated, err := sjson.SetRaw(base, sub, raw)
	if err != nil {
		return err
	}
	p.assign(key, updated)
	return nil
}

func (p *overridePlan) setValue(path string, value any) error {
	doc, err := sjson.Set("{}", overrideValueKey, value)
	if err != nil {
		return err
	}
	return p.setRaw(path, gjson.Get(doc, overrideValueKey).Raw)
}

func (p *overridePlan) deletePath(path string) error {
	key, sub := splitRootPath(path)
	value, ok := p.current(key)
	if !ok {
		return nil
	}
	if sub == "" {
		delete(p.edits, key)
		p.appended = slices.DeleteFunc(p.appended, func(appendKey string) bool { return appendKey == key })
		if p.hasMember(key) {
			p.deletes[key] = struct{}{}
		}
		return nil
	}
	updated, err := sjson.Delete(value.Raw, sub)
	if err != nil {
		return err
	}
	p.assign(key, updated)
	return nil
}

func (p *overridePlan) render() ([]byte, error) {
	if len(p.edits) == 0 && len(p.deletes) == 0 && len(p.appended) == 0 {
		return p.body, nil
	}
	capacity := len(p.body) + 128
	for _, raw := range p.edits {
		capacity += len(raw)
	}
	out := make([]byte, 0, capacity)
	prefixEnd := p.prefixEnd()
	out = append(out, p.body[:prefixEnd]...)
	kept := 0
	prevEnd := prefixEnd
	seen := map[string]bool{}
	for _, member := range p.members {
		duplicate := seen[member.key]
		seen[member.key] = true
		if !duplicate {
			if _, dropped := p.deletes[member.key]; dropped {
				continue
			}
			if slices.Contains(p.appended, member.key) {
				continue
			}
		}
		if kept > 0 {
			out = append(out, memberSeparator(p.body[prevEnd:member.keyStart])...)
		}
		out = append(out, p.body[member.keyStart:member.valueStart]...)
		if raw, edited := p.edits[member.key]; edited && !duplicate {
			out = append(out, raw...)
		} else {
			out = append(out, p.body[member.valueStart:member.valueEnd]...)
		}
		prevEnd = member.valueEnd
		kept++
	}
	for i, key := range p.appended {
		if kept > 0 || i > 0 {
			out = append(out, ',')
		}
		encoded, err := encodeJSONStringNoHTMLEscape(key)
		if err != nil {
			return nil, fmt.Errorf("encode override key %s: %w", key, err)
		}
		out = append(out, encoded...)
		out = append(out, ':')
		out = append(out, p.edits[key]...)
	}
	out = append(out, p.body[p.suffixStart():]...)
	return out, nil
}

func (p *overridePlan) prefixEnd() int {
	if len(p.members) > 0 {
		return p.members[0].keyStart
	}
	return bytes.IndexByte(p.body, '{') + 1
}

func (p *overridePlan) suffixStart() int {
	if len(p.members) == 0 {
		return p.prefixEnd()
	}
	return p.members[len(p.members)-1].valueEnd
}

func memberSeparator(gap []byte) []byte {
	idx := bytes.LastIndexByte(gap, ',')
	if idx < 0 {
		return []byte{','}
	}
	return gap[idx:]
}

func splitRootPath(path string) (key, sub string) {
	if idx := strings.IndexByte(path, '.'); idx >= 0 {
		return path[:idx], path[idx+1:]
	}
	return path, ""
}
