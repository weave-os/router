package translate

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"

	"weave-os/router/internal/usage"
)

func TestRequestEnvelope_StopSequences(t *testing.T) {
	ant, err := ParseAnthropic([]byte(`{"model":"claude-sonnet-5","max_tokens":64,"stop_sequences":["STOPHERE","","STOPHERE","</severity>"],"messages":[{"role":"user","content":"hi"}]}`))
	require.NoError(t, err)
	assert.Equal(t, []string{"STOPHERE", "</severity>"}, ant.StopSequences())

	oaiStr, err := ParseOpenAI([]byte(`{"model":"gpt-4.1","stop":"END","messages":[{"role":"user","content":"hi"}]}`))
	require.NoError(t, err)
	assert.Equal(t, []string{"END"}, oaiStr.StopSequences())

	oaiArr, err := ParseOpenAI([]byte(`{"model":"gpt-4.1","stop":["A","","B"],"messages":[{"role":"user","content":"hi"}]}`))
	require.NoError(t, err)
	assert.Equal(t, []string{"A", "B"}, oaiArr.StopSequences())
}

func TestStopSequenceMatcher_AllChunkSplitsMatchNonStreaming(t *testing.T) {
	cases := []struct {
		name      string
		text      string
		stops     []string
		wantOut   string
		wantMatch string
	}{
		{
			name:      "exact_match",
			text:      "one two STOPHERE three four",
			stops:     []string{"STOPHERE"},
			wantOut:   "one two ",
			wantMatch: "STOPHERE",
		},
		{
			name:      "false_alarm_prefix_then_continue",
			text:      "one two STOP! three four",
			stops:     []string{"STOPHERE"},
			wantOut:   "one two STOP! three four",
			wantMatch: "",
		},
		{
			name:      "partial_prefix_at_eof",
			text:      "one two STOP",
			stops:     []string{"STOPHERE"},
			wantOut:   "one two STOP",
			wantMatch: "",
		},
		{
			name:      "overlapping_longer_earlier_wins",
			text:      "XABCDY",
			stops:     []string{"BC", "ABCD"},
			wantOut:   "X",
			wantMatch: "ABCD",
		},
		{
			name:      "overlapping_earlier_prefix_fails_later_wins",
			text:      "XABCZ",
			stops:     []string{"BC", "ABCD"},
			wantOut:   "XA",
			wantMatch: "BC",
		},
		{
			name:      "overlapping_at_eof_falls_back_to_later_match",
			text:      "XABC",
			stops:     []string{"BC", "ABCD"},
			wantOut:   "XA",
			wantMatch: "BC",
		},
		{
			name:      "same_start_shortest_wins",
			text:      "hi END_NOW",
			stops:     []string{"END_NOW", "END"},
			wantOut:   "hi ",
			wantMatch: "END",
		},
		{
			name:      "whitespace_stop_sequence",
			text:      "hello\n\nHuman: follow up",
			stops:     []string{"\n\nHuman:"},
			wantOut:   "hello",
			wantMatch: "\n\nHuman:",
		},
		{
			name:      "immediate_stop_at_zero",
			text:      "</severity> extra",
			stops:     []string{"</severity>"},
			wantOut:   "",
			wantMatch: "</severity>",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			prefix, matched, ok := matchStopSequence(tc.text, tc.stops)
			assert.Equal(t, tc.wantOut, prefix)
			assert.Equal(t, tc.wantMatch, matched)
			assert.Equal(t, tc.wantMatch != "", ok)

			// 1-byte streaming chunks must match non-streaming exactly.
			m := newStopSequenceMatcher(tc.stops)
			var streamed strings.Builder
			for i := 0; i < len(tc.text); i++ {
				emit, _, hit := m.Feed(tc.text[i : i+1])
				streamed.WriteString(emit)
				if hit {
					break
				}
			}
			if m.Matched() == "" {
				rem, _, _ := m.Flush()
				streamed.WriteString(rem)
			}
			assert.Equal(t, tc.wantOut, streamed.String())
			assert.Equal(t, tc.wantMatch, m.Matched())
		})
	}
}

func TestOpenAIToAnthropicResponse_StopSequenceSkipsThinkingAndReportsMatch(t *testing.T) {
	body := []byte(`{
		"id": "chatcmpl_stop_1",
		"model": "deepseek/deepseek-v4.1-flash",
		"choices": [{
			"index": 0,
			"message": {
				"role": "assistant",
				"reasoning_content": "The user wants me to write: one two STOPHERE three four.",
				"content": "one two STOPHERE three four"
			},
			"finish_reason": "stop"
		}],
		"usage": {"prompt_tokens": 20, "completion_tokens": 30}
	}`)

	out, _, err := openAIToAnthropicResponse(body, "deepseek/deepseek-v4.1-flash", openAIAnthropicOptions{stopSequences: []string{"STOPHERE"}, clientInputScale: 1}, usage.ParseOpenAI(gjson.GetBytes(body, "usage")))
	require.NoError(t, err)

	assert.Equal(t, "stop_sequence", gjson.GetBytes(out, "stop_reason").String())
	assert.Equal(t, "STOPHERE", gjson.GetBytes(out, "stop_sequence").String())
	blocks := gjson.GetBytes(out, "content").Array()
	require.Len(t, blocks, 2)
	assert.Equal(t, "thinking", blocks[0].Get("type").String())
	assert.Contains(t, blocks[0].Get("thinking").String(), "STOPHERE", "reasoning must not be truncated by stop sequences")
	assert.Equal(t, "text", blocks[1].Get("type").String())
	assert.Equal(t, "one two ", blocks[1].Get("text").String())
}

func TestOpenAIToAnthropicResponse_ThinkTagReasoningUnaffectedByStopSequence(t *testing.T) {
	body := []byte(`{
		"id": "chatcmpl_think_1",
		"model": "xiaomi/mimo-v2.6-flash",
		"choices": [{
			"index": 0,
			"message": {
				"role": "assistant",
				"content": "<think>Need to emit one two STOPHERE three four</think>one two STOPHERE three four"
			},
			"finish_reason": "stop"
		}]
	}`)

	out, _, err := openAIToAnthropicResponse(body, "xiaomi/mimo-v2.6-flash", openAIAnthropicOptions{thinkTagReasoning: true, stopSequences: []string{"STOPHERE"}, clientInputScale: 1}, usage.Facts{})
	require.NoError(t, err)

	assert.Equal(t, "stop_sequence", gjson.GetBytes(out, "stop_reason").String())
	assert.Equal(t, "STOPHERE", gjson.GetBytes(out, "stop_sequence").String())
	assert.Equal(t, "Need to emit one two STOPHERE three four", gjson.GetBytes(out, "content.0.thinking").String())
	assert.Equal(t, "one two ", gjson.GetBytes(out, "content.1.text").String())
}

func TestAnthropicSSETranslator_StopSequenceStreaming(t *testing.T) {
	rec := httptest.NewRecorder()
	tr := NewAnthropicSSETranslator(rec, "deepseek/deepseek-v4.1-flash", nil).
		WithStopSequences([]string{"STOPHERE"})

	require.NoError(t, tr.Prelude(true))
	chunks := []string{
		`data: {"id":"c1","model":"deepseek/deepseek-v4.1-flash","choices":[{"index":0,"delta":{"reasoning_content":"Thinking about STOPHERE first."}}]}` + "\n\n",
		`data: {"id":"c1","model":"deepseek/deepseek-v4.1-flash","choices":[{"index":0,"delta":{"content":"one two ST"}}]}` + "\n\n",
		`data: {"id":"c1","model":"deepseek/deepseek-v4.1-flash","choices":[{"index":0,"delta":{"content":"OPH"}}]}` + "\n\n",
		`data: {"id":"c1","model":"deepseek/deepseek-v4.1-flash","choices":[{"index":0,"delta":{"content":"ERE three four"}}]}` + "\n\n",
		`data: {"id":"c1","model":"deepseek/deepseek-v4.1-flash","choices":[{"index":0,"delta":{"content":" trailing text"}}],"finish_reason":null}` + "\n\n",
		`data: {"id":"c1","model":"deepseek/deepseek-v4.1-flash","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}` + "\n\n",
		`data: {"id":"c1","model":"deepseek/deepseek-v4.1-flash","choices":[],"usage":{"prompt_tokens":15,"completion_tokens":25}}` + "\n\n",
		"data: [DONE]\n\n",
	}
	for _, c := range chunks {
		_, err := tr.Write([]byte(c))
		require.NoError(t, err)
	}
	require.NoError(t, tr.Finalize())

	thinking, text, stopReason, stopSeq, outTokens := parseAnthropicSSEOutcome(t, rec.Body.String())
	assert.Equal(t, "Thinking about STOPHERE first.", thinking)
	assert.Equal(t, "one two ", text)
	assert.Equal(t, "stop_sequence", stopReason)
	assert.Equal(t, "STOPHERE", stopSeq)
	assert.Equal(t, int64(25), outTokens)
	assert.Equal(t, "stop_sequence", tr.Summary().StopReason)
}

func TestResponsesToAnthropicResponse_StopSequenceSkipsReasoning(t *testing.T) {
	body := []byte(`{
		"id": "resp_stop_1",
		"model": "gpt-6-luna",
		"status": "completed",
		"output": [
			{"id": "rs_1", "type": "reasoning", "summary": [{"type": "summary_text", "text": "Plan includes STOPHERE"}]},
			{"id": "msg_1", "type": "message", "role": "assistant", "content": [{"type": "output_text", "text": "one two STOPHERE three four"}]},
			{"id": "fc_1", "type": "function_call", "call_id": "call_1", "name": "ping", "arguments": "{}"}
		],
		"usage": {"input_tokens": 12, "output_tokens": 18}
	}`)

	out, _, err := responsesToAnthropicResponse(body, "gpt-6-luna", "", nil, []string{"STOPHERE"}, usage.ParseOpenAI(gjson.GetBytes(body, "usage")), 1)
	require.NoError(t, err)

	assert.Equal(t, "stop_sequence", gjson.GetBytes(out, "stop_reason").String())
	assert.Equal(t, "STOPHERE", gjson.GetBytes(out, "stop_sequence").String())
	blocks := gjson.GetBytes(out, "content").Array()
	require.Len(t, blocks, 2, "trailing function_call after stop match must be dropped")
	assert.Equal(t, "thinking", blocks[0].Get("type").String())
	assert.Equal(t, "Plan includes STOPHERE", blocks[0].Get("thinking").String())
	assert.Equal(t, "text", blocks[1].Get("type").String())
	assert.Equal(t, "one two ", blocks[1].Get("text").String())
}

func TestResponsesToAnthropicWriter_StopSequenceStreaming(t *testing.T) {
	rec := httptest.NewRecorder()
	w := NewResponsesToAnthropicWriter(rec, "gpt-6-luna", nil).
		WithStopSequences([]string{"STOPHERE"})

	require.NoError(t, w.Prelude(true))
	events := []string{
		`event: response.reasoning_summary_text.delta` + "\n" + `data: {"type":"response.reasoning_summary_text.delta","output_index":0,"delta":"Considering STOPHERE"}` + "\n\n",
		`event: response.output_item.done` + "\n" + `data: {"type":"response.output_item.done","output_index":0,"item":{"id":"rs_1","type":"reasoning","summary":[{"type":"summary_text","text":"Considering STOPHERE"}]}}` + "\n\n",
		`event: response.output_text.delta` + "\n" + `data: {"type":"response.output_text.delta","output_index":1,"delta":"one two ST"}` + "\n\n",
		`event: response.output_text.delta` + "\n" + `data: {"type":"response.output_text.delta","output_index":1,"delta":"OPHERE three four"}` + "\n\n",
		`event: response.output_text.delta` + "\n" + `data: {"type":"response.output_text.delta","output_index":1,"delta":" ignored"}` + "\n\n",
		`event: response.output_item.done` + "\n" + `data: {"type":"response.output_item.done","output_index":1,"item":{"id":"msg_1","type":"message","content":[{"type":"output_text","text":"one two STOPHERE three four ignored"}]}}` + "\n\n",
		`event: response.completed` + "\n" + `data: {"type":"response.completed","response":{"id":"resp_1","model":"gpt-6-luna","status":"completed","output":[{"id":"msg_1","type":"message","content":[{"type":"output_text","text":"one two STOPHERE three four ignored"}]}],"usage":{"input_tokens":10,"output_tokens":22}}}` + "\n\n",
	}
	for _, ev := range events {
		_, err := w.Write([]byte(ev))
		require.NoError(t, err)
	}
	require.NoError(t, w.Finalize())

	thinking, text, stopReason, stopSeq, outTokens := parseAnthropicSSEOutcome(t, rec.Body.String())
	assert.Equal(t, "Considering STOPHERE", thinking)
	assert.Equal(t, "one two ", text)
	assert.Equal(t, "stop_sequence", stopReason)
	assert.Equal(t, "STOPHERE", stopSeq)
	assert.Equal(t, int64(22), outTokens)
	assert.Equal(t, "stop_sequence", w.Summary().StopReason)
}

func TestResponsesToAnthropicWriter_ImmediateStopAtZeroNotEmptyCompletion(t *testing.T) {
	// Non-streaming buffered path where stop sequence occurs at index 0.
	rec := httptest.NewRecorder()
	w := NewResponsesToAnthropicWriter(rec, "gpt-6-luna", nil).
		WithStopSequences([]string{"STOPHERE"})
	w.WriteHeader(http.StatusOK)
	_, err := w.Write([]byte("event: response.completed\n" +
		`data: {"type":"response.completed","response":{"id":"resp_imm","model":"gpt-6-luna","status":"completed","output":[{"id":"msg_1","type":"message","content":[{"type":"output_text","text":"STOPHERE tail"}]}],"usage":{"input_tokens":8,"output_tokens":4}}}` + "\n\n"))
	require.NoError(t, err)
	require.NoError(t, w.Finalize())

	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "stop_sequence", gjson.GetBytes(rec.Body.Bytes(), "stop_reason").String())
	assert.Equal(t, "STOPHERE", gjson.GetBytes(rec.Body.Bytes(), "stop_sequence").String())
}

func parseAnthropicSSEOutcome(t *testing.T, body string) (thinking, text, stopReason, stopSeq string, outputTokens int64) {
	t.Helper()
	var tb, xb strings.Builder
	for _, block := range strings.Split(body, "\n\n") {
		if strings.TrimSpace(block) == "" {
			continue
		}
		var dataLine string
		for _, line := range strings.Split(block, "\n") {
			if strings.HasPrefix(line, "data: ") {
				dataLine = strings.TrimPrefix(line, "data: ")
			}
		}
		if dataLine == "" {
			continue
		}
		ev := gjson.Parse(dataLine)
		switch ev.Get("type").String() {
		case "content_block_delta":
			switch ev.Get("delta.type").String() {
			case "thinking_delta":
				tb.WriteString(ev.Get("delta.thinking").String())
			case "text_delta":
				xb.WriteString(ev.Get("delta.text").String())
			}
		case "message_delta":
			stopReason = ev.Get("delta.stop_reason").String()
			if ss := ev.Get("delta.stop_sequence"); ss.Type == gjson.String {
				stopSeq = ss.Str
			}
			outputTokens = ev.Get("usage.output_tokens").Int()
		case "error":
			t.Fatalf("unexpected SSE error event: %s", fmt.Sprint(dataLine))
		}
	}
	return tb.String(), xb.String(), stopReason, stopSeq, outputTokens
}
