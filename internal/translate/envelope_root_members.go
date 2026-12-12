package translate

import (
	"encoding/json"
)

type rootMember struct {
	key        string
	keyStart   int
	valueStart int
	valueEnd   int
}

func scanRootMembers(body []byte) ([]rootMember, bool) {
	var members []rootMember
	i := skipJSONSpace(body, 0)
	if i >= len(body) || body[i] != '{' {
		return nil, false
	}
	i++
	for {
		i = skipJSONSpace(body, i)
		if i >= len(body) {
			return nil, false
		}
		if body[i] == '}' {
			return members, true
		}
		if body[i] != '"' {
			return nil, false
		}
		keyStart := i
		keyEnd, ok := skipJSONString(body, i)
		if !ok {
			return nil, false
		}
		key, ok := decodeJSONKey(body[keyStart:keyEnd])
		if !ok {
			return nil, false
		}
		i = skipJSONSpace(body, keyEnd)
		if i >= len(body) || body[i] != ':' {
			return nil, false
		}
		i = skipJSONSpace(body, i+1)
		valueStart := i
		valueEnd, ok := skipJSONValue(body, i)
		if !ok {
			return nil, false
		}
		members = append(members, rootMember{key: key, keyStart: keyStart, valueStart: valueStart, valueEnd: valueEnd})
		i = skipJSONSpace(body, valueEnd)
		if i < len(body) && body[i] == ',' {
			i++
			continue
		}
		if i < len(body) && body[i] == '}' {
			return members, true
		}
		return nil, false
	}
}

func decodeJSONKey(raw []byte) (string, bool) {
	if len(raw) < 2 {
		return "", false
	}
	inner := raw[1 : len(raw)-1]
	for _, b := range inner {
		if b == '\\' {
			var key string
			if err := json.Unmarshal(raw, &key); err != nil {
				return "", false
			}
			return key, true
		}
	}
	return string(inner), true
}

func skipJSONSpace(body []byte, i int) int {
	for ; i < len(body); i++ {
		switch body[i] {
		case ' ', '\t', '\r', '\n':
			continue
		}
		break
	}
	return i
}

func skipJSONString(body []byte, i int) (int, bool) {
	if i >= len(body) || body[i] != '"' {
		return 0, false
	}
	for j := i + 1; j < len(body); j++ {
		switch body[j] {
		case '\\':
			j++
		case '"':
			return j + 1, true
		}
	}
	return 0, false
}

func skipJSONValue(body []byte, i int) (int, bool) {
	if i >= len(body) {
		return 0, false
	}
	switch body[i] {
	case '"':
		return skipJSONString(body, i)
	case '{', '[':
		return skipJSONContainer(body, i)
	default:
		return skipJSONScalar(body, i)
	}
}

func skipJSONContainer(body []byte, i int) (int, bool) {
	depth := 0
	for j := i; j < len(body); j++ {
		switch body[j] {
		case '"':
			end, ok := skipJSONString(body, j)
			if !ok {
				return 0, false
			}
			j = end - 1
		case '{', '[':
			depth++
		case '}', ']':
			depth--
			if depth == 0 {
				return j + 1, true
			}
			if depth < 0 {
				return 0, false
			}
		}
	}
	return 0, false
}

func skipJSONScalar(body []byte, i int) (int, bool) {
	for j := i; j < len(body); j++ {
		switch body[j] {
		case ',', '}', ']', ' ', '\t', '\r', '\n':
			if j == i {
				return 0, false
			}
			return j, true
		}
	}
	if i >= len(body) {
		return 0, false
	}
	return len(body), true
}
