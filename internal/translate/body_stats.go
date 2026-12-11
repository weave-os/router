package translate

import (
	"strings"

	"github.com/tidwall/gjson"
)

type bodyStats struct {
	imageBytes          int
	imageB64Count       int
	imageTotalCount     int
	reasoningSigBytes   int
	reasoningIDBytes    int
	signatureFieldBytes int
}

func (e *RequestEnvelope) computeStats() bodyStats {
	stats := computeBodyStats(e.format, e.body)
	if e.format == FormatAnthropic {
		stats.signatureFieldBytes = base64SignatureBytes(e.body)
	}
	return stats
}

func (e *RequestEnvelope) bodyStats() bodyStats {
	if cached := e.stats.Load(); cached != nil {
		return *cached
	}
	computed := e.computeStats()
	e.stats.CompareAndSwap(nil, &computed)
	return computed
}

func computeBodyStats(format Format, body []byte) bodyStats {
	switch format {
	case FormatAnthropic:
		return anthropicBodyStats(body, true)
	case FormatOpenAI:
		return openAIBodyStats(body)
	case FormatGemini:
		return geminiBodyStats(body)
	default:
		return bodyStats{}
	}
}

func anthropicBodyStats(body []byte, includeReasoning bool) bodyStats {
	var stats bodyStats
	gjson.GetBytes(body, "messages").ForEach(func(_, msg gjson.Result) bool {
		stats.addAnthropicMessageStats(msg, includeReasoning)
		return true
	})
	return stats
}

func (stats *bodyStats) addAnthropicMessageStats(msg gjson.Result, includeReasoning bool) {
	msg.Get("content").ForEach(func(_, block gjson.Result) bool {
		switch block.Get("type").String() {
		case "image":
			stats.addAnthropicImageStats(block)
		case "tool_result":
			if includeReasoning {
				stats.reasoningIDBytes += reasoningCarrierBytes(block.Get("tool_use_id").String())
			}
			block.Get("content").ForEach(func(_, inner gjson.Result) bool {
				if inner.Get("type").String() == "image" {
					stats.addAnthropicImageStats(inner)
				}
				return true
			})
		case "thinking":
			if includeReasoning {
				stats.addAnthropicThinkingStats(block)
			}
		case "tool_use":
			if includeReasoning {
				stats.reasoningIDBytes += reasoningCarrierBytes(block.Get("id").String())
			}
		}
		return true
	})
}

func (stats *bodyStats) addAnthropicImageStats(block gjson.Result) {
	stats.imageTotalCount++
	data := block.Get("source.data")
	if !data.Exists() {
		return
	}
	stats.imageBytes += jsonStringBytes(data)
	stats.imageB64Count++
}

func (stats *bodyStats) addAnthropicThinkingStats(block gjson.Result) {
	signature := block.Get("signature").String()
	if _, ok := decodeOpenAIReasoningSignature(signature); ok {
		stats.reasoningSigBytes += len(signature)
	}
}

func reasoningCarrierBytes(id string) int {
	if clean, stripped := stripOpenAIReasoningCarrier(id); stripped {
		return len(id) - len(clean)
	}
	return 0
}

func openAIBodyStats(body []byte) bodyStats {
	var stats bodyStats
	gjson.GetBytes(body, "messages").ForEach(func(_, msg gjson.Result) bool {
		msg.Get("content").ForEach(func(_, part gjson.Result) bool {
			if part.Get("type").String() != "image_url" {
				return true
			}
			stats.imageTotalCount++
			raw := part.Get("image_url.url").Raw
			i := strings.Index(raw, dataURLBase64Marker)
			if i < 0 {
				return true
			}
			if n := len(raw) - i - len(dataURLBase64Marker) - 1; n > 0 {
				stats.imageBytes += n
				stats.imageB64Count++
			}
			return true
		})
		return true
	})
	return stats
}

func geminiBodyStats(body []byte) bodyStats {
	var stats bodyStats
	gjson.GetBytes(body, "contents").ForEach(func(_, content gjson.Result) bool {
		content.Get("parts").ForEach(func(_, part gjson.Result) bool {
			if part.Get("inlineData").Exists() || part.Get("inline_data").Exists() ||
				part.Get("fileData").Exists() || part.Get("file_data").Exists() {
				stats.imageTotalCount++
			}
			data := part.Get("inlineData.data")
			if !data.Exists() {
				data = part.Get("inline_data.data")
			}
			if data.Exists() {
				stats.imageBytes += jsonStringBytes(data)
				stats.imageB64Count++
			}
			return true
		})
		return true
	})
	return stats
}
