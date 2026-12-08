package autoreview

import (
	"bytes"
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/tidwall/gjson"

	"weave-os/router/internal/conversation"
	"weave-os/router/internal/translate"
)

const (
	transcriptCharBudget      = 24_000
	transcriptLineCharLimit   = 2_000
	transcriptToolResultLimit = 500
	truncationMarker          = " [truncated]"
	middleTruncationMarker    = " [middle truncated] "
	omissionMarker            = `{"meta":"earlier turns omitted"}`
)

type transcriptLimits struct {
	charBudget      int
	lineCharLimit   int
	toolResultLimit int
}

type transcriptLine struct {
	text     string
	fromUser bool
}

func renderTranscript(messages gjson.Result) string {
	limits := fittingLimits(transcriptLimits{charBudget: transcriptCharBudget, lineCharLimit: transcriptLineCharLimit, toolResultLimit: transcriptToolResultLimit})
	var opening, later []transcriptLine
	for index, message := range messages.Array() {
		if index == 0 {
			opening = append(opening, messageLines(message, limits)...)
			continue
		}
		later = append(later, messageLines(message, limits)...)
	}
	return strings.Join(linesWithinBudget(opening, later, limits.charBudget), "\n")
}

func fittingLimits(limits transcriptLimits) transcriptLimits {
	entryCap := max(limits.charBudget/4, 1)
	return transcriptLimits{charBudget: limits.charBudget, lineCharLimit: min(limits.lineCharLimit, entryCap), toolResultLimit: min(limits.toolResultLimit, entryCap)}
}

func linesWithinBudget(opening, later []transcriptLine, budget int) []string {
	if renderedSize(opening)+renderedSize(later) <= budget {
		return lineTexts(append(append([]transcriptLine(nil), opening...), later...))
	}
	keptOpening := newestLinesWithin(opening, budget/2)
	markerSize := len(omissionMarker) + 1
	budgetForLater := budget - renderedSize(keptOpening) - markerSize
	var userIndexes []int
	for index, line := range later {
		if line.fromUser {
			userIndexes = append(userIndexes, index)
		}
	}
	keptUser := map[int]bool{}
	userTotal := 0
	for position := len(userIndexes) - 1; position >= 0; position-- {
		size := len(later[userIndexes[position]].text) + 1 + markerSize
		if userTotal+size > budgetForLater/2 {
			break
		}
		userTotal += size
		keptUser[userIndexes[position]] = true
	}
	budgetForRest := budgetForLater - userTotal
	newestStart, restTotal := len(later), 0
	for index := len(later) - 1; index >= 0; index-- {
		size := 0
		if !keptUser[index] {
			size = len(later[index].text) + 1
		}
		if restTotal+size > budgetForRest {
			break
		}
		restTotal += size
		newestStart = index
	}
	var kept []int
	for index := range later {
		if index >= newestStart || keptUser[index] {
			kept = append(kept, index)
		}
	}
	out := lineTexts(keptOpening)
	if len(keptOpening) < len(opening) || len(kept) == 0 || kept[0] != 0 {
		out = append(out, omissionMarker)
	}
	for position, index := range kept {
		if position > 0 && index != kept[position-1]+1 {
			out = append(out, omissionMarker)
		}
		out = append(out, later[index].text)
	}
	return out
}

func newestLinesWithin(lines []transcriptLine, budget int) []transcriptLine {
	total, start := 0, len(lines)
	for index := len(lines) - 1; index >= 0; index-- {
		size := len(lines[index].text) + 1
		if total+size > budget {
			break
		}
		total += size
		start = index
	}
	return lines[start:]
}

func renderedSize(lines []transcriptLine) int {
	total := 0
	for _, line := range lines {
		total += len(line.text) + 1
	}
	return total
}

func lineTexts(lines []transcriptLine) []string {
	texts := make([]string, len(lines))
	for index, line := range lines {
		texts[index] = line.text
	}
	return texts
}

func messageLines(message gjson.Result, limits transcriptLimits) []transcriptLine {
	role := message.Get("role").Str
	if role != "user" && role != "assistant" {
		return nil
	}
	content := message.Get("content")
	if content.Type == gjson.String {
		return []transcriptLine{textLine(role, content.Str, limits)}
	}
	var lines []transcriptLine
	for _, block := range content.Array() {
		if line, ok := blockLine(role, block, limits); ok {
			lines = append(lines, line)
		}
	}
	return lines
}

func textLine(role, text string, limits transcriptLimits) transcriptLine {
	if role == "user" && clientInjected(text) {
		return transcriptLine{text: promptJSON(map[string]any{"client_reminder": clipped(text, limits.lineCharLimit)})}
	}
	if role != "user" {
		return transcriptLine{text: promptJSON(map[string]any{role: clipped(text, limits.lineCharLimit)})}
	}
	return transcriptLine{text: promptJSON(map[string]any{role: clippedInTheMiddle(text, limits.lineCharLimit)}), fromUser: true}
}

func blockLine(role string, block gjson.Result, limits transcriptLimits) (transcriptLine, bool) {
	switch block.Get("type").Str {
	case "text":
		return textLine(role, block.Get("text").Str, limits), true
	case "tool_use":
		call := map[string]any{"name": block.Get("name").Value(), "input": clippedInput(block.Get("input"), limits.lineCharLimit)}
		return transcriptLine{text: promptJSON(map[string]any{"assistant_tool_call": call})}, true
	case "tool_result":
		return transcriptLine{text: promptJSON(map[string]any{"tool_result": clipped(contentText(block.Get("content")), limits.toolResultLimit)})}, true
	case "compaction":
		return transcriptLine{text: promptJSON(map[string]any{"conversation_summary": clipped(block.Get("content").Str, limits.lineCharLimit)})}, true
	default:
		return transcriptLine{}, false
	}
}

func clippedInput(input gjson.Result, limit int) any {
	if !input.Exists() {
		return nil
	}
	var compact bytes.Buffer
	if json.Compact(&compact, []byte(input.Raw)) != nil {
		return clipped(input.Raw, limit)
	}
	if compact.Len() <= limit {
		return json.RawMessage(compact.Bytes())
	}
	return clipped(compact.String(), limit)
}

func contentText(content gjson.Result) string {
	if content.Type == gjson.String {
		return content.Str
	}
	var text strings.Builder
	for _, part := range content.Array() {
		text.WriteString(part.Get("text").Str)
	}
	return text.String()
}

func clipped(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	return prefixWithin(text, limit) + truncationMarker
}

func clippedInTheMiddle(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	head := limit / 2
	return prefixWithin(text, head) + middleTruncationMarker + suffixWithin(text, limit-head)
}

func prefixWithin(text string, limit int) string {
	end := limit
	for end > 0 && !utf8.RuneStart(text[end]) {
		end--
	}
	return text[:end]
}

func suffixWithin(text string, limit int) string {
	start := len(text) - limit
	for start < len(text) && !utf8.RuneStart(text[start]) {
		start++
	}
	return text[start:]
}

func promptJSON(value any) string {
	var encoded bytes.Buffer
	encoder := json.NewEncoder(&encoded)
	encoder.SetEscapeHTML(false)
	if encoder.Encode(value) != nil {
		return "null"
	}
	return strings.TrimSuffix(encoded.String(), "\n")
}

func clientInjected(text string) bool {
	return translate.IsClaudeCodeInjectedBlock(text) || strings.HasPrefix(strings.TrimLeft(text, " \t\r\n"), conversation.ClientCompactContinuationPrefix)
}
