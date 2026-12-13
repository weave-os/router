package translate_test

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const chatTextThenToolCall = "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"Reading a. \"},\"finish_reason\":null}]}\n\n" +
	"data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_a\",\"type\":\"function\",\"function\":{\"name\":\"Read\",\"arguments\":\"{}\"}}]},\"finish_reason\":null}]}\n\n"

const chatToolCallsFinish = "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\n" +
	"data: [DONE]\n\n"

// A chat upstream may keep writing after a tool call. When a text item is
// already open, that text becomes a new message item behind the call, and
// bare whitespace does not start one.
func TestResponsesWriter_TextAfterToolCallCompletesTheTurn(t *testing.T) {
	for _, tc := range []struct {
		name, after string
		types       []string
		texts       string
	}{
		{"narration", "Now b.", []string{"message", "function_call", "message"}, `["Reading a. ","Now b."]`},
		{"bare newline", "\n", []string{"message", "function_call"}, `["Reading a. "]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			after := `data: {"choices":[{"index":0,"delta":{"content":` + strconv.Quote(tc.after) + `},"finish_reason":null}]}` + "\n\n"
			frames := streamedChatReasoning(t, chatTextThenToolCall+after+chatToolCallsFinish)

			assigned := map[string]int64{}
			open := map[string]bool{}
			for _, frame := range frames {
				switch frame.Get("type").Str {
				case "response.output_item.added":
					assigned[frame.Get("item.id").Str] = frame.Get("output_index").Int()
					open[frame.Get("item.id").Str] = true
				case "response.output_item.done":
					delete(open, frame.Get("item.id").Str)
				case "response.output_text.delta":
					assert.True(t, open[frame.Get("item_id").Str], "delta %q targets a closed item", frame.Get("delta").Str)
				}
			}
			terminal := frames[len(frames)-1]
			require.Equal(t, "response.completed", terminal.Get("type").Str)
			output := terminal.Get("response.output")
			assert.Equal(t, tc.types, outputTypes(output))
			assert.JSONEq(t, tc.texts, output.Get(`#(type=="message")#.content.0.text`).Raw)
			for position, item := range output.Array() {
				assert.EqualValues(t, position, assigned[item.Get("id").Str], item.Get("type").Str)
			}
			assert.Empty(t, open)
		})
	}
}

// A retry starts from a clean slate. Text the failed attempt wrote, whether
// still open or already closed behind a tool call, is not part of the retried
// response, and the routing badge is prepended again.
func TestResponsesWriter_ResetAttemptDropsTheFailedAttemptsText(t *testing.T) {
	rec := httptest.NewRecorder()
	w := translate.NewResponsesWriter(rec, "client-model")
	w.SetBadgeText("routed")
	require.NoError(t, w.Prelude(true))
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	_, err := w.Write([]byte(chatTextThenToolCall + chatTextFrame("Now b.")))
	require.NoError(t, err)
	w.ResetAttempt()
	_, err = w.Write([]byte(chatTextFrame("Retried.") + chatFinishFrame("stop", 3) + chatDoneFrame))
	require.NoError(t, err)
	require.NoError(t, w.Finalize())

	var output gjson.Result
	for _, frame := range reasoningToResponsesDataFrames(rec.Body.String()) {
		if frame.Get("type").Str == "response.completed" {
			output = frame.Get("response.output")
		}
	}
	assert.Equal(t, []string{"message"}, outputTypes(output))
	assert.Equal(t, "routed\n\nRetried.", output.Get("0.content.0.text").Str)
}
