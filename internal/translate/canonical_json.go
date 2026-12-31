package translate

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
)

type canonicalJSONWriter struct {
	compact  []byte
	out      []byte
	unsorted []byte
}

type canonicalMember struct {
	key        string
	start, end int
}

func canonicalizeJSON(raw json.RawMessage) ([]byte, error) {
	var compact bytes.Buffer
	if err := json.Compact(&compact, raw); err != nil {
		return nil, err
	}
	if first := compact.Bytes()[0]; first != '{' && first != '[' {
		return compact.Bytes(), nil
	}
	writer := canonicalJSONWriter{compact: compact.Bytes(), out: make([]byte, 0, compact.Len())}
	if _, err := writer.value(0); err != nil {
		return nil, err
	}
	var canonical bytes.Buffer
	json.HTMLEscape(&canonical, writer.out)
	return canonical.Bytes(), nil
}

func (w *canonicalJSONWriter) value(start int) (int, error) {
	switch w.compact[start] {
	case '{':
		return w.object(start)
	case '[':
		return w.array(start)
	default:
		end, _ := skipJSONValue(w.compact, start)
		w.out = append(w.out, w.compact[start:end]...)
		return end, nil
	}
}

func (w *canonicalJSONWriter) array(start int) (int, error) {
	pos := start + 1
	w.out = append(w.out, '[')
	for w.compact[pos] != ']' {
		if w.compact[pos] == ',' {
			w.out = append(w.out, ',')
			pos++
		}
		end, err := w.value(pos)
		if err != nil {
			return 0, err
		}
		pos = end
	}
	w.out = append(w.out, ']')
	return pos + 1, nil
}

func (w *canonicalJSONWriter) object(start int) (int, error) {
	pos := start + 1
	unsortedStart := len(w.out)
	var members []canonicalMember
	for w.compact[pos] != '}' {
		if w.compact[pos] == ',' {
			pos++
		}
		keyEnd, _ := skipJSONString(w.compact, pos)
		key, encodedKey, err := canonicalJSONKey(w.compact[pos:keyEnd])
		if err != nil {
			return 0, err
		}
		member := canonicalMember{key: key, start: len(w.out) - unsortedStart}
		w.out = append(append(w.out, encodedKey...), ':')
		if pos, err = w.value(keyEnd + 1); err != nil {
			return 0, err
		}
		member.end = len(w.out) - unsortedStart
		members = append(members, member)
	}
	w.unsorted = append(w.unsorted[:0], w.out[unsortedStart:]...)
	w.out = append(w.out[:unsortedStart], '{')
	slices.SortStableFunc(members, func(a, b canonicalMember) int { return strings.Compare(a.key, b.key) })
	for i, member := range members {
		if i+1 < len(members) && members[i+1].key == member.key {
			continue
		}
		if len(w.out) > unsortedStart+1 {
			w.out = append(w.out, ',')
		}
		w.out = append(w.out, w.unsorted[member.start:member.end]...)
	}
	w.out = append(w.out, '}')
	return pos + 1, nil
}

func canonicalJSONKey(raw []byte) (key string, encoded []byte, err error) {
	if !slices.ContainsFunc(raw, func(b byte) bool { return b == '\\' || b >= 0x7f }) {
		return string(raw[1 : len(raw)-1]), raw, nil
	}
	if err := json.Unmarshal(raw, &key); err != nil {
		return "", nil, err
	}
	encoded, err = json.Marshal(key)
	return key, encoded, err
}
