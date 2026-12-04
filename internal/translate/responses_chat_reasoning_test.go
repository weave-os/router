package translate_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const chatSplitReasoningThenText = "data: {\"choices\":[{\"index\":0,\"delta\":{\"reasoning_content\":\"Need \"},\"finish_reason\":null}]}\n\n" +
	"data: {\"choices\":[{\"index\":0,\"delta\":{\"reasoning\":\"both.\"},\"finish_reason\":null}]}\n\n" +
	"data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"Done.\"},\"finish_reason\":null}]}\n\n" +
	"data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n" +
	"data: [DONE]\n\n"

func streamedChatReasoning(t *testing.T, body string) []gjson.Result {
	t.Helper()
	rec := httptest.NewRecorder()
	w := translate.NewResponsesWriter(rec, "client-model")
	require.NoError(t, w.Prelude(true))
	reasoningToResponsesDrive(t, w, "text/event-stream", body)
	return reasoningToResponsesDataFrames(rec.Body.String())
}

func TestResponsesWriter_ChatReasoningStreamsAsSummaryBeforeMessage(t *testing.T) {
	var types []string
	var completed gjson.Result
	for _, frame := range streamedChatReasoning(t, chatSplitReasoningThenText) {
		if frame.Get("item_id").Exists() || frame.Get("item.type").Str == "reasoning" {
			types = append(types, frame.Get("type").Str)
		}
		if frame.Get("type").Str == "response.completed" {
			completed = frame.Get("response.output")
		}
	}
	assert.Equal(t, []string{
		"response.output_item.added",
		"response.reasoning_summary_part.added",
		"response.reasoning_summary_text.delta",
		"response.reasoning_summary_text.done",
		"response.reasoning_summary_part.done",
		"response.output_item.done",
	}, types[:6])
	assert.Equal(t, "reasoning", completed.Get("0.type").Str)
	assert.Equal(t, "Need both.", completed.Get("0.summary.0.text").Str)
	assert.Equal(t, "weave-router-reasoning:v1", completed.Get("0.encrypted_content").Str)
	assert.Equal(t, "message", completed.Get("1.type").Str)
}

func TestResponsesWriter_ChatReasoningPrecedesFunctionCalls(t *testing.T) {
	var reasoningIndex, firstCallIndex int64 = -1, -1
	for _, frame := range streamedChatReasoning(t, reasoningToResponsesUpstream) {
		if frame.Get("type").Str != "response.output_item.added" {
			continue
		}
		switch frame.Get("item.type").Str {
		case "reasoning":
			reasoningIndex = frame.Get("output_index").Int()
		case "function_call":
			if firstCallIndex < 0 {
				firstCallIndex = frame.Get("output_index").Int()
			}
		}
	}
	require.GreaterOrEqual(t, reasoningIndex, int64(0))
	assert.Less(t, reasoningIndex, firstCallIndex)
}

func TestResponsesWriter_NonStreamingChatReasoningLeadsOutput(t *testing.T) {
	rec := httptest.NewRecorder()
	w := translate.NewResponsesWriter(rec, "client-model")
	require.NoError(t, w.Prelude(false))
	reasoningToResponsesDrive(t, w, "application/json", `{"choices":[{"message":{"role":"assistant","reasoning_content":"Think.","content":"Answer."},"finish_reason":"stop"}]}`)
	output := gjson.Get(rec.Body.String(), "output")
	assert.Equal(t, "reasoning", output.Get("0.type").Str)
	assert.Equal(t, "Think.", output.Get("0.summary.0.text").Str)
	assert.Equal(t, "message", output.Get("1.type").Str)
}

func TestChatReasoningEchoConvertsWithoutPinningTheTurn(t *testing.T) {
	var reasoningItem string
	for _, frame := range streamedChatReasoning(t, reasoningToResponsesUpstream) {
		if frame.Get("type").Str == "response.completed" {
			reasoningItem = frame.Get(`response.output.#(type=="reasoning")`).Raw
		}
	}
	require.NotEmpty(t, reasoningItem)
	// Codex serializes reasoning items without their id (codex-rs ResponseItem::Reasoning).
	codexEcho, err := sjson.Delete(reasoningItem, "id")
	require.NoError(t, err)
	echoes := map[string]string{"verbatim": reasoningItem, "codex": codexEcho}
	for name, echo := range echoes {
		body := []byte(`{"model":"gpt-5.6-sol","input":[` +
			`{"type":"message","role":"user","content":[{"type":"input_text","text":"Read both."}]},` + echo + `,` +
			`{"type":"function_call","call_id":"call_a","name":"Read","arguments":"{}"},` +
			`{"type":"function_call_output","call_id":"call_a","output":"a"}]}`)
		for _, portable := range []bool{false, true} {
			converted, err := translate.ConvertResponsesToChatCompletionsWithOptions(body, translate.ResponsesConversionOptions{PortableCodex: portable})
			require.NoError(t, err)
			assert.False(t, converted.Requirements.NativeOnly, "echo=%s portable=%v", name, portable)
			assert.False(t, converted.Requirements.ReasoningReplay, "echo=%s portable=%v", name, portable)
			assert.NotContains(t, string(converted.Body), "Need both files.")
		}
		stripped, err := translate.StripRouterReasoningFromResponsesInput(body)
		require.NoError(t, err)
		assert.Equal(t, []string{"message", "function_call", "function_call_output"}, inputTypes(stripped), "echo=%s", name)
	}
}

func TestStripRouterReasoningKeepsUpstreamReasoning(t *testing.T) {
	body := []byte(`{"input":[{"type":"reasoning","id":"rs_abc","summary":[]},{"type":"reasoning","id":"rs_router_x","summary":[],"encrypted_content":"enc"}]}`)
	stripped, err := translate.StripRouterReasoningFromResponsesInput(body)
	require.NoError(t, err)
	assert.JSONEq(t, string(body), string(stripped))
}

func inputTypes(body []byte) []string {
	var out []string
	for _, item := range gjson.GetBytes(body, "input").Array() {
		out = append(out, item.Get("type").Str)
	}
	return out
}

const chatToolCallThenReasoning = "data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_a\",\"type\":\"function\",\"function\":{\"name\":\"Read\",\"arguments\":\"{\\\"file_path\\\":\\\"/tmp/a.go\\\"}\"}}]},\"finish_reason\":null}]}\n\n" +
	"data: {\"choices\":[{\"index\":0,\"delta\":{\"reasoning_content\":\"Then read b.\"},\"finish_reason\":null}]}\n\n"

func TestResponsesWriter_FailureAfterToolCallKeepsArgumentsDespitePendingReasoning(t *testing.T) {
	rec := httptest.NewRecorder()
	w := translate.NewResponsesWriter(rec, "client-model")
	require.NoError(t, w.Prelude(true))
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	_, err := w.Write([]byte(chatToolCallThenReasoning))
	require.NoError(t, err)
	require.NoError(t, w.FinalizeError(errors.New("upstream failed")))

	var failed gjson.Result
	for _, frame := range reasoningToResponsesDataFrames(rec.Body.String()) {
		if frame.Get("type").Str == "response.failed" {
			failed = frame.Get("response.output")
		}
	}
	assert.Equal(t, `{"file_path":"/tmp/a.go"}`, failed.Get(`#(type=="function_call").arguments`).Str)
}

func TestResponsesWriter_ResetAttemptDropsFailedAttemptReasoning(t *testing.T) {
	rec := httptest.NewRecorder()
	w := translate.NewResponsesWriter(rec, "client-model")
	require.NoError(t, w.Prelude(true))
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	_, err := w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{\"reasoning_content\":\"Stale.\"},\"finish_reason\":null}]}\n\n"))
	require.NoError(t, err)
	w.ResetAttempt()
	_, err = w.Write([]byte(chatSplitReasoningThenText))
	require.NoError(t, err)
	require.NoError(t, w.Finalize())

	var summary string
	for _, frame := range reasoningToResponsesDataFrames(rec.Body.String()) {
		if frame.Get("type").Str == "response.completed" {
			summary = frame.Get(`response.output.#(type=="reasoning").summary.0.text`).Str
		}
	}
	assert.Equal(t, "Need both.", summary)
}

func TestResponsesWriter_RetryAfterFlushedReasoningDropsStaleReasoningItems(t *testing.T) {
	rec := httptest.NewRecorder()
	w := translate.NewResponsesWriter(rec, "client-model")
	require.NoError(t, w.Prelude(true))
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	_, err := w.Write([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{\"reasoning_content\":\"Stale.\"},\"finish_reason\":null}]}\n\n" +
		"data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_a\",\"type\":\"function\",\"function\":{\"name\":\"Read\",\"arguments\":\"{}\"}}]},\"finish_reason\":null}]}\n\n"))
	require.NoError(t, err)
	w.ResetAttempt()
	_, err = w.Write([]byte(chatSplitReasoningThenText))
	require.NoError(t, err)
	require.NoError(t, w.Finalize())

	var output gjson.Result
	for _, frame := range reasoningToResponsesDataFrames(rec.Body.String()) {
		if frame.Get("type").Str == "response.completed" {
			output = frame.Get("response.output")
		}
	}
	assert.Equal(t, []string{"reasoning", "message"}, outputTypes(output))
	assert.Equal(t, "Need both.", output.Get("0.summary.0.text").Str)
}

const chatToolThenReasoningThenText = "data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_a\",\"type\":\"function\",\"function\":{\"name\":\"Read\",\"arguments\":\"{}\"}}]},\"finish_reason\":null}]}\n\n" +
	"data: {\"choices\":[{\"index\":0,\"delta\":{\"reasoning_content\":\"Now answer.\"},\"finish_reason\":null}]}\n\n" +
	"data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"Done.\"},\"finish_reason\":null}]}\n\n" +
	"data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\n" +
	"data: [DONE]\n\n"

func TestResponsesWriter_CompletedOutputFollowsAssignedOutputIndex(t *testing.T) {
	assigned := map[string]int64{}
	var output gjson.Result
	for _, frame := range streamedChatReasoning(t, chatToolThenReasoningThenText) {
		switch frame.Get("type").Str {
		case "response.output_item.added":
			assigned[frame.Get("item.id").Str] = frame.Get("output_index").Int()
		case "response.completed":
			output = frame.Get("response.output")
		}
	}
	assert.Equal(t, []string{"function_call", "reasoning", "message"}, outputTypes(output))
	for position, item := range output.Array() {
		assert.EqualValues(t, position, assigned[item.Get("id").Str], item.Get("type").Str)
	}
}

func outputTypes(output gjson.Result) []string {
	var out []string
	for _, item := range output.Array() {
		out = append(out, item.Get("type").Str)
	}
	return out
}
