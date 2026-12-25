package translate_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"

	"weave-os/router/internal/sse"
	"weave-os/router/internal/translate"
)

func TestGeminiToOpenAIResponse_ThoughtPartsEmitReasoningContentNotContent(t *testing.T) {
	body := []byte(`{
		"candidates": [{
			"content": {
				"role": "model",
				"parts": [
					{"thought": true, "text": "Step 1: compute 6 * 7."},
					{"thought": true, "text": " That equals 42."},
					{"text": "The answer is 42."}
				]
			},
			"finishReason": "STOP"
		}],
		"usageMetadata": {"promptTokenCount": 10, "candidatesTokenCount": 20, "thoughtsTokenCount": 12}
	}`)

	out, err := translate.GeminiToOpenAIResponse(body, "gemini-2.5-pro")
	require.NoError(t, err)

	msg := gjson.GetBytes(out, "choices.0.message")
	assert.Equal(t, "The answer is 42.", msg.Get("content").Str)
	assert.Equal(t, "Step 1: compute 6 * 7. That equals 42.", msg.Get("reasoning_content").Str)
}

func TestGeminiToOpenAIResponse_ThoughtWithToolCallKeepsContentNullAndPreservesSignature(t *testing.T) {
	body := []byte(`{
		"candidates": [{
			"content": {
				"role": "model",
				"parts": [
					{"thought": true, "text": "Need to read config.", "thoughtSignature": "sig-abc"},
					{"functionCall": {"name": "read_file", "args": {"path": "a.go"}}}
				]
			},
			"finishReason": "STOP"
		}]
	}`)

	out, err := translate.GeminiToOpenAIResponse(body, "gemini-2.5-pro")
	require.NoError(t, err)

	msg := gjson.GetBytes(out, "choices.0.message")
	assert.Equal(t, "null", msg.Get("content").Raw, "thought text must not populate content")
	assert.Equal(t, "Need to read config.", msg.Get("reasoning_content").Str)
	require.Len(t, msg.Get("tool_calls").Array(), 1)
	assert.Contains(t, msg.Get("tool_calls.0.id").Str, "__thought__c2lnLWFiYw")
	assert.Equal(t, "tool_calls", gjson.GetBytes(out, "choices.0.finish_reason").Str)
}

func TestGeminiToOpenAIResponse_PlainTextOmitsReasoningContent(t *testing.T) {
	body := []byte(`{
		"candidates": [{
			"content": {
				"role": "model",
				"parts": [{"text": "Hello!"}]
			},
			"finishReason": "STOP"
		}]
	}`)

	out, err := translate.GeminiToOpenAIResponse(body, "gemini-2.5-flash")
	require.NoError(t, err)

	msg := gjson.GetBytes(out, "choices.0.message")
	assert.Equal(t, "Hello!", msg.Get("content").Str)
	assert.False(t, msg.Get("reasoning_content").Exists())
}

func TestGeminiToOpenAISSETranslator_StreamsThoughtPartsAsReasoningContent(t *testing.T) {
	rec := httptest.NewRecorder()
	tr := translate.NewGeminiToOpenAISSETranslator(rec, "gemini-2.5-pro", nil)
	tr.Header().Set("Content-Type", "text/event-stream")
	tr.WriteHeader(http.StatusOK)

	stream := strings.Join([]string{
		`data: {"candidates":[{"content":{"role":"model","parts":[{"thought":true,"text":"Thinking first.","thoughtSignature":"sig-stream"}]}}]}`,
		`data: {"candidates":[{"content":{"role":"model","parts":[{"text":"Final answer."}]}}]}`,
		`data: {"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"read_file","args":{"path":"a.go"}}}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":5,"thoughtsTokenCount":4}}`,
	}, "\n\n") + "\n\n"

	_, err := tr.Write([]byte(stream))
	require.NoError(t, err)
	require.NoError(t, tr.Finalize())

	var reasoningDeltas, contentDeltas, toolCallIDs []string
	buf := rec.Body.Bytes()
	for {
		event, n := sse.SplitNext(buf)
		if n == 0 {
			break
		}
		buf = buf[n:]
		_, data := sse.ParseEvent(event)
		if len(data) == 0 || string(data) == "[DONE]" {
			continue
		}
		delta := gjson.GetBytes(data, "choices.0.delta")
		if r := delta.Get("reasoning_content").Str; r != "" {
			reasoningDeltas = append(reasoningDeltas, r)
		}
		if c := delta.Get("content").Str; c != "" {
			contentDeltas = append(contentDeltas, c)
		}
		if id := delta.Get("tool_calls.0.id").Str; id != "" {
			toolCallIDs = append(toolCallIDs, id)
		}
	}

	assert.Equal(t, []string{"Thinking first."}, reasoningDeltas)
	assert.Equal(t, []string{"Final answer."}, contentDeltas)
	require.Len(t, toolCallIDs, 1)
	assert.Contains(t, toolCallIDs[0], "__thought__c2lnLXN0cmVhbQ")
}
