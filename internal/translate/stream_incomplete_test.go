package translate_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGeminiToOpenAISSETranslator_IncompleteEOFEmitsFailureNotStop(t *testing.T) {
	rec := httptest.NewRecorder()
	w := translate.NewGeminiToOpenAISSETranslator(rec, "gemini-x", nil)
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	_, err := w.Write([]byte("data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"partial\"}]}}]}\n\n"))
	require.NoError(t, err)
	require.ErrorIs(t, w.Finalize(), translate.ErrStreamIncomplete)
	assert.Contains(t, rec.Body.String(), `"type":"api_error"`)
	assert.NotContains(t, rec.Body.String(), "finish_reason\":\"stop")
	assert.NotContains(t, rec.Body.String(), "[DONE]")
}

func TestSSETranslator_IncompleteEOFEmitsFailureNotDone(t *testing.T) {
	rec := httptest.NewRecorder()
	w := translate.NewSSETranslator(rec, "gpt-x", nil)
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	_, err := w.Write([]byte("event: message_start\ndata: {\"message\":{\"id\":\"m\",\"model\":\"gpt-x\",\"usage\":{\"input_tokens\":1,\"output_tokens\":0}}}\n\n"))
	require.NoError(t, err)
	require.ErrorIs(t, w.Finalize(), translate.ErrStreamIncomplete)
	assert.Contains(t, rec.Body.String(), `"type":"api_error"`)
	assert.NotContains(t, rec.Body.String(), "[DONE]")
}

func TestAnthropicSSETranslator_PreludeOnlyEOFDefersToFailover(t *testing.T) {
	rec := httptest.NewRecorder()
	w := translate.NewAnthropicSSETranslator(rec, "gpt-x", nil)
	require.NoError(t, w.Prelude(true))
	require.ErrorIs(t, w.Finalize(), translate.ErrStreamIncomplete)
	// No upstream output arrived, so the prelude is still retryable: emitting a
	// terminal here would commit the response and foreclose failover.
	assert.NotContains(t, rec.Body.String(), "event: error")
	assert.NotContains(t, rec.Body.String(), "event: message_stop")
}

func TestAnthropicSSETranslator_MidOutputEOFEmitsFailure(t *testing.T) {
	rec := httptest.NewRecorder()
	w := translate.NewAnthropicSSETranslator(rec, "gpt-x", nil)
	require.NoError(t, w.Prelude(true))
	_, err := w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"partial\"},\"finish_reason\":null}]}\n\n"))
	require.NoError(t, err)
	require.ErrorIs(t, w.Finalize(), translate.ErrStreamIncomplete)
	assert.Contains(t, rec.Body.String(), "event: error")
	assert.NotContains(t, rec.Body.String(), "event: message_stop")
}

func TestResponsesWriter_IncompleteEOFTerminatesAsFailed(t *testing.T) {
	rec := httptest.NewRecorder()
	w := translate.NewResponsesWriter(rec, "gpt-x")
	require.NoError(t, w.Prelude(true))
	_, err := w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"partial\"},\"finish_reason\":null}]}\n\n"))
	require.NoError(t, err)
	require.ErrorIs(t, w.Finalize(), translate.ErrStreamIncomplete)
	assert.Contains(t, rec.Body.String(), "response.failed")
	assert.NotContains(t, rec.Body.String(), "response.completed")
}

func TestResponsesWriter_BareDoneTerminatesAsFailed(t *testing.T) {
	rec := httptest.NewRecorder()
	w := translate.NewResponsesWriter(rec, "gpt-x")
	require.NoError(t, w.Prelude(true))
	_, err := w.Write([]byte("data: [DONE]\n\n"))
	require.NoError(t, err)
	require.ErrorIs(t, w.Finalize(), translate.ErrStreamIncomplete)
	assert.Contains(t, rec.Body.String(), "response.failed")
	assert.NotContains(t, rec.Body.String(), "response.completed")
}

func TestResponsesWriter_IncompleteEOFDropsTruncatedToolCall(t *testing.T) {
	rec := httptest.NewRecorder()
	w := translate.NewResponsesWriter(rec, "gpt-x")
	require.NoError(t, w.Prelude(true))
	_, err := w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_a\",\"type\":\"function\",\"function\":{\"name\":\"Read\",\"arguments\":\"{\\\"file_path\\\":\\\"/tmp/a\"}}]},\"finish_reason\":null}]}\n\n"))
	require.NoError(t, err)
	require.ErrorIs(t, w.Finalize(), translate.ErrStreamIncomplete)
	assert.Contains(t, rec.Body.String(), "response.failed")
	assert.NotContains(t, rec.Body.String(), "response.function_call_arguments.done")
	assert.NotContains(t, rec.Body.String(), "response.output_item.done")
}

func TestResponsesWriter_FinalizeErrorDropsTruncatedToolCall(t *testing.T) {
	rec := httptest.NewRecorder()
	w := translate.NewResponsesWriter(rec, "gpt-x")
	require.NoError(t, w.Prelude(true))
	_, err := w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_a\",\"type\":\"function\",\"function\":{\"name\":\"Read\",\"arguments\":\"{\\\"file_path\\\":\\\"/tmp/a\"}}]},\"finish_reason\":null}]}\n\n"))
	require.NoError(t, err)
	require.NoError(t, w.FinalizeError(translate.ErrStreamIncomplete))
	assert.Contains(t, rec.Body.String(), "response.failed")
	assert.NotContains(t, rec.Body.String(), "response.function_call_arguments.done")
	assert.NotContains(t, rec.Body.String(), "response.output_item.done")
}

func TestResponsesWriter_FinalizeErrorDropsToolCallWithoutArguments(t *testing.T) {
	rec := httptest.NewRecorder()
	w := translate.NewResponsesWriter(rec, "gpt-x")
	require.NoError(t, w.Prelude(true))
	_, err := w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_a\",\"type\":\"function\",\"function\":{\"name\":\"Read\",\"arguments\":\"\"}}]},\"finish_reason\":null}]}\n\n"))
	require.NoError(t, err)
	require.NoError(t, w.FinalizeError(translate.ErrStreamIncomplete))
	assert.Contains(t, rec.Body.String(), "response.failed")
	assert.NotContains(t, rec.Body.String(), "response.output_item.done")
}

func TestResponsesWriter_FinalizeErrorDropsOpenCustomToolCall(t *testing.T) {
	rec := httptest.NewRecorder()
	w := translate.NewResponsesWriter(rec, "gpt-x")
	w.SetToolMappings(map[string]translate.ResponsesToolMapping{"ww_custom_exec": {Alias: "ww_custom_exec", Name: "exec", Custom: true}})
	require.NoError(t, w.Prelude(true))
	_, err := w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_a\",\"type\":\"function\",\"function\":{\"name\":\"ww_custom_exec\",\"arguments\":\"{\\\"input\\\":\\\"const x = \"}}]},\"finish_reason\":null}]}\n\n"))
	require.NoError(t, err)
	require.NoError(t, w.FinalizeError(translate.ErrStreamIncomplete))
	assert.Contains(t, rec.Body.String(), "response.failed")
	assert.NotContains(t, rec.Body.String(), "response.output_item.done")
}

func TestResponsesWriter_BareDoneAfterTruncatedToolCallTerminatesAsFailed(t *testing.T) {
	rec := httptest.NewRecorder()
	w := translate.NewResponsesWriter(rec, "gpt-x")
	require.NoError(t, w.Prelude(true))
	_, err := w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_a\",\"type\":\"function\",\"function\":{\"name\":\"Read\",\"arguments\":\"{\\\"file_path\\\":\\\"/tmp/a\"}}]},\"finish_reason\":null}]}\n\ndata: [DONE]\n\n"))
	require.NoError(t, err)
	require.ErrorIs(t, w.Finalize(), translate.ErrStreamIncomplete)
	assert.Contains(t, rec.Body.String(), "response.failed")
	assert.NotContains(t, rec.Body.String(), "response.output_item.done")
}
