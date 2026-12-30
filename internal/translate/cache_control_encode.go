package translate

import (
	"bytes"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"
)

type canonicalRequestWriter struct {
	containers []jsonContainer
	open       []int
	members    []canonicalObjectMember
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
	case map[string]any:
		if value == nil {
			return append(dst, "null"...)
		}
		dst = append(dst, '{')
		for i, key := range slices.Sorted(maps.Keys(value)) {
			if i > 0 {
				dst = append(dst, ',')
			}
			dst = w.appendValue(append(w.appendValue(dst, key), ':'), value[key])
		}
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
	name                 string
	key, value, valueEnd int
	container            int
}

func (w *canonicalRequestWriter) appendObject(dst []byte, cursor *jsonCursor) []byte {
	first := len(w.members)
	cursor.object(func(keyStart, keyEnd int) {
		member := canonicalObjectMember{name: decodeJSONString(cursor.json[keyStart:keyEnd]), key: keyStart, value: cursor.pos, container: cursor.container}
		cursor.raw()
		member.valueEnd = cursor.pos
		w.members = append(w.members, member)
	})
	end, next := cursor.pos, cursor.container
	last := len(w.members)
	slices.SortStableFunc(w.members[first:], func(a, b canonicalObjectMember) int { return strings.Compare(a.name, b.name) })
	start := len(dst)
	dst = append(dst, '{')
	for i := first; i < last; i++ {
		member := w.members[i]
		if i+1 < last && w.members[i+1].name == member.name {
			continue
		}
		if len(dst) > start+1 {
			dst = append(dst, ',')
		}
		keyEnd, _ := skipJSONString(cursor.json, member.key)
		dst = append(appendCanonicalString(dst, cursor.json[member.key:keyEnd]), ':')
		if value := cursor.json[member.value:member.valueEnd]; isJSONContainer(value) {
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

func decodeJSONString(quoted []byte) string {
	if bytes.IndexByte(quoted, '\\') < 0 && utf8.Valid(quoted) {
		return string(quoted[1 : len(quoted)-1])
	}
	var decoded string
	_ = json.Unmarshal(quoted, &decoded)
	return decoded
}

func appendCanonicalString(dst, quoted []byte) []byte {
	if !utf8.Valid(quoted) || hasRewrittenEscape(quoted) {
		return appendReencodedString(dst, quoted)
	}
	buffer := bytes.NewBuffer(dst)
	json.HTMLEscape(buffer, quoted)
	return buffer.Bytes()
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
