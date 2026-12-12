package translate

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"

	"weave-os/router/internal/translate/toolcheck"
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

	atLimit := make([]string, 0, maxStopSequenceCount)
	for i := 0; i < maxStopSequenceCount; i++ {
		atLimit = append(atLimit, fmt.Sprintf("STOP_%02d_%s", i, strings.Repeat("a", maxStopSequenceBytes-8)))
	}
	atLimitJSON, err := json.Marshal(atLimit)
	require.NoError(t, err)
	validMax, err := ParseAnthropic([]byte(`{"model":"claude-sonnet-5","max_tokens":64,"stop_sequences":` + string(atLimitJSON) + `,"messages":[{"role":"user","content":"hi"}]}`))
	require.NoError(t, err)
	assert.Equal(t, atLimit, validMax.StopSequences())

	tooMany := append(append([]string(nil), atLimit...), "EXTRA")
	tooManyJSON, err := json.Marshal(tooMany)
	require.NoError(t, err)
	_, err = ParseAnthropic([]byte(`{"model":"claude-sonnet-5","max_tokens":64,"stop_sequences":` + string(tooManyJSON) + `,"messages":[{"role":"user","content":"hi"}]}`))
	require.ErrorIs(t, err, ErrAnthropicStopSequencesInvalid)

	tooLongJSON, err := json.Marshal([]string{strings.Repeat("x", maxStopSequenceBytes+1)})
	require.NoError(t, err)
	_, err = ParseAnthropic([]byte(`{"model":"claude-sonnet-5","max_tokens":64,"stop_sequences":` + string(tooLongJSON) + `,"messages":[{"role":"user","content":"hi"}]}`))
	require.ErrorIs(t, err, ErrAnthropicStopSequencesInvalid)

	tooLongStrJSON, err := json.Marshal(strings.Repeat("y", maxStopSequenceBytes+1))
	require.NoError(t, err)
	_, err = ParseAnthropic([]byte(`{"model":"claude-sonnet-5","max_tokens":64,"stop_sequences":` + string(tooLongStrJSON) + `,"messages":[{"role":"user","content":"hi"}]}`))
	require.ErrorIs(t, err, ErrAnthropicStopSequencesInvalid)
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
		`data: {"id":"c1","model":"deepseek/deepseek-v4.1-flash","choices":[{"index":0,"delta":{"content":"ERE three four","tool_calls":[{"index":0,"id":"call_after","type":"function","function":{"name":"ping","arguments":"{}"}}]}}]}` + "\n\n",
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
	assert.Zero(t, tr.Summary().ToolUseBlocks, "tool calls in or after a stop-matching delta must not be emitted")
	assert.NotContains(t, rec.Body.String(), `"type":"tool_use"`)
	assertBalancedSSEBlocks(t, rec.Body.String())
}

func TestAnthropicSSETranslator_HeldStopPrefixFlushedInsideSingleBalancedBlock(t *testing.T) {
	t.Run("non_whitespace_partial_prefix", func(t *testing.T) {
		rec := httptest.NewRecorder()
		tr := NewAnthropicSSETranslator(rec, "gpt-4.1", nil).
			WithStopSequences([]string{"STOPHERE"})

		require.NoError(t, tr.Prelude(true))
		for _, c := range []string{
			`data: {"id":"c1","model":"gpt-4.1","choices":[{"index":0,"delta":{"content":"hello ST"}}]}` + "\n\n",
			`data: {"id":"c1","model":"gpt-4.1","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}` + "\n\n",
			"data: [DONE]\n\n",
		} {
			_, err := tr.Write([]byte(c))
			require.NoError(t, err)
		}
		require.NoError(t, tr.Finalize())

		_, text, stopReason, stopSeq, _ := parseAnthropicSSEOutcome(t, rec.Body.String())
		assert.Equal(t, "hello ST", text)
		assert.Equal(t, "end_turn", stopReason)
		assert.Empty(t, stopSeq)
		assert.Equal(t, 1, strings.Count(rec.Body.String(), `"type":"content_block_start"`), "held suffix must flush into the existing text block")
		assertBalancedSSEBlocks(t, rec.Body.String())
	})

	t.Run("whitespace_partial_prefix", func(t *testing.T) {
		rec := httptest.NewRecorder()
		tr := NewAnthropicSSETranslator(rec, "gpt-4.1", nil).
			WithStopSequences([]string{"\n\nHuman:"})

		require.NoError(t, tr.Prelude(true))
		for _, c := range []string{
			`data: {"id":"c1","model":"gpt-4.1","choices":[{"index":0,"delta":{"content":"hello\n"}}]}` + "\n\n",
			`data: {"id":"c1","model":"gpt-4.1","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}` + "\n\n",
			"data: [DONE]\n\n",
		} {
			_, err := tr.Write([]byte(c))
			require.NoError(t, err)
		}
		require.NoError(t, tr.Finalize())

		_, text, stopReason, stopSeq, _ := parseAnthropicSSEOutcome(t, rec.Body.String())
		assert.Equal(t, "hello\n", text)
		assert.Equal(t, "end_turn", stopReason)
		assert.Empty(t, stopSeq)
		assertBalancedSSEBlocks(t, rec.Body.String())
	})
}

func TestAnthropicSSETranslator_OpenToolBlockBeforeStopMatchClosedAndPromotedToToolUse(t *testing.T) {
	rec := httptest.NewRecorder()
	tr := NewAnthropicSSETranslator(rec, "gpt-4.1", nil).
		WithStopSequences([]string{"STOPHERE"})

	require.NoError(t, tr.Prelude(true))
	for _, c := range []string{
		`data: {"id":"c1","model":"gpt-4.1","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"ping","arguments":"{\"ok\":true}"}}]}}]}` + "\n\n",
		`data: {"id":"c1","model":"gpt-4.1","choices":[{"index":0,"delta":{"content":"done STOPHERE tail"}}]}` + "\n\n",
		`data: {"id":"c1","model":"gpt-4.1","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}` + "\n\n",
		"data: [DONE]\n\n",
	} {
		_, err := tr.Write([]byte(c))
		require.NoError(t, err)
	}
	require.NoError(t, tr.Finalize())

	_, text, stopReason, stopSeq, _ := parseAnthropicSSEOutcome(t, rec.Body.String())
	assert.Equal(t, "done ", text)
	assert.Equal(t, "tool_use", stopReason)
	assert.Empty(t, stopSeq)
	assert.Contains(t, rec.Body.String(), `"type":"tool_use"`)
	assert.Contains(t, rec.Body.String(), `"type":"input_json_delta"`)
	assertBalancedSSEBlocks(t, rec.Body.String())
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

func TestResponsesToAnthropicWriter_HeldOnlyPartialPrefixNotEmptyCompletion(t *testing.T) {
	rec := httptest.NewRecorder()
	w := NewResponsesToAnthropicWriter(rec, "gpt-6-luna", nil).
		WithStopSequences([]string{"STOPHERE"})

	require.NoError(t, w.Prelude(true))
	for _, ev := range []string{
		`event: response.output_text.delta` + "\n" + `data: {"type":"response.output_text.delta","output_index":0,"delta":"ST"}` + "\n\n",
		`event: response.completed` + "\n" + `data: {"type":"response.completed","response":{"id":"resp_st","model":"gpt-6-luna","status":"completed","usage":{"input_tokens":5,"output_tokens":1}}}` + "\n\n",
	} {
		_, err := w.Write([]byte(ev))
		require.NoError(t, err)
	}
	require.NoError(t, w.Finalize())

	_, text, stopReason, stopSeq, outTokens := parseAnthropicSSEOutcome(t, rec.Body.String())
	assert.Equal(t, "ST", text)
	assert.Equal(t, "end_turn", stopReason)
	assert.Empty(t, stopSeq)
	assert.Equal(t, int64(1), outTokens)
	assertBalancedSSEBlocks(t, rec.Body.String())
}

func TestResponsesToAnthropicResponse_SplitTextPartsAndPostStopToolValidation(t *testing.T) {
	validator := toolcheck.Compile([]byte(`[{"name":"ping","input_schema":{"type":"object","properties":{}}}]`))
	require.NotNil(t, validator)
	body := []byte(`{
		"id": "resp_split_1",
		"model": "gpt-6-luna",
		"status": "completed",
		"output": [
			{"id": "msg_1", "type": "message", "role": "assistant", "content": [
				{"type": "output_text", "text": "hello ST"},
				{"type": "output_text", "text": "OPHERE tail"}
			]},
			{"id": "fc_bad", "type": "function_call", "call_id": "call_bad", "name": "undeclared_tool", "arguments": "{bad"}
		],
		"usage": {"input_tokens": 10, "output_tokens": 8}
	}`)

	out, issues, err := responsesToAnthropicResponse(body, "gpt-6-luna", "", validator, []string{"STOPHERE"}, usage.ParseOpenAI(gjson.GetBytes(body, "usage")), 1)
	require.NoError(t, err)

	assert.Empty(t, issues, "post-stop discarded tool calls must not produce validation issues")
	assert.Equal(t, "stop_sequence", gjson.GetBytes(out, "stop_reason").String())
	assert.Equal(t, "STOPHERE", gjson.GetBytes(out, "stop_sequence").String())
	blocks := gjson.GetBytes(out, "content").Array()
	require.Len(t, blocks, 1)
	assert.Equal(t, "hello ", blocks[0].Get("text").String())
}

func TestResponsesToAnthropicResponse_ToolBeforeStopPromotesToToolUse(t *testing.T) {
	body := []byte(`{
		"id": "resp_tool_before_stop",
		"model": "gpt-6-luna",
		"status": "completed",
		"output": [
			{"id": "fc_1", "type": "function_call", "call_id": "call_1", "name": "ping", "arguments": "{}"},
			{"id": "msg_1", "type": "message", "role": "assistant", "content": [{"type": "output_text", "text": "done STOPHERE tail"}]}
		]
	}`)

	out, _, err := responsesToAnthropicResponse(body, "gpt-6-luna", "", nil, []string{"STOPHERE"}, usage.Facts{}, 1)
	require.NoError(t, err)

	assert.Equal(t, "tool_use", gjson.GetBytes(out, "stop_reason").String())
	assert.Equal(t, gjson.Null, gjson.GetBytes(out, "stop_sequence").Type)
	blocks := gjson.GetBytes(out, "content").Array()
	require.Len(t, blocks, 2)
	assert.Equal(t, "tool_use", blocks[0].Get("type").String())
	assert.Equal(t, "done ", blocks[1].Get("text").String())
}

func assertBalancedSSEBlocks(t *testing.T, body string) {
	t.Helper()
	open := make(map[int64]bool)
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
		case "content_block_start":
			idx := ev.Get("index").Int()
			assert.False(t, open[idx], "content block %d opened twice", idx)
			open[idx] = true
		case "content_block_stop":
			idx := ev.Get("index").Int()
			assert.True(t, open[idx], "content block %d stopped without start", idx)
			delete(open, idx)
		case "message_delta":
			assert.Empty(t, open, "all content blocks must be closed before message_delta")
		}
	}
	assert.Empty(t, open, "all content blocks must be closed by end of stream")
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
