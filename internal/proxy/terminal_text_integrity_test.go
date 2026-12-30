package proxy_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"weave-os/router/internal/jsonpath"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/providers/openai"
	"weave-os/router/internal/router"
)

const terminalTextFirst = `{"id":"msg_a","type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"First item. "}]}`
const terminalTextSecond = `{"id":"msg_b","type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"Second item."}]}`
const terminalReasoning = `{"id":"rs_a","type":"reasoning","summary":[{"type":"summary_text","text":"Working."}]}`
const terminalTool = `{"id":"fc_a","type":"function_call","call_id":"call_fixture","name":"read_file","arguments":"{\"path\":\"fixture.txt\"}","status":"completed"}`

func TestResponsesTerminalText_RecoversTextFromTerminalSnapshot(t *testing.T) {
	for _, surface := range []string{"chat", "messages"} {
		for _, fixture := range []string{"terminal_only", "fully_streamed", "mixed_text", "mixed_reasoning", "open_reasoning", "open_tool"} {
			t.Run(surface+"/"+fixture, func(t *testing.T) {
				observeTerminalText(t, surface, fixture)
			})
		}
	}
}

func terminalTextFrames(fixture string) []string {
	items := terminalTextFirst + "," + terminalTextSecond
	frames := []string{`{"type":"response.created","response":{"id":"resp_fixture","status":"in_progress"}}`}
	switch fixture {
	case "fully_streamed", "mixed_text":
		frames = append(frames, `{"type":"response.output_text.delta","item_id":"msg_a","output_index":0,"content_index":0,"delta":"First item. "}`,
			`{"type":"response.output_item.done","output_index":0,"item":`+terminalTextFirst+`}`)
	case "mixed_reasoning", "open_reasoning":
		items = terminalReasoning + "," + terminalTextSecond
		frames = append(frames, `{"type":"response.reasoning_summary_text.delta","item_id":"rs_a","output_index":0,"summary_index":0,"delta":"Working."}`)
		if fixture == "mixed_reasoning" {
			frames = append(frames, `{"type":"response.output_item.done","output_index":0,"item":`+terminalReasoning+`}`)
		}
	case "open_tool":
		items = terminalTool + "," + terminalTextSecond
		frames = append(frames, `{"type":"response.output_item.added","output_index":0,"item":{"id":"fc_a","type":"function_call","call_id":"call_fixture","name":"read_file","arguments":"","status":"in_progress"}}`)
	}
	if fixture == "fully_streamed" {
		frames = append(frames, `{"type":"response.output_text.delta","item_id":"msg_b","output_index":1,"content_index":0,"delta":"Second item."}`,
			`{"type":"response.output_item.done","output_index":1,"item":`+terminalTextSecond+`}`)
	}
	return append(frames, `{"type":"response.completed","response":{"id":"resp_fixture","status":"completed","output":[`+items+`],"usage":{"input_tokens":40,"output_tokens":12}}}`)
}

func observeTerminalText(t *testing.T, surface, fixture string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var attempts, finalFrames atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		if r.URL.Path != "/v1/responses" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, frame := range terminalTextFrames(fixture) {
			if !flushResponsesFrame(w, frame) {
				return
			}
			if jsonpath.Get(frame, "type").String() == "response.completed" {
				finalFrames.Add(1)
			}
		}
	}))
	defer upstream.Close()
	adapter := openai.NewClientWithStallTimeouts("fixture", upstream.URL, time.Second, time.Second, time.Second)
	svc := makeProxyService(router.Decision{Provider: providers.ProviderOpenAI, Model: reasoningProgressModel},
		map[string]providers.Client{providers.ProviderOpenAI: adapter}).
		WithDeploymentKeyedProviders(map[string]struct{}{providers.ProviderOpenAI: {}})

	rec := httptest.NewRecorder()
	var err error
	if surface == "chat" {
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/chat/completions", strings.NewReader(chatToolTurnBody))
		err = svc.ProxyOpenAIChatCompletion(ctx, []byte(chatToolTurnBody), rec, req)
	} else {
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/messages", strings.NewReader(gatewayToolTurn))
		err = svc.ProxyMessages(ctx, []byte(gatewayToolTurn), rec, req)
	}
	require.NoError(t, err)
	got, end, usage := readTranslatedText(rec.Body.String(), surface)
	want := "First item. Second item."
	if fixture == "mixed_reasoning" || fixture == "open_reasoning" || fixture == "open_tool" {
		want = "Second item."
	}
	assert.EqualValues(t, 1, attempts.Load())
	assert.EqualValues(t, 1, finalFrames.Load())
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.True(t, end)
	assert.EqualValues(t, 12, usage)
	if surface == "messages" {
		blocks, valid := messagesBlockSequence(rec.Body.String())
		require.True(t, valid)
		wantBlocks := []string{"text", "text"}
		switch fixture {
		case "mixed_reasoning", "open_reasoning":
			wantBlocks[0] = "thinking"
		case "open_tool":
			wantBlocks[0] = "tool_use"
		}
		assert.Equal(t, wantBlocks, blocks)
	}
	assert.Equal(t, strings.Count(want, "First item."), strings.Count(got, "First item."))
	assert.Equal(t, 1, strings.Count(got, "Second item."))
	assert.True(t, strings.HasSuffix(got, want), "client text must end with the complete fixture answer")
	if fixture == "open_tool" {
		assert.Equal(t, 1, strings.Count(rec.Body.String(), `"path\":\"fixture.txt\"`))
		if surface == "messages" {
			assert.Equal(t, 1, strings.Count(rec.Body.String(), `"type":"tool_use","id":`))
		}
	}
}

func messagesBlockSequence(stream string) ([]string, bool) {
	open := int64(-1)
	var blocks []string
	for _, line := range strings.Split(stream, "\n") {
		data, ok := strings.CutPrefix(line, "data: ")
		if !ok {
			continue
		}
		index := jsonpath.Get(data, "index").Int()
		switch jsonpath.Get(data, "type").String() {
		case "content_block_start":
			if open != -1 || index != int64(len(blocks)) {
				return nil, false
			}
			blocks = append(blocks, jsonpath.Get(data, "content_block.type").String())
			open = index
		case "content_block_delta":
			if open != index {
				return nil, false
			}
		case "content_block_stop":
			if open != index {
				return nil, false
			}
			open = -1
		}
	}
	return blocks, open == -1
}

func readTranslatedText(stream, surface string) (string, bool, int64) {
	var text strings.Builder
	var done bool
	var tokens int64
	for _, line := range strings.Split(stream, "\n") {
		data, ok := strings.CutPrefix(line, "data: ")
		if !ok {
			continue
		}
		if surface == "chat" {
			if data == "[DONE]" {
				done = true
			}
			text.WriteString(jsonpath.Get(data, "choices.0.delta.content").String())
			if usage := jsonpath.Get(data, "usage.completion_tokens"); usage.Exists() {
				tokens = usage.Int()
			}
		} else {
			if jsonpath.Get(data, "type").String() == "message_stop" {
				done = true
			}
			if jsonpath.Get(data, "delta.type").String() == "text_delta" {
				text.WriteString(jsonpath.Get(data, "delta.text").String())
			}
			if usage := jsonpath.Get(data, "usage.output_tokens"); usage.Exists() {
				tokens = usage.Int()
			}
		}
	}
	return text.String(), done, tokens
}
