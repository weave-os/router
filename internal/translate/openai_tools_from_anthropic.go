package translate

import (
	"encoding/json"

	"github.com/tidwall/gjson"
)

func writeOpenAIToolsFromAnthropic(jw *jsonWriter, body []byte) {
	tools := gjson.GetBytes(body, "tools")
	if !tools.Exists() || !tools.IsArray() || tools.Get("#").Int() == 0 {
		return
	}
	fragment, _ := cachedToolsFragment("anthropic-openai", tools.Raw, buildOpenAIToolsFromAnthropic)
	jw.Key("tools")
	jw.RawBytes(fragment)
}

func buildOpenAIToolsFromAnthropic(tools gjson.Result) ([]byte, error) {
	jw := newJSONWriter()
	jw.Arr()
	count := 0
	tools.ForEach(func(_, tool gjson.Result) bool {
		if count >= openAIMaxTools {
			return false
		}
		count++
		var params any
		if schema := tool.Get("input_schema"); schema.Exists() {
			_ = json.Unmarshal([]byte(schema.Raw), &params)
			params = inlineSchemaDefs(params)
			sanitizeOpenAIToolSchema(params)
		}
		jw.Obj()
		jw.Key("type")
		jw.Str("function")
		jw.Key("function")
		jw.Obj()
		jw.Key("name")
		jw.Str(sanitizeResponsesToolAlias(tool.Get("name").String()))
		if desc := tool.Get("description"); desc.Exists() {
			jw.Key("description")
			jw.Raw(desc.Raw)
		}
		paramBytes := emptyOpenAIToolParameters
		if params != nil {
			if marshaled, err := json.Marshal(params); err == nil {
				paramBytes = marshaled
			}
		}
		jw.Key("parameters")
		jw.RawBytes(paramBytes)
		jw.EndObj()
		jw.EndObj()
		return true
	})
	jw.EndArr()
	return jw.Bytes(), nil
}
