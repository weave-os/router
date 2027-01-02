package translate

import "weave-os/router/internal/jsonpath"

type toolChoiceKind int

const (
	toolChoiceAbsent toolChoiceKind = iota
	toolChoiceAuto
	toolChoiceRequired
	toolChoiceNone
	toolChoiceNamed
	toolChoiceUnrecognized
)

func anthropicToolChoice(body []byte) (toolChoiceKind, string) {
	r := jsonpath.GetBytes(body, "tool_choice")
	if !r.Exists() {
		return toolChoiceAbsent, ""
	}
	if !r.IsObject() {
		return toolChoiceUnrecognized, ""
	}
	switch r.Get("type").String() {
	case "auto":
		return toolChoiceAuto, ""
	case "any":
		return toolChoiceRequired, ""
	case "none":
		return toolChoiceNone, ""
	case "tool":
		name := r.Get("name")
		if name.Type != jsonpath.String || name.String() == "" {
			return toolChoiceUnrecognized, ""
		}
		return toolChoiceNamed, name.String()
	default:
		return toolChoiceUnrecognized, ""
	}
}

func openAIToolChoice(body []byte) (toolChoiceKind, string) {
	r := jsonpath.GetBytes(body, "tool_choice")
	if !r.Exists() {
		return toolChoiceAbsent, ""
	}
	if r.Type == jsonpath.String {
		switch r.String() {
		case "auto":
			return toolChoiceAuto, ""
		case "required":
			return toolChoiceRequired, ""
		case "none":
			return toolChoiceNone, ""
		default:
			return toolChoiceUnrecognized, ""
		}
	}
	if r.IsObject() && r.Get("type").String() == "function" {
		name := r.Get("function.name")
		if name.Type != jsonpath.String || name.String() == "" {
			return toolChoiceUnrecognized, ""
		}
		return toolChoiceNamed, name.String()
	}
	return toolChoiceUnrecognized, ""
}

func writeOpenAIToolChoiceFromAnthropic(jw *jsonWriter, body []byte) {
	kind, name := anthropicToolChoice(body)
	switch kind {
	case toolChoiceAuto:
		jw.Key("tool_choice")
		jw.Str("auto")
	case toolChoiceRequired:
		jw.Key("tool_choice")
		jw.Str("required")
	case toolChoiceNone:
		jw.Key("tool_choice")
		jw.Str("none")
	case toolChoiceNamed:
		inner := newJSONWriter()
		inner.Obj()
		inner.Key("type")
		inner.Str("function")
		inner.Key("function")
		inner.Obj()
		inner.Key("name")
		inner.Str(sanitizeResponsesToolAlias(name))
		inner.EndObj()
		inner.EndObj()
		jw.Key("tool_choice")
		jw.RawBytes(inner.Bytes())
	case toolChoiceAbsent, toolChoiceUnrecognized:
	}
}

func openAIAllowedTools(body []byte) (map[string]bool, toolChoiceKind, bool) {
	tc := jsonpath.GetBytes(body, "tool_choice")
	if !tc.IsObject() || tc.Get("type").String() != "allowed_tools" {
		return nil, toolChoiceAbsent, false
	}
	kind := toolChoiceAuto
	if tc.Get("mode").String() == "required" {
		kind = toolChoiceRequired
	}
	names := make(map[string]bool)
	tc.Get("tools").ForEach(func(_, tool jsonpath.Result) bool {
		name := tool.Get("function.name").String()
		if name == "" {
			name = tool.Get("name").String()
		}
		if name != "" {
			names[name] = true
		}
		return true
	})
	return names, kind, true
}

func anthropicToolKept(tool jsonpath.Result, allowed map[string]bool, restricted bool) bool {
	fn := tool.Get("function")
	return fn.Exists() && (!restricted || allowed[fn.Get("name").String()])
}

func countAnthropicTools(tools jsonpath.Result, allowed map[string]bool, restricted bool) int {
	kept := 0
	tools.ForEach(func(_, tool jsonpath.Result) bool {
		if anthropicToolKept(tool, allowed, restricted) {
			kept++
		}
		return true
	})
	return kept
}

func hasAnthropicFunctionTools(body []byte) bool {
	found := false
	jsonpath.GetBytes(body, "tools").ForEach(func(_, tool jsonpath.Result) bool {
		found = tool.Get("function").Exists()
		return !found
	})
	return found
}

func writeAnthropicToolChoice(jw *jsonWriter, body []byte, autoOnly bool) {
	kind, name := openAIToolChoice(body)
	if allowed, allowedKind, restricted := openAIAllowedTools(body); restricted {
		if countAnthropicTools(jsonpath.GetBytes(body, "tools"), allowed, true) == 0 {
			return
		}
		kind = allowedKind
	}
	if autoOnly && (kind == toolChoiceRequired || kind == toolChoiceNamed) {
		kind = toolChoiceAuto
	}
	parallel := jsonpath.GetBytes(body, "parallel_tool_calls")
	disableParallel := isJSONBool(parallel) && !parallel.Bool() && hasAnthropicFunctionTools(body)
	if disableParallel && kind == toolChoiceAbsent {
		kind = toolChoiceAuto
	}
	var choiceType string
	switch kind {
	case toolChoiceAuto:
		choiceType = "auto"
	case toolChoiceRequired:
		choiceType = "any"
	case toolChoiceNamed:
		choiceType = "tool"
	default:
		return
	}
	tw := newJSONWriter()
	tw.Obj()
	tw.Key("type")
	tw.Str(choiceType)
	if kind == toolChoiceNamed {
		tw.Key("name")
		tw.Str(name)
	}
	if disableParallel {
		tw.Key("disable_parallel_tool_use")
		tw.Bool(true)
	}
	tw.EndObj()
	jw.Key("tool_choice")
	jw.Raw(string(tw.Bytes()))
}
