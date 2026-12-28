package jsonpath

import (
	"encoding/json"
	"math/bits"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

func unescapeIfNeeded(text string) string {
	if strings.IndexByte(text, '\\') < 0 {
		return text
	}
	return unescape(text)
}

func unescape(text string) string {
	out := make([]byte, 0, len(text))
	for i := 0; i < len(text) && text[i] >= ' '; {
		if text[i] != '\\' {
			end := plainEnd(text, i)
			out = append(out, text[i:end]...)
			i = end
			continue
		}
		if i+1 == len(text) {
			break
		}
		if plain := simpleEscapes[text[i+1]]; plain != 0 {
			out = append(out, plain)
			i += 2
			continue
		}
		if text[i+1] != 'u' || i+6 > len(text) {
			break
		}
		decoded, size := unicodeEscape(text[i:])
		out = utf8.AppendRune(out, decoded)
		i += size
	}
	return readOnlyString(out)
}

func plainEnd(text string, i int) int {
	for i+8 <= len(text) {
		word := loadWord(text[i : i+8])
		if special := matchingBytesMask(word, '\\') | belowSpaceMask(word); special != 0 {
			return i + bits.TrailingZeros64(special)>>3
		}
		i += 8
	}
	for i < len(text) && text[i] >= ' ' && text[i] != '\\' {
		i++
	}
	return i
}

var simpleEscapes = [256]byte{
	'"': '"', '\\': '\\', '/': '/', 'b': '\b', 'f': '\f', 'n': '\n', 'r': '\r', 't': '\t',
}

func unicodeEscape(text string) (rune, int) {
	decoded := hexRune(text[2:6])
	if utf16.IsSurrogate(decoded) && len(text) >= 12 && text[6] == '\\' && text[7] == 'u' {
		return utf16.DecodeRune(decoded, hexRune(text[8:12])), 12
	}
	return decoded, 6
}

func hexRune(digits string) rune {
	value, _ := strconv.ParseUint(digits, 16, 16)
	return rune(value)
}

func quoteForEdit(text string) string {
	for i := range len(text) {
		if text[i] < ' ' || text[i] > 0x7f || text[i] == '"' || text[i] == '\\' {
			encoded, _ := json.Marshal(text)
			return readOnlyString(encoded)
		}
	}
	return `"` + text + `"`
}
