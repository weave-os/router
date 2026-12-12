package sse

import (
	"bufio"
	"slices"
	"strconv"
	"unicode/utf8"
)

const hexDigits = "0123456789abcdef"

func writeJSONUnicodeEscape(w *bufio.Writer, c rune) {
	w.WriteByte('\\')
	w.WriteByte('u')
	w.WriteByte(hexDigits[(c>>12)&0xf])
	w.WriteByte(hexDigits[(c>>8)&0xf])
	w.WriteByte(hexDigits[(c>>4)&0xf])
	w.WriteByte(hexDigits[c&0xf])
}

func appendJSONUnicodeEscape(dst []byte, c rune) []byte {
	return append(dst, '\\', 'u',
		hexDigits[(c>>12)&0xf],
		hexDigits[(c>>8)&0xf],
		hexDigits[(c>>4)&0xf],
		hexDigits[c&0xf])
}

func nextJSONEscape(s string, i int) (int, rune, int) {
	pos := i
	for pos < len(s) {
		b := s[pos]
		if b < utf8.RuneSelf {
			if b >= 0x20 && b != '"' && b != '\\' {
				pos++
				continue
			}
			return pos, rune(b), 1
		}
		r, size := utf8.DecodeRuneInString(s[pos:])
		if r == utf8.RuneError && size == 1 {
			return pos, r, size
		}
		if r == '\u2028' || r == '\u2029' {
			return pos, r, size
		}
		pos += size
	}
	return pos, 0, 0
}

func AppendJSONString(dst []byte, s string) []byte {
	dst = slices.Grow(dst, len(s)+2)
	dst = append(dst, '"')
	i := 0
	for i < len(s) {
		pos, r, size := nextJSONEscape(s, i)
		dst = append(dst, s[i:pos]...)
		if size == 0 {
			break
		}
		switch {
		case r == '"':
			dst = append(dst, '\\', '"')
		case r == '\\':
			dst = append(dst, '\\', '\\')
		case r < 0x20 || r == '\u2028' || r == '\u2029':
			dst = appendJSONUnicodeEscape(dst, r)
		default:
			dst = utf8.AppendRune(dst, r)
		}
		i = pos + size
	}
	return append(dst, '"')
}

func WriteJSONString(w *bufio.Writer, s string) {
	w.WriteByte('"')
	i := 0
	for i < len(s) {
		pos, r, size := nextJSONEscape(s, i)
		w.WriteString(s[i:pos])
		if size == 0 {
			break
		}
		switch {
		case r == '"':
			w.WriteByte('\\')
			w.WriteByte('"')
		case r == '\\':
			w.WriteByte('\\')
			w.WriteByte('\\')
		case r < 0x20 || r == '\u2028' || r == '\u2029':
			writeJSONUnicodeEscape(w, r)
		default:
			w.WriteRune(r)
		}
		i = pos + size
	}
	w.WriteByte('"')
}

func WriteJSONInt(w *bufio.Writer, n int64) {
	var scratch [20]byte
	for _, b := range strconv.AppendInt(scratch[:0], n, 10) {
		w.WriteByte(b)
	}
}
