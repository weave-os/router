package translate

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
)

// collect feeds all deltas then flushes, coalescing adjacent segments
// of the same kind. The splitter's streaming contract is that
// consecutive same-kind segments concatenate into the logical content;
// it deliberately does not buffer whole responses to merge them, so the
// test merges them to assert on the logical result.
func (s *thinkTagSplitter) collect(deltas ...string) []thinkSegment {
	var raw []thinkSegment
	for _, d := range deltas {
		raw = append(raw, s.Feed(d)...)
	}
	raw = append(raw, s.Flush()...)
	return coalesce(raw)
}

func coalesce(in []thinkSegment) []thinkSegment {
	var out []thinkSegment
	for _, seg := range in {
		if n := len(out); n > 0 && out[n-1].kind == seg.kind {
			out[n-1].text += seg.text
			continue
		}
		out = append(out, seg)
	}
	return out
}

func TestThinkTagClean(t *testing.T) {
	var s thinkTagSplitter
	segs := s.collect("<think>reasoning here</think>answer text")
	assert.Equal(t, []thinkSegment{
		{kind: segThinking, text: "reasoning here"},
		{kind: segText, text: "answer text"},
	}, segs)
}

func TestThinkTagSplitAcrossDeltas(t *testing.T) {
	var s thinkTagSplitter
	// Tag split: <think> + part of close tag
	segs := s.collect("<think>in", "ner</", "think>answer")
	assert.Equal(t, []thinkSegment{
		{kind: segThinking, text: "inner"},
		{kind: segText, text: "answer"},
	}, segs)
}

func TestThinkTagCloseSplit(t *testing.T) {
	var s thinkTagSplitter
	segs := s.collect("<think>body</", "think>after")
	assert.Equal(t, []thinkSegment{
		{kind: segThinking, text: "body"},
		{kind: segText, text: "after"},
	}, segs)
}

func TestThinkTagLeadingWhitespace(t *testing.T) {
	var s thinkTagSplitter
	segs := s.collect("  \n\r <think>hello</think>done")
	assert.Equal(t, []thinkSegment{
		{kind: segThinking, text: "hello"},
		{kind: segText, text: "done"},
	}, segs)
}

func TestThinkTagNoTag(t *testing.T) {
	var s thinkTagSplitter
	segs := s.collect("just plain text, no tags")
	assert.Equal(t, []thinkSegment{
		{kind: segText, text: "just plain text, no tags"},
	}, segs)
}

func TestThinkTagMidProseStaysText(t *testing.T) {
	var s thinkTagSplitter
	segs := s.collect("answer with <think>mid-prose</think> inside")
	// Opening tag doesn't start content → passthrough.
	assert.Equal(t, []thinkSegment{
		{kind: segText, text: "answer with <think>mid-prose</think> inside"},
	}, segs)
}

func TestThinkTagUnclosedFlushAsThinking(t *testing.T) {
	var s thinkTagSplitter
	segs := s.collect("<think>all my thoughts")
	segs = append(segs, s.Flush()...)
	assert.Equal(t, []thinkSegment{
		{kind: segThinking, text: "all my thoughts"},
	}, segs)
}

func TestThinkTagTextTrailingCloseTagSameDelta(t *testing.T) {
	var s thinkTagSplitter
	segs := s.collect("<think>x</think>trailing")
	assert.Equal(t, []thinkSegment{
		{kind: segThinking, text: "x"},
		{kind: segText, text: "trailing"},
	}, segs)
}

func TestThinkTagEmpty(t *testing.T) {
	var s thinkTagSplitter
	segs := s.collect("")
	assert.Empty(t, segs)
}

func TestThinkTagFlushEmpty(t *testing.T) {
	var s thinkTagSplitter
	s.Feed("plain text")
	segs := s.Flush()
	assert.Empty(t, segs)
}

func TestThinkTagOnlyWhitespacePrefix(t *testing.T) {
	var s thinkTagSplitter
	segs := s.collect("   ", "   ")
	assert.Empty(t, segs)
}

func TestThinkTagCharByChar(t *testing.T) {
	var s thinkTagSplitter
	// Feed one character at a time.
	input := "<think>a</think>b"
	var segs []thinkSegment
	for i := range input {
		segs = append(segs, s.Feed(string(input[i]))...)
	}
	segs = append(segs, s.Flush()...)
	assert.Equal(t, []thinkSegment{
		{kind: segThinking, text: "a"},
		{kind: segText, text: "b"},
	}, segs)
}

func TestThinkTagPartialOpenThenFull(t *testing.T) {
	var s thinkTagSplitter
	// First attempt fails, second feeds a complete leading think.
	segs := s.collect("<tool>x")
	// First <t doesn't match <tool; entire input is text.
	assert.Equal(t, []thinkSegment{
		{kind: segText, text: "<tool>x"},
	}, segs)
}

func TestThinkTagFlushInsideScanning(t *testing.T) {
	var s thinkTagSplitter
	// Only open partial tag prefix — flush should drop whitespace.
	segs := s.collect("  ")
	segs = append(segs, s.Flush()...)
	assert.Empty(t, segs)
}

func TestThinkTagFlushPendingPartialTag(t *testing.T) {
	var s thinkTagSplitter
	// "<th" is a pending partial open tag. Flush as text.
	segs := s.collect("<th")
	segs = append(segs, s.Flush()...)
	assert.Equal(t, []thinkSegment{
		{kind: segText, text: "<th"},
	}, segs)
}

func TestThinkTagPassthroughAfterMatch(t *testing.T) {
	var s thinkTagSplitter
	segs := s.collect("<think>a</think>b", "c", "d")
	// After close tag, subsequent feeds are verbatim text.
	assert.Equal(t, []thinkSegment{
		{kind: segThinking, text: "a"},
		{kind: segText, text: "bcd"},
	}, segs)
}

func TestThinkTagStreamsThinkingBeforeCloseTag(t *testing.T) {
	var s thinkTagSplitter
	s.Feed("<think>")
	segs := s.Feed("reasoning so far")
	assert.Equal(t, []thinkSegment{{kind: segThinking, text: "reasoning"}}, segs,
		"thinking streams as it arrives; only a close-tag-length tail is held back")
}

// assertValidUTF8 checks every raw segment, not the coalesced result:
// merging adjacent segments re-joins split runes and hides the bug.
func assertValidUTF8(t *testing.T, raw []thinkSegment, label string) {
	t.Helper()
	for _, seg := range raw {
		assert.Truef(t, utf8.ValidString(seg.text), "%s: segment must be valid UTF-8: %q", label, seg.text)
	}
}

func TestThinkTagUTF8EmDashAtCut(t *testing.T) {
	var s thinkTagSplitter
	raw := append(s.Feed(thinkOpenTag+"The fix is simple — check"), s.Feed(" it"+thinkCloseTag+"Done")...)
	raw = append(raw, s.Flush()...)
	assertValidUTF8(t, raw, "em dash")
	assert.Equal(t, []thinkSegment{
		{kind: segThinking, text: "The fix is simple — check it"},
		{kind: segText, text: "Done"},
	}, coalesce(raw))
}

func TestThinkTagUTF8ChineseAtCut(t *testing.T) {
	var s thinkTagSplitter
	raw := append(s.Feed(thinkOpenTag+"我想一想你好"), s.Feed("吗"+thinkCloseTag+"答案")...)
	raw = append(raw, s.Flush()...)
	assertValidUTF8(t, raw, "chinese")
	assert.Equal(t, []thinkSegment{
		{kind: segThinking, text: "我想一想你好吗"},
		{kind: segText, text: "答案"},
	}, coalesce(raw))
}

func TestThinkTagUTF8FourByteEmojiAtCut(t *testing.T) {
	var s thinkTagSplitter
	// "ab🙂cdef" is 10 bytes; the 7-byte tail cuts inside the 4-byte emoji.
	raw := append(s.Feed(thinkOpenTag+"ab🙂cdef"), s.Feed(thinkCloseTag+"after")...)
	raw = append(raw, s.Flush()...)
	assertValidUTF8(t, raw, "emoji")
	assert.Equal(t, []thinkSegment{
		{kind: segThinking, text: "ab🙂cdef"},
		{kind: segText, text: "after"},
	}, coalesce(raw))
}

// runeBounds returns every rune-boundary index of full, plus len(full).
func runeBounds(full string) []int {
	var bounds []int
	for i := range full {
		bounds = append(bounds, i)
	}
	return append(bounds, len(full))
}

func TestThinkTagUTF8EveryRuneBoundarySplit(t *testing.T) {
	const body = "plan — it’s café 我想 🙂 ok"
	full := thinkOpenTag + body + thinkCloseTag + "answer"
	want := []thinkSegment{
		{kind: segThinking, text: body},
		{kind: segText, text: "answer"},
	}

	for _, i := range runeBounds(full) {
		var s thinkTagSplitter
		raw := append(s.Feed(full[:i]), s.Feed(full[i:])...)
		raw = append(raw, s.Flush()...)
		assertValidUTF8(t, raw, fmt.Sprintf("split %d", i))
		assert.Equal(t, want, coalesce(raw), "split %d", i)
	}
}

func TestThinkTagUTF8ThreeChunkSplit(t *testing.T) {
	const body = "plan — it’s café 我想 🙂 ok"
	full := thinkOpenTag + body + thinkCloseTag + "answer"
	want := []thinkSegment{
		{kind: segThinking, text: body},
		{kind: segText, text: "answer"},
	}

	bounds := runeBounds(full)
	// Middle chunk is 1-3 runes long; the outer chunks land anywhere.
	for a := 0; a < len(bounds); a++ {
		for n := 1; n <= 3 && a+n < len(bounds); n++ {
			i, j := bounds[a], bounds[a+n]
			var s thinkTagSplitter
			raw := append(s.Feed(full[:i]), s.Feed(full[i:j])...)
			raw = append(raw, s.Feed(full[j:])...)
			raw = append(raw, s.Flush()...)
			assertValidUTF8(t, raw, fmt.Sprintf("split %d/%d", i, j))
			assert.Equal(t, want, coalesce(raw), "split %d/%d", i, j)
		}
	}
}

func TestThinkTagUTF8CloseTagAfterMultiByteRune(t *testing.T) {
	// Close tag directly after a multibyte rune, itself split across feeds.
	var s thinkTagSplitter
	raw := append(s.Feed(thinkOpenTag+"—"+thinkCloseTag[:4]), s.Feed(thinkCloseTag[4:]+"answer")...)
	raw = append(raw, s.Flush()...)
	assertValidUTF8(t, raw, "close tag after multibyte rune")
	assert.Equal(t, []thinkSegment{
		{kind: segThinking, text: "—"},
		{kind: segText, text: "answer"},
	}, coalesce(raw))
}

func TestThinkTagUTF8InvalidContinuationRunBoundedTail(t *testing.T) {
	var s thinkTagSplitter
	assert.Empty(t, s.Feed(thinkOpenTag))

	const chunks = 50
	const chunk = 100
	total := 0
	for i := 0; i < chunks; i++ {
		for _, seg := range s.Feed(strings.Repeat("\x80", chunk)) {
			if seg.kind == segThinking {
				total += len(seg.text)
			}
		}
		assert.LessOrEqual(t, s.tail.Len(), len(thinkCloseTag)-1+utf8.UTFMax-1,
			"tail must stay bounded after chunk %d", i)
	}
	assert.GreaterOrEqual(t, total, 4900, "invalid continuation bytes must still stream out as thinking")
}

func TestThinkTagUTF8ShortInvalidRunEmitsEveryByte(t *testing.T) {
	for n := 1; n <= 12; n++ {
		var s thinkTagSplitter
		raw := append(s.Feed(thinkOpenTag+strings.Repeat("\x80", n)), s.Flush()...)
		total := 0
		for _, seg := range raw {
			total += len(seg.text)
		}
		assert.Equal(t, n, total, "n=%d", n)
	}
}
