package translate

import "github.com/tidwall/gjson"

func ResponsesInputImageCount(body []byte) int {
	return countInputImages(gjson.GetBytes(body, "input"))
}

func countInputImages(node gjson.Result) int {
	count := 0
	if node.IsObject() && node.Get("type").Str == "input_image" {
		count++
	}
	if node.IsObject() || node.IsArray() {
		node.ForEach(func(_, child gjson.Result) bool {
			count += countInputImages(child)
			return true
		})
	}
	return count
}
