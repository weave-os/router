package translate

import (
	"cmp"
	"slices"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

func anthropicMessagesInCallOrder(body []byte) gjson.Result {
	messages := gjson.GetBytes(body, "messages")
	if !messages.IsArray() {
		return messages
	}
	rank := make(map[string]int)
	var raws []string
	changed, repeated, inAssistantRun := false, false, false
	for _, msg := range messages.Array() {
		raw := msg.Raw
		if msg.Get("role").String() == "assistant" {
			if !inAssistantRun {
				clear(rank)
				repeated = false
			}
			inAssistantRun = true
			repeated = addToolUseRank(rank, msg.Get("content")) || repeated
		} else {
			inAssistantRun = false
			// A repeated id has no single call position, so keep the client's order.
			if content, ok := toolResultsByRank(msg.Get("content"), rank); ok && !repeated {
				if updated, err := sjson.SetRaw(raw, "content", content); err == nil {
					raw, changed = updated, true
				}
			}
		}
		raws = append(raws, raw)
	}
	if !changed {
		return messages
	}
	return gjson.Parse("[" + strings.Join(raws, ",") + "]")
}

func addToolUseRank(rank map[string]int, content gjson.Result) (repeated bool) {
	for _, block := range content.Array() {
		if block.Get("type").String() != "tool_use" {
			continue
		}
		id := block.Get("id").String()
		if _, seen := rank[id]; seen {
			repeated = true
			continue
		}
		rank[id] = len(rank)
	}
	return repeated
}

func toolResultsByRank(content gjson.Result, rank map[string]int) (string, bool) {
	if !content.IsArray() {
		return "", false
	}
	blocks := content.Array()
	var slots []int
	var results []gjson.Result
	for i, block := range blocks {
		if block.Get("type").String() == "tool_result" {
			slots = append(slots, i)
			results = append(results, block)
		}
	}
	position := func(result gjson.Result) int {
		if index, ok := rank[result.Get("tool_use_id").String()]; ok {
			return index
		}
		return len(rank)
	}
	byCall := func(a, b gjson.Result) int {
		return cmp.Compare(position(a), position(b))
	}
	if slices.IsSortedFunc(results, byCall) {
		return "", false
	}
	slices.SortStableFunc(results, byCall)
	for i, slot := range slots {
		blocks[slot] = results[i]
	}
	raws := make([]string, len(blocks))
	for i, block := range blocks {
		raws[i] = block.Raw
	}
	return "[" + strings.Join(raws, ",") + "]", true
}
