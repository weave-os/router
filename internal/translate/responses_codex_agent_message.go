package translate

import (
	"strconv"
	"strings"

	"weave-os/router/internal/jsonpath"
)

func (c *portableCodexResponsesConverter) convertAgentMessage(item jsonpath.Result, path string) (map[string]any, bool) {
	content := item.Get("content")
	if !content.IsArray() {
		c.markNativeOnly("responses_agent_message_native_only", path)
		return nil, false
	}
	textParts := make([]string, 0, len(content.Array()))
	var encryptedPaths []string
	hasPlainText := false
	for index, part := range content.Array() {
		partPath := path + ".content." + strconv.Itoa(index)
		switch part.Get("type").Str {
		case "input_text", "output_text", "text":
			text := part.Get("text").Str
			textParts = append(textParts, text)
			hasPlainText = hasPlainText || strings.TrimSpace(text) != ""
		case "encrypted_content":
			encryptedPaths = append(encryptedPaths, partPath)
		default:
			c.markNativeOnly("responses_agent_message_native_only", partPath)
			return nil, false
		}
	}
	if !hasPlainText {
		for _, partPath := range encryptedPaths {
			c.tryDropLossy("responses_agent_message_native_only", partPath)
		}
		c.tryDropLossy("responses_agent_message_native_only", path)
		return nil, false
	}
	header := strings.TrimSpace(strings.Join(textParts, "\n"))
	payloadCode := "responses_agent_message_native_only"
	if codexAgentReplyToAncestor(item) {
		payloadCode = ReadableAgentReplyPayloadNativeOnly
	}
	for _, partPath := range encryptedPaths {
		c.tryDropLossy(payloadCode, partPath)
	}
	if len(encryptedPaths) > 0 {
		c.report("responses_agent_message_header_projected", "projected", path)
		return map[string]any{"role": EscalationRoleUser, "content": header}, true
	}
	c.report("responses_agent_message_projected", "projected", path)
	return map[string]any{"role": EscalationRoleUser, "content": strings.Join(textParts, "\n")}, true
}

func codexAgentReplyToAncestor(item jsonpath.Result) bool {
	author, recipient := item.Get("author").String(), item.Get("recipient").String()
	return validCodexAgentPath(author) && validCodexAgentPath(recipient) && strings.HasPrefix(author, recipient+"/")
}
