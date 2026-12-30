package translate

import (
	"maps"
	"slices"
	"strings"

	"weave-os/router/internal/jsonpath"
)

func placeAnthropicSystemMessagesBytes(body []byte) ([]byte, error) {
	msgs := jsonpath.BorrowBytes(body, "messages")
	if !msgs.IsArray() {
		return body, nil
	}
	raws := make([]string, 0, len(msgs.Array()))
	for _, msg := range msgs.Array() {
		raws = append(raws, msg.Raw)
	}
	placed, moved := placeAnthropicSystemMessages(raws)
	if !moved {
		return body, nil
	}
	return jsonpath.SetRawBytes(body, "messages", []byte("["+strings.Join(placed, ",")+"]"))
}

func placeAnthropicSystemMessages(msgRaws []string) ([]string, bool) {
	layout := newAnthropicSystemLayout(msgRaws)
	moved := false
	for _, boundary := range slices.Sorted(maps.Keys(layout.runs)) {
		if !layout.validBoundary(boundary) && layout.relocate(boundary) {
			moved = true
		}
	}
	if !moved {
		return msgRaws, false
	}
	return layout.messages(), true
}

type anthropicLayoutMessage struct {
	raw string
	ttl anthropicCacheTTLSummary
}

type anthropicSystemLayout struct {
	turns      []jsonpath.Result
	turnTTLs   []anthropicCacheTTLSummary
	valid      []bool
	runs       map[int][]anthropicLayoutMessage
	directives map[int][]string
	movedIn    map[int]int
}

func newAnthropicSystemLayout(msgRaws []string) *anthropicSystemLayout {
	layout := &anthropicSystemLayout{
		runs:       map[int][]anthropicLayoutMessage{},
		directives: map[int][]string{},
		movedIn:    map[int]int{},
	}
	for _, raw := range msgRaws {
		msg := jsonpath.Parse(raw)
		if msg.Get("role").String() != "system" {
			layout.turns = append(layout.turns, msg)
			continue
		}
		boundary := len(layout.turns)
		if content := msg.Get("content"); content.IsArray() && len(content.Array()) == 0 {
			layout.directives[boundary] = append(layout.directives[boundary], raw)
		} else {
			layout.runs[boundary] = append(layout.runs[boundary], anthropicLayoutMessage{raw: raw})
		}
	}
	if len(layout.runs) == 0 {
		return layout
	}
	for _, turn := range layout.turns {
		layout.turnTTLs = append(layout.turnTTLs, summarizeAnthropicCacheTTLs(turn))
	}
	for boundary := 0; boundary <= len(layout.turns); boundary++ {
		layout.valid = append(layout.valid, boundary > 0 &&
			canPrecedeAnthropicSystem(layout.turns[boundary-1]) &&
			(boundary == len(layout.turns) || layout.turns[boundary].Get("role").String() == "assistant"))
	}
	for _, run := range layout.runs {
		for i := range run {
			run[i].ttl = summarizeAnthropicCacheTTLs(jsonpath.Parse(run[i].raw))
		}
	}
	return layout
}

func (l *anthropicSystemLayout) validBoundary(boundary int) bool {
	return l.valid[boundary]
}

func (l *anthropicSystemLayout) relocate(boundary int) bool {
	run := l.runs[boundary]
	delete(l.runs, boundary)
	for _, candidate := range validBoundariesNearest(boundary, len(l.turns), l.validBoundary) {
		existing, hadExisting := l.runs[candidate]
		if candidate > boundary {
			l.runs[candidate] = slices.Insert(slices.Clone(existing), l.movedIn[candidate], run...)
		} else {
			l.runs[candidate] = append(slices.Clone(existing), run...)
		}
		if l.cacheTTLsOrdered() {
			if candidate > boundary {
				l.movedIn[candidate] += len(run)
			}
			return true
		}
		if hadExisting {
			l.runs[candidate] = existing
		} else {
			delete(l.runs, candidate)
		}
	}
	l.runs[boundary] = run
	return false
}

func (l *anthropicSystemLayout) cacheTTLsOrdered() bool {
	seenFiveMinute := false
	accept := func(msg anthropicCacheTTLSummary) bool {
		if !msg.ordered || (seenFiveMinute && msg.oneHour) {
			return false
		}
		seenFiveMinute = seenFiveMinute || msg.fiveMinute
		return true
	}
	for boundary := 0; boundary <= len(l.turns); boundary++ {
		for _, msg := range l.runs[boundary] {
			if !accept(msg.ttl) {
				return false
			}
		}
		if boundary < len(l.turns) && !accept(l.turnTTLs[boundary]) {
			return false
		}
	}
	return true
}

func (l *anthropicSystemLayout) messages() []string {
	out := make([]string, 0, len(l.turns))
	for boundary := 0; boundary <= len(l.turns); boundary++ {
		out = append(out, l.directives[boundary]...)
		for _, msg := range l.runs[boundary] {
			out = append(out, msg.raw)
		}
		if boundary < len(l.turns) {
			out = append(out, l.turns[boundary].Raw)
		}
	}
	return out
}

func validBoundariesNearest(from, last int, valid func(int) bool) []int {
	var out []int
	for boundary := from + 1; boundary <= last; boundary++ {
		if valid(boundary) {
			out = append(out, boundary)
		}
	}
	for boundary := from - 1; boundary >= 0; boundary-- {
		if valid(boundary) {
			out = append(out, boundary)
		}
	}
	return out
}

func canPrecedeAnthropicSystem(msg jsonpath.Result) bool {
	switch msg.Get("role").String() {
	case "user":
		return true
	case "assistant":
		content := msg.Get("content").Array()
		if len(content) == 0 {
			return false
		}
		blockType := content[len(content)-1].Get("type").String()
		return strings.HasSuffix(blockType, "_tool_result") && blockType != "tool_result"
	default:
		return false
	}
}

type anthropicCacheTTLSummary struct {
	fiveMinute, oneHour, ordered bool
}

func summarizeAnthropicCacheTTLs(msg jsonpath.Result) anthropicCacheTTLSummary {
	summary := anthropicCacheTTLSummary{ordered: true}
	for _, block := range msg.Get("content").Array() {
		control := block.Get("cache_control")
		if !control.Exists() {
			continue
		}
		if control.Get("ttl").String() != anthropicCacheTTLWire1h {
			summary.fiveMinute = true
			continue
		}
		summary.oneHour = true
		if summary.fiveMinute {
			summary.ordered = false
		}
	}
	return summary
}
