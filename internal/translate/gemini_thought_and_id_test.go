package translate

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"weave-os/router/internal/usage"
)

func TestGeminiThoughtPartsRouteToReasoningContentAndPreserveCallID(t *testing.T) {
	body := []byte(`{
		"candidates": [{
			"content": {
				"role": "model",
				"parts": [
					{"text": "thinking step", "thought": true},
					{"text": "final answer"},
					{"functionCall": {"id": "call_native_42", "name": "lookup", "args": {"q": "go"}}}
				]
			},
			"finishReason": "STOP"
		}],
		"usageMetadata": {"promptTokenCount": 5, "candidatesTokenCount": 7, "totalTokenCount": 12}
	}`)

	// Non-streaming path
	resp, err := geminiToOpenAIResponse(body, "gemini-2.5-pro", usage.Facts{Present: true})
	require.NoError(t, err)
	assert.Equal(t, "final answer", gjson.GetBytes(resp, "choices.0.message.content").String())
	assert.Equal(t, "thinking step", gjson.GetBytes(resp, "choices.0.message.reasoning_content").String())
	assert.Equal(t, "call_native_42", gjson.GetBytes(resp, "choices.0.message.tool_calls.0.id").String())

	// Streaming path
	rec := httptest.NewRecorder()
	tr := NewGeminiToOpenAISSETranslator(rec, "gemini-2.5-pro", nil)
	tr.Header().Set("Content-Type", "text/event-stream")
	tr.WriteHeader(200)
	compact := strings.ReplaceAll(strings.ReplaceAll(string(body), "\n", ""), "\t", "")
	_, err = tr.Write([]byte("data: " + compact + "\n\n"))
	require.NoError(t, err)
	require.NoError(t, tr.Finalize())

	out := rec.Body.String()
	assert.Contains(t, out, `"reasoning_content":"thinking step"`)
	assert.Contains(t, out, `"content":"final answer"`)
	assert.NotContains(t, out, `"content":"thinking step"`)
	assert.Contains(t, out, `"id":"call_native_42"`)
}
