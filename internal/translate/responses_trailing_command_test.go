package translate_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"

	"weave-os/router/internal/translate"
)

func TestStripTrailingCommandFromResponsesInput(t *testing.T) {
	cases := map[string]struct {
		body, path, want string
	}{
		"string input keeps the prompt": {
			body: `{"input":"/force-model gpt-5\nsummarise the diff"}`,
			path: "input", want: "summarise the diff",
		},
		"latest user message only": {
			body: `{"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"/force-model gpt-4o\nolder"}]},{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]},{"type":"message","role":"user","content":[{"type":"input_text","text":"/force-model gpt-5\nsummarise the diff"}]}]}`,
			path: "input.2.content.0.text", want: "summarise the diff",
		},
		"bare command is left for the acknowledgement": {
			body: `{"input":"/force-model gpt-5"}`,
			path: "input", want: "/force-model gpt-5",
		},
		"no command is untouched": {
			body: `{"input":"summarise the diff"}`,
			path: "input", want: "summarise the diff",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			out, err := translate.StripTrailingCommandFromResponsesInput([]byte(tc.body))
			require.NoError(t, err)
			assert.Equal(t, tc.want, gjson.GetBytes(out, tc.path).String())
		})
	}
	out, err := translate.StripTrailingCommandFromResponsesInput([]byte(cases["latest user message only"].body))
	require.NoError(t, err)
	assert.Equal(t, "/force-model gpt-4o\nolder", gjson.GetBytes(out, "input.0.content.0.text").String(), "history is left to the historical stripper")
}
