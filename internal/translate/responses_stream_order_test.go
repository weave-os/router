package translate_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"

	"weave-os/router/internal/translate"
)

func assertMonotonicSequenceAndClosedBeforeNext(t *testing.T, frames []gjson.Result) {
	t.Helper()
	for i, frame := range frames {
		assert.EqualValues(t, i, frame.Get("sequence_number").Int(), "sequence_number at frame %d (%s)", i, frame.Get("type").Str)
	}
	lastAddedIdx := int64(-1)
	openMessages := map[string]int64{}
	for i, frame := range frames {
		typ := frame.Get("type").Str
		switch typ {
		case "response.output_item.added":
			idx := frame.Get("output_index").Int()
			assert.Greater(t, idx, lastAddedIdx, "output_item.added at frame %d must be strictly monotonic", i)
			lastAddedIdx = idx
			if frame.Get("item.type").Str == "message" {
				openMessages[frame.Get("item.id").Str] = idx
			} else {
				assert.Empty(t, openMessages, "active message item must close before non-message item %s opens at frame %d", frame.Get("item.type").Str, i)
			}
		case "response.output_text.delta":
			itemID := frame.Get("item_id").Str
			idx, open := openMessages[itemID]
			assert.True(t, open, "output_text.delta at frame %d targets closed or unknown item %q", i, itemID)
			assert.Equal(t, idx, frame.Get("output_index").Int())
			assert.Equal(t, lastAddedIdx, idx, "output_text.delta at frame %d regressed output_index", i)
		case "response.output_item.done":
			if frame.Get("item.type").Str == "message" {
				delete(openMessages, frame.Get("item.id").Str)
			}
		}
	}
	assert.Empty(t, openMessages, "all message items must close before completion")
}

func TestResponsesWriter_BadgePreludeToolCallThenPostToolText(t *testing.T) {
	rec := httptest.NewRecorder()
	w := translate.NewResponsesWriter(rec, "claude-sonnet-5")
	w.SetBadgeText("routed to claude-sonnet-5")
	require.NoError(t, w.Prelude(true))
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)

	chunks := []string{
		`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"Read","arguments":"{\"path\":\"a.go\"}"}}]},"finish_reason":null}]}` + "\n\n",
		`data: {"choices":[{"index":0,"delta":{"content":"Read complete."},"finish_reason":null}]}` + "\n\n",
		`data: {"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}` + "\n\n",
		"data: [DONE]\n\n",
	}
	for _, chunk := range chunks {
		_, err := w.Write([]byte(chunk))
		require.NoError(t, err)
	}
	require.NoError(t, w.Finalize())

	frames := reasoningToResponsesDataFrames(rec.Body.String())
	assertMonotonicSequenceAndClosedBeforeNext(t, frames)

	var completed gjson.Result
	addedIDs := map[int64]string{}
	for _, frame := range frames {
		switch frame.Get("type").Str {
		case "response.output_item.added":
			addedIDs[frame.Get("output_index").Int()] = frame.Get("item.id").Str
		case "response.completed":
			completed = frame.Get("response.output")
		}
	}
	require.True(t, completed.IsArray(), "response.completed output must exist")
	require.Equal(t, []string{"message", "function_call", "message"}, outputTypes(completed))
	assert.Equal(t, "routed to claude-sonnet-5\n\n", completed.Get("0.content.0.text").Str)
	assert.Equal(t, "Read", completed.Get("1.name").Str)
	assert.Equal(t, "Read complete.", completed.Get("2.content.0.text").Str)
	assert.NotEqual(t, completed.Get("0.id").Str, completed.Get("2.id").Str, "post-tool text must open a distinct message item")
	for pos, item := range completed.Array() {
		assert.Equal(t, addedIDs[int64(pos)], item.Get("id").Str, "completed output[%d] id must match output_index %d", pos, pos)
	}
}

func TestResponsesWriter_InterleavedTextAndToolCallsKeepMonotonicOrder(t *testing.T) {
	rec := httptest.NewRecorder()
	w := translate.NewResponsesWriter(rec, "claude-sonnet-5")
	require.NoError(t, w.Prelude(true))
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)

	chunks := []string{
		`data: {"choices":[{"index":0,"delta":{"content":"Checking a.go."},"finish_reason":null}]}` + "\n\n",
		`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_a","type":"function","function":{"name":"Read","arguments":"{\"path\":\"a.go\"}"}}]},"finish_reason":null}]}` + "\n\n",
		`data: {"choices":[{"index":0,"delta":{"content":"Now writing b.go."},"finish_reason":null}]}` + "\n\n",
		`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"id":"call_b","type":"function","function":{"name":"Write","arguments":"{\"path\":\"b.go\"}"}}]},"finish_reason":null}]}` + "\n\n",
		`data: {"choices":[{"index":0,"delta":{"content":"All finished."},"finish_reason":null}]}` + "\n\n",
		`data: {"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":12,"completion_tokens":8,"total_tokens":20}}` + "\n\n",
		"data: [DONE]\n\n",
	}
	for _, chunk := range chunks {
		_, err := w.Write([]byte(chunk))
		require.NoError(t, err)
	}
	require.NoError(t, w.Finalize())

	frames := reasoningToResponsesDataFrames(rec.Body.String())
	assertMonotonicSequenceAndClosedBeforeNext(t, frames)

	var completed gjson.Result
	for _, frame := range frames {
		if frame.Get("type").Str == "response.completed" {
			completed = frame.Get("response.output")
		}
	}
	require.Equal(t, []string{"message", "function_call", "message", "function_call", "message"}, outputTypes(completed))
	assert.Equal(t, "Checking a.go.", completed.Get("0.content.0.text").Str)
	assert.Equal(t, "Read", completed.Get("1.name").Str)
	assert.Equal(t, "Now writing b.go.", completed.Get("2.content.0.text").Str)
	assert.Equal(t, "Write", completed.Get("3.name").Str)
	assert.Equal(t, "All finished.", completed.Get("4.content.0.text").Str)
}

func TestResponsesWriter_BadgeClosesBeforeReasoningAndToolCall(t *testing.T) {
	rec := httptest.NewRecorder()
	w := translate.NewResponsesWriter(rec, "claude-sonnet-5")
	w.SetBadgeText("routed to claude-sonnet-5")
	require.NoError(t, w.Prelude(true))
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)

	chunks := []string{
		`data: {"choices":[{"index":0,"delta":{"reasoning_content":"Inspecting input."},"finish_reason":null}]}` + "\n\n",
		`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"Read","arguments":"{}"}}]},"finish_reason":null}]}` + "\n\n",
		`data: {"choices":[{"index":0,"delta":{"content":"Done."},"finish_reason":null}]}` + "\n\n",
		`data: {"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":5,"completion_tokens":4,"total_tokens":9}}` + "\n\n",
		"data: [DONE]\n\n",
	}
	for _, chunk := range chunks {
		_, err := w.Write([]byte(chunk))
		require.NoError(t, err)
	}
	require.NoError(t, w.Finalize())

	frames := reasoningToResponsesDataFrames(rec.Body.String())
	assertMonotonicSequenceAndClosedBeforeNext(t, frames)

	var completed gjson.Result
	for _, frame := range frames {
		if frame.Get("type").Str == "response.completed" {
			completed = frame.Get("response.output")
		}
	}
	require.Equal(t, []string{"message", "reasoning", "function_call", "message"}, outputTypes(completed))
	assert.Equal(t, "routed to claude-sonnet-5\n\n", completed.Get("0.content.0.text").Str)
	assert.Equal(t, "Inspecting input.", completed.Get("1.summary.0.text").Str)
	assert.Equal(t, "Read", completed.Get("2.name").Str)
	assert.Equal(t, "Done.", completed.Get("3.content.0.text").Str)
}

func TestResponsesWriter_FooterOnlyAtFinishNotBeforeToolCall(t *testing.T) {
	const footer = "\n\n_Weave Router feedback:_ `$rf +` good"

	t.Run("tool turn omits footer from both pre-tool and post-tool messages", func(t *testing.T) {
		rec := httptest.NewRecorder()
		w := translate.NewResponsesWriter(rec, "claude-sonnet-5")
		w.SetFooterText(footer)
		require.NoError(t, w.Prelude(true))
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)

		for _, chunk := range []string{
			`data: {"choices":[{"index":0,"delta":{"content":"Running tool."},"finish_reason":null}]}` + "\n\n",
			`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"Read","arguments":"{}"}}]},"finish_reason":null}]}` + "\n\n",
			`data: {"choices":[{"index":0,"delta":{"content":"Finished."},"finish_reason":null}]}` + "\n\n",
			`data: {"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":5,"completion_tokens":3,"total_tokens":8}}` + "\n\n",
			"data: [DONE]\n\n",
		} {
			_, err := w.Write([]byte(chunk))
			require.NoError(t, err)
		}
		require.NoError(t, w.Finalize())

		assert.NotContains(t, rec.Body.String(), footer)
	})

	t.Run("tool-free stop turn still appends footer once at finish", func(t *testing.T) {
		rec := httptest.NewRecorder()
		w := translate.NewResponsesWriter(rec, "claude-sonnet-5")
		w.SetFooterText(footer)
		require.NoError(t, w.Prelude(true))
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)

		for _, chunk := range []string{
			`data: {"choices":[{"index":0,"delta":{"content":"Answer."},"finish_reason":null}]}` + "\n\n",
			`data: {"choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":3,"total_tokens":8}}` + "\n\n",
			"data: [DONE]\n\n",
		} {
			_, err := w.Write([]byte(chunk))
			require.NoError(t, err)
		}
		require.NoError(t, w.Finalize())

		frames := reasoningToResponsesDataFrames(rec.Body.String())
		var completed gjson.Result
		for _, frame := range frames {
			if frame.Get("type").Str == "response.completed" {
				completed = frame.Get("response.output")
			}
		}
		require.Equal(t, []string{"message"}, outputTypes(completed))
		assert.Equal(t, "Answer."+footer, completed.Get("0.content.0.text").Str)
	})
}
