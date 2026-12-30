package translate

import (
	"strings"

	"weave-os/router/internal/jsonpath"
)

func (e *RequestEnvelope) CoalesceDuplicateToolResults() int {
	if e == nil {
		return 0
	}
	switch e.format {
	case FormatOpenAI:
		return e.coalesceOpenAIToolResults()
	case FormatAnthropic:
		return e.coalesceAnthropicToolResults()
	default:
		return 0
	}
}

type toolResultKey struct {
	id   string
	call int
}

func (e *RequestEnvelope) coalesceOpenAIToolResults() int {
	msgs := jsonpath.BorrowBytes(e.body, "messages")
	if !msgs.IsArray() {
		return 0
	}
	all := msgs.Array()
	keys := make([]toolResultKey, len(all))
	groups := make(map[toolResultKey][]jsonpath.Result)
	calls := make(map[string]int)
	duplicated := false
	for i, m := range all {
		switch m.Get("role").String() {
		case "assistant":
			m.Get("tool_calls").ForEach(func(_, tc jsonpath.Result) bool {
				if id := tc.Get("id").String(); id != "" {
					calls[id]++
				}
				return true
			})
		case "tool":
			id := m.Get("tool_call_id").String()
			if id == "" {
				continue
			}
			k := toolResultKey{id: id, call: calls[id]}
			keys[i] = k
			groups[k] = append(groups[k], m.Get("content"))
			duplicated = duplicated || len(groups[k]) > 1
		}
	}
	if !duplicated {
		return 0
	}

	out := make([]string, 0, len(all))
	seen := make(map[toolResultKey]struct{}, len(groups))
	removed := 0
	for i, m := range all {
		k := keys[i]
		group := groups[k]
		if k.id == "" || len(group) < 2 {
			out = append(out, m.Raw)
			continue
		}
		if _, ok := seen[k]; ok {
			removed++
			continue
		}
		seen[k] = struct{}{}
		merged, err := jsonpath.SetRawBytes([]byte(m.Raw), "content", []byte(mergeToolResultContents(group)))
		if err != nil {
			return 0
		}
		out = append(out, string(merged))
	}
	body, err := jsonpath.SetRawBytes(e.body, "messages", []byte("["+strings.Join(out, ",")+"]"))
	if err != nil {
		return 0
	}
	e.setBody(body)
	return removed
}

type anthropicToolResult struct {
	content      jsonpath.Result
	isError      bool
	cacheControl string
	pos          int
}

type anthropicCacheMarker struct {
	pos int
	key toolResultKey
}

func (e *RequestEnvelope) coalesceAnthropicToolResults() int {
	msgs := jsonpath.BorrowBytes(e.body, "messages")
	if !msgs.IsArray() {
		return 0
	}
	all := msgs.Array()
	blockKeys := make([][]toolResultKey, len(all))
	groups := make(map[toolResultKey][]anthropicToolResult)
	var markers []anthropicCacheMarker
	var calls anthropicCalls
	duplicated := false
	pos := 0
	for i, m := range all {
		role := m.Get("role").String()
		calls.beginMessage(role)
		content := m.Get("content")
		if !content.IsArray() {
			continue
		}
		content.ForEach(func(_, block jsonpath.Result) bool {
			blockPos := pos
			pos++
			var k toolResultKey
			switch {
			case role == "assistant" && block.Get("type").String() == "tool_use":
				calls.add(block)
			case role == "user" && block.Get("type").String() == "tool_result":
				if id := block.Get("tool_use_id").String(); id != "" {
					k = toolResultKey{id: id, call: calls.consume(id).position}
					groups[k] = append(groups[k], anthropicToolResult{
						content:      block.Get("content"),
						isError:      block.Get("is_error").Bool(),
						cacheControl: block.Get("cache_control").Raw,
						pos:          blockPos,
					})
					duplicated = duplicated || len(groups[k]) > 1
				}
			}
			blockKeys[i] = append(blockKeys[i], k)
			if block.Get("cache_control").Exists() {
				markers = append(markers, anthropicCacheMarker{pos: blockPos, key: k})
			}
			return true
		})
	}
	if !duplicated {
		return 0
	}

	out := make([]string, 0, len(all))
	seen := make(map[toolResultKey]struct{}, len(groups))
	removed := 0
	for i, m := range all {
		content := m.Get("content")
		if m.Get("role").String() != "user" || !content.IsArray() {
			out = append(out, m.Raw)
			continue
		}
		changed := false
		var kept []string
		var mergeErr error
		blockIdx := 0
		content.ForEach(func(_, block jsonpath.Result) bool {
			k := blockKeys[i][blockIdx]
			blockIdx++
			group := groups[k]
			if k.id == "" || len(group) < 2 {
				kept = append(kept, block.Raw)
				return true
			}
			changed = true
			if _, ok := seen[k]; ok {
				removed++
				return true
			}
			seen[k] = struct{}{}
			merged, err := mergeAnthropicToolResultBlock(block, k, group, markers)
			if err != nil {
				mergeErr = err
				return false
			}
			kept = append(kept, merged)
			return true
		})
		if mergeErr != nil {
			return 0
		}
		if !changed {
			out = append(out, m.Raw)
			continue
		}
		if len(kept) == 0 {
			continue
		}
		rebuilt, err := jsonpath.SetRawBytes([]byte(m.Raw), "content", []byte("["+strings.Join(kept, ",")+"]"))
		if err != nil {
			return 0
		}
		out = append(out, string(rebuilt))
	}
	body, err := jsonpath.SetRawBytes(e.body, "messages", []byte("["+strings.Join(out, ",")+"]"))
	if err != nil {
		return 0
	}
	e.setBody(body)
	return removed
}

func mergeAnthropicToolResultBlock(first jsonpath.Result, k toolResultKey, group []anthropicToolResult, markers []anthropicCacheMarker) (string, error) {
	contents := make([]jsonpath.Result, 0, len(group))
	isError := false
	for _, r := range group {
		contents = append(contents, r.content)
		isError = isError || r.isError
	}
	out, err := jsonpath.SetRawBytes([]byte(first.Raw), "content", []byte(mergeToolResultContents(contents)))
	if err != nil {
		return "", err
	}
	if isError {
		if out, err = jsonpath.SetBytes(out, "is_error", true); err != nil {
			return "", err
		}
	}
	if group[0].cacheControl != "" {
		return string(out), nil
	}
	for _, r := range group[1:] {
		if r.cacheControl == "" {
			continue
		}
		if cacheMarkerBetween(markers, k, group[0].pos, r.pos) {
			break
		}
		if out, err = jsonpath.SetRawBytes(out, "cache_control", []byte(r.cacheControl)); err != nil {
			return "", err
		}
		break
	}
	return string(out), nil
}

func cacheMarkerBetween(markers []anthropicCacheMarker, k toolResultKey, from, to int) bool {
	for _, m := range markers {
		if m.pos > from && m.pos < to && m.key != k {
			return true
		}
	}
	return false
}

func textPart(text string) string {
	jw := newJSONWriter()
	jw.Obj()
	jw.Key("type")
	jw.Str("text")
	jw.Key("text")
	jw.Str(text)
	jw.EndObj()
	return string(jw.Bytes())
}

func mergeToolResultContents(contents []jsonpath.Result) string {
	allStrings := true
	for _, c := range contents {
		if c.IsArray() {
			allStrings = false
			break
		}
	}
	if allStrings {
		texts := make([]string, 0, len(contents))
		for _, c := range contents {
			if c.Type == jsonpath.String && c.Str != "" {
				texts = append(texts, c.Str)
			}
		}
		jw := newJSONWriter()
		jw.Str(strings.Join(texts, "\n\n"))
		return string(jw.Bytes())
	}
	var parts []string
	for _, c := range contents {
		switch {
		case c.Type == jsonpath.String && c.Str != "":
			parts = append(parts, textPart(c.Str))
		case c.IsArray():
			c.ForEach(func(_, p jsonpath.Result) bool {
				parts = append(parts, p.Raw)
				return true
			})
		}
	}
	return "[" + strings.Join(parts, ",") + "]"
}
