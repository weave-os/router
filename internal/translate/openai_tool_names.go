package translate

import (
	"fmt"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

var (
	anthropicRequestToolNamePaths = []string{"tools.#.name", "tool_choice.name", "messages.#.content.#.name"}
	openAIRequestToolNamePaths    = []string{"tools.#.function.name", "tool_choice.function.name", "messages.#.tool_calls.#.function.name"}
)

func openAIToolNameAliases(body []byte, paths []string) map[string]string {
	aliases := make(map[string]string)
	var add func(gjson.Result)
	add = func(value gjson.Result) {
		if value.IsArray() {
			for _, item := range value.Array() {
				add(item)
			}
			return
		}
		if value.Type != gjson.String {
			return
		}
		if alias := sanitizeResponsesToolAlias(value.Str); alias != value.Str {
			aliases[alias] = value.Str
		}
	}
	for _, path := range paths {
		add(gjson.GetBytes(body, path))
	}
	if len(aliases) == 0 {
		return nil
	}
	return aliases
}

func restoreOpenAIResponseToolNames(body []byte, names map[string]string) ([]byte, error) {
	var paths []string
	collect := func(path string, name gjson.Result) {
		if _, ok := names[name.String()]; ok {
			paths = append(paths, path)
		}
	}
	listOnly(gjson.GetBytes(body, "choices")).ForEach(func(choiceIndex, choice gjson.Result) bool {
		for _, field := range []string{"delta", "message"} {
			listOnly(choice.Get(field).Get("tool_calls")).ForEach(func(callIndex, call gjson.Result) bool {
				collect(fmt.Sprintf("choices.%d.%s.tool_calls.%d.function.name", choiceIndex.Int(), field, callIndex.Int()), call.Get("function").Get("name"))
				return true
			})
		}
		return true
	})
	collect("item.name", gjson.GetBytes(body, "item").Get("name"))
	collectOutput := func(path string, output gjson.Result) {
		listOnly(output).ForEach(func(outputIndex, item gjson.Result) bool {
			collect(fmt.Sprintf("%s.%d.name", path, outputIndex.Int()), item.Get("name"))
			return true
		})
	}
	collectOutput("output", gjson.GetBytes(body, "output"))
	collectOutput("response.output", gjson.GetBytes(body, "response").Get("output"))
	var err error
	for _, path := range paths {
		body, err = sjson.SetBytes(body, path, names[gjson.GetBytes(body, path).String()])
		if err != nil {
			return nil, fmt.Errorf("restore OpenAI tool name: %w", err)
		}
	}
	return body, nil
}
