package translate

import (
	"weave-os/router/internal/jsonpath"
	"weave-os/router/internal/router"
)

func ResponsesInputImageCount(body []byte) int {
	count := 0
	jsonpath.GetBytes(body, "input").ForEach(func(_, item jsonpath.Result) bool {
		for _, parts := range []jsonpath.Result{item.Get("content"), item.Get("output")} {
			parts.ForEach(func(_, part jsonpath.Result) bool {
				if part.Get("type").Str == "input_image" {
					count++
				}
				return true
			})
		}
		return true
	})
	return count
}

var (
	chatMediaPartTypes = map[string]bool{
		"image_url": true, "input_audio": true, "audio": true, "audio_url": true,
		"input_file": true, "file": true, "file_url": true,
	}
	responsesMediaPartTypes = map[string]bool{
		"input_image": true, "input_audio": true, "audio": true, "audio_url": true,
		"input_file": true, "file": true, "file_url": true,
	}
)

func ConversationCarriesMedia(body []byte, endpoint router.TranslationEndpoint) bool {
	if endpoint == router.EndpointOpenAIResponses {
		return conversationCarriesMedia(jsonpath.GetBytes(body, "input"), responsesMediaPartTypes, "content", "output")
	}
	return conversationCarriesMedia(jsonpath.GetBytes(body, "messages"), chatMediaPartTypes, "content")
}

func conversationCarriesMedia(items jsonpath.Result, partTypes map[string]bool, partFields ...string) bool {
	found := false
	items.ForEach(func(_, item jsonpath.Result) bool {
		if typ := item.Get("type").Str; item.Get("role").Str == "" && typ != "function_call_output" && typ != "custom_tool_call_output" {
			return true
		}
		for _, field := range partFields {
			item.Get(field).ForEach(func(_, part jsonpath.Result) bool {
				found = partTypes[part.Get("type").Str]
				return !found
			})
			if found {
				return false
			}
		}
		return true
	})
	return found
}
