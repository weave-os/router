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

type responsesChatContentAccumulator struct {
	role                       string
	text                       strings.Builder
	parts                      []map[string]any
	toolCalls                  []map[string]any
	unsupported                []ResponseTransform
	hasImages                  bool
	hasFiles                   bool
	firstAssistantTextStripped bool
}

func (a *responsesChatContentAccumulator) appendText(s string, stripBadge bool) {
	if stripBadge && a.role == "assistant" && !a.firstAssistantTextStripped {
		s = responsesBadgePattern.ReplaceAllString(s, "")
		a.firstAssistantTextStripped = true
	}
	a.text.WriteString(s)
	if s != "" {
		a.parts = append(a.parts, map[string]any{"type": "text", "text": s})
	}
}

func (a *responsesChatContentAccumulator) appendPart(part gjson.Result, partPath string) {
	partType := part.Get("type").Str
	switch partType {
	case "input_text", "output_text", "text":
		a.appendText(part.Get("text").Str, true)
	case "refusal":
		a.appendText(part.Get("refusal").Str, false)
	case "input_image":
		if img, ok := portableResponsesImage(part); a.role == "user" && ok {
			a.hasImages = true
			a.parts = append(a.parts, img)
			return
		}
		a.markUnsupported(partPath, false)
	case "tool_use":
		if a.role == "assistant" {
			a.toolCalls = append(a.toolCalls, map[string]any{
				"id":   part.Get("id").Str,
				"type": "function",
				"function": map[string]any{
					"name":      part.Get("name").Str,
					"arguments": part.Get("arguments").Str,
				},
			})
		}
	default:
		a.markUnsupported(partPath, partType == "input_file")
	}
}

func (a *responsesChatContentAccumulator) markUnsupported(partPath string, isFile bool) {
	if isFile {
		a.hasFiles = true
	}
	a.unsupported = append(a.unsupported, ResponseTransform{
		Code:   "responses_message_content_native_only",
		Action: "preserved",
		Path:   partPath,
	})
}

func responsesMessageContentToChatContent(content gjson.Result, role, contentPath string) (any, []map[string]any, []ResponseTransform, bool) {
	if content.Type == gjson.String {
		s := content.Str
		if role == "assistant" {
			s = responsesBadgePattern.ReplaceAllString(s, "")
		}
		return s, nil, nil, false
	}
	if !content.IsArray() {
		if content.Exists() && content.Type != gjson.Null {
			return "", nil, []ResponseTransform{{
				Code:   "responses_message_content_native_only",
				Action: "preserved",
				Path:   contentPath,
			}}, content.Get("type").Str == "input_file"
		}
		return "", nil, nil, false
	}
	acc := responsesChatContentAccumulator{role: role}
	for index, part := range content.Array() {
		acc.appendPart(part, contentPath+"."+strconv.Itoa(index))
	}
	if acc.hasImages {
		return acc.parts, acc.toolCalls, acc.unsupported, acc.hasFiles
	}
	return acc.text.String(), acc.toolCalls, acc.unsupported, acc.hasFiles
}
