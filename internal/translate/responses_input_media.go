package translate

import (
	"encoding/json"
	"fmt"
	"maps"
	"strconv"
	"strings"

	"github.com/tidwall/gjson"
)

type responsesToolImages struct {
	callIDs        []string
	byCall         map[string][]map[string]any
	routingCallIDs map[int]string
}

func (t *responsesToolImages) add(callID string, images []map[string]any) {
	if len(images) == 0 {
		return
	}
	if t.byCall == nil {
		t.byCall = make(map[string][]map[string]any)
	}
	if _, seen := t.byCall[callID]; !seen {
		t.callIDs = append(t.callIDs, callID)
	}
	t.byCall[callID] = append(t.byCall[callID], images...)
}

func (t *responsesToolImages) flush(messages []map[string]any) []map[string]any {
	if len(t.callIDs) == 0 {
		return messages
	}
	messages = append(messages, toolImagesMessage(t.callIDs, t.byCall))
	if t.routingCallIDs == nil {
		t.routingCallIDs = make(map[int]string)
	}
	t.routingCallIDs[len(messages)-1] = t.callIDs[len(t.callIDs)-1]
	t.callIDs, t.byCall = nil, nil
	return messages
}

func toolImagesMessage(callIDs []string, images map[string][]map[string]any) map[string]any {
	var content []map[string]any
	for _, callID := range callIDs {
		content = append(content, map[string]any{"type": "text", "text": "Images returned by tool call " + callID + ":"})
		content = append(content, images[callID]...)
	}
	return map[string]any{"role": "user", "content": content}
}

func tagToolImageMessages(routing, messages []map[string]any, callIDs map[int]string, offset int) {
	for index, callID := range callIDs {
		index += offset
		routing[index] = maps.Clone(messages[index])
		routing[index]["role"] = EscalationRoleTool
		routing[index]["tool_call_id"] = callID
	}
}

func responsesToolImageRoutingBody(out map[string]any, messages []map[string]any, callIDs map[int]string) ([]byte, error) {
	if len(callIDs) == 0 {
		return nil, nil
	}
	routing := append([]map[string]any(nil), messages...)
	tagToolImageMessages(routing, messages, callIDs, 0)
	out["messages"] = routing
	body, err := json.Marshal(out)
	if err != nil {
		return nil, fmt.Errorf("marshal Responses routing history: %w", err)
	}
	return body, nil
}

func (r *ResponsesConversion) appendResponsesInput(messages []map[string]any, input gjson.Result) ([]map[string]any, map[int]string) {
	var toolImages responsesToolImages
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
		converted, err := r.responsesInputItemMessages(item, path, &toolImages)
		if err != nil {
			r.markNativeOnly("responses_unknown_input_native_only", path)
			continue
		}
		if itemType != "function_call_output" && len(converted) > 0 {
			messages = toolImages.flush(messages)
		}
		messages = append(messages, converted...)
	}
	return toolImages.flush(messages), toolImages.routingCallIDs
}

func (r *ResponsesConversion) responsesInputItemMessages(item gjson.Result, path string, toolImages *responsesToolImages) ([]map[string]any, error) {
	itemType := item.Get("type").Str
	if itemType == "" && item.Get("role").Str != "" {
		itemType = "message"
	}
	switch itemType {
	case "message":
		if message, ok := r.messageWithImages(item, path+".content"); ok {
			return []map[string]any{message}, nil
		}
	case "function_call_output":
		if output := item.Get("output"); output.IsArray() {
			return []map[string]any{r.toolOutputMessage(item, output, path+".output", toolImages)}, nil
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

func (r *ResponsesConversion) toolOutputMessage(item, output gjson.Result, path string, toolImages *responsesToolImages) map[string]any {
	callID := item.Get("call_id").Str
	texts := make([]string, 0, len(output.Array()))
	var images []map[string]any
	for index, part := range output.Array() {
		partPath := path + "." + strconv.Itoa(index)
		if text, ok := responsesPartText(part); ok {
			texts = append(texts, text)
			continue
		}
		if !responsesMediaPartTypes[part.Get("type").Str] {
			continue
		}
		image, ok := portableResponsesInputImage(part)
		if !ok || callID == "" {
			r.markNativeOnly("responses_tool_output_native_only", partPath)
			continue
		}
		images = append(images, image)
		r.Report = append(r.Report, ResponseTransform{Code: "responses_tool_output_image_hoisted", Action: "projected", Path: partPath})
	}
	toolImages.add(callID, images)
	message := map[string]any{"role": "tool", "content": strings.Join(texts, "\n")}
	if callID != "" {
		message["tool_call_id"] = callID
	}
	return message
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
