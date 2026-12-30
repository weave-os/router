package translate

import (
	"strings"

	"weave-os/router/internal/jsonpath"
	"weave-os/router/internal/observability"
)

type MessageBlockPreview struct {
	Type    string
	Name    string
	Preview string
}

type MessagePreview struct {
	Role   string
	Blocks []MessageBlockPreview
}

func (e *RequestEnvelope) MessageTailPreview(n, maxLen int) []MessagePreview {
	if n <= 0 || maxLen <= 0 {
		return nil
	}
	switch e.format {
	case FormatAnthropic:
		return anthropicMessageTailPreview(e.body, n, maxLen)
	case FormatOpenAI:
		return openAIMessageTailPreview(e.body, n, maxLen)
	case FormatGemini:
		return geminiMessageTailPreview(e.body, n, maxLen)
	default:
		return nil
	}
}

func anthropicMessageTailPreview(body []byte, n, maxLen int) []MessagePreview {
	msgs := jsonpath.GetBytes(body, "messages")
	if !msgs.IsArray() {
		return nil
	}
	all := msgs.Array()
	if len(all) == 0 {
		return nil
	}
	start := len(all) - n
	if start < 0 {
		start = 0
	}
	out := make([]MessagePreview, 0, len(all)-start)
	for _, msg := range all[start:] {
		mp := MessagePreview{Role: msg.Get("role").String()}
		content := msg.Get("content")
		switch {
		case content.Type == jsonpath.String:
			mp.Blocks = append(mp.Blocks, MessageBlockPreview{
				Type:    "text",
				Preview: observability.Preview(content.String(), maxLen),
			})
		case content.IsArray():
			content.ForEach(func(_, block jsonpath.Result) bool {
				mp.Blocks = append(mp.Blocks, anthropicBlockPreview(block, maxLen))
				return true
			})
		}
		out = append(out, mp)
	}
	return out
}

func anthropicBlockPreview(block jsonpath.Result, maxLen int) MessageBlockPreview {
	t := block.Get("type").String()
	switch t {
	case "text":
		return MessageBlockPreview{Type: t, Preview: observability.Preview(block.Get("text").String(), maxLen)}
	case "tool_use":
		return MessageBlockPreview{
			Type:    t,
			Name:    observability.Preview(block.Get("name").String(), blockNameMaxLen),
			Preview: observability.Preview(block.Get("input").Raw, maxLen),
		}
	case "tool_result":
		return MessageBlockPreview{
			Type:    t,
			Name:    observability.Preview(block.Get("tool_use_id").String(), blockNameMaxLen),
			Preview: observability.Preview(toolResultContentText(block.Get("content")), maxLen),
		}
	default:
		return MessageBlockPreview{Type: t}
	}
}

func toolResultContentText(content jsonpath.Result) string {
	if content.Type == jsonpath.String {
		return content.String()
	}
	if !content.IsArray() {
		return ""
	}
	var b strings.Builder
	content.ForEach(func(_, part jsonpath.Result) bool {
		if part.Get("type").String() != "text" {
			return true
		}
		text := part.Get("text").String()
		if text == "" {
			return true
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(text)
		return true
	})
	return b.String()
}

func openAIMessageTailPreview(body []byte, n, maxLen int) []MessagePreview {
	msgs := jsonpath.GetBytes(body, "messages")
	if !msgs.IsArray() {
		return nil
	}
	all := msgs.Array()
	if len(all) == 0 {
		return nil
	}
	start := len(all) - n
	if start < 0 {
		start = 0
	}
	out := make([]MessagePreview, 0, len(all)-start)
	for _, msg := range all[start:] {
		role := msg.Get("role").String()
		mp := MessagePreview{Role: role}
		if text := openAIContentTextGJSON(msg.Get("content")); text != "" {
			mp.Blocks = append(mp.Blocks, MessageBlockPreview{
				Type:    "text",
				Preview: observability.Preview(text, maxLen),
			})
		}
		switch role {
		case "assistant":
			toolCalls := msg.Get("tool_calls")
			if toolCalls.IsArray() {
				toolCalls.ForEach(func(_, tc jsonpath.Result) bool {
					mp.Blocks = append(mp.Blocks, MessageBlockPreview{
						Type:    "tool_use",
						Name:    observability.Preview(tc.Get("function.name").String(), blockNameMaxLen),
						Preview: observability.Preview(tc.Get("function.arguments").String(), maxLen),
					})
					return true
				})
			}
		case "tool":
			id := observability.Preview(msg.Get("tool_call_id").String(), blockNameMaxLen)
			if len(mp.Blocks) > 0 {
				mp.Blocks[0].Type = "tool_result"
				mp.Blocks[0].Name = id
			} else if id != "" {
				mp.Blocks = append(mp.Blocks, MessageBlockPreview{
					Type: "tool_result",
					Name: id,
				})
			}
		}
		out = append(out, mp)
	}
	return out
}

func geminiMessageTailPreview(body []byte, n, maxLen int) []MessagePreview {
	contents := jsonpath.GetBytes(body, "contents")
	if !contents.IsArray() {
		return nil
	}
	all := contents.Array()
	if len(all) == 0 {
		return nil
	}
	start := len(all) - n
	if start < 0 {
		start = 0
	}
	out := make([]MessagePreview, 0, len(all)-start)
	for _, msg := range all[start:] {
		mp := MessagePreview{Role: msg.Get("role").String()}
		parts := msg.Get("parts")
		if parts.IsArray() {
			parts.ForEach(func(_, part jsonpath.Result) bool {
				mp.Blocks = append(mp.Blocks, geminiPartPreview(part, maxLen))
				return true
			})
		}
		out = append(out, mp)
	}
	return out
}

func geminiPartPreview(part jsonpath.Result, maxLen int) MessageBlockPreview {
	if text := part.Get("text").String(); text != "" {
		if part.Get("thought").Bool() {
			return MessageBlockPreview{Type: "thinking", Preview: observability.Preview(text, maxLen)}
		}
		return MessageBlockPreview{Type: "text", Preview: observability.Preview(text, maxLen)}
	}
	if fc := part.Get("functionCall"); fc.Exists() {
		return MessageBlockPreview{
			Type:    "tool_use",
			Name:    observability.Preview(fc.Get("name").String(), blockNameMaxLen),
			Preview: observability.Preview(fc.Get("args").Raw, maxLen),
		}
	}
	if fr := part.Get("functionResponse"); fr.Exists() {
		return MessageBlockPreview{
			Type:    "tool_result",
			Name:    observability.Preview(fr.Get("name").String(), blockNameMaxLen),
			Preview: observability.Preview(fr.Get("response").Raw, maxLen),
		}
	}
	if inlineData := part.Get("inlineData"); inlineData.Exists() {
		return MessageBlockPreview{Type: "image", Name: observability.Preview(inlineData.Get("mimeType").String(), blockNameMaxLen)}
	}
	if fileData := part.Get("fileData"); fileData.Exists() {
		return MessageBlockPreview{Type: "file", Name: observability.Preview(fileData.Get("mimeType").String(), blockNameMaxLen)}
	}
	return MessageBlockPreview{Type: "part"}
}

func (e *RequestEnvelope) SystemTextTail(maxLen int) (length int, head, tail string) {
	s := e.SystemText()
	length = len(s)
	if length == 0 || maxLen <= 0 {
		return length, "", ""
	}
	if length <= maxLen {
		return length, s, ""
	}
	return length, s[:maxLen], s[length-maxLen:]
}

const blockNameMaxLen = 48
