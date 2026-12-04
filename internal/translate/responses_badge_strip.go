package translate

import (
	"fmt"
	"strings"

	"github.com/tidwall/gjson"
)

func StripRoutingBadgeFromResponsesInput(body []byte) ([]byte, error) {
	input := gjson.GetBytes(body, "input")
	if !input.IsArray() {
		return body, nil
	}

	itemRaws := input.Array()
	newItemRaws := make([]string, 0, len(itemRaws))
	changed := false
	for _, item := range itemRaws {
		itemType := item.Get("type").Str
		if itemType != "message" && (itemType != "" || item.Get("role").Str == "") {
			newItemRaws = append(newItemRaws, item.Raw)
			continue
		}
		if item.Get("role").Str != "assistant" {
			newItemRaws = append(newItemRaws, item.Raw)
			continue
		}

		content := item.Get("content")
		if content.Type == gjson.String {
			stripped := stripResponsesTerminalBadges(content.Str)
			if stripped == content.Str {
				newItemRaws = append(newItemRaws, item.Raw)
				continue
			}
			if stripped == "" {
				changed = true
				continue
			}
			newItem, err := replaceResponsesField(item.Raw, "content", stripped)
			if err != nil {
				return nil, fmt.Errorf("strip Responses routing badge from string content: %w", err)
			}
			newItemRaws = append(newItemRaws, newItem)
			changed = true
			continue
		}
		if !content.IsArray() {
			newItemRaws = append(newItemRaws, item.Raw)
			continue
		}

		parts := content.Array()
		newPartRaws := make([]string, len(parts))
		for i, part := range parts {
			newPartRaws[i] = part.Raw
		}
		itemChanged := false
		dropItem := false
	contentParts:
		for partIndex, part := range parts {
			switch part.Get("type").Str {
			case "input_text", "output_text", "text":
				text := part.Get("text").Str
				stripped := stripResponsesTerminalBadges(text)
				if stripped != text {
					newPart, err := replaceResponsesField(part.Raw, "text", stripped)
					if err != nil {
						return nil, fmt.Errorf("strip Responses routing badge from content part: %w", err)
					}
					newPartRaws[partIndex] = newPart
					itemChanged = true
					changed = true
				}
				if stripped == "" && !responsesContentHasBody(parts, partIndex) {
					dropItem = true
					changed = true
				}
				break contentParts
			}
		}
		if dropItem {
			continue
		}
		if !itemChanged {
			newItemRaws = append(newItemRaws, item.Raw)
			continue
		}
		newContent := "[" + strings.Join(newPartRaws, ",") + "]"
		newItem, err := replaceResponsesRawField([]byte(item.Raw), "content", []byte(newContent))
		if err != nil {
			return nil, fmt.Errorf("replace Responses content after routing badge strip: %w", err)
		}
		newItemRaws = append(newItemRaws, string(newItem))
	}
	if !changed {
		return body, nil
	}
	return replaceResponsesRawField(body, "input", []byte("["+strings.Join(newItemRaws, ",")+"]"))
}
