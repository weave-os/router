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
