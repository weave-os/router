package translate

import (
	"unicode/utf8"

	"weave-os/router/internal/usage"

	"github.com/tidwall/gjson"
)

// visibleTextBudget returns how many bytes of text the client may receive when
// its max_tokens caps a buffered answer, or -1 when no cap applies. Reasoning
// models run with a larger upstream output floor than the client asked for, and
// nothing else trims the visible text back, so the cap is enforced here.
func visibleTextBudget(facts usage.Facts, textBytes, clientMaxTokens int) int {
	if clientMaxTokens <= 0 || textBytes == 0 {
		return -1
	}
	visible := visibleOutputTokens(facts, textBytes)
	if visible <= clientMaxTokens {
		return -1
	}
	// Scale the byte count by the share of visible tokens the client may have.
	// Byte-to-token ratios differ by language, so the cut is approximate.
	budget := textBytes * clientMaxTokens / visible
	return max(budget, utf8.UTFMax) // always keep at least one character
}

// visibleOutputTokens counts output tokens that are visible text rather than
// reasoning. It falls back to a size estimate when upstream does not report
// the split.
func visibleOutputTokens(facts usage.Facts, textBytes int) int {
	if !facts.Output.Reported {
		return textBytes / contentBytesPerToken
	}
	if facts.OutputBasis == usage.OutputExcludesReasoning {
		return facts.Output.Value
	}
	if !facts.Reasoning.Reported {
		return textBytes / contentBytesPerToken
	}
	visible := facts.Output.Value - facts.Reasoning.Value
	if visible < 0 {
		return textBytes / contentBytesPerToken
	}
	return visible
}

// outputTextBytes returns the total size of the output_text parts in a
// Responses output array.
func outputTextBytes(output gjson.Result) int {
	n := 0
	output.ForEach(func(_, item gjson.Result) bool {
		if item.Get("type").String() != "message" {
			return true
		}
		item.Get("content").ForEach(func(_, part gjson.Result) bool {
			if part.Get("type").String() == "output_text" {
				n += len(part.Get("text").String())
			}
			return true
		})
		return true
	})
	return n
}

// truncateUTF8 returns the longest prefix of s that is at most n bytes and
// ends on a character boundary.
func truncateUTF8(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
