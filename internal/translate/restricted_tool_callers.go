package translate

import "weave-os/router/internal/jsonpath"

func anthropicRestrictedToolCallers(body []byte) bool {
	tools := jsonpath.GetBytes(body, "tools")
	if !tools.IsArray() {
		return false
	}
	restricted := false
	tools.ForEach(func(_, tool jsonpath.Result) bool {
		restricted = requiresNativeToolCallers(tool.Get("allowed_callers"))
		return !restricted
	})
	return restricted
}

func requiresNativeToolCallers(callers jsonpath.Result) bool {
	if !callers.Exists() {
		return false
	}
	if !callers.IsArray() {
		return true
	}
	restricted := true
	callers.ForEach(func(_, caller jsonpath.Result) bool {
		restricted = caller.Type != jsonpath.String || caller.Str != "direct"
		return !restricted
	})
	return restricted
}
