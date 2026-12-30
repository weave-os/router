package translate

import (
	"bytes"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"
)

type canonicalRequestWriter struct{ unsorted []byte }

func marshalCanonicalJSON(value any, sizeHint int) []byte {
	return new(canonicalRequestWriter).appendValue(make([]byte, 0, sizeHint), value)
}

func (w *canonicalRequestWriter) appendValue(dst []byte, value any) []byte {
	switch value := value.(type) {
	case rawJSON:
		return w.appendRaw(dst, &jsonCursor{json: value})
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

func (w *canonicalRequestWriter) appendRaw(dst []byte, cursor *jsonCursor) []byte {
	switch cursor.json[cursor.pos] {
	case '"':
		return appendCanonicalString(dst, cursor.raw())
	case '{':
		return w.appendObject(dst, cursor)
	case '[':
		start := len(dst)
		dst = append(dst, '[')
		cursor.array(func() {
			if len(dst) > start+1 {
				dst = append(dst, ',')
			}
			dst = w.appendRaw(dst, cursor)
		})
		return append(dst, ']')
	default:
		return append(dst, cursor.raw()...)
	}
}

type writtenMember struct {
	name       string
	start, end int
}

func (w *canonicalRequestWriter) appendObject(dst []byte, cursor *jsonCursor) []byte {
	var storage [16]writtenMember
	members, sorted, start := storage[:0], true, len(dst)
	dst = append(dst, '{')
	cursor.object(func(key []byte) {
		if len(members) > 0 {
			dst = append(dst, ',')
		}
		member := writtenMember{name: decodeJSONString(key), start: len(dst) - start}
		dst = w.appendRaw(append(appendCanonicalString(dst, key), ':'), cursor)
		member.end = len(dst) - start
		sorted = sorted && (len(members) == 0 || members[len(members)-1].name < member.name)
		members = append(members, member)
	})
	if sorted {
		return append(dst, '}')
	}
	w.unsorted = append(w.unsorted[:0], dst[start:]...)
	dst = append(dst[:start], '{')
	slices.SortStableFunc(members, func(a, b writtenMember) int { return strings.Compare(a.name, b.name) })
	for i, member := range members {
		if i+1 < len(members) && members[i+1].name == member.name {
			continue
		}
		if len(dst) > start+1 {
			dst = append(dst, ',')
		}
		dst = append(dst, w.unsorted[member.start:member.end]...)
	}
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
