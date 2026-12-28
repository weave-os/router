package jsonpath

import (
	"math/bits"
	"strconv"
	"strings"
)

const (
	prefixScanBytes = 128

	everyByte    = 0x0101010101010101
	everyHighBit = 0x8080808080808080
)

type tokenKind uint8

const (
	noToken tokenKind = iota
	stringToken
	containerToken
	literalToken
	nullOrNaNToken
	numberToken
)

var tokenKinds = [256]tokenKind{
	'"': stringToken,
	'{': containerToken, '[': containerToken,
	't': literalToken, 'f': literalToken,
	'n': nullOrNaNToken,
	'+': numberToken, '-': numberToken, 'i': numberToken, 'I': numberToken, 'N': numberToken,
	'0': numberToken, '1': numberToken, '2': numberToken, '3': numberToken, '4': numberToken,
	'5': numberToken, '6': numberToken, '7': numberToken, '8': numberToken, '9': numberToken,
}

const quoteStep = 2

var nestingSteps = [256]int8{
	'"': quoteStep,
	'{': 1, '[': 1, '(': 1,
	'}': -1, ']': -1, ')': -1,
}

func nextToken(json string, i int) int {
	for i < len(json) && tokenKinds[json[i]] == noToken {
		i++
	}
	return i
}

func tokenEnd(json string, start int) (int, bool) {
	switch tokenKinds[json[start]] {
	case stringToken:
		end := stringEnd(json, start)
		if end >= len(json) {
			return len(json), false
		}
		return end + 1, true
	case containerToken:
		return containerEnd(json, start), true
	case literalToken:
		return literalEnd(json, start), true
	case nullOrNaNToken:
		if startsNaN(json, start) {
			return numberEnd(json, start), true
		}
		return literalEnd(json, start), true
	default:
		return numberEnd(json, start), true
	}
}

func startsNaN(json string, start int) bool {
	return start+1 < len(json) && json[start+1] != 'u'
}

func readToken(json string, start int) (value Result, end int, terminated bool) {
	value.Index = start
	switch tokenKinds[json[start]] {
	case stringToken:
		end = stringEnd(json, start)
		value.Type = String
		if end >= len(json) {
			value.Raw, value.Str = json[start:], unescapeIfNeeded(json[start+1:])
			return value, len(json), false
		}
		value.Raw, value.Str = json[start:end+1], unescapeIfNeeded(json[start+1:end])
		return value, end + 1, true
	case containerToken:
		end = containerEnd(json, start)
		value.Type, value.Raw = JSON, json[start:min(end, len(json))]
		return value, end, true
	case literalToken:
		end = literalEnd(json, start)
		value.Type, value.Raw = True, json[start:end]
		if json[start] == 'f' {
			value.Type = False
		}
		return value, end, true
	case nullOrNaNToken:
		if !startsNaN(json, start) {
			end = literalEnd(json, start)
			value.Raw = json[start:end]
			return value, end, true
		}
	default:
	}
	end = numberEnd(json, start)
	return numberResult(json[start:end], start), end, true
}

func numberResult(raw string, index int) Result {
	number, _ := strconv.ParseFloat(raw, 64)
	return Result{Type: Number, Raw: raw, Num: number, Index: index}
}

func literalEnd(json string, start int) int {
	i := start + 1
	for i < len(json) && json[i] >= 'a' && json[i] <= 'z' {
		i++
	}
	return i
}

func numberEnd(json string, start int) int {
	i := start + 1
	for i < len(json) && json[i] > ' ' && json[i] != ',' && json[i] != ']' && json[i] != '}' {
		i++
	}
	return i
}

func containerEnd(json string, open int) int {
	depth := 1
	i := open + 1
	for ; i < len(json); i++ {
		switch nestingSteps[json[i]] {
		case 0:
			continue
		case quoteStep:
			i = stringEnd(json, i)
		case 1:
			depth++
		default:
			depth--
			if depth == 0 {
				return i + 1
			}
		}
	}
	return i
}

func stringEnd(json string, open int) int {
	i := open + 1
	for ; i+8 <= len(json); i++ {
		if i > open+prefixScanBytes {
			if end, ok := skipString(json, open); ok {
				return end
			}
			break
		}
		quotes := matchingBytesMask(loadWord(json[i:i+8]), '"')
		if quotes == 0 {
			i += 7
			continue
		}
		i += bits.TrailingZeros64(quotes) >> 3
		if json[i-1] != '\\' || !escapedAt(json, open, i) {
			return i
		}
	}
	return findClosingQuote(json, open, i)
}

func findClosingQuote(json string, open, from int) int {
	for i := from; i < len(json); i++ {
		if i+8 <= len(json) {
			quotes := matchingBytesMask(loadWord(json[i:i+8]), '"')
			if quotes == 0 {
				i += 7
				continue
			}
			i += bits.TrailingZeros64(quotes) >> 3
		}
		if json[i] == '"' && !escapedAt(json, open, i) {
			return i
		}
	}
	return len(json)
}

func escapedAt(json string, open, i int) bool {
	first := i
	for first > open+1 && json[first-1] == '\\' {
		first--
	}
	return (i-first)%2 == 1
}

func loadWord(s string) uint64 {
	_ = s[7]
	return uint64(s[0]) | uint64(s[1])<<8 | uint64(s[2])<<16 | uint64(s[3])<<24 |
		uint64(s[4])<<32 | uint64(s[5])<<40 | uint64(s[6])<<48 | uint64(s[7])<<56
}

func matchingBytesMask(word uint64, c byte) uint64 {
	word ^= everyByte * uint64(c)
	return (word - everyByte) &^ word & everyHighBit
}

func belowSpaceMask(word uint64) uint64 {
	return (word - everyByte*' ') &^ word & everyHighBit
}

func skipSpace(json string, i int) int {
	for i < len(json) && (json[i] == ' ' || json[i] == '\t' || json[i] == '\n' || json[i] == '\r') {
		i++
	}
	return i
}

func firstContainer(json string) int {
	if json != "" && (json[0] == '{' || json[0] == '[') {
		return 0
	}
	object := strings.IndexByte(json, '{')
	if object < 0 {
		return strings.IndexByte(json, '[')
	}
	if array := strings.IndexByte(json[:object], '['); array >= 0 {
		return array
	}
	return object
}
