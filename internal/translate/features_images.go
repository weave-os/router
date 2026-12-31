package translate

import (
	"strings"

	"weave-os/router/internal/jsonpath"
)

const dataURLBase64Marker = ";base64,"

func (e *RequestEnvelope) ImageCount() int {
	return e.bodyStats().imageBlocks
}

func mayContainJSONString(raw, quoted string) bool {
	if strings.Contains(raw, quoted) {
		return true
	}
	for {
		_, escape, found := strings.Cut(raw, `\u00`)
		if !found {
			return false
		}
		if escape != "" && escape[0] >= '5' && escape[0] <= '7' {
			return true
		}
		raw = escape
	}
}

func (e *RequestEnvelope) countImageBlocks() int {
	switch e.format {
	case FormatAnthropic:
		return anthropicImageCount(e.structuralBody())
	case FormatOpenAI:
		return openAIImageCount(e.body)
	case FormatGemini:
		return geminiImageCount(e.body)
	default:
		return 0
	}
}

func (e *RequestEnvelope) HasImages() bool {
	return e.ImageCount() > 0
}

func (e *RequestEnvelope) base64ImageStats() (bytes, count int) {
	switch e.format {
	case FormatAnthropic:
		bytes, count = anthropicImageBytes(e.structuralBody())
		if e.routeShape != nil {
			bytes += e.routeShape.omittedImageBytes
		}
		return bytes, count
	case FormatOpenAI:
		return openAIImageBytes(e.body)
	case FormatGemini:
		return geminiImageBytes(e.body)
	default:
		return 0, 0
	}
}

func jsonStringBytes(v jsonpath.Result) int {
	if n := len(v.Raw); n >= 2 {
		return n - 2
	}
	return 0
}

func anthropicImageBytes(body []byte) (total, count int) {
	forEachAnthropicImage(body, func(block jsonpath.Result) {
		if data := block.Get("source.data"); data.Exists() {
			total += jsonStringBytes(data)
			count++
		}
	})
	return total, count
}

func openAIImageBytes(body []byte) (total, count int) {
	jsonpath.BorrowBytes(body, "messages").ForEach(func(_, msg jsonpath.Result) bool {
		if !mayContainJSONString(msg.Raw, `"image_url"`) {
			return true
		}
		msg.Get("content").ForEach(func(_, part jsonpath.Result) bool {
			if part.Get("type").String() != "image_url" {
				return true
			}
			raw := part.Get("image_url.url").Raw
			i := strings.Index(raw, dataURLBase64Marker)
			if i < 0 {
				return true
			}

			if n := len(raw) - i - len(dataURLBase64Marker) - 1; n > 0 {
				total += n
				count++
			}
			return true
		})
		return true
	})
	return total, count
}

func geminiImageBytes(body []byte) (total, count int) {
	jsonpath.GetBytes(body, "contents").ForEach(func(_, content jsonpath.Result) bool {
		content.Get("parts").ForEach(func(_, part jsonpath.Result) bool {
			data := part.Get("inlineData.data")
			if !data.Exists() {
				data = part.Get("inline_data.data")
			}
			if data.Exists() {
				total += jsonStringBytes(data)
				count++
			}
			return true
		})
		return true
	})
	return total, count
}
