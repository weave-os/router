package translate

import (
	"encoding/json"
	"weave-os/router/internal/observability"

	"github.com/tidwall/gjson"
)

func writeCachedResponsesTools(jw *jsonWriter, body []byte, target string, collect func(tools gjson.Result) []responsesFunctionTool) {
	tools := gjson.GetBytes(body, "tools")
	if !tools.Exists() {
		return
	}
	fragment, _ := cachedToolsFragment(target, tools.Raw, func(tools gjson.Result) ([]byte, error) {
		return responsesFunctionToolsFragment(collect(tools)), nil
	})
	if len(fragment) == 0 {
		return
	}
	jw.Key("tools")
	jw.RawBytes(fragment)
}

type responsesFunctionTool struct {
	name        string
	description gjson.Result
	schema      gjson.Result
}

func responsesFunctionToolsFragment(tools []responsesFunctionTool) []byte {
	if len(tools) == 0 {
		return nil
	}
	jw := newJSONWriter()
	jw.Arr()
	for i, tool := range tools {
		if i >= openAIMaxTools {
			break
		}
		var params any
		strict := false
		if tool.schema.Exists() {
			_ = json.Unmarshal([]byte(tool.schema.Raw), &params)
			params = inlineSchemaDefs(params)
			sanitizeOpenAIToolSchema(params)
			if strictParams, ok := strictifyOpenAISchema(params); ok {
				params = strictParams
				strict = true
			} else {
				if closedParams, ok := closeOpenAISchemaObjects(params); ok {
					params = closedParams
				}
				observability.Get().Info("Responses strictify fallback — emitting non-strict tool",
					"tool_name", tool.name)
			}
		}
		jw.Obj()
		jw.Key("type")
		jw.Str("function")
		jw.Key("name")
		jw.Str(sanitizeResponsesToolAlias(tool.name))
		if tool.description.Exists() {
			jw.Key("description")
			jw.Raw(tool.description.Raw)
		}
		paramBytes := emptyOpenAIToolParameters
		if params != nil {
			if marshaled, err := json.Marshal(params); err == nil {
				paramBytes = marshaled
			} else {
				strict = false
			}
		}
		jw.Key("parameters")
		jw.RawBytes(paramBytes)
		jw.Key("strict")
		jw.Bool(strict)
		jw.EndObj()
	}
	jw.EndArr()
	return jw.Bytes()
}
