package translate

import (
	"strconv"
	"strings"

	"github.com/tidwall/gjson"
)

func convertResponsesInputItem(result *ResponsesConversion, item gjson.Result, index int) []map[string]any {
	path := "input." + strconv.Itoa(index)
	itemType := item.Get("type").Str
	if itemType == "function_call" || itemType == "function_call_output" {
		result.Requirements.FunctionTools = true
	}
	if itemType == "reasoning" {
		result.addReasoningInput(item, path)
		return nil
	}
	msgs, transforms, hasFiles, err := responsesInputItemToMessages(item, path)
	if err != nil {
		result.Requirements.NativeOnly = true
		result.Report = append(result.Report, ResponseTransform{Code: "responses_unknown_input_native_only", Action: "preserved", Path: path})
		return nil
	}
	if len(transforms) > 0 {
		result.Requirements.NativeOnly = true
		if hasFiles {
			result.Requirements.Files = true
		}
		result.Report = append(result.Report, transforms...)
	}
	return msgs
}

func responsesMessageContentToChatContent(content gjson.Result, role, contentPath string) (string, []map[string]any, []ResponseTransform, bool) {
	if content.Type == gjson.String {
		s := content.Str
		if role == "assistant" {
			s = responsesBadgePattern.ReplaceAllString(s, "")
		}
		return s, nil, nil, false
	}
	if !content.IsArray() {
		return "", nil, nil, false
	}
	var text strings.Builder
	var toolCalls []map[string]any
	var unsupported []ResponseTransform
	hasFiles := false
	firstAssistantTextStripped := false
	for index, part := range content.Array() {
		partType := part.Get("type").Str
		switch partType {
		case "input_text", "output_text", "text":
			s := part.Get("text").Str
			if role == "assistant" && !firstAssistantTextStripped {
				s = responsesBadgePattern.ReplaceAllString(s, "")
				firstAssistantTextStripped = true
			}
			text.WriteString(s)
		case "refusal":
			text.WriteString(part.Get("refusal").Str)
		case "tool_use":
			if role == "assistant" {
				toolCalls = append(toolCalls, map[string]any{
					"id":   part.Get("id").Str,
					"type": "function",
					"function": map[string]any{
						"name":      part.Get("name").Str,
						"arguments": part.Get("arguments").Str,
					},
				})
			}
		default:
			if partType == "input_file" {
				hasFiles = true
			}
			unsupported = append(unsupported, ResponseTransform{
				Code:   "responses_message_content_native_only",
				Action: "preserved",
				Path:   contentPath + "." + strconv.Itoa(index),
			})
		}
	}
	return text.String(), toolCalls, unsupported, hasFiles
}
