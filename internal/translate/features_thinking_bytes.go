package translate

import (
	"bytes"

	"github.com/tidwall/gjson"
)

func rawJSONStringPayloadBytes(field gjson.Result) int {
	if field.Type != gjson.String || len(field.Raw) < 2 {
		return 0
	}
	return len(field.Raw) - 2
}

func (e *RequestEnvelope) anthropicStrippedThinkingBytes() int {
	if e.format != FormatAnthropic || !bytes.Contains(e.body, []byte("thinking")) {
		return 0
	}
	total := 0
	gjson.GetBytes(e.body, "messages").ForEach(func(_, message gjson.Result) bool {
		if message.Get("role").String() != "assistant" {
			return true
		}
		content := message.Get("content")
		if !content.IsArray() {
			return true
		}
		content.ForEach(func(_, block gjson.Result) bool {
			switch block.Get("type").String() {
			case "thinking":
				if _, routerMinted := decodeOpenAIReasoningSignature(block.Get("signature").String()); routerMinted {
					return true
				}
				total += rawJSONStringPayloadBytes(block.Get("thinking"))
			case "redacted_thinking":
				total += rawJSONStringPayloadBytes(block.Get("data"))
			}
			return true
		})
		return true
	})
	return total
}
