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
}

func marshalCanonicalJSON(value any, sizeHint int) []byte {
	return new(canonicalRequestWriter).appendValue(make([]byte, 0, sizeHint), value)
}

func (w *canonicalRequestWriter) appendValue(dst []byte, value any) []byte {
	switch value := value.(type) {
	case rawJSON:
		return appendCanonicalJSON(dst, &jsonCursor{json: value, containers: w.index(value)})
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

func appendCanonicalJSON(dst []byte, cursor *jsonCursor) []byte {
	switch cursor.json[cursor.pos] {
	case '{':
		return appendCanonicalObject(dst, cursor)
	case '[':
		start := len(dst)
		dst = append(dst, '[')
		cursor.array(func() {
			if len(dst) > start+1 {
				dst = append(dst, ',')
			}
			dst = appendCanonicalJSON(dst, cursor)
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

func appendCanonicalObject(dst []byte, cursor *jsonCursor) []byte {
	var storage [8]canonicalObjectMember
	members := storage[:0]
	cursor.object(func(keyStart, keyEnd int) {
		member := canonicalObjectMember{name: decodeJSONString(cursor.json[keyStart:keyEnd]), key: keyStart, value: cursor.pos, container: cursor.container}
		cursor.raw()
		member.valueEnd = cursor.pos
		members = append(members, member)
	})
	end, next := cursor.pos, cursor.container
	slices.SortStableFunc(members, func(a, b canonicalObjectMember) int { return strings.Compare(a.name, b.name) })
	start := len(dst)
	dst = append(dst, '{')
	for i, member := range members {
		if i+1 < len(members) && members[i+1].name == member.name {
			continue
		}
		if len(dst) > start+1 {
			dst = append(dst, ',')
		}
		keyEnd, _ := skipJSONString(cursor.json, member.key)
		dst = append(appendCanonicalString(dst, cursor.json[member.key:keyEnd]), ':')
		if value := cursor.json[member.value:member.valueEnd]; isJSONContainer(value) {
			cursor.pos, cursor.container = member.value, member.container
			dst = appendCanonicalJSON(dst, cursor)
		} else {
			dst = appendCanonicalScalar(dst, value)
		}
	}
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
