package translate_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/translate"
)

func TestConvertResponsesToChatCompletions_InputFileRequiresNativeResponses(t *testing.T) {
	body := []byte(`{
		"model": "weave-auto",
		"input": [{
			"type": "message",
			"role": "user",
			"content": [
				{"type": "input_file", "file_id": "file_123"}
			]
		}]
	}`)

	converted, err := translate.ConvertResponsesToChatCompletions(body)
	require.NoError(t, err)
	assert.True(t, converted.Requirements.NativeOnly, "input_file must not be silently dropped on cross-provider translation")
	assert.True(t, converted.Requirements.Files, "input_file must set Files requirement")
	require.NotEmpty(t, converted.Report)
	assert.Equal(t, "responses_message_content_native_only", converted.Report[0].Code)
	assert.Equal(t, "preserved", converted.Report[0].Action)
	assert.Equal(t, "input.0.content.0", converted.Report[0].Path)
}

func TestConvertResponsesToChatCompletions_MixedTextAndInputFileRequiresNativeResponses(t *testing.T) {
	body := []byte(`{
		"model": "weave-auto",
		"input": [{
			"type": "message",
			"role": "user",
			"content": [
				{"type": "input_text", "text": "summarize this"},
				{"type": "input_file", "filename": "report.pdf", "file_data": "data:application/pdf;base64,JVBERi0="}
			]
		}]
	}`)

	converted, err := translate.ConvertResponsesToChatCompletions(body)
	require.NoError(t, err)
	assert.True(t, converted.Requirements.NativeOnly)
	assert.True(t, converted.Requirements.Files)
	require.Len(t, converted.Report, 1)
	assert.Equal(t, "responses_message_content_native_only", converted.Report[0].Code)
	assert.Equal(t, "input.0.content.1", converted.Report[0].Path)
}
