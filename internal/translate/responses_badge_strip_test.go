package translate

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestAppendJSONStringNoHTMLEscape_MatchesStdlib(t *testing.T) {
	var allControls strings.Builder
	for b := byte(0); b < 0x20; b++ {
		allControls.WriteByte(b)
	}
	cases := []string{
		"",
		"answer",
		`quotes " and \ backslashes`,
		"html <tag> & 'single' >= <= &&",
		allControls.String(),
		"line\u2028sep and para\u2029sep",
		"\u2063\u2060✦ **Weave Router** → model-a ← model-b ↳ switched: ok",
		"emoji 🚀 and CJK 日本語",
		"invalid utf8: \xff\xfe\xc3\x28\xe2\x28\xa1",
		"del\x7fchar",
	}
	for _, tc := range cases {
		want, err := encodeJSONStringNoHTMLEscape(tc)
		require.NoError(t, err)
		got := appendJSONStringNoHTMLEscape(nil, tc)
		assert.True(t, json.Valid(got), "invalid JSON for input=%q: %s", tc, got)
		assert.NotContains(t, string(got), `\u003c`, "must not HTML-escape '<'")
		assert.NotContains(t, string(got), `\u003e`, "must not HTML-escape '>'")
		assert.NotContains(t, string(got), `\u0026`, "must not HTML-escape '&'")
		var wantDecoded, gotDecoded string
		require.NoError(t, json.Unmarshal(want, &wantDecoded))
		require.NoError(t, json.Unmarshal(got, &gotDecoded))
		assert.Equal(t, wantDecoded, gotDecoded, "input=%q", tc)
	}
}

func TestStripFeedbackFooter_MatchesRegex(t *testing.T) {
	cases := []string{
		"",
		"plain answer",
		"answer\n\n_Weave Router feedback:_ `$rf +` good · `$rf -` poor",
		"answer\n_Weave Router feedback:_ single newline",
		"answer_Weave Router feedback:_ inline",
		"_Weave Router feedback:_ only footer",
		"first\n\n_Weave Router feedback:_ one\nsecond",
		"first\n\n_Weave Router feedback:_ one\n\n_Weave Router feedback:_ two",
		"\n_Weave Router feedback:_ a\n_Weave Router feedback:_ b\ntail",
		"a\n\n_Weave Router feedback:_ 1\nmid\n_Weave Router feedback:_ 2\nend",
		"mentions _Weave Router feedback:_without space",
	}
	for _, tc := range cases {
		want := feedbackFooterPattern.ReplaceAllString(tc, "")
		got := stripFeedbackFooter(tc)
		assert.Equal(t, want, got, "input=%q", tc)
	}
}

func TestStripFeedbackFooterFromResponsesInput_EscapedUnicodeMarker(t *testing.T) {
	body := []byte(`{"input":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"answer\n\n\u005fWeave Router feedback:_ good"}]}]}`)
	out, err := StripFeedbackFooterFromResponsesInput(body)
	require.NoError(t, err)
	assert.True(t, json.Valid(out))
	assert.Equal(t, "answer", gjson.GetBytes(out, "input.0.content.0.text").Str)
}

func TestStripFeedbackFooterFromResponsesInput_StringContentAndMixedItems(t *testing.T) {
	const footerJSON = `\n\n_Weave Router feedback:_ good`
	body := []byte(`{"model":"gpt-5.6-sol","input":[` +
		`{"type":"message","role":"user","content":"u` + footerJSON + `"},` +
		`{"type":"function_call","call_id":"call_1","name":"run","arguments":"{}"},` +
		`{"type":"message","role":"assistant","content":"a <tag> & \"q\"` + footerJSON + `"},` +
		`{"type":"message","role":"assistant","content":"clean"},` +
		`{"type":"message","role":"assistant","content":[{"type":"output_text","text":"p1` + footerJSON + `"},{"type":"output_text","text":"p2"}]}]}`)
	origCopy := append([]byte(nil), body...)

	out, err := StripFeedbackFooterFromResponsesInput(body)
	require.NoError(t, err)
	assert.Equal(t, origCopy, body, "caller body must not be mutated")
	assert.True(t, json.Valid(out))
	assert.Equal(t, "u\n\n_Weave Router feedback:_ good", gjson.GetBytes(out, "input.0.content").Str)
	assert.Equal(t, "call_1", gjson.GetBytes(out, "input.1.call_id").Str)
	assert.Equal(t, `a <tag> & "q"`, gjson.GetBytes(out, "input.2.content").Str)
	assert.Equal(t, "clean", gjson.GetBytes(out, "input.3.content").Str)
	assert.Equal(t, "p1", gjson.GetBytes(out, "input.4.content.0.text").Str)
	assert.Equal(t, "p2", gjson.GetBytes(out, "input.4.content.1.text").Str)
	assert.NotContains(t, string(out), `\u003c`)
}

func TestStripRoutingBadgeFromResponsesInput_RescueDetailAndMissingTextField(t *testing.T) {
	badgeWithRescue := routerNoticeSentinel + "**Weave Router** — model-a ← model-b\\n\\n" + RescueDetailPrefix + "fallback ok\\n\\n"
	stackedBadges := routerNoticeSentinel + "**Weave Router** — m1\\n\\n" + routerNoticeSentinel + "**Weave Router** — m2\\n\\n"
	body := []byte(`{"input":[` +
		`{"type":"message","role":"assistant","content":[{"type":"output_text"}]},` +
		`{"type":"message","role":"assistant","content":[{"type":"output_text","text":"` + badgeWithRescue + `kept <tag>"}]},` +
		`{"type":"message","role":"assistant","content":"` + stackedBadges + `stacked"},` +
		`{"type":"message","role":"assistant","content":[{"type":"output_text"},{"type":"output_text","text":"second"}]}]}`)
	origCopy := append([]byte(nil), body...)

	out, err := StripRoutingBadgeFromResponsesInput(body)
	require.NoError(t, err)
	assert.Equal(t, origCopy, body, "caller body must not be mutated")
	assert.True(t, json.Valid(out))

	items := gjson.GetBytes(out, "input").Array()
	require.Len(t, items, 3)
	assert.Equal(t, "kept <tag>", items[0].Get("content.0.text").Str)
	assert.Equal(t, "stacked", items[1].Get("content").Str)
	assert.Equal(t, "second", items[2].Get("content.1.text").Str)
	assert.NotContains(t, string(out), `\u003c`)
}

func TestStripFeedbackFooterFromResponsesInput_CleanPreservesExactBytes(t *testing.T) {
	body := []byte("{ \"input\" : [ {\"type\":\"message\",\"role\":\"assistant\",\"content\":\"plain\"} ] }\n")
	out, err := StripFeedbackFooterFromResponsesInput(body)
	require.NoError(t, err)
	assert.True(t, bytes.Equal(body, out))
}
