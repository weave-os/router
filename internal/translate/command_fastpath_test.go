package translate

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestStripRouterReasoningFromResponsesInput_FastPathAndSinglePass(t *testing.T) {
	clean := []byte(`{"input":[{"type":"message","role":"user","content":"hi"},{"type":"reasoning","id":"rs_native_1","encrypted_content":"abc"}]}`)
	out, err := StripRouterReasoningFromResponsesInput(clean)
	require.NoError(t, err)
	assert.Same(t, &clean[0], &out[0])

	dirty := []byte(`{"input":[` +
		`{"type":"message","role":"user","content":"hi"},` +
		`{"type":"reasoning","id":"rs_router_1","summary":[{"type":"summary_text","text":"t1"}],"content":[]},` +
		`{"type":"reasoning","id":"\u0072s_router_2","summary":[],"content":[]},` +
		`{"type":"reasoning","id":"rs_gsig_1","summary":[],"encrypted_content":"` + geminiSignatureCarrierContent("call_1", "sig") + `"},` +
		`{"type":"message","role":"assistant","content":"ok"}]}`)
	orig := append([]byte(nil), dirty...)
	stripped, err := StripRouterReasoningFromResponsesInput(dirty)
	require.NoError(t, err)
	assert.Equal(t, orig, dirty)
	assert.True(t, json.Valid(stripped))
	items := gjson.GetBytes(stripped, "input").Array()
	require.Len(t, items, 2)
	assert.Equal(t, "user", items[0].Get("role").Str)
	assert.Equal(t, "assistant", items[1].Get("role").Str)
}

func TestStripRouterCommandsFromResponsesInput_EscapedAndNonMutation(t *testing.T) {
	clean := []byte(`{"input":[{"type":"function_call_output","call_id":"call_1","output":"ok"}]}`)
	out, err := StripRouterCommandsFromResponsesInput(clean)
	require.NoError(t, err)
	assert.Same(t, &clean[0], &out[0])

	escaped := []byte(`{"input":[` +
		`{"type":"function_call_output","call_id":"call_1","output":"\/force-model gpt-5"},` +
		`{"type":"custom_tool_call_output","call_id":"call_2","output":[{"type":"input_text","text":"\u002frouter-feedback too slow"}]}]}`)
	orig := append([]byte(nil), escaped...)
	stripped, err := StripRouterCommandsFromResponsesInput(escaped)
	require.NoError(t, err)
	assert.Equal(t, orig, escaped)
	assert.True(t, json.Valid(stripped))
	assert.JSONEq(t, `{"input":[
		{"type":"function_call_output","call_id":"call_1","output":""},
		{"type":"custom_tool_call_output","call_id":"call_2","output":[{"type":"input_text","text":""}]}
	]}`, string(stripped))
}

func TestStripCommandOutcomes_EscapedKeyAndCleanFastPath(t *testing.T) {
	clean := []byte(`{"input":[{"type":"message","role":"assistant","content":"plain"}]}`)
	out, err := StripCommandOutcomesFromResponsesInput(clean)
	require.NoError(t, err)
	assert.Same(t, &clean[0], &out[0])

	escaped := []byte(`{"input":[{"type":"message","role":"assistant","model":"weave-router","\u0072outer_command":{"id":"1"},"content":"done"}]}`)
	stripped, err := StripCommandOutcomesFromResponsesInput(escaped)
	require.NoError(t, err)
	assert.True(t, json.Valid(stripped))
	assert.Empty(t, gjson.GetBytes(stripped, "input").Array())
}

func TestStripHistoricalCommandsFromResponsesInput_EscapedSlashAndCleanFastPath(t *testing.T) {
	clean := []byte(`{"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"inspect src/main.go"}]},{"type":"message","role":"assistant","content":[{"type":"output_text","text":"done"}]}]}`)
	out, err := StripHistoricalCommandsFromResponsesInput(clean)
	require.NoError(t, err)
	assert.Same(t, &clean[0], &out[0])

	escaped := []byte(`{"input":[` +
		`{"type":"message","role":"user","content":[{"type":"input_text","text":"\/force-model gpt-5"}]},` +
		`{"type":"message","role":"user","content":[{"type":"input_text","text":"follow-up"}]}]}`)
	stripped, err := StripHistoricalCommandsFromResponsesInput(escaped)
	require.NoError(t, err)
	assert.True(t, json.Valid(stripped))
	items := gjson.GetBytes(stripped, "input").Array()
	require.Len(t, items, 1)
	assert.Equal(t, "follow-up", items[0].Get("content.0.text").Str)
}

func TestHistoricalDirectiveFastPathCoversRegistry(t *testing.T) {
	for _, directive := range routerDirectives {
		for _, name := range directive.names {
			for _, prefix := range []string{"/", "$"} {
				payload := []byte(`{"input":[{"type":"message","role":"user","content":"` + prefix + name + ` arg"}]}`)
				assert.True(t, bodyMayContainHistoricalDirective(payload), "missing registry directive %s%s", prefix, name)
			}
		}
	}
	assert.True(t, bodyMayContainHistoricalDirective([]byte(`{"input":[{"type":"message","role":"user","content":"/model opus"}]}`)))
}
