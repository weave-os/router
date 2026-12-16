package translate_test

import (
	"net/http/httptest"
	"strings"
	"testing"

	"weave-os/router/internal/translate"

	"github.com/tidwall/gjson"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type narrationBlock struct {
	kind string
	body string
}

func narrationBlocks(t *testing.T, out string) ([]narrationBlock, string) {
	t.Helper()
	var blocks []narrationBlock
	openBlock := int64(-1)
	stopReason := ""
	for _, line := range strings.Split(out, "\n") {
		data, ok := strings.CutPrefix(line, "data: ")
		if !ok {
			continue
		}
		idx := gjson.Get(data, "index").Int()
		switch gjson.Get(data, "type").String() {
		case "content_block_start":
			require.Equal(t, int64(-1), openBlock, "block %d starts while block %d is open", idx, openBlock)
			require.Equal(t, int64(len(blocks)), idx, "block indexes are sequential")
			openBlock = idx
			kind := gjson.Get(data, "content_block.type").String()
			if kind == "tool_use" {
				kind += ":" + gjson.Get(data, "content_block.name").String()
			}
			blocks = append(blocks, narrationBlock{kind: kind})
		case "content_block_delta":
			require.Equal(t, openBlock, idx, "delta for block %d while block %d is open", idx, openBlock)
			delta := gjson.Get(data, "delta")
			blocks[idx].body += delta.Get("text").String() + delta.Get("thinking").String() + delta.Get("partial_json").String()
		case "content_block_stop":
			require.Equal(t, openBlock, idx, "stop for block %d while block %d is open", idx, openBlock)
			openBlock = -1
		case "message_delta":
			require.Equal(t, int64(-1), openBlock, "message_delta while block %d is open", openBlock)
			stopReason = gjson.Get(data, "delta.stop_reason").String()
		}
	}
	return blocks, stopReason
}

func TestAnthropicSSETranslator_NarrationAfterToolCallKeepsOneBlockOpen(t *testing.T) {
	rec := httptest.NewRecorder()
	w := translate.NewAnthropicSSETranslator(rec, "client-model", nil)
	require.NoError(t, w.Prelude(true))
	feedChat(t, w,
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_a","function":{"name":"Bash","arguments":"{\"command\":"}}]},"finish_reason":null}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"go test ./...\"}"}}]},"finish_reason":null}]}`,
		`{"choices":[{"delta":{"reasoning_content":"Also check the config."},"finish_reason":null}]}`,
		`{"choices":[{"delta":{"content":"Running the tests now."},"finish_reason":null}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":1,"id":"call_b","function":{"name":"Read","arguments":"{\"file_path\":\"/tmp/config.yaml\"}"}}]},"finish_reason":"tool_calls"}]}`,
	)

	blocks, stopReason := narrationBlocks(t, rec.Body.String())
	require.Equal(t, []narrationBlock{
		{kind: "tool_use:Bash", body: `{"command":"go test ./..."}`},
		{kind: "tool_use:Read", body: `{"file_path":"/tmp/config.yaml"}`},
		{kind: "thinking", body: "Also check the config."},
		{kind: "text", body: "Running the tests now."},
	}, blocks)
	assert.Equal(t, "tool_use", stopReason)
}

func TestAnthropicSSETranslator_ToolUseStillOpensWhenItsNameArrives(t *testing.T) {
	rec := httptest.NewRecorder()
	w := translate.NewAnthropicSSETranslator(rec, "client-model", nil)
	require.NoError(t, w.Prelude(true))
	for _, frame := range []string{
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_a","function":{"name":"Bash","arguments":"{}"}}]},"finish_reason":null}]}`,
		`{"choices":[{"delta":{"content":"Running the tests now."},"finish_reason":null}]}`,
	} {
		_, err := w.Write([]byte("data: " + frame + "\n\n"))
		require.NoError(t, err)
	}
	assert.Contains(t, rec.Body.String(), `"type":"tool_use"`, "the first tool_use block reaches the client before the turn ends")
	assert.NotContains(t, rec.Body.String(), "Running the tests now.", "text after an open tool_use block is held until the turn ends")
}

func TestAnthropicSSETranslator_ThinkTagAfterToolCallKeepsOneBlockOpen(t *testing.T) {
	rec := httptest.NewRecorder()
	w := translate.NewAnthropicSSETranslator(rec, "client-model", nil).WithThinkTagReasoning(true)
	require.NoError(t, w.Prelude(true))
	feedChat(t, w,
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_a","function":{"name":"Bash","arguments":"{}"}}]},"finish_reason":null}]}`,
		`{"choices":[{"delta":{"content":"<think>check output</think>Done."},"finish_reason":"tool_calls"}]}`,
	)

	blocks, stopReason := narrationBlocks(t, rec.Body.String())
	require.Equal(t, []narrationBlock{
		{kind: "tool_use:Bash", body: `{}`},
		{kind: "thinking", body: "check output"},
		{kind: "text", body: "Done."},
	}, blocks)
	assert.Equal(t, "tool_use", stopReason)
}
