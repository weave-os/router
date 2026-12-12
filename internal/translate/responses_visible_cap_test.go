package translate_test

import (
	"encoding/json"
	"strings"
	"testing"

	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// completedMessageResponse builds a completed Responses body with one output_text
// part and the given usage counts.
func completedMessageResponse(t *testing.T, text string, outputTokens, reasoningTokens int) []byte {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"id":     "resp_visible_cap",
		"model":  "gpt-6.1-sol",
		"status": "completed",
		"output": []any{
			map[string]any{
				"type":    "message",
				"content": []any{map[string]any{"type": "output_text", "text": text}},
			},
		},
		"usage": map[string]any{
			"input_tokens":          10,
			"output_tokens":         outputTokens,
			"output_tokens_details": map[string]any{"reasoning_tokens": reasoningTokens},
		},
	})
	require.NoError(t, err)
	return body
}

type cappedMessage struct {
	StopReason string `json:"stop_reason"`
	Content    []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
}

func decodeCappedMessage(t *testing.T, out []byte) cappedMessage {
	t.Helper()
	var msg cappedMessage
	require.NoError(t, json.Unmarshal(out, &msg))
	return msg
}

// 1,100 bytes of text against 1,069 output tokens, of which 1,000 are reasoning.
// That leaves 69 visible tokens, so a client max_tokens of 24 must cut the text.
func TestResponsesToAnthropicResponseWithMaxTokens_CapsVisibleText(t *testing.T) {
	text := strings.Repeat("lighthouse ", 100)
	body := completedMessageResponse(t, text, 1069, 1000)

	out, err := translate.ResponsesToAnthropicResponseWithMaxTokens(body, "claude-sonnet-5-5", "scope_a", 24)
	require.NoError(t, err)
	msg := decodeCappedMessage(t, out)

	assert.Equal(t, "max_tokens", msg.StopReason)
	require.Len(t, msg.Content, 1)
	// 1,100 bytes * 24 / 69 = 382 bytes, cut at a character boundary.
	assert.Len(t, msg.Content[0].Text, 382)
	assert.True(t, strings.HasPrefix(text, msg.Content[0].Text))
}

func TestResponsesToAnthropicResponseWithMaxTokens_LeavesAnswerWithinCap(t *testing.T) {
	body := completedMessageResponse(t, "Yes.", 20, 0)

	out, err := translate.ResponsesToAnthropicResponseWithMaxTokens(body, "claude-sonnet-5-5", "scope_a", 24)
	require.NoError(t, err)
	msg := decodeCappedMessage(t, out)

	assert.Equal(t, "end_turn", msg.StopReason)
	require.Len(t, msg.Content, 1)
	assert.Equal(t, "Yes.", msg.Content[0].Text)
}

// Without a client max_tokens (0) the buffered answer passes through unchanged.
func TestResponsesToAnthropicResponseWithMaxTokens_NoCapWhenUnset(t *testing.T) {
	text := strings.Repeat("lighthouse ", 100)
	body := completedMessageResponse(t, text, 1069, 1000)

	out, err := translate.ResponsesToAnthropicResponseWithMaxTokens(body, "claude-sonnet-5-5", "scope_a", 0)
	require.NoError(t, err)
	msg := decodeCappedMessage(t, out)

	assert.Equal(t, "end_turn", msg.StopReason)
	require.Len(t, msg.Content, 1)
	assert.Equal(t, text, msg.Content[0].Text)
}
