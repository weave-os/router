package translate

import "github.com/tidwall/gjson"

func anthropicRestrictedToolCallers(body []byte) bool {
	tools := gjson.GetBytes(body, "tools")
	if !tools.IsArray() {
		return false
	}
	restricted := false
	tools.ForEach(func(_, tool gjson.Result) bool {
		restricted = requiresNativeToolCallers(tool.Get("allowed_callers"))
		return !restricted
	})
	return restricted
}

func requiresNativeToolCallers(callers gjson.Result) bool {
	if !callers.Exists() {
		return false
	}
	if !callers.IsArray() {
		return true
	}
	restricted := true
	callers.ForEach(func(_, caller gjson.Result) bool {
		restricted = caller.Type != gjson.String || caller.Str != "direct"
		return !restricted
	})
	return restricted
}
