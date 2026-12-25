package translate

import (
	"strings"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router/catalog"

	"github.com/tidwall/gjson"
)

type openAIReasoningReplay struct {
	from int
	idx  int
}

func newOpenAIReasoningReplay(body []byte, messages gjson.Result, opts EmitOptions) *openAIReasoningReplay {
	if !chatReasoningReplayAllowed(opts) || gjson.GetBytes(body, "thinking.type").String() == "disabled" {
		return &openAIReasoningReplay{from: -1, idx: -1}
	}
	return &openAIReasoningReplay{from: latestUserPromptIndex(messages) + 1, idx: -1}
}

func chatReasoningReplayAllowed(opts EmitOptions) bool {
	switch {
	case reasoningDisabledForTarget(opts), isOpenAIReasoningTarget(opts), resolveReasoningEffortFor(opts) == "none":
		return false
	case opts.TargetProvider == providers.ProviderOpenAIGateway, opts.TargetProvider == providers.ProviderXAI:
		return false
	}
	return !catalog.ThinkTagReasoningFor(opts.TargetModel)
}

func (r *openAIReasoningReplay) next() bool {
	r.idx++
	return r.from >= 0 && r.idx >= r.from
}

func writeOpenAIReplayedReasoning(jw *jsonWriter, content gjson.Result) {
	var parts []string
	content.ForEach(func(_, block gjson.Result) bool {
		if block.Get("type").String() == "thinking" && block.Get("signature").String() == "" {
			if thinking := block.Get("thinking").String(); thinking != "" {
				parts = append(parts, thinking)
			}
		}
		return true
	})
	if len(parts) == 0 {
		return
	}
	jw.Key("reasoning_content")
	jw.Str(strings.Join(parts, ""))
}

func writeOpenAIAssistantFromAnthropic(jw *jsonWriter, msg gjson.Result, replayReasoning bool) {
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
		var textParts []string
		var toolCallRaws []string

		content.ForEach(func(_, block gjson.Result) bool {
			switch block.Get("type").String() {
			case "text":
				if text := block.Get("text").String(); text != "" {
					textParts = append(textParts, text)
				}
			case "tool_use":
				toolCallRaws = append(toolCallRaws, buildOpenAIToolCall(block))
			}
			return true
		})

		switch {
		case len(textParts) > 0:
			jw.Key("content")
			jw.Str(strings.Join(textParts, "\n"))
		case len(toolCallRaws) > 0:
			jw.Key("content")
			jw.Null()
		default:
			jw.Key("content")
			jw.Str("")
		}
		if replayReasoning {
			writeOpenAIReplayedReasoning(jw, content)
		}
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

func buildOpenAIToolCall(block gjson.Result) string {
	inner := newJSONWriter()
	inner.Obj()
	inner.Key("id")
	inner.Str(clampOpenAIToolCallID(block.Get("id").String()))
	inner.Key("type")
	inner.Str("function")
	inner.Key("function")
	inner.Obj()
	inner.Key("name")
	inner.Str(sanitizeResponsesToolAlias(block.Get("name").String()))
	inputRaw := block.Get("input").Raw
	if inputRaw == "" {
		inputRaw = "{}"
	}
	inner.Key("arguments")
	inner.Str(inputRaw)
	inner.EndObj()
	inner.EndObj()
	return string(inner.Bytes())
}
