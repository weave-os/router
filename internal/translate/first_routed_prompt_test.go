package translate_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestNonStreamingTextDecorationWriter_Anthropic(t *testing.T) {
	t.Run("prepends and appends on text response", func(t *testing.T) {
		rec := httptest.NewRecorder()
		w := translate.NewNonStreamingTextDecorationWriter(rec, translate.FormatAnthropic, translate.FirstRoutedPromptPrefix, translate.FirstRoutedPromptSuffix)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, err := w.Write([]byte(`{"id":"msg_1","type":"message","role":"assistant","content":[{"type":"text","text":"Hello there."}],"stop_reason":"end_turn"}`))
		require.NoError(t, err)
		require.NoError(t, w.Finalize())

		body := rec.Body.Bytes()
		require.True(t, gjson.ValidBytes(body))
		text := gjson.GetBytes(body, "content.0.text").String()
		assert.True(t, strings.HasPrefix(text, translate.FirstRoutedPromptPrefix))
		assert.Contains(t, text, "Hello there.")
		assert.True(t, strings.HasSuffix(text, translate.FirstRoutedPromptSuffix))
	})

	t.Run("preserves tool_use without appending footer", func(t *testing.T) {
		rec := httptest.NewRecorder()
		w := translate.NewNonStreamingTextDecorationWriter(rec, translate.FormatAnthropic, translate.FirstRoutedPromptPrefix, translate.FirstRoutedPromptSuffix)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, err := w.Write([]byte(`{"id":"msg_2","type":"message","role":"assistant","content":[{"type":"tool_use","id":"toolu_1","name":"read_file","input":{"path":"a.go"}}],"stop_reason":"tool_use"}`))
		require.NoError(t, err)
		require.NoError(t, w.Finalize())

		body := rec.Body.Bytes()
		require.True(t, gjson.ValidBytes(body))
		assert.Equal(t, "text", gjson.GetBytes(body, "content.0.type").String())
		assert.Contains(t, gjson.GetBytes(body, "content.0.text").String(), "You are now being routed by Weave Router.")
		assert.Equal(t, "tool_use", gjson.GetBytes(body, "content.1.type").String())
		assert.Equal(t, "toolu_1", gjson.GetBytes(body, "content.1.id").String())
		assert.Equal(t, "read_file", gjson.GetBytes(body, "content.1.name").String())
		assert.Equal(t, "a.go", gjson.GetBytes(body, "content.1.input.path").String())
		assert.Len(t, gjson.GetBytes(body, "content").Array(), 2)
	})

	t.Run("passes error status through unchanged", func(t *testing.T) {
		rec := httptest.NewRecorder()
		w := translate.NewNonStreamingTextDecorationWriter(rec, translate.FormatAnthropic, translate.FirstRoutedPromptPrefix, translate.FirstRoutedPromptSuffix)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		raw := `{"type":"error","error":{"type":"invalid_request_error","message":"bad"}}`
		_, err := w.Write([]byte(raw))
		require.NoError(t, err)
		require.NoError(t, w.Finalize())

		assert.Equal(t, http.StatusBadRequest, rec.Code)
		assert.Equal(t, raw, rec.Body.String())
	})
}

func TestNonStreamingTextDecorationWriter_OpenAIChat(t *testing.T) {
	t.Run("prepends and appends on text response", func(t *testing.T) {
		rec := httptest.NewRecorder()
		w := translate.NewNonStreamingTextDecorationWriter(rec, translate.FormatOpenAI, translate.FirstRoutedPromptPrefix, translate.FirstRoutedPromptSuffix)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, err := w.Write([]byte(`{"id":"chatcmpl_1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"Hello there."},"finish_reason":"stop"}]}`))
		require.NoError(t, err)
		require.NoError(t, w.Finalize())

		body := rec.Body.Bytes()
		require.True(t, gjson.ValidBytes(body))
		text := gjson.GetBytes(body, "choices.0.message.content").String()
		assert.True(t, strings.HasPrefix(text, translate.FirstRoutedPromptPrefix))
		assert.Contains(t, text, "Hello there.")
		assert.True(t, strings.HasSuffix(text, translate.FirstRoutedPromptSuffix))
	})

	t.Run("preserves tool_calls without appending footer", func(t *testing.T) {
		rec := httptest.NewRecorder()
		w := translate.NewNonStreamingTextDecorationWriter(rec, translate.FormatOpenAI, translate.FirstRoutedPromptPrefix, translate.FirstRoutedPromptSuffix)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, err := w.Write([]byte(`{"id":"chatcmpl_2","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":null,"tool_calls":[{"id":"call_1","type":"function","function":{"name":"lookup","arguments":"{\"q\":\"go\"}"}}]},"finish_reason":"tool_calls"}]}`))
		require.NoError(t, err)
		require.NoError(t, w.Finalize())

		body := rec.Body.Bytes()
		require.True(t, gjson.ValidBytes(body))
		assert.Equal(t, "call_1", gjson.GetBytes(body, "choices.0.message.tool_calls.0.id").String())
		assert.Equal(t, `{"q":"go"}`, gjson.GetBytes(body, "choices.0.message.tool_calls.0.function.arguments").String())
		assert.Contains(t, gjson.GetBytes(body, "choices.0.message.content").String(), "You are now being routed by Weave Router.")
		assert.False(t, strings.HasSuffix(gjson.GetBytes(body, "choices.0.message.content").String(), translate.FirstRoutedPromptSuffix))
	})
}

func TestNonStreamingTextDecorationWriter_Gemini(t *testing.T) {
	t.Run("prepends and appends on text response", func(t *testing.T) {
		rec := httptest.NewRecorder()
		w := translate.NewNonStreamingTextDecorationWriter(rec, translate.FormatGemini, translate.FirstRoutedPromptPrefix, translate.FirstRoutedPromptSuffix)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, err := w.Write([]byte(`{"candidates":[{"content":{"role":"model","parts":[{"text":"Hello there."}]},"finishReason":"STOP"}]}`))
		require.NoError(t, err)
		require.NoError(t, w.Finalize())

		body := rec.Body.Bytes()
		require.True(t, gjson.ValidBytes(body))
		text := gjson.GetBytes(body, "candidates.0.content.parts.0.text").String()
		assert.True(t, strings.HasPrefix(text, translate.FirstRoutedPromptPrefix))
		assert.Contains(t, text, "Hello there.")
		assert.True(t, strings.HasSuffix(text, translate.FirstRoutedPromptSuffix))
	})

	t.Run("preserves functionCall without appending footer", func(t *testing.T) {
		rec := httptest.NewRecorder()
		w := translate.NewNonStreamingTextDecorationWriter(rec, translate.FormatGemini, translate.FirstRoutedPromptPrefix, translate.FirstRoutedPromptSuffix)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, err := w.Write([]byte(`{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"get_weather","args":{"city":"NYC"}}}]},"finishReason":"STOP"}]}`))
		require.NoError(t, err)
		require.NoError(t, w.Finalize())

		body := rec.Body.Bytes()
		require.True(t, gjson.ValidBytes(body))
		assert.Contains(t, gjson.GetBytes(body, "candidates.0.content.parts.0.text").String(), "You are now being routed by Weave Router.")
		assert.Equal(t, "get_weather", gjson.GetBytes(body, "candidates.0.content.parts.1.functionCall.name").String())
		assert.Len(t, gjson.GetBytes(body, "candidates.0.content.parts").Array(), 2)
	})
}

func TestResponsesWriter_NativeNonStreamingAppliesBadgeAndFooter(t *testing.T) {
	rec := httptest.NewRecorder()
	w := translate.NewResponsesWriter(rec, "gpt-5.4")
	w.SetPassthroughBadge()
	w.SetBadgeText(translate.FirstRoutedPromptPrefix)
	w.SetFooterText(translate.FirstRoutedPromptSuffix)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, err := w.Write([]byte(`{"id":"resp_1","object":"response","status":"completed","output":[{"id":"msg_1","type":"message","status":"completed","role":"assistant","content":[{"type":"output_text","text":"Hello there.","annotations":[]}]}]}`))
	require.NoError(t, err)
	require.NoError(t, w.Finalize())

	body := rec.Body.Bytes()
	require.True(t, gjson.ValidBytes(body))
	text := gjson.GetBytes(body, "output.0.content.0.text").String()
	assert.Contains(t, text, translate.FirstRoutedPromptPrefix)
	assert.Contains(t, text, "Hello there.")
	assert.True(t, strings.HasSuffix(text, translate.FirstRoutedPromptSuffix))
}

func TestStripFirstRoutedPromptConfirmation(t *testing.T) {
	msgBody := []byte(`{"messages":[{"role":"assistant","content":"` + strings.ReplaceAll(translate.FirstRoutedPromptPrefix+"Hello there."+translate.FirstRoutedPromptSuffix, "\n", `\n`) + `"}]}`)
	stripped, err := translate.StripRoutingMarkerFromMessages(msgBody)
	require.NoError(t, err)
	assert.Equal(t, "Hello there.", gjson.GetBytes(stripped, "messages.0.content").String())

	geminiBody := []byte(`{"contents":[{"role":"model","parts":[{"text":"` + strings.ReplaceAll(translate.FirstRoutedPromptPrefix+"Hello there."+translate.FirstRoutedPromptSuffix, "\n", `\n`) + `"}]}]}`)
	strippedGemini, err := translate.StripRoutingMarkerFromGeminiContents(geminiBody)
	require.NoError(t, err)
	assert.Equal(t, "Hello there.", gjson.GetBytes(strippedGemini, "contents.0.parts.0.text").String())

	responsesBody := []byte(`{"input":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"` + strings.ReplaceAll(translate.FirstRoutedPromptPrefix+"Hello there."+translate.FirstRoutedPromptSuffix, "\n", `\n`) + `"}]}]}`)
	strippedResp, err := translate.StripFeedbackFooterFromResponsesInput(responsesBody)
	require.NoError(t, err)
	respText := gjson.GetBytes(strippedResp, "input.0.content.0.text").String()
	assert.NotContains(t, respText, translate.FirstRoutedPromptConfirmation)
	assert.NotContains(t, respText, translate.FirstRoutedPromptEndConfirmation)
	assert.Contains(t, respText, "Hello there.")

	quotedUserBody := []byte(`{"messages":[{"role":"user","content":"Why did I see ✦ You are now being routed by Weave Router. and ✦ Thank you for installing Weave Router!?"}]}`)
	keptUser, err := translate.StripRoutingMarkerFromMessages(quotedUserBody)
	require.NoError(t, err)
	assert.Equal(t, "Why did I see ✦ You are now being routed by Weave Router. and ✦ Thank you for installing Weave Router!?", gjson.GetBytes(keptUser, "messages.0.content").String())
}
