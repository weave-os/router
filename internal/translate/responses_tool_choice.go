package translate

import (
	"encoding/json"

	"weave-os/router/internal/jsonpath"
)

func responsesToolChoiceToChat(choice jsonpath.Result) any {
	if choice.Get("type").Str == "function" {
		if name := firstNonEmpty(choice.Get("name").Str, choice.Get("function.name").Str); name != "" {
			return map[string]any{"type": "function", "function": map[string]any{"name": name}}
		}
	}
	return json.RawMessage(choice.Raw)
}
