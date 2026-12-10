package translate

import (
	"strconv"

	"github.com/tidwall/gjson"
)

func (r *ResponsesConversion) appendResponsesInput(messages []map[string]any, input gjson.Result) []map[string]any {
	for index, item := range input.Array() {
		path := "input." + strconv.Itoa(index)
		itemType := item.Get("type").Str
		if itemType == "function_call" || itemType == "function_call_output" {
			r.Requirements.FunctionTools = true
		}
		if itemType == "reasoning" {
			r.addReasoningInput(item, path)
			continue
		}
		converted, err := r.responsesInputItemMessages(item, path)
		if err != nil {
			r.markNativeOnly("responses_unknown_input_native_only", path)
			continue
		}
		messages = append(messages, converted...)
	}
	return messages
}

func (r *ResponsesConversion) responsesInputItemMessages(item gjson.Result, path string) ([]map[string]any, error) {
	itemType := item.Get("type").Str
	if itemType == "" && item.Get("role").Str != "" {
		itemType = "message"
	}
	if itemType == "message" {
		if message, ok := r.messageWithImages(item, path+".content"); ok {
			return []map[string]any{message}, nil
		}
	}
	return responsesInputItemToMessages(item)
}

func (r *ResponsesConversion) messageWithImages(item gjson.Result, path string) (map[string]any, bool) {
	content := item.Get("content")
	if !content.IsArray() {
		return nil, false
	}
	role := item.Get("role").Str
	if role == "" {
		role = "user"
	}
	parts := make([]map[string]any, 0, len(content.Array()))
	var projected []string
	for index, part := range content.Array() {
		partPath := path + "." + strconv.Itoa(index)
		if text, ok := responsesPartText(part); ok {
			parts = appendChatText(parts, text)
			continue
		}
		if !responsesMediaPartTypes[part.Get("type").Str] {
			continue
		}
		image, ok := portableResponsesInputImage(part)
		if !ok || role != "user" {
			r.markNativeOnly("responses_message_content_native_only", partPath)
			continue
		}
		parts = append(parts, image)
		projected = append(projected, partPath)
	}
	if len(projected) == 0 {
		return nil, false
	}
	for _, partPath := range projected {
		r.Report = append(r.Report, ResponseTransform{Code: "responses_message_image_projected", Action: "projected", Path: partPath})
	}
	return map[string]any{"role": role, "content": parts}, true
}

func (r *ResponsesConversion) markNativeOnly(code, path string) {
	r.Requirements.NativeOnly = true
	r.Report = append(r.Report, ResponseTransform{Code: code, Action: "preserved", Path: path})
}

func appendChatText(parts []map[string]any, text string) []map[string]any {
	if text == "" {
		return parts
	}
	if len(parts) > 0 {
		if previous, ok := parts[len(parts)-1]["text"].(string); ok {
			parts[len(parts)-1]["text"] = previous + text
			return parts
		}
	}
	return append(parts, map[string]any{"type": "text", "text": text})
}

func responsesPartText(part gjson.Result) (string, bool) {
	switch part.Get("type").Str {
	case "input_text", "output_text", "text":
		return part.Get("text").Str, true
	case "refusal":
		return part.Get("refusal").Str, true
	}
	return "", false
}

func portableResponsesInputImage(part gjson.Result) (map[string]any, bool) {
	if part.Get("type").Str != "input_image" {
		return nil, false
	}
	return portableResponsesImage(part)
}
