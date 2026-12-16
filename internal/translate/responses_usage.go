package translate

import (
	"weave-os/router/internal/sse"

	"github.com/tidwall/gjson"
)

func (s *providerUsageState) observeResponsesServiceTier(data []byte, sink UsageSink) {
	s.observeOpenAIUsage(gjson.Result{}, gjson.GetBytes(data, "response.service_tier"), sink)
}

func (s *providerUsageState) extractFinalResponseObject(rest []byte, sink UsageSink) []byte {
	var out []byte
	for {
		event, n := splitBufferedResponsesEvent(rest)
		if n == 0 {
			break
		}
		rest = rest[n:]
		_, data := sse.ParseJSONEvent(event)
		if len(data) == 0 || !gjson.ValidBytes(data) {
			continue
		}
		switch gjson.GetBytes(data, "type").String() {
		case "response.created", "response.in_progress":
			s.observeResponsesServiceTier(data, sink)
		case "response.completed", "response.incomplete", "response.failed":
			if resp := gjson.GetBytes(data, "response"); resp.Exists() {
				out = []byte(resp.Raw)
			}
		}
	}
	return out
}
