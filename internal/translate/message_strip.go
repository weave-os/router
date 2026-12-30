package translate

import (
	"bytes"
	"strings"
	"unicode/utf8"

	"weave-os/router/internal/jsonpath"
)

const (
	messageFeedbackFooterMarker = "_Weave Router feedback:_ "
	legacyRoutingMarkerPrefix   = "✦ **Weave Router** → "
	messageJSONHexDigits        = "0123456789abcdef"
)

var (
	routerNoticeSentinelBytes        = []byte(routerNoticeSentinel)
	legacyRoutingMarkerPrefixBytes   = []byte(legacyRoutingMarkerPrefix)
	messageFeedbackFooterMarkerBytes = []byte(messageFeedbackFooterMarker)
	messageJSONUnicodeEscapeBytes    = []byte(`\u`)
)

type textStripFn func(text string) (string, bool)

func StripRoutingMarkerFromMessages(body []byte) ([]byte, error) {
	if !bodyMayContainRoutingMarker(body) {
		return body, nil
	}
	return stripFromMessages(body, stripRoutingMarkerText), nil
}

func StripFeedbackFooterFromMessages(body []byte) ([]byte, error) {
	if !bodyMayContainFeedbackFooter(body) {
		return body, nil
	}
	return stripFromMessages(body, stripFeedbackFooterText), nil
}

func StripFeedbackFooterFromGeminiContents(body []byte) ([]byte, error) {
	if !bodyMayContainFeedbackFooter(body) {
		return body, nil
	}
	return stripFromGeminiContents(body, stripFeedbackFooterText), nil
}

func StripRoutingMarkerFromGeminiContents(body []byte) ([]byte, error) {
	if !bodyMayContainRoutingMarker(body) {
		return body, nil
	}
	return stripFromGeminiContents(body, stripRoutingMarkerText), nil
}

func bodyMayContainRoutingMarker(body []byte) bool {
	return bytes.Contains(body, routerNoticeSentinelBytes) ||
		bytes.Contains(body, legacyRoutingMarkerPrefixBytes) ||
		bytes.Contains(body, messageJSONUnicodeEscapeBytes)
}

func bodyMayContainFeedbackFooter(body []byte) bool {
	return bytes.Contains(body, messageFeedbackFooterMarkerBytes) ||
		bytes.Contains(body, messageJSONUnicodeEscapeBytes)
}

func stripRoutingMarkerText(text string) (string, bool) {
	hasSentinel := strings.Contains(text, routerNoticeSentinel)
	hasLegacy := strings.Contains(text, legacyRoutingMarkerPrefix)
	if !hasSentinel && !hasLegacy {
		return text, false
	}
	if after, ok := fastStripLeadingRoutingMarker(text, routerNoticeSentinel); ok {
		return after, true
	}
	if after, ok := fastStripLeadingRoutingMarker(text, legacyRoutingMarkerPrefix); ok {
		return after, true
	}
	stripped := routingMarkerPattern.ReplaceAllString(text, "")
	return stripped, stripped != text
}

func fastStripLeadingRoutingMarker(text, prefix string) (string, bool) {
	if !strings.HasPrefix(text, prefix) {
		return "", false
	}
	rest := text[len(prefix):]
	sep := strings.Index(rest, "\n\n")
	if sep < 0 {
		return "", false
	}
	after := rest[sep+2:]
	if strings.HasPrefix(after, SlowStartPrefix) {
		return "", false
	}
	if strings.Contains(after, routerNoticeSentinel) || strings.Contains(after, legacyRoutingMarkerPrefix) {
		return "", false
	}
	return after, true
}

func stripFeedbackFooterText(text string) (string, bool) {
	idx := strings.Index(text, messageFeedbackFooterMarker)
	if idx < 0 {
		return text, false
	}
	var b strings.Builder
	pos := 0
	for {
		start := idx
		for start > pos && text[start-1] == '\n' {
			start--
		}
		after := idx + len(messageFeedbackFooterMarker)
		end := len(text)
		if nl := strings.IndexByte(text[after:], '\n'); nl >= 0 {
			end = after + nl
		}
		if pos == 0 && end == len(text) {
			return text[:start], true
		}
		if b.Cap() == 0 {
			b.Grow(len(text) - (end - start))
		}
		b.WriteString(text[pos:start])
		pos = end
		next := strings.Index(text[pos:], messageFeedbackFooterMarker)
		if next < 0 {
			b.WriteString(text[pos:])
			return b.String(), true
		}
		idx = pos + next
	}
}

func stripFromMessages(body []byte, strip textStripFn) []byte {
	messages := jsonpath.BorrowBytes(body, "messages")
	if !messages.Exists() || !messages.IsArray() {
		return body
	}
	rw := bodySpanRewriter{body: body}
	messages.ForEach(func(_, msg jsonpath.Result) bool {
		content, ok := firstObjectField(msg, "content")
		if !ok {
			return true
		}
		if content.Type == jsonpath.String {
			if stripped, changed := strip(content.Str); changed {
				rw.spliceString(content, stripped)
			}
			return true
		}
		if !content.IsArray() {
			return true
		}
		rewriteTextArray(&rw, content, true, strip)
		return true
	})
	return rw.finish()
}

func stripFromGeminiContents(body []byte, strip textStripFn) []byte {
	contents := jsonpath.GetBytes(body, "contents")
	if !contents.Exists() || !contents.IsArray() {
		return body
	}
	rw := bodySpanRewriter{body: body}
	contents.ForEach(func(_, content jsonpath.Result) bool {
		parts, ok := firstObjectField(content, "parts")
		if !ok || !parts.IsArray() {
			return true
		}
		rewriteTextArray(&rw, parts, false, strip)
		return true
	})
	return rw.finish()
}

func rewriteTextArray(rw *bodySpanRewriter, arr jsonpath.Result, requireTextType bool, strip textStripFn) {
	var (
		arrChanged       bool
		firstElemStart   int
		lastUnchangedEnd int
		unchangedCount   int
		keptElems        int
	)
	arr.ForEach(func(_, elem jsonpath.Result) bool {
		textVal, ok := extractArrayTextNode(elem, requireTextType)
		if !ok {
			keepArrayElement(rw, elem, arrChanged, &firstElemStart, &lastUnchangedEnd, &unchangedCount, &keptElems)
			return true
		}
		stripped, changed := strip(textVal.Str)
		if !changed {
			keepArrayElement(rw, elem, arrChanged, &firstElemStart, &lastUnchangedEnd, &unchangedCount, &keptElems)
			return true
		}
		if !arrChanged {
			rw.beginArray(arr.Index, firstElemStart, lastUnchangedEnd, unchangedCount)
			keptElems = unchangedCount
			arrChanged = true
		}
		if strings.TrimSpace(stripped) == "" {
			return true
		}
		if keptElems > 0 {
			rw.buf = append(rw.buf, ',')
		}
		rw.buf = append(rw.buf, rw.body[elem.Index:textVal.Index]...)
		rw.buf = appendMessageJSONStringNoHTMLEscape(rw.buf, stripped)
		rw.buf = append(rw.buf, rw.body[textVal.Index+len(textVal.Raw):elem.Index+len(elem.Raw)]...)
		keptElems++
		return true
	})
	if arrChanged {
		rw.buf = append(rw.buf, ']')
		rw.cursor = arr.Index + len(arr.Raw)
	}
}

func keepArrayElement(rw *bodySpanRewriter, elem jsonpath.Result, arrChanged bool, firstElemStart, lastUnchangedEnd, unchangedCount, keptElems *int) {
	if !arrChanged {
		if *unchangedCount == 0 {
			*firstElemStart = elem.Index
		}
		*lastUnchangedEnd = elem.Index + len(elem.Raw)
		*unchangedCount++
		return
	}
	if *keptElems > 0 {
		rw.buf = append(rw.buf, ',')
	}
	rw.buf = append(rw.buf, rw.body[elem.Index:elem.Index+len(elem.Raw)]...)
	*keptElems++
}

func extractArrayTextNode(elem jsonpath.Result, requireTextType bool) (jsonpath.Result, bool) {
	if !requireTextType {
		textVal, ok := firstObjectField(elem, "text")
		return textVal, ok && textVal.Type == jsonpath.String
	}
	if elem.Type != jsonpath.JSON {
		return jsonpath.Result{}, false
	}
	var (
		elemType string
		textVal  jsonpath.Result
		hasType  bool
		hasText  bool
	)
	elem.ForEach(func(k, v jsonpath.Result) bool {
		switch k.Str {
		case "type":
			if !hasType {
				hasType = true
				elemType = v.Str
				if elemType != "text" {
					return false
				}
			}
		case "text":
			if !hasText {
				hasText = true
				textVal = v
			}
		}
		return !hasType || !hasText
	})
	if elemType != "text" || !hasText || textVal.Type != jsonpath.String {
		return jsonpath.Result{}, false
	}
	return textVal, true
}

func firstObjectField(obj jsonpath.Result, name string) (jsonpath.Result, bool) {
	if obj.Type != jsonpath.JSON {
		return jsonpath.Result{}, false
	}
	var (
		found jsonpath.Result
		ok    bool
	)
	obj.ForEach(func(k, v jsonpath.Result) bool {
		if k.Str == name {
			found = v
			ok = true
			return false
		}
		return true
	})
	return found, ok
}

type bodySpanRewriter struct {
	body    []byte
	buf     []byte
	cursor  int
	changed bool
}

func (rw *bodySpanRewriter) advanceTo(pos int) {
	if !rw.changed {
		rw.changed = true
		rw.buf = make([]byte, 0, len(rw.body))
	}
	rw.buf = append(rw.buf, rw.body[rw.cursor:pos]...)
	rw.cursor = pos
}

func (rw *bodySpanRewriter) beginArray(arrStart, firstElemStart, lastUnchangedEnd, unchangedCount int) {
	rw.advanceTo(arrStart)
	rw.buf = append(rw.buf, '[')
	if unchangedCount > 0 {
		rw.buf = append(rw.buf, rw.body[firstElemStart:lastUnchangedEnd]...)
	}
}

func (rw *bodySpanRewriter) spliceString(target jsonpath.Result, value string) {
	rw.advanceTo(target.Index)
	rw.buf = appendMessageJSONStringNoHTMLEscape(rw.buf, value)
	rw.cursor = target.Index + len(target.Raw)
}

func (rw *bodySpanRewriter) finish() []byte {
	if !rw.changed {
		return rw.body
	}
	rw.buf = append(rw.buf, rw.body[rw.cursor:]...)
	return rw.buf
}

func appendMessageJSONStringNoHTMLEscape(dst []byte, s string) []byte {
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
			dst = appendMessageJSONEscapedASCII(dst, b)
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
			dst = append(dst, messageJSONHexDigits[c&0xf])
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

func appendMessageJSONEscapedASCII(dst []byte, b byte) []byte {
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
		return append(dst, '\\', 'u', '0', '0', messageJSONHexDigits[b>>4], messageJSONHexDigits[b&0xf])
	}
}
