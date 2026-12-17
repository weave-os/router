package sse_test

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"math"
	"strings"
	"testing"
	"unicode/utf8"

	"weave-os/router/internal/sse"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWriteJSONString_PlainStringIsQuoted(t *testing.T) {
	var buf bytes.Buffer
	w := bufio.NewWriter(&buf)

	sse.WriteJSONString(w, "hello")
	require.NoError(t, w.Flush())

	assert.Equal(t, `"hello"`, buf.String())
}

func TestWriteJSONString_EscapesQuotesAndBackslashes(t *testing.T) {
	var buf bytes.Buffer
	w := bufio.NewWriter(&buf)

	sse.WriteJSONString(w, `say "hi"\now`)
	require.NoError(t, w.Flush())

	assert.Equal(t, `"say \"hi\"\\now"`, buf.String())
}

func TestWriteJSONString_EscapesControlCharacters(t *testing.T) {
	var buf bytes.Buffer
	w := bufio.NewWriter(&buf)

	sse.WriteJSONString(w, "a\nb\tc")
	require.NoError(t, w.Flush())

	assert.Equal(t, "\"a\\u000ab\\u0009c\"", buf.String())
}

// TestWriteJSONString_EscapesLineSeparators covers U+2028/U+2029, which are
// valid inside a JSON string but illegal as literal characters inside a
// JavaScript string; escaping them keeps output safe for any consumer that
// naively eval's or line-splits the payload.
func TestWriteJSONString_EscapesLineSeparators(t *testing.T) {
	var buf bytes.Buffer
	w := bufio.NewWriter(&buf)

	sse.WriteJSONString(w, "before\u2028middle\u2029after")
	require.NoError(t, w.Flush())

	assert.Equal(t, "\"before\\u2028middle\\u2029after\"", buf.String())
}

func TestWriteJSONString_EmptyStringWritesEmptyQuotes(t *testing.T) {
	var buf bytes.Buffer
	w := bufio.NewWriter(&buf)

	sse.WriteJSONString(w, "")
	require.NoError(t, w.Flush())

	assert.Equal(t, `""`, buf.String())
}

func TestWriteJSONString_PassesThroughMultiByteRunes(t *testing.T) {
	var buf bytes.Buffer
	w := bufio.NewWriter(&buf)

	sse.WriteJSONString(w, "café 中文")
	require.NoError(t, w.Flush())

	assert.Equal(t, "\"café 中文\"", buf.String())
}

func TestWriteJSONInt_Zero(t *testing.T) {
	var buf bytes.Buffer
	w := bufio.NewWriter(&buf)

	sse.WriteJSONInt(w, 0)
	require.NoError(t, w.Flush())

	assert.Equal(t, "0", buf.String())
}

func TestWriteJSONInt_Negative(t *testing.T) {
	var buf bytes.Buffer
	w := bufio.NewWriter(&buf)

	sse.WriteJSONInt(w, -42)
	require.NoError(t, w.Flush())

	assert.Equal(t, "-42", buf.String())
}

func TestWriteJSONInt_LargeValue(t *testing.T) {
	var buf bytes.Buffer
	w := bufio.NewWriter(&buf)

	sse.WriteJSONInt(w, math.MaxInt64)
	require.NoError(t, w.Flush())

	assert.Equal(t, "9223372036854775807", buf.String())
}

func referenceJSONString(s string) []byte {
	out := []byte{'"'}
	for _, c := range s {
		switch {
		case c == '"':
			out = append(out, '\\', '"')
		case c == '\\':
			out = append(out, '\\', '\\')
		case c < 0x20, c == '\u2028', c == '\u2029':
			out = append(out, fmt.Sprintf("\\u%04x", c)...)
		default:
			out = utf8.AppendRune(out, c)
		}
	}
	return append(out, '"')
}

func jsonStringCorpus() map[string]string {
	controls := make([]byte, 0, 0x20)
	for b := 0x00; b < 0x20; b++ {
		controls = append(controls, byte(b))
	}
	return map[string]string{
		"empty":                    "",
		"plain ascii":              "the quick brown fox",
		"quotes":                   "say \"hi\" \"there\"",
		"backslashes":              "C:\\path\\to\\file",
		"quote at start":           "\"leading",
		"quote at end":             "trailing\"",
		"backslash at end":         "trailing\\",
		"control bytes":            string(controls),
		"newline tab nul":          "a\nb\tc\x00d",
		"line separators":          "x\u2028y\u2029z",
		"multibyte":                "café 中文 😀 \u00e9\u4e2d",
		"emoji cluster":            "👩‍👩‍👧‍👦 family",
		"escape at start":          "\"start" + strings.Repeat("ok", 64),
		"escape in middle":         strings.Repeat("ok", 64) + "\\x" + strings.Repeat("ok", 64),
		"escape at end":            strings.Repeat("ok", 64) + "\"",
		"long escapey":             strings.Repeat("\"a\\b\n", 50),
		"literal replacement char": "pre\ufffdpost",
		"lone invalid":             "\xff",
		"invalid at start":         "\xffplain",
		"invalid at end":           "plain\xff",
		"invalid in middle":        "pre\xffpost",
		"truncated 3-byte":         "ok\xe4\xb8",
		"truncated 2-byte":         "ok\xc3",
		"overlong":                 "ok\xc0\xaf",
		"mixed invalid":            "a\xff\"" + "\u2028" + "\xc3",
	}
}

func TestAppendJSONString_MatchesReference(t *testing.T) {
	for name, input := range jsonStringCorpus() {
		t.Run(name, func(t *testing.T) {
			want := referenceJSONString(input)
			got := sse.AppendJSONString(nil, input)
			assert.Equal(t, string(want), string(got))
		})
	}
}

func TestAppendJSONString_AppendsWithoutClobberingPrefix(t *testing.T) {
	prefix := []byte("PREFIX:")
	for name, input := range jsonStringCorpus() {
		t.Run(name, func(t *testing.T) {
			dst := append([]byte(nil), prefix...)
			got := sse.AppendJSONString(dst, input)
			assert.Equal(t, prefix, got[:len(prefix)])
			assert.Equal(t, string(referenceJSONString(input)), string(got[len(prefix):]))
		})
	}
}

func TestWriteJSONString_MatchesAppendAndReference(t *testing.T) {
	for name, input := range jsonStringCorpus() {
		t.Run(name, func(t *testing.T) {
			var buf bytes.Buffer
			w := bufio.NewWriter(&buf)
			sse.WriteJSONString(w, input)
			require.NoError(t, w.Flush())

			want := referenceJSONString(input)
			assert.Equal(t, string(want), buf.String(), "WriteJSONString diverged from reference")
			assert.Equal(t, string(want), string(sse.AppendJSONString(nil, input)), "WriteJSONString diverged from AppendJSONString")
		})
	}
}

func TestWriteJSONString_ZeroAllocationsWhenWarmed(t *testing.T) {
	w := bufio.NewWriterSize(io.Discard, 4096)
	sse.WriteJSONString(w, "warmup")
	require.NoError(t, w.Flush())

	sample := strings.Repeat("\"quoted\"\\path\n", 32) + "café\u2028end"
	allocs := testing.AllocsPerRun(1000, func() {
		sse.WriteJSONString(w, sample)
	})
	assert.Zero(t, allocs)
}

func TestWriteJSONInt_MinValue(t *testing.T) {
	var buf bytes.Buffer
	w := bufio.NewWriter(&buf)

	sse.WriteJSONInt(w, math.MinInt64)
	require.NoError(t, w.Flush())

	assert.Equal(t, "-9223372036854775808", buf.String())
}

func TestWriteJSONInt_ZeroAllocationsWhenWarmed(t *testing.T) {
	w := bufio.NewWriterSize(io.Discard, 4096)
	sse.WriteJSONInt(w, 1)
	require.NoError(t, w.Flush())

	allocs := testing.AllocsPerRun(1000, func() {
		sse.WriteJSONInt(w, math.MinInt64)
	})
	assert.Zero(t, allocs)
}

func TestAppendJSONString_ReusesCapacityWithoutGrowth(t *testing.T) {
	dst := make([]byte, 0, 256)
	grown := sse.AppendJSONString(dst, strings.Repeat("a", 100))
	sample := "\"quoted\"\\path\n\u2028café"
	var out []byte
	allocs := testing.AllocsPerRun(1000, func() {
		out = sse.AppendJSONString(grown[:0], sample)
	})
	assert.Zero(t, allocs)
	assert.Equal(t, string(referenceJSONString(sample)), string(out))
}
