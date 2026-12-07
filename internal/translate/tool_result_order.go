package translate

import (
	"cmp"
	"slices"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

type positionedResult struct {
	block    gjson.Result
	position int
}

func anthropicMessagesInCallOrder(body []byte) gjson.Result {
	messages := gjson.GetBytes(body, "messages")
	if !messages.IsArray() {
		return messages
	}
	calls := make(map[string][]int)
	var raws []string
	callCount := 0
	changed, inAssistantRun := false, false
	for _, msg := range messages.Array() {
		raw := msg.Raw
		if msg.Get("role").String() == "assistant" {
			if !inAssistantRun {
				clear(calls)
				callCount = 0
			}
			inAssistantRun = true
			for _, block := range msg.Get("content").Array() {
				if block.Get("type").String() == "tool_use" {
					id := block.Get("id").String()
					calls[id] = append(calls[id], callCount)
					callCount++
				}
			}
		} else {
			inAssistantRun = false
			if content, ok := toolResultsInCallOrder(msg.Get("content"), calls, callCount); ok {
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

func toolResultsInCallOrder(content gjson.Result, calls map[string][]int, callCount int) (string, bool) {
	if !content.IsArray() {
		return "", false
	}
	blocks := content.Array()
	var slots []int
	var results []positionedResult
	seen := make(map[string]int)
	for i, block := range blocks {
		if block.Get("type").String() != "tool_result" {
			continue
		}
		id := block.Get("tool_use_id").String()
		position := callCount
		// The nth result for a repeated id answers the nth call with that id.
		if n := seen[id]; n < len(calls[id]) {
			position = calls[id][n]
		}
		seen[id]++
		slots = append(slots, i)
		results = append(results, positionedResult{block: block, position: position})
	}
	byCall := func(a, b positionedResult) int {
		return cmp.Compare(a.position, b.position)
	}
	if slices.IsSortedFunc(results, byCall) {
		return "", false
	}
	slices.SortStableFunc(results, byCall)
	for i, slot := range slots {
		blocks[slot] = results[i].block
	}
	raws := make([]string, len(blocks))
	for i, block := range blocks {
		raws[i] = block.Raw
	}
	return "[" + strings.Join(raws, ",") + "]", true
}
