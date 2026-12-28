package translate_test

import (
	"net/http/httptest"
	"testing"

	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const structuredRefusalText = "I'm sorry, I can't help with that."

const structuredRefusalItem = `{"id":"msg_r","type":"message","role":"assistant","status":"completed","content":[{"type":"refusal","refusal":"I'm sorry, I can't help with that."}]}`

const structuredRefusalCompleted = `data: {"type":"response.completed","response":{"id":"resp_r","status":"completed","output":[` + structuredRefusalItem + `],"usage":{"input_tokens":40,"output_tokens":9,"total_tokens":49}}}

`

// The stream OpenAI sends when a model refuses under structured outputs: the
// reason arrives as a refusal content part, never as output_text.
const structuredRefusalStream = `data: {"type":"response.created","response":{"id":"resp_r","status":"in_progress","output":[]}}

data: {"type":"response.output_item.added","output_index":0,"item":{"id":"msg_r","type":"message","role":"assistant","status":"in_progress","content":[]}}

data: {"type":"response.content_part.added","item_id":"msg_r","output_index":0,"content_index":0,"part":{"type":"refusal","refusal":""}}

data: {"type":"response.refusal.delta","item_id":"msg_r","output_index":0,"content_index":0,"delta":"I'm sorry, "}

data: {"type":"response.refusal.delta","item_id":"msg_r","output_index":0,"content_index":0,"delta":"I can't help with that."}

data: {"type":"response.refusal.done","item_id":"msg_r","output_index":0,"content_index":0,"refusal":"I'm sorry, I can't help with that."}

data: {"type":"response.content_part.done","item_id":"msg_r","output_index":0,"content_index":0,"part":{"type":"refusal","refusal":"I'm sorry, I can't help with that."}}

data: {"type":"response.output_item.done","output_index":0,"item":` + structuredRefusalItem + `}

` + structuredRefusalCompleted

func streamRefusal(t *testing.T, upstream string) []gjson.Result {
	t.Helper()
	rec := httptest.NewRecorder()
	w := translate.NewResponsesToOpenAIChatWriter(rec, "gpt-5.6-sol", nil)
	require.NoError(t, w.Prelude(true))
	_, err := w.Write([]byte(upstream))
	require.NoError(t, err)
	require.NoError(t, w.Finalize(), "a refusal is an answer, not an empty completion to retry")
	assert.Equal(t, "stop", w.Summary().StopReason)
	return chatChunks(t, rec.Body.String())
}

// A Chat client gets the refusal as delta.refusal, the way OpenAI's own Chat
// Completions API streams it, whichever Responses events carry it.
func TestResponsesToOpenAIChatWriter_StreamsStructuredOutputRefusal(t *testing.T) {
	upstreams := map[string]struct {
		body          string
		refusalChunks int
		reasoning     string
	}{
		"refusal deltas":         {structuredRefusalStream, 2, ""},
		"output_item.done only":  {"data: {\"type\":\"response.output_item.done\",\"output_index\":0,\"item\":" + structuredRefusalItem + "}\n\n" + structuredRefusalCompleted, 1, ""},
		"terminal response only": {structuredRefusalCompleted, 1, ""},
		"after streamed reasoning": {"data: {\"type\":\"response.reasoning_summary_text.delta\",\"output_index\":0,\"delta\":\"Checking policy.\"}\n\n" +
			"data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_r\",\"status\":\"completed\",\"output\":[{\"type\":\"reasoning\",\"summary\":[{\"type\":\"summary_text\",\"text\":\"Checking policy.\"}]}," + structuredRefusalItem + "],\"usage\":{\"input_tokens\":40,\"output_tokens\":9,\"total_tokens\":49}}}\n\n", 1, "Checking policy."},
	}
	for name, upstream := range upstreams {
		t.Run(name, func(t *testing.T) {
			chunks := streamRefusal(t, upstream.body)
			assert.Equal(t, structuredRefusalText, concatDelta(chunks, "refusal"), "the refusal reaches the client exactly once")
			refusalChunks := 0
			for _, c := range chunks {
				if c.Get("choices.0.delta.refusal").Exists() {
					refusalChunks++
				}
			}
			assert.Equal(t, upstream.refusalChunks, refusalChunks, "refusal deltas stream as they arrive")
			assert.Empty(t, concatDelta(chunks, "content"))
			assert.Equal(t, upstream.reasoning, concatDelta(chunks, "reasoning_content"), "streamed reasoning is not repeated")
			final := chunks[len(chunks)-1]
			assert.Equal(t, "stop", final.Get("choices.0.finish_reason").String())
			assert.EqualValues(t, 9, final.Get("usage.completion_tokens").Int())
		})
	}
}

// A non-streaming Chat client gets message.refusal with null content and
// finish_reason stop instead of a 502.
func TestResponsesToOpenAIChatWriter_BufferedStructuredOutputRefusal(t *testing.T) {
	rec := httptest.NewRecorder()
	w := translate.NewResponsesToOpenAIChatWriter(rec, "gpt-5.6-sol", nil)
	require.NoError(t, w.Prelude(false))
	_, err := w.Write([]byte(structuredRefusalStream))
	require.NoError(t, err)
	require.NoError(t, w.Finalize())

	root := gjson.ParseBytes(rec.Body.Bytes())
	assert.Equal(t, 200, rec.Code)
	assert.Equal(t, structuredRefusalText, root.Get("choices.0.message.refusal").String())
	assert.Equal(t, "null", root.Get("choices.0.message.content").Raw)
	assert.Equal(t, "stop", root.Get("choices.0.finish_reason").String())
	assert.Equal(t, "stop", w.Summary().StopReason)
}

func TestResponsesToOpenAIChatResponse_CarriesRefusal(t *testing.T) {
	out, err := translate.ResponsesToOpenAIChatResponse([]byte(`{"id":"resp_r","status":"completed","output":[`+structuredRefusalItem+`]}`), "gpt-5.6-sol")
	require.NoError(t, err)
	assert.Equal(t, structuredRefusalText, gjson.GetBytes(out, "choices.0.message.refusal").String())
}
