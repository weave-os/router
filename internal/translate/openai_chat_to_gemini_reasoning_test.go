package translate

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"weave-os/router/internal/usage"
)

func TestOpenAIChatToGeminiNonStreamingReasoningFallback(t *testing.T) {
	body := []byte(`{
		"choices": [{
			"message": {
				"role": "assistant",
				"reasoning": "fallback thought",
				"content": "hello"
			},
			"finish_reason": "stop"
		}]
	}`)

	resp, err := geminiResponseFromOpenAIChat(body, "gemini-2.5-pro", usage.OutputInclusive)
	require.NoError(t, err)
	assert.True(t, gjson.GetBytes(resp, "candidates.0.content.parts.0.thought").Bool())
	assert.Equal(t, "fallback thought", gjson.GetBytes(resp, "candidates.0.content.parts.0.text").String())
	assert.Equal(t, "hello", gjson.GetBytes(resp, "candidates.0.content.parts.1.text").String())
}

func TestResponsesFinalSignatureAfterFunctionCall(t *testing.T) {
	writer := &ResponsesToAnthropicWriter{reasoningSignatures: make(map[int]string)}
	writer.captureFinalResponse([]byte(`{"response":{"output":[
		{"type":"function_call","call_id":"call_1","name":"lookup","arguments":"{}"},
		{"type":"reasoning","id":"rs_1","encrypted_content":"enc_1"}
	]}}`))

	assert.Equal(t, "tool_use", writer.finalStopReason)
	sig, ok := decodeOpenAIReasoningSignature(writer.reasoningSignatures[1])
	require.True(t, ok)
	assert.Equal(t, "rs_1", sig.ID)
	assert.Equal(t, "enc_1", sig.Enc)
}
