package proxy

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const quotedCyberRefusal = "The API answered: This content was FLAGGED for possible cybersecurity risk."

const chatCompletionQuotingRefusal = `{"id":"chatcmpl_1","object":"chat.completion","model":"gpt-5.6-sol","choices":[{"index":0,"message":{"role":"assistant","content":"` +
	quotedCyberRefusal + `"},"finish_reason":"stop"}]}`

const responsesCreatedQuotingRefusalFrame = "event: response.created\n" +
	`data: {"type":"response.created","sequence_number":0,"response":{"id":"resp_1","status":"in_progress","error":null,"instructions":"` +
	quotedCyberRefusal + `"}}` + "\n\n"

const responsesTextDoneQuotingRefusalFrame = "event: response.output_text.done\n" +
	`data: {"type":"response.output_text.done","sequence_number":2,"item_id":"msg_1","output_index":0,"content_index":0,"text":"` +
	quotedCyberRefusal + `"}` + "\n\n"

const responsesCompletedQuotingRefusalFrame = "event: response.completed\n" +
	`data: {"type":"response.completed","sequence_number":3,"response":{"id":"resp_1","status":"completed","error":null,"output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"` +
	quotedCyberRefusal + `"}]}]}}` + "\n\n"

const responsesCyberFailedFrame = "event: response.failed\n" +
	`data: {"type":"response.failed","sequence_number":1,"response":{"id":"resp_1","status":"failed","output":[],"error":{"code":"cyber_policy","message":"declined"}}}` + "\n\n"

// A served answer that quotes the refusal is still the answer: the armed gate
// must hand it to the client instead of withholding it for the off-vendor retry.
func TestCyberRefusalGate_ReleasesNonStreamingAnswerQuotingRefusal(t *testing.T) {
	rec := httptest.NewRecorder()
	gate := newCyberRefusalGate(rec, true)

	writeChunks(t, gate, chunkEvery(chatCompletionQuotingRefusal, 64))
	require.NoError(t, gate.Finalize())

	assert.False(t, gate.refused)
	assert.False(t, gate.withheld)
	assert.Equal(t, chatCompletionQuotingRefusal, rec.Body.String())
}

// response.created echoes the caller's instructions and the text events carry
// the model's words; neither is an upstream failure.
func TestCyberRefusalGate_ReleasesStreamQuotingRefusal(t *testing.T) {
	rec := httptest.NewRecorder()
	gate := newCyberRefusalGate(rec, true)

	stream := responsesCreatedQuotingRefusalFrame + responsesTextDoneQuotingRefusalFrame + responsesCompletedQuotingRefusalFrame
	writeChunks(t, gate, chunkEvery(stream, 23))
	require.NoError(t, gate.Finalize())

	assert.False(t, gate.refused)
	assert.False(t, gate.withheld)
	assert.Equal(t, stream, rec.Body.String())
}

// An observe-only gate decides the session re-pin, so model text must not mark
// the turn refused there either.
func TestCyberRefusalGate_UnarmedIgnoresStreamedTextQuotingRefusal(t *testing.T) {
	rec := httptest.NewRecorder()
	gate := newCyberRefusalGate(rec, false)

	frames := []string{responsesCreatedFrame, responsesOutputFrame, responsesTextDoneQuotingRefusalFrame, responsesCompletedQuotingRefusalFrame}
	writeChunks(t, gate, frames)
	require.NoError(t, gate.Finalize())

	assert.False(t, gate.refused)
	assert.Equal(t, responsesCreatedFrame+responsesOutputFrame+responsesTextDoneQuotingRefusalFrame+responsesCompletedQuotingRefusalFrame, rec.Body.String())
}

func TestCyberRefusalGate_WithholdsFailedResponseCarryingTheCode(t *testing.T) {
	rec := httptest.NewRecorder()
	gate := newCyberRefusalGate(rec, true)

	writeChunks(t, gate, chunkEvery(responsesCreatedQuotingRefusalFrame+responsesCyberFailedFrame, 23))
	require.NoError(t, gate.Finalize())

	assert.True(t, gate.refused)
	assert.True(t, gate.withheld)
	assert.Empty(t, rec.Body.String())
}

// After release the wire still splits events across writes; a refusal frame
// arriving in pieces must be recorded so the session is re-pinned.
func TestCyberRefusalGate_RecordsRefusalSplitAcrossWritesAfterOutput(t *testing.T) {
	rec := httptest.NewRecorder()
	gate := newCyberRefusalGate(rec, true)

	stream := responsesCreatedFrame + responsesOutputFrame + cyberRefusalFrame
	writeChunks(t, gate, chunkEvery(stream, 17))
	require.NoError(t, gate.Finalize())

	assert.True(t, gate.refused)
	assert.False(t, gate.withheld)
	assert.Equal(t, stream, rec.Body.String())
}

// An observe-only gate sees a non-streaming error body without any SSE frame,
// so Finalize is where it is classified.
func TestCyberRefusalGate_UnarmedClassifiesNonStreamingErrorBodyOnFinalize(t *testing.T) {
	rec := httptest.NewRecorder()
	gate := newCyberRefusalGate(rec, false)

	body := `{"error":{"code":"cyber_policy","message":"declined"}}`
	writeChunks(t, gate, chunkEvery(body, 20))
	require.NoError(t, gate.Finalize())

	assert.True(t, gate.refused)
	assert.False(t, gate.withheld)
	assert.Equal(t, body, rec.Body.String())
}

// A frame that outgrows the hold cap leaves the scan before it completes, so it
// is classified on the part seen: the error object precedes the echoed request,
// and answer text in the same position still is not a failure.
func TestCyberRefusalGate_ClassifiesOversizedFrameBeforeDroppingIt(t *testing.T) {
	padding := strings.Repeat("x", cyberRefusalHoldCap+8192)
	for _, tc := range []struct {
		name        string
		frame       string
		wantRefused bool
	}{
		{
			name: "failed response carrying the code",
			frame: "event: response.failed\n" +
				`data: {"type":"response.failed","response":{"id":"resp_1","status":"failed","error":{"code":"cyber_policy","message":"declined"},"instructions":"` +
				padding + `"}}` + "\n\n",
			wantRefused: true,
		},
		{
			name: "completed response quoting the refusal",
			frame: "event: response.completed\n" +
				`data: {"type":"response.completed","response":{"id":"resp_1","status":"completed","error":null,"output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"` +
				quotedCyberRefusal + padding + `"}]}]}}` + "\n\n",
			wantRefused: false,
		},
	} {
		for _, armed := range []bool{false, true} {
			rec := httptest.NewRecorder()
			gate := newCyberRefusalGate(rec, armed)

			stream := responsesCreatedFrame + tc.frame
			writeChunks(t, gate, chunkEvery(stream, 4096))
			require.NoError(t, gate.Finalize())

			assert.Equal(t, tc.wantRefused, gate.refused, "%s, armed=%t", tc.name, armed)
			assert.False(t, gate.withheld, "%s, armed=%t", tc.name, armed)
			assert.Equal(t, len(stream), rec.Body.Len(), "%s, armed=%t", tc.name, armed)
		}
	}
}
