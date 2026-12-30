package jsonpath

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func closingQuoteOneByteAtATime(json string, open int) int {
	for i := open + 1; i < len(json); i++ {
		switch json[i] {
		case '\\':
			i++
		case '"':
			return i
		}
	}
	return len(json)
}

func TestStringEndAtEveryLengthAndOffset(t *testing.T) {
	endings := []string{`"`, `\"`, `\\"`, `\\\"`, `\`, `\\`, ``, `\""`, `","b":1}`, `\",\"b":1}`, "\n\"", `é"`}
	for length := range 300 {
		body := strings.Repeat("a", length)
		for _, ending := range endings {
			for _, offset := range []int{0, 1, 7, 15, 16, 31, 32, 33} {
				json := strings.Repeat(" ", offset) + `"` + body + ending
				want := closingQuoteOneByteAtATime(json, offset)
				if got := stringEnd(json, offset); got != want {
					t.Fatalf("length %d, ending %q, offset %d: closing quote at %d, want %d", length, ending, offset, got, want)
				}
			}
		}
	}
}

func TestStringEndWithBackslashRunsAcrossBlocks(t *testing.T) {
	for before := range 140 {
		for run := range 40 {
			for _, after := range []string{`"`, `x"`, ``, `x`, `" "`} {
				json := `"` + strings.Repeat("b", before) + strings.Repeat(`\`, run) + after
				want := closingQuoteOneByteAtATime(json, 0)
				if got := stringEnd(json, 0); got != want {
					t.Fatalf("%d bytes, %d backslashes, then %q: closing quote at %d, want %d", before, run, after, got, want)
				}
			}
		}
	}
}

func TestUnterminatedStringIsNeverValid(t *testing.T) {
	for length := range 300 {
		text := strings.Repeat("a", length)
		for _, document := range []string{`"` + text, `"` + text + `\"`, `["` + text + `\"`, `{"k":"` + text} {
			require.False(t, Valid(document), "unterminated string of %d bytes", length)
			result := Parse(document)
			assert.Equal(t, document, result.Raw)
		}
	}
}

func TestDeepNestingIsHandledWithoutRecursion(t *testing.T) {
	const depth = 5_000_000
	open := strings.Repeat("[", depth)
	assert.False(t, Valid(open))
	assert.True(t, Valid(open+strings.Repeat("]", depth)))
	assert.False(t, Valid(open+strings.Repeat("}", depth)))
	assert.Len(t, Get(`{"a":`+open+strings.Repeat("]", depth)+`}`, "a").Raw, 2*depth)
	mixed := strings.Repeat(`{"a":[`, 100_000)
	assert.True(t, Valid(mixed+strings.Repeat(`]}`, 100_000)))
	assert.False(t, Valid(mixed+strings.Repeat(`}]`, 100_000)))
}

func TestHugeArrayIndexIsRefusedInsteadOfPadded(t *testing.T) {
	for _, edit := range []struct{ document, path string }{
		{`[]`, "99999999"},
		{`[1]`, "9223372036854775807"},
		{``, "99999999"},
		{`{}`, "a.99999999"},
		{`{"a":[]}`, "a.99999999.b"},
		{`{"a":1}`, "a.9223372036854775807.b"},
		{`[1]`, "9223372036854775808"},
		{`[1]`, "4294967296"},
		{`{"a":1}`, "a.4294967295"},
		{`{"a":[1,2]}`, "a.9223372036854775809"},
	} {
		edited, err := SetRaw(edit.document, edit.path, "1")
		require.ErrorIs(t, err, errIndexTooLarge, "%s in %s", edit.path, edit.document)
		require.Equal(t, edit.document, edited)
	}
	for _, path := range []string{"9223372036854775808", "18446744073709551615", "18446744073709551616", "99999999999999999999999999"} {
		for _, document := range []string{``, `1`, `[]`, `[1]`, `[1,2,3]`, `{}`, `{"a":[1]}`} {
			for _, prefix := range []string{"", "a.", "0.", "b.0."} {
				assert.NotPanics(t, func() {
					edited, _ := SetRaw(document, prefix+path, "7")
					assert.Less(t, len(edited), 200)
				}, "%s%s in %s", prefix, path, document)
			}
		}
	}
	for _, wraps := range []struct{ document, path, want string }{
		{`[]`, "9223372036854775808", `[7]`},
		{`[1]`, "18446744073709551615", `[1,7]`},
		{`[1,2]`, "18446744073709551616", `[7,2]`},
		{`{"a":[1]}`, "a.18446744073709551615.b", `{"a":[1,{"b":7}]}`},
		{`{"a":1}`, "a.9223372036854775808", `{"a":[7]}`},
	} {
		edited, err := SetRaw(wraps.document, wraps.path, "7")
		require.NoError(t, err)
		require.Equal(t, wraps.want, edited, "%s in %s: the index wraps to 64 bits as in sjson, so nothing is padded", wraps.path, wraps.document)
	}
	edited, err := SetRaw(`{"9007199254740993":0}`, "1767225600", "1")
	require.NoError(t, err)
	require.Equal(t, `{"9007199254740993":0,"1767225600":1}`, edited)
}
