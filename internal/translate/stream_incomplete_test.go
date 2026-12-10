package translate_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"weave-os/router/internal/providers"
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

const (
	chatFlaggedErrorFrame = "data: {\"error\":{\"code\":\"server_error\",\"message\":\"provider disconnected\"},\"choices\":[{\"index\":0,\"delta\":{\"content\":\"\"},\"finish_reason\":\"error\"}]}\n\n"
	chatBareErrorFrame    = "data: {\"error\":{\"code\":502,\"message\":\"provider disconnected\"}}\n\n"
	chatBareFinishFrame   = "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n"
	chatUsageOnlyFrame    = "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":40,\"completion_tokens\":9}}\n\n"
)

// A chat upstream that fails after its 200 says so in-stream: a chunk carrying
// "error" (aggregators also set finish_reason "error"), then [DONE]. Closing
// that as a finished message hands the client truncated text, or a truncated
// tool call repaired into a runnable one, and hides the failure from failover.
func TestAnthropicSSETranslator_InStreamErrorIsNotACompletedTurn(t *testing.T) {
	for _, tc := range []struct {
		name      string
		frames    string
		committed bool
	}{
		{name: "text then error with finish_reason", frames: chatTextFrame("partial") + chatFlaggedErrorFrame + chatDoneFrame, committed: true},
		{name: "text then bare error", frames: chatTextFrame("partial") + chatBareErrorFrame + chatDoneFrame, committed: true},
		{name: "partial tool call then error", frames: chatToolCallFrame(truncatedEditArgs) + chatFlaggedErrorFrame + chatDoneFrame, committed: true},
		{name: "error with finish_reason before output", frames: chatFlaggedErrorFrame + chatDoneFrame},
		{name: "bare error before output", frames: chatBareErrorFrame + chatDoneFrame},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			w := translate.NewAnthropicSSETranslator(rec, "gpt-x", nil)
			require.NoError(t, w.Prelude(true))
			_, err := w.Write([]byte(tc.frames))
			require.NoError(t, err)
			require.ErrorIs(t, w.Finalize(), translate.ErrStreamIncomplete)
			assert.Equal(t, tc.committed, strings.Contains(rec.Body.String(), "event: error"), "committed output gets an error terminal; a bare prelude stays retryable")
			assert.NotContains(t, rec.Body.String(), "event: message_stop")
			assert.NotContains(t, rec.Body.String(), "input_json_delta", "arguments of a call the upstream never finished are withheld")
		})
	}
}

// Once the upstream has finished, a later error chunk does not undo the turn
// or hide the usage frame behind it.
func TestAnthropicSSETranslator_ErrorAfterFinishKeepsTheTurnAndItsUsage(t *testing.T) {
	rec := httptest.NewRecorder()
	w := translate.NewAnthropicSSETranslator(rec, "gpt-x", nil)
	require.NoError(t, w.Prelude(true))
	_, err := w.Write([]byte(chatTextFrame("done") + chatBareFinishFrame + chatBareErrorFrame + chatUsageOnlyFrame + chatDoneFrame))
	require.NoError(t, err)
	require.NoError(t, w.Finalize())
	assert.Contains(t, rec.Body.String(), "event: message_stop")
	assert.Contains(t, rec.Body.String(), `"output_tokens":9`)
}

func TestResponsesWriter_InStreamErrorTerminatesAsFailed(t *testing.T) {
	for name, errorFrame := range map[string]string{"error with finish_reason": chatFlaggedErrorFrame, "bare error": chatBareErrorFrame} {
		t.Run(name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			w := translate.NewResponsesWriter(rec, "gpt-x")
			require.NoError(t, w.Prelude(true))
			_, err := w.Write([]byte(chatTextFrame("partial") + errorFrame + chatDoneFrame))
			require.NoError(t, err)
			require.ErrorIs(t, w.Finalize(), translate.ErrStreamIncomplete)
			assert.Contains(t, rec.Body.String(), "response.failed")
			assert.NotContains(t, rec.Body.String(), "response.completed")
		})
	}
}

func TestResponsesWriter_ErrorAfterFinishKeepsTheTurnAndItsUsage(t *testing.T) {
	rec := httptest.NewRecorder()
	w := translate.NewResponsesWriter(rec, "gpt-x")
	require.NoError(t, w.Prelude(true))
	_, err := w.Write([]byte(chatTextFrame("done") + chatBareFinishFrame + chatBareErrorFrame + chatUsageOnlyFrame + chatDoneFrame))
	require.NoError(t, err)
	require.NoError(t, w.Finalize())
	assert.Contains(t, rec.Body.String(), "response.completed")
	assert.Contains(t, rec.Body.String(), `"output_tokens":9`)
}

// Before any upstream output the Responses writer already rejects the
// finish_reason "error" chunk as an empty completion, which dispatch retries.
func TestResponsesWriter_InStreamErrorBeforeOutputStaysAnEmptyCompletion(t *testing.T) {
	rec := httptest.NewRecorder()
	w := translate.NewResponsesWriter(rec, "gpt-x")
	require.NoError(t, w.Prelude(true))
	_, err := w.Write([]byte(chatFlaggedErrorFrame + chatDoneFrame))
	require.ErrorIs(t, err, providers.ErrUpstreamEmptyCompletion)
}

func TestResponsesWriter_ResetAttemptClearsAnInStreamError(t *testing.T) {
	rec := httptest.NewRecorder()
	w := translate.NewResponsesWriter(rec, "gpt-x")
	require.NoError(t, w.Prelude(true))
	_, err := w.Write([]byte(chatTextFrame("first ") + chatBareErrorFrame))
	require.NoError(t, err)
	w.ResetAttempt()
	_, err = w.Write([]byte(chatTextFrame("second") + chatFinishFrame("stop", 3) + chatDoneFrame))
	require.NoError(t, err)
	require.NoError(t, w.Finalize())
	assert.Contains(t, rec.Body.String(), "response.completed")
}
