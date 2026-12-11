package translate

import (
	"strings"

	"github.com/tidwall/gjson"
)

type cachedTextPart struct {
	text         string
	cacheControl string
}

func extractCacheControlRaw(block gjson.Result, preserve bool) string {
	if !preserve {
		return ""
	}
	cc := block.Get("cache_control")
	if !cc.Exists() || !cc.IsObject() {
		return ""
	}
	if typ := cc.Get("type"); typ.Type != gjson.String || typ.String() != "ephemeral" {
		return ""
	}
	jw := newJSONWriter()
	jw.Obj()
	jw.Key("type")
	jw.Str("ephemeral")
	if ttl := cc.Get("ttl"); ttl.Type == gjson.String && (ttl.String() == anthropicCacheTTLWire5m || ttl.String() == anthropicCacheTTLWire1h) {
		jw.Key("ttl")
		jw.Str(ttl.String())
	}
	jw.EndObj()
	return string(jw.Bytes())
}

func collectAnthropicSystemParts(system gjson.Result) ([]cachedTextPart, bool) {
	if system.Type != gjson.JSON || !system.IsArray() {
		return nil, false
	}
	var parts []cachedTextPart
	hasCacheControl := false
	system.ForEach(func(_, block gjson.Result) bool {
		if block.Get("type").String() != "text" {
			return true
		}
		stripped := stripAnthropicBillingHeader(block.Get("text").String())
		if stripped == "" {
			return true
		}
		cc := extractCacheControlRaw(block, true)
		if cc != "" {
			hasCacheControl = true
		}
		parts = append(parts, cachedTextPart{text: stripped, cacheControl: cc})
		return true
	})
	return parts, hasCacheControl
}

func writeCachedTextPartsArray(jw *jsonWriter, parts []cachedTextPart) {
	jw.Arr()
	for _, part := range parts {
		jw.Obj()
		jw.Key("type")
		jw.Str("text")
		jw.Key("text")
		jw.Str(part.text)
		if part.cacheControl != "" {
			jw.Key("cache_control")
			jw.Raw(part.cacheControl)
		}
		jw.EndObj()
	}
	jw.EndArr()
}

func writeOpenAISystemMessageFromAnthropic(jw *jsonWriter, body []byte, opts EmitOptions) {
	system := gjson.GetBytes(body, "system")
	reminder := ""
	if targetIsOpenRouter(opts) && hasNonEmptyTools(body) {
		reminder = openRouterSystemReminder(opts.TargetModel)
	}

	if targetIsOpenRouter(opts) {
		if parts, hasCacheControl := collectAnthropicSystemParts(system); hasCacheControl {
			if reminder != "" {
				parts = append(parts, cachedTextPart{text: reminder})
			}
			jw.Obj()
			jw.Key("role")
			jw.Str("system")
			jw.Key("content")
			writeCachedTextPartsArray(jw, parts)
			jw.EndObj()
			return
		}
	}

	systemText := flattenAnthropicSystemGJSON(system)
	if reminder != "" {
		if systemText == "" {
			systemText = reminder
		} else {
			systemText = systemText + "\n\n" + reminder
		}
	}
	if systemText != "" {
		jw.Obj()
		jw.Key("role")
		jw.Str("system")
		jw.Key("content")
		jw.Str(systemText)
		jw.EndObj()
	}
}

func collectAnthropicAssistantBlocks(content gjson.Result, preserveCacheControl bool) ([]cachedTextPart, []string, bool) {
	var textParts []cachedTextPart
	var toolCallRaws []string
	hasCacheControl := false

	content.ForEach(func(_, block gjson.Result) bool {
		switch block.Get("type").String() {
		case "text":
			if text := block.Get("text").String(); text != "" {
				cc := extractCacheControlRaw(block, preserveCacheControl)
				if cc != "" {
					hasCacheControl = true
				}
				textParts = append(textParts, cachedTextPart{text: text, cacheControl: cc})
			}
		case "tool_use":
			toolCallRaws = append(toolCallRaws, buildOpenAIToolCall(block))
		}
		return true
	})

	return textParts, toolCallRaws, hasCacheControl
}

func writeOpenAIAssistantTextParts(jw *jsonWriter, textParts []cachedTextPart, hasCacheControl, hasToolCalls bool) {
	switch {
	case len(textParts) > 0 && hasCacheControl:
		jw.Key("content")
		writeCachedTextPartsArray(jw, textParts)
	case len(textParts) > 0:
		plain := make([]string, len(textParts))
		for i, p := range textParts {
			plain[i] = p.text
		}
		jw.Key("content")
		jw.Str(strings.Join(plain, "\n"))
	case hasToolCalls:
		jw.Key("content")
		jw.Null()
	default:
		jw.Key("content")
		jw.Str("")
	}
}

func writeOpenAIAssistantFromAnthropicWithCacheControl(jw *jsonWriter, msg gjson.Result, preserveCacheControl bool) {
	jw.Obj()
	jw.Key("role")
	jw.Str("assistant")

	content := msg.Get("content")
	switch content.Type {
	case gjson.String:
		jw.Key("content")
		jw.Raw(content.Raw)
	case gjson.JSON:
		if !content.IsArray() {
			jw.Key("content")
			jw.Null()
			jw.EndObj()
			return
		}
		textParts, toolCallRaws, hasCacheControl := collectAnthropicAssistantBlocks(content, preserveCacheControl)
		writeOpenAIAssistantTextParts(jw, textParts, hasCacheControl, len(toolCallRaws) > 0)
		if len(toolCallRaws) > 0 {
			jw.Key("tool_calls")
			jw.Arr()
			for _, raw := range toolCallRaws {
				jw.Raw(raw)
			}
			jw.EndArr()
		}
	default:
		jw.Key("content")
		jw.Null()
	}

	jw.EndObj()
}

func buildOpenAITextPart(block gjson.Result, preserveCacheControl bool) string {
	inner := newJSONWriter()
	inner.Obj()
	inner.Key("type")
	inner.Str("text")
	inner.Key("text")
	inner.Str(block.Get("text").String())
	if cc := extractCacheControlRaw(block, preserveCacheControl); cc != "" {
		inner.Key("cache_control")
		inner.Raw(cc)
	}
	inner.EndObj()
	return string(inner.Bytes())
}

func collectToolResultArrayParts(content gjson.Result, outerCC string) ([]cachedTextPart, bool) {
	if !content.IsArray() {
		return nil, false
	}
	var parts []cachedTextPart
	hasCC := false
	content.ForEach(func(_, inner gjson.Result) bool {
		if inner.Get("type").String() != "text" {
			return true
		}
		text := inner.Get("text").String()
		if text == "" {
			return true
		}
		cc := extractCacheControlRaw(inner, true)
		if cc != "" {
			hasCC = true
		}
		parts = append(parts, cachedTextPart{text: text, cacheControl: cc})
		return true
	})
	if len(parts) == 0 {
		return nil, false
	}
	if outerCC != "" {
		if parts[len(parts)-1].cacheControl == "" {
			parts[len(parts)-1].cacheControl = outerCC
		}
		hasCC = true
	}
	return parts, hasCC
}

func collectToolResultCachedParts(block gjson.Result, preserveCacheControl bool) ([]cachedTextPart, bool) {
	if !preserveCacheControl {
		return nil, false
	}
	outerCC := extractCacheControlRaw(block, true)
	content := block.Get("content")
	switch content.Type {
	case gjson.String:
		if outerCC == "" || content.String() == "" {
			return nil, false
		}
		return []cachedTextPart{{text: content.String(), cacheControl: outerCC}}, true
	case gjson.JSON:
		return collectToolResultArrayParts(content, outerCC)
	default:
		return nil, false
	}
}

func buildOpenAIToolResultMessage(block gjson.Result, preserveCacheControl bool) string {
	inner := newJSONWriter()
	inner.Obj()
	inner.Key("role")
	inner.Str("tool")
	inner.Key("tool_call_id")
	inner.Str(clampOpenAIToolCallID(block.Get("tool_use_id").String()))
	inner.Key("content")
	if parts, ok := collectToolResultCachedParts(block, preserveCacheControl); ok {
		writeCachedTextPartsArray(inner, parts)
	} else {
		inner.Str(toolResultContentGJSON(block.Get("content")))
	}
	inner.EndObj()
	return string(inner.Bytes())
}

func writeOpenAIUserFromAnthropicWithCacheControl(jw *jsonWriter, msg gjson.Result, preserveCacheControl bool) {
	content := msg.Get("content")
	switch content.Type {
	case gjson.String:
		jw.Obj()
		jw.Key("role")
		jw.Str("user")
		jw.Key("content")
		jw.Raw(content.Raw)
		jw.EndObj()
		return
	case gjson.JSON:
		if !content.IsArray() {
			return
		}
	default:
		return
	}

	var toolResultRaws []string
	var userPartRaws []string

	content.ForEach(func(_, block gjson.Result) bool {
		switch block.Get("type").String() {
		case "tool_result":
			toolResultRaws = append(toolResultRaws, buildOpenAIToolResultMessage(block, preserveCacheControl))
			block.Get("content").ForEach(func(_, inner gjson.Result) bool {
				if inner.Get("type").String() == "image" {
					if part := buildOpenAIImagePart(inner, preserveCacheControl); part != "" {
						userPartRaws = append(userPartRaws, part)
					}
				}
				return true
			})
		case "text":
			userPartRaws = append(userPartRaws, buildOpenAITextPart(block, preserveCacheControl))
		case "image":
			if part := buildOpenAIImagePart(block, preserveCacheControl); part != "" {
				userPartRaws = append(userPartRaws, part)
			}
		}
		return true
	})

	for _, raw := range toolResultRaws {
		jw.Raw(raw)
	}

	if len(userPartRaws) == 0 {
		return
	}

	if len(userPartRaws) == 1 {
		p := gjson.Parse(userPartRaws[0])
		if p.Get("type").String() == "text" && !p.Get("cache_control").Exists() {
			jw.Obj()
			jw.Key("role")
			jw.Str("user")
			jw.Key("content")
			jw.Str(p.Get("text").String())
			jw.EndObj()
			return
		}
	}

	jw.Obj()
	jw.Key("role")
	jw.Str("user")
	jw.Key("content")
	jw.Arr()
	for _, raw := range userPartRaws {
		jw.Raw(raw)
	}
	jw.EndArr()
	jw.EndObj()
}
