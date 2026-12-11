package translate

import "github.com/tidwall/gjson"

const dataURLBase64Marker = ";base64,"

func (e *RequestEnvelope) base64ImageStats() (bytes, count int) {
	stats := e.bodyStats()
	return stats.imageBytes, stats.imageB64Count
}

func jsonStringBytes(v gjson.Result) int {
	if n := len(v.Raw); n >= 2 {
		return n - 2
	}
	return 0
}

func anthropicImageBytes(body []byte) (total, count int) {
	stats := anthropicBodyStats(body, false)
	return stats.imageBytes, stats.imageB64Count
}
