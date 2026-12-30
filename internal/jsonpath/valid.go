package jsonpath

import (
	"math"
	"math/bits"
)

func Valid(json string) bool {
	valid, _ := validWithin(json, math.MaxInt)
	return valid
}

func validWithin(json string, maxDepth int) (valid bool, bracketTooDeep byte) {
	i, ok := validValue(json, skipSpace(json, 0), maxDepth, &bracketTooDeep)
	return ok && skipSpace(json, i) == len(json), bracketTooDeep
}

func ValidBytes(json []byte) bool {
	return Valid(readOnlyString(json))
}

func ValidBytesWithin(json []byte, maxDepth int) (valid bool, bracketTooDeep byte) {
	return validWithin(readOnlyString(json), maxDepth)
}

func validValue(json string, i, maxDepth int, bracketTooDeep *byte) (next int, ok bool) {
	var containers nesting
	for {
		i = skipSpace(json, i)
		if i == len(json) {
			return i, false
		}
		switch json[i] {
		case '{', '[':
			if containers.depth == maxDepth {
				*bracketTooDeep = json[i]
				return i, false
			}
			isObject := json[i] == '{'
			i = skipSpace(json, i+1)
			if i < len(json) && json[i] == closer(isObject) {
				i++
				break
			}
			containers.push(isObject)
			if isObject {
				if i, ok = validKey(json, i); !ok {
					return i, false
				}
			}
			continue
		default:
			if i, ok = validScalar(json, i); !ok {
				return i, false
			}
		}
		if i, ok = containers.close(json, i); !ok || containers.depth == 0 {
			return i, ok
		}
	}
}

type nesting struct {
	depth   int
	objects []uint64
}

func (n *nesting) push(isObject bool) {
	word, bit := n.depth/64, uint64(1)<<(n.depth%64)
	if word == len(n.objects) {
		n.objects = append(n.objects, 0)
	}
	if isObject {
		n.objects[word] |= bit
	} else {
		n.objects[word] &^= bit
	}
	n.depth++
}

func (n *nesting) insideObject() bool {
	return n.objects[(n.depth-1)/64]>>((n.depth-1)%64)&1 == 1
}

func (n *nesting) close(json string, i int) (next int, ok bool) {
	for n.depth > 0 {
		i = skipSpace(json, i)
		if i == len(json) {
			return i, false
		}
		isObject := n.insideObject()
		if json[i] == ',' {
			if isObject {
				return validKey(json, skipSpace(json, i+1))
			}
			return i + 1, true
		}
		if json[i] != closer(isObject) {
			return i, false
		}
		n.depth--
		i++
	}
	return i, true
}

func closer(isObject bool) byte {
	if isObject {
		return '}'
	}
	return ']'
}

func validKey(json string, i int) (next int, ok bool) {
	if i == len(json) || json[i] != '"' {
		return i, false
	}
	if i, ok = validString(json, i); !ok {
		return i, false
	}
	i = skipSpace(json, i)
	if i == len(json) || json[i] != ':' {
		return i, false
	}
	return i + 1, true
}

func validScalar(json string, i int) (next int, ok bool) {
	switch json[i] {
	case '"':
		return validString(json, i)
	case 't':
		return validWord(json, i, "true")
	case 'f':
		return validWord(json, i, "false")
	case 'n':
		return validWord(json, i, "null")
	default:
		return validNumber(json, i)
	}
}

func validWord(json string, i int, word string) (next int, ok bool) {
	end := i + len(word)
	return end, end <= len(json) && json[i:end] == word
}

func validString(json string, open int) (next int, ok bool) {
	for i := open + 1; i < len(json); {
		if json[i] != '\\' {
			i = stringSpecial(json, i)
			if i == len(json) || json[i] < ' ' {
				return i, false
			}
			if json[i] == '"' {
				return i + 1, true
			}
		}
		if i+1 == len(json) {
			return i, false
		}
		if simpleEscapes[json[i+1]] != 0 {
			i += 2
			continue
		}
		if json[i+1] != 'u' || i+6 > len(json) || !allHex(json[i+2:i+6]) {
			return i, false
		}
		i += 6
	}
	return len(json), false
}

func stringSpecial(json string, i int) int {
	for i+8 <= len(json) {
		word := loadWord(json[i : i+8])
		if special := matchingBytesMask(word, '"') | matchingBytesMask(word, '\\') | belowSpaceMask(word); special != 0 {
			return i + bits.TrailingZeros64(special)>>3
		}
		i += 8
	}
	for i < len(json) && json[i] >= ' ' && json[i] != '"' && json[i] != '\\' {
		i++
	}
	return i
}

func allHex(digits string) bool {
	for i := range len(digits) {
		c := digits[i] | 0x20
		if (c < '0' || c > '9' || digits[i] != c) && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func validNumber(json string, i int) (next int, ok bool) {
	if json[i] == '-' {
		i++
	}
	if i < len(json) && json[i] == '0' {
		i++
	} else if i, ok = validDigits(json, i); !ok {
		return i, false
	}
	if i < len(json) && json[i] == '.' {
		if i, ok = validDigits(json, i+1); !ok {
			return i, false
		}
	}
	if i < len(json) && json[i]|0x20 == 'e' {
		i++
		if i < len(json) && (json[i] == '+' || json[i] == '-') {
			i++
		}
		return validDigits(json, i)
	}
	return i, true
}

func validDigits(json string, i int) (next int, ok bool) {
	start := i
	for i < len(json) && json[i] >= '0' && json[i] <= '9' {
		i++
	}
	return i, i > start
}
