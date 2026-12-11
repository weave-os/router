package translate

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestApplyOverridesDeletesLeadingKeysByteExact(t *testing.T) {
	cases := []struct {
		name string
		body string
		ov   EmitOverrides
		want string
	}{
		{
			"delete indices 0 and 1",
			`{"thinking":{"type":"enabled"},"effort":"high","model":"m","messages":[]}`,
			EmitOverrides{DeleteKeys: []string{"thinking", "effort"}},
			`{"model":"m","messages":[]}`,
		},
		{
			"delete all originals, no appends",
			`{"thinking":{},"effort":"high","output_config":{},"reasoning_effort":"low"}`,
			EmitOverrides{DeleteKeys: []string{"thinking", "effort", "output_config", "reasoning_effort"}},
			`{}`,
		},
		{
			"delete all originals, append two",
			`{"thinking":{},"effort":"high","output_config":{},"reasoning_effort":"low"}`,
			EmitOverrides{Model: "claude-opus-4-5", SetMaxCompletionTokens: int64Ptr(4096), DeleteKeys: []string{"thinking", "effort", "output_config", "reasoning_effort"}},
			`{"model":"claude-opus-4-5","max_completion_tokens":4096}`,
		},
		{
			"delete 0 and 1 with leading whitespace",
			"{ \"thinking\" : {} , \"effort\" : \"high\" , \"model\" : \"m\" , \"messages\" : [] }",
			EmitOverrides{DeleteKeys: []string{"thinking", "effort"}},
			"{ \"model\" : \"m\" , \"messages\" : [] }",
		},
		{
			"delete first then a later non-adjacent key",
			`{"thinking":{},"model":"m","messages":[],"effort":"high"}`,
			EmitOverrides{DeleteKeys: []string{"thinking", "effort"}},
			`{"model":"m","messages":[]}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := applyOverrides([]byte(tc.body), tc.ov)
			require.NoError(t, err)
			assert.Equal(t, tc.want, string(got))
			assert.True(t, json.Valid(got), "output must be valid JSON: %s", got)
		})
	}
}

func TestApplyOverridesLeadingDeletionStaysValidJSON(t *testing.T) {
	body := []byte(`{"thinking":{"type":"enabled"},"effort":"high","model":"m","messages":[]}`)
	got, err := applyOverrides(body, EmitOverrides{DeleteKeys: []string{"thinking", "effort"}})
	require.NoError(t, err)
	assert.NotContains(t, string(got), "{,")
	var decoded map[string]any
	require.NoError(t, json.Unmarshal(got, &decoded))
	assert.Equal(t, "m", decoded["model"])
}

func TestApplyOverridesDeleteKeysRemoveRewrittenMessagesAndTools(t *testing.T) {
	body := []byte(`{"model":"m","tools":[{"name":"Read","input_schema":{"type":"object"}}],"messages":[{"role":"assistant","content":[{"type":"thinking","thinking":"t","signature":""},{"type":"tool_use","id":"call_a__thought__AA","name":"Read","input":{}}]}]}`)
	got, err := applyOverrides(body, EmitOverrides{
		SanitizeAnthropicToolSchemas: true,
		StripUnsignedThinkingBlocks:  true,
		DeleteKeys:                   []string{"tools", "messages"},
	})
	require.NoError(t, err)
	assert.NotContains(t, string(got), "tools", "a deleted tools key must not be re-inserted by the schema sanitizer")
	assert.NotContains(t, string(got), "messages", "a deleted messages key must not be re-inserted by the rewrite pass")
	assert.True(t, json.Valid(got))

	var decoded map[string]any
	require.NoError(t, json.Unmarshal(got, &decoded))
	_, hasTools := decoded["tools"]
	_, hasMessages := decoded["messages"]
	assert.False(t, hasTools)
	assert.False(t, hasMessages)
}
