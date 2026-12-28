package translate

import "github.com/tidwall/gjson"

func writeOpenAISystemAndMessagesFromAnthropic(jw *jsonWriter, body []byte, opts EmitOptions) {
	system := gjson.GetBytes(body, "system")
	systemText := flattenAnthropicSystemGJSON(system)
	reminder := ""
	if targetIsOpenRouter(opts) && hasNonEmptyTools(body) {
		reminder = openRouterSystemReminder(opts.TargetModel)
	}

	jw.Key("messages")
	jw.Arr()

	if targetIsOpenRouter(opts) && anthropicBlocksHaveCacheControl(system) {
		writeOpenAISystemParts(jw, system, reminder)
	} else {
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

	writeOpenAIChatTurns(jw, anthropicMessagesInCallOrder(body), targetIsOpenRouter(opts))

	jw.EndArr()
}

func anthropicBlocksHaveCacheControl(blocks gjson.Result) bool {
	if !blocks.IsArray() {
		return false
	}
	found := false
	blocks.ForEach(func(_, block gjson.Result) bool {
		if block.Get("cache_control").Exists() {
			found = true
			return false
		}
		return true
	})
	return found
}

type openAISystemPart struct {
	text         string
	cacheControl string
}

func writeOpenAISystemParts(jw *jsonWriter, system gjson.Result, reminder string) {
	var parts []openAISystemPart
	system.ForEach(func(_, block gjson.Result) bool {
		if block.Get("type").String() != "text" {
			return true
		}
		stripped := stripAnthropicBillingHeader(block.Get("text").String())
		if stripped == "" {
			return true
		}
		part := openAISystemPart{text: stripped}
		if cc := block.Get("cache_control"); cc.Exists() {
			part.cacheControl = sanitizedOpenRouterCacheControl(cc)
		}
		parts = append(parts, part)
		return true
	})
	for i := range parts {
		if i > 0 {
			parts[i].text = "\n" + parts[i].text
		}
	}
	if reminder != "" {
		text := reminder
		if len(parts) > 0 {
			text = "\n\n" + text
		}
		parts = append(parts, openAISystemPart{text: text})
	}
	if len(parts) == 0 {
		return
	}
	jw.Obj()
	jw.Key("role")
	jw.Str("system")
	jw.Key("content")
	jw.Arr()
	for _, part := range parts {
		writeOpenAITextPart(jw, part.text, part.cacheControl)
	}
	jw.EndArr()
	jw.EndObj()
}

func openAITextPartRaw(block gjson.Result, preserveCacheControl bool) string {
	cacheControlRaw := ""
	if preserveCacheControl {
		if cc := block.Get("cache_control"); cc.Exists() {
			cacheControlRaw = sanitizedOpenRouterCacheControl(cc)
		}
	}
	inner := newJSONWriter()
	writeOpenAITextPart(inner, block.Get("text").String(), cacheControlRaw)
	return string(inner.Bytes())
}

func writeOpenAITextPart(jw *jsonWriter, text string, cacheControlRaw string) {
	jw.Obj()
	jw.Key("type")
	jw.Str("text")
	jw.Key("text")
	jw.Str(text)
	if cacheControlRaw != "" {
		jw.Key("cache_control")
		jw.Raw(cacheControlRaw)
	}
	jw.EndObj()
}

func sanitizedOpenRouterCacheControl(cc gjson.Result) string {
	if !cc.IsObject() {
		return ""
	}
	typ := cc.Get("type")
	if typ.Type != gjson.String || typ.String() != "ephemeral" {
		return ""
	}
	inner := newJSONWriter()
	inner.Obj()
	inner.Key("type")
	inner.Str(typ.String())
	if ttl := cc.Get("ttl"); ttl.Type == gjson.String && (ttl.String() == anthropicCacheTTLWire5m || ttl.String() == anthropicCacheTTLWire1h) {
		inner.Key("ttl")
		inner.Str(ttl.String())
	}
	inner.EndObj()
	return string(inner.Bytes())
}
