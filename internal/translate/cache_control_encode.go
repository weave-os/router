package translate

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"unicode/utf8"
)

type canonicalRequestWriter struct {
	containers []jsonContainer
	open       []int
	members    []canonicalObjectMember
	keys       []string
}

func canonicalSizeHint(body []byte) int {
	const addedBreakpoints = 256
	escaped := bytes.Count(body, []byte{'<'}) + bytes.Count(body, []byte{'>'}) + bytes.Count(body, []byte{'&'})
	return len(body) + escaped*len(`u003c`) + addedBreakpoints
}

func marshalCanonicalJSON(value any, sizeHint int) []byte {
	return new(canonicalRequestWriter).appendValue(make([]byte, 0, sizeHint), value)
}

func (w *canonicalRequestWriter) appendValue(dst []byte, value any) []byte {
	switch value := value.(type) {
	case rawJSON:
		return w.appendJSON(dst, &jsonCursor{json: value, containers: w.index(value)})
	case string:
		return appendGoJSONString(dst, value)
	case bool:
		if value {
			return append(dst, "true"...)
		}
		return append(dst, "false"...)
	case map[string]any:
		if value == nil {
			return append(dst, "null"...)
		}
		first := len(w.keys)
		for key := range value {
			w.keys = append(w.keys, key)
		}
		slices.Sort(w.keys[first:])
		dst = append(dst, '{')
		for i := first; i < len(w.keys); i++ {
			if i > first {
				dst = append(dst, ',')
			}
			key := w.keys[i]
			dst = w.appendValue(append(appendGoJSONString(dst, key), ':'), value[key])
		}
		w.keys = w.keys[:first]
		return append(dst, '}')
	case []any:
		dst = append(dst, '[')
		for i, element := range value {
			if i > 0 {
				dst = append(dst, ',')
			}
			dst = w.appendValue(dst, element)
		}
		return append(dst, ']')
	default:
		encoded, _ := json.Marshal(value)
		return append(dst, encoded...)
	}
}

func (w *canonicalRequestWriter) index(raw rawJSON) []jsonContainer {
	if !isJSONContainer(raw) {
		return nil
	}
	w.containers, w.open = w.containers[:0], w.open[:0]
	for i := 0; i < len(raw); i++ {
		switch raw[i] {
		case '"':
			end, _ := skipJSONString(raw, i)
			i = end - 1
		case '{', '[':
			w.open = append(w.open, len(w.containers))
			w.containers = append(w.containers, jsonContainer{})
		case '}', ']':
			innermost := len(w.open) - 1
			w.containers[w.open[innermost]] = jsonContainer{end: i + 1, next: len(w.containers)}
			w.open = w.open[:innermost]
		}
	}
	return w.containers
}

func (w *canonicalRequestWriter) appendJSON(dst []byte, cursor *jsonCursor) []byte {
	switch cursor.json[cursor.pos] {
	case '{':
		return w.appendObject(dst, cursor)
	case '[':
		start := len(dst)
		dst = append(dst, '[')
		cursor.array(func() {
			if len(dst) > start+1 {
				dst = append(dst, ',')
			}
			dst = w.appendJSON(dst, cursor)
		})
		return append(dst, ']')
	default:
		return appendCanonicalScalar(dst, cursor.raw())
	}
}

func appendCanonicalScalar(dst []byte, raw rawJSON) []byte {
	if raw[0] == '"' {
		return appendCanonicalString(dst, raw)
	}
	return append(dst, raw...)
}

type canonicalObjectMember struct {
	name            string
	key, keyEnd     int
	value, valueEnd int
	container       int
	hasDecodedName  bool
}

func compareCanonicalMember(src []byte, a, b canonicalObjectMember) int {
	if !a.hasDecodedName && !b.hasDecodedName {
		return bytes.Compare(src[a.key+1:a.keyEnd-1], src[b.key+1:b.keyEnd-1])
	}
	if a.hasDecodedName && b.hasDecodedName {
		return strings.Compare(a.name, b.name)
	}
	if a.hasDecodedName {
		return compareStringBytes(a.name, src[b.key+1:b.keyEnd-1])
	}
	return -compareStringBytes(b.name, src[a.key+1:a.keyEnd-1])
}

func compareStringBytes(s string, b []byte) int {
	n := min(len(s), len(b))
	for i := 0; i < n; i++ {
		if s[i] != b[i] {
			if s[i] < b[i] {
				return -1
			}
			return 1
		}
	}
	if len(s) < len(b) {
		return -1
	}
	if len(s) > len(b) {
		return 1
	}
	return 0
}

func (w *canonicalRequestWriter) appendObject(dst []byte, cursor *jsonCursor) []byte {
	first := len(w.members)
	src := cursor.json
	cursor.object(func(keyStart, keyEnd int) {
		member := canonicalObjectMember{key: keyStart, keyEnd: keyEnd, value: cursor.pos, container: cursor.container}
		rawKey := src[keyStart:keyEnd]
		if bytes.IndexByte(rawKey, '\\') >= 0 || !utf8.Valid(rawKey) {
			member.name = decodeJSONString(rawKey)
			member.hasDecodedName = true
		}
		cursor.raw()
		member.valueEnd = cursor.pos
		w.members = append(w.members, member)
	})
	end, next := cursor.pos, cursor.container
	last := len(w.members)
	slices.SortStableFunc(w.members[first:], func(a, b canonicalObjectMember) int {
		return compareCanonicalMember(src, a, b)
	})
	start := len(dst)
	dst = append(dst, '{')
	for i := first; i < last; i++ {
		member := w.members[i]
		if i+1 < last && compareCanonicalMember(src, member, w.members[i+1]) == 0 {
			continue
		}
		if len(dst) > start+1 {
			dst = append(dst, ',')
		}
		dst = append(appendCanonicalString(dst, src[member.key:member.keyEnd]), ':')
		if value := src[member.value:member.valueEnd]; isJSONContainer(value) {
			cursor.pos, cursor.container = member.value, member.container
			dst = w.appendJSON(dst, cursor)
		} else {
			dst = appendCanonicalScalar(dst, value)
		}
	}
	w.members = w.members[:first]
	cursor.pos, cursor.container = end, next
	return append(dst, '}')
}

func internCommonJSONToken(inner []byte) (string, bool) {
	switch string(inner) {
	case "role":
		return "role", true
	case "content":
		return "content", true
	case "type":
		return "type", true
	case "text":
		return "text", true
	case "id":
		return "id", true
	case "name":
		return "name", true
	case "input":
		return "input", true
	case "tool_use":
		return "tool_use", true
	case "tool_result":
		return "tool_result", true
	case "tool_use_id":
		return "tool_use_id", true
	case "user":
		return "user", true
	case "assistant":
		return "assistant", true
	case "system":
		return "system", true
	case "messages":
		return "messages", true
	case "tools":
		return "tools", true
	case "cache_control":
		return "cache_control", true
	case "ephemeral":
		return "ephemeral", true
	case "ttl":
		return "ttl", true
	case "5m":
		return "5m", true
	case "1h":
		return "1h", true
	case "model":
		return "model", true
	case "max_tokens":
		return "max_tokens", true
	case "stream":
		return "stream", true
	case "thinking":
		return "thinking", true
	case "redacted_thinking":
		return "redacted_thinking", true
	case "is_error":
		return "is_error", true
	case "description":
		return "description", true
	case "input_schema":
		return "input_schema", true
	case "scope":
		return "scope", true
	case "evict_on_complete":
		return "evict_on_complete", true
	case "metadata":
		return "metadata", true
	default:
		return "", false
	}
}

func decodeJSONString(quoted []byte) string {
	if bytes.IndexByte(quoted, '\\') < 0 && utf8.Valid(quoted) {
		inner := quoted[1 : len(quoted)-1]
		if interned, ok := internCommonJSONToken(inner); ok {
			return interned
		}
		return string(inner)
	}
	var decoded string
	_ = json.Unmarshal(quoted, &decoded)
	return decoded
}

func needsHTMLEscape(quoted []byte) bool {
	for i := 0; i < len(quoted); i++ {
		switch quoted[i] {
		case '<', '>', '&':
			return true
		case 0xe2:
			if i+2 < len(quoted) && quoted[i+1] == 0x80 && (quoted[i+2] == 0xa8 || quoted[i+2] == 0xa9) {
				return true
			}
		}
	}
	return false
}

func appendCanonicalString(dst, quoted []byte) []byte {
	if !utf8.Valid(quoted) || hasRewrittenEscape(quoted) {
		return appendReencodedString(dst, quoted)
	}
	if !needsHTMLEscape(quoted) {
		return append(dst, quoted...)
	}
	buffer := bytes.NewBuffer(dst)
	json.HTMLEscape(buffer, quoted)
	return buffer.Bytes()
}

const canonicalHexDigits = "0123456789abcdef"

func appendGoJSONString(dst []byte, s string) []byte {
	dst = append(dst, '"')
	start := 0
	for i := 0; i < len(s); {
		if b := s[i]; b < utf8.RuneSelf {
			if b >= 0x20 && b != '"' && b != '\\' && b != '<' && b != '>' && b != '&' {
				i++
				continue
			}
			if start < i {
				dst = append(dst, s[start:i]...)
			}
			dst = appendGoJSONEscapeByte(dst, b)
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
			i++
			start = i
			continue
		}
		if c == '\u2028' || c == '\u2029' {
			if start < i {
				dst = append(dst, s[start:i]...)
			}
			dst = append(dst, '\\', 'u', '2', '0', '2', canonicalHexDigits[c&0xf])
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

func appendGoJSONEscapeByte(dst []byte, b byte) []byte {
	switch b {
	case '"':
		return append(dst, '\\', '"')
	case '\\':
		return append(dst, '\\', '\\')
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
		return append(dst, '\\', 'u', '0', '0', canonicalHexDigits[b>>4], canonicalHexDigits[b&0xf])
	}
}

func hasRewrittenEscape(quoted []byte) bool {
	for {
		i := bytes.IndexByte(quoted, '\\')
		if i < 0 {
			return false
		}
		if strings.IndexByte(`"\bfnrt`, quoted[i+1]) < 0 {
			return true
		}
		quoted = quoted[i+2:]
	}
}

func appendReencodedString(dst, quoted []byte) []byte {
	encoded, _ := json.Marshal(decodeJSONString(quoted))
	return append(dst, encoded...)
}
