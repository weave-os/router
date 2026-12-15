package translate

import (
	"github.com/tidwall/gjson"

	"weave-os/router/internal/router"
)

func ResponsesInputImageCount(body []byte) int {
	count := 0
	gjson.GetBytes(body, "input").ForEach(func(_, item gjson.Result) bool {
		for _, parts := range []gjson.Result{item.Get("content"), item.Get("output")} {
			parts.ForEach(func(_, part gjson.Result) bool {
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
		return conversationCarriesMedia(gjson.GetBytes(body, "input"), responsesMediaPartTypes, "content", "output")
	}
	return conversationCarriesMedia(gjson.GetBytes(body, "messages"), chatMediaPartTypes, "content")
}

func conversationCarriesMedia(items gjson.Result, partTypes map[string]bool, partFields ...string) bool {
	found := false
	items.ForEach(func(_, item gjson.Result) bool {
		if typ := item.Get("type").Str; item.Get("role").Str == "" && typ != "function_call_output" && typ != "custom_tool_call_output" {
			return true
		}
		for _, field := range partFields {
			item.Get(field).ForEach(func(_, part gjson.Result) bool {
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
