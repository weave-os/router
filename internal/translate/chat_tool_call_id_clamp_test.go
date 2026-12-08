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

func restoredCallIDs(t *testing.T, body []byte) []string {
	t.Helper()
	out, err := restoreGeminiSignaturesInResponsesInput(body)
	require.NoError(t, err)
	var ids []string
	gjson.GetBytes(out, "input.#.call_id").ForEach(func(_, id gjson.Result) bool {
		ids = append(ids, id.Str)
		return true
	})
	return ids
}

func TestRestoreGeminiSignatures_SignsEveryOutputForTheCall(t *testing.T) {
	carrier := `{"type":"reasoning","id":"rs_gsig_1","summary":[],"encrypted_content":"` + geminiSignatureCarrierContent("call_a", "sig") + `"}`
	body := []byte(`{"input":[` + carrier + `,{"type":"function_call","call_id":"call_a","name":"do","arguments":"{}"},{"type":"function_call_output","call_id":"call_a","output":"progress"},{"type":"function_call_output","call_id":"call_a","output":"done"}]}`)

	signed := embedSignatureInID("call_a", "sig")
	assert.Equal(t, []string{signed, signed, signed}, restoredCallIDs(t, body), "progress outputs must keep pairing with the signed call")
}

func TestRestoreGeminiSignatures_SkipsACallWhoseSignatureWouldOutgrowTheBody(t *testing.T) {
	carrier := `{"type":"reasoning","id":"rs_gsig_1","summary":[],"encrypted_content":"` + geminiSignatureCarrierContent("call_a", strings.Repeat("s", 4096)) + `"}`
	outputs := strings.Repeat(`,{"type":"function_call_output","call_id":"call_a","output":"x"}`, 64)
	body := []byte(`{"input":[` + carrier + `,{"type":"function_call","call_id":"call_a","name":"do","arguments":"{}"}` + outputs + `]}`)

	for _, id := range restoredCallIDs(t, body) {
		assert.Equal(t, "call_a", id, "a crafted history must not multiply one signature past the request size")
	}
}

func TestRestoreGeminiSignatures_SignsACallWhenTheCarrierDominatesTheBody(t *testing.T) {
	carrier := `{"type":"reasoning","id":"rs_gsig_1","summary":[],"encrypted_content":"` + geminiSignatureCarrierContent("call_a", strings.Repeat("s", 8192)) + `"}`
	body := []byte(`{"input":[` + carrier + `,{"type":"function_call","call_id":"call_a","name":"do","arguments":"{}"},{"type":"function_call_output","call_id":"call_a","output":"progress"},{"type":"function_call_output","call_id":"call_a","output":"done"}]}`)

	signed := embedSignatureInID("call_a", strings.Repeat("s", 8192))
	assert.Equal(t, []string{signed, signed, signed}, restoredCallIDs(t, body), "an ordinary signed tool turn must stay eligible for Gemini even when its signature is most of the request")
}
