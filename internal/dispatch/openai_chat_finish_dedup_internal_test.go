package dispatch

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type chatFinishDedupCase struct {
	name                   string
	body                   string
	wantFinishReasons      [][]string
	wantContents           []string
	wantUsagePromptTok     int64
	wantUsageCompletionTok int64
	wantUsageTotalTok      int64
	wantSubstrings         []string
	wantHasDone            bool
}

func chatFinishDedupCases() []chatFinishDedupCase {
	return []chatFinishDedupCase{
		{
			name: "deduplicates repeated stop finish_reason on trailing usage frame",
			body: strings.Join([]string{
				`data: {"id":"gen-1","choices":[{"index":0,"delta":{"content":"OK"},"finish_reason":null}]}`,
				`data: {"id":"gen-1","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
				`data: {"id":"gen-1","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":14,"completion_tokens":6,"total_tokens":20}}`,
				`data: [DONE]`,
			}, "\n\n") + "\n\n",
			wantFinishReasons:      [][]string{{""}, {"stop"}, {""}},
			wantContents:           []string{"OK"},
			wantUsagePromptTok:     14,
			wantUsageCompletionTok: 6,
			wantUsageTotalTok:      20,
			wantHasDone:            true,
		},
		{
			name: "deduplicates repeated tool_calls finish_reason with empty assistant delta",
			body: strings.Join([]string{
				`data: {"id":"gen-2","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"read","arguments":"{}"}}]},"finish_reason":null}]}`,
				`data: {"id":"gen-2","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
				`data: {"id":"gen-2","choices":[{"index":0,"delta":{"role":"assistant","content":""},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":22,"completion_tokens":9,"total_tokens":31}}`,
				`data: [DONE]`,
			}, "\n\n") + "\n\n",
			wantFinishReasons:      [][]string{{""}, {"tool_calls"}, {""}},
			wantUsagePromptTok:     22,
			wantUsageCompletionTok: 9,
			wantUsageTotalTok:      31,
			wantHasDone:            true,
		},
		{
			name: "tracks finished choice index independently when choice.index differs from array position",
			body: strings.Join([]string{
				`data: {"id":"gen-3","choices":[{"index":0,"delta":{"content":"a"},"finish_reason":null},{"index":1,"delta":{"content":"b"},"finish_reason":null}]}`,
				`data: {"id":"gen-3","choices":[{"index":1,"delta":{},"finish_reason":"stop"}]}`,
				`data: {"id":"gen-3","choices":[{"index":1,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":30,"completion_tokens":10,"total_tokens":40}}`,
				`data: {"id":"gen-3","choices":[{"index":0,"delta":{},"finish_reason":"length"}]}`,
				`data: [DONE]`,
			}, "\n\n") + "\n\n",
			wantFinishReasons:      [][]string{{"", ""}, {"stop"}, {""}, {"length"}},
			wantContents:           []string{"a", "b"},
			wantUsagePromptTok:     30,
			wantUsageCompletionTok: 10,
			wantUsageTotalTok:      40,
			wantHasDone:            true,
		},
		{
			name: "preserves standard OpenAI empty-choices usage trailer and keepalives",
			body: ": OPENROUTER PROCESSING\n\n" +
				`data: {"id":"gen-4","choices":[{"index":0,"delta":{"content":"hi"},"finish_reason":null}]}` + "\r\n\r\n" +
				`data: {"id":"gen-4","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}` + "\r\n\r\n" +
				`data: {"id":"gen-4","choices":[],"usage":{"prompt_tokens":8,"completion_tokens":2,"total_tokens":10}}` + "\r\n\r\n" +
				"data: [DONE]\r\n\r\n",
			wantFinishReasons:      [][]string{{""}, {"stop"}, {}},
			wantContents:           []string{"hi"},
			wantUsagePromptTok:     8,
			wantUsageCompletionTok: 2,
			wantUsageTotalTok:      10,
			wantSubstrings:         []string{": OPENROUTER PROCESSING\n\n"},
			wantHasDone:            true,
		},
		{
			name: "does not strip finish_reason when trailing chunk carries real text output",
			body: strings.Join([]string{
				`data: {"id":"gen-5","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
				`data: {"id":"gen-5","choices":[{"index":0,"delta":{"content":"late"},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":3,"total_tokens":8}}`,
				`data: [DONE]`,
			}, "\n\n") + "\n\n",
			wantFinishReasons:      [][]string{{"stop"}, {"stop"}},
			wantContents:           []string{"late"},
			wantUsagePromptTok:     5,
			wantUsageCompletionTok: 3,
			wantUsageTotalTok:      8,
			wantHasDone:            true,
		},
		{
			name: "does not strip finish_reason on repeated non-usage terminal frame",
			body: strings.Join([]string{
				`data: {"id":"gen-6","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
				`data: {"id":"gen-6","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
				`data: [DONE]`,
			}, "\n\n") + "\n\n",
			wantFinishReasons: [][]string{{"stop"}, {"stop"}},
			wantHasDone:       true,
		},
		{
			name: "does not strip finish_reason when trailing chunk carries legacy delta.function_call",
			body: strings.Join([]string{
				`data: {"id":"gen-7","choices":[{"index":0,"delta":{},"finish_reason":"function_call"}]}`,
				`data: {"id":"gen-7","choices":[{"index":0,"delta":{"function_call":{"name":"lookup","arguments":"{}"}},"finish_reason":"function_call"}],"usage":{"prompt_tokens":9,"completion_tokens":4,"total_tokens":13}}`,
				`data: [DONE]`,
			}, "\n\n") + "\n\n",
			wantFinishReasons:      [][]string{{"function_call"}, {"function_call"}},
			wantUsagePromptTok:     9,
			wantUsageCompletionTok: 4,
			wantUsageTotalTok:      13,
			wantHasDone:            true,
		},
		{
			name: "preserves preceding SSE comment identical to data payload while rewriting data line",
			body: strings.Join([]string{
				`data: {"id":"gen-8","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
				": {\"id\":\"gen-8\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":7,\"completion_tokens\":3,\"total_tokens\":10}}\ndata: {\"id\":\"gen-8\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":7,\"completion_tokens\":3,\"total_tokens\":10}}",
				`data: [DONE]`,
			}, "\n\n") + "\n\n",
			wantFinishReasons:      [][]string{{"stop"}, {""}},
			wantUsagePromptTok:     7,
			wantUsageCompletionTok: 3,
			wantUsageTotalTok:      10,
			wantSubstrings:         []string{": {\"id\":\"gen-8\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":7,\"completion_tokens\":3,\"total_tokens\":10}}\n"},
			wantHasDone:            true,
		},
	}
}

func TestStreamTerminalObserverDeduplicatesChatFinishReason(t *testing.T) {
	for _, tc := range chatFinishDedupCases() {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			o := NewStreamTerminalObserver(rec, NativeStreamOpenAIChat)
			for i := range len(tc.body) {
				_, err := o.Write([]byte{tc.body[i]})
				require.NoError(t, err)
			}
			require.NoError(t, o.StreamErr())

			gotBody := rec.Body.String()
			assert.Equal(t, tc.wantHasDone, strings.Contains(gotBody, "data: [DONE]"))
			for _, sub := range tc.wantSubstrings {
				assert.Contains(t, gotBody, sub)
			}

			gotChunks := parseSSEDataPayloads(gotBody)
			require.Len(t, gotChunks, len(tc.wantFinishReasons), "body=%s", gotBody)
			assertChatDedupChunks(t, tc, gotChunks)
		})
	}
}

func assertChatDedupChunks(t *testing.T, tc chatFinishDedupCase, gotChunks []string) {
	t.Helper()
	var gotContents []string
	var sawPrompt, sawCompletion, sawTotal int64
	for i, chunk := range gotChunks {
		assert.Equal(t, tc.wantFinishReasons[i], choiceFinishReasons(chunk), "chunk %d: %s", i, chunk)
		gjson.Get(chunk, "choices").ForEach(func(_, c gjson.Result) bool {
			if content := c.Get("delta.content").String(); content != "" {
				gotContents = append(gotContents, content)
			}
			return true
		})
		if pt := gjson.Get(chunk, "usage.prompt_tokens").Int(); pt > 0 {
			sawPrompt = pt
			sawCompletion = gjson.Get(chunk, "usage.completion_tokens").Int()
			sawTotal = gjson.Get(chunk, "usage.total_tokens").Int()
		}
	}
	assert.Equal(t, tc.wantContents, gotContents)
	assert.Equal(t, tc.wantUsagePromptTok, sawPrompt)
	assert.Equal(t, tc.wantUsageCompletionTok, sawCompletion)
	assert.Equal(t, tc.wantUsageTotalTok, sawTotal)
}

func TestStreamTerminalObserverOpenAIChatBoundsOversizedFrameAndResyncs(t *testing.T) {
	rec := httptest.NewRecorder()
	o := NewStreamTerminalObserver(rec, NativeStreamOpenAIChat)
	oversized := `data: {"id":"big","choices":[{"index":0,"delta":{"content":"` + strings.Repeat("x", streamCutCarryCap+2048) + `"},"finish_reason":null}]}`
	_, err := o.Write([]byte(oversized[:streamCutCarryCap+100]))
	require.NoError(t, err)
	assert.LessOrEqual(t, o.buf.Len(), streamCutCarryCap)

	rest := oversized[streamCutCarryCap+100:] + "\n\n" +
		`data: {"id":"big","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}` + "\n\n" +
		`data: {"id":"big","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}` + "\n\n" +
		"data: [DONE]\n\n"
	_, err = o.Write([]byte(rest))
	require.NoError(t, err)
	require.NoError(t, o.StreamErr())

	chunks := parseSSEDataPayloads(rec.Body.String())
	require.Len(t, chunks, 3)
	assert.Len(t, gjson.Get(chunks[0], "choices.0.delta.content").String(), streamCutCarryCap+2048)
	assert.Equal(t, []string{"stop"}, choiceFinishReasons(chunks[1]))
	assert.Equal(t, []string{""}, choiceFinishReasons(chunks[2]))
}

func TestStreamTerminalObserverOpenAIChatFlushPendingPreservesUndelimitedTail(t *testing.T) {
	rec := httptest.NewRecorder()
	o := NewStreamTerminalObserver(rec, NativeStreamOpenAIChat)
	tail := `data: {"id":"tail","choices":[{"index":0,"delta":{"content":"kept"},"finish_reason":"stop"}]}`
	_, err := o.Write([]byte(tail))
	require.NoError(t, err)
	assert.Empty(t, rec.Body.String())

	require.NoError(t, o.FlushPending())
	assert.Equal(t, tail, rec.Body.String())
	assert.NoError(t, o.StreamErr())
}

func TestStreamTerminalObserverOpenAIChatOverflowPreservesSplitDelimiter(t *testing.T) {
	cases := []struct {
		name  string
		head  string
		tail  string
		delim string
	}{
		{name: "LF split across overflow", head: "\n", tail: "\n", delim: "\n\n"},
		{name: "CRLF split after CR", head: "\r", tail: "\n\r\n", delim: "\r\n\r\n"},
		{name: "CRLF split after CRLF", head: "\r\n", tail: "\r\n", delim: "\r\n\r\n"},
		{name: "CRLF split after CRLFCR", head: "\r\n\r", tail: "\n", delim: "\r\n\r\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			o := NewStreamTerminalObserver(rec, NativeStreamOpenAIChat)
			oversized := `data: {"id":"split","choices":[{"index":0,"delta":{"content":"` + strings.Repeat("x", streamCutCarryCap+1024) + `"},"finish_reason":null}]}`

			_, err := o.Write([]byte(oversized + tc.head))
			require.NoError(t, err)
			assert.Equal(t, len(tc.head), o.buf.Len())

			next := tc.tail +
				`data: {"id":"split","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}` + tc.delim +
				`data: {"id":"split","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}` + tc.delim +
				"data: [DONE]" + tc.delim
			_, err = o.Write([]byte(next))
			require.NoError(t, err)
			require.NoError(t, o.StreamErr())

			chunks := parseSSEDataPayloads(rec.Body.String())
			require.Len(t, chunks, 3)
			assert.Equal(t, []string{"stop"}, choiceFinishReasons(chunks[1]))
			assert.Equal(t, []string{""}, choiceFinishReasons(chunks[2]))
			assert.Contains(t, rec.Body.String(), "data: [DONE]"+tc.delim)
		})
	}
}

func parseSSEDataPayloads(body string) []string {
	var payloads []string
	normalized := strings.ReplaceAll(body, "\r\n", "\n")
	for _, block := range strings.Split(normalized, "\n\n") {
		payloads = append(payloads, parseSSEBlockPayloads(block)...)
	}
	return payloads
}

func parseSSEBlockPayloads(block string) []string {
	var payloads []string
	for _, line := range strings.Split(block, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload != "" && payload != "[DONE]" {
			payloads = append(payloads, payload)
		}
	}
	return payloads
}

func choiceFinishReasons(chunk string) []string {
	reasons := []string{}
	gjson.Get(chunk, "choices").ForEach(func(_, c gjson.Result) bool {
		fr := c.Get("finish_reason")
		if fr.Type == gjson.Null {
			reasons = append(reasons, "")
		} else {
			reasons = append(reasons, fr.String())
		}
		return true
	})
	return reasons
}
