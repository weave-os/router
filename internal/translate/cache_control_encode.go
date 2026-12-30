package translate

import (
	"bytes"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"
)

func marshalCanonicalJSON(value any, sizeHint int) []byte {
	return appendCanonicalValue(make([]byte, 0, sizeHint), value)
}

func appendCanonicalValue(dst []byte, value any) []byte {
	switch value := value.(type) {
	case rawJSON:
		return appendCanonicalJSON(dst, value)
	case map[string]any:
		if value == nil {
			return append(dst, "null"...)
		}
		dst = append(dst, '{')
		for i, key := range slices.Sorted(maps.Keys(value)) {
			if i > 0 {
				dst = append(dst, ',')
			}
			dst = appendCanonicalValue(append(appendCanonicalValue(dst, key), ':'), value[key])
		}
		return append(dst, '}')
	case []any:
		dst = append(dst, '[')
		for i, element := range value {
			if i > 0 {
				dst = append(dst, ',')
			}
			dst = appendCanonicalValue(dst, element)
		}
		return append(dst, ']')
	default:
		encoded, _ := json.Marshal(value)
		return append(dst, encoded...)
	}
}

func appendCanonicalJSON(dst, raw []byte) []byte {
	switch raw[0] {
	case '"':
		return appendCanonicalString(dst, raw)
	case '{':
		return appendCanonicalObject(dst, raw)
	case '[':
		dst = append(dst, '[')
		for i := skipJSONSpace(raw, 1); raw[i] != ']'; {
			if raw[i] == ',' {
				dst = append(dst, ',')
				i = skipJSONSpace(raw, i+1)
			}
			end, _ := skipJSONValue(raw, i)
			dst = appendCanonicalJSON(dst, raw[i:end])
			i = skipJSONSpace(raw, end)
		}
		return append(dst, ']')
	default:
		return append(dst, raw...)
	}
}

type shapeMember struct {
	name       string
	key, value []byte
}

func appendCanonicalObject(dst, raw []byte) []byte {
	var storage [16]shapeMember
	members := storage[:0]
	for i := skipJSONSpace(raw, 1); raw[i] != '}'; {
		if raw[i] == ',' {
			i = skipJSONSpace(raw, i+1)
		}
		keyEnd, _ := skipJSONString(raw, i)
		value := skipJSONSpace(raw, skipJSONSpace(raw, keyEnd)+1)
		valueEnd, _ := skipJSONValue(raw, value)
		members = append(members, shapeMember{name: decodeJSONString(raw[i:keyEnd]), key: raw[i:keyEnd], value: raw[value:valueEnd]})
		i = skipJSONSpace(raw, valueEnd)
	}
	slices.SortStableFunc(members, func(a, b shapeMember) int { return strings.Compare(a.name, b.name) })
	dst = append(dst, '{')
	separate := false
	for i, member := range members {
		if i+1 < len(members) && members[i+1].name == member.name {
			continue
		}
		if separate {
			dst = append(dst, ',')
		}
		separate = true
		dst = appendCanonicalJSON(append(appendCanonicalString(dst, member.key), ':'), member.value)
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
	if !utf8.Valid(quoted) {
		return appendReencodedString(dst, quoted)
	}
	restore, copied := len(dst), 0
	for i := 0; i < len(quoted); i++ {
		switch quoted[i] {
		case '\\':
			i++
			if strings.IndexByte(`"\bfnrt`, quoted[i]) < 0 {
				return appendReencodedString(dst[:restore], quoted)
			}
		case '<', '>', '&', 0xe2:
			escaped, width := htmlSafeEscape(quoted[i:])
			if width > 0 {
				dst = append(append(dst, quoted[copied:i]...), escaped...)
				copied = i + width
				i = copied - 1
			}
		}
	}
	return append(dst, quoted[copied:]...)
}

func htmlSafeEscape(text []byte) (escaped string, width int) {
	switch {
	case text[0] == '<':
		return `\u003c`, 1
	case text[0] == '>':
		return `\u003e`, 1
	case text[0] == '&':
		return `\u0026`, 1
	case bytes.HasPrefix(text, []byte("\u2028")):
		return `\u2028`, 3
	case bytes.HasPrefix(text, []byte("\u2029")):
		return `\u2029`, 3
	default:
		return "", 0
	}
}

func appendReencodedString(dst, quoted []byte) []byte {
	encoded, _ := json.Marshal(decodeJSONString(quoted))
	return append(dst, encoded...)
}
