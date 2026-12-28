package translate

import (
	"encoding/json"

	"github.com/tidwall/gjson"
)

func writeAnthropicTools(jw *jsonWriter, body []byte) {
	tools := gjson.GetBytes(body, "tools")
	if !tools.Exists() || !tools.IsArray() || tools.Get("#").Int() == 0 {
		return
	}
	jw.Key("tools")
	jw.Arr()
	tools.ForEach(func(_, tool gjson.Result) bool {
		fn := tool.Get("function")
		if !fn.Exists() {
			return true
		}
		jw.Obj()
		jw.Key("name")
		jw.Str(fn.Get("name").String())
		if desc := fn.Get("description"); desc.Type == gjson.String {
			jw.Key("description")
			jw.Raw(desc.Raw)
		}
		jw.Key("input_schema")
		jw.Raw(anthropicToolSchemaRaw(fn.Get("parameters")))
		jw.EndObj()
		return true
	})
	jw.EndArr()
}

func anthropicToolSchemaRaw(schema gjson.Result) string {
	if schema.Type == gjson.Null {
		return string(emptyOpenAIToolParameters)
	}
	raw, err := json.Marshal(sanitizeAnthropicInputSchema(schema.Value()))
	if err != nil {
		return schema.Raw
	}
	return string(raw)
}

func hasAnthropicFunctionTools(body []byte) bool {
	found := false
	gjson.GetBytes(body, "tools").ForEach(func(_, tool gjson.Result) bool {
		found = tool.Get("function").Exists()
		return !found
	})
	return found
}

func writeAnthropicToolChoice(jw *jsonWriter, body []byte, autoOnly bool) {
	kind, name := openAIToolChoice(body)
	if autoOnly && (kind == toolChoiceRequired || kind == toolChoiceNamed) {
		kind = toolChoiceAuto
	}
	parallel := gjson.GetBytes(body, "parallel_tool_calls")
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
