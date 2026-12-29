package translate

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestAppendMessageJSONStringNoHTMLEscape_MatchesStdlib(t *testing.T) {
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
		"del\x7fchar",
	}
	for _, tc := range cases {
		want, err := encodeJSONStringNoHTMLEscape(tc)
		require.NoError(t, err)
		got := appendMessageJSONStringNoHTMLEscape(nil, tc)
		assert.Equal(t, string(want), string(got), "input=%q", tc)
	}

	gotInvalid := appendMessageJSONStringNoHTMLEscape(nil, "invalid utf8: \xff\xfe\xc3\x28\xe2\x28\xa1")
	assert.Equal(t, `"invalid utf8: \ufffd\ufffd\ufffd(\ufffd(\ufffd"`, string(gotInvalid))
}

func TestStripRoutingMarkerText_MatchesRegex(t *testing.T) {
	cases := []string{
		"",
		"plain response",
		routerNoticeSentinel + "**Weave Router** — model-a\n\nanswer",
		routerNoticeSentinel + "**Weave Router** — model-a\n\n" + RescueDetailPrefix + "fallback\n\nanswer",
		routerNoticeSentinel + "**Weave Router** — no double newline",
		legacyRoutingMarkerPrefix + "claude-sonnet-5 · best pick\n\nanswer",
		legacyRoutingMarkerPrefix + "claude-sonnet-5 · trimmed single line",
		routerNoticeSentinel + legacyRoutingMarkerPrefix + "claude-sonnet-5 · trimmed",
		"prefix " + legacyRoutingMarkerPrefix + "m1\n\nmiddle " + routerNoticeSentinel + "m2\n\nsuffix",
		legacyRoutingMarkerPrefix + "m1\n\n" + RescueDetailPrefix + "rescued\n\nbody",
	}
	for _, tc := range cases {
		want := routingMarkerPattern.ReplaceAllString(tc, "")
		got, changed := stripRoutingMarkerText(tc)
		assert.Equal(t, want, got, "input=%q", tc)
		assert.Equal(t, want != tc, changed, "changed mismatch for input=%q", tc)
	}
}

func TestStripFeedbackFooterText_MatchesRegex(t *testing.T) {
	cases := []string{
		"",
		"plain answer",
		"answer\n\n_Weave Router feedback:_ `/rf +` good · `/rf -` poor",
		"answer\n_Weave Router feedback:_ single newline",
		"answer_Weave Router feedback:_ inline",
		"_Weave Router feedback:_ only footer",
		"first\n\n_Weave Router feedback:_ one\nsecond",
		"first\n\n_Weave Router feedback:_ one\n\n_Weave Router feedback:_ two",
		"\n_Weave Router feedback:_ a\n_Weave Router feedback:_ b\ntail",
		"mentions _Weave Router feedback:_without space",
	}
	for _, tc := range cases {
		want := feedbackFooterPattern.ReplaceAllString(tc, "")
		got, changed := stripFeedbackFooterText(tc)
		assert.Equal(t, want, got, "input=%q", tc)
		assert.Equal(t, want != tc, changed, "changed mismatch for input=%q", tc)
	}
}

func TestStripMessagesAndGemini_EscapedUnicodeAndNonMutation(t *testing.T) {
	msgBody := []byte(`{"messages":[{"role":"assistant","content":[{"type":"text","text":"kept <tag>\n\n\u005fWeave Router feedback:_ good"},{"type":"tool_use","id":"t1"}]}]}`)
	msgOrig := append([]byte(nil), msgBody...)
	out, err := StripFeedbackFooterFromMessages(msgBody)
	require.NoError(t, err)
	assert.Equal(t, msgOrig, msgBody, "caller messages body must not be mutated")
	assert.True(t, json.Valid(out))
	assert.Equal(t, "kept <tag>", gjson.GetBytes(out, "messages.0.content.0.text").Str)
	assert.Equal(t, "tool_use", gjson.GetBytes(out, "messages.0.content.1.type").Str)
	assert.NotContains(t, string(out), `\u003c`)

	gemBody := []byte(`{"contents":[{"role":"model","parts":[{"text":"\u2063\u2060\u2063\u2060**Weave Router** — m1\n\n"},{"text":"answer <x>"},{"functionCall":{"name":"read"}}]}]}`)
	gemOrig := append([]byte(nil), gemBody...)
	gemOut, err := StripRoutingMarkerFromGeminiContents(gemBody)
	require.NoError(t, err)
	assert.Equal(t, gemOrig, gemBody, "caller gemini body must not be mutated")
	assert.True(t, json.Valid(gemOut))
	parts := gjson.GetBytes(gemOut, "contents.0.parts").Array()
	require.Len(t, parts, 2)
	assert.Equal(t, "answer <x>", parts[0].Get("text").Str)
	assert.Equal(t, "read", parts[1].Get("functionCall.name").Str)
}
