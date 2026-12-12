package translate_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"

	"weave-os/router/internal/translate"
)

func TestContentFilterStreamingTranslatesToRefusal(t *testing.T) {
	rec := httptest.NewRecorder()
	translator := translate.NewAnthropicSSETranslator(rec, "compat-model", nil)
	translator.Header().Set("Content-Type", "text/event-stream")
	translator.WriteHeader(http.StatusOK)

	fixtures := []string{
		"data: {\"id\":\"chatcmpl-filter\",\"object\":\"chat.completion.chunk\",\"model\":\"compat-model\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"partial answer\"},\"finish_reason\":null}]}\n\n",
		"data: {\"id\":\"chatcmpl-filter\",\"object\":\"chat.completion.chunk\",\"model\":\"compat-model\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"content_filter\"}]}\n\n",
		"data: [DONE]\n\n",
	}
	for _, fixture := range fixtures {
		_, err := translator.Write([]byte(fixture))
		require.NoError(t, err)
	}
	require.NoError(t, translator.Finalize())

	assert.Contains(t, rec.Body.String(), `"stop_reason":"refusal"`)
	summary := translator.Summary()
	assert.Equal(t, "content_filter", summary.UpstreamFinishReason)
	assert.Equal(t, "refusal", summary.StopReason)
}

func TestContentFilterBufferedTranslatesToRefusal(t *testing.T) {
	rec := httptest.NewRecorder()
	translator := translate.NewAnthropicSSETranslator(rec, "compat-model", nil)
	translator.Header().Set("Content-Type", "application/json")
	translator.WriteHeader(http.StatusOK)

	fixture := []byte(`{
		"id":"chatcmpl-filter",
		"object":"chat.completion",
		"model":"compat-model",
		"choices":[{"index":0,"message":{"role":"assistant","content":"partial answer"},"finish_reason":"content_filter"}]
	}`)
	_, err := translator.Write(fixture)
	require.NoError(t, err)
	require.NoError(t, translator.Finalize())

	stopReason := gjson.GetBytes(rec.Body.Bytes(), "stop_reason").String()
	assert.Equal(t, "refusal", stopReason)
}

func TestContentFilterOpenAIToAnthropicResponseStopReasons(t *testing.T) {
	tests := []struct {
		name         string
		finishReason string
		withToolCall bool
		want         string
	}{
		{name: "stop", finishReason: "stop", want: "end_turn"},
		{name: "length", finishReason: "length", want: "max_tokens"},
		{name: "tool calls", finishReason: "tool_calls", withToolCall: true, want: "tool_use"},
		{name: "tool calls without tool call demotes", finishReason: "tool_calls", want: "end_turn"},
		{name: "content filter", finishReason: "content_filter", want: "refusal"},
		{name: "unknown", finishReason: "unsupported", want: "end_turn"},
		{name: "empty", finishReason: "", want: "end_turn"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			message := `{"role":"assistant","content":"answer"}`
			if test.withToolCall {
				message = `{"role":"assistant","content":null,"tool_calls":[{"id":"call_1","type":"function","function":{"name":"lookup","arguments":"{}"}}]}`
			}
			finishReasonJSON, err := json.Marshal(test.finishReason)
			require.NoError(t, err)
			fixture := []byte(`{"id":"response-filter","object":"chat.completion","model":"compat-model","choices":[{"index":0,"message":` + message + `,"finish_reason":` + string(finishReasonJSON) + `}]}`)

			translated, err := translate.OpenAIToAnthropicResponse(fixture, "anthropic-model")
			require.NoError(t, err)
			assert.Equal(t, test.want, gjson.GetBytes(translated, "stop_reason").String())
		})
	}
}
