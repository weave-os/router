package translate

import "github.com/tidwall/gjson"

func rawJSONStringPayloadBytes(field gjson.Result) int {
	if field.Type != gjson.String || len(field.Raw) < 2 {
		return 0
	}
	return len(field.Raw) - 2
}

func (e *RequestEnvelope) HasAnthropicThinkingSignatures() bool {
	if e.format != FormatAnthropic {
		return false
	}
	found := false
	gjson.GetBytes(e.body, "messages").ForEach(func(_, message gjson.Result) bool {
		if message.Get("role").String() != "assistant" {
			return true
		}
		content := message.Get("content")
		if !content.IsArray() {
			return true
		}
		content.ForEach(func(_, block gjson.Result) bool {
			if block.Get("type").String() != "thinking" {
				return true
			}
			signature := block.Get("signature").String()
			if signature == "" {
				return true
			}
			if _, routerMinted := decodeOpenAIReasoningSignature(signature); routerMinted {
				return true
			}
			found = true
			return false
		})
		return !found
	})
	return found
}

func (e *RequestEnvelope) anthropicSignatureAndThinkingBytes() (routerSignatureBytes, strippedThinkingBytes int) {
	if e.format != FormatAnthropic {
		return 0, 0
	}
	gjson.GetBytes(e.body, "messages").ForEach(func(_, message gjson.Result) bool {
		isAssistant := message.Get("role").String() == "assistant"
		content := message.Get("content")
		if !content.IsArray() {
			return true
		}
		content.ForEach(func(_, block gjson.Result) bool {
			switch block.Get("type").String() {
			case "thinking":
				signature := block.Get("signature").String()
				if _, routerMinted := decodeOpenAIReasoningSignature(signature); routerMinted {
					routerSignatureBytes += len(signature)
					return true
				}
				if isAssistant {
					strippedThinkingBytes += rawJSONStringPayloadBytes(block.Get("thinking"))
				}
			case "redacted_thinking":
				if isAssistant {
					strippedThinkingBytes += rawJSONStringPayloadBytes(block.Get("data"))
				}
			}
			return true
		})
		return true
	})
	return routerSignatureBytes, strippedThinkingBytes
}
