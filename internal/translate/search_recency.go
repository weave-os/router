package translate

import (
	"strings"

	"weave-os/router/internal/jsonpath"
	"weave-os/router/internal/websearch"
)

func (e *RequestEnvelope) IsNativeWebSearchSubTurn() bool {
	if e == nil || e.format != FormatAnthropic {
		return false
	}
	_, ok := websearch.DetectSearchTurn(e.body)
	return ok
}

func (e *RequestEnvelope) SearchToolUseRecency() int {
	switch e.format {
	case FormatAnthropic:
		if e.IsNativeWebSearchSubTurn() {
			return 0
		}
		return searchUseRecency(jsonpath.GetBytes(e.body, "messages"), anthropicSearchUse)
	case FormatOpenAI:
		items := jsonpath.GetBytes(e.body, "messages")
		if !items.Exists() {
			items = jsonpath.GetBytes(e.body, "input")
		}
		return searchUseRecency(items, openAISearchUse)
	default:
		return -1
	}
}

func searchUseRecency(items jsonpath.Result, usedFn func(jsonpath.Result) bool) int {
	recency := -1
	items.ForEach(func(_, item jsonpath.Result) bool {
		if usedFn(item) {
			recency = 0
			return true
		}
		if recency >= 0 && item.Get("role").String() == "assistant" {
			recency++
		}
		return true
	})
	return recency
}

func anthropicSearchUse(message jsonpath.Result) bool {
	used := false
	message.Get("content").ForEach(func(_, block jsonpath.Result) bool {
		switch block.Get("type").String() {
		case "server_tool_use", "web_search_tool_result", "web_fetch_tool_result":
			used = true
		case "tool_use":
			name := block.Get("name").String()
			used = name == "WebSearch" || name == "WebFetch"
		}
		return !used
	})
	return used
}

func openAISearchUse(item jsonpath.Result) bool {
	return strings.HasPrefix(item.Get("type").String(), "web_search_call")
}
