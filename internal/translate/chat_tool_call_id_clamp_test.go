package translate

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestPrepareOpenAI_ChatTargetClampsSignatureCarryingToolCallIDs(t *testing.T) {
	signedID := "call_a" + thoughtSignatureIDDelimiter + base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("s", 200)))
	env, err := ParseOpenAI([]byte(`{"model":"m","messages":[{"role":"user","content":"go"},{"role":"assistant","content":"","tool_calls":[{"id":"` + signedID + `","type":"function","function":{"name":"do","arguments":"{}"}}]},{"role":"tool","tool_call_id":"` + signedID + `","content":"done"}]}`))
	require.NoError(t, err)

	prep, err := env.PrepareOpenAI(nil, EmitOptions{})
	require.NoError(t, err)

	callID := gjson.GetBytes(prep.Body, "messages.1.tool_calls.0.id").Str
	assert.Equal(t, "call_a", callID, "Chat Completions upstreams cap tool call ids at 64 characters")
	assert.Equal(t, callID, gjson.GetBytes(prep.Body, "messages.2.tool_call_id").Str)
}

func TestRestoreGeminiSignatures_SignsEachCallOnce(t *testing.T) {
	carrier := `{"type":"reasoning","id":"rs_gsig_1","summary":[],"encrypted_content":"` + geminiSignatureCarrierContent("call_a", "sig") + `"}`
	call := `{"type":"function_call","call_id":"call_a","name":"do","arguments":"{}"}`
	body := []byte(`{"input":[` + carrier + `,` + call + `,` + call + `,{"type":"function_call_output","call_id":"call_a","output":"x"},{"type":"function_call_output","call_id":"call_a","output":"y"}]}`)

	out, err := restoreGeminiSignaturesInResponsesInput(body)
	require.NoError(t, err)

	signed := embedSignatureInID("call_a", "sig")
	got := []string{}
	gjson.GetBytes(out, "input.#.call_id").ForEach(func(_, id gjson.Result) bool {
		got = append(got, id.Str)
		return true
	})
	assert.Equal(t, []string{signed, "call_a", signed, "call_a"}, got, "a carrier signs at most one call and one output, so a crafted history cannot multiply the signature")
}
