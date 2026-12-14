package translate

import (
	"encoding/json"
	"fmt"

	"github.com/tidwall/gjson"
)

const MaxJSONNestingDepth = 256

func ValidateJSONObject(body []byte) error {
	return validateJSONObject(body)
}

func validateJSONObject(body []byte) error {
	if jsonNestingDepthExceeded(body, MaxJSONNestingDepth) {
		return fmt.Errorf("%w: nesting depth exceeds %d", ErrNotJSONObject, MaxJSONNestingDepth)
	}
	if !gjson.ValidBytes(body) {
		return fmt.Errorf("%w: invalid JSON", ErrNotJSONObject)
	}
	members, ok := scanRootMembers(body)
	if !ok {
		return fmt.Errorf("%w: body is not a JSON object", ErrNotJSONObject)
	}
	if dup, hasDup := findDuplicateRootKey(members); hasDup {
		return fmt.Errorf("%w: duplicate top-level key %q", ErrNotJSONObject, dup)
	}
	return nil
}

func jsonNestingDepthExceeded(body []byte, maxDepth int) bool {
	depth := 0
	inString := false
	escaped := false
	for _, b := range body {
		if inString {
			if escaped {
				escaped = false
				continue
			}
			if b == '\\' {
				escaped = true
				continue
			}
			if b == '"' {
				inString = false
			}
			continue
		}
		switch b {
		case '"':
			inString = true
		case '{', '[':
			depth++
			if depth > maxDepth {
				return true
			}
		case '}', ']':
			if depth > 0 {
				depth--
			}
		}
	}
	return false
}

func findDuplicateRootKey(members []rootMember) (string, bool) {
	if len(members) <= 1 {
		return "", false
	}
	seen := make(map[string]struct{}, len(members))
	for _, m := range members {
		if _, exists := seen[m.key]; exists {
			return m.key, true
		}
		seen[m.key] = struct{}{}
	}
	return "", false
}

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
