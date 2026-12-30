package translate

import (
	"encoding/base64"
	"encoding/json"
	"regexp"
	"strings"

	"weave-os/router/internal/jsonpath"
)

var commandReferencePattern = regexp.MustCompile(`(?m)^\[weave-router-command-v[0-9]+\]: <weave-router:[A-Za-z0-9_-]+>\r?$`)

func stripCommandReference(text string) string {
	location := commandReferencePattern.FindStringIndex(text)
	if location == nil {
		return text
	}
	reference := strings.TrimSpace(text[location[0]:location[1]])
	encoded := strings.TrimSuffix(strings.SplitN(reference, "weave-router:", 2)[1], ">")
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(encoded))
	var outcome CommandOutcome
	if err == nil && json.Unmarshal(raw, &outcome) == nil && outcome.Version == 1 && outcome.ID != "" && outcome.Command != "" {
		return strings.TrimLeft(text[location[1]:], "\r\n")
	}
	return commandReferencePattern.ReplaceAllString(text, "")
}

func (e *RequestEnvelope) StripCommandOutcomes() error {
	if !bodyMayContainCommandOutcome(e.body) {
		return nil
	}
	body, err := stripCommandOutcomes(e.body, "messages")
	if err != nil {
		return err
	}
	e.setBody(body)
	return nil
}

func StripCommandOutcomesFromResponsesInput(body []byte) ([]byte, error) {
	if !bodyMayContainCommandOutcome(body) {
		return body, nil
	}
	return stripCommandOutcomes(body, "input")
}

func stripCommandOutcomes(body []byte, collection string) ([]byte, error) {
	items := jsonpath.BorrowBytes(body, collection)
	if !items.IsArray() {
		return body, nil
	}
	itemList := items.Array()
	rebuilt := make([]string, 0, len(itemList))
	changed := false
	for _, item := range itemList {
		if item.Get("role").String() != "assistant" {
			rebuilt = append(rebuilt, item.Raw)
			continue
		}
		raw := []byte(item.Raw)
		control := item.Get("router_command").Exists() && item.Get("model").String() == "weave-router"
		var err error
		if item.Get("router_command").Exists() {
			raw, err = jsonpath.DeleteBytes(raw, "router_command")
			if err != nil {
				return nil, err
			}
		}
		content := item.Get("content")
		hasBody := content.Exists()
		if content.Type == jsonpath.String {
			stripped := stripCommandReference(content.String())
			if control {
				stripped = ""
			}
			hasBody = stripped != ""
			if stripped != content.String() {
				raw, err = jsonpath.SetBytes(raw, "content", stripped)
			}
		} else if content.IsArray() {
			partList := content.Array()
			blocks := make([]string, 0, len(partList))
			blocksChanged := false
			for _, part := range partList {
				switch part.Get("type").String() {
				case "text", "output_text", "input_text":
					text := part.Get("text").String()
					stripped := stripCommandReference(text)
					if control {
						stripped = ""
					}
					if stripped != text {
						blocksChanged = true
						if stripped == "" {
							continue
						}
						block, replaceErr := jsonpath.SetBytes([]byte(part.Raw), "text", stripped)
						if replaceErr != nil {
							return nil, replaceErr
						}
						blocks = append(blocks, string(block))
						continue
					}
				}
				blocks = append(blocks, part.Raw)
			}
			hasBody = len(blocks) > 0
			if blocksChanged {
				raw, err = jsonpath.SetRawBytes(raw, "content", []byte("["+strings.Join(blocks, ",")+"]"))
			}
		}
		if err != nil {
			return nil, err
		}
		if string(raw) != item.Raw {
			changed = true
			if !hasBody && len(item.Get("tool_calls").Array()) == 0 && !item.Get("reasoning_content").Exists() && !item.Get("reasoning").Exists() {
				continue
			}
		}
		rebuilt = append(rebuilt, string(raw))
	}
	if !changed {
		return body, nil
	}
	return jsonpath.SetRawBytes(body, collection, []byte("["+strings.Join(rebuilt, ",")+"]"))
}
