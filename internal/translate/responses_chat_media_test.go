package translate_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"

	"weave-os/router/internal/translate"
)

func TestConvertResponsesToChatPreservesInputImage(t *testing.T) {
	body := []byte(`{"model":"gpt-5","input":[{"type":"message","role":"user","content":[` +
		`{"type":"input_text","text":"what is in this image?"},` +
		`{"type":"input_image","image_url":"https://example.com/cat.png"}]}]}`)
	conversion, err := translate.ConvertResponsesToChatCompletions(body)
	require.NoError(t, err)
	content := gjson.GetBytes(conversion.Body, "messages.0.content")
	require.True(t, content.IsArray(), "image content must be preserved as Chat parts, got %s", content.Raw)
	types := make([]string, 0, 2)
	for _, part := range content.Array() {
		types = append(types, part.Get("type").Str)
	}
	assert.Equal(t, []string{"text", "image_url"}, types)
	assert.Equal(t, "https://example.com/cat.png", content.Get("1.image_url.url").Str)
}

func TestConvertResponsesToChatPreservesArrayToolOutput(t *testing.T) {
	body := []byte(`{"model":"gpt-5","input":[` +
		`{"type":"function_call","call_id":"call_1","name":"read","arguments":"{}"},` +
		`{"type":"function_call_output","call_id":"call_1","output":[{"type":"input_text","text":"DB_PASSWORD="},{"type":"input_text","text":"hunter2"}]}]}`)
	conversion, err := translate.ConvertResponsesToChatCompletions(body)
	require.NoError(t, err)
	tool := gjson.GetBytes(conversion.Body, "messages.1")
	assert.Equal(t, "tool", tool.Get("role").Str)
	assert.Equal(t, "DB_PASSWORD=hunter2", tool.Get("content").Str)
}
