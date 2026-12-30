package translate

import (
	"bufio"
	"bytes"
	"strings"

	"weave-os/router/internal/jsonpath"
)

func AnthropicClientResponseText(body []byte) string {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return ""
	}
	if jsonpath.ValidBytes(trimmed) {
		root := jsonpath.ParseBytes(trimmed)
		if root.IsObject() {
			return cleanAnthropicResponseText(anthropicResponseContentText(root.Get("content")))
		}
	}

	var out strings.Builder
	scanner := bufio.NewScanner(bytes.NewReader(trimmed))
	scanner.Buffer(make([]byte, 64*1024), len(trimmed)+1)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" || data == "[DONE]" || !jsonpath.Valid(data) {
			continue
		}
		event := jsonpath.Parse(data)
		if text := event.Get("delta.text"); text.Type == jsonpath.String {
			out.WriteString(text.String())
		}
		appendAnthropicResponseBlock(&out, event.Get("content_block"), false)
	}
	return cleanAnthropicResponseText(out.String())
}

func anthropicResponseContentText(content jsonpath.Result) string {
	if !content.IsArray() {
		return ""
	}
	var out strings.Builder
	content.ForEach(func(_, block jsonpath.Result) bool {
		appendAnthropicResponseBlock(&out, block, true)
		return true
	})
	return out.String()
}

func appendAnthropicResponseBlock(out *strings.Builder, block jsonpath.Result, newlineBeforeTool bool) {
	switch block.Get("type").String() {
	case "text":
		text := block.Get("text").String()
		if newlineBeforeTool && out.Len() > 0 && text != "" {
			out.WriteByte('\n')
		}
		out.WriteString(text)
	case "tool_use", "server_tool_use":
		if newlineBeforeTool && out.Len() > 0 {
			out.WriteByte('\n')
		}
		appendToolCallMarker(out, block.Get("name").String())
	}
}

func appendToolCallMarker(out *strings.Builder, name string) {
	name = strings.TrimSpace(name)
	if name == "" {
		name = "tool"
	}
	out.WriteString("[tool call] ")
	out.WriteString(name)
}

func cleanAnthropicResponseText(text string) string {
	return strings.TrimSpace(routingMarkerPattern.ReplaceAllString(text, ""))
}
