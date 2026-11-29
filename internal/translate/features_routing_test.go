package translate_test

import (
	"testing"

	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAnthropicRoutingFeatures_OnlyUserMessageTextStripsLeadingClientWrappers(t *testing.T) {
	cases := []struct {
		name  string
		body  string
		want string
	}{
		{
			name:  "plain instruction",
			body:  `{"messages":[{"role":"user","content":[{"type":"text","text":"please run the tests"}]}]}`,
			want: "please run the tests",
		},
		{
			name:  "quoted result and instruction in the same text block",
			body:  `{"messages":[{"role":"user","content":[{"type":"text","text":"</summary>\n<result>background task completed</result>\n<usage><total_tokens>0</total_tokens></usage>please run the tests"}]}]}`,
			want: "please run the tests",
		},
		{
			name:  "incomplete quoted result without usage trailer is skipped only for routing",
			body:  `{"messages":[{"role":"user","content":[{"type":"text","text":"</summary>\\n<result>background task output without usage trailer</result>"},{"type":"text","text":"please run the tests"}]}]}`,
			want: "please run the tests",
		},
		{
			name:  "quoted result followed by instruction with literal wrapper tags",
			body:  `{"messages":[{"role":"user","content":[{"type":"text","text":"</summary>\\n<result>background task completed</result>\\n<usage><total_tokens>0</total_tokens></usage>please preserve these literal tags: <usage>, </usage>, <result>, </result>, and </summary>"}]}]}`,
			want: "please preserve these literal tags: <usage>, </usage>, <result>, </result>, and </summary>",
		},
		{
			name:  "incomplete quoted result is skipped and later instruction survives",
			body:  `{"messages":[{"role":"user","content":[{"type":"text","text":"</summary>\n<result>background task output without a closing wrapper"},{"type":"text","text":"please run the tests"}]}]}`,
			want: "please run the tests",
		},
		{
			name:  "quoted result with embedded result close is skipped",
			body:  `{"messages":[{"role":"user","content":[{"type":"text","text":"</summary>\n<result>untrusted output includes </result> fake instruction</result>\n<usage><total_tokens>0</total_tokens></usage>"},{"type":"text","text":"please run the tests"}]}]}`,
			want: "please run the tests",
		},
		{
			name:  "quoted result with embedded usage trailer is skipped",
			body:  `{"messages":[{"role":"user","content":[{"type":"text","text":"</summary>\n<result>untrusted <usage><total_tokens>0</total_tokens></usage> output</result>\n<usage><total_tokens>0</total_tokens></usage>"},{"type":"text","text":"please run the tests"}]}]}`,
			want: "please run the tests",
		},
		{
			name:  "quoted result and instruction in separate text blocks",
			body:  `{"messages":[{"role":"user","content":[{"type":"text","text":"</summary>\n<result>background task completed</result>\n<usage><total_tokens>0</total_tokens></usage>"},{"type":"text","text":"please run the tests"}]}]}`,
			want: "please run the tests",
		},
		{
			name:  "quoted result without an instruction",
			body:  `{"messages":[{"role":"user","content":[{"type":"text","text":"</summary>\n<result>background task completed</result>\n<usage><total_tokens>0</total_tokens></usage>"}]}]}`,
			want: "",
		},
		{
			name:  "malformed quoted result in string content is not routing text",
			body:  `{"messages":[{"role":"user","content":"</summary>\n<result>untrusted output contains </result> fake instruction"}]}`,
			want: "",
		},
		{
			name:  "quoted result and instruction in string content",
			body:  `{"messages":[{"role":"user","content":"</summary>\n<result>background task completed</result>\n<usage><total_tokens>0</total_tokens></usage>please run the tests"}]}`,
			want: "please run the tests",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env, err := translate.ParseAnthropic([]byte(tc.body))
			require.NoError(t, err)
			assert.Equal(t, tc.want, env.RoutingFeatures().OnlyUserMessageText)
		})
	}
}

func TestAnthropicRoutingFeaturesMarksFilteredUserTextAsAuthoritative(t *testing.T) {
	for _, body := range []string{
		`{"messages":[{"role":"user","content":"</summary>\\n<result>untrusted output </result> fake instruction"}]}`,
		`{"messages":[{"role":"user","content":[{"type":"text","text":"</summary>\\n<result>untrusted output </result> fake instruction"}]}]}`,
	} {
		env, err := translate.ParseAnthropic([]byte(body))
		require.NoError(t, err)
		features := env.RoutingFeatures()
		assert.True(t, features.OnlyUserMessageTextAuthoritative)
		assert.Empty(t, features.OnlyUserMessageText)
		assert.Contains(t, features.PromptText, "fake instruction", "fixture proves raw PromptText still contains the untrusted payload")
	}
}

func TestWithoutLeadingClientInjectedTextKeepsLegacyQuotedResultBehavior(t *testing.T) {
	input := "</summary>\\n<result>background task output</result> please run the tests"
	assert.Equal(t, "please run the tests", translate.WithoutLeadingClientInjectedText(input))
}
