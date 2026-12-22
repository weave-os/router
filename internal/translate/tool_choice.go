package translate

import "github.com/tidwall/gjson"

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
	r := gjson.GetBytes(body, "tool_choice")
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
		if name.Type != gjson.String || name.String() == "" {
			return toolChoiceUnrecognized, ""
		}
		return toolChoiceNamed, name.String()
	default:
		return toolChoiceUnrecognized, ""
	}
}

func openAIToolChoice(body []byte) (toolChoiceKind, string) {
	r := gjson.GetBytes(body, "tool_choice")
	if !r.Exists() {
		return toolChoiceAbsent, ""
	}
	if r.Type == gjson.String {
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
		if name.Type != gjson.String || name.String() == "" {
			return toolChoiceUnrecognized, ""
		}
		return toolChoiceNamed, name.String()
	}
	return toolChoiceUnrecognized, ""
}

func openAIAllowedTools(body []byte) (mode string, names []string, ok bool) {
	choice := gjson.GetBytes(body, "tool_choice")
	if choice.Get("type").String() != "allowed_tools" {
		return "", nil, false
	}
	tools := choice.Get("allowed_tools.tools")
	if !tools.IsArray() {
		tools = choice.Get("tools")
	}
	if !tools.IsArray() || len(tools.Array()) == 0 {
		return "", nil, false
	}
	mode = choice.Get("allowed_tools.mode").String()
	if mode == "" {
		mode = choice.Get("mode").String()
	}
	if mode != "auto" && mode != "required" {
		mode = "auto"
	}
	for _, tool := range tools.Array() {
		name := tool.Get("function.name").String()
		if name == "" {
			name = tool.Get("name").String()
		}
		if name != "" {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return "", nil, false
	}
	return mode, names, true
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
