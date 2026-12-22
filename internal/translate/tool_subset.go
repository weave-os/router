package translate

import "github.com/tidwall/gjson"

func openAIToolSubset(body []byte) bool {
	choice := gjson.GetBytes(body, "tool_choice")
	if choice.Get("type").String() != "allowed_tools" {
		return false
	}
	tools := choice.Get("allowed_tools.tools")
	if !tools.IsArray() {
		tools = choice.Get("tools")
	}
	return len(tools.Array()) > 1
}
