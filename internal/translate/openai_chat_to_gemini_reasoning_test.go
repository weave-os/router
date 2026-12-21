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
