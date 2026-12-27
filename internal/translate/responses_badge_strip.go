package translate

import (
	"bytes"
	"strings"
	"unicode/utf8"

	"github.com/tidwall/gjson"
)

const (
	feedbackFooterMarker = "_Weave Router feedback:_ "
	jsonHexDigits        = "0123456789abcdef"
)

var (
	feedbackFooterMarkerBytes          = []byte(feedbackFooterMarker)
	responsesRouterNoticeSentinelBytes = []byte(routerNoticeSentinel)
	jsonUnicodeEscapeBytes             = []byte(`\u`)
)

func StripRoutingBadgeFromResponsesInput(body []byte) ([]byte, error) {
	input := gjson.GetBytes(body, "input")
	if !input.IsArray() {
		return body, nil
	}

	rw := newResponsesInputRewriter(body, input)
	input.ForEach(func(_, item gjson.Result) bool {
		content, ok := parseResponsesAssistantMessage(item)
		if !ok {
			rw.keepItem(item)
			return true
		}
		if content.Type == gjson.String {
			stripped := stripResponsesTerminalBadges(content.Str)
			if stripped == content.Str {
				rw.keepItem(item)
				return true
			}
			if stripped == "" {
				rw.dropItem()
				return true
			}
			rw.replaceItemSpan(item, content, stripped)
			return true
		}
		if !content.IsArray() {
			rw.keepItem(item)
			return true
		}

		textVal, stripped, itemChanged, dropItem := stripBadgeFromAssistantArray(content)
		if dropItem {
			rw.dropItem()
			return true
		}
		if !itemChanged {
			rw.keepItem(item)
			return true
		}
		rw.replaceItemSpan(item, textVal, stripped)
		return true
	})
	return rw.finish(), nil
}

func StripFeedbackFooterFromResponsesInput(body []byte) ([]byte, error) {
	if !bytes.Contains(body, feedbackFooterMarkerBytes) &&
		!bytes.Contains(body, responsesRouterNoticeSentinelBytes) &&
		!bytes.Contains(body, jsonUnicodeEscapeBytes) {
		return body, nil
	}
	input := gjson.GetBytes(body, "input")
	if !input.IsArray() {
		return body, nil
	}

	rw := newResponsesInputRewriter(body, input)
	input.ForEach(func(_, item gjson.Result) bool {
		content, ok := parseResponsesAssistantMessage(item)
		if !ok {
			rw.keepItem(item)
			return true
		}
		if content.Type == gjson.String {
			stripped := stripReplayedFooterText(content.Str)
			if stripped == content.Str {
				rw.keepItem(item)
				return true
			}
			rw.replaceItemSpan(item, content, stripped)
			return true
		}
		if !content.IsArray() {
			rw.keepItem(item)
			return true
		}

		itemModified := false
		itemCursor := 0
		content.ForEach(func(_, part gjson.Result) bool {
			partType, textVal := parseResponsesContentPart(part)
			if !isResponsesTextPartType(partType) || textVal.Type != gjson.String {
				return true
			}
			stripped := stripReplayedFooterText(textVal.Str)
			if stripped == textVal.Str {
				return true
			}
			if !itemModified {
				itemCursor = rw.beginModifiedItem(item)
				itemModified = true
			}
			itemCursor = rw.spliceString(itemCursor, textVal, stripped)
			return true
		})
		if itemModified {
			rw.finishModifiedItem(item, itemCursor)
		} else {
			rw.keepItem(item)
		}
		return true
	})
	return rw.finish(), nil
}

type responsesInputRewriter struct {
	body             []byte
	inputStart       int
	inputEnd         int
	firstItemStart   int
	lastUnchangedEnd int
	unchangedCount   int
	keptItems        int
	changed          bool
	buf              []byte
}

func newResponsesInputRewriter(body []byte, input gjson.Result) responsesInputRewriter {
	return responsesInputRewriter{
		body:       body,
		inputStart: input.Index,
		inputEnd:   input.Index + len(input.Raw),
	}
}

func (rw *responsesInputRewriter) ensureBuf() {
	if rw.changed {
		return
	}
	rw.changed = true
	rw.buf = make([]byte, 0, len(rw.body))
	rw.buf = append(rw.buf, rw.body[:rw.inputStart]...)
	rw.buf = append(rw.buf, '[')
	if rw.unchangedCount > 0 {
		rw.buf = append(rw.buf, rw.body[rw.firstItemStart:rw.lastUnchangedEnd]...)
		rw.keptItems = rw.unchangedCount
	}
}

func (rw *responsesInputRewriter) keepItem(item gjson.Result) {
	if !rw.changed {
		if rw.unchangedCount == 0 {
			rw.firstItemStart = item.Index
		}
		rw.lastUnchangedEnd = item.Index + len(item.Raw)
		rw.unchangedCount++
		return
	}
	if rw.keptItems > 0 {
		rw.buf = append(rw.buf, ',')
	}
	rw.buf = append(rw.buf, rw.body[item.Index:item.Index+len(item.Raw)]...)
	rw.keptItems++
}

func (rw *responsesInputRewriter) dropItem() {
	rw.ensureBuf()
}

func (rw *responsesInputRewriter) beginModifiedItem(item gjson.Result) int {
	rw.ensureBuf()
	if rw.keptItems > 0 {
		rw.buf = append(rw.buf, ',')
	}
	return item.Index
}

func (rw *responsesInputRewriter) spliceString(cursor int, target gjson.Result, value string) int {
	rw.buf = append(rw.buf, rw.body[cursor:target.Index]...)
	rw.buf = appendJSONStringNoHTMLEscape(rw.buf, value)
	return target.Index + len(target.Raw)
}

func (rw *responsesInputRewriter) finishModifiedItem(item gjson.Result, cursor int) {
	rw.buf = append(rw.buf, rw.body[cursor:item.Index+len(item.Raw)]...)
	rw.keptItems++
}

func (rw *responsesInputRewriter) replaceItemSpan(item, target gjson.Result, value string) {
	cursor := rw.beginModifiedItem(item)
	cursor = rw.spliceString(cursor, target, value)
	rw.finishModifiedItem(item, cursor)
}

func (rw *responsesInputRewriter) finish() []byte {
	if !rw.changed {
		return rw.body
	}
	rw.buf = append(rw.buf, ']')
	rw.buf = append(rw.buf, rw.body[rw.inputEnd:]...)
	return rw.buf
}

func parseResponsesAssistantMessage(item gjson.Result) (gjson.Result, bool) {
	if item.Type != gjson.JSON {
		return gjson.Result{}, false
	}
	var (
		itemType   string
		role       string
		content    gjson.Result
		hasType    bool
		hasRole    bool
		hasContent bool
	)
	item.ForEach(func(k, v gjson.Result) bool {
		switch k.Str {
		case "type":
			if !hasType {
				hasType = true
				itemType = v.Str
				if itemType != "" && itemType != "message" {
					return false
				}
			}
		case "role":
			if !hasRole {
				hasRole = true
				role = v.Str
				if role != "assistant" {
					return false
				}
			}
		case "content":
			if !hasContent {
				hasContent = true
				content = v
			}
		}
		return !hasType || !hasRole || !hasContent
	})
	if role != "assistant" || (itemType != "" && itemType != "message") {
		return gjson.Result{}, false
	}
	return content, true
}

func parseResponsesContentPart(part gjson.Result) (string, gjson.Result) {
	if part.Type != gjson.JSON {
		return "", gjson.Result{}
	}
	var (
		partType string
		textVal  gjson.Result
		hasType  bool
		hasText  bool
	)
	part.ForEach(func(k, v gjson.Result) bool {
		switch k.Str {
		case "type":
			if !hasType {
				hasType = true
				partType = v.Str
			}
		case "text":
			if !hasText {
				hasText = true
				textVal = v
			}
		}
		return !hasType || !hasText
	})
	return partType, textVal
}

func isResponsesTextPartType(partType string) bool {
	return partType == "input_text" || partType == "output_text" || partType == "text"
}

func stripBadgeFromAssistantArray(content gjson.Result) (gjson.Result, string, bool, bool) {
	var (
		matchedText gjson.Result
		stripped    string
		itemChanged bool
		dropItem    bool
		partIndex   int
	)
	content.ForEach(func(_, part gjson.Result) bool {
		partType, textVal := parseResponsesContentPart(part)
		if !isResponsesTextPartType(partType) {
			partIndex++
			return true
		}
		text := textVal.Str
		stripped = stripResponsesTerminalBadges(text)
		if stripped != text {
			matchedText = textVal
			itemChanged = true
		}
		if stripped == "" && !responsesContentHasBody(content, partIndex) {
			dropItem = true
		}
		return false
	})
	return matchedText, stripped, itemChanged, dropItem
}

func responsesContentHasBody(content gjson.Result, skipIndex int) bool {
	hasBody := false
	index := 0
	content.ForEach(func(_, part gjson.Result) bool {
		if index == skipIndex {
			index++
			return true
		}
		index++
		partType, textVal := parseResponsesContentPart(part)
		if !isResponsesTextPartType(partType) || textVal.Str != "" {
			hasBody = true
			return false
		}
		return true
	})
	return hasBody
}

func stripFeedbackFooter(text string) string {
	idx := strings.Index(text, feedbackFooterMarker)
	if idx < 0 {
		return text
	}
	var b strings.Builder
	pos := 0
	for {
		start := idx
		for start > pos && text[start-1] == '\n' {
			start--
		}
		after := idx + len(feedbackFooterMarker)
		end := len(text)
		if nl := strings.IndexByte(text[after:], '\n'); nl >= 0 {
			end = after + nl
		}
		if pos == 0 && end == len(text) {
			return text[:start]
		}
		if b.Cap() == 0 {
			b.Grow(len(text) - (end - start))
		}
		b.WriteString(text[pos:start])
		pos = end
		next := strings.Index(text[pos:], feedbackFooterMarker)
		if next < 0 {
			b.WriteString(text[pos:])
			return b.String()
		}
		idx = pos + next
	}
}

func appendJSONStringNoHTMLEscape(dst []byte, s string) []byte {
	dst = append(dst, '"')
	start := 0
	for i := 0; i < len(s); {
		if b := s[i]; b < utf8.RuneSelf {
			if b >= 0x20 && b != '\\' && b != '"' {
				i++
				continue
			}
			if start < i {
				dst = append(dst, s[start:i]...)
			}
			dst = appendJSONEscapedASCII(dst, b)
			i++
			start = i
			continue
		}
		c, size := utf8.DecodeRuneInString(s[i:])
		if c == utf8.RuneError && size == 1 {
			if start < i {
				dst = append(dst, s[start:i]...)
			}
			dst = append(dst, `\ufffd`...)
			i += size
			start = i
			continue
		}
		if c == '\u2028' || c == '\u2029' {
			if start < i {
				dst = append(dst, s[start:i]...)
			}
			dst = append(dst, `\u202`...)
			dst = append(dst, jsonHexDigits[c&0xf])
			i += size
			start = i
			continue
		}
		i += size
	}
	if start < len(s) {
		dst = append(dst, s[start:]...)
	}
	return append(dst, '"')
}

func appendJSONEscapedASCII(dst []byte, b byte) []byte {
	switch b {
	case '\\', '"':
		return append(dst, '\\', b)
	case '\b':
		return append(dst, '\\', 'b')
	case '\f':
		return append(dst, '\\', 'f')
	case '\n':
		return append(dst, '\\', 'n')
	case '\r':
		return append(dst, '\\', 'r')
	case '\t':
		return append(dst, '\\', 't')
	default:
		return append(dst, '\\', 'u', '0', '0', jsonHexDigits[b>>4], jsonHexDigits[b&0xf])
	}
}
