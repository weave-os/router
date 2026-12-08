package translate_test

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	"weave-os/router/internal/router"
	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

var openAISimpleConversation = []byte(`{
	"model": "gpt-4",
	"stream": true,
	"messages": [
		{"role": "system", "content": "You are a coding assistant."},
		{"role": "user", "content": "What is 2+2?"},
		{"role": "assistant", "content": "2+2 equals 4."},
		{"role": "user", "content": "Now what about 3+3?"}
	],
	"temperature": 0.7,
	"max_tokens": 1024
}`)

var openAIToolConversation = []byte(`{
	"model": "gpt-4",
	"stream": true,
	"messages": [
		{"role": "system", "content": "You are a coding assistant."},
		{"role": "user", "content": "Read the file main.go"},
		{"role": "assistant", "content": null, "tool_calls": [
			{"id": "call_abc", "type": "function", "function": {"name": "Read", "arguments": "{\"path\":\"main.go\"}"}}
		]},
		{"role": "tool", "tool_call_id": "call_abc", "content": "package main\n\nfunc main() {}"},
		{"role": "assistant", "content": "The file contains a basic main package."},
		{"role": "user", "content": "Now edit it to add a hello world print"}
	],
	"tools": [
		{"type": "function", "function": {"name": "Read", "description": "Read a file", "parameters": {"type": "object", "properties": {"path": {"type": "string"}}, "required": ["path"]}}},
		{"type": "function", "function": {"name": "Edit", "description": "Edit a file", "parameters": {"type": "object", "properties": {"path": {"type": "string"}, "old_string": {"type": "string"}, "new_string": {"type": "string"}}, "required": ["path", "old_string", "new_string"]}}}
	],
	"max_tokens": 4096,
	"temperature": 0.7
}`)

var openAIImageConversation = []byte(`{
	"model": "gpt-4",
	"messages": [
		{"role": "user", "content": [
			{"type": "text", "text": "What is in this image?"},
			{"type": "image_url", "image_url": {"url": "data:image/png;base64,iVBORw0KGgo="}}
		]}
	],
	"max_tokens": 512
}`)

var openAIMultipleSystemMessages = []byte(`{
	"model": "gpt-4",
	"messages": [
		{"role": "system", "content": "You follow strict formatting rules."},
		{"role": "system", "content": "Always respond in JSON."},
		{"role": "user", "content": "Give me a greeting."}
	],
	"max_tokens": 256
}`)

var openAIAssistantTextAndToolCalls = []byte(`{
	"model": "gpt-4",
	"messages": [
		{"role": "user", "content": "Search for recent PRs"},
		{"role": "assistant", "content": "Let me search for that.", "tool_calls": [
			{"id": "call_search", "type": "function", "function": {"name": "search_prs", "arguments": "{\"query\":\"recent\"}"}}
		]},
		{"role": "tool", "tool_call_id": "call_search", "content": "Found 3 PRs"},
		{"role": "user", "content": "Tell me about PR #1"}
	],
	"tools": [
		{"type": "function", "function": {"name": "search_prs", "description": "Search PRs", "parameters": {"type": "object", "properties": {"query": {"type": "string"}}, "required": ["query"]}}}
	],
	"max_tokens": 1024
}`)

// openAIAssistantArrayContentAndToolCalls mirrors openAIAssistantTextAndToolCalls
// but with assistant content as an OpenAI parts array (Cursor's shape); it must
// flatten to inner text, not serialize verbatim.
var openAIAssistantArrayContentAndToolCalls = []byte(`{
	"model": "gpt-4",
	"messages": [
		{"role": "user", "content": "Search for recent PRs"},
		{"role": "assistant", "content": [{"type": "text", "text": "Let me search for that."}], "tool_calls": [
			{"id": "call_search", "type": "function", "function": {"name": "search_prs", "arguments": "{\"query\":\"recent\"}"}}
		]},
		{"role": "tool", "tool_call_id": "call_search", "content": "Found 3 PRs"},
		{"role": "user", "content": "Tell me about PR #1"}
	],
	"tools": [
		{"type": "function", "function": {"name": "search_prs", "description": "Search PRs", "parameters": {"type": "object", "properties": {"query": {"type": "string"}}, "required": ["query"]}}}
	],
	"max_tokens": 1024
}`)

var openAIEmptyToolArgs = []byte(`{
	"model": "gpt-4",
	"messages": [
		{"role": "user", "content": "List the files"},
		{"role": "assistant", "content": null, "tool_calls": [
			{"id": "call_ls", "type": "function", "function": {"name": "ListFiles", "arguments": "{}"}}
		]},
		{"role": "tool", "tool_call_id": "call_ls", "content": "main.go\ngo.mod"}
	],
	"tools": [
		{"type": "function", "function": {"name": "ListFiles", "description": "List files", "parameters": {"type": "object", "properties": {}}}}
	],
	"max_tokens": 512
}`)

var openAINullToolResult = []byte(`{
	"model": "gpt-4",
	"messages": [
		{"role": "user", "content": "Run the command"},
		{"role": "assistant", "content": null, "tool_calls": [
			{"id": "call_run", "type": "function", "function": {"name": "Exec", "arguments": "{\"cmd\":\"ls\"}"}}
		]},
		{"role": "tool", "tool_call_id": "call_run", "content": null}
	],
	"tools": [
		{"type": "function", "function": {"name": "Exec", "description": "Run command", "parameters": {"type": "object", "properties": {"cmd": {"type": "string"}}, "required": ["cmd"]}}}
	],
	"max_tokens": 512
}`)

var anthropicSimpleConversation = []byte(`{
	"model": "claude-sonnet-4-20250514",
	"stream": true,
	"system": "You are a coding assistant.",
	"messages": [
		{"role": "user", "content": [{"type": "text", "text": "What is 2+2?"}]},
		{"role": "assistant", "content": [{"type": "text", "text": "2+2 equals 4."}]},
		{"role": "user", "content": [{"type": "text", "text": "Now what about 3+3?"}]}
	],
	"temperature": 0.7,
	"max_tokens": 1024
}`)

var anthropicToolConversation = []byte(`{
	"model": "claude-sonnet-4-20250514",
	"stream": true,
	"system": "You are a coding assistant.",
	"messages": [
		{"role": "user", "content": [{"type": "text", "text": "Read the file main.go"}]},
		{"role": "assistant", "content": [
			{"type": "text", "text": "I will read the file."},
			{"type": "tool_use", "id": "toolu_abc", "name": "Read", "input": {"path": "main.go"}}
		]},
		{"role": "user", "content": [
			{"type": "tool_result", "tool_use_id": "toolu_abc", "content": "package main\n\nfunc main() {}"}
		]},
		{"role": "assistant", "content": [{"type": "text", "text": "The file contains a basic main package."}]},
		{"role": "user", "content": [{"type": "text", "text": "Now edit it to add a hello world print"}]}
	],
	"tools": [
		{"name": "Read", "description": "Read a file", "input_schema": {"type": "object", "properties": {"path": {"type": "string"}}, "required": ["path"]}},
		{"name": "Edit", "description": "Edit a file", "input_schema": {"type": "object", "properties": {"path": {"type": "string"}, "old_string": {"type": "string"}, "new_string": {"type": "string"}}, "required": ["path", "old_string", "new_string"]}}
	],
	"max_tokens": 4096,
	"temperature": 0.7
}`)

var anthropicImageConversation = []byte(`{
	"model": "claude-sonnet-4-20250514",
	"messages": [
		{"role": "user", "content": [
			{"type": "text", "text": "What is in this image?"},
			{"type": "image", "source": {"type": "base64", "media_type": "image/png", "data": "iVBORw0KGgo="}}
		]}
	],
	"max_tokens": 512
}`)

var anthropicArraySystemConversation = []byte(`{
	"model": "claude-sonnet-4-20250514",
	"system": [
		{"type": "text", "text": "You follow strict formatting rules."},
		{"type": "text", "text": "Always respond in JSON."}
	],
	"messages": [
		{"role": "user", "content": [{"type": "text", "text": "Give me a greeting."}]}
	],
	"max_tokens": 256
}`)

var anthropicEmptyToolArgs = []byte(`{
	"model": "claude-sonnet-4-20250514",
	"messages": [
		{"role": "user", "content": [{"type": "text", "text": "List the files"}]},
		{"role": "assistant", "content": [
			{"type": "tool_use", "id": "toolu_ls", "name": "ListFiles", "input": {}}
		]},
		{"role": "user", "content": [
			{"type": "tool_result", "tool_use_id": "toolu_ls", "content": "main.go\ngo.mod"}
		]},
		{"role": "user", "content": [{"type": "text", "text": "Which is the entry point?"}]}
	],
	"tools": [
		{"name": "ListFiles", "description": "List files", "input_schema": {"type": "object", "properties": {}}}
	],
	"max_tokens": 512
}`)

func unmarshalBody(t *testing.T, body []byte) map[string]any {
	t.Helper()
	var out map[string]any
	require.NoError(t, json.Unmarshal(body, &out))
	return out
}

func getArray(t *testing.T, m map[string]any, key string) []any {
	t.Helper()
	v, ok := m[key]
	require.True(t, ok, "missing key %q", key)
	arr, ok := v.([]any)
	require.True(t, ok, "key %q is not an array", key)
	return arr
}

func getMap(t *testing.T, m map[string]any, key string) map[string]any {
	t.Helper()
	v, ok := m[key]
	require.True(t, ok, "missing key %q", key)
	out, ok := v.(map[string]any)
	require.True(t, ok, "key %q is not an object, got %T", key, v)
	return out
}

func msgAt(t *testing.T, msgs []any, i int) map[string]any {
	t.Helper()
	require.Greater(t, len(msgs), i, "messages[%d] out of range", i)
	m, ok := msgs[i].(map[string]any)
	require.True(t, ok, "messages[%d] is not an object", i)
	return m
}
func TestCrossFormat_OpenAIToAnthropic_SimpleText(t *testing.T) {
	env, err := translate.ParseOpenAI(openAISimpleConversation)
	require.NoError(t, err)

	prep, err := env.PrepareAnthropic(http.Header{}, translate.EmitOptions{TargetModel: "claude-sonnet-4-20250514"})
	require.NoError(t, err)

	doc := unmarshalBody(t, prep.Body)

	assert.Equal(t, "claude-sonnet-4-20250514", doc["model"])
	assert.Equal(t, true, doc["stream"])

	sys := getArray(t, doc, "system")
	require.Len(t, sys, 1)
	sysBlock := mustAs[map[string]any](t, sys[0])
	assert.Equal(t, "text", sysBlock["type"])
	assert.Equal(t, "You are a coding assistant.", sysBlock["text"])

	msgs := getArray(t, doc, "messages")
	require.Len(t, msgs, 3)

	u0 := msgAt(t, msgs, 0)
	assert.Equal(t, "user", u0["role"])
	assert.Equal(t, "What is 2+2?", u0["content"])

	a1 := msgAt(t, msgs, 1)
	assert.Equal(t, "assistant", a1["role"])
	assert.Equal(t, "2+2 equals 4.", a1["content"])

	u2 := msgAt(t, msgs, 2)
	assert.Equal(t, "user", u2["role"])
	// The final message's string content is promoted to a text block so it can
	// carry the injected prompt-cache breakpoint (see the cache-injection test).
	u2blocks := mustAs[[]any](t, u2["content"])
	require.Len(t, u2blocks, 1)
	assert.Equal(t, "Now what about 3+3?", mustAs[map[string]any](t, u2blocks[0])["text"])

	assert.InDelta(t, float64(0.7), doc["temperature"], 1e-9)
	assert.InDelta(t, float64(1024), doc["max_tokens"], 1e-9)
}

func TestCrossFormat_OpenAIToAnthropic_ToolConversation(t *testing.T) {
	env, err := translate.ParseOpenAI(openAIToolConversation)
	require.NoError(t, err)

	prep, err := env.PrepareAnthropic(http.Header{}, translate.EmitOptions{TargetModel: "claude-sonnet-4-20250514"})
	require.NoError(t, err)

	doc := unmarshalBody(t, prep.Body)

	tools := getArray(t, doc, "tools")
	require.Len(t, tools, 2)
	readTool := mustAs[map[string]any](t, tools[0])
	assert.Equal(t, "Read", readTool["name"])
	assert.Equal(t, "Read a file", readTool["description"])
	inputSchema := getMap(t, readTool, "input_schema")
	assert.Equal(t, "object", inputSchema["type"])
	assert.NotContains(t, readTool, "function", "Anthropic tools must not have a 'function' wrapper")

	msgs := getArray(t, doc, "messages")
	require.Len(t, msgs, 5)

	userMsg := msgAt(t, msgs, 0)
	assert.Equal(t, "user", userMsg["role"])

	assistantMsg := msgAt(t, msgs, 1)
	assert.Equal(t, "assistant", assistantMsg["role"])
	blocks := mustAs[[]any](t, assistantMsg["content"])
	require.Len(t, blocks, 1)
	toolUseBlock := mustAs[map[string]any](t, blocks[0])
	assert.Equal(t, "tool_use", toolUseBlock["type"])
	assert.Equal(t, "call_abc", toolUseBlock["id"])
	assert.Equal(t, "Read", toolUseBlock["name"])
	input := getMap(t, toolUseBlock, "input")
	assert.Equal(t, "main.go", input["path"])

	toolResultMsg := msgAt(t, msgs, 2)
	assert.Equal(t, "user", toolResultMsg["role"])
	resultBlocks := mustAs[[]any](t, toolResultMsg["content"])
	require.Len(t, resultBlocks, 1)
	resultBlock := mustAs[map[string]any](t, resultBlocks[0])
	assert.Equal(t, "tool_result", resultBlock["type"])
	assert.Equal(t, "call_abc", resultBlock["tool_use_id"])
	assert.Equal(t, "package main\n\nfunc main() {}", resultBlock["content"])

	assistantReply := msgAt(t, msgs, 3)
	assert.Equal(t, "assistant", assistantReply["role"])
	assert.Equal(t, "The file contains a basic main package.", assistantReply["content"])

	finalUser := msgAt(t, msgs, 4)
	assert.Equal(t, "user", finalUser["role"])
	// Final message string content is promoted to a text block carrying the
	// injected prompt-cache breakpoint (see the cache-injection test).
	finalBlocks := mustAs[[]any](t, finalUser["content"])
	require.Len(t, finalBlocks, 1)
	assert.Equal(t, "Now edit it to add a hello world print", mustAs[map[string]any](t, finalBlocks[0])["text"])
}

var openAICacheInjectionConversation = []byte(`{
	"model": "gpt-4",
	"messages": [
		{"role": "system", "content": "First system."},
		{"role": "system", "content": "Second system."},
		{"role": "user", "content": "First question."},
		{"role": "assistant", "content": "First answer."},
		{"role": "user", "content": "Second question."}
	],
	"max_tokens": 1024
}`)

var ephemeral = map[string]any{"type": "ephemeral"}

// TestCrossFormat_OpenAIToAnthropic_CacheControlInjection pins prompt-cache
// breakpoint injection: for clients that send no cache_control, the router
// marks only the last system block and the last block of the final message.
func TestCrossFormat_OpenAIToAnthropic_CacheControlInjection(t *testing.T) {
	env, err := translate.ParseOpenAI(openAICacheInjectionConversation)
	require.NoError(t, err)

	prep, err := env.PrepareAnthropic(http.Header{}, translate.EmitOptions{TargetModel: "claude-sonnet-4-20250514"})
	require.NoError(t, err)
	doc := unmarshalBody(t, prep.Body)

	// Only the LAST system block carries the breakpoint.
	sys := getArray(t, doc, "system")
	require.Len(t, sys, 2)
	assert.Nil(t, mustAs[map[string]any](t, sys[0])["cache_control"], "non-last system block must not be marked")
	assert.Equal(t, ephemeral, mustAs[map[string]any](t, sys[1])["cache_control"], "last system block must be marked")

	msgs := getArray(t, doc, "messages")
	require.Len(t, msgs, 3)

	// Non-last messages keep plain string content, unmarked.
	first := msgAt(t, msgs, 0)
	assert.Equal(t, "First question.", first["content"])

	// The final message's string content is promoted to a single text block
	// carrying the breakpoint.
	last := msgAt(t, msgs, 2)
	lastBlocks := mustAs[[]any](t, last["content"])
	require.Len(t, lastBlocks, 1)
	lastBlock := mustAs[map[string]any](t, lastBlocks[0])
	assert.Equal(t, "text", lastBlock["type"])
	assert.Equal(t, "Second question.", lastBlock["text"])
	assert.Equal(t, ephemeral, lastBlock["cache_control"])
}

var openAICacheInjectionToolResultLast = []byte(`{
	"model": "gpt-4",
	"messages": [
		{"role": "user", "content": "Read it"},
		{"role": "assistant", "content": null, "tool_calls": [
			{"id": "call_1", "type": "function", "function": {"name": "Read", "arguments": "{}"}}
		]},
		{"role": "tool", "tool_call_id": "call_1", "content": "file contents"}
	],
	"max_tokens": 1024
}`)

// TestCrossFormat_OpenAIToAnthropic_CacheControlArrayLastBlock covers the case
// where the final message already has array content (a tool_result batch): the
// breakpoint attaches to the last block in place, without promotion.
func TestCrossFormat_OpenAIToAnthropic_CacheControlArrayLastBlock(t *testing.T) {
	env, err := translate.ParseOpenAI(openAICacheInjectionToolResultLast)
	require.NoError(t, err)

	prep, err := env.PrepareAnthropic(http.Header{}, translate.EmitOptions{TargetModel: "claude-sonnet-4-20250514"})
	require.NoError(t, err)
	doc := unmarshalBody(t, prep.Body)

	msgs := getArray(t, doc, "messages")
	last := msgAt(t, msgs, len(msgs)-1)
	blocks := mustAs[[]any](t, last["content"])
	require.NotEmpty(t, blocks)
	lastBlock := mustAs[map[string]any](t, blocks[len(blocks)-1])
	assert.Equal(t, "tool_result", lastBlock["type"], "last block stays a tool_result")
	assert.Equal(t, "file contents", lastBlock["content"])
	assert.Equal(t, ephemeral, lastBlock["cache_control"], "breakpoint attaches to the existing last block")
}

func TestCrossFormat_OpenAIToAnthropic_Image(t *testing.T) {
	env, err := translate.ParseOpenAI(openAIImageConversation)
	require.NoError(t, err)

	prep, err := env.PrepareAnthropic(http.Header{}, translate.EmitOptions{TargetModel: "claude-sonnet-4-20250514"})
	require.NoError(t, err)

	doc := unmarshalBody(t, prep.Body)
	msgs := getArray(t, doc, "messages")
	require.Len(t, msgs, 1)

	userMsg := msgAt(t, msgs, 0)
	content := mustAs[[]any](t, userMsg["content"])
	require.Len(t, content, 2)

	textBlock := mustAs[map[string]any](t, content[0])
	assert.Equal(t, "text", textBlock["type"])
	assert.Equal(t, "What is in this image?", textBlock["text"])

	imgBlock := mustAs[map[string]any](t, content[1])
	assert.Equal(t, "image", imgBlock["type"])
	src := getMap(t, imgBlock, "source")
	assert.Equal(t, "base64", src["type"])
	assert.Equal(t, "image/png", src["media_type"])
	assert.Equal(t, "iVBORw0KGgo=", src["data"])
}

func TestCrossFormat_OpenAIToAnthropic_MultipleSystemMessages(t *testing.T) {
	env, err := translate.ParseOpenAI(openAIMultipleSystemMessages)
	require.NoError(t, err)

	prep, err := env.PrepareAnthropic(http.Header{}, translate.EmitOptions{TargetModel: "claude-sonnet-4-20250514"})
	require.NoError(t, err)

	doc := unmarshalBody(t, prep.Body)
	sys := getArray(t, doc, "system")
	require.Len(t, sys, 2, "both system messages must become blocks")
	assert.Equal(t, "You follow strict formatting rules.", mustAs[map[string]any](t, sys[0])["text"])
	assert.Equal(t, "Always respond in JSON.", mustAs[map[string]any](t, sys[1])["text"])

	msgs := getArray(t, doc, "messages")
	require.Len(t, msgs, 1)
	assert.Equal(t, "user", msgAt(t, msgs, 0)["role"])
}

func TestCrossFormat_OpenAIToAnthropic_MidConversationSystemMessageDemotedInPlace(t *testing.T) {
	// Mid-conversation system messages are demoted in place; hoisting would shift the cached prefix.
	body := []byte(`{"model":"gpt-4","messages":[{"role":"system","content":"rules"},{"role":"user","content":"hi"},{"role":"assistant","content":"ok"},{"role":"system","content":"be terse"}]}`)
	env, err := translate.ParseOpenAI(body)
	require.NoError(t, err)

	prep, err := env.PrepareAnthropic(http.Header{}, translate.EmitOptions{TargetModel: "claude-sonnet-4-20250514"})
	require.NoError(t, err)

	doc := unmarshalBody(t, prep.Body)
	sys := getArray(t, doc, "system")
	require.Len(t, sys, 1, "only the leading system message is hoisted")
	assert.Equal(t, "rules", mustAs[map[string]any](t, sys[0])["text"])

	msgs := getArray(t, doc, "messages")
	require.Len(t, msgs, 3)
	last := msgAt(t, msgs, 2)
	assert.Equal(t, "user", last["role"])
	blocks, _ := last["content"].([]any)
	require.Len(t, blocks, 1)
	assert.Equal(t, "be terse", mustAs[map[string]any](t, blocks[0])["text"])
}

func TestCrossFormat_OpenAIToAnthropic_AssistantTextAndToolCalls(t *testing.T) {
	env, err := translate.ParseOpenAI(openAIAssistantTextAndToolCalls)
	require.NoError(t, err)

	prep, err := env.PrepareAnthropic(http.Header{}, translate.EmitOptions{TargetModel: "claude-sonnet-4-20250514"})
	require.NoError(t, err)

	doc := unmarshalBody(t, prep.Body)
	msgs := getArray(t, doc, "messages")

	assistantMsg := msgAt(t, msgs, 1)
	assert.Equal(t, "assistant", assistantMsg["role"])
	blocks := mustAs[[]any](t, assistantMsg["content"])
	require.Len(t, blocks, 2, "text block + tool_use block")
	textBlock := mustAs[map[string]any](t, blocks[0])
	assert.Equal(t, "text", textBlock["type"])
	assert.Equal(t, "Let me search for that.", textBlock["text"])
	toolBlock := mustAs[map[string]any](t, blocks[1])
	assert.Equal(t, "tool_use", toolBlock["type"])
	assert.Equal(t, "search_prs", toolBlock["name"])
}

// TestCrossFormat_OpenAIToAnthropic_AssistantArrayContentAndToolCalls guards a
// regression: an assistant message with tool_calls plus parts-array content
// (Cursor's shape) got serialized verbatim via gjson .String(), producing a
// stringified block that compounded into nested garbage each agentic turn.
func TestCrossFormat_OpenAIToAnthropic_AssistantArrayContentAndToolCalls(t *testing.T) {
	env, err := translate.ParseOpenAI(openAIAssistantArrayContentAndToolCalls)
	require.NoError(t, err)

	prep, err := env.PrepareAnthropic(http.Header{}, translate.EmitOptions{TargetModel: "claude-sonnet-4-20250514"})
	require.NoError(t, err)

	doc := unmarshalBody(t, prep.Body)
	msgs := getArray(t, doc, "messages")

	assistantMsg := msgAt(t, msgs, 1)
	assert.Equal(t, "assistant", assistantMsg["role"])
	blocks := mustAs[[]any](t, assistantMsg["content"])
	require.Len(t, blocks, 2, "text block + tool_use block")
	textBlock := mustAs[map[string]any](t, blocks[0])
	assert.Equal(t, "text", textBlock["type"])
	// Must flatten to the inner text, not the serialized parts array.
	assert.Equal(t, "Let me search for that.", textBlock["text"])
	assert.NotContains(t, mustAs[string](t, textBlock["text"]), `"type":"text"`,
		"parts array must not be serialized verbatim into the text block")
	toolBlock := mustAs[map[string]any](t, blocks[1])
	assert.Equal(t, "tool_use", toolBlock["type"])
	assert.Equal(t, "search_prs", toolBlock["name"])
}

func TestCrossFormat_OpenAIToAnthropic_EmptyToolArgs(t *testing.T) {
	env, err := translate.ParseOpenAI(openAIEmptyToolArgs)
	require.NoError(t, err)

	prep, err := env.PrepareAnthropic(http.Header{}, translate.EmitOptions{TargetModel: "claude-sonnet-4-20250514"})
	require.NoError(t, err)

	doc := unmarshalBody(t, prep.Body)
	msgs := getArray(t, doc, "messages")

	assistantMsg := msgAt(t, msgs, 1)
	blocks := mustAs[[]any](t, assistantMsg["content"])
	require.Len(t, blocks, 1)
	toolBlock := mustAs[map[string]any](t, blocks[0])
	assert.Equal(t, "tool_use", toolBlock["type"])
	input, ok := toolBlock["input"].(map[string]any)
	require.True(t, ok, "input must be a JSON object, not a string")
	assert.Empty(t, input, "empty args must produce empty input object")
}

func TestCrossFormat_OpenAIToAnthropic_NullToolResult(t *testing.T) {
	env, err := translate.ParseOpenAI(openAINullToolResult)
	require.NoError(t, err)

	prep, err := env.PrepareAnthropic(http.Header{}, translate.EmitOptions{TargetModel: "claude-sonnet-4-20250514"})
	require.NoError(t, err)

	doc := unmarshalBody(t, prep.Body)
	msgs := getArray(t, doc, "messages")

	toolResultMsg := msgAt(t, msgs, 2)
	blocks := mustAs[[]any](t, toolResultMsg["content"])
	require.Len(t, blocks, 1)
	block := mustAs[map[string]any](t, blocks[0])
	assert.Equal(t, "tool_result", block["type"])
	assert.Empty(t, mustAs[string](t, block["content"]), "null tool content must become empty string")
}
func TestCrossFormat_OpenAIToGemini_SimpleText(t *testing.T) {
	env, err := translate.ParseOpenAI(openAISimpleConversation)
	require.NoError(t, err)

	prep, err := env.PrepareGemini(http.Header{}, translate.EmitOptions{TargetModel: "gemini-2.5-pro"})
	require.NoError(t, err)

	doc := unmarshalBody(t, prep.Body)

	assert.NotContains(t, doc, "model", "Gemini body must not carry a top-level model field")
	assert.NotContains(t, doc, "stream", "Gemini body must not carry a top-level stream field")

	sys := getMap(t, doc, "systemInstruction")
	parts := mustAs[[]any](t, sys["parts"])
	require.Len(t, parts, 1)
	assert.Equal(t, "You are a coding assistant.", mustAs[map[string]any](t, parts[0])["text"])

	contents := getArray(t, doc, "contents")
	require.Len(t, contents, 3)

	u0 := msgAt(t, contents, 0)
	assert.Equal(t, "user", u0["role"])
	u0Parts := mustAs[[]any](t, u0["parts"])
	assert.Equal(t, "What is 2+2?", mustAs[map[string]any](t, u0Parts[0])["text"])

	m1 := msgAt(t, contents, 1)
	assert.Equal(t, "model", m1["role"])
	m1Parts := mustAs[[]any](t, m1["parts"])
	assert.Equal(t, "2+2 equals 4.", mustAs[map[string]any](t, m1Parts[0])["text"])

	u2 := msgAt(t, contents, 2)
	assert.Equal(t, "user", u2["role"])
	u2Parts := mustAs[[]any](t, u2["parts"])
	assert.Equal(t, "Now what about 3+3?", mustAs[map[string]any](t, u2Parts[0])["text"])

	genConf := getMap(t, doc, "generationConfig")
	assert.InDelta(t, float64(0.7), genConf["temperature"], 1e-9)
	// 2.5 Pro thinks by default, so the 1024 budget is floored for reasoning headroom.
	assert.InDelta(t, float64(16000), genConf["maxOutputTokens"], 1e-9)

	assert.Equal(t, "true", prep.Headers.Get(translate.GeminiStreamHintHeader))
}

func TestCrossFormat_OpenAIToGemini_ToolConversation(t *testing.T) {
	env, err := translate.ParseOpenAI(openAIToolConversation)
	require.NoError(t, err)

	prep, err := env.PrepareGemini(http.Header{}, translate.EmitOptions{TargetModel: "gemini-2.5-pro"})
	require.NoError(t, err)

	doc := unmarshalBody(t, prep.Body)

	tools := getArray(t, doc, "tools")
	require.Len(t, tools, 1)
	toolWrapper := mustAs[map[string]any](t, tools[0])
	decls := mustAs[[]any](t, toolWrapper["functionDeclarations"])
	require.Len(t, decls, 2)
	readDecl := mustAs[map[string]any](t, decls[0])
	assert.Equal(t, "Read", readDecl["name"])
	assert.Equal(t, "Read a file", readDecl["description"])
	assert.NotNil(t, readDecl["parameters"])

	contents := getArray(t, doc, "contents")
	require.Len(t, contents, 5)

	modelFuncCall := msgAt(t, contents, 1)
	assert.Equal(t, "model", modelFuncCall["role"])
	modelParts := mustAs[[]any](t, modelFuncCall["parts"])
	require.Len(t, modelParts, 1)
	fc := mustAs[map[string]any](t, mustAs[map[string]any](t, modelParts[0])["functionCall"])
	assert.Equal(t, "Read", fc["name"])
	args := mustAs[map[string]any](t, fc["args"])
	assert.Equal(t, "main.go", args["path"])

	toolResponse := msgAt(t, contents, 2)
	assert.Equal(t, "user", toolResponse["role"])
	trParts := mustAs[[]any](t, toolResponse["parts"])
	fr := mustAs[map[string]any](t, mustAs[map[string]any](t, trParts[0])["functionResponse"])
	assert.Equal(t, "Read", fr["name"])
	result := mustAs[map[string]any](t, fr["response"])
	assert.Equal(t, "package main\n\nfunc main() {}", result["result"])
}

// Gemini 3.x history is never rewritten to hide missing signatures.
func TestCrossFormat_OpenAIToGemini_RejectsSigLessToolsForGemini3x(t *testing.T) {
	env, err := translate.ParseOpenAI(openAIToolConversation)
	require.NoError(t, err)

	_, err = env.PrepareGemini(http.Header{}, translate.EmitOptions{TargetModel: "gemini-3.1-pro-preview"})
	require.ErrorIs(t, err, translate.ErrGeminiUnsignedToolHistory)
}

func TestCrossFormat_OpenAIToGemini_RejectsMultiToolUnsignedHistory(t *testing.T) {
	body := []byte(`{
		"model":"gpt-5",
		"messages":[
			{"role":"user","content":"do two things"},
			{"role":"assistant","content":null,"tool_calls":[
				{"id":"call_a","type":"function","function":{"name":"Bash","arguments":"{\"cmd\":\"ls\"}"}},
				{"id":"call_b","type":"function","function":{"name":"Read","arguments":"{\"path\":\"x\"}"}}
			]},
			{"role":"tool","tool_call_id":"call_a","content":"ok-a"},
			{"role":"tool","tool_call_id":"call_b","content":"ok-b"},
			{"role":"user","content":"thanks"}
		]
	}`)
	env, err := translate.ParseOpenAI(body)
	require.NoError(t, err)

	_, err = env.PrepareGemini(http.Header{}, translate.EmitOptions{TargetModel: "gemini-3.1-pro-preview"})
	require.ErrorIs(t, err, translate.ErrGeminiUnsignedToolHistory)
}

// Gemini 2.x accepts sig-less tool calls, so the drop guard must NOT fire
// there — same OpenAI fixture, different target model.
func TestCrossFormat_OpenAIToGemini_KeepsToolsForGemini2x(t *testing.T) {
	env, err := translate.ParseOpenAI(openAIToolConversation)
	require.NoError(t, err)

	prep, err := env.PrepareGemini(http.Header{}, translate.EmitOptions{TargetModel: "gemini-2.5-pro"})
	require.NoError(t, err)

	doc := unmarshalBody(t, prep.Body)
	contents := getArray(t, doc, "contents")

	var hasFunctionCall, hasFunctionResponse bool
	for _, c := range contents {
		parts, _ := mustAs[map[string]any](t, c)["parts"].([]any)
		for _, p := range parts {
			pmap := mustAs[map[string]any](t, p)
			if pmap["functionCall"] != nil {
				hasFunctionCall = true
			}
			if pmap["functionResponse"] != nil {
				hasFunctionResponse = true
			}
		}
	}
	assert.True(t, hasFunctionCall, "Gemini 2.x must still receive functionCall parts")
	assert.True(t, hasFunctionResponse, "Gemini 2.x must still receive functionResponse parts")
}

func TestCrossFormat_OpenAIToGemini_Image(t *testing.T) {
	openAIBase64Body := []byte(`{
		"model": "gpt-4",
		"messages": [
			{"role": "user", "content": [
				{"type": "text", "text": "What is in this image?"},
				{"type": "image_url", "image_url": {"url": "data:image/png;base64,iVBORw0KGgo="}}
			]}
		],
		"max_tokens": 512
	}`)

	env, err := translate.ParseOpenAI(openAIBase64Body)
	require.NoError(t, err)

	prep, err := env.PrepareGemini(http.Header{}, translate.EmitOptions{TargetModel: "gemini-2.5-pro"})
	require.NoError(t, err)

	doc := unmarshalBody(t, prep.Body)
	contents := getArray(t, doc, "contents")
	require.Len(t, contents, 1)

	userMsg := msgAt(t, contents, 0)
	parts := mustAs[[]any](t, userMsg["parts"])
	require.Len(t, parts, 2)

	textPart := mustAs[map[string]any](t, parts[0])
	assert.Equal(t, "What is in this image?", textPart["text"])

	imgPart := mustAs[map[string]any](t, parts[1])
	inlineData := getMap(t, imgPart, "inlineData")
	assert.Equal(t, "image/png", inlineData["mimeType"])
	assert.Equal(t, "iVBORw0KGgo=", inlineData["data"])
}

func TestCrossFormat_OpenAIToGemini_MultipleSystemMessagesConcatenated(t *testing.T) {
	env, err := translate.ParseOpenAI(openAIMultipleSystemMessages)
	require.NoError(t, err)

	prep, err := env.PrepareGemini(http.Header{}, translate.EmitOptions{TargetModel: "gemini-2.5-pro"})
	require.NoError(t, err)

	doc := unmarshalBody(t, prep.Body)
	sys := getMap(t, doc, "systemInstruction")
	parts := mustAs[[]any](t, sys["parts"])
	require.Len(t, parts, 1)
	text := mustAs[string](t, mustAs[map[string]any](t, parts[0])["text"])
	assert.Equal(t, "You follow strict formatting rules.\nAlways respond in JSON.", text)
}

func TestCrossFormat_OpenAIToGemini_EmptyToolArgs(t *testing.T) {
	env, err := translate.ParseOpenAI(openAIEmptyToolArgs)
	require.NoError(t, err)

	prep, err := env.PrepareGemini(http.Header{}, translate.EmitOptions{TargetModel: "gemini-2.5-pro"})
	require.NoError(t, err)

	doc := unmarshalBody(t, prep.Body)
	contents := getArray(t, doc, "contents")

	modelTurn := msgAt(t, contents, 1)
	parts := mustAs[[]any](t, modelTurn["parts"])
	require.Len(t, parts, 1)
	fc := mustAs[map[string]any](t, mustAs[map[string]any](t, parts[0])["functionCall"])
	assert.Equal(t, "ListFiles", fc["name"])
	args, ok := fc["args"].(map[string]any)
	require.True(t, ok, "args must be an object even when empty")
	assert.Empty(t, args)
}
func TestCrossFormat_AnthropicToOpenAI_SimpleText(t *testing.T) {
	env, err := translate.ParseAnthropic(anthropicSimpleConversation)
	require.NoError(t, err)

	prep, err := env.PrepareOpenAI(http.Header{}, translate.EmitOptions{
		TargetModel:    "gpt-4",
		TargetProvider: "openai",
	})
	require.NoError(t, err)

	doc := unmarshalBody(t, prep.Body)

	assert.Equal(t, "gpt-4", doc["model"])
	assert.Equal(t, true, doc["stream"])

	msgs := getArray(t, doc, "messages")
	require.Len(t, msgs, 4)

	sysMsg := msgAt(t, msgs, 0)
	assert.Equal(t, "system", sysMsg["role"])
	assert.Equal(t, "You are a coding assistant.", sysMsg["content"])

	u1 := msgAt(t, msgs, 1)
	assert.Equal(t, "user", u1["role"])
	assert.Equal(t, "What is 2+2?", u1["content"])

	a2 := msgAt(t, msgs, 2)
	assert.Equal(t, "assistant", a2["role"])
	assert.Equal(t, "2+2 equals 4.", a2["content"])

	u3 := msgAt(t, msgs, 3)
	assert.Equal(t, "user", u3["role"])
	assert.Equal(t, "Now what about 3+3?", u3["content"])

	assert.InDelta(t, float64(0.7), doc["temperature"], 1e-9)
}

func TestCrossFormat_AnthropicToOpenAI_ToolConversation(t *testing.T) {
	env, err := translate.ParseAnthropic(anthropicToolConversation)
	require.NoError(t, err)

	prep, err := env.PrepareOpenAI(http.Header{}, translate.EmitOptions{
		TargetModel:    "gpt-4",
		TargetProvider: "openai",
	})
	require.NoError(t, err)

	doc := unmarshalBody(t, prep.Body)

	tools := getArray(t, doc, "tools")
	require.Len(t, tools, 2)
	readTool := mustAs[map[string]any](t, tools[0])
	assert.Equal(t, "function", readTool["type"])
	fn := getMap(t, readTool, "function")
	assert.Equal(t, "Read", fn["name"])
	assert.Equal(t, "Read a file", fn["description"])
	params := getMap(t, fn, "parameters")
	assert.Equal(t, "object", params["type"])
	assert.NotContains(t, fn, "input_schema", "OpenAI tools must use 'parameters', not 'input_schema'")

	msgs := getArray(t, doc, "messages")
	require.Len(t, msgs, 6)

	assistantMsg := msgAt(t, msgs, 2)
	assert.Equal(t, "assistant", assistantMsg["role"])
	assert.Equal(t, "I will read the file.", assistantMsg["content"])
	toolCalls := mustAs[[]any](t, assistantMsg["tool_calls"])
	require.Len(t, toolCalls, 1)
	tc := mustAs[map[string]any](t, toolCalls[0])
	assert.Equal(t, "toolu_abc", tc["id"])
	assert.Equal(t, "function", tc["type"])
	tcFn := getMap(t, tc, "function")
	assert.Equal(t, "Read", tcFn["name"])
	argsStr, ok := tcFn["arguments"].(string)
	require.True(t, ok, "tool call arguments must be a JSON string, not an object")
	var argsObj map[string]any
	require.NoError(t, json.Unmarshal([]byte(argsStr), &argsObj))
	assert.Equal(t, "main.go", argsObj["path"])

	toolResultMsg := msgAt(t, msgs, 3)
	assert.Equal(t, "tool", toolResultMsg["role"])
	assert.Equal(t, "toolu_abc", toolResultMsg["tool_call_id"])
	assert.Equal(t, "package main\n\nfunc main() {}", toolResultMsg["content"])
}

// An assistant turn whose only text was a routing marker (the /force-model
// ack) is stripped to an empty block list on ingress; it must still emit
// with a content field, since chat-completions upstreams such as Meta reject
// an assistant message carrying neither content nor tool_calls.
func TestCrossFormat_AnthropicToOpenAI_EmptyAssistantKeepsContent(t *testing.T) {
	body, err := translate.StripRoutingMarkerFromMessages([]byte(`{
		"model": "claude-opus-5",
		"max_tokens": 100,
		"messages": [
			{"role": "user", "content": "/force-model muse"},
			{"role": "assistant", "content": [{"type": "text", "text": "✦ **Weave Router** → force-model applied: muse-spark-1.3 (meta) · Use /unforce-model to clear\n\n"}]},
			{"role": "user", "content": "hi"}
		]
	}`))
	require.NoError(t, err)
	env, err := translate.ParseAnthropic(body)
	require.NoError(t, err)

	prep, err := env.PrepareOpenAI(http.Header{}, translate.EmitOptions{
		TargetModel:    "muse-spark-1.3",
		TargetProvider: "meta",
	})
	require.NoError(t, err)

	msgs := getArray(t, unmarshalBody(t, prep.Body), "messages")
	require.Len(t, msgs, 3)
	assistantMsg := msgAt(t, msgs, 1)
	assert.Equal(t, "assistant", assistantMsg["role"])
	assert.Empty(t, mustAs[string](t, assistantMsg["content"]))
	assert.NotContains(t, assistantMsg, "tool_calls")
}

func TestCrossFormat_AnthropicToOpenAI_OverlongToolUseIDClampedAndPaired(t *testing.T) {
	// OpenAI rejects tool_calls[].id over 64 chars; emit must clamp round-trip
	// IDs while keeping tool_use paired with its tool_result tool_call_id.
	longID := "toolu_" + strings.Repeat("a", 1411)
	body := []byte(`{
		"model": "claude-opus-4-8",
		"max_tokens": 1024,
		"messages": [
			{"role": "user", "content": "read it"},
			{"role": "assistant", "content": [
				{"type": "text", "text": "reading"},
				{"type": "tool_use", "id": "` + longID + `", "name": "Read", "input": {"path": "main.go"}}
			]},
			{"role": "user", "content": [
				{"type": "tool_result", "tool_use_id": "` + longID + `", "content": "ok"}
			]}
		]
	}`)

	env, err := translate.ParseAnthropic(body)
	require.NoError(t, err)
	prep, err := env.PrepareOpenAI(http.Header{}, translate.EmitOptions{
		TargetModel:    "gpt-4",
		TargetProvider: "openai",
	})
	require.NoError(t, err)

	doc := unmarshalBody(t, prep.Body)
	msgs := getArray(t, doc, "messages")

	tc := mustAs[map[string]any](t, mustAs[[]any](t, msgAt(t, msgs, 1)["tool_calls"])[0])
	emittedID, _ := tc["id"].(string)
	assert.LessOrEqual(t, len(emittedID), 64, "tool_call id clamped under OpenAI limit")
	assert.NotEqual(t, longID, emittedID, "over-length id was rewritten")

	toolResultID := msgAt(t, msgs, 2)["tool_call_id"]
	assert.Equal(t, emittedID, toolResultID, "tool_use id and tool_result id stay paired after clamp")
}

func TestCrossFormat_AnthropicToOpenAI_Image(t *testing.T) {
	env, err := translate.ParseAnthropic(anthropicImageConversation)
	require.NoError(t, err)

	prep, err := env.PrepareOpenAI(http.Header{}, translate.EmitOptions{
		TargetModel:    "gpt-4",
		TargetProvider: "openai",
	})
	require.NoError(t, err)

	doc := unmarshalBody(t, prep.Body)
	msgs := getArray(t, doc, "messages")
	require.Len(t, msgs, 1)

	userMsg := msgAt(t, msgs, 0)
	content := mustAs[[]any](t, userMsg["content"])
	require.Len(t, content, 2)

	textPart := mustAs[map[string]any](t, content[0])
	assert.Equal(t, "text", textPart["type"])
	assert.Equal(t, "What is in this image?", textPart["text"])

	imgPart := mustAs[map[string]any](t, content[1])
	assert.Equal(t, "image_url", imgPart["type"])
	imageURL := getMap(t, imgPart, "image_url")
	url, ok := imageURL["url"].(string)
	require.True(t, ok)
	assert.Contains(t, url, "data:image/png;base64,")
	assert.Contains(t, url, "iVBORw0KGgo=")
}

// Agent harnesses return screenshots in tool_result blocks; OpenAI role:tool
// content is text-only, so images must be hoisted into the trailing user message.
func TestCrossFormat_AnthropicToOpenAI_ToolResultImageHoisted(t *testing.T) {
	body := []byte(`{
		"model": "claude-opus-4-8",
		"messages": [
			{"role": "user", "content": [{"type": "text", "text": "Read the screenshot"}]},
			{"role": "assistant", "content": [
				{"type": "tool_use", "id": "toolu_1", "name": "Read", "input": {"file_path": "/tmp/shot.png"}}
			]},
			{"role": "user", "content": [
				{"type": "tool_result", "tool_use_id": "toolu_1", "content": [
					{"type": "image", "source": {"type": "base64", "media_type": "image/png", "data": "iVBORw0KGgo="}}
				]}
			]}
		],
		"max_tokens": 512
	}`)

	env, err := translate.ParseAnthropic(body)
	require.NoError(t, err)
	prep, err := env.PrepareOpenAI(http.Header{}, translate.EmitOptions{
		TargetModel:    "gpt-4",
		TargetProvider: "openai",
	})
	require.NoError(t, err)

	doc := unmarshalBody(t, prep.Body)
	msgs := getArray(t, doc, "messages")
	require.Len(t, msgs, 4)

	toolMsg := msgAt(t, msgs, 2)
	assert.Equal(t, "tool", toolMsg["role"])
	assert.Equal(t, "toolu_1", toolMsg["tool_call_id"])
	assert.Empty(t, mustAs[string](t, toolMsg["content"]), "text-only tool content stays empty")

	userMsg := msgAt(t, msgs, 3)
	assert.Equal(t, "user", userMsg["role"], "hoisted image rides a trailing user message")
	content := mustAs[[]any](t, userMsg["content"])
	require.Len(t, content, 1)
	imgPart := mustAs[map[string]any](t, content[0])
	assert.Equal(t, "image_url", imgPart["type"])
	imageURL := getMap(t, imgPart, "image_url")
	url, ok := imageURL["url"].(string)
	require.True(t, ok)
	assert.Equal(t, "data:image/png;base64,iVBORw0KGgo=", url)
}

// A tool_result carrying both text and an image keeps its text on the tool
// message; only the image is hoisted.
func TestCrossFormat_AnthropicToOpenAI_ToolResultTextAndImageSplit(t *testing.T) {
	body := []byte(`{
		"model": "claude-opus-4-8",
		"messages": [
			{"role": "user", "content": [{"type": "text", "text": "Read the screenshot"}]},
			{"role": "assistant", "content": [
				{"type": "tool_use", "id": "toolu_1", "name": "Read", "input": {"file_path": "/tmp/shot.png"}}
			]},
			{"role": "user", "content": [
				{"type": "tool_result", "tool_use_id": "toolu_1", "content": [
					{"type": "text", "text": "PNG image data, 2986 x 546"},
					{"type": "image", "source": {"type": "base64", "media_type": "image/png", "data": "iVBORw0KGgo="}}
				]}
			]}
		],
		"max_tokens": 512
	}`)

	env, err := translate.ParseAnthropic(body)
	require.NoError(t, err)
	prep, err := env.PrepareOpenAI(http.Header{}, translate.EmitOptions{
		TargetModel:    "gpt-4",
		TargetProvider: "openai",
	})
	require.NoError(t, err)

	doc := unmarshalBody(t, prep.Body)
	msgs := getArray(t, doc, "messages")
	require.Len(t, msgs, 4)

	toolMsg := msgAt(t, msgs, 2)
	assert.Equal(t, "tool", toolMsg["role"])
	assert.Equal(t, "PNG image data, 2986 x 546", toolMsg["content"], "text stays on the tool message")

	userMsg := msgAt(t, msgs, 3)
	assert.Equal(t, "user", userMsg["role"])
	content := mustAs[[]any](t, userMsg["content"])
	require.Len(t, content, 1)
	imgPart := mustAs[map[string]any](t, content[0])
	assert.Equal(t, "image_url", imgPart["type"], "only the image is hoisted")
}

func TestCrossFormat_AnthropicToOpenAI_ArraySystemFlattened(t *testing.T) {
	env, err := translate.ParseAnthropic(anthropicArraySystemConversation)
	require.NoError(t, err)

	prep, err := env.PrepareOpenAI(http.Header{}, translate.EmitOptions{
		TargetModel:    "gpt-4",
		TargetProvider: "openai",
	})
	require.NoError(t, err)

	doc := unmarshalBody(t, prep.Body)
	msgs := getArray(t, doc, "messages")

	sysMsg := msgAt(t, msgs, 0)
	assert.Equal(t, "system", sysMsg["role"])
	sysContent, ok := sysMsg["content"].(string)
	require.True(t, ok, "OpenAI system content must be a string")
	assert.Contains(t, sysContent, "You follow strict formatting rules.")
	assert.Contains(t, sysContent, "Always respond in JSON.")
}

func TestCrossFormat_AnthropicToOpenAI_EmptyToolInputBecomesEmptyArgsString(t *testing.T) {
	env, err := translate.ParseAnthropic(anthropicEmptyToolArgs)
	require.NoError(t, err)

	prep, err := env.PrepareOpenAI(http.Header{}, translate.EmitOptions{
		TargetModel:    "gpt-4",
		TargetProvider: "openai",
	})
	require.NoError(t, err)

	doc := unmarshalBody(t, prep.Body)
	msgs := getArray(t, doc, "messages")

	assistantMsg := msgAt(t, msgs, 1)
	toolCalls := mustAs[[]any](t, assistantMsg["tool_calls"])
	require.Len(t, toolCalls, 1)
	tc := mustAs[map[string]any](t, toolCalls[0])
	fn := getMap(t, tc, "function")
	argsStr, ok := fn["arguments"].(string)
	require.True(t, ok, "arguments must be a JSON string")
	assert.Equal(t, "{}", argsStr)
}
func TestCrossFormat_AnthropicToGemini_SimpleText(t *testing.T) {
	env, err := translate.ParseAnthropic(anthropicSimpleConversation)
	require.NoError(t, err)

	prep, err := env.PrepareGemini(http.Header{}, translate.EmitOptions{TargetModel: "gemini-2.5-pro"})
	require.NoError(t, err)

	doc := unmarshalBody(t, prep.Body)

	assert.NotContains(t, doc, "model")
	assert.NotContains(t, doc, "stream")

	sys := getMap(t, doc, "systemInstruction")
	parts := mustAs[[]any](t, sys["parts"])
	assert.Equal(t, "You are a coding assistant.", mustAs[map[string]any](t, parts[0])["text"])

	contents := getArray(t, doc, "contents")
	require.Len(t, contents, 3)

	assert.Equal(t, "user", msgAt(t, contents, 0)["role"])
	assert.Equal(t, "model", msgAt(t, contents, 1)["role"])
	assert.Equal(t, "user", msgAt(t, contents, 2)["role"])

	u0Parts := mustAs[[]any](t, msgAt(t, contents, 0)["parts"])
	assert.Equal(t, "What is 2+2?", mustAs[map[string]any](t, u0Parts[0])["text"])

	genConf := getMap(t, doc, "generationConfig")
	assert.InDelta(t, float64(0.7), genConf["temperature"], 1e-9)
	// 2.5 Pro thinks by default, so the 1024 budget is floored for reasoning headroom.
	assert.InDelta(t, float64(16000), genConf["maxOutputTokens"], 1e-9)

	assert.Equal(t, "true", prep.Headers.Get(translate.GeminiStreamHintHeader))
}

func TestCrossFormat_AnthropicToGemini_ToolConversation(t *testing.T) {
	env, err := translate.ParseAnthropic(anthropicToolConversation)
	require.NoError(t, err)

	prep, err := env.PrepareGemini(http.Header{}, translate.EmitOptions{TargetModel: "gemini-2.5-pro"})
	require.NoError(t, err)

	doc := unmarshalBody(t, prep.Body)

	tools := getArray(t, doc, "tools")
	require.Len(t, tools, 1)
	decls := mustAs[[]any](t, mustAs[map[string]any](t, tools[0])["functionDeclarations"])
	require.Len(t, decls, 2)
	readDecl := mustAs[map[string]any](t, decls[0])
	assert.Equal(t, "Read", readDecl["name"])
	assert.Equal(t, "Read a file", readDecl["description"])
	params := getMap(t, readDecl, "parameters")
	assert.Equal(t, "object", params["type"])

	contents := getArray(t, doc, "contents")
	require.Len(t, contents, 5)

	userTurn := msgAt(t, contents, 0)
	assert.Equal(t, "user", userTurn["role"])

	modelFuncCallTurn := msgAt(t, contents, 1)
	assert.Equal(t, "model", modelFuncCallTurn["role"])
	modelParts := mustAs[[]any](t, modelFuncCallTurn["parts"])
	require.Len(t, modelParts, 2)
	textPart := mustAs[map[string]any](t, modelParts[0])
	assert.Equal(t, "I will read the file.", textPart["text"])
	fcPart := mustAs[map[string]any](t, modelParts[1])
	fc := mustAs[map[string]any](t, fcPart["functionCall"])
	assert.Equal(t, "Read", fc["name"])
	args := mustAs[map[string]any](t, fc["args"])
	assert.Equal(t, "main.go", args["path"])

	toolResponseTurn := msgAt(t, contents, 2)
	assert.Equal(t, "user", toolResponseTurn["role"])
	trParts := mustAs[[]any](t, toolResponseTurn["parts"])
	fr := mustAs[map[string]any](t, mustAs[map[string]any](t, trParts[0])["functionResponse"])
	assert.Equal(t, "Read", fr["name"])
	result := mustAs[map[string]any](t, fr["response"])
	assert.Equal(t, "package main\n\nfunc main() {}", result["result"])
}

func TestCrossFormat_AnthropicToGemini_Image(t *testing.T) {
	env, err := translate.ParseAnthropic(anthropicImageConversation)
	require.NoError(t, err)

	prep, err := env.PrepareGemini(http.Header{}, translate.EmitOptions{TargetModel: "gemini-2.5-pro"})
	require.NoError(t, err)

	doc := unmarshalBody(t, prep.Body)
	contents := getArray(t, doc, "contents")
	require.Len(t, contents, 1)

	userMsg := msgAt(t, contents, 0)
	parts := mustAs[[]any](t, userMsg["parts"])
	require.Len(t, parts, 2)

	textPart := mustAs[map[string]any](t, parts[0])
	assert.Equal(t, "What is in this image?", textPart["text"])

	imgPart := mustAs[map[string]any](t, parts[1])
	inlineData := getMap(t, imgPart, "inlineData")
	assert.Equal(t, "image/png", inlineData["mimeType"])
	assert.Equal(t, "iVBORw0KGgo=", inlineData["data"])
}

func TestCrossFormat_AnthropicToGemini_ArraySystemFlattened(t *testing.T) {
	env, err := translate.ParseAnthropic(anthropicArraySystemConversation)
	require.NoError(t, err)

	prep, err := env.PrepareGemini(http.Header{}, translate.EmitOptions{TargetModel: "gemini-2.5-pro"})
	require.NoError(t, err)

	doc := unmarshalBody(t, prep.Body)
	sys := getMap(t, doc, "systemInstruction")
	parts := mustAs[[]any](t, sys["parts"])
	require.Len(t, parts, 1)
	text := mustAs[string](t, mustAs[map[string]any](t, parts[0])["text"])
	assert.Contains(t, text, "You follow strict formatting rules.")
	assert.Contains(t, text, "Always respond in JSON.")
}

func TestCrossFormat_AnthropicToGemini_EmptyToolInput(t *testing.T) {
	env, err := translate.ParseAnthropic(anthropicEmptyToolArgs)
	require.NoError(t, err)

	prep, err := env.PrepareGemini(http.Header{}, translate.EmitOptions{TargetModel: "gemini-2.5-pro"})
	require.NoError(t, err)

	doc := unmarshalBody(t, prep.Body)
	contents := getArray(t, doc, "contents")

	modelTurn := msgAt(t, contents, 1)
	assert.Equal(t, "model", modelTurn["role"])
	modelParts := mustAs[[]any](t, modelTurn["parts"])
	require.Len(t, modelParts, 1)
	fc := mustAs[map[string]any](t, mustAs[map[string]any](t, modelParts[0])["functionCall"])
	assert.Equal(t, "ListFiles", fc["name"])
	args, ok := fc["args"].(map[string]any)
	require.True(t, ok, "args must be a JSON object")
	assert.Empty(t, args)
}
func TestCrossFormat_GeminiToAnthropic_TranslatesRequest(t *testing.T) {
	body := []byte(`{
		"model": "gemini-2.5-pro",
		"contents": [{"role": "user", "parts": [{"text": "hello"}]}]
	}`)
	env, err := translate.ParseGemini(body)
	require.NoError(t, err)

	prep, err := env.PrepareAnthropic(http.Header{}, translate.EmitOptions{TargetModel: "claude-sonnet-4-20250514"})
	require.NoError(t, err)
	assert.Equal(t, "claude-sonnet-4-20250514", gjson.GetBytes(prep.Body, "model").String())
	assert.Equal(t, "hello", gjson.GetBytes(prep.Body, "messages.0.content.0.text").String())
}

func TestCrossFormat_GeminiToOpenAI_TranslatesRequest(t *testing.T) {
	body := []byte(`{
		"model": "gemini-2.5-pro",
		"contents": [{"role": "user", "parts": [{"text": "hello"}]}]
	}`)
	env, err := translate.ParseGemini(body)
	require.NoError(t, err)

	prep, err := env.PrepareOpenAI(http.Header{}, translate.EmitOptions{TargetModel: "gpt-4", TargetProvider: "openai"})
	require.NoError(t, err)
	assert.Equal(t, "gpt-4", gjson.GetBytes(prep.Body, "model").String())
	assert.Equal(t, "user", gjson.GetBytes(prep.Body, "messages.0.role").String())
}

func TestCrossFormat_OpenAIToAnthropic_ScalarFieldsCarriedThrough(t *testing.T) {
	body := []byte(`{
		"model": "gpt-4",
		"stream": true,
		"messages": [{"role": "user", "content": "hi"}],
		"temperature": 0.5,
		"top_p": 0.9,
		"max_tokens": 2048,
		"stop": ["STOP", "END"]
	}`)
	env, err := translate.ParseOpenAI(body)
	require.NoError(t, err)

	prep, err := env.PrepareAnthropic(http.Header{}, translate.EmitOptions{TargetModel: "claude-sonnet-4-20250514"})
	require.NoError(t, err)

	doc := unmarshalBody(t, prep.Body)
	assert.Equal(t, "claude-sonnet-4-20250514", doc["model"])
	assert.Equal(t, true, doc["stream"])
	assert.InDelta(t, float64(0.5), doc["temperature"], 1e-9)
	assert.InDelta(t, float64(0.9), doc["top_p"], 1e-9)
	assert.InDelta(t, float64(2048), doc["max_tokens"], 1e-9)
	seqs := mustAs[[]any](t, doc["stop_sequences"])
	assert.Equal(t, []any{"STOP", "END"}, seqs)
}

func TestCrossFormat_OpenAIToAnthropic_FableOmitsSamplingParams(t *testing.T) {
	body := []byte(`{
		"model":"gpt-6-luna",
		"messages":[{"role":"user","content":"hi"}],
		"temperature":0.4,
		"top_p":0.8,
		"top_k":12
	}`)
	env, err := translate.ParseOpenAI(body)
	require.NoError(t, err)

	prep, err := env.PrepareAnthropic(http.Header{}, translate.EmitOptions{
		TargetModel: "claude-fable-5-1", Capabilities: router.Lookup("claude-fable-5-1"), TargetProvider: "anthropic",
	})
	require.NoError(t, err)

	doc := unmarshalBody(t, prep.Body)
	assert.NotContains(t, doc, "temperature")
	assert.NotContains(t, doc, "top_p")
	assert.NotContains(t, doc, "top_k")
}

func TestCrossFormat_AnthropicToAnthropic_FableOmitsSamplingParams(t *testing.T) {
	body := []byte(`{
		"model":"claude-fable-5-1",
		"messages":[{"role":"user","content":"hi"}],
		"temperature":0.4,
		"top_p":0.8,
		"top_k":12
	}`)
	env, err := translate.ParseAnthropic(body)
	require.NoError(t, err)

	prep, err := env.PrepareAnthropic(http.Header{}, translate.EmitOptions{
		TargetModel: "claude-fable-5-1", Capabilities: router.Lookup("claude-fable-5-1"),
	})
	require.NoError(t, err)

	doc := unmarshalBody(t, prep.Body)
	assert.NotContains(t, doc, "temperature")
	assert.NotContains(t, doc, "top_p")
	assert.NotContains(t, doc, "top_k")
}

func TestCrossFormat_AnthropicToOpenAI_ScalarFieldsCarriedThrough(t *testing.T) {
	body := []byte(`{
		"model": "claude-sonnet-4-20250514",
		"stream": true,
		"messages": [{"role": "user", "content": [{"type": "text", "text": "hi"}]}],
		"temperature": 0.3,
		"top_p": 0.8,
		"max_tokens": 512,
		"stop_sequences": ["STOP"]
	}`)
	env, err := translate.ParseAnthropic(body)
	require.NoError(t, err)

	prep, err := env.PrepareOpenAI(http.Header{}, translate.EmitOptions{
		TargetModel:    "gpt-4",
		TargetProvider: "openai",
	})
	require.NoError(t, err)

	doc := unmarshalBody(t, prep.Body)
	assert.Equal(t, "gpt-4", doc["model"])
	assert.Equal(t, true, doc["stream"])
	assert.InDelta(t, float64(0.3), doc["temperature"], 1e-9)
	assert.InDelta(t, float64(0.8), doc["top_p"], 1e-9)
	stop := mustAs[[]any](t, doc["stop"])
	assert.Equal(t, []any{"STOP"}, stop)
}

func TestCrossFormat_AnthropicToOpenAI_ReasoningModelOmitsStop(t *testing.T) {
	body := []byte(`{
		"model": "claude-sonnet-5",
		"stream": true,
		"messages": [{"role": "user", "content": [{"type": "text", "text": "hi"}]}],
		"stop_sequences": ["STOP"],
		"tools": [{"name": "Bash", "description": "run", "input_schema": {"type": "object"}}]
	}`)
	env, err := translate.ParseAnthropic(body)
	require.NoError(t, err)

	prep, err := env.PrepareOpenAI(http.Header{}, translate.EmitOptions{
		TargetModel:    "gpt-5.4-mini",
		TargetProvider: "openai",
		Capabilities:   router.Lookup("gpt-5.4-mini"),
	})
	require.NoError(t, err)

	doc := unmarshalBody(t, prep.Body)
	_, hasStop := doc["stop"]
	assert.False(t, hasStop, "gpt-5.x rejects stop on chat/completions")
}

func TestCrossFormat_OpenAIToGemini_ScalarFieldsCarriedThrough(t *testing.T) {
	body := []byte(`{
		"model": "gpt-4",
		"stream": true,
		"messages": [{"role": "user", "content": "hi"}],
		"temperature": 0.6,
		"top_p": 0.95,
		"max_tokens": 1024
	}`)
	env, err := translate.ParseOpenAI(body)
	require.NoError(t, err)

	prep, err := env.PrepareGemini(http.Header{}, translate.EmitOptions{TargetModel: "gemini-2.5-pro"})
	require.NoError(t, err)

	doc := unmarshalBody(t, prep.Body)
	genConf := getMap(t, doc, "generationConfig")
	assert.InDelta(t, float64(0.6), genConf["temperature"], 1e-9)
	assert.InDelta(t, float64(0.95), genConf["topP"], 1e-9)
	// 2.5 Pro thinks by default, so the 1024 budget is floored for reasoning headroom.
	assert.InDelta(t, float64(16000), genConf["maxOutputTokens"], 1e-9)
	assert.Equal(t, "true", prep.Headers.Get(translate.GeminiStreamHintHeader))
}

func TestCrossFormat_AnthropicToGemini_ScalarFieldsCarriedThrough(t *testing.T) {
	body := []byte(`{
		"model": "claude-sonnet-4-20250514",
		"stream": true,
		"messages": [{"role": "user", "content": [{"type": "text", "text": "hi"}]}],
		"temperature": 0.4,
		"top_p": 0.85,
		"max_tokens": 768,
		"stop_sequences": ["END"]
	}`)
	env, err := translate.ParseAnthropic(body)
	require.NoError(t, err)

	prep, err := env.PrepareGemini(http.Header{}, translate.EmitOptions{TargetModel: "gemini-2.5-pro"})
	require.NoError(t, err)

	doc := unmarshalBody(t, prep.Body)
	genConf := getMap(t, doc, "generationConfig")
	assert.InDelta(t, float64(0.4), genConf["temperature"], 1e-9)
	assert.InDelta(t, float64(0.85), genConf["topP"], 1e-9)
	// 2.5 Pro thinks by default, so the 768 budget is floored for reasoning headroom.
	assert.InDelta(t, float64(16000), genConf["maxOutputTokens"], 1e-9)
	stops := mustAs[[]any](t, genConf["stopSequences"])
	assert.Equal(t, []any{"END"}, stops)
	assert.Equal(t, "true", prep.Headers.Get(translate.GeminiStreamHintHeader))
}
func TestCrossFormat_OpenAIToAnthropic_ToolParametersBecomesInputSchema(t *testing.T) {
	body := []byte(`{
		"model": "gpt-4",
		"messages": [{"role": "user", "content": "hi"}],
		"tools": [
			{"type": "function", "function": {
				"name": "search",
				"description": "Search the web",
				"parameters": {"type": "object", "properties": {"q": {"type": "string"}}, "required": ["q"]}
			}}
		],
		"max_tokens": 512
	}`)
	env, err := translate.ParseOpenAI(body)
	require.NoError(t, err)

	prep, err := env.PrepareAnthropic(http.Header{}, translate.EmitOptions{TargetModel: "claude-sonnet-4-20250514"})
	require.NoError(t, err)

	doc := unmarshalBody(t, prep.Body)
	tools := getArray(t, doc, "tools")
	require.Len(t, tools, 1)
	tool := mustAs[map[string]any](t, tools[0])
	assert.Equal(t, "search", tool["name"])
	assert.Equal(t, "Search the web", tool["description"])
	inputSchema := getMap(t, tool, "input_schema")
	assert.Equal(t, "object", inputSchema["type"])
	assert.NotContains(t, tool, "parameters")
	assert.NotContains(t, tool, "function")
}

// TestCrossFormat_OpenAIToAnthropic_PreservesFunctionStrict covers #1385 case 2:
// OpenAI Chat function.strict becomes a top-level Anthropic tool strict flag when
// the target advertises CapStrictTools and the schema is Anthropic-strict-compatible.
func TestCrossFormat_OpenAIToAnthropic_PreservesFunctionStrict(t *testing.T) {
	cases := []struct {
		name       string
		strictJSON string
		wantStrict any
	}{
		{"true", `"strict": true,`, true},
		{"false", `"strict": false,`, nil},
		{"absent", ``, nil},
		{"null", `"strict": null,`, nil},
		{"non-boolean", `"strict": "true",`, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte(`{
				"model": "gpt-4",
				"messages": [{"role": "user", "content": "hi"}],
				"tools": [{
					"type": "function",
					"function": {
						"name": "get_weather",
						"description": "Get weather",
						` + tc.strictJSON + `
						"parameters": {
							"type": "object",
							"properties": {
								"location": {"type": "string"},
								"unit": {"type": ["string", "null"], "enum": ["celsius", "fahrenheit", null]}
							},
							"required": ["location", "unit"],
							"additionalProperties": false
						}
					}
				}],
				"max_tokens": 512
			}`)
			env, err := translate.ParseOpenAI(body)
			require.NoError(t, err)
			prep, err := env.PrepareAnthropic(http.Header{}, translate.EmitOptions{
				TargetModel:  "claude-sonnet-4-6",
				Capabilities: router.Lookup("claude-sonnet-4-6"),
			})
			require.NoError(t, err)

			doc := unmarshalBody(t, prep.Body)
			tools := getArray(t, doc, "tools")
			require.Len(t, tools, 1)
			tool := mustAs[map[string]any](t, tools[0])
			assert.Equal(t, "get_weather", tool["name"])
			assert.Equal(t, "Get weather", tool["description"])
			assert.NotContains(t, tool, "parameters")
			assert.NotContains(t, tool, "function")

			inputSchema := getMap(t, tool, "input_schema")
			assert.Equal(t, "object", inputSchema["type"])
			assert.Equal(t, false, inputSchema["additionalProperties"])
			assert.ElementsMatch(t, []any{"location", "unit"}, inputSchema["required"])

			if tc.wantStrict == nil {
				assert.NotContains(t, tool, "strict")
				return
			}
			assert.Equal(t, tc.wantStrict, tool["strict"])
		})
	}
}

// TestCrossFormat_OpenAIToAnthropic_OmitsStrictWithoutCapability covers targets
// that do not advertise CapStrictTools (e.g. Opus 4.1): the flag is dropped.
func TestCrossFormat_OpenAIToAnthropic_OmitsStrictWithoutCapability(t *testing.T) {
	body := []byte(`{
		"model": "gpt-4",
		"messages": [{"role": "user", "content": "hi"}],
		"tools": [{
			"type": "function",
			"function": {
				"name": "get_weather",
				"description": "Get weather",
				"strict": true,
				"parameters": {
					"type": "object",
					"properties": {"location": {"type": "string"}},
					"required": ["location"],
					"additionalProperties": false
				}
			}
		}]
	}`)
	env, err := translate.ParseOpenAI(body)
	require.NoError(t, err)
	prep, err := env.PrepareAnthropic(http.Header{}, translate.EmitOptions{
		TargetModel:  "claude-opus-4-1",
		Capabilities: router.Lookup("claude-opus-4-1"),
	})
	require.NoError(t, err)

	tool := mustAs[map[string]any](t, getArray(t, unmarshalBody(t, prep.Body), "tools")[0])
	assert.Equal(t, "get_weather", tool["name"])
	assert.NotContains(t, tool, "strict")
	assert.NotContains(t, tool, "function")
	inputSchema := getMap(t, tool, "input_schema")
	assert.Equal(t, "object", inputSchema["type"])
	assert.Equal(t, false, inputSchema["additionalProperties"])
}

// TestCrossFormat_OpenAIToAnthropic_OmitsStrictForIncompatibleSchema covers an
// OpenAI-strict schema that Anthropic rejects under strict mode (minimum): the
// flag is omitted and the sanitizer's schema is left unchanged.
func TestCrossFormat_OpenAIToAnthropic_OmitsStrictForIncompatibleSchema(t *testing.T) {
	body := []byte(`{
		"model": "gpt-4",
		"messages": [{"role": "user", "content": "hi"}],
		"tools": [{
			"type": "function",
			"function": {
				"name": "set_limit",
				"description": "Set a limit",
				"strict": true,
				"parameters": {
					"type": "object",
					"properties": {
						"count": {"type": "integer", "minimum": 1}
					},
					"required": ["count"],
					"additionalProperties": false
				}
			}
		}]
	}`)
	env, err := translate.ParseOpenAI(body)
	require.NoError(t, err)
	prep, err := env.PrepareAnthropic(http.Header{}, translate.EmitOptions{
		TargetModel:  "claude-sonnet-4-6",
		Capabilities: router.Lookup("claude-sonnet-4-6"),
	})
	require.NoError(t, err)

	tool := mustAs[map[string]any](t, getArray(t, unmarshalBody(t, prep.Body), "tools")[0])
	assert.Equal(t, "set_limit", tool["name"])
	assert.NotContains(t, tool, "strict", "minimum is unsupported under Anthropic strict; omit the flag")
	inputSchema := getMap(t, tool, "input_schema")
	props := getMap(t, inputSchema, "properties")
	count := getMap(t, props, "count")
	assert.InDelta(t, float64(1), count["minimum"], 1e-9, "schema must keep minimum; only strict is dropped")
}

// TestCrossFormat_OpenAIToAnthropic_NestedAdditionalPropertiesStrict covers
// Anthropic's requirement that every object under strict tools set
// additionalProperties:false explicitly. The sanitizer does not inject the
// keyword; we only omit strict when a nested object is open or missing it.
func TestCrossFormat_OpenAIToAnthropic_NestedAdditionalPropertiesStrict(t *testing.T) {
	cases := []struct {
		name           string
		nestedAP       string // JSON fragment for the nested object body after type/properties
		wantStrict     bool
		wantNestedAP   any // expected nested additionalProperties when present
		nestedAPAbsent bool
	}{
		{
			name:         "nested additionalProperties false keeps strict",
			nestedAP:     `"additionalProperties": false`,
			wantStrict:   true,
			wantNestedAP: false,
		},
		{
			name:         "nested additionalProperties true omits strict",
			nestedAP:     `"additionalProperties": true`,
			wantStrict:   false,
			wantNestedAP: true,
		},
		{
			name:           "nested additionalProperties missing omits strict",
			nestedAP:       "",
			wantStrict:     false,
			nestedAPAbsent: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			nestedTail := ""
			if tc.nestedAP != "" {
				nestedTail = ",\n\t\t\t\t\t\t\t" + tc.nestedAP
			}
			body := []byte(`{
				"model": "gpt-4",
				"messages": [{"role": "user", "content": "hi"}],
				"tools": [{
					"type": "function",
					"function": {
						"name": "update_profile",
						"description": "Update a profile",
						"strict": true,
						"parameters": {
							"type": "object",
							"properties": {
								"address": {
									"type": "object",
									"properties": {
										"city": {"type": "string"}
									},
									"required": ["city"]` + nestedTail + `
								}
							},
							"required": ["address"],
							"additionalProperties": false
						}
					}
				}]
			}`)
			env, err := translate.ParseOpenAI(body)
			require.NoError(t, err)
			prep, err := env.PrepareAnthropic(http.Header{}, translate.EmitOptions{
				TargetModel:  "claude-sonnet-4-6",
				Capabilities: router.Lookup("claude-sonnet-4-6"),
			})
			require.NoError(t, err)

			tool := mustAs[map[string]any](t, getArray(t, unmarshalBody(t, prep.Body), "tools")[0])
			assert.Equal(t, "update_profile", tool["name"])
			if tc.wantStrict {
				assert.Equal(t, true, tool["strict"])
			} else {
				assert.NotContains(t, tool, "strict")
			}

			inputSchema := getMap(t, tool, "input_schema")
			assert.Equal(t, false, inputSchema["additionalProperties"], "root schema must stay closed")
			address := getMap(t, getMap(t, inputSchema, "properties"), "address")
			assert.Equal(t, "object", address["type"])
			if tc.nestedAPAbsent {
				assert.NotContains(t, address, "additionalProperties",
					"missing additionalProperties must be preserved; only strict is dropped")
				return
			}
			assert.Equal(t, tc.wantNestedAP, address["additionalProperties"],
				"nested additionalProperties must be preserved; only strict may change")
		})
	}
}

// Root object missing additionalProperties is Anthropic-strict-incompatible:
// omit the flag and leave the open schema unchanged.
func TestCrossFormat_OpenAIToAnthropic_OmitsStrictWhenRootAdditionalPropertiesMissing(t *testing.T) {
	body := []byte(`{
		"model": "gpt-4",
		"messages": [{"role": "user", "content": "hi"}],
		"tools": [{
			"type": "function",
			"function": {
				"name": "get_weather",
				"description": "Get weather",
				"strict": true,
				"parameters": {
					"type": "object",
					"properties": {"location": {"type": "string"}},
					"required": ["location"]
				}
			}
		}]
	}`)
	env, err := translate.ParseOpenAI(body)
	require.NoError(t, err)
	prep, err := env.PrepareAnthropic(http.Header{}, translate.EmitOptions{
		TargetModel:  "claude-sonnet-4-6",
		Capabilities: router.Lookup("claude-sonnet-4-6"),
	})
	require.NoError(t, err)

	tool := mustAs[map[string]any](t, getArray(t, unmarshalBody(t, prep.Body), "tools")[0])
	assert.Equal(t, "get_weather", tool["name"])
	assert.NotContains(t, tool, "strict")
	inputSchema := getMap(t, tool, "input_schema")
	assert.Equal(t, "object", inputSchema["type"])
	assert.NotContains(t, inputSchema, "additionalProperties",
		"missing additionalProperties must be preserved; only strict is dropped")
	props := getMap(t, inputSchema, "properties")
	assert.Equal(t, "string", getMap(t, props, "location")["type"])
	assert.ElementsMatch(t, []any{"location"}, inputSchema["required"])
}

// An object nested under array items without additionalProperties is
// incompatible; omit strict and preserve the items schema.
func TestCrossFormat_OpenAIToAnthropic_OmitsStrictWhenItemsObjectLacksAdditionalProperties(t *testing.T) {
	body := []byte(`{
		"model": "gpt-4",
		"messages": [{"role": "user", "content": "hi"}],
		"tools": [{
			"type": "function",
			"function": {
				"name": "list_cities",
				"description": "List cities",
				"strict": true,
				"parameters": {
					"type": "object",
					"properties": {
						"cities": {
							"type": "array",
							"items": {
								"type": "object",
								"properties": {
									"name": {"type": "string"}
								},
								"required": ["name"]
							}
						}
					},
					"required": ["cities"],
					"additionalProperties": false
				}
			}
		}]
	}`)
	env, err := translate.ParseOpenAI(body)
	require.NoError(t, err)
	prep, err := env.PrepareAnthropic(http.Header{}, translate.EmitOptions{
		TargetModel:  "claude-sonnet-4-6",
		Capabilities: router.Lookup("claude-sonnet-4-6"),
	})
	require.NoError(t, err)

	tool := mustAs[map[string]any](t, getArray(t, unmarshalBody(t, prep.Body), "tools")[0])
	assert.Equal(t, "list_cities", tool["name"])
	assert.NotContains(t, tool, "strict")
	inputSchema := getMap(t, tool, "input_schema")
	assert.Equal(t, false, inputSchema["additionalProperties"], "root must stay closed")
	cities := getMap(t, getMap(t, inputSchema, "properties"), "cities")
	assert.Equal(t, "array", cities["type"])
	items := getMap(t, cities, "items")
	assert.Equal(t, "object", items["type"])
	assert.NotContains(t, items, "additionalProperties",
		"items object missing additionalProperties must be preserved; only strict is dropped")
	assert.Equal(t, "string", getMap(t, getMap(t, items, "properties"), "name")["type"])
	assert.ElementsMatch(t, []any{"name"}, items["required"])
}

// Nullable object schemas (type ["object","null"]) with additionalProperties
// false are Anthropic-strict-compatible and keep the flag.
func TestCrossFormat_OpenAIToAnthropic_PreservesStrictForNullableObject(t *testing.T) {
	body := []byte(`{
		"model": "gpt-4",
		"messages": [{"role": "user", "content": "hi"}],
		"tools": [{
			"type": "function",
			"function": {
				"name": "optional_address",
				"description": "Optional address",
				"strict": true,
				"parameters": {
					"type": "object",
					"properties": {
						"address": {
							"type": ["object", "null"],
							"properties": {
								"city": {"type": "string"}
							},
							"required": ["city"],
							"additionalProperties": false
						}
					},
					"required": ["address"],
					"additionalProperties": false
				}
			}
		}]
	}`)
	env, err := translate.ParseOpenAI(body)
	require.NoError(t, err)
	prep, err := env.PrepareAnthropic(http.Header{}, translate.EmitOptions{
		TargetModel:  "claude-sonnet-4-6",
		Capabilities: router.Lookup("claude-sonnet-4-6"),
	})
	require.NoError(t, err)

	tool := mustAs[map[string]any](t, getArray(t, unmarshalBody(t, prep.Body), "tools")[0])
	assert.Equal(t, "optional_address", tool["name"])
	assert.Equal(t, true, tool["strict"])
	inputSchema := getMap(t, tool, "input_schema")
	assert.Equal(t, false, inputSchema["additionalProperties"])
	address := getMap(t, getMap(t, inputSchema, "properties"), "address")
	assert.Equal(t, []any{"object", "null"}, address["type"])
	assert.Equal(t, false, address["additionalProperties"])
}

// Root composition is lifted for emit but remains incompatible for Anthropic
// strict: omit the flag while keeping the lifted input_schema.
func TestCrossFormat_OpenAIToAnthropic_OmitsStrictForRootComposition(t *testing.T) {
	cases := []struct {
		name      string
		compKey   string
		compJSON  string
		wantProps []string
	}{
		{
			name:     "root oneOf",
			compKey:  "oneOf",
			compJSON: `"oneOf":[{"type":"object","properties":{"a":{"type":"string"}},"required":["a"],"additionalProperties":false},{"type":"object","properties":{"b":{"type":"string"}},"required":["b"],"additionalProperties":false}]`,
			wantProps: []string{"base", "a", "b"},
		},
		{
			name:     "root anyOf",
			compKey:  "anyOf",
			compJSON: `"anyOf":[{"type":"object","properties":{"a":{"type":"string"}},"required":["a"],"additionalProperties":false},{"type":"object","properties":{"b":{"type":"string"}},"required":["b"],"additionalProperties":false}]`,
			wantProps: []string{"base", "a", "b"},
		},
		{
			name:     "root allOf",
			compKey:  "allOf",
			compJSON: `"allOf":[{"properties":{"extra":{"type":"string"}},"required":["extra"]}]`,
			wantProps: []string{"base", "extra"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte(`{
				"model": "gpt-4",
				"messages": [{"role": "user", "content": "hi"}],
				"tools": [{
					"type": "function",
					"function": {
						"name": "compose",
						"description": "Composition",
						"strict": true,
						"parameters": {
							"type": "object",
							"properties": {"base": {"type": "string"}},
							"required": ["base"],
							"additionalProperties": false,
							` + tc.compJSON + `
						}
					}
				}]
			}`)
			env, err := translate.ParseOpenAI(body)
			require.NoError(t, err)
			prep, err := env.PrepareAnthropic(http.Header{}, translate.EmitOptions{
				TargetModel:  "claude-sonnet-4-6",
				Capabilities: router.Lookup("claude-sonnet-4-6"),
			})
			require.NoError(t, err)

			tool := mustAs[map[string]any](t, getArray(t, unmarshalBody(t, prep.Body), "tools")[0])
			assert.Equal(t, "compose", tool["name"])
			assert.NotContains(t, tool, "strict",
				"original root %s must omit strict even though emit lifts composition", tc.compKey)
			inputSchema := getMap(t, tool, "input_schema")
			assert.NotContains(t, inputSchema, tc.compKey, "emit must still lift top-level composition")
			assert.Equal(t, "object", inputSchema["type"])
			assert.Equal(t, false, inputSchema["additionalProperties"], "lifted schema content must be preserved")
			props := getMap(t, inputSchema, "properties")
			assert.ElementsMatch(t, tc.wantProps, slices.Collect(maps.Keys(props)))
		})
	}
}

// Implicit object schemas (properties/required without type) still require an
// explicit additionalProperties:false under Anthropic strict.
func TestCrossFormat_OpenAIToAnthropic_ImplicitObjectAdditionalPropertiesStrict(t *testing.T) {
	cases := []struct {
		name       string
		apFragment string
		wantStrict bool
		apAbsent   bool
		wantAP     any
	}{
		{
			name:       "implicit object missing additionalProperties omits strict",
			apFragment: "",
			wantStrict: false,
			apAbsent:   true,
		},
		{
			name:       "implicit object with additionalProperties false keeps strict",
			apFragment: `,"additionalProperties": false`,
			wantStrict: true,
			wantAP:     false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte(`{
				"model": "gpt-4",
				"messages": [{"role": "user", "content": "hi"}],
				"tools": [{
					"type": "function",
					"function": {
						"name": "implicit_root",
						"description": "Implicit object",
						"strict": true,
						"parameters": {
							"properties": {"location": {"type": "string"}},
							"required": ["location"]` + tc.apFragment + `
						}
					}
				}]
			}`)
			env, err := translate.ParseOpenAI(body)
			require.NoError(t, err)
			prep, err := env.PrepareAnthropic(http.Header{}, translate.EmitOptions{
				TargetModel:  "claude-sonnet-4-6",
				Capabilities: router.Lookup("claude-sonnet-4-6"),
			})
			require.NoError(t, err)

			tool := mustAs[map[string]any](t, getArray(t, unmarshalBody(t, prep.Body), "tools")[0])
			assert.Equal(t, "implicit_root", tool["name"])
			if tc.wantStrict {
				assert.Equal(t, true, tool["strict"])
			} else {
				assert.NotContains(t, tool, "strict")
			}
			inputSchema := getMap(t, tool, "input_schema")
			assert.Equal(t, "string", getMap(t, getMap(t, inputSchema, "properties"), "location")["type"])
			assert.ElementsMatch(t, []any{"location"}, inputSchema["required"])
			if tc.apAbsent {
				assert.NotContains(t, inputSchema, "additionalProperties",
					"missing additionalProperties must be preserved; only strict is dropped")
				return
			}
			assert.Equal(t, tc.wantAP, inputSchema["additionalProperties"])
		})
	}
}

// Property names that collide with forbidden schema keywords must not drop
// strict; only real keyword usage on schema nodes does.
func TestCrossFormat_OpenAIToAnthropic_PreservesStrictWhenPropertyNameCollides(t *testing.T) {
	cases := []struct {
		name         string
		propertyName string
	}{
		{name: "property named minimum", propertyName: "minimum"},
		{name: "property named oneOf", propertyName: "oneOf"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte(`{
				"model": "gpt-4",
				"messages": [{"role": "user", "content": "hi"}],
				"tools": [{
					"type": "function",
					"function": {
						"name": "named_field",
						"description": "Name collision",
						"strict": true,
						"parameters": {
							"type": "object",
							"properties": {
								"` + tc.propertyName + `": {"type": "string"}
							},
							"required": ["` + tc.propertyName + `"],
							"additionalProperties": false
						}
					}
				}]
			}`)
			env, err := translate.ParseOpenAI(body)
			require.NoError(t, err)
			prep, err := env.PrepareAnthropic(http.Header{}, translate.EmitOptions{
				TargetModel:  "claude-sonnet-4-6",
				Capabilities: router.Lookup("claude-sonnet-4-6"),
			})
			require.NoError(t, err)

			tool := mustAs[map[string]any](t, getArray(t, unmarshalBody(t, prep.Body), "tools")[0])
			assert.Equal(t, "named_field", tool["name"])
			assert.Equal(t, true, tool["strict"],
				"property name %q must not be treated as a schema keyword", tc.propertyName)
			inputSchema := getMap(t, tool, "input_schema")
			assert.Equal(t, false, inputSchema["additionalProperties"])
			prop := getMap(t, getMap(t, inputSchema, "properties"), tc.propertyName)
			assert.Equal(t, "string", prop["type"])
		})
	}
}

// Definition names that collide with forbidden keywords are name-bag keys, not
// schema keywords; compatible definition bodies keep strict.
func TestCrossFormat_OpenAIToAnthropic_PreservesStrictWhenDefinitionNameCollides(t *testing.T) {
	body := []byte(`{
		"model": "gpt-4",
		"messages": [{"role": "user", "content": "hi"}],
		"tools": [{
			"type": "function",
			"function": {
				"name": "uses_def",
				"description": "Definition name collision",
				"strict": true,
				"parameters": {
					"type": "object",
					"properties": {
						"item": {"$ref": "#/$defs/minimum"}
					},
					"required": ["item"],
					"additionalProperties": false,
					"$defs": {
						"minimum": {
							"type": "object",
							"properties": {"label": {"type": "string"}},
							"required": ["label"],
							"additionalProperties": false
						}
					}
				}
			}
		}]
	}`)
	env, err := translate.ParseOpenAI(body)
	require.NoError(t, err)
	prep, err := env.PrepareAnthropic(http.Header{}, translate.EmitOptions{
		TargetModel:  "claude-sonnet-4-6",
		Capabilities: router.Lookup("claude-sonnet-4-6"),
	})
	require.NoError(t, err)

	tool := mustAs[map[string]any](t, getArray(t, unmarshalBody(t, prep.Body), "tools")[0])
	assert.Equal(t, "uses_def", tool["name"])
	assert.Equal(t, true, tool["strict"],
		"definition name minimum must not be treated as a schema keyword")
	inputSchema := getMap(t, tool, "input_schema")
	assert.Equal(t, false, inputSchema["additionalProperties"])
	defs := getMap(t, inputSchema, "$defs")
	minimum := getMap(t, defs, "minimum")
	assert.Equal(t, "object", minimum["type"])
	assert.Equal(t, false, minimum["additionalProperties"])
}

// Nested schema containers the walker must inspect (or treat as unsupported):
// forbidden constraints / open objects under them omit strict without rewriting.
func TestCrossFormat_OpenAIToAnthropic_OmitsStrictForNestedSchemaContainers(t *testing.T) {
	cases := []struct {
		name           string
		parametersJSON string
		assertSchema   func(t *testing.T, inputSchema map[string]any)
	}{
		{
			// Exact Parameter AI reproduction: minLength under prefixItems.
			name: "prefixItems nested minLength",
			parametersJSON: `{
				"type": "object",
				"properties": {
					"p": {
						"type": "array",
						"prefixItems": [{"type": "string", "minLength": 3}]
					}
				},
				"required": ["p"],
				"additionalProperties": false
			}`,
			assertSchema: func(t *testing.T, inputSchema map[string]any) {
				p := getMap(t, getMap(t, inputSchema, "properties"), "p")
				prefixItems := mustAs[[]any](t, p["prefixItems"])
				require.Len(t, prefixItems, 1)
				item := mustAs[map[string]any](t, prefixItems[0])
				assert.InDelta(t, float64(3), item["minLength"], 1e-9,
					"prefixItems schema must keep minLength; only strict is dropped")
			},
		},
		{
			name: "contains nested minimum",
			parametersJSON: `{
				"type": "object",
				"properties": {
					"nums": {
						"type": "array",
						"items": {"type": "integer"},
						"contains": {"type": "integer", "minimum": 1}
					}
				},
				"required": ["nums"],
				"additionalProperties": false
			}`,
			assertSchema: func(t *testing.T, inputSchema map[string]any) {
				nums := getMap(t, getMap(t, inputSchema, "properties"), "nums")
				contains := getMap(t, nums, "contains")
				assert.InDelta(t, float64(1), contains["minimum"], 1e-9,
					"contains schema must keep minimum; only strict is dropped")
			},
		},
		{
			name: "conditional if/then nested maximum",
			parametersJSON: `{
				"type": "object",
				"properties": {
					"mode": {"type": "string"},
					"count": {"type": "integer"}
				},
				"required": ["mode", "count"],
				"additionalProperties": false,
				"if": {"properties": {"mode": {"const": "limited"}}},
				"then": {"properties": {"count": {"type": "integer", "maximum": 10}}}
			}`,
			assertSchema: func(t *testing.T, inputSchema map[string]any) {
				assert.Contains(t, inputSchema, "if")
				thenSchema := getMap(t, inputSchema, "then")
				count := getMap(t, getMap(t, thenSchema, "properties"), "count")
				assert.InDelta(t, float64(10), count["maximum"], 1e-9,
					"conditional schema must keep maximum; only strict is dropped")
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte(`{
				"model": "gpt-4",
				"messages": [{"role": "user", "content": "hi"}],
				"tools": [{
					"type": "function",
					"function": {
						"name": "nested_container",
						"description": "Nested schema container",
						"strict": true,
						"parameters": ` + tc.parametersJSON + `
					}
				}]
			}`)
			env, err := translate.ParseOpenAI(body)
			require.NoError(t, err)
			prep, err := env.PrepareAnthropic(http.Header{}, translate.EmitOptions{
				TargetModel:  "claude-sonnet-4-6",
				Capabilities: router.Lookup("claude-sonnet-4-6"),
			})
			require.NoError(t, err)

			tool := mustAs[map[string]any](t, getArray(t, unmarshalBody(t, prep.Body), "tools")[0])
			assert.NotContains(t, tool, "strict")
			tc.assertSchema(t, getMap(t, tool, "input_schema"))
		})
	}
}

// Property names that collide with nested-container keywords must keep strict
// when the property schemas themselves are compatible.
func TestCrossFormat_OpenAIToAnthropic_PreservesStrictWhenNestedContainerPropertyNameCollides(t *testing.T) {
	cases := []string{"prefixItems", "contains", "if"}
	for _, propertyName := range cases {
		t.Run("property named "+propertyName, func(t *testing.T) {
			body := []byte(`{
				"model": "gpt-4",
				"messages": [{"role": "user", "content": "hi"}],
				"tools": [{
					"type": "function",
					"function": {
						"name": "named_field",
						"description": "Container name collision",
						"strict": true,
						"parameters": {
							"type": "object",
							"properties": {
								"` + propertyName + `": {"type": "string"}
							},
							"required": ["` + propertyName + `"],
							"additionalProperties": false
						}
					}
				}]
			}`)
			env, err := translate.ParseOpenAI(body)
			require.NoError(t, err)
			prep, err := env.PrepareAnthropic(http.Header{}, translate.EmitOptions{
				TargetModel:  "claude-sonnet-4-6",
				Capabilities: router.Lookup("claude-sonnet-4-6"),
			})
			require.NoError(t, err)

			tool := mustAs[map[string]any](t, getArray(t, unmarshalBody(t, prep.Body), "tools")[0])
			assert.Equal(t, true, tool["strict"],
				"property name %q must not be treated as a schema keyword", propertyName)
			prop := getMap(t, getMap(t, getMap(t, tool, "input_schema"), "properties"), propertyName)
			assert.Equal(t, "string", prop["type"])
		})
	}
}

// Legacy / side-channel schema keywords the walker must refuse under strict
// without rewriting the emitted input_schema.
func TestCrossFormat_OpenAIToAnthropic_OmitsStrictForLegacySchemaSideChannels(t *testing.T) {
	cases := []struct {
		name           string
		parametersJSON string
		assertSchema   func(t *testing.T, inputSchema map[string]any)
	}{
		{
			name: "dependencies schema dependency",
			parametersJSON: `{
				"type": "object",
				"properties": {
					"a": {"type": "string"},
					"b": {"type": "string"}
				},
				"required": ["a", "b"],
				"additionalProperties": false,
				"dependencies": {
					"a": {"minLength": 8}
				}
			}`,
			assertSchema: func(t *testing.T, inputSchema map[string]any) {
				deps := getMap(t, inputSchema, "dependencies")
				a := getMap(t, deps, "a")
				assert.InDelta(t, float64(8), a["minLength"], 1e-9,
					"schema dependency must be preserved; only strict is dropped")
			},
		},
		{
			name: "additionalItems schema",
			parametersJSON: `{
				"type": "object",
				"properties": {
					"tuple": {
						"type": "array",
						"items": [{"type": "string"}],
						"additionalItems": {
							"type": "object",
							"additionalProperties": true
						}
					}
				},
				"required": ["tuple"],
				"additionalProperties": false
			}`,
			assertSchema: func(t *testing.T, inputSchema map[string]any) {
				tuple := getMap(t, getMap(t, inputSchema, "properties"), "tuple")
				ai := getMap(t, tuple, "additionalItems")
				assert.Equal(t, true, ai["additionalProperties"],
					"additionalItems schema must be preserved; only strict is dropped")
			},
		},
		{
			name: "contentSchema present",
			parametersJSON: `{
				"type": "object",
				"properties": {
					"blob": {
						"type": "string",
						"contentMediaType": "application/json",
						"contentSchema": {
							"type": "object",
							"properties": {"k": {"type": "string"}},
							"required": ["k"],
							"additionalProperties": false
						}
					}
				},
				"required": ["blob"],
				"additionalProperties": false
			}`,
			assertSchema: func(t *testing.T, inputSchema map[string]any) {
				blob := getMap(t, getMap(t, inputSchema, "properties"), "blob")
				assert.Contains(t, blob, "contentSchema",
					"contentSchema must be preserved; only strict is dropped")
			},
		},
		{
			name: "non-local $ref",
			parametersJSON: `{
				"type": "object",
				"properties": {
					"item": {"$ref": "#/components/schemas/X"}
				},
				"required": ["item"],
				"additionalProperties": false
			}`,
			assertSchema: func(t *testing.T, inputSchema map[string]any) {
				item := getMap(t, getMap(t, inputSchema, "properties"), "item")
				assert.Equal(t, "#/components/schemas/X", item["$ref"],
					"non-local $ref must be preserved; only strict is dropped")
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte(`{
				"model": "gpt-4",
				"messages": [{"role": "user", "content": "hi"}],
				"tools": [{
					"type": "function",
					"function": {
						"name": "side_channel",
						"description": "Legacy schema side channel",
						"strict": true,
						"parameters": ` + tc.parametersJSON + `
					}
				}]
			}`)
			env, err := translate.ParseOpenAI(body)
			require.NoError(t, err)
			prep, err := env.PrepareAnthropic(http.Header{}, translate.EmitOptions{
				TargetModel:  "claude-sonnet-4-6",
				Capabilities: router.Lookup("claude-sonnet-4-6"),
			})
			require.NoError(t, err)

			tool := mustAs[map[string]any](t, getArray(t, unmarshalBody(t, prep.Body), "tools")[0])
			assert.NotContains(t, tool, "strict")
			tc.assertSchema(t, getMap(t, tool, "input_schema"))
		})
	}
}

// Dynamic / recursive JSON Schema reference keywords are unsupported under
// Anthropic strict: omit the flag and leave the schema unchanged.
func TestCrossFormat_OpenAIToAnthropic_OmitsStrictForDynamicRefs(t *testing.T) {
	cases := []struct {
		keyword   string
		valueJSON string
		wantValue any
	}{
		{"$recursiveRef", `"#"`, "#"},
		{"$recursiveAnchor", `true`, true},
		{"$dynamicRef", `"#"`, "#"},
		{"$dynamicAnchor", `"node"`, "node"},
	}
	for _, tc := range cases {
		t.Run(tc.keyword, func(t *testing.T) {
			body := []byte(`{
				"model": "gpt-4",
				"messages": [{"role": "user", "content": "hi"}],
				"tools": [{
					"type": "function",
					"function": {
						"name": "dyn",
						"strict": true,
						"parameters": {
							"type": "object",
							"properties": {
								"child": {"` + tc.keyword + `": ` + tc.valueJSON + `}
							},
							"required": ["child"],
							"additionalProperties": false
						}
					}
				}]
			}`)
			env, err := translate.ParseOpenAI(body)
			require.NoError(t, err)
			prep, err := env.PrepareAnthropic(http.Header{}, translate.EmitOptions{
				TargetModel:  "claude-sonnet-4-6",
				Capabilities: router.Lookup("claude-sonnet-4-6"),
			})
			require.NoError(t, err)
			tool := mustAs[map[string]any](t, getArray(t, unmarshalBody(t, prep.Body), "tools")[0])
			assert.NotContains(t, tool, "strict")
			child := getMap(t, getMap(t, getMap(t, tool, "input_schema"), "properties"), "child")
			assert.Equal(t, tc.wantValue, child[tc.keyword],
				"dynamic ref must be preserved; only strict is dropped")
		})
	}
}

// Escaped one-segment local $refs under $defs must keep strict when the target
// schema is compatible.
func TestCrossFormat_OpenAIToAnthropic_PreservesStrictForEscapedLocalRef(t *testing.T) {
	body := []byte(`{
		"model": "gpt-4",
		"messages": [{"role": "user", "content": "hi"}],
		"tools": [{
			"type": "function",
			"function": {
				"name": "escaped_ref",
				"strict": true,
				"parameters": {
					"type": "object",
					"properties": {
						"item": {"$ref": "#/$defs/a~1b"}
					},
					"required": ["item"],
					"additionalProperties": false,
					"$defs": {
						"a/b": {
							"type": "object",
							"properties": {"n": {"type": "string"}},
							"required": ["n"],
							"additionalProperties": false
						}
					}
				}
			}
		}]
	}`)
	env, err := translate.ParseOpenAI(body)
	require.NoError(t, err)
	prep, err := env.PrepareAnthropic(http.Header{}, translate.EmitOptions{
		TargetModel:  "claude-sonnet-4-6",
		Capabilities: router.Lookup("claude-sonnet-4-6"),
	})
	require.NoError(t, err)
	tool := mustAs[map[string]any](t, getArray(t, unmarshalBody(t, prep.Body), "tools")[0])
	assert.Equal(t, true, tool["strict"])
	defs := getMap(t, getMap(t, tool, "input_schema"), "$defs")
	assert.Contains(t, defs, "a/b")
}

func TestCrossFormat_AnthropicToOpenAI_InputSchemaBecomesParameters(t *testing.T) {
	body := []byte(`{
		"model": "claude-sonnet-4-20250514",
		"messages": [{"role": "user", "content": [{"type": "text", "text": "hi"}]}],
		"tools": [
			{"name": "search", "description": "Search the web",
			 "input_schema": {"type": "object", "properties": {"q": {"type": "string"}}, "required": ["q"]}}
		],
		"max_tokens": 512
	}`)
	env, err := translate.ParseAnthropic(body)
	require.NoError(t, err)

	prep, err := env.PrepareOpenAI(http.Header{}, translate.EmitOptions{
		TargetModel:    "gpt-4",
		TargetProvider: "openai",
	})
	require.NoError(t, err)

	doc := unmarshalBody(t, prep.Body)
	tools := getArray(t, doc, "tools")
	require.Len(t, tools, 1)
	tool := mustAs[map[string]any](t, tools[0])
	assert.Equal(t, "function", tool["type"])
	fn := getMap(t, tool, "function")
	assert.Equal(t, "search", fn["name"])
	params := getMap(t, fn, "parameters")
	assert.Equal(t, "object", params["type"])
	assert.NotContains(t, tool, "input_schema")
}

func TestCrossFormat_AnthropicToOpenAI_StripsUnsupportedToolSchemaPattern(t *testing.T) {
	body := []byte(`{
		"model": "claude-sonnet-4-20250514",
		"messages": [
			{"role": "user", "content": [{"type": "text", "text": "search"}]},
			{"role": "assistant", "content": [
				{"type": "tool_use", "id": "toolu_1", "name": "Grep", "input": {"pattern": "schema", "path": "/tmp"}}
			]},
			{"role": "user", "content": [{"type": "tool_result", "tool_use_id": "toolu_1", "content": "ok"}]}
		],
		"tools": [
			{"name": "DecimalTool", "description": "uses a decimal schema",
			 "input_schema": {
				"type": "object",
				"properties": {
					"amount": {"type": "string", "pattern": "^(?!^[-+.]*$)[+-]?0*\\d*\\.?\\d*$", "description": "decimal"}
				},
				"required": ["amount"]
			 }}
		],
		"max_tokens": 512
	}`)
	env, err := translate.ParseAnthropic(body)
	require.NoError(t, err)

	prep, err := env.PrepareOpenAI(http.Header{}, translate.EmitOptions{
		TargetModel:    "moonshotai/kimi-k2.7",
		TargetProvider: "fireworks",
	})
	require.NoError(t, err)

	doc := unmarshalBody(t, prep.Body)
	tools := getArray(t, doc, "tools")
	require.Len(t, tools, 1)
	fn := getMap(t, mustAs[map[string]any](t, tools[0]), "function")
	params := getMap(t, fn, "parameters")
	props := getMap(t, params, "properties")
	amount := getMap(t, props, "amount")
	assert.NotContains(t, amount, "pattern", "OpenAI-compatible providers can reject unsupported JSON Schema regexes")
	assert.Contains(t, amount["description"], "decimal")
	assert.Contains(t, amount["description"], "pattern constraint", "the dropped constraint survives as a hashed note")
	assert.NotContains(t, amount["description"], "^(?!", "the raw pattern is hashed, not embedded verbatim")

	msgs := getArray(t, doc, "messages")
	assistant := msgAt(t, msgs, 1)
	toolCalls := mustAs[[]any](t, assistant["tool_calls"])
	require.Len(t, toolCalls, 1)
	tcFn := getMap(t, mustAs[map[string]any](t, toolCalls[0]), "function")
	argsStr, ok := tcFn["arguments"].(string)
	require.True(t, ok)
	var args map[string]any
	require.NoError(t, json.Unmarshal([]byte(argsStr), &args))
	assert.Equal(t, "schema", args["pattern"], "tool-call arguments named pattern are runtime data, not schema")
}

func TestCrossFormat_OpenAIToAnthropic_ConsecutiveToolResultsMerge(t *testing.T) {
	body := []byte(`{
		"model": "gpt-4",
		"messages": [
			{"role": "user", "content": "Check weather in two cities"},
			{"role": "assistant", "content": null, "tool_calls": [
				{"id": "call_sf", "type": "function", "function": {"name": "get_weather", "arguments": "{\"city\":\"SF\"}"}},
				{"id": "call_ny", "type": "function", "function": {"name": "get_weather", "arguments": "{\"city\":\"NYC\"}"}}
			]},
			{"role": "tool", "tool_call_id": "call_sf", "content": "62F fog"},
			{"role": "tool", "tool_call_id": "call_ny", "content": "85F humid"}
		],
		"max_tokens": 512
	}`)
	env, err := translate.ParseOpenAI(body)
	require.NoError(t, err)

	prep, err := env.PrepareAnthropic(http.Header{}, translate.EmitOptions{TargetModel: "claude-sonnet-4-20250514"})
	require.NoError(t, err)

	doc := unmarshalBody(t, prep.Body)
	msgs := getArray(t, doc, "messages")
	require.Len(t, msgs, 3, "user + assistant + one merged user message with both tool_results")

	toolMsg := msgAt(t, msgs, 2)
	assert.Equal(t, "user", toolMsg["role"])
	blocks := mustAs[[]any](t, toolMsg["content"])
	require.Len(t, blocks, 2, "both results must be in one user message")

	sf := mustAs[map[string]any](t, blocks[0])
	assert.Equal(t, "tool_result", sf["type"])
	assert.Equal(t, "call_sf", sf["tool_use_id"])

	ny := mustAs[map[string]any](t, blocks[1])
	assert.Equal(t, "tool_result", ny["type"])
	assert.Equal(t, "call_ny", ny["tool_use_id"])
}

func TestCrossFormat_AnthropicToOpenAI_ToolResultSplitIntoSeparateMessages(t *testing.T) {
	body := []byte(`{
		"model": "claude-sonnet-4-20250514",
		"messages": [
			{"role": "user", "content": [{"type": "text", "text": "Check weather"}]},
			{"role": "assistant", "content": [
				{"type": "tool_use", "id": "toolu_sf", "name": "get_weather", "input": {"city": "SF"}},
				{"type": "tool_use", "id": "toolu_ny", "name": "get_weather", "input": {"city": "NYC"}}
			]},
			{"role": "user", "content": [
				{"type": "tool_result", "tool_use_id": "toolu_sf", "content": "62F fog"},
				{"type": "tool_result", "tool_use_id": "toolu_ny", "content": "85F humid"}
			]},
			{"role": "user", "content": [{"type": "text", "text": "Which is nicer?"}]}
		],
		"max_tokens": 512
	}`)
	env, err := translate.ParseAnthropic(body)
	require.NoError(t, err)

	prep, err := env.PrepareOpenAI(http.Header{}, translate.EmitOptions{
		TargetModel:    "gpt-4",
		TargetProvider: "openai",
	})
	require.NoError(t, err)

	doc := unmarshalBody(t, prep.Body)
	msgs := getArray(t, doc, "messages")

	var toolRoleCount int
	for _, m := range msgs {
		msg := mustAs[map[string]any](t, m)
		if msg["role"] == "tool" {
			toolRoleCount++
		}
	}
	assert.Equal(t, 2, toolRoleCount, "each Anthropic tool_result must become a separate OpenAI role:tool message")
}

func TestCrossFormat_AnthropicToOpenAI_ToolWithoutDescription(t *testing.T) {
	body := []byte(`{
		"model": "claude-sonnet-4-20250514",
		"messages": [{"role": "user", "content": "hi"}],
		"tools": [
			{"name": "Bash", "input_schema": {"type": "object", "properties": {"cmd": {"type": "string"}}, "required": ["cmd"]}}
		]
	}`)
	env, err := translate.ParseAnthropic(body)
	require.NoError(t, err)
	prep, err := env.PrepareOpenAI(http.Header{}, translate.EmitOptions{
		TargetModel: "gpt-4",
	})
	require.NoError(t, err)

	var doc map[string]any
	require.NoError(t, json.Unmarshal(prep.Body, &doc), "output must be valid JSON; got: %s", string(prep.Body))

	tools, _ := doc["tools"].([]any)
	require.Len(t, tools, 1)
	fn, _ := mustAs[map[string]any](t, tools[0])["function"].(map[string]any)
	require.NotNil(t, fn)
	assert.Equal(t, "Bash", fn["name"])
	if desc, hasDesc := fn["description"]; hasDesc {
		assert.Nil(t, desc, "if present, description should be null for tools without one")
	}
}

func TestCrossFormat_OpenAIToAnthropic_StopNull(t *testing.T) {
	body := []byte(`{
		"model": "gpt-4",
		"messages": [{"role": "user", "content": "hi"}],
		"stop": null
	}`)
	env, err := translate.ParseOpenAI(body)
	require.NoError(t, err)
	prep, err := env.PrepareAnthropic(http.Header{}, translate.EmitOptions{
		TargetModel: "claude-sonnet-4-20250514",
	})
	require.NoError(t, err)

	var doc map[string]any
	require.NoError(t, json.Unmarshal(prep.Body, &doc), "output must be valid JSON; got: %s", string(prep.Body))

	_, hasStop := doc["stop_sequences"]
	assert.False(t, hasStop, "null stop value should not produce a stop_sequences field")
}

func TestCrossFormat_OpenAIToAnthropic_ToolChoiceNoneSuppressesTools(t *testing.T) {
	body := []byte(`{
		"model": "gpt-4",
		"messages": [{"role": "user", "content": "hi"}],
		"tools": [
			{"type": "function", "function": {"name": "Bash", "description": "Run a command", "parameters": {"type": "object"}}}
		],
		"tool_choice": "none"
	}`)
	env, err := translate.ParseOpenAI(body)
	require.NoError(t, err)
	prep, err := env.PrepareAnthropic(http.Header{}, translate.EmitOptions{
		TargetModel: "claude-sonnet-4-20250514",
	})
	require.NoError(t, err)

	var doc map[string]any
	require.NoError(t, json.Unmarshal(prep.Body, &doc))

	// Anthropic has no "none" equivalent — omitting tools is the only way to suppress.
	_, hasTools := doc["tools"]
	assert.False(t, hasTools, "tool_choice=none must suppress tools in Anthropic output")
	_, hasToolChoice := doc["tool_choice"]
	assert.False(t, hasToolChoice, "tool_choice should not appear when none")
}

func TestCrossFormat_AnthropicToGemini_NullInputNormalizedToEmptyObject(t *testing.T) {
	body := []byte(`{
		"model": "claude-sonnet-4-20250514",
		"messages": [
			{"role": "user", "content": [{"type": "text", "text": "run it"}]},
			{"role": "assistant", "content": [
				{"type": "tool_use", "id": "toolu_1", "name": "Bash", "input": null}
			]},
			{"role": "user", "content": [
				{"type": "tool_result", "tool_use_id": "toolu_1", "content": "ok"}
			]}
		],
		"max_tokens": 1024
	}`)
	env, err := translate.ParseAnthropic(body)
	require.NoError(t, err)
	prep, err := env.PrepareGemini(http.Header{}, translate.EmitOptions{
		TargetModel: "gemini-2.5-flash",
	})
	require.NoError(t, err)

	var doc map[string]any
	require.NoError(t, json.Unmarshal(prep.Body, &doc), "output must be valid JSON; got: %s", string(prep.Body))

	contents, _ := doc["contents"].([]any)
	require.NotEmpty(t, contents)
	for _, c := range contents {
		content := mustAs[map[string]any](t, c)
		parts, _ := content["parts"].([]any)
		for _, p := range parts {
			part := mustAs[map[string]any](t, p)
			if fc, ok := part["functionCall"].(map[string]any); ok {
				args := fc["args"]
				require.NotNil(t, args, "null input must be normalized to empty object, not null")
				argsMap, ok := args.(map[string]any)
				require.True(t, ok, "args must be an object, got %T", args)
				assert.Empty(t, argsMap, "null input must be normalized to empty object")
			}
		}
	}
}

func TestCrossFormat_AnthropicToOpenAI_EmptyToolsArrayOmitted(t *testing.T) {
	body := []byte(`{
		"model": "claude-sonnet-4-20250514",
		"messages": [
			{"role": "user", "content": [{"type": "text", "text": "hi"}]}
		],
		"tools": [ ],
		"max_tokens": 1024
	}`)
	env, err := translate.ParseAnthropic(body)
	require.NoError(t, err)
	prep, err := env.PrepareOpenAI(http.Header{}, translate.EmitOptions{
		TargetModel: "gpt-4",
	})
	require.NoError(t, err)

	var doc map[string]any
	require.NoError(t, json.Unmarshal(prep.Body, &doc))

	_, hasTools := doc["tools"]
	assert.False(t, hasTools, "empty tools array must be omitted, not emitted as empty array")
}

func TestCrossFormat_OpenAIToGemini_InvalidToolArgsReturnsError(t *testing.T) {
	body := []byte(`{
		"model": "gpt-4",
		"messages": [
			{"role": "user", "content": "hi"},
			{"role": "assistant", "content": null, "tool_calls": [
				{"id": "call_1", "type": "function", "function": {"name": "Bash", "arguments": "NOT VALID JSON"}}
			]},
			{"role": "tool", "tool_call_id": "call_1", "content": "ok"}
		]
	}`)
	env, err := translate.ParseOpenAI(body)
	require.NoError(t, err)
	_, err = env.PrepareGemini(http.Header{}, translate.EmitOptions{
		TargetModel: "gemini-2.5-flash",
	})
	assert.Error(t, err, "invalid tool_call arguments should produce an error, not silently substitute {}")
}

func TestCrossFormat_AnthropicToOpenAI_EmptyToolsNoTemperatureOverride(t *testing.T) {
	body := []byte(`{
		"model": "claude-sonnet-4-20250514",
		"messages": [
			{"role": "user", "content": [{"type": "text", "text": "hi"}]}
		],
		"tools": [],
		"max_tokens": 1024
	}`)
	env, err := translate.ParseAnthropic(body)
	require.NoError(t, err)
	// DeepSeek triggers tool-temperature-zero and system-reminder overrides.
	prep, err := env.PrepareOpenAI(http.Header{}, translate.EmitOptions{
		TargetModel: "deepseek/deepseek-chat",
	})
	require.NoError(t, err)

	var doc map[string]any
	require.NoError(t, json.Unmarshal(prep.Body, &doc))

	// Empty tools must not trigger DeepSeek-specific overrides.
	_, hasTemp := doc["temperature"]
	assert.False(t, hasTemp, "empty tools must not trigger temperature override")
}

func TestCrossFormat_AnthropicToOpenAI_EmptyToolsNoSystemReminder(t *testing.T) {
	body := []byte(`{
		"model": "claude-sonnet-4-20250514",
		"system": "You are helpful.",
		"messages": [
			{"role": "user", "content": [{"type": "text", "text": "hi"}]}
		],
		"tools": [],
		"max_tokens": 1024
	}`)
	env, err := translate.ParseAnthropic(body)
	require.NoError(t, err)
	prep, err := env.PrepareOpenAI(http.Header{}, translate.EmitOptions{
		TargetModel: "deepseek/deepseek-chat",
	})
	require.NoError(t, err)

	var doc map[string]any
	require.NoError(t, json.Unmarshal(prep.Body, &doc))

	msgs := getArray(t, doc, "messages")
	for _, m := range msgs {
		msg := mustAs[map[string]any](t, m)
		if msg["role"] == "system" {
			content, _ := msg["content"].(string)
			assert.NotContains(t, content, "file-edit tools",
				"empty tools must not inject DeepSeek system reminder")
		}
	}
}

func TestCrossFormat_AnthropicToOpenAI_ToolUseWithMissingName(t *testing.T) {
	// tool_use block with missing "name" field — must produce valid JSON, not malformed
	body := []byte(`{
		"model": "claude-sonnet-4-20250514",
		"messages": [
			{"role": "user", "content": "hi"},
			{"role": "assistant", "content": [
				{"type": "tool_use", "id": "toolu_123", "input": {"x": 1}}
			]}
		]
	}`)
	env, err := translate.ParseAnthropic(body)
	require.NoError(t, err)
	prep, err := env.PrepareOpenAI(http.Header{}, translate.EmitOptions{TargetModel: "gpt-4"})
	require.NoError(t, err)

	var doc map[string]any
	require.NoError(t, json.Unmarshal(prep.Body, &doc), "output must be valid JSON; got: %s", string(prep.Body))

	msgs := getArray(t, doc, "messages")
	require.Len(t, msgs, 2)
	assistant := mustAs[map[string]any](t, msgs[1])
	toolCalls, ok := assistant["tool_calls"].([]any)
	require.True(t, ok, "assistant message must still carry tool_calls; got: %s", string(prep.Body))
	require.Len(t, toolCalls, 1, "the tool call must not be silently dropped")

	call := mustAs[map[string]any](t, toolCalls[0])
	assert.Equal(t, "toolu_123", call["id"], "the original tool_use id must be preserved, not replaced with a garbage id")
	fn := mustAs[map[string]any](t, call["function"])
	assert.Empty(t, mustAs[string](t, fn["name"]), "a missing name must pass through as empty, not a fabricated placeholder name")
	assert.JSONEq(t, `{"x":1}`, mustAs[string](t, fn["arguments"]), "arguments must survive untouched")
}

func TestCrossFormat_AnthropicToOpenAI_ToolResultMissingToolUseID(t *testing.T) {
	// tool_result with missing tool_use_id — must produce valid JSON
	body := []byte(`{
		"model": "claude-sonnet-4-20250514",
		"messages": [
			{"role": "user", "content": [
				{"type": "tool_result", "content": "done"}
			]}
		]
	}`)
	env, err := translate.ParseAnthropic(body)
	require.NoError(t, err)
	prep, err := env.PrepareOpenAI(http.Header{}, translate.EmitOptions{TargetModel: "gpt-4"})
	require.NoError(t, err)

	var doc map[string]any
	require.NoError(t, json.Unmarshal(prep.Body, &doc), "output must be valid JSON; got: %s", string(prep.Body))

	msgs := getArray(t, doc, "messages")
	require.Len(t, msgs, 1, "the tool_result message must not be silently dropped")
	toolMsg := mustAs[map[string]any](t, msgs[0])
	assert.Equal(t, "tool", toolMsg["role"])
	assert.Empty(t, mustAs[string](t, toolMsg["tool_call_id"]), "a missing tool_use_id must pass through as empty, not a fabricated id")
	assert.Equal(t, "done", toolMsg["content"])
}

func TestCrossFormat_OpenAIToGemini_SchemaRefsInlined(t *testing.T) {
	body := []byte(`{
		"model": "gpt-4",
		"messages": [{"role": "user", "content": "hi"}],
		"tools": [{
			"type": "function",
			"function": {
				"name": "create_item",
				"description": "Create an item",
				"parameters": {
					"type": "object",
					"properties": {
						"item": {"$ref": "#/$defs/Item"}
					},
					"$defs": {
						"Item": {"type": "object", "properties": {"name": {"type": "string"}}}
					}
				}
			}
		}]
	}`)
	env, err := translate.ParseOpenAI(body)
	require.NoError(t, err)
	prep, err := env.PrepareGemini(http.Header{}, translate.EmitOptions{TargetModel: "gemini-2.5-flash"})
	require.NoError(t, err)

	var doc map[string]any
	require.NoError(t, json.Unmarshal(prep.Body, &doc))

	tools, _ := doc["tools"].([]any)
	require.Len(t, tools, 1)
	fds, _ := mustAs[map[string]any](t, tools[0])["functionDeclarations"].([]any)
	require.Len(t, fds, 1)
	params, _ := mustAs[map[string]any](t, fds[0])["parameters"].(map[string]any)
	require.NotNil(t, params)

	_, hasDefs := params["$defs"]
	assert.False(t, hasDefs, "$defs should be inlined and removed")

	props, _ := params["properties"].(map[string]any)
	item, _ := props["item"].(map[string]any)
	require.NotNil(t, item, "item property should exist after $ref resolution")
	assert.Equal(t, "object", item["type"], "$ref should be resolved to Item schema")
	itemProps, _ := item["properties"].(map[string]any)
	assert.Contains(t, itemProps, "name", "resolved Item schema should have name property")
}

func TestCrossFormat_AnthropicToGemini_SchemaRefsInlined(t *testing.T) {
	body := []byte(`{
		"model": "claude-sonnet-4-20250514",
		"messages": [{"role": "user", "content": "hi"}],
		"tools": [{
			"name": "create_item",
			"description": "Create an item",
			"input_schema": {
				"type": "object",
				"properties": {
					"item": {"$ref": "#/$defs/Item"}
				},
				"$defs": {
					"Item": {"type": "object", "properties": {"name": {"type": "string"}}}
				}
			}
		}]
	}`)
	env, err := translate.ParseAnthropic(body)
	require.NoError(t, err)
	prep, err := env.PrepareGemini(http.Header{}, translate.EmitOptions{TargetModel: "gemini-2.5-flash"})
	require.NoError(t, err)

	var doc map[string]any
	require.NoError(t, json.Unmarshal(prep.Body, &doc))

	tools, _ := doc["tools"].([]any)
	require.Len(t, tools, 1)
	fds, _ := mustAs[map[string]any](t, tools[0])["functionDeclarations"].([]any)
	require.Len(t, fds, 1)
	params, _ := mustAs[map[string]any](t, fds[0])["parameters"].(map[string]any)
	require.NotNil(t, params)

	_, hasDefs := params["$defs"]
	assert.False(t, hasDefs, "$defs should be inlined and removed")

	props, _ := params["properties"].(map[string]any)
	item, _ := props["item"].(map[string]any)
	require.NotNil(t, item, "item property should exist after $ref resolution")
	assert.Equal(t, "object", item["type"])
}

func TestCrossFormat_OpenAIToAnthropic_ToolMissingFunctionName(t *testing.T) {
	// OpenAI tool with function.name absent — must produce valid JSON
	body := []byte(`{
		"model": "gpt-4",
		"messages": [{"role": "user", "content": "hi"}],
		"tools": [{"type": "function", "function": {"description": "does stuff", "parameters": {"type": "object"}}}]
	}`)
	env, err := translate.ParseOpenAI(body)
	require.NoError(t, err)
	prep, err := env.PrepareAnthropic(http.Header{}, translate.EmitOptions{TargetModel: "claude-sonnet-4-20250514"})
	require.NoError(t, err)

	var doc map[string]any
	require.NoError(t, json.Unmarshal(prep.Body, &doc), "output must be valid JSON; got: %s", string(prep.Body))
}

// TestSanitizeToolUseIDs_OpenAIToAnthropic checks tool call IDs with dots or
// colons (e.g. Kimi-k2.6's "functions.Read:0") are sanitized before forwarding
// to Anthropic, which requires pattern ^[a-zA-Z0-9_-]+$.
func TestSanitizeToolUseIDs_OpenAIToAnthropic(t *testing.T) {
	body := []byte(`{
		"model": "gpt-4",
		"messages": [
			{"role": "assistant", "content": null, "tool_calls": [
				{"id": "functions.Read:0", "type": "function", "function": {"name": "Read", "arguments": "{}"}}
			]},
			{"role": "tool", "tool_call_id": "functions.Read:0", "content": "file contents"}
		]
	}`)
	env, err := translate.ParseOpenAI(body)
	require.NoError(t, err)
	prep, err := env.PrepareAnthropic(http.Header{}, translate.EmitOptions{TargetModel: "claude-sonnet-4-20250514"})
	require.NoError(t, err)

	var out map[string]any
	require.NoError(t, json.Unmarshal(prep.Body, &out))
	msgs := mustAs[[]any](t, out["messages"])

	// assistant message: tool_use.id must be sanitized
	asst := mustAs[map[string]any](t, msgs[0])
	content := mustAs[[]any](t, asst["content"])
	toolUse := mustAs[map[string]any](t, content[0])
	assert.Equal(t, "tool_use", toolUse["type"])
	assert.Equal(t, "functions_Read_0", toolUse["id"], "dots and colons must be replaced with underscores")

	// user message: tool_result.tool_use_id must match
	user := mustAs[map[string]any](t, msgs[1])
	userContent := mustAs[[]any](t, user["content"])
	toolResult := mustAs[map[string]any](t, userContent[0])
	assert.Equal(t, "tool_result", toolResult["type"])
	assert.Equal(t, "functions_Read_0", toolResult["tool_use_id"], "tool_use_id must match the sanitized tool_use id")
}

// TestSanitizeToolUseIDs_AnthropicToAnthropic checks that the same-format path
// also sanitizes non-Anthropic tool IDs carried in Anthropic-format history.
func TestSanitizeToolUseIDs_AnthropicToAnthropic(t *testing.T) {
	body := []byte(`{
		"model": "claude-opus-4-7",
		"messages": [
			{"role": "assistant", "content": [
				{"type": "tool_use", "id": "functions.Grep:11", "name": "Grep", "input": {}}
			]},
			{"role": "user", "content": [
				{"type": "tool_result", "tool_use_id": "functions.Grep:11", "content": "results"}
			]}
		]
	}`)
	env, err := translate.ParseAnthropic(body)
	require.NoError(t, err)
	prep, err := env.PrepareAnthropic(http.Header{}, translate.EmitOptions{TargetModel: "claude-opus-4-7"})
	require.NoError(t, err)

	var out map[string]any
	require.NoError(t, json.Unmarshal(prep.Body, &out))
	msgs := mustAs[[]any](t, out["messages"])

	asst := mustAs[map[string]any](t, msgs[0])
	block := mustAs[map[string]any](t, mustAs[[]any](t, asst["content"])[0])
	assert.Equal(t, "functions_Grep_11", block["id"], "tool_use.id must be sanitized in same-format path")

	user := mustAs[map[string]any](t, msgs[1])
	result := mustAs[map[string]any](t, mustAs[[]any](t, user["content"])[0])
	assert.Equal(t, "functions_Grep_11", result["tool_use_id"], "tool_use_id must be sanitized in same-format path")
}

// routerReasoningID builds a tool id carrying a router-minted OpenAI reasoning
// envelope, the shape the Responses→Anthropic writer emits.
func routerReasoningID(id string) string {
	envelope, _ := json.Marshal(map[string]any{"v": 1, "provider": "openai", "id": "rs_1", "enc": strings.Repeat("E", 6000), "scope": "scope"})
	sig := base64.StdEncoding.EncodeToString(envelope)
	return id + "__openai_reasoning__" + base64.RawURLEncoding.EncodeToString([]byte(sig))
}

func TestSanitizeToolUseIDs_AnthropicTargetDropsOpenAIReasoningCarrier(t *testing.T) {
	reasoningID := routerReasoningID("call_abc")
	thoughtID := "toolu_def__thought__" + strings.Repeat("R", 600)
	undecodableID := "call_abc__openai_reasoning__" + strings.Repeat("Q", 40)
	body := []byte(`{"model":"claude-opus-4-7","messages":[
		{"role":"assistant","content":[
			{"type":"tool_use","id":"` + reasoningID + `","name":"Read","input":{}},
			{"type":"tool_use","id":"` + thoughtID + `","name":"Grep","input":{}},
			{"type":"tool_use","id":"` + undecodableID + `","name":"Glob","input":{}}]},
		{"role":"user","content":[
			{"type":"tool_result","tool_use_id":"` + reasoningID + `","content":"a"},
			{"type":"tool_result","tool_use_id":"` + thoughtID + `","content":"b"},
			{"type":"tool_result","tool_use_id":"` + undecodableID + `","content":"c"}]}]}`)
	env, err := translate.ParseAnthropic(body)
	require.NoError(t, err)
	prep, err := env.PrepareAnthropic(http.Header{}, translate.EmitOptions{TargetModel: "claude-opus-4-7"})
	require.NoError(t, err)

	uses := gjson.GetBytes(prep.Body, "messages.0.content.#.id").Array()
	results := gjson.GetBytes(prep.Body, "messages.1.content.#.tool_use_id").Array()
	require.Len(t, uses, 3)
	require.Len(t, results, 3)
	assert.Equal(t, "call_abc", uses[0].String(), "router reasoning carrier is not sent to Anthropic")
	assert.Equal(t, thoughtID, uses[1].String(), "Gemini thought carrier keeps its documented round-trip")
	assert.Equal(t, undecodableID, uses[2].String(), "an undecodable suffix is caller data and keeps the id distinct")
	for i := range uses {
		assert.Equal(t, uses[i].String(), results[i].String(), "tool_use/tool_result pairing survives")
	}
	assert.NotContains(t, string(prep.Body), strings.TrimPrefix(reasoningID, "call_abc"), "router reasoning bytes are gone from the dispatched body")
}

func TestSanitizeOverlongToolUseNames(t *testing.T) {
	overlongName := "Bname</arg_key><arg_value>" + strings.Repeat("x", 220)
	tests := []struct {
		name  string
		parse func([]byte) (*translate.RequestEnvelope, error)
		body  string
	}{
		{
			name:  "anthropic history",
			parse: translate.ParseAnthropic,
			body: `{
				"model": "claude-opus-4-7",
				"tools": [{"name": %q, "input_schema": {"type": "object"}}],
				"tool_choice": {"type": "tool", "name": %q},
				"messages": [
					{"role": "assistant", "content": [
						{"type": "tool_use", "id": "toolu_bad", "name": %q, "input": {}}
					]},
					{"role": "user", "content": [
						{"type": "tool_result", "tool_use_id": "toolu_bad", "content": "unknown tool"}
					]}
				]
			}`,
		},
		{
			name:  "openai history",
			parse: translate.ParseOpenAI,
			body: `{
				"model": "gpt-5",
				"tools": [{"type": "function", "function": {"name": %q, "parameters": {"type": "object"}}}],
				"tool_choice": {"type": "function", "function": {"name": %q}},
				"messages": [
					{"role": "assistant", "tool_calls": [
						{"id": "call_bad", "type": "function", "function": {"name": %q, "arguments": "{}"}}
					]},
					{"role": "tool", "tool_call_id": "call_bad", "content": "unknown tool"}
				]
			}`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env, err := tt.parse([]byte(fmt.Sprintf(tt.body, overlongName, overlongName, overlongName)))
			require.NoError(t, err)
			prep, err := env.PrepareAnthropic(http.Header{}, translate.EmitOptions{TargetModel: "claude-opus-4-7"})
			require.NoError(t, err)

			emittedNames := []string{
				gjson.GetBytes(prep.Body, "messages.0.content.0.name").String(),
				gjson.GetBytes(prep.Body, "tools.0.name").String(),
				gjson.GetBytes(prep.Body, "tool_choice.name").String(),
			}
			for _, emittedName := range emittedNames {
				assert.LessOrEqual(t, len(emittedName), 200)
				assert.Regexp(t, `^invalid_tool_[a-f0-9]{40}$`, emittedName)
				assert.Equal(t, emittedNames[0], emittedName)
			}
			assert.NotContains(t, string(prep.Body), overlongName)
		})
	}
}

func TestSanitizeAnthropicToolNamesUsesFieldSpecificLimits(t *testing.T) {
	validHistoricalUnicodeName := strings.Repeat("界", 100)
	invalidDeclaredName := strings.Repeat("a", 129)
	collidingDeclaredName := "invalid_tool_c12cb024a2e5551cca0e08fce8f1c5e314555cc3"
	body := []byte(fmt.Sprintf(`{
		"model": "claude-opus-4-7",
		"tools": [
			{"name": %q, "input_schema": {"type": "object"}},
			{"name": %q, "input_schema": {"type": "object"}}
		],
		"tool_choice": {"type": "tool", "name": %q},
		"messages": [{"role": "assistant", "content": [
			{"type": "tool_use", "id": "toolu_valid_unicode", "name": %q, "input": {}},
			{"type": "tool_use", "id": "toolu_invalid_declared", "name": %q, "input": {}}
		]}]
	}`, collidingDeclaredName, invalidDeclaredName, invalidDeclaredName, validHistoricalUnicodeName, invalidDeclaredName))

	env, err := translate.ParseAnthropic(body)
	require.NoError(t, err)
	prep, err := env.PrepareAnthropic(http.Header{}, translate.EmitOptions{TargetModel: "claude-opus-4-7"})
	require.NoError(t, err)

	assert.Equal(t, validHistoricalUnicodeName, gjson.GetBytes(prep.Body, "messages.0.content.0.name").String())
	assert.Equal(t, collidingDeclaredName, gjson.GetBytes(prep.Body, "tools.0.name").String())
	declaredAlias := gjson.GetBytes(prep.Body, "tools.1.name").String()
	assert.Regexp(t, `^invalid_tool_[a-f0-9]{40}$`, declaredAlias)
	assert.NotEqual(t, collidingDeclaredName, declaredAlias)
	assert.Equal(t, declaredAlias, gjson.GetBytes(prep.Body, "tool_choice.name").String())
	assert.Equal(t, declaredAlias, gjson.GetBytes(prep.Body, "messages.0.content.1.name").String())
}

func TestSanitizeAnthropicToolNamesKeepsToolReferencesResolvable(t *testing.T) {
	validLongName := "mcp__claude_ai_Atlassian_Rovo_2__getJiraProjectIssueTypesMetadata"
	invalidDeclaredName := strings.Repeat("a", 129)
	body := []byte(fmt.Sprintf(`{
		"model": "claude-sonnet-5-5",
		"tools": [
			{"name": "ToolSearch", "input_schema": {"type": "object"}},
			{"name": %q, "input_schema": {"type": "object"}, "defer_loading": true},
			{"name": %q, "input_schema": {"type": "object"}, "defer_loading": true}
		],
		"system": [
			{"type": "text", "text": "system prompt"},
			{"type": "tool_addition", "tool": {"type": "tool_reference", "name": %q}}
		],
		"messages": [
			{"role": "user", "content": "load the tools"},
			{"role": "assistant", "content": [
				{"type": "tool_use", "id": "toolu_search", "name": "ToolSearch", "input": {}}
			]},
			{"role": "user", "content": [
				{"type": "tool_result", "tool_use_id": "toolu_search", "content": [
					{"type": "tool_reference", "tool_name": %q},
					{"type": "tool_reference", "tool_name": %q}
				]},
				{"type": "tool_addition", "tool": {"type": "tool_reference", "name": %q}}
			]},
			{"role": "assistant", "content": "loaded"},
			{"role": "user", "content": [
				{"type": "text", "text": "unload it"},
				{"type": "tool_removal", "tool": {"type": "tool_reference", "name": %q}}
			]}
		]
	}`, validLongName, invalidDeclaredName, invalidDeclaredName, validLongName, invalidDeclaredName, invalidDeclaredName, invalidDeclaredName))

	env, err := translate.ParseAnthropic(body)
	require.NoError(t, err)
	prep, err := env.PrepareAnthropic(http.Header{}, translate.EmitOptions{TargetModel: "claude-sonnet-5-5"})
	require.NoError(t, err)

	assert.Equal(t, validLongName, gjson.GetBytes(prep.Body, "tools.1.name").String())
	alias := gjson.GetBytes(prep.Body, "tools.2.name").String()
	assert.Regexp(t, `^invalid_tool_[a-f0-9]{40}$`, alias)
	refs := gjson.GetBytes(prep.Body, `messages.2.content.#(type=="tool_result").content`).Array()
	require.Len(t, refs, 2)
	assert.Equal(t, validLongName, refs[0].Get("tool_name").String())
	assert.Equal(t, alias, refs[1].Get("tool_name").String())
	assert.Equal(t, alias, gjson.GetBytes(prep.Body, `system.#(type=="tool_addition").tool.name`).String())
	assert.Equal(t, alias, gjson.GetBytes(prep.Body, `messages.#.content.#(type=="tool_addition").tool.name|0`).String())
	assert.Equal(t, alias, gjson.GetBytes(prep.Body, `messages.#.content.#(type=="tool_removal").tool.name|0`).String())
	assert.NotContains(t, string(prep.Body), invalidDeclaredName)
}

func TestSanitizeAnthropicHistoricalToolNameCountsUnicodeCharacters(t *testing.T) {
	overlongHistoricalName := strings.Repeat("界", 201)
	body := []byte(fmt.Sprintf(`{
		"model": "claude-opus-4-7",
		"messages": [{"role": "assistant", "content": [
			{"type": "tool_use", "id": "toolu_overlong_unicode", "name": %q, "input": {}}
		]}]
	}`, overlongHistoricalName))

	env, err := translate.ParseAnthropic(body)
	require.NoError(t, err)
	prep, err := env.PrepareAnthropic(http.Header{}, translate.EmitOptions{TargetModel: "claude-opus-4-7"})
	require.NoError(t, err)

	assert.Regexp(t, `^invalid_tool_[a-f0-9]{40}$`, gjson.GetBytes(prep.Body, "messages.0.content.0.name").String())
}

func TestSanitizeAnthropicToolNameAliasStableAcrossReplay(t *testing.T) {
	invalidDeclaredName := strings.Repeat("a", 129)
	collidingDeclaredName := "invalid_tool_c12cb024a2e5551cca0e08fce8f1c5e314555cc3"
	initialBody := []byte(fmt.Sprintf(`{
		"model": "claude-opus-4-7",
		"tools": [
			{"name": %q, "input_schema": {"type": "object"}},
			{"name": %q, "input_schema": {"type": "object"}}
		],
		"tool_choice": {"type": "tool", "name": %q},
		"messages": [{"role": "user", "content": "use the tool"}]
	}`, collidingDeclaredName, invalidDeclaredName, invalidDeclaredName))

	env, err := translate.ParseAnthropic(initialBody)
	require.NoError(t, err)
	prep, err := env.PrepareAnthropic(http.Header{}, translate.EmitOptions{TargetModel: "claude-opus-4-7"})
	require.NoError(t, err)
	initialAlias := gjson.GetBytes(prep.Body, "tools.1.name").String()
	require.NotEqual(t, collidingDeclaredName, initialAlias)

	replayBody := []byte(fmt.Sprintf(`{
		"model": "claude-opus-4-7",
		"tools": [
			{"name": %q, "input_schema": {"type": "object"}},
			{"name": %q, "input_schema": {"type": "object"}}
		],
		"tool_choice": {"type": "tool", "name": %q},
		"messages": [{"role": "assistant", "content": [
			{"type": "tool_use", "id": "toolu_prior_alias", "name": %q, "input": {}}
		]}]
	}`, collidingDeclaredName, invalidDeclaredName, invalidDeclaredName, initialAlias))

	replayEnv, err := translate.ParseAnthropic(replayBody)
	require.NoError(t, err)
	replay, err := replayEnv.PrepareAnthropic(http.Header{}, translate.EmitOptions{TargetModel: "claude-opus-4-7"})
	require.NoError(t, err)

	assert.Equal(t, initialAlias, gjson.GetBytes(replay.Body, "tools.1.name").String())
	assert.Equal(t, initialAlias, gjson.GetBytes(replay.Body, "tool_choice.name").String())
	assert.Equal(t, initialAlias, gjson.GetBytes(replay.Body, "messages.0.content.0.name").String())
}

// TestStripToolUseThoughtSignature_AnthropicToAnthropic checks a Gemini
// thought_signature on a tool_use block is stripped before forwarding to
// Anthropic (which 400s on the unknown field), while the id — which smuggles
// the signature for a later switch back to Gemini — survives untouched.
func TestStripToolUseThoughtSignature_AnthropicToAnthropic(t *testing.T) {
	body := []byte(`{
		"model": "claude-opus-4-8",
		"messages": [
			{"role": "assistant", "content": [
				{"type": "tool_use", "id": "toolu_01__thought__c2ln", "name": "Read", "input": {"path": "x"}, "thought_signature": "c2lnbWE"}
			]},
			{"role": "user", "content": [
				{"type": "tool_result", "tool_use_id": "toolu_01__thought__c2ln", "content": "ok"}
			]}
		]
	}`)
	env, err := translate.ParseAnthropic(body)
	require.NoError(t, err)
	prep, err := env.PrepareAnthropic(http.Header{}, translate.EmitOptions{TargetModel: "claude-opus-4-8"})
	require.NoError(t, err)

	var out map[string]any
	require.NoError(t, json.Unmarshal(prep.Body, &out))
	msgs := mustAs[[]any](t, out["messages"])

	block := mustAs[map[string]any](t, mustAs[[]any](t, mustAs[map[string]any](t, msgs[0])["content"])[0])
	_, hasSig := block["thought_signature"]
	assert.False(t, hasSig, "thought_signature must be stripped from tool_use before forwarding to Anthropic")
	assert.Equal(t, "toolu_01__thought__c2ln", block["id"], "tool_use.id (signature round-trip channel) must be preserved")
	assert.Equal(t, "Read", block["name"], "tool_use.name must be preserved")
	assert.Equal(t, map[string]any{"path": "x"}, block["input"], "tool_use.input must be preserved")
}

// TestCrossFormat_OpenAIToAnthropic_ToolChoiceVariants covers auto/required/named modes;
// "none" (suppresses tools) is covered by TestCrossFormat_OpenAIToAnthropic_ToolChoiceNoneSuppressesTools.
func TestCrossFormat_OpenAIToAnthropic_ToolChoiceVariants(t *testing.T) {
	cases := []struct {
		name       string
		toolChoice string
		want       map[string]any
	}{
		{"auto", `"auto"`, map[string]any{"type": "auto"}},
		{"required", `"required"`, map[string]any{"type": "any"}},
		{"named", `{"type":"function","function":{"name":"Bash"}}`, map[string]any{"type": "tool", "name": "Bash"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte(`{
				"model": "gpt-4",
				"messages": [{"role": "user", "content": "hi"}],
				"tools": [{"type": "function", "function": {"name": "Bash", "parameters": {"type": "object"}}}],
				"tool_choice": ` + tc.toolChoice + `
			}`)
			env, err := translate.ParseOpenAI(body)
			require.NoError(t, err)
			prep, err := env.PrepareAnthropic(http.Header{}, translate.EmitOptions{
				TargetModel: "claude-sonnet-4-20250514",
			})
			require.NoError(t, err)

			var doc map[string]any
			require.NoError(t, json.Unmarshal(prep.Body, &doc))
			assert.Equal(t, tc.want, doc["tool_choice"])
		})
	}
}

// TestCrossFormat_OpenAIToAnthropic_ParallelToolCalls covers the reverse of
// writeOpenAIParallelToolCallsFromAnthropic: parallel_tool_calls:false must
// reach Anthropic as tool_choice.disable_parallel_tool_use.
func TestCrossFormat_OpenAIToAnthropic_ParallelToolCalls(t *testing.T) {
	cases := []struct {
		name  string
		extra string
		want  any
	}{
		{"auto", `"tool_choice":"auto","parallel_tool_calls":false`, map[string]any{"type": "auto", "disable_parallel_tool_use": true}},
		{"required", `"tool_choice":"required","parallel_tool_calls":false`, map[string]any{"type": "any", "disable_parallel_tool_use": true}},
		{"named", `"tool_choice":{"type":"function","function":{"name":"Bash"}},"parallel_tool_calls":false`, map[string]any{"type": "tool", "name": "Bash", "disable_parallel_tool_use": true}},
		{"choice absent", `"parallel_tool_calls":false`, map[string]any{"type": "auto", "disable_parallel_tool_use": true}},
		{"parallel allowed", `"tool_choice":"required","parallel_tool_calls":true`, map[string]any{"type": "any"}},
		{"parallel allowed, choice absent", `"parallel_tool_calls":true`, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte(`{
				"model": "gpt-6.1-sol",
				"messages": [{"role": "user", "content": "hi"}],
				"tools": [{"type": "function", "function": {"name": "Bash", "parameters": {"type": "object"}}}],
				` + tc.extra + `
			}`)
			env, err := translate.ParseOpenAI(body)
			require.NoError(t, err)
			prep, err := env.PrepareAnthropic(http.Header{}, translate.EmitOptions{
				TargetModel:  "claude-sonnet-5",
				Capabilities: router.Lookup("claude-sonnet-5"),
			})
			require.NoError(t, err)

			var doc map[string]any
			require.NoError(t, json.Unmarshal(prep.Body, &doc))
			if tc.want == nil {
				assert.NotContains(t, doc, "tool_choice")
				return
			}
			assert.Equal(t, tc.want, doc["tool_choice"])
		})
	}

	t.Run("only non-function tools", func(t *testing.T) {
		body := []byte(`{"model":"gpt-6.1-sol","messages":[{"role":"user","content":"hi"}],"tools":[{"type":"web_search_preview"}],"parallel_tool_calls":false}`)
		env, err := translate.ParseOpenAI(body)
		require.NoError(t, err)
		prep, err := env.PrepareAnthropic(http.Header{}, translate.EmitOptions{TargetModel: "claude-sonnet-5", Capabilities: router.Lookup("claude-sonnet-5")})
		require.NoError(t, err)
		assert.False(t, gjson.GetBytes(prep.Body, "tool_choice").Exists(), "no function tool reaches Anthropic, so tool_choice would be rejected")
	})

	t.Run("no tools", func(t *testing.T) {
		body := []byte(`{"model":"gpt-6.1-sol","messages":[{"role":"user","content":"hi"}],"tools":[],"parallel_tool_calls":false}`)
		env, err := translate.ParseOpenAI(body)
		require.NoError(t, err)
		prep, err := env.PrepareAnthropic(http.Header{}, translate.EmitOptions{TargetModel: "claude-sonnet-5", Capabilities: router.Lookup("claude-sonnet-5")})
		require.NoError(t, err)
		assert.False(t, gjson.GetBytes(prep.Body, "tool_choice").Exists(), "tool_choice without tools is rejected by Anthropic")
	})

	t.Run("auto-only model keeps the limit", func(t *testing.T) {
		body := []byte(`{"model":"gpt-6.1-sol","messages":[{"role":"user","content":"hi"}],"tools":[{"type":"function","function":{"name":"Bash","parameters":{"type":"object"}}}],"tool_choice":"required","parallel_tool_calls":false}`)
		env, err := translate.ParseOpenAI(body)
		require.NoError(t, err)
		prep, err := env.PrepareAnthropic(http.Header{}, translate.EmitOptions{
			TargetModel:  "claude-sonnet-5-5",
			Capabilities: router.Lookup("claude-sonnet-5-5"),
		})
		require.NoError(t, err)
		assert.JSONEq(t, `{"type":"auto","disable_parallel_tool_use":true}`, gjson.GetBytes(prep.Body, "tool_choice").Raw)
	})
}

// TestCrossFormat_AnthropicToOpenAI_ToolChoiceVariants covers the Anthropic ->
// OpenAI chat-completions tool_choice mapping, including "none".
func TestCrossFormat_AnthropicToOpenAI_ToolChoiceVariants(t *testing.T) {
	cases := []struct {
		name       string
		toolChoice string
		want       any
	}{
		{"auto", `{"type":"auto"}`, "auto"},
		{"any", `{"type":"any"}`, "required"},
		{"none", `{"type":"none"}`, "none"},
		{"tool", `{"type":"tool","name":"Bash"}`, map[string]any{"type": "function", "function": map[string]any{"name": "Bash"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte(`{
				"model": "claude-sonnet-4-20250514",
				"messages": [{"role": "user", "content": "hi"}],
				"tools": [{"name": "Bash", "input_schema": {"type": "object"}}],
				"tool_choice": ` + tc.toolChoice + `
			}`)
			env, err := translate.ParseAnthropic(body)
			require.NoError(t, err)
			prep, err := env.PrepareOpenAI(http.Header{}, translate.EmitOptions{
				TargetModel:    "gpt-4",
				TargetProvider: "openai",
			})
			require.NoError(t, err)

			doc := unmarshalBody(t, prep.Body)
			assert.Equal(t, tc.want, doc["tool_choice"])
		})
	}
}
