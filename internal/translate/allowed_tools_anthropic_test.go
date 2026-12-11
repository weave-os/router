package translate_test

import (
	"net/http"
	"testing"

	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestCrossFormat_OpenAIToAnthropic_AllowedToolsRestrictsDeclaredTools(t *testing.T) {
	cases := []struct {
		name       string
		toolChoice string
		wantChoice string
	}{
		{"auto", `{"type":"allowed_tools","mode":"auto","tools":[{"type":"function","function":{"name":"Bash"}}]}`, "auto"},
		{"required", `{"type":"allowed_tools","mode":"required","tools":[{"type":"function","function":{"name":"Bash"}}]}`, "any"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte(`{
				"model": "gpt-4",
				"messages": [{"role": "user", "content": "hi"}],
				"tools": [
					{"type": "function", "function": {"name": "Bash", "parameters": {"type": "object"}}},
					{"type": "function", "function": {"name": "Read", "parameters": {"type": "object"}}}
				],
				"tool_choice": ` + tc.toolChoice + `
			}`)
			env, err := translate.ParseOpenAI(body)
			require.NoError(t, err)
			prep, err := env.PrepareAnthropic(http.Header{}, translate.EmitOptions{
				TargetModel: "claude-sonnet-4-20250514",
			})
			require.NoError(t, err)
			tools := gjson.GetBytes(prep.Body, "tools")
			require.Equal(t, int64(1), tools.Get("#").Int(), "only the allowed tool stays declared: %s", prep.Body)
			assert.Equal(t, "Bash", tools.Get("0.name").String())
			assert.Equal(t, tc.wantChoice, gjson.GetBytes(prep.Body, "tool_choice.type").String())
		})
	}
}

func TestCrossFormat_OpenAIToAnthropic_AllowedToolsNoMatchOmitsTools(t *testing.T) {
	body := []byte(`{
		"model": "gpt-4",
		"messages": [{"role": "user", "content": "hi"}],
		"tools": [
			{"type": "function", "function": {"name": "Bash", "parameters": {"type": "object"}}}
		],
		"tool_choice": {"type":"allowed_tools","mode":"required","tools":[{"type":"function","function":{"name":"Missing"}}]}
	}`)
	env, err := translate.ParseOpenAI(body)
	require.NoError(t, err)
	prep, err := env.PrepareAnthropic(http.Header{}, translate.EmitOptions{
		TargetModel: "claude-sonnet-4-20250514",
	})
	require.NoError(t, err)
	assert.False(t, gjson.GetBytes(prep.Body, "tools").Exists(), "no tools key when nothing matches: %s", prep.Body)
	assert.False(t, gjson.GetBytes(prep.Body, "tool_choice").Exists(), "no tool_choice when nothing matches: %s", prep.Body)
}
