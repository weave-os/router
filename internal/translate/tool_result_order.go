package translate

import (
	"cmp"
	"slices"
	"strings"

	"weave-os/router/internal/jsonpath"
)

type anthropicCall struct {
	position int
	name     string
}

type anthropicCalls struct {
	byID           map[string][]anthropicCall
	count          int
	turnStart      int
	inAssistantRun bool
}

func (calls *anthropicCalls) beginMessage(role string) {
	if role == "system" {
		return
	}
	if role == "assistant" && !calls.inAssistantRun {
		calls.turnStart = calls.count + 1
	}
	calls.inAssistantRun = role == "assistant"
}

func (calls *anthropicCalls) add(block jsonpath.Result) {
	id := block.Get("id").String()
	if id == "" {
		return
	}
	if calls.byID == nil {
		calls.byID = make(map[string][]anthropicCall)
	}
	queue := calls.byID[id]
	if len(queue) > 0 && queue[0].position < calls.turnStart {
		queue = nil
	}
	calls.count++
	calls.byID[id] = append(queue, anthropicCall{position: calls.count, name: block.Get("name").String()})
}

func (calls *anthropicCalls) consume(id string) anthropicCall {
	queue := calls.byID[id]
	if len(queue) == 0 {
		return anthropicCall{}
	}
	if len(queue) > 1 {
		calls.byID[id] = queue[1:]
	}
	return queue[0]
}

type positionedResult struct {
	block    jsonpath.Result
	position int
}

func anthropicMessagesInCallOrder(body []byte) jsonpath.Result {
	messages := jsonpath.GetBytes(body, "messages")
	if !messages.IsArray() {
		return messages
	}
	var calls anthropicCalls
	var ordered strings.Builder
	var results []positionedResult
	offset := messages.Index
	messages.ForEach(func(_, msg jsonpath.Result) bool {
		role := msg.Get("role").String()
		if role == "assistant" && len(results) > 0 {
			offset = writeOrderedResults(&ordered, body, offset, results)
			results = results[:0]
		}
		calls.beginMessage(role)
		msg.Get("content").ForEach(func(_, block jsonpath.Result) bool {
			switch {
			case role == "assistant" && block.Get("type").String() == "tool_use":
				calls.add(block)
			case role == "user" && block.Get("type").String() == "tool_result":
				position := calls.consume(block.Get("tool_use_id").String()).position
				if position == 0 || position < calls.turnStart {
					position = calls.count + 1
				}
				results = append(results, positionedResult{block: block, position: position})
			}
			return true
		})
		return true
	})
	offset = writeOrderedResults(&ordered, body, offset, results)
	if ordered.Len() == 0 {
		return messages
	}
	ordered.Write(body[offset : messages.Index+len(messages.Raw)])
	return jsonpath.Parse(ordered.String())
}

func writeOrderedResults(out *strings.Builder, body []byte, offset int, results []positionedResult) int {
	byCall := func(a, b positionedResult) int {
		return cmp.Compare(a.position, b.position)
	}
	if slices.IsSortedFunc(results, byCall) {
		return offset
	}
	sorted := slices.Clone(results)
	slices.SortStableFunc(sorted, byCall)
	for i, slot := range results {
		out.Write(body[offset:slot.block.Index])
		out.WriteString(sorted[i].block.Raw)
		offset = slot.block.Index + len(slot.block.Raw)
	}
	return offset
}
