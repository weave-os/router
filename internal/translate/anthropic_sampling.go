package translate

import (
	"weave-os/router/internal/router"

	"github.com/tidwall/gjson"
)

var anthropicSamplingParams = []string{"temperature", "top_p", "top_k"}

func writeAnthropicSamplingParams(jw *jsonWriter, body []byte, capabilities router.ModelSpec) {
	if capabilities.Supports(router.CapSamplingParamsUnsupported) {
		return
	}
	dropTopP := dropsTopPForTemperature(body, capabilities)
	for _, key := range anthropicSamplingParams {
		if key == "top_p" && dropTopP {
			continue
		}
		if value := gjson.GetBytes(body, key); value.Exists() {
			jw.Key(key)
			jw.Raw(value.Raw)
		}
	}
}

func rejectedSamplingParams(body []byte, capabilities router.ModelSpec) []string {
	if capabilities.Supports(router.CapSamplingParamsUnsupported) {
		var keys []string
		for _, key := range anthropicSamplingParams {
			if gjson.GetBytes(body, key).Exists() {
				keys = append(keys, key)
			}
		}
		return keys
	}
	if dropsTopPForTemperature(body, capabilities) {
		return []string{"top_p"}
	}
	return nil
}

func dropsTopPForTemperature(body []byte, capabilities router.ModelSpec) bool {
	return capabilities.Supports(router.CapTemperatureOrTopP) &&
		gjson.GetBytes(body, "temperature").Exists() &&
		gjson.GetBytes(body, "top_p").Exists()
}
