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
	name               string
	body               string
	wantFinishReasons  [][]string
	wantUsagePromptTok int64
	wantHasDone        bool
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
			wantFinishReasons:  [][]string{{""}, {"stop"}, {""}},
			wantUsagePromptTok: 14,
			wantHasDone:        true,
		},
		{
			name: "deduplicates repeated tool_calls finish_reason with empty assistant delta",
			body: strings.Join([]string{
				`data: {"id":"gen-2","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"read","arguments":"{}"}}]},"finish_reason":null}]}`,
				`data: {"id":"gen-2","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
				`data: {"id":"gen-2","choices":[{"index":0,"delta":{"role":"assistant","content":""},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":22,"completion_tokens":9,"total_tokens":31}}`,
				`data: [DONE]`,
			}, "\n\n") + "\n\n",
			wantFinishReasons:  [][]string{{""}, {"tool_calls"}, {""}},
			wantUsagePromptTok: 22,
			wantHasDone:        true,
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
			wantFinishReasons:  [][]string{{"", ""}, {"stop"}, {""}, {"length"}},
			wantUsagePromptTok: 30,
			wantHasDone:        true,
		},
		{
			name: "preserves standard OpenAI empty-choices usage trailer and keepalives",
			body: ": OPENROUTER PROCESSING\n\n" +
				`data: {"id":"gen-4","choices":[{"index":0,"delta":{"content":"hi"},"finish_reason":null}]}` + "\r\n\r\n" +
				`data: {"id":"gen-4","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}` + "\r\n\r\n" +
				`data: {"id":"gen-4","choices":[],"usage":{"prompt_tokens":8,"completion_tokens":2,"total_tokens":10}}` + "\r\n\r\n" +
				"data: [DONE]\r\n\r\n",
			wantFinishReasons:  [][]string{{""}, {"stop"}, {}},
			wantUsagePromptTok: 8,
			wantHasDone:        true,
		},
		{
			name: "does not strip finish_reason when trailing chunk carries real output",
			body: strings.Join([]string{
				`data: {"id":"gen-5","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
				`data: {"id":"gen-5","choices":[{"index":0,"delta":{"content":"late"},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":3,"total_tokens":8}}`,
				`data: [DONE]`,
			}, "\n\n") + "\n\n",
			wantFinishReasons:  [][]string{{"stop"}, {"stop"}},
			wantUsagePromptTok: 5,
			wantHasDone:        true,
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

			gotChunks := parseSSEDataPayloads(gotBody)
			require.Len(t, gotChunks, len(tc.wantFinishReasons), "body=%s", gotBody)

			var sawUsagePromptTok int64
			for i, chunk := range gotChunks {
				assert.Equal(t, tc.wantFinishReasons[i], choiceFinishReasons(chunk), "chunk %d: %s", i, chunk)
				if pt := gjson.Get(chunk, "usage.prompt_tokens").Int(); pt > 0 {
					sawUsagePromptTok = pt
				}
			}
			assert.Equal(t, tc.wantUsagePromptTok, sawUsagePromptTok)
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
