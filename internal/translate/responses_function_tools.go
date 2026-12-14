package translate

import (
	"encoding/json"

	"weave-os/router/internal/observability"

	"github.com/tidwall/gjson"
)

func writeResponsesToolsFromAnthropic(jw *jsonWriter, body []byte) error {
	return writeCachedResponsesTools(jw, body, "anthropic-responses", func(tools gjson.Result) []responsesFunctionTool {
		var collected []responsesFunctionTool
		tools.ForEach(func(_, tool gjson.Result) bool {
			collected = append(collected, responsesFunctionTool{
				name:        tool.Get("name").String(),
				description: tool.Get("description"),
				schema:      tool.Get("input_schema"),
			})
			return true
		})
		return collected
	})
}

func writeCachedResponsesTools(jw *jsonWriter, body []byte, target string, collect func(tools gjson.Result) []responsesFunctionTool) error {
	tools := gjson.GetBytes(body, "tools")
	if !tools.Exists() {
		return nil
	}
	fragment, err := cachedToolsFragment(target, tools.Raw, func(tools gjson.Result) ([]byte, error) {
		return responsesFunctionToolsFragment(collect(tools))
	})
	if err != nil {
		return err
	}
	if len(fragment) == 0 {
		return nil
	}
	jw.Key("tools")
	jw.RawBytes(fragment)
	return nil
}

type responsesFunctionTool struct {
	name        string
	description gjson.Result
	schema      gjson.Result
}

func responsesFunctionToolsFragment(tools []responsesFunctionTool) ([]byte, error) {
	if len(tools) == 0 {
		return nil, nil
	}
	jw := newJSONWriter()
	jw.Arr()
	budget := newRequestSchemaInlineBudget()
	for i, tool := range tools {
		if i >= openAIMaxTools {
			break
		}
		var params any
		strict := false
		if tool.schema.Exists() {
			_ = json.Unmarshal([]byte(tool.schema.Raw), &params)
			var err error
			params, err = inlineSchemaDefsWithBudget(params, budget.tool())
			if err != nil {
				return nil, err
			}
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
	return jw.Bytes(), nil
}

func (c *portableCodexResponsesConverter) portableSchema(parameters gjson.Result) (any, bool, bool) {
	var schema any
	if !parameters.IsObject() || json.Unmarshal([]byte(parameters.Raw), &schema) != nil {
		return nil, false, false
	}
	if !schemaContainsDefinitionsOrRefs(schema) {
		return schema, false, true
	}
	schema, err := inlineSchemaDefsWithBudget(schema, c.schemaBudget.tool())
	return schema, true, err == nil && !schemaContainsDefinitionsOrRefs(schema)
}
