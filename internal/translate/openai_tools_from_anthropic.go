package translate

import (
	"encoding/json"
	"fmt"

	"github.com/tidwall/gjson"
)

func writeOpenAIToolsFromAnthropic(jw *jsonWriter, body []byte) error {
	tools := gjson.GetBytes(body, "tools")
	if !tools.Exists() || !tools.IsArray() || tools.Get("#").Int() == 0 {
		return nil
	}
	fragment, err := cachedToolsFragment("anthropic-openai", tools.Raw, buildOpenAIToolsFromAnthropic)
	if err != nil {
		return err
	}
	jw.Key("tools")
	jw.RawBytes(fragment)
	return nil
}

func buildOpenAIToolsFromAnthropic(tools gjson.Result) ([]byte, error) {
	jw := newJSONWriter()
	jw.Arr()
	count := 0
	var buildErr error
	budget := newRequestSchemaInlineBudget()
	tools.ForEach(func(_, tool gjson.Result) bool {
		if count >= openAIMaxTools {
			return false
		}
		count++
		var params any
		if schema := tool.Get("input_schema"); schema.Exists() {
			_ = json.Unmarshal([]byte(schema.Raw), &params)
			var err error
			params, err = inlineSchemaDefsWithBudget(params, budget)
			if err != nil {
				buildErr = fmt.Errorf("tool %q schema: %w", tool.Get("name").String(), err)
				return false
			}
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
	if buildErr != nil {
		return nil, buildErr
	}
	jw.EndArr()
	return jw.Bytes(), nil
}
