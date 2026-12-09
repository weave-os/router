package translate

import "github.com/tidwall/gjson"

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

var conversationMediaPartTypes = map[string]bool{
	"image_url": true, "input_image": true,
	"input_audio": true, "audio": true, "audio_url": true,
	"input_file": true, "file": true, "file_url": true,
}

func ConversationCarriesMedia(body []byte, field string) bool {
	found := false
	gjson.GetBytes(body, field).ForEach(func(_, item gjson.Result) bool {
		if typ := item.Get("type").Str; item.Get("role").Str == "" && typ != "function_call_output" && typ != "custom_tool_call_output" {
			return true
		}
		for _, parts := range []gjson.Result{item.Get("content"), item.Get("output")} {
			parts.ForEach(func(_, part gjson.Result) bool {
				found = conversationMediaPartTypes[part.Get("type").Str]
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
