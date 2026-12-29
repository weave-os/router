package translate

import (
	"fmt"

	"weave-os/router/internal/jsonpath"
)

var (
	anthropicRequestToolNamePaths = []string{"tools.#.name", "tool_choice.name", "messages.#.content.#.name"}
	openAIRequestToolNamePaths    = []string{"tools.#.function.name", "tool_choice.function.name", "messages.#.tool_calls.#.function.name"}
)

func openAIToolNameAliases(body []byte, paths []string) map[string]string {
	aliases := make(map[string]string)
	var add func(jsonpath.Result)
	add = func(value jsonpath.Result) {
		if value.IsArray() {
			for _, item := range value.Array() {
				add(item)
			}
			return
		}
		if value.Type != jsonpath.String {
			return
		}
		if alias := sanitizeResponsesToolAlias(value.Str); alias != value.Str {
			aliases[alias] = value.Str
		}
	}
	for _, path := range paths {
		add(jsonpath.GetBytes(body, path))
	}
	if len(aliases) == 0 {
		return nil
	}
	return aliases
}

func restoreOpenAIResponseToolNames(body []byte, names map[string]string) ([]byte, error) {
	var paths []string
	collect := func(path string, name jsonpath.Result) {
		if _, ok := names[name.String()]; ok {
			paths = append(paths, path)
		}
	}
	listOnly(jsonpath.GetBytes(body, "choices")).ForEach(func(choiceIndex, choice jsonpath.Result) bool {
		for _, field := range []string{"delta", "message"} {
			listOnly(choice.Get(field).Get("tool_calls")).ForEach(func(callIndex, call jsonpath.Result) bool {
				collect(fmt.Sprintf("choices.%d.%s.tool_calls.%d.function.name", choiceIndex.Int(), field, callIndex.Int()), call.Get("function").Get("name"))
				return true
			})
		}
		return true
	})
	collect("item.name", jsonpath.GetBytes(body, "item").Get("name"))
	collectOutput := func(path string, output jsonpath.Result) {
		listOnly(output).ForEach(func(outputIndex, item jsonpath.Result) bool {
			collect(fmt.Sprintf("%s.%d.name", path, outputIndex.Int()), item.Get("name"))
			return true
		})
	}
	collectOutput("output", jsonpath.GetBytes(body, "output"))
	collectOutput("response.output", jsonpath.GetBytes(body, "response").Get("output"))
	var err error
	for _, path := range paths {
		body, err = jsonpath.SetBytes(body, path, names[jsonpath.GetBytes(body, path).String()])
		if err != nil {
			return nil, fmt.Errorf("restore OpenAI tool name: %w", err)
		}
	}
	return body, nil
}
