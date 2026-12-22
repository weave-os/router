package translate_test

import (
	"net/http/httptest"
	"testing"

	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A reasoning-only turn capped by the output limit is a settled client turn
// (200 incomplete/max_output_tokens with the reasoning item), not a retryable
// empty completion — retrying cannot help when the caller's own cap fired.
func TestResponsesWriter_ReasoningOnlyLengthNonStreamingSettlesIncomplete(t *testing.T) {
	rec := httptest.NewRecorder()
	w := translate.NewResponsesWriter(rec, "gpt-5.6-luna")
	require.NoError(t, w.Prelude(false))
	_, err := w.Write([]byte("{\"choices\":[{\"message\":{\"role\":\"assistant\",\"content\":null,\"reasoning_content\":\"thinking...\"},\"finish_reason\":\"length\"}],\"usage\":{\"prompt_tokens\":2,\"completion_tokens\":24,\"total_tokens\":26}}"))
	require.NoError(t, err)
	require.NoError(t, w.Finalize())
	body := rec.Body.String()
	assert.Contains(t, body, "\"status\":\"incomplete\"")
	assert.Contains(t, body, "\"reason\":\"max_output_tokens\"")
	assert.Contains(t, body, "\"type\":\"reasoning\"")
}

func TestResponsesWriter_ReasoningOnlyLengthStreamingSettlesIncomplete(t *testing.T) {
	rec := httptest.NewRecorder()
	w := translate.NewResponsesWriter(rec, "gpt-5.6-luna")
	require.NoError(t, w.Prelude(true))
	_, err := w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{\"reasoning_content\":\"thinking...\"},\"finish_reason\":null}]}\n\n"))
	require.NoError(t, err)
	_, err = w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"length\"}],\"usage\":{\"prompt_tokens\":2,\"completion_tokens\":24,\"total_tokens\":26}}\n\n"))
	require.NoError(t, err)
	require.NoError(t, w.Finalize())
	body := rec.Body.String()
	assert.Contains(t, body, "response.incomplete")
	assert.Contains(t, body, "\"reason\":\"max_output_tokens\"")
	assert.Contains(t, body, "\"type\":\"reasoning\"")
}
