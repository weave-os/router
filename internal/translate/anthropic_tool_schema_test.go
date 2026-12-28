package translate_test

import (
	"net/http"
	"testing"

	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// Anthropic Messages requires input_schema on every custom tool, and types
// description as a string. Chat Completions allows a function tool with no
// parameters (a function with no arguments), with "parameters": null, or with
// "description": null. These must not be copied through raw.

func TestCrossFormat_OpenAIToAnthropic_ToolNullFieldsBecomeValidInputSchema(t *testing.T) {
	const emptySchema = `{"type":"object","properties":{}}`
	for _, tc := range []struct {
		name string
		tool string
		want string
	}{
		{
			name: "function with no parameters key",
			tool: `{"type":"function","function":{"name":"ping","description":"no args"}}`,
			want: `{"name":"ping","description":"no args","input_schema":` + emptySchema + `}`,
		},
		{
			name: "function with null parameters",
			tool: `{"type":"function","function":{"name":"ping","description":"no args","parameters":null}}`,
			want: `{"name":"ping","description":"no args","input_schema":` + emptySchema + `}`,
		},
		{
			name: "function with null description",
			tool: `{"type":"function","function":{"name":"ping","description":null,"parameters":{"type":"object","properties":{"q":{"type":"string"}}}}}`,
			want: `{"name":"ping","input_schema":{"type":"object","properties":{"q":{"type":"string"}}}}`,
		},
		{
			name: "function with non-string description",
			tool: `{"type":"function","function":{"name":"ping","description":42,"parameters":{"type":"object","properties":{"q":{"type":"string"}}}}}`,
			want: `{"name":"ping","input_schema":{"type":"object","properties":{"q":{"type":"string"}}}}`,
		},
		{
			name: "valid function is unchanged",
			tool: `{"type":"function","function":{"name":"search","description":"Search the web","parameters":{"type":"object","properties":{"q":{"type":"string"}},"required":["q"]}}}`,
			want: `{"name":"search","description":"Search the web","input_schema":{"type":"object","properties":{"q":{"type":"string"}},"required":["q"]}}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte(`{"model":"gpt-4","messages":[{"role":"user","content":"hi"}],"max_tokens":512,"tools":[` + tc.tool + `]}`)
			env, err := translate.ParseOpenAI(body)
			require.NoError(t, err)

			prep, err := env.PrepareAnthropic(http.Header{}, translate.EmitOptions{TargetModel: "claude-sonnet-4-20250514"})
			require.NoError(t, err)

			assert.JSONEq(t, tc.want, gjson.GetBytes(prep.Body, "tools.0").Raw)
		})
	}
}

// A malformed tool must not disturb the tools around it.
func TestCrossFormat_OpenAIToAnthropic_OnlyMalformedToolIsRepaired(t *testing.T) {
	body := []byte(`{"model":"gpt-4","messages":[{"role":"user","content":"hi"}],"max_tokens":512,"tools":[
		{"type":"function","function":{"name":"before","description":"fine","parameters":{"type":"object","properties":{"q":{"type":"string"}}}}},
		{"type":"function","function":{"name":"ping","description":"no args"}},
		{"type":"function","function":{"name":"after","description":"fine","parameters":{"type":"object","properties":{"n":{"type":"integer"}}}}}
	]}`)
	env, err := translate.ParseOpenAI(body)
	require.NoError(t, err)

	prep, err := env.PrepareAnthropic(http.Header{}, translate.EmitOptions{TargetModel: "claude-sonnet-4-20250514"})
	require.NoError(t, err)

	tools := gjson.GetBytes(prep.Body, "tools")
	require.Equal(t, int64(3), tools.Get("#").Int())
	assert.JSONEq(t, `{"name":"before","description":"fine","input_schema":{"type":"object","properties":{"q":{"type":"string"}}}}`, tools.Get("0").Raw)
	assert.JSONEq(t, `{"name":"ping","description":"no args","input_schema":{"type":"object","properties":{}}}`, tools.Get("1").Raw)
	assert.JSONEq(t, `{"name":"after","description":"fine","input_schema":{"type":"object","properties":{"n":{"type":"integer"}}}}`, tools.Get("2").Raw)
}
