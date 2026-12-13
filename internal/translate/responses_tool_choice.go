package translate

import (
	"encoding/json"

	"github.com/tidwall/gjson"
)

func responsesToolChoiceToChat(choice gjson.Result) any {
	if choice.Get("type").Str == "function" {
		if name := firstNonEmpty(choice.Get("name").Str, choice.Get("function.name").Str); name != "" {
			return map[string]any{"type": "function", "function": map[string]any{"name": name}}
		}
	}
	return json.RawMessage(choice.Raw)
}
