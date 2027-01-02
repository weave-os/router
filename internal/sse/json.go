package sse

import (
	"bufio"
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
	return append(dst,
		'\\',
		'u',
		hexDigits[(c>>12)&0xf],
		hexDigits[(c>>8)&0xf],
		hexDigits[(c>>4)&0xf],
		hexDigits[c&0xf],
	)
}

func appendJSONEscapeASCII(dst []byte, b byte) []byte {
	switch b {
	case '"':
		return append(dst, '\\', '"')
	case '\\':
		return append(dst, '\\', '\\')
	default:
		return appendJSONUnicodeEscape(dst, rune(b))
	}
}

func AppendJSONString(dst []byte, s string) []byte {
	dst = append(dst, '"')
	start := 0
	for i := 0; i < len(s); {
		if b := s[i]; b < utf8.RuneSelf {
			if b >= 0x20 && b != '"' && b != '\\' {
				i++
				continue
			}
			if start < i {
				dst = append(dst, s[start:i]...)
			}
			dst = appendJSONEscapeASCII(dst, b)
			i++
			start = i
			continue
		}
		c, size := utf8.DecodeRuneInString(s[i:])
		if c == utf8.RuneError && size == 1 {
			if start < i {
				dst = append(dst, s[start:i]...)
			}
			dst = utf8.AppendRune(dst, utf8.RuneError)
			i++
			start = i
			continue
		}
		if c == '\u2028' || c == '\u2029' {
			if start < i {
				dst = append(dst, s[start:i]...)
			}
			dst = appendJSONUnicodeEscape(dst, c)
			i += size
			start = i
			continue
		}
		i += size
	}
	if start < len(s) {
		dst = append(dst, s[start:]...)
	}
	return append(dst, '"')
}

func WriteJSONString(w *bufio.Writer, s string) {
	w.WriteByte('"')
	for _, c := range s {
		switch {
		case c == '"':
			w.WriteByte('\\')
			w.WriteByte('"')
		case c == '\\':
			w.WriteByte('\\')
			w.WriteByte('\\')
		case c < 0x20, c == '\u2028', c == '\u2029':
			writeJSONUnicodeEscape(w, c)
		default:
			w.WriteRune(c)
		}
	}
	w.WriteByte('"')
}

func WriteJSONInt(w *bufio.Writer, n int64) {
	var scratch [20]byte
	w.Write(strconv.AppendInt(scratch[:0], n, 10))
}
