package translate

import (
	"encoding/json"
	"fmt"

	"weave-os/router/internal/jsonpath"
)

const MaxJSONNestingDepth = 256

func ValidateJSONObject(body []byte) error {
	if jsonNestingDepthExceeded(body, MaxJSONNestingDepth) {
		return fmt.Errorf("%w: nesting depth exceeds %d", ErrNotJSONObject, MaxJSONNestingDepth)
	}
	if !jsonpath.ValidBytes(body) {
		return fmt.Errorf("%w: invalid JSON", ErrNotJSONObject)
	}
	seen := make(map[string]struct{}, 8)
	var dup string
	hasDup := false
	ok := visitRootMembers(body, func(m rootMember) bool {
		if _, exists := seen[m.key]; exists {
			dup = m.key
			hasDup = true
			return false
		}
		seen[m.key] = struct{}{}
		return true
	})
	if hasDup {
		return fmt.Errorf("%w: duplicate top-level key %q", ErrNotJSONObject, dup)
	}
	if !ok {
		return fmt.Errorf("%w: body is not a JSON object", ErrNotJSONObject)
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

type rootMember struct {
	key        string
	keyStart   int
	valueStart int
	valueEnd   int
}

func scanRootMembers(body []byte) ([]rootMember, bool) {
	var members []rootMember
	ok := visitRootMembers(body, func(m rootMember) bool {
		members = append(members, m)
		return true
	})
	if !ok {
		return nil, false
	}
	return members, true
}

func visitRootMembers(body []byte, visit func(rootMember) bool) bool {
	i := skipJSONSpace(body, 0)
	if i >= len(body) || body[i] != '{' {
		return false
	}
	i = skipJSONSpace(body, i+1)
	if i >= len(body) {
		return false
	}
	if body[i] == '}' {
		return true
	}
	for {
		member, next, ok := parseRootMember(body, i)
		if !ok {
			return false
		}
		if !visit(member) {
			return true
		}
		i = skipJSONSpace(body, next)
		if i >= len(body) {
			return false
		}
		if body[i] == '}' {
			return true
		}
		if body[i] != ',' {
			return false
		}
		i = skipJSONSpace(body, i+1)
	}
}

func parseRootMember(body []byte, i int) (rootMember, int, bool) {
	if i >= len(body) || body[i] != '"' {
		return rootMember{}, 0, false
	}
	keyStart := i
	keyEnd, ok := skipJSONString(body, i)
	if !ok {
		return rootMember{}, 0, false
	}
	key, ok := decodeJSONKey(body[keyStart:keyEnd])
	if !ok {
		return rootMember{}, 0, false
	}
	i = skipJSONSpace(body, keyEnd)
	if i >= len(body) || body[i] != ':' {
		return rootMember{}, 0, false
	}
	valueStart := skipJSONSpace(body, i+1)
	valueEnd, ok := skipJSONValue(body, valueStart)
	if !ok {
		return rootMember{}, 0, false
	}
	return rootMember{key: key, keyStart: keyStart, valueStart: valueStart, valueEnd: valueEnd}, valueEnd, true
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
		end, _, ok := skipJSONContainer(body, i)
		return end, ok
	default:
		return skipJSONScalar(body, i)
	}
}

func skipJSONContainer(body []byte, i int) (end, levels int, ok bool) {
	depth := 0
	for j := i; j < len(body); j++ {
		switch body[j] {
		case '"':
			if end, ok = skipJSONString(body, j); !ok {
				return 0, 0, false
			}
			j = end - 1
		case '{', '[':
			depth++
			levels = max(levels, depth)
		case '}', ']':
			depth--
			if depth == 0 {
				return j + 1, levels, true
			}
			if depth < 0 {
				return 0, 0, false
			}
		}
	}
	return 0, 0, false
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
